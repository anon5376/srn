import Foundation
import AppKit
import Darwin

private func onMain() { dispatchPrecondition(condition: .onQueue(.main)) }

final class Settings {
    static let shared = Settings()
    private let defaults: UserDefaults

    init(defaults: UserDefaults = .standard) {
        onMain()
        self.defaults = defaults
        defaults.register(defaults: ["SeedAddr": defaultSeed, "SeedID": defaultSeedID, "BridgePath": "",
                                     "Homepage": "srn://main.site/", "InspectorEnabled": false, "ShowBookmarksBar": true])
    }

    private func string(_ key: String) -> String { onMain(); return defaults.string(forKey: key) ?? "" }
    private func bool(_ key: String) -> Bool { onMain(); return defaults.bool(forKey: key) }
    private func set(_ value: NSObject, _ key: String, bridge: Bool = false) {
        onMain()
        guard !value.isEqual(defaults.object(forKey: key)) else { return }
        defaults.set(value, forKey: key)
        NotificationCenter.default.post(name: .settingsChanged, object: nil, userInfo: ["bridge": bridge])
    }
    var seedAddr: String {
        get { string("SeedAddr") }
        set { set(newValue as NSString, "SeedAddr", bridge: true) }
    }
    var seedID: String {
        get { string("SeedID") }
        set { set(newValue as NSString, "SeedID", bridge: true) }
    }
    var bridgePath: String {
        get { string("BridgePath") }
        set { set(newValue as NSString, "BridgePath", bridge: true) }
    }
    var walletDirectory: String {
        get { string("WalletDirectory") }
        set { set(newValue as NSString, "WalletDirectory", bridge: true) }
    }
    var walletLimit: String {
        get { let saved = string("WalletLimit"); return saved.isEmpty ? "10" : saved }
        set { set(newValue as NSString, "WalletLimit", bridge: true) }
    }
    var homepage: String {
        get { string("Homepage") }
        set { set(newValue as NSString, "Homepage") }
    }
    var inspectorEnabled: Bool {
        get { bool("InspectorEnabled") }
        set { set(NSNumber(value: newValue), "InspectorEnabled") }
    }
    var showBookmarksBar: Bool {
        get { bool("ShowBookmarksBar") }
        set { set(NSNumber(value: newValue), "ShowBookmarksBar") }
    }
    var bridgeExecutable: URL {
        onMain()
        return bridgePath.isEmpty ? Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/srn")
                                  : URL(fileURLWithPath: bridgePath)
    }
    static func validateSeed(_ s: String) -> String? {
        onMain()
        let error = "Enter a host:port with a port from 1 to 65535."
        guard let split = s.lastIndex(of: ":") else { return error }
        let host = s[..<split], port = s[s.index(after: split)...]
        guard !host.isEmpty, port.utf8.allSatisfy({ (48...57).contains($0) }),
              let number = Int(port), (1...65535).contains(number) else { return error }
        if host.first == "[", host.last == "]" {
            var address = in6_addr()
            return inet_pton(AF_INET6, String(host.dropFirst().dropLast()), &address) == 1 ? nil : error
        }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        guard host.utf8.count <= 253, labels.allSatisfy({ label in
            (1...63).contains(label.utf8.count) && label.first != "-" && label.last != "-" &&
                label.utf8.allSatisfy { (65...90).contains($0) || (97...122).contains($0) || (48...57).contains($0) || $0 == 45 }
        }) else { return error }
        return nil
    }
    static func validateSeedID(_ s: String) -> String? {
        onMain()
        return s.utf8.count == 64 && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
            ? nil : "Enter the seed ID as 64 lowercase hexadecimal characters."
    }
    static func validateBridgePath(_ s: String) -> String? {
        onMain()
        if s.isEmpty { return nil }
        if s.hasPrefix("/"), FileManager.default.isExecutableFile(atPath: s),
           (try? URL(fileURLWithPath: s).resourceValues(forKeys: [.isRegularFileKey]).isRegularFile) == true { return nil }
        return "Bridge path must be an absolute path to an executable file."
    }
    static func validateHomepage(_ s: String) -> String? {
        onMain()
        if s.isEmpty { return nil }
        switch SuggestionEngine.normalize(s)?.scheme {
        case "srn", "https": return nil
        default: return "Use an srn or https address."
        }
    }
}

