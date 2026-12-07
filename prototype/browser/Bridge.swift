// Supervises the one loopback bridge used by this browser process. State belongs to the main queue.
import Foundation
import Security

final class Bridge {
    static let shared = Bridge()
    private let settings: Settings
    private let startupTimeout: Int
    private let startupHardTimeout: Int

    final class Waiters {
        private var callbacks: [UUID: (Int?) -> Void] = [:]

        func append(until deadline: DispatchTime, _ callback: @escaping (Int?) -> Void) {
            let id = UUID()
            callbacks[id] = callback
            DispatchQueue.main.asyncAfter(deadline: deadline) { [weak self] in
                self?.callbacks.removeValue(forKey: id)?(nil)
            }
        }

        // State notifications can synchronously enqueue requests for the next attempt.
        func takeAll() -> [(Int?) -> Void] {
            let pending = Array(callbacks.values)
            callbacks.removeAll()
            return pending
        }
    }

    enum State: Equatable {
        case stopped, starting, ready(port: Int), restarting(reason: String, retryIn: TimeInterval), failed(reason: String)
    }

    private(set) var state: State = .stopped {
        didSet {
            if oldValue != state { NotificationCenter.default.post(name: .bridgeChanged, object: nil) }
        }
    }
    var port: Int? {
        if case let .ready(port) = state { return port }
        return nil
    }
    func serves(port: Int, token: String) -> Bool {
        !token.isEmpty && self.token == token && self.port == port && process?.isRunning == true
    }
    var failure: String? {
        switch state {
        case let .failed(reason), let .restarting(reason, _): return reason
        default: return nil
        }
    }
    private(set) var token = ""
    private(set) var nameMode: String?
    private(set) var executablePath = ""

    var onStartupTimeout: ((String) -> Void)?
    private var reportedStartupTimeout = false
    private var process: Process?
    private var input: Pipe?
    private var lineBuffer = Data()
    private var droppingLine = false
    private var readySince: TimeInterval?
    private var retryDelay: TimeInterval = 0.5
    private var retry: DispatchWorkItem?
    private var wantsBridge = false
    private var replacing = false
    private let waiters = Waiters()
    private var settingsObserver: NSObjectProtocol?

    init(settings: Settings = .shared, startupTimeout: Int = 20, startupHardTimeout: Int = 90) {
        self.settings = settings
        self.startupTimeout = startupTimeout
        self.startupHardTimeout = startupHardTimeout
        settingsObserver = NotificationCenter.default.addObserver(forName: .settingsChanged, object: nil, queue: .main) {
            [weak self] note in
            guard let self, self.state != .stopped, note.userInfo?["bridge"] as? Bool == true else { return }
            self.restart(reason: "Bridge settings changed")
        }
    }

    func start() {
        guard !wantsBridge else { return }
        restart(reason: "Starting bridge")
    }

    func stop() {
        wantsBridge = false
        replacing = false
        cancelRetry()
        invalidateChild()
        state = .stopped
        drainWaiters(nil)
    }

    func restart(reason: String) {
        wantsBridge = true
        reportedStartupTimeout = false
        cancelRetry()
        retryDelay = 0.5
        if process != nil {
            let expired = state == .starting ? waiters.takeAll() : []
            replacing = true
            invalidateChild()
            state = .restarting(reason: reason, retryIn: 0)
            for waiter in expired { waiter(nil) }
        } else {
            launch()
        }
    }

    func whenReady(_ f: @escaping (Int?) -> Void) {
        switch state {
        case let .ready(port): f(port)
        case .failed: f(nil)
        case .stopped, .starting, .restarting: waiters.append(until: .now() + .seconds(startupTimeout), f)
        }
    }

    private func drainWaiters(_ port: Int?) {
        for callback in waiters.takeAll() { callback(port) }
    }

    private func invalidateChild() {
        token = ""
        nameMode = nil
        readySince = nil
        // -parent-stdin makes our child exit on EOF even if the app itself crashes.
        try? input?.fileHandleForWriting.close()
        input = nil
        if let process, process.isRunning { process.terminate() }
    }

    private func cancelRetry() {
        retry?.cancel()
        retry = nil
    }

    private func fail(_ reason: String) {
        wantsBridge = false
        token = ""
        state = .failed(reason: reason)
        drainWaiters(nil)
    }

