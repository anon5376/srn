import AppKit
import WebKit

@MainActor
final class DownloadManager: NSObject, WKDownloadDelegate {
    static let shared = DownloadManager()
    private final class Transfer {
        let id = UUID()
        let download: WKDownload
        let store: DownloadStore
        let isPrivate: Bool
        var panel: NSSavePanel?
        var observation: NSKeyValueObservation?
        var nextProgress: DispatchTime = .now()
        var progressUpdate: DispatchWorkItem?
        var destination: URL?
        var cancelling = false
        init(_ download: WKDownload, _ profile: Profile) {
            self.download = download
            store = profile.downloads
            isPrivate = profile.isPrivate
        }
    }
    private var transfers: [ObjectIdentifier: Transfer] = [:]
    private let stores = NSHashTable<DownloadStore>.weakObjects()
    var activeCount: Int { transfers.count }

    func track(_ download: WKDownload, profile: Profile) {
        let key = ObjectIdentifier(download)
        guard transfers[key] == nil else { return }
        let t = Transfer(download, profile)
        transfers[key] = t
        stores.add(t.store)
        let source = download.originalRequest?.url
        t.store.add(DownloadRecord(id: t.id, sourceURL: source?.absoluteString ?? "", filename: source?.lastPathComponent ?? "download",
                                   path: nil, bytesReceived: 0, bytesExpected: -1, state: .inProgress,
                                   started: Date(), finished: nil, error: nil))
        download.delegate = self
        t.observation = download.progress.observe(\.completedUnitCount) { [weak self] _, _ in
            DispatchQueue.main.async { self?.scheduleProgress(key) }
        }
    }
    private func scheduleProgress(_ key: ObjectIdentifier) {
        guard let t = transfers[key], !t.cancelling, t.progressUpdate == nil else { return }
        let work = DispatchWorkItem { [weak self, weak t] in
            guard let t, self?.transfers[key] === t else { return }
            t.progressUpdate = nil
            t.nextProgress = .now() + .milliseconds(250)
            let progress = t.download.progress
            t.store.update(id: t.id) {
                $0.bytesReceived = max(0, progress.completedUnitCount)
                if progress.totalUnitCount > 0 { $0.bytesExpected = progress.totalUnitCount }
            }
        }
        t.progressUpdate = work
        DispatchQueue.main.asyncAfter(deadline: t.nextProgress, execute: work)
    }
    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String,
                  completionHandler: @escaping @MainActor (URL?) -> Void) {
        guard let t = transfers[ObjectIdentifier(download)], !t.cancelling else { completionHandler(nil); return }
        do {
            let dir = try FileManager.default.url(for: .downloadsDirectory, in: .userDomainMask, appropriateFor: nil, create: !t.isPrivate)
            let reserved = Set(transfers.values.compactMap(\.destination))
            let destination = DownloadStore.uniqueDestination(in: dir, suggested: suggestedFilename, reserved: reserved)
            func use(_ url: URL) {
                t.destination = url
                t.store.update(id: t.id) {
                    $0.filename = url.lastPathComponent
                    $0.path = url.path
                    $0.bytesExpected = response.expectedContentLength
                }
                completionHandler(url)
            }
            guard t.isPrivate else { use(destination); return }
            let panel = NSSavePanel()
            panel.directoryURL = dir
            panel.nameFieldStringValue = destination.lastPathComponent
            panel.message = "Private window: choose where to save this file"
            t.panel = panel
            let selected: (NSApplication.ModalResponse) -> Void = { result in
                t.panel = nil
                guard self.transfers[ObjectIdentifier(download)] === t, !t.cancelling,
                      result == .OK, let url = panel.url else {
                    self.finish(download, state: .cancelled, error: nil)
                    completionHandler(nil)
                    return
                }
                // WKDownload requires a new file. Never overwrite an existing or pending download.
                let reserved = self.transfers.values.compactMap(\.destination)
                guard !FileManager.default.fileExists(atPath: url.path),
                      !reserved.contains(where: { $0.path.caseInsensitiveCompare(url.path) == .orderedSame }) else {
                    self.finish(download, state: .failed, error: "That filename is already in use. Choose a new filename.")
                    completionHandler(nil)
                    return
                }
                use(url)
            }
            if let window = download.webView?.window { panel.beginSheetModal(for: window, completionHandler: selected) }
            else { panel.begin(completionHandler: selected) }
        } catch {
            finish(download, state: .failed, error: error.localizedDescription)
            completionHandler(nil)
        }
    }
    func download(_ download: WKDownload, willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
                  decisionHandler: @escaping @MainActor (WKDownload.RedirectPolicy) -> Void) {
        // An srn download may only redirect within srn; a web download (https-only) only to https.
        let from = download.originalRequest?.url?.scheme?.lowercased(), to = request.url?.scheme?.lowercased()
        decisionHandler(from == "srn" ? (to == "srn" ? .allow : .cancel) : (to == "https" ? .allow : .cancel))
    }
    func cancel(id: UUID) {
        guard let t = transfers.values.first(where: { $0.id == id }), !t.cancelling else { return }
        t.cancelling = true
        if let panel = t.panel { panel.cancel(nil); return }
        t.download.cancel { [weak self, weak t] _ in
            if let t { self?.finish(t.download, state: .cancelled, error: nil) }
        }
    }
    func downloadDidFinish(_ download: WKDownload) { finish(download, state: .finished, error: nil) }
    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        let ns = error as NSError
        let cancelled = ns.domain == NSURLErrorDomain && ns.code == NSURLErrorCancelled
        finish(download, state: cancelled ? .cancelled : .failed, error: cancelled ? nil : error.localizedDescription)
    }
    private func finish(_ download: WKDownload, state: DownloadState, error: String?) {
        guard let t = transfers.removeValue(forKey: ObjectIdentifier(download)) else { return }
        t.panel?.cancel(nil)
        t.observation?.invalidate()
        t.progressUpdate?.cancel()
        let progress = download.progress
        t.store.update(id: t.id) {
            $0.state = t.cancelling && state != .finished ? .cancelled : state
            $0.error = $0.state == .cancelled ? nil : error
            $0.finished = Date()
            $0.bytesReceived = max($0.bytesReceived, progress.completedUnitCount)
            if progress.totalUnitCount > 0 { $0.bytesExpected = progress.totalUnitCount }
        }
    }
    private func record(_ id: UUID) -> DownloadRecord? {
        for store in stores.allObjects {
            if let record = store.all.first(where: { $0.id == id }) { return record }
        }
        return Profile.main.downloads.all.first { $0.id == id }
    }
    func reveal(id: UUID) {
        guard let path = record(id)?.path, FileManager.default.fileExists(atPath: path) else { return }
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
    }
    func open(id: UUID) {
        guard let r = record(id), r.state == .finished, let path = r.path, FileManager.default.fileExists(atPath: path) else { return }
        NSWorkspace.shared.open(URL(fileURLWithPath: path))
    }
}