// Main owns the mutable value and debounce timer. The writer only sees immutable snapshots.
class JSONStore<Value: Codable>: NSObject {
    fileprivate var value: Value
    private var file: URL?
    private let writer = DispatchQueue(label: "srn.profile.write")
    private var pending: DispatchWorkItem?
    private var revision = 0
    private var writtenRevision = 0 // accessed only on writer
    private var notifying = false
    /// True when the store's file was already on disk at launch (even if it could not be read), so first-run
    /// defaults go only into a profile that never had this file.
    fileprivate private(set) var fileExisted = false

    fileprivate init(_ directory: URL?, _ filename: String, _ empty: Value) {
        onMain()
        value = empty
        super.init()
        guard let directory else { return }
        let fm = FileManager.default, url = directory.appendingPathComponent(filename)
        do {
            try fm.createDirectory(at: directory, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
            try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directory.path)
            if fm.fileExists(atPath: url.path) {
                fileExisted = true
                try fm.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
                let data = try Data(contentsOf: url)
                do { value = try JSONDecoder().decode(Value.self, from: data) }
                catch {
                    var timestamp = Int(Date().timeIntervalSince1970)
                    var backup = url.appendingPathExtension("corrupt-\(timestamp)")
                    while fm.fileExists(atPath: backup.path) {
                        timestamp += 1
                        backup = url.appendingPathExtension("corrupt-\(timestamp)")
                    }
                    try fm.moveItem(at: url, to: backup)
                }
            }
            file = url
        } catch { NSLog("Could not load %@: %@", filename, error.localizedDescription) }
    }

    fileprivate func changed() {
        onMain()
        if !notifying {
            notifying = true
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.notifying = false
                NotificationCenter.default.post(name: .storeChanged, object: self)
            }
        }
        guard file != nil else { return }
        revision += 1
        pending?.cancel()
        let work = DispatchWorkItem { [weak self] in self?.save(synchronously: false) }
        pending = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.5, execute: work)
    }

    fileprivate func flush() {
        onMain()
        pending?.cancel()
        save(synchronously: true)
    }
    private func save(synchronously: Bool) {
        onMain()
        pending = nil
        guard let file, revision > 0 else { return }
        let snapshot = value, version = revision
        let write = { [self] in
            guard version > writtenRevision else { return }
            let tmp = file.deletingLastPathComponent().appendingPathComponent(".\(UUID().uuidString).tmp")
            do {
                let data = try JSONEncoder().encode(snapshot)
                let fd = Darwin.open(tmp.path, O_WRONLY | O_CREAT | O_EXCL, 0o600)
                guard fd >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
                defer { try? FileManager.default.removeItem(at: tmp) }
                let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
                try handle.write(contentsOf: data)
                try handle.close()
                guard rename(tmp.path, file.path) == 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
                writtenRevision = version
            } catch { NSLog("Could not save %@: %@", file.lastPathComponent, error.localizedDescription) }
        }
        if synchronously { writer.sync(execute: write) } else { writer.async(execute: DispatchWorkItem(block: write)) }
    }
}

final class Profile {
    static let main = Profile(directory: FileManager.default.homeDirectoryForCurrentUser
        .appendingPathComponent("Library/Application Support/SRN Browser", isDirectory: true), defaultBookmarks: true)
    static func makePrivate() -> Profile { onMain(); return Profile(privateFor: main) }

    let isPrivate: Bool
    let wallet: WalletAddressStore
    let history: HistoryStore
    let bookmarks: BookmarkStore
    let downloads: DownloadStore
    let zoom: ZoomStore
    let keys: KeyContinuityStore
    let favicons: FaviconStore
    /// defaultBookmarks: a new profile starts with BookmarkStore.defaults in the bar (the main profile; tests opt in).
    convenience init(directory: URL?, defaultBookmarks: Bool = false) { self.init(directory: directory, shared: nil, defaultBookmarks: defaultBookmarks) }
    convenience init(privateFor profile: Profile) { self.init(directory: nil, shared: profile, defaultBookmarks: false) }
    private init(directory: URL?, shared: Profile?, defaultBookmarks: Bool) {
        onMain()
        isPrivate = directory == nil
        wallet = WalletAddressStore(directory)
        history = HistoryStore(directory)
        bookmarks = shared?.bookmarks ?? BookmarkStore(directory, defaults: defaultBookmarks)
        favicons = shared?.favicons ?? FaviconStore(directory)
        downloads = DownloadStore(directory)
        zoom = ZoomStore(directory)
        keys = KeyContinuityStore(directory, parent: shared?.keys)
    }
    func flush() {
        onMain()
        wallet.flush(); history.flush(); bookmarks.flush(); downloads.flush(); zoom.flush(); keys.flush(); favicons.flush()
    }
}