    private func launch() {
        guard wantsBridge, process == nil else { return }
        let exe = settings.bridgeExecutable
        executablePath = settings.bridgePath.isEmpty ? exe.path : settings.bridgePath
        guard exe.isFileURL, Settings.validateBridgePath(executablePath) == nil else {
            fail("bridge path \(executablePath) is not an executable file")
            return
        }

        var bytes = [UInt8](repeating: 0, count: 32)
        guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else {
            fail("Could not generate the bridge token")
            return
        }
        token = bytes.map { String(format: "%02x", $0) }.joined()
        let p = Process(), out = Pipe(), stdin = Pipe()
        p.executableURL = exe
        p.arguments = ["proxy", "-listen", "127.0.0.1:0", "-seed", settings.seedAddr, "-seed-id", settings.seedID,
                       "-token-stdin", "-parent-stdin", "-wallet-max", settings.walletLimit,
                       "-wallet-keys", settings.walletDirectory.isEmpty
                           ? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("srn-friend/keys").path
                           : settings.walletDirectory]
        var env = ProcessInfo.processInfo.environment
        env.removeValue(forKey: "SRN_BRIDGE_TOKEN") // the token goes only through the private stdin pipe
        p.environment = env
        p.standardInput = stdin
        p.standardOutput = out
        p.standardError = out
        input = stdin
        process = p
        lineBuffer.removeAll()
        droppingLine = false
        out.fileHandleForReading.readabilityHandler = { [weak self, weak p] handle in
            let data = handle.availableData
            if data.isEmpty { handle.readabilityHandler = nil; return }
            DispatchQueue.main.async {
                guard let self, let p, self.process === p, !self.token.isEmpty else { return }
                self.readLines(data)
            }
        }
        p.terminationHandler = { [weak self, weak out] child in
            out?.fileHandleForReading.readabilityHandler = nil
            DispatchQueue.main.async { self?.exited(child) }
        }
        do {
            try p.run()
            // A child that exits before reading must not raise SIGPIPE here; its exit drives the retry.
            let pipe = stdin.fileHandleForWriting
            _ = fcntl(pipe.fileDescriptor, F_SETNOSIGPIPE, 1)
            try? pipe.write(contentsOf: Data((token + "\n").utf8)) // stays open: EOF ends the child (-parent-stdin)
            DispatchQueue.main.asyncAfter(deadline: .now() + .seconds(startupTimeout)) { [weak self, weak p] in
                guard let self, let p, self.process === p, self.state == .starting else { return }
                self.drainWaiters(nil)
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + .seconds(startupHardTimeout)) { [weak self, weak p] in
                guard let self, let p, self.process === p, self.state == .starting else { return }
                let expired = self.waiters.takeAll()
                // A timeout observer can block the main queue. Arm escalation for this process first.
                DispatchQueue.global().asyncAfter(deadline: .now() + 1) {
                    if p.isRunning { kill(p.processIdentifier, SIGKILL) }
                }
                self.invalidateChild()
                let reason = "The SRN bridge did not become ready within \(self.startupHardTimeout) seconds."
                self.state = .restarting(reason: reason, retryIn: self.retryDelay)
                for waiter in expired { waiter(nil) }
                if !self.reportedStartupTimeout {
                    self.reportedStartupTimeout = true
                    self.onStartupTimeout?(reason)
                }
            }
            state = .starting
        } catch {
            out.fileHandleForReading.readabilityHandler = nil
            process = nil
            input = nil
            token = ""
            scheduleRetry(reason: "cannot start srn bridge: \(error.localizedDescription)", failWaiters: true)
        }
    }

    private func readLines(_ data: Data) {
        // Parse only complete announcement lines; never publish arbitrary child diagnostics.
        for byte in data {
            if byte == 10 {
                if !droppingLine {
                    let line = String(decoding: lineBuffer, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
                    readAnnouncement(line)
                }
                lineBuffer.removeAll(keepingCapacity: true)
                droppingLine = false
            } else if lineBuffer.count < 4096 {
                lineBuffer.append(byte)
            } else {
                droppingLine = true
            }
        }
    }

    private func readAnnouncement(_ line: String) {
        guard !token.isEmpty, !line.contains(token) else { return }
        let prefix = "SRN browser bridge on http://127.0.0.1:"
        if state == .starting, line.hasPrefix(prefix),
           let digits = line.dropFirst(prefix.count).split(whereSeparator: { $0.isWhitespace }).first,
           let port = Int(digits), (1...65535).contains(port) {
            readySince = ProcessInfo.processInfo.systemUptime
            reportedStartupTimeout = false
            state = .ready(port: port)
            if self.port == port { drainWaiters(port) }
        } else if line.hasPrefix("SRN names: ") {
            nameMode = String(line.dropFirst("SRN names: ".count))
            NotificationCenter.default.post(name: .bridgeChanged, object: nil)
        }
    }

    private func exited(_ child: Process) {
        guard process === child else { return }
        if let readySince, ProcessInfo.processInfo.systemUptime - readySince >= 60 { retryDelay = 0.5 }
        process = nil
        readySince = nil
        token = ""
        input = nil
        nameMode = nil
        guard wantsBridge else { return }
        if replacing {
            replacing = false
            launch()
            return
        }
        scheduleRetry(reason: failure ?? "SRN bridge exited (status \(child.terminationStatus))", failWaiters: state == .starting)
    }

    private func scheduleRetry(reason: String, failWaiters: Bool) {
        let expired = failWaiters ? waiters.takeAll() : []
        let delay = retryDelay
        retryDelay = min(30, delay * 2)
        let work = DispatchWorkItem { [weak self] in
            self?.retry = nil
            self?.launch()
        }
        retry = work
        DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
        state = .restarting(reason: reason, retryIn: delay)
        for waiter in expired { waiter(nil) }
    }
}
