// Library windows: searchable history, bookmarks manager, and settings.
import Cocoa

private func libraryWindow(_ title: String, size: NSSize, autosave: String) -> NSWindow {
    let w = NSWindow(contentRect: NSRect(origin: .zero, size: size), styleMask: [.titled, .closable, .resizable, .miniaturizable], backing: .buffered, defer: false)
    w.title = title
    w.isReleasedWhenClosed = false
    w.center()
    w.setFrameAutosaveName(autosave)
    return w
}

private func column(_ id: String, _ title: String, _ width: CGFloat, editable: Bool = false) -> NSTableColumn {
    let c = NSTableColumn(identifier: .init(id))
    c.title = title
    c.width = width
    c.isEditable = editable
    return c
}

private func scrolled(_ t: NSTableView) -> NSScrollView {
    let s = NSScrollView()
    s.documentView = t
    s.hasVerticalScroller = true
    s.borderType = .noBorder
    s.translatesAutoresizingMaskIntoConstraints = false
    return s
}

private func cell(_ text: String, mono: Bool = false, dim: Bool = false) -> NSTextField {
    let f = NSTextField(labelWithString: text)
    f.font = mono ? .monospacedSystemFont(ofSize: 11, weight: .regular) : .systemFont(ofSize: 12.5)
    f.textColor = dim ? Theme.dim : Theme.text
    f.lineBreakMode = .byTruncatingMiddle
    return f
}

// MARK: - History

final class HistoryWindowController: NSWindowController, NSTableViewDataSource, NSTableViewDelegate, NSSearchFieldDelegate {
    static var shared: HistoryWindowController?
    private let table = NSTableView()
    private let search = NSSearchField()
    private let count = label("", size: 11.5, color: Theme.dim)
    private var rows: [HistoryEntry] = []
    var onOpen: ((URL) -> Void)?
    let store: HistoryStore

    static func show(store: HistoryStore, open: @escaping (URL) -> Void) {
        // One window per store: a private window's history must never show up in a normal window's History.
        if let s = shared, s.store !== store { s.close(); shared = nil }
        let c = shared ?? HistoryWindowController(store: store)
        shared = c
        c.onOpen = open
        c.reload()
        c.showWindow(nil)
        c.window?.makeKeyAndOrderFront(nil)
        c.window?.makeFirstResponder(c.search)
    }