final class WalletAddressStore {
    private let queue = DispatchQueue(label: "srn.wallet.addresses")
    private let file: URL?
    private var entries: [String]?
    init(_ directory: URL?) { file = directory?.appendingPathComponent("wallet-addresses.json") }

    private func load() throws -> [String] {
        if let entries { return entries }
        guard let file, FileManager.default.fileExists(atPath: file.path) else { return [] }
        let handle = try FileHandle(forReadingFrom: file)
        defer { try? handle.close() }
        let data = try handle.read(upToCount: 16385) ?? Data()
        if data.count <= 16384, let values = try? JSONDecoder().decode([String].self, from: data) {
            return Array(values.compactMap(Wallet.address).prefix(100))
        }
        try FileManager.default.moveItem(at: file, to: file.appendingPathExtension(UUID().uuidString + ".bak"))
        return []
    }

    private func update(_ op: String, _ input: String) -> [String]? {
        do {
            var list = try load()
            if op != "list" || !input.isEmpty {
                guard let address = Wallet.address(input) else { return nil }
                switch op {
                case "add" where !list.contains(address):
                    guard list.count < 100 else { return nil }
                    list.append(address)
                case "remove": list.removeAll { $0 == address }
                case "add": return list
                default: return nil
                }
                if let file {
                    try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true,
                                                            attributes: [.posixPermissions: 0o700])
                    try JSONEncoder().encode(list).write(to: file, options: [.atomic])
                    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
                }
            }
            entries = list
            return list
        } catch { return nil }
    }

    func apply(_ op: String, _ input: String, completion: @escaping ([String]?) -> Void) {
        queue.async {
            let list = self.update(op, input)
            DispatchQueue.main.async { completion(list) }
        }
    }
    // The headless store checks and shutdown wait for queued writes.
    func apply(_ op: String, _ input: String) -> [String]? { queue.sync { update(op, input) } }
    func flush() { queue.sync {} }
}

struct HistoryEntry: Codable, Equatable {
    var url: String; var title: String; var visitCount: Int; var firstVisit: Date; var lastVisit: Date
}

final class HistoryStore: JSONStore<[HistoryEntry]> {
    private static let capacity = 5000
    fileprivate init(_ directory: URL?) {
        super.init(directory, "history.json", [])
        value = Array(value.sorted { $0.lastVisit > $1.lastVisit }.prefix(Self.capacity))
    }
    var entries: [HistoryEntry] { onMain(); return value }
    func recordVisit(url: String, title: String?, at: Date = Date()) {
        onMain()
        guard tabKind(for: URL(string: url)) != nil, SuggestionEngine.normalize(url) != nil else { return }
        var entry = HistoryEntry(url: url, title: title ?? "", visitCount: 1, firstVisit: at, lastVisit: at)
        if let index = value.firstIndex(where: { $0.url == url }) {
            let old = value.remove(at: index)
            entry.firstVisit = min(at, old.firstVisit)
            entry.lastVisit = max(at, old.lastVisit)
            entry.visitCount = old.visitCount == Int.max ? Int.max : old.visitCount + 1
            if title?.isEmpty != false { entry.title = old.title }
        }
        let index = value.firstIndex { $0.lastVisit <= entry.lastVisit } ?? value.endIndex
        value.insert(entry, at: index)
        if value.count > Self.capacity { value.removeLast() }
        changed()
    }
    func updateTitle(url: String, title: String) {
        onMain()
        guard let i = value.firstIndex(where: { $0.url == url }), value[i].title != title else { return }
        value[i].title = title
        changed()
    }
    func search(_ query: String, limit: Int = 500) -> [HistoryEntry] {
        onMain()
        if query.isEmpty { return recent(limit: limit) }
        return Array(value.lazy.filter { $0.url.localizedCaseInsensitiveContains(query) || $0.title.localizedCaseInsensitiveContains(query) }.prefix(max(0, limit)))
    }
    func recent(limit: Int) -> [HistoryEntry] { onMain(); return Array(value.prefix(max(0, limit))) }
    func remove(url: String) { onMain(); value.removeAll { $0.url == url }; changed() }
    func clear(since: Date? = nil) {
        onMain()
        if let since { value.removeAll { $0.lastVisit >= since } } else { value.removeAll() }
        changed()
    }
}

struct Bookmark: Codable, Equatable, Identifiable {
    let id: UUID; var title: String; var url: String; var added: Date; var inBar: Bool
}
final class BookmarkStore: JSONStore<[Bookmark]> {
    /// What a new profile's bookmarks bar holds: the sample .site names with short labels.
    static let defaults: [(title: String, url: String)] = [
        ("Post", "srn://post.site/"), ("Notes", "srn://notes.site/"), ("Blog", "srn://blog.post.site/"), ("App", "srn://app.site/"),
    ]
    /// The earlier test set, each mapped to the default that replaces it. Only an entry still exactly as it was
    /// (same title and address, still in the bar) is migrated; anything the user added or edited stays.
    static let legacyDefaults: [(title: String, url: String, replacement: Int)] = [
        ("Notes", "srn://notes.site/", 1), ("SRN home", "srn://main.site/", 0),
        ("Blog", "srn://blog.post.site/", 2), ("Example (https)", "https://example.com/", 3),
    ]

    fileprivate init(_ directory: URL?, defaults: Bool = false) {
        super.init(directory, "bookmarks.json", [])
        guard defaults, directory != nil else { return }
        if !fileExisted {
            value = Self.defaults.map { Bookmark(id: UUID(), title: $0.title, url: $0.url, added: Date(), inBar: true) }
            changed()
        } else {
            migrateLegacyDefaults()
        }
    }

    private func migrateLegacyDefaults() {
        var hits: [(index: Int, replacement: Int)] = []
        for l in Self.legacyDefaults {
            if let i = value.firstIndex(where: { $0.title == l.title && $0.url == l.url && $0.inBar }) { hits.append((i, l.replacement)) }
        }
        // Notes and Blog are already in their new form; nothing else untouched means nothing to do.
        guard hits.contains(where: { Self.defaults[$0.replacement].url != value[$0.index].url || Self.defaults[$0.replacement].title != value[$0.index].title })
        else { return }
        var out = value
        var placed: [UUID] = []
        for h in hits.sorted(by: { $0.index > $1.index }) {
            let d = Self.defaults[h.replacement]
            if out[h.index].url == d.url && out[h.index].title == d.title { placed.append(out[h.index].id); continue }
            if out.contains(where: { $0.url == d.url }) { out.remove(at: h.index); continue } // already bookmarked by the user
            let b = Bookmark(id: UUID(), title: d.title, url: d.url, added: Date(), inBar: true)
            out[h.index] = b
            placed.append(b.id)
        }
        // The whole old set was untouched: put the new set in its own order where the old one began.
        if placed.count == Self.defaults.count {
            let first = out.firstIndex { placed.contains($0.id) } ?? 0
            let set = Self.defaults.compactMap { d in out.first { $0.url == d.url && placed.contains($0.id) } }
            out.removeAll { placed.contains($0.id) }
            out.insert(contentsOf: set, at: min(first, out.count))
        }
        value = out
        changed()
    }

    var all: [Bookmark] { onMain(); return value }
    var bar: [Bookmark] { onMain(); return value.filter(\.inBar) }
    func bookmark(forURL url: String) -> Bookmark? { onMain(); return value.first { $0.url == url } }
    @discardableResult func add(url: String, title: String, inBar: Bool = true) -> Bookmark {
        onMain()
        if let existing = bookmark(forURL: url) { return existing }
        let b = Bookmark(id: UUID(), title: title, url: url, added: Date(), inBar: inBar)
        value.append(b); changed()
        return b
    }
    func update(_ b: Bookmark) {
        onMain()
        guard let i = value.firstIndex(where: { $0.id == b.id }),
              !value.contains(where: { $0.id != b.id && $0.url == b.url }) else { return }
        value[i] = b; changed()
    }
    func remove(id: UUID) { onMain(); value.removeAll { $0.id == id }; changed() }
    func move(id: UUID, to index: Int) {
        onMain()
        guard let i = value.firstIndex(where: { $0.id == id }) else { return }
        let b = value.remove(at: i)
        value.insert(b, at: max(0, min(index, value.count))); changed()
    }
    func search(_ query: String) -> [Bookmark] {
        onMain()
        return query.isEmpty ? value : value.filter { $0.url.localizedCaseInsensitiveContains(query) || $0.title.localizedCaseInsensitiveContains(query) }
    }
}