    init(store: HistoryStore) {
        self.store = store
        super.init(window: libraryWindow("History", size: NSSize(width: 760, height: 520), autosave: "SRNHistory"))
        search.placeholderString = "Search history"
        search.delegate = self
        search.translatesAutoresizingMaskIntoConstraints = false
        let clear = NSPopUpButton(frame: .zero, pullsDown: true)
        clear.addItem(withTitle: "Clear History")
        for (t, secs) in [("Last hour", 3600.0), ("Today", -1.0), ("Everything", 0)] {
            let i = NSMenuItem(title: t, action: #selector(clearHistory(_:)), keyEquivalent: "")
            i.target = self
            i.tag = Int(secs)
            clear.menu?.addItem(i)
        }
        clear.translatesAutoresizingMaskIntoConstraints = false
        for c in [column("t", "Title", 260), column("u", "Address", 280), column("d", "Last visited", 130), column("n", "Visits", 50)] { table.addTableColumn(c) }
        table.style = .inset
        table.usesAlternatingRowBackgroundColors = true
        table.allowsMultipleSelection = true
        table.dataSource = self
        table.delegate = self
        table.doubleAction = #selector(openSelected)
        table.target = self
        let menu = NSMenu()
        menu.addItem(withTitle: "Open", action: #selector(openSelected), keyEquivalent: "").target = self
        menu.addItem(withTitle: "Copy Address", action: #selector(copyAddress), keyEquivalent: "").target = self
        menu.addItem(.separator())
        menu.addItem(withTitle: "Delete", action: #selector(deleteSelected), keyEquivalent: "").target = self
        table.menu = menu
        let scroll = scrolled(table)
        let top = hstack([search, count, NSView(), clear], spacing: 10)
        let root = NSView()
        root.addSubview(top)
        root.addSubview(scroll)
        NSLayoutConstraint.activate([
            top.leadingAnchor.constraint(equalTo: root.leadingAnchor, constant: 14), top.trailingAnchor.constraint(equalTo: root.trailingAnchor, constant: -14),
            top.topAnchor.constraint(equalTo: root.topAnchor, constant: 12), search.widthAnchor.constraint(equalToConstant: 300),
            scroll.leadingAnchor.constraint(equalTo: root.leadingAnchor), scroll.trailingAnchor.constraint(equalTo: root.trailingAnchor),
            scroll.topAnchor.constraint(equalTo: top.bottomAnchor, constant: 10), scroll.bottomAnchor.constraint(equalTo: root.bottomAnchor),
        ])
        window?.contentView = root
        NotificationCenter.default.addObserver(self, selector: #selector(reload), name: .storeChanged, object: store)
    }
    required init?(coder: NSCoder) { fatalError() }

    @objc func reload() {
        rows = store.search(search.stringValue)
        table.reloadData()
        count.stringValue = "\(rows.count) page\(rows.count == 1 ? "" : "s")"
    }
    func controlTextDidChange(_ n: Notification) { reload() }

    @objc private func clearHistory(_ sender: NSMenuItem) {
        switch sender.tag {
        case 0: store.clear(since: nil)
        case -1: store.clear(since: Calendar.current.startOfDay(for: Date()))
        default: store.clear(since: Date().addingTimeInterval(-Double(sender.tag)))
        }
    }
    @objc private func openSelected() {
        let idx = table.clickedRow >= 0 && !table.selectedRowIndexes.contains(table.clickedRow) ? IndexSet([table.clickedRow]) : table.selectedRowIndexes
        for i in idx where rows.indices.contains(i) { if let u = URL(string: rows[i].url) { onOpen?(u) } }
    }
    @objc private func copyAddress() {
        let urls = table.selectedRowIndexes.compactMap { rows.indices.contains($0) ? rows[$0].url : nil }
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(urls.joined(separator: "\n"), forType: .string)
    }
    @objc private func deleteSelected() {
        for i in table.selectedRowIndexes.reversed() where rows.indices.contains(i) { store.remove(url: rows[i].url) }
    }
    override func keyDown(with e: NSEvent) {
        if e.keyCode == 51 || e.keyCode == 117 { deleteSelected() } else { super.keyDown(with: e) }
    }

    func numberOfRows(in t: NSTableView) -> Int { rows.count }
    func tableView(_ t: NSTableView, viewFor c: NSTableColumn?, row: Int) -> NSView? {
        let e = rows[row]
        switch c?.identifier.rawValue {
        case "t": return cell(e.title.isEmpty ? displayAddress(e.url) : e.title)
        case "u": return cell(displayAddress(e.url), mono: true, dim: true)
        case "d":
            let df = DateFormatter(); df.dateStyle = .short; df.timeStyle = .short; df.doesRelativeDateFormatting = true
            return cell(df.string(from: e.lastVisit), dim: true)
        default: return cell("\(e.visitCount)", dim: true)
        }
    }
}

// MARK: - Bookmarks manager

final class BookmarksWindowController: NSWindowController, NSTableViewDataSource, NSTableViewDelegate, NSSearchFieldDelegate, NSTextFieldDelegate {
    static var shared: BookmarksWindowController?
    private let table = NSTableView()
    private let search = NSSearchField()
    private var rows: [Bookmark] = []
    private let store: BookmarkStore
    var onOpen: ((URL) -> Void)?
    private static let dragType = NSPasteboard.PasteboardType("local.srn.bookmark")

    static func show(store: BookmarkStore, open: @escaping (URL) -> Void) {
        let c = shared ?? BookmarksWindowController(store: store)
        shared = c
        c.onOpen = open
        c.reload()
        c.showWindow(nil)
        c.window?.makeKeyAndOrderFront(nil)
    }

    init(store: BookmarkStore) {
        self.store = store
        super.init(window: libraryWindow("Bookmarks", size: NSSize(width: 720, height: 480), autosave: "SRNBookmarks"))
        search.placeholderString = "Search bookmarks"
        search.delegate = self
        search.translatesAutoresizingMaskIntoConstraints = false
        for c in [column("t", "Name", 240, editable: true), column("u", "Address", 320, editable: true), column("b", "In bar", 60)] { table.addTableColumn(c) }
        table.style = .inset
        table.usesAlternatingRowBackgroundColors = true
        table.dataSource = self
        table.delegate = self
        table.target = self
        table.doubleAction = #selector(openSelected)
        table.registerForDraggedTypes([Self.dragType])
        let menu = NSMenu()
        menu.addItem(withTitle: "Open", action: #selector(openSelected), keyEquivalent: "").target = self
        menu.addItem(withTitle: "Delete", action: #selector(deleteSelected), keyEquivalent: "").target = self
        table.menu = menu
        let hint = label("Double-click to open · edit a name or address in place · drag to reorder", size: 11.5, color: Theme.dim)
        let del = NSButton(title: "Delete", target: self, action: #selector(deleteSelected))
        del.bezelStyle = .rounded
        let top = hstack([search, hint, NSView(), del], spacing: 10)
        let scroll = scrolled(table)
        let root = NSView()
        root.addSubview(top)
        root.addSubview(scroll)
        NSLayoutConstraint.activate([
            top.leadingAnchor.constraint(equalTo: root.leadingAnchor, constant: 14), top.trailingAnchor.constraint(equalTo: root.trailingAnchor, constant: -14),
            top.topAnchor.constraint(equalTo: root.topAnchor, constant: 12), search.widthAnchor.constraint(equalToConstant: 240),
            scroll.leadingAnchor.constraint(equalTo: root.leadingAnchor), scroll.trailingAnchor.constraint(equalTo: root.trailingAnchor),
            scroll.topAnchor.constraint(equalTo: top.bottomAnchor, constant: 10), scroll.bottomAnchor.constraint(equalTo: root.bottomAnchor),
        ])
        window?.contentView = root
        NotificationCenter.default.addObserver(self, selector: #selector(reload), name: .storeChanged, object: store)
    }
    required init?(coder: NSCoder) { fatalError() }

    @objc func reload() {
        rows = search.stringValue.isEmpty ? store.all : store.search(search.stringValue)
        table.reloadData()
    }
    func controlTextDidChange(_ n: Notification) { if (n.object as? NSSearchField) === search { reload() } }

    @objc private func openSelected() {
        let i = table.clickedRow >= 0 ? table.clickedRow : table.selectedRow
        if rows.indices.contains(i), let u = URL(string: rows[i].url) { onOpen?(u) }
    }
    @objc private func deleteSelected() {
        let i = table.clickedRow >= 0 ? table.clickedRow : table.selectedRow
        if rows.indices.contains(i) { store.remove(id: rows[i].id) }
    }
    @objc private func toggleBar(_ sender: NSButton) {
        let i = table.row(for: sender)
        guard rows.indices.contains(i) else { return }
        var b = rows[i]
        b.inBar = sender.state == .on
        store.update(b)
    }

    func numberOfRows(in t: NSTableView) -> Int { rows.count }
    func tableView(_ t: NSTableView, viewFor c: NSTableColumn?, row: Int) -> NSView? {
        let b = rows[row]
        switch c?.identifier.rawValue {
        case "b":
            let cb = NSButton(checkboxWithTitle: "", target: self, action: #selector(toggleBar(_:)))
            cb.state = b.inBar ? .on : .off
            return cb
        case "u":
            let f = NSTextField(string: b.url)
            f.isBordered = false; f.drawsBackground = false
            f.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
            f.identifier = .init("u"); f.delegate = self; f.tag = row
            return f
        default:
            let f = NSTextField(string: b.title)
            f.isBordered = false; f.drawsBackground = false
            f.identifier = .init("t"); f.delegate = self; f.tag = row
            return f
        }
    }

    func controlTextDidEndEditing(_ n: Notification) {
        guard let f = n.object as? NSTextField, f !== search, rows.indices.contains(f.tag) else { return }
        var b = rows[f.tag]
        if f.identifier?.rawValue == "u" {
            // srn or https (as the address bar opens them); plain http bookmarks are not created here.
            guard let u = SuggestionEngine.normalize(f.stringValue), u.scheme == "srn" || u.scheme == "https" else { NSSound.beep(); f.stringValue = b.url; return }
            b.url = u.absoluteString
        } else {
            b.title = f.stringValue
        }
        store.update(b)
    }

    func tableView(_ t: NSTableView, pasteboardWriterForRow row: Int) -> NSPasteboardWriting? {
        guard search.stringValue.isEmpty else { return nil }
        let item = NSPasteboardItem()
        item.setString(rows[row].id.uuidString, forType: Self.dragType)
        return item
    }
    func tableView(_ t: NSTableView, validateDrop info: NSDraggingInfo, proposedRow row: Int, proposedDropOperation op: NSTableView.DropOperation) -> NSDragOperation {
        op == .above ? .move : []
    }
    func tableView(_ t: NSTableView, acceptDrop info: NSDraggingInfo, row: Int, dropOperation: NSTableView.DropOperation) -> Bool {
        guard let s = info.draggingPasteboard.string(forType: Self.dragType), let id = UUID(uuidString: s),
              let from = rows.firstIndex(where: { $0.id == id }) else { return false }
        store.move(id: id, to: from < row ? row - 1 : row)
        return true
    }
}

// MARK: - Settings

final class SettingsWindowController: NSWindowController {
    static var shared: SettingsWindowController?
    private let seed = NSTextField(), seedID = NSTextField(), bridgePath = NSTextField(), homepage = NSTextField()
    private let walletDirectory = NSTextField(), walletLimit = NSTextField()
    private let inspector = NSButton(checkboxWithTitle: "Allow Web Inspector (Develop menu and “Inspect Element”)", target: nil, action: nil)
    private let barToggle = NSButton(checkboxWithTitle: "Show bookmarks bar", target: nil, action: nil)
    private let errors = label("", size: 11.5, color: Theme.warning)
    private let status = label("", size: 11.5, color: Theme.dim)
    private let statusDot = NSImageView()

    static func show() {
        let c = shared ?? SettingsWindowController()
        shared = c
        c.load()
        c.showWindow(nil)
        c.window?.makeKeyAndOrderFront(nil)
    }

    init() {
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 600, height: 470), styleMask: [.titled, .closable], backing: .buffered, defer: false)
        w.title = "SRN Browser Settings"
        w.isReleasedWhenClosed = false
        w.center()
        super.init(window: w)
        for (f, ph) in [(seed, defaultSeed), (seedID, defaultSeedID), (bridgePath, "bundled srn (recommended)"), (homepage, "start page")] {
            f.placeholderString = ph
            f.translatesAutoresizingMaskIntoConstraints = false
            f.widthAnchor.constraint(equalToConstant: 420).isActive = true
        }
        seedID.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
        bridgePath.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
        let choose = NSButton(title: "Choose…", target: self, action: #selector(chooseBridge))
        choose.bezelStyle = .rounded
        let pathRow = hstack([bridgePath, choose])
        let chooseKeys = NSButton(title: "Choose…", target: self, action: #selector(chooseWalletFolder))
        let walletRow = hstack([walletDirectory, chooseKeys])
        walletDirectory.setContentHuggingPriority(.defaultLow, for: .horizontal)
        bridgePath.widthAnchor.constraint(equalToConstant: 330).isActive = false
        func rl(_ s: String) -> NSTextField { let l = label(s, size: 13); l.alignment = .right; return l }
        func hint(_ s: String) -> NSTextField { label(s, size: 11, color: Theme.dim) }
        let grid = NSGridView(views: [
            [rl("Seed"), seed], [NSGridCell.emptyContentView, hint("DHT seed host:port. Names and server ids are found through it.")],
            [rl("Seed id"), seedID], [NSGridCell.emptyContentView, hint("The seed's root id (64 hex). The bridge only trusts a seed that proves this id.")],
            [rl("Bridge"), pathRow], [NSGridCell.emptyContentView, hint("The srn binary that runs the post-quantum handshakes. Leave empty for the bundled one.")],
            [rl("Wallet keys folder"), walletRow], [rl("Send limit incl. fee (LTX)"), walletLimit],
            [rl("Homepage"), homepage], [NSGridCell.emptyContentView, hint("A site name, srn or https address (default srn://main.site), or empty for the start page.")],
            [NSGridCell.emptyContentView, barToggle], [NSGridCell.emptyContentView, inspector],
        ])
        grid.rowSpacing = 6
        grid.columnSpacing = 12
        grid.column(at: 0).xPlacement = .trailing
        grid.translatesAutoresizingMaskIntoConstraints = false
        for r in [1, 3, 5, 9] { grid.row(at: r).bottomPadding = 6 }
        statusDot.translatesAutoresizingMaskIntoConstraints = false
        let apply = NSButton(title: "Apply", target: self, action: #selector(apply))
        apply.bezelStyle = .rounded
        apply.keyEquivalent = "\r"
        let reset = NSButton(title: "Defaults", target: self, action: #selector(resetDefaults))
        reset.bezelStyle = .rounded
        let bottom = hstack([statusDot, status, NSView(), reset, apply], spacing: 8)
        let s = vstack([grid, errors, bottom], spacing: 12, insets: NSEdgeInsets(top: 20, left: 20, bottom: 18, right: 20))
        w.contentView = s
        bottom.widthAnchor.constraint(equalTo: s.widthAnchor, constant: -40).isActive = true
        NotificationCenter.default.addObserver(self, selector: #selector(updateStatus), name: .bridgeChanged, object: nil)
    }
    required init?(coder: NSCoder) { fatalError() }

    func load() {
        let s = Settings.shared
        seed.stringValue = s.seedAddr == defaultSeed ? "" : s.seedAddr
        seedID.stringValue = s.seedID == defaultSeedID ? "" : s.seedID
        bridgePath.stringValue = s.bridgePath
        walletDirectory.placeholderString = "~/srn-friend/keys"
        walletDirectory.stringValue = s.walletDirectory
        walletLimit.stringValue = s.walletLimit
        homepage.stringValue = s.homepage
        inspector.state = s.inspectorEnabled ? .on : .off
        barToggle.state = s.showBookmarksBar ? .on : .off
        errors.stringValue = ""
        updateStatus()
    }

    @objc func updateStatus() {
        let b = Bridge.shared
        let (sym, color, text): (String, NSColor, String) = {
            switch b.state {
            case .ready(let port): return ("circle.fill", Theme.verified, "Bridge running on 127.0.0.1:\(port)" + (b.nameMode.map { " · names: \($0)" } ?? ""))
            case .starting: return ("circle.dotted", Theme.dim, "Bridge starting…")
            case .restarting(let r, let t): return ("arrow.triangle.2.circlepath", Theme.caution, "Bridge restarting in \(Int(t.rounded(.up))) s: \(r)")
            case .failed(let r): return ("xmark.circle.fill", Theme.warning, "Bridge failed: \(r)")
            case .stopped: return ("circle", Theme.dim, "Bridge stopped")
            }
        }()
        statusDot.image = symbol(sym, 10, .bold)
        statusDot.contentTintColor = color
        status.stringValue = text
        status.lineBreakMode = .byTruncatingTail
    }

    @objc private func chooseBridge() {
        let p = NSOpenPanel()
        p.canChooseFiles = true
        p.canChooseDirectories = false
        p.message = "Choose an srn binary (it runs the bridge)"
        if p.runModal() == .OK, let u = p.url { bridgePath.stringValue = u.path }
    }

    @objc private func chooseWalletFolder() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.message = "Choose the folder containing your local wallet keys."
        if panel.runModal() == .OK, let url = panel.url { walletDirectory.stringValue = url.path }
    }

    @objc private func resetDefaults() {
        walletDirectory.stringValue = ""; walletLimit.stringValue = "10"
        seed.stringValue = ""; seedID.stringValue = ""; bridgePath.stringValue = ""; homepage.stringValue = ""
    }

    @objc private func apply() {
        let seedV = seed.stringValue.trimmingCharacters(in: .whitespaces).isEmpty ? defaultSeed : seed.stringValue.trimmingCharacters(in: .whitespaces)
        let idV = seedID.stringValue.trimmingCharacters(in: .whitespaces).isEmpty ? defaultSeedID : seedID.stringValue.trimmingCharacters(in: .whitespaces).lowercased()
        let pathV = bridgePath.stringValue.trimmingCharacters(in: .whitespaces)
        let homeV = homepage.stringValue.trimmingCharacters(in: .whitespaces)
        let folder = (walletDirectory.stringValue as NSString).expandingTildeInPath
        guard folder.isEmpty || folder.hasPrefix("/") else { errors.stringValue = "Enter an absolute wallet folder."; return }
        guard let limit = WalletTransfer.units(walletLimit.stringValue), limit > 0 else {
            errors.stringValue = "Enter a positive send limit with up to eight decimal places."; return
        }
        let problems = [Settings.validateSeed(seedV), Settings.validateSeedID(idV), Settings.validateBridgePath(pathV), Settings.validateHomepage(homeV)].compactMap { $0 }
        if !problems.isEmpty { errors.stringValue = problems.joined(separator: "  ·  "); NSSound.beep(); return }
        errors.stringValue = ""
        let s = Settings.shared
        s.walletDirectory = folder
        s.walletLimit = walletLimit.stringValue
        if s.seedAddr != seedV { s.seedAddr = seedV }
        if s.seedID != idV { s.seedID = idV }
        if s.bridgePath != pathV { s.bridgePath = pathV }
        if s.homepage != homeV { s.homepage = homeV }
        if s.inspectorEnabled != (inspector.state == .on) { s.inspectorEnabled = inspector.state == .on }
        if s.showBookmarksBar != (barToggle.state == .on) { s.showBookmarksBar = barToggle.state == .on }
    }
}