/// One site's icon as the page declared it (`<link rel=icon>`), redrawn at 32 x 32 px PNG.
struct Favicon: Codable, Equatable { var png: Data; var updated: Date }
/// Icons for the bookmarks bar, keyed by origin ("srn://notes.site", "https://example.org"). Written only from
/// normal (not private) windows, for pages that passed their check (verified srn, or https with only secure content).
final class FaviconStore: JSONStore<[String: Favicon]> {
    static let capacity = 256, maxBytes = 32 * 1024
    fileprivate init(_ directory: URL?) { super.init(directory, "favicons.json", [:]) }
    static func origin(_ url: String) -> String? {
        guard let c = URLComponents(string: url), let scheme = c.scheme?.lowercased(), ["srn", "https", "http"].contains(scheme),
              let host = c.host?.lowercased(), !host.isEmpty else { return nil }
        return "\(scheme)://\(host)" + (c.port.map { ":\($0)" } ?? "")
    }
    func icon(forURL url: String) -> NSImage? {
        onMain()
        guard let o = Self.origin(url), let f = value[o], let img = NSImage(data: f.png) else { return nil }
        img.size = NSSize(width: 16, height: 16)
        return img
    }
    /// Missing, or older than a day: worth one more fetch of the page's declared icon.
    func needsRefresh(forURL url: String) -> Bool {
        onMain()
        guard let o = Self.origin(url) else { return false }
        return value[o].map { Date().timeIntervalSince($0.updated) > 86_400 } ?? true
    }
    func set(png: Data, forURL url: String) {
        onMain()
        guard let o = Self.origin(url), png.count <= Self.maxBytes, NSImage(data: png) != nil else { return }
        value[o] = Favicon(png: png, updated: Date())
        if value.count > Self.capacity, let oldest = value.min(by: { $0.value.updated < $1.value.updated })?.key { value[oldest] = nil }
        changed()
    }
}

enum DownloadState: String, Codable { case inProgress, finished, failed, cancelled }
struct DownloadRecord: Codable, Equatable, Identifiable {
    let id: UUID; var sourceURL: String; var filename: String; var path: String?
    var bytesReceived: Int64; var bytesExpected: Int64
    var state: DownloadState; var started: Date; var finished: Date?; var error: String?
}
final class DownloadStore: JSONStore<[DownloadRecord]> {
    fileprivate init(_ directory: URL?) {
        super.init(directory, "downloads.json", [])
        value.sort { $0.started > $1.started }
        var interrupted = false
        for i in value.indices where value[i].state == .inProgress {
            value[i].state = .failed
            value[i].finished = Date()
            value[i].error = "interrupted"
            interrupted = true
        }
        if interrupted { changed() }
    }
    var all: [DownloadRecord] { onMain(); return value }
    func add(_ r: DownloadRecord) {
        onMain()
        value.removeAll { $0.id == r.id }
        let i = value.firstIndex { $0.started <= r.started } ?? value.endIndex
        value.insert(r, at: i); changed()
    }
    func update(id: UUID, _ mutate: (inout DownloadRecord) -> Void) {
        onMain()
        guard let i = value.firstIndex(where: { $0.id == id }) else { return }
        let started = value[i].started
        mutate(&value[i])
        if started != value[i].started { value.sort { $0.started > $1.started } }
        changed()
    }
    func remove(id: UUID) { onMain(); value.removeAll { $0.id == id }; changed() }
    func clearFinished() { onMain(); value.removeAll { $0.state != .inProgress }; changed() }
    static func uniqueDestination(in dir: URL, suggested: String) -> URL {
        onMain()
        return uniqueDestination(in: dir, suggested: suggested, reserved: [])
    }
    static func uniqueDestination(in dir: URL, suggested: String, reserved: Set<URL>) -> URL {
        onMain()
        let forbidden = CharacterSet.controlCharacters.union(CharacterSet(charactersIn: "/:\\"))
        var base = suggested.components(separatedBy: forbidden).joined(separator: "-")
            .trimmingCharacters(in: .whitespacesAndNewlines.union(CharacterSet(charactersIn: ".")))
        if base.isEmpty { base = "download" }
        // Leave room for the collision suffix on filesystems with a 255-byte name limit.
        while base.utf8.count > 235 { base.removeLast() }
        if base.isEmpty { base = "download" }
        let stem = (base as NSString).deletingPathExtension, ext = (base as NSString).pathExtension
        var candidate = dir.appendingPathComponent(base, isDirectory: false), n = 2
        while reserved.contains(where: { $0.path.caseInsensitiveCompare(candidate.path) == .orderedSame }) ||
                FileManager.default.fileExists(atPath: candidate.path) ||
                (try? FileManager.default.destinationOfSymbolicLink(atPath: candidate.path)) != nil {
            candidate = dir.appendingPathComponent("\(stem) (\(n))" + (ext.isEmpty ? "" : ".\(ext)"), isDirectory: false)
            n += 1
        }
        return candidate
    }
}

final class ZoomStore: JSONStore<[String: Double]> {
    static let steps = [0.5, 0.67, 0.8, 0.9, 1.0, 1.1, 1.25, 1.5, 1.75, 2.0, 2.5, 3.0]
    fileprivate init(_ directory: URL?) { super.init(directory, "zoom.json", [:]) }
    static func step(from z: Double, up: Bool) -> Double {
        onMain()
        return up ? (steps.first { $0 > z } ?? 3) : (steps.last { $0 < z } ?? 0.5)
    }
    func zoom(forHost host: String) -> Double { onMain(); return value[host.lowercased()] ?? 1 }
    func setZoom(_ z: Double, forHost host: String) {
        onMain()
        guard !z.isNaN else { return }
        let zoom = min(max(z, 0.5), 3)
        value[host.lowercased()] = zoom == 1 ? nil : zoom
        changed()
    }
}

struct KnownKey: Codable, Equatable {
    var name: String; var serverID: String; var firstSeen: Date; var lastSeen: Date; var previousIDs: [String]
}
enum KeyCheck: Equatable { case firstUse, match, changed(previousID: String, firstSeen: Date) }

final class KeyContinuityStore: JSONStore<[String: KnownKey]> {
    private let parent: KeyContinuityStore?
    private var forgotten = Set<String>()
    fileprivate init(_ directory: URL?, parent: KeyContinuityStore?) {
        self.parent = parent
        super.init(directory, "keys.json", [:])
    }
    func lookup(_ name: String) -> KnownKey? {
        onMain()
        return value[name] ?? (forgotten.contains(name) ? nil : parent?.lookup(name))
    }
    var all: [KnownKey] {
        onMain()
        let inherited = parent?.all.filter { value[$0.name] == nil && !forgotten.contains($0.name) } ?? []
        return (Array(value.values) + inherited).sorted { $0.name < $1.name }
    }
    var knownNames: [String] { onMain(); return all.map(\.name) }
    func check(name: String, serverID: String) -> KeyCheck {
        onMain()
        guard let key = lookup(name.lowercased()) else { return .firstUse }
        return key.serverID.lowercased() == serverID.lowercased() ? .match : .changed(previousID: key.serverID, firstSeen: key.firstSeen)
    }
    @discardableResult func remember(name: String, serverID: String, at: Date = Date()) -> Bool {
        onMain()
        let name = name.lowercased(), id = serverID.lowercased()
        var key = lookup(name) ?? KnownKey(name: name, serverID: id, firstSeen: at, lastSeen: at, previousIDs: [])
        guard key.serverID.lowercased() == id else { return false }
        key.lastSeen = max(key.lastSeen, at)
        value[name] = key; forgotten.remove(name); changed()
        return true
    }
    func acceptChange(name: String, newID: String, at: Date = Date()) {
        onMain()
        let name = name.lowercased(), id = newID.lowercased()
        guard var key = lookup(name), key.serverID.lowercased() != id else {
            remember(name: name, serverID: id, at: at); return
        }
        key.previousIDs.append(key.serverID)
        key.serverID = id
        key.firstSeen = at
        key.lastSeen = at
        value[name] = key; forgotten.remove(name); changed()
    }
    func forget(name: String) {
        onMain()
        let name = name.lowercased()
        value.removeValue(forKey: name)
        if parent != nil { forgotten.insert(name) }
        changed()
    }
}
