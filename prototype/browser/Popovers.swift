// Popovers: identity (how this site was verified), connection log, downloads, bookmark editor.
import Cocoa
import WebKit

/// A Firefox-style drop-down panel: a borderless child window under its anchor, kept inside the parent window,
/// closed by Escape, a click elsewhere, or the parent losing focus.
final class DropPanel: NSObject, NSWindowDelegate {
    private final class KeyPanel: NSPanel {
        var onCancel: (() -> Void)?
        override var canBecomeKey: Bool { true }
        override func cancelOperation(_ sender: Any?) { onCancel?() }
    }
    private let panel: KeyPanel
    private weak var parent: NSWindow?
    private(set) var isShown = false
    var onClose: (() -> Void)?

    enum Align { case leading, trailing }

    init(_ view: NSView, from anchor: NSView, align: Align) {
        panel = KeyPanel(contentRect: .zero, styleMask: [.borderless], backing: .buffered, defer: true)
        super.init()
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = true
        panel.isReleasedWhenClosed = false
        panel.delegate = self
        panel.onCancel = { [weak self] in self?.close() }
        let bg = FillView(Theme.popover)
        bg.wantsLayer = true
        bg.layer?.cornerRadius = 12
        bg.layer?.masksToBounds = true
        bg.layer?.borderWidth = 1
        bg.layer?.borderColor = NSColor.black.withAlphaComponent(0.12).cgColor
        view.translatesAutoresizingMaskIntoConstraints = false
        bg.addSubview(view)
        NSLayoutConstraint.activate([
            view.leadingAnchor.constraint(equalTo: bg.leadingAnchor), view.trailingAnchor.constraint(equalTo: bg.trailingAnchor),
            view.topAnchor.constraint(equalTo: bg.topAnchor), view.bottomAnchor.constraint(equalTo: bg.bottomAnchor),
        ])
        panel.contentView = bg
        guard let win = anchor.window else { return }
        parent = win
        bg.layoutSubtreeIfNeeded()
        let size = view.fittingSize
        let a = win.convertToScreen(anchor.convert(anchor.bounds, to: nil))
        var x = align == .leading ? a.minX - 4 : a.maxX - size.width + 4
        let frame = win.frame
        x = min(max(x, frame.minX + 8), frame.maxX - size.width - 8)
        panel.setFrame(NSRect(x: x, y: a.minY - size.height - 6, width: size.width, height: size.height), display: true)
        win.addChildWindow(panel, ordered: .above)
        panel.makeKeyAndOrderFront(nil)
        isShown = true
        NotificationCenter.default.addObserver(self, selector: #selector(parentChanged), name: NSWindow.didMoveNotification, object: win)
        NotificationCenter.default.addObserver(self, selector: #selector(parentChanged), name: NSWindow.didResizeNotification, object: win)
    }

    var window: NSWindow { panel }

    @objc private func parentChanged() { close() }
    func windowDidResignKey(_ n: Notification) {
        // Close when focus goes elsewhere, but not while one of our own sheets/menus is up.
        DispatchQueue.main.async { [weak self] in
            guard let self, self.isShown, !self.panel.isKeyWindow, self.panel.attachedSheet == nil else { return }
            self.close()
        }
    }

    func close() {
        guard isShown else { return }
        isShown = false
        NotificationCenter.default.removeObserver(self)
        parent?.removeChildWindow(panel)
        panel.orderOut(nil)
        if parent?.isVisible == true { parent?.makeKey() }
        onClose?()
    }
}

func showPanel(_ view: NSView, from anchor: NSView, align: DropPanel.Align = .leading) -> DropPanel {
    DropPanel(view, from: anchor, align: align)
}

private func sectionTitle(_ s: String) -> NSTextField {
    let t = label(s.uppercased(), size: 10.5, weight: .semibold, color: Theme.dim)
    t.attributedStringValue = NSAttributedString(string: s.uppercased(), attributes: [.kern: 0.6, .font: NSFont.systemFont(ofSize: 10.5, weight: .semibold), .foregroundColor: Theme.dim])
    return t
}

private func divider(_ width: CGFloat) -> NSView {
    let v = FillView(Theme.separator)
    v.heightAnchor.constraint(equalToConstant: 1).isActive = true
    v.widthAnchor.constraint(equalToConstant: width).isActive = true
    return v
}

/// A check-mark step in the "how this was verified" list.
private func step(_ ok: Bool, _ head: String, _ body: String, width: CGFloat) -> NSView {
    let ic = NSImageView(image: symbol(ok ? "checkmark.circle.fill" : "xmark.octagon.fill", 14, .semibold) ?? NSImage())
    ic.contentTintColor = ok ? Theme.verified : Theme.warning
    ic.translatesAutoresizingMaskIntoConstraints = false
    ic.setContentHuggingPriority(.required, for: .horizontal)
    let h = label(head, size: 12.5, weight: .semibold)
    let b = wrapping(body, size: 11.5, color: Theme.dim, width: width - 26)
    let text = vstack([h, b], spacing: 2)
    let row = NSStackView(views: [ic, text])
    row.orientation = .horizontal
    row.alignment = .top
    row.spacing = 8
    return row
}

// MARK: - Identity

struct IdentityInfo {
    var state: IdentityState
    var url: URL?
    var site: VerifiedSite?
    var known: KnownKey?
    /// An srn host served through the temporary .site table (Core.swift siteAliases): the URL host and what was checked.
    var alias: (host: String, target: String)?
    /// Certificate facts for an https page.
    var tls: TLSInfo?
    var firstVisit: Bool
    var pending: PendingKeyChange?
    var summary: ConnectionLog.Summary
    var bridgeFailure: String?
    var nameMode: String?
}

/// Text form of the identity panel (used by the view and by the live self-test).
func identityLines(_ i: IdentityInfo) -> (title: String, lines: [String]) {
    switch i.state {
    case .verified:
        guard let v = i.site else { return ("Verified", []) }
        var lines: [String] = []
        if let a = i.alias {
            lines.append("Alias: \(a.host) is not on chain yet; SRN Browser's built-in table maps it to \(isRawID(a.target) ? "server key " + a.target : "the name " + a.target)")
        }
        if let n = v.name { lines.append("Name: \(n) (owner on chain, signed record)") }
        lines.append("Server id: \(v.peer ?? "not reported by the bridge")")
        lines.append("Session: \(v.session)")
        lines.append("Protocol: \(suite)")
        if let m = i.nameMode, v.name != nil { lines.append("Chain view: \(m)") }
        if let a = i.alias { return ("\(a.host): \(isRawID(a.target) ? "server key" : a.target) verified over SRN", lines) }
        return (v.name.map { "\($0) is verified over SRN" } ?? "This server is verified over SRN", lines)
    case .keyChanged:
        let p = i.pending
        return ("\(p?.name ?? "This name") changed its server key", ["Was: \(p?.previousID ?? "?")", "Now: \(p?.newID ?? "?")", "Nothing from the new server was shown."])
    case .offline:
        return ("SRN is offline", [i.bridgeFailure ?? "The SRN bridge is not running."])
    case .connecting:
        return ("Connecting over SRN…", ["Running the post-quantum handshake with the server named in the address."])
    case .notFound:
        return ("No site at this address", [i.url?.absoluteString ?? "", "No SRN record answers for this name or address. Nothing was loaded."])
    case .notVerified:
        return ("Not verified", [i.url?.absoluteString ?? "", "The server did not prove the identity in this address, so nothing it sent was shown."])
    case .wallet:
        return ("Lattice wallet", ["This page is built into SRN Browser. Its chain data comes from the pinned node."])
    case .start:
        return ("SRN Browser", ["Open a site name like post.site, a 52-character server key, or a web address like example.com. Seed: \(Settings.shared.seedAddr)"])
    case .tls, .tlsMixed:
        var lines: [String] = []
        if let t = i.tls {
            lines.append("Site: \(t.host)")
            if let s = t.subject { lines.append("Certificate: \(s)" + (t.issuer.map { ", issued by \($0)" } ?? "")) }
            if let k = t.key { lines.append("Certificate key: \(k)") }
        }
        lines.append(tlsNote)
        if i.state == .tlsMixed { lines.append("Part of this page was loaded without encryption.") }
        return (i.state == .tls ? "Classical TLS connection (https)" : "Partly secure (https)", lines)
    case .notSecure:
        return ("Not secure (plain http)", [i.url?.absoluteString ?? "", "Nothing on this page is encrypted. Anyone on the network path can read and change it. You chose to continue over http."])
    case .httpBlocked:
        return ("Plain http was not loaded", [i.url?.absoluteString ?? "", "SRN Browser opens web sites over https only, and this site did not answer over https."])
    case .webFailed:
        return ("This page could not be loaded", [i.url?.absoluteString ?? "", "The site could not be reached, or its certificate was not accepted."])
    }
}

/// The identity note for https pages. Honest about what WebKit can and cannot tell us.
let tlsNote = "Not post-quantum and not SRN: the site's identity rests on a certificate authority's classical signature (RSA or ECDSA). "
    + "The key exchange may include a post-quantum part if macOS and the server both support it; SRN Browser cannot see which one was used."

/// "fmmh 6wc6 om52 …": 4-character groups, the way people compare keys.
func groupedKey(_ id: String) -> String {
    stride(from: 0, to: id.count, by: 4).map { o -> String in
        let a = id.index(id.startIndex, offsetBy: o), b = id.index(a, offsetBy: 4, limitedBy: id.endIndex) ?? id.endIndex
        return String(id[a..<b])
    }.joined(separator: " ")
}

private func countRow(_ symbolName: String, _ color: NSColor, _ text: String) -> NSView {
    let ic = NSImageView(image: symbol(symbolName, 12, .semibold) ?? NSImage())
    ic.contentTintColor = color
    ic.translatesAutoresizingMaskIntoConstraints = false
    ic.widthAnchor.constraint(equalToConstant: 16).isActive = true
    return hstack([ic, label(text, size: 12.5)], spacing: 6)
}

private func smallButton(_ title: String, _ target: AnyObject, _ action: Selector) -> NSButton {
    let b = NSButton(title: title, target: target, action: action)
    b.bezelStyle = .rounded
    b.controlSize = .regular
    return b
}

final class IdentityView: NSView {
    var onShowLog: (() -> Void)?
    private let width: CGFloat = 360

    init(_ i: IdentityInfo) {
        super.init(frame: .zero)
        let text = identityLines(i)
        var views: [NSView] = []

        let iconView = NSImageView()
        iconView.translatesAutoresizingMaskIntoConstraints = false
        iconView.widthAnchor.constraint(equalToConstant: 28).isActive = true
        iconView.heightAnchor.constraint(equalToConstant: 28).isActive = true
        let sub: String
        switch i.state {
        case .verified:
            iconView.image = srnMark.map { m -> NSImage in let c = m.copy() as! NSImage; c.size = NSSize(width: 28, height: 28); return tinted(c, Theme.verified, "Verified") }
            if let a = i.alias {
                sub = "\(a.host) is not on chain yet. SRN Browser opened it at " + (isRawID(a.target) ? "a server key from its built-in table, and the server proved that key." : "the name \(a.target) from its built-in table; that name's record and server key were checked.")
            } else {
                sub = i.site?.name != nil ? "Name, record and server key all checked." : "The address is the server's key, and the server proved it."
            }
        case .tls, .tlsMixed:
            iconView.image = symbol(i.state == .tls ? "lock.fill" : "lock.trianglebadge.exclamationmark", 20, .regular)
            iconView.contentTintColor = i.state == .tls ? Theme.dim : Theme.caution
            sub = "A classical web page, not an SRN site."
        case .notSecure, .httpBlocked:
            iconView.image = symbol("lock.slash", 20, .regular); iconView.contentTintColor = Theme.warning
            sub = text.lines.last ?? ""
        case .webFailed:
            iconView.image = symbol("exclamationmark.circle", 20, .regular); iconView.contentTintColor = Theme.dim
            sub = text.lines.last ?? ""
        case .keyChanged:
            iconView.image = symbol("key.slash", 20, .semibold); iconView.contentTintColor = Theme.warning
            sub = "SRN Browser stopped before loading anything."
        case .notVerified, .offline:
            iconView.image = symbol("exclamationmark.triangle.fill", 20, .semibold); iconView.contentTintColor = Theme.warning
            sub = text.lines.last ?? ""
        case .notFound:
            iconView.image = symbol("questionmark.circle", 20, .regular); iconView.contentTintColor = Theme.dim
            sub = text.lines.last ?? ""
        default:
            iconView.image = symbol("network", 20); iconView.contentTintColor = Theme.dim
            sub = text.lines.first ?? ""
        }
        let head = label(text.title, size: 15, weight: .semibold)
        head.lineBreakMode = .byTruncatingMiddle
        head.widthAnchor.constraint(lessThanOrEqualToConstant: width - 40).isActive = true
        let top = NSStackView(views: [iconView, vstack([head, wrapping(sub, size: 12, color: Theme.dim, width: width - 40)], spacing: 2)])
        top.alignment = .top
        top.spacing = 10
        views.append(top)

        if i.state == .verified, let v = i.site {
            views.append(divider(width))
            views.append(sectionTitle("How it was verified"))
            if let a = i.alias {
                views.append(step(true, "Built-in alias (temporary)", "\(a.host) → \(isRawID(a.target) ? groupedKey(String(a.target.prefix(12))) + "…" : a.target), from SRN Browser's own table until the name is registered.", width: width))
            }
            if let n = v.name {
                let where_ = i.nameMode.map { $0.lowercased().hasPrefix("spv") ? "proven against the chain's headers (SPV)" : "read from the pinned chain node" } ?? "read from the chain"
                views.append(step(true, "Owner on chain", "“\(n)” is registered on chain; ownership \(where_).", width: width))
                views.append(step(true, "Signed record", "The owner signed a fresh record naming this server key.", width: width))
            } else {
                views.append(step(true, "Address is the key", "No name lookup: the address is the server id.", width: width))
            }
            views.append(step(true, "Post-quantum handshake", "The server proved it holds the key (ML-KEM-1024, ML-DSA-65). No certificate authority.", width: width))

            views.append(divider(width))
            let copy = smallButton("Copy", CopyTarget.shared, #selector(CopyTarget.copy(_:)))
            copy.identifier = .init(v.peer ?? "")
            copy.setAccessibilityLabel("Copy server id")
            let idHead = NSStackView(views: [sectionTitle("Server key"), NSView(), copy])
            idHead.widthAnchor.constraint(equalToConstant: width).isActive = true
            views.append(idHead)
            views.append(wrapping(groupedKey(v.peer ?? "not reported"), size: 12.5, color: Theme.text, width: width, mono: true))

            for (k, v, mono) in [("Key history", keyHistory(i), false), ("Session", v.session, true),
                                 ("Protocol", "SRN/0.1 · ML-KEM-1024 · ML-DSA-65 · AES-256-GCM", false)] {
                let key = label(k, size: 12, color: Theme.dim)
                key.widthAnchor.constraint(equalToConstant: 80).isActive = true
                let row = NSStackView(views: [key, wrapping(v, size: 12, width: width - 92, mono: mono)])
                row.alignment = .firstBaseline
                row.spacing = 12
                views.append(row)
            }

            views.append(divider(width))
            let s = i.summary
            let sent = s.total - s.blocked
            var rows: [NSView] = [countRow("checkmark.circle.fill", Theme.verified, "\(s.verified) of \(sent) request\(sent == 1 ? "" : "s") loaded, verified over SRN")]
            if s.blocked > 0 { rows.append(countRow("nosign", Theme.dim, "\(s.blocked) non-SRN request\(s.blocked == 1 ? "" : "s") blocked before loading")) }
            views.append(vstack(rows, spacing: 4))
            let logBtn = smallButton("Show Connection Log", self, #selector(showLog))
            views.append(logBtn)
        } else if i.state == .tls || i.state == .tlsMixed {
            views.append(divider(width))
            views.append(sectionTitle("Connection"))
            if let t = i.tls {
                var rows: [(String, String)] = [("Site", t.host)]
                if let s = t.subject { rows.append(("Certificate", s)) }
                if let s = t.issuer { rows.append(("Issued by", s)) }
                if let k = t.key { rows.append(("Key", k)) }
                for (k, v) in rows {
                    let key = label(k, size: 12, color: Theme.dim)
                    key.widthAnchor.constraint(equalToConstant: 80).isActive = true
                    let row = NSStackView(views: [key, wrapping(v, size: 12, width: width - 92)])
                    row.alignment = .firstBaseline
                    row.spacing = 12
                    views.append(row)
                }
            }
            views.append(step(false, "Not post-quantum", tlsNote, width: width))
            if i.state == .tlsMixed { views.append(step(false, "Mixed content", "Part of this page was loaded without encryption.", width: width)) }
        } else if i.state == .keyChanged, let p = i.pending {
            views.append(divider(width))
            views.append(sectionTitle("Was"))
            views.append(wrapping(groupedKey(p.previousID), size: 12.5, color: Theme.dim, width: width, mono: true))
            views.append(sectionTitle("Now"))
            views.append(wrapping(groupedKey(p.newID), size: 12.5, color: Theme.warning, width: width, mono: true))
        } else if [.notVerified, .offline, .notFound].contains(i.state), i.url != nil {
            views.append(divider(width))
            views.append(smallButton("Connection Log", self, #selector(showLog)))
        }

        let s = vstack(views, spacing: 10, insets: NSEdgeInsets(top: 16, left: 16, bottom: 16, right: 16))
        addSubview(s)
        NSLayoutConstraint.activate([
            s.leadingAnchor.constraint(equalTo: leadingAnchor), s.trailingAnchor.constraint(equalTo: trailingAnchor),
            s.topAnchor.constraint(equalTo: topAnchor), s.bottomAnchor.constraint(equalTo: bottomAnchor),
            widthAnchor.constraint(equalToConstant: width + 32),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    private func keyHistory(_ i: IdentityInfo) -> String {
        guard i.site?.name != nil else { return "The address is the key; it cannot change." }
        guard let k = i.known else { return "First visit: this key is now remembered." }
        let df = DateFormatter(); df.dateStyle = .medium; df.timeStyle = .none
        let since = "Same key since \(df.string(from: k.firstSeen))"
        return k.previousIDs.isEmpty ? since + "." : since + "; you accepted \(k.previousIDs.count) earlier key change\(k.previousIDs.count == 1 ? "" : "s")."
    }

    @objc private func showLog() { onShowLog?() }
}

final class CopyTarget: NSObject {
    static let shared = CopyTarget()
    @objc func copy(_ sender: NSButton) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(sender.identifier?.rawValue ?? "", forType: .string)
        let old = sender.title
        sender.title = "Copied"
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.2) { sender.title = old }
    }
}

// MARK: - Connection log

/// A table cell whose content is vertically centred in the row.
private func centered(_ v: NSView, align: NSTextAlignment = .left) -> NSView {
    let c = NSTableCellView()
    v.translatesAutoresizingMaskIntoConstraints = false
    c.addSubview(v)
    NSLayoutConstraint.activate([
        v.centerYAnchor.constraint(equalTo: c.centerYAnchor),
        v.leadingAnchor.constraint(equalTo: c.leadingAnchor, constant: 2),
        v.trailingAnchor.constraint(equalTo: c.trailingAnchor, constant: -4),
    ])
    (v as? NSTextField)?.alignment = align
    return c
}

final class ConnectionLogView: NSView, NSTableViewDataSource, NSTableViewDelegate {
    private let log: ConnectionLog
    private let table = NSTableView()
    private let summary = NSTextField(wrappingLabelWithString: "")
    private let badge = NSImageView()
    private var rows: [ConnectionEntry] = []
    private var tableHeight: NSLayoutConstraint!
    private let width: CGFloat = 640

    init(log: ConnectionLog) {
        self.log = log
        super.init(frame: .zero)
        let title = label("Connection log", size: 15, weight: .semibold)
        summary.font = .systemFont(ofSize: 12.5)
        summary.preferredMaxLayoutWidth = width - 140
        badge.translatesAutoresizingMaskIntoConstraints = false
        badge.widthAnchor.constraint(equalToConstant: 22).isActive = true
        badge.heightAnchor.constraint(equalToConstant: 22).isActive = true
        let clear = smallButton("Clear", self, #selector(clearLog))
        let head = NSStackView(views: [badge, vstack([title, summary], spacing: 2), NSView(), clear])
        head.alignment = .centerY
        head.spacing = 10
        head.translatesAutoresizingMaskIntoConstraints = false

        for (id, t, w) in [("o", "", 24.0), ("m", "Method", 56.0), ("u", "Address", 210.0), ("s", "Result", 74.0), ("b", "Size", 70.0), ("d", "Time", 62.0), ("p", "Proof", 80.0)] {
            let c = NSTableColumn(identifier: .init(id))
            c.title = t
            c.width = w
            c.minWidth = id == "o" ? 24 : 40
            if id == "b" || id == "d" { c.headerCell.alignment = .right }
            table.addTableColumn(c)
        }
        table.rowHeight = 24
        table.style = .plain
        table.usesAlternatingRowBackgroundColors = false
        table.gridStyleMask = .solidHorizontalGridLineMask
        table.gridColor = Theme.separator
        table.backgroundColor = .clear
        table.dataSource = self
        table.delegate = self
        table.columnAutoresizingStyle = .lastColumnOnlyAutoresizingStyle
        let scroll = NSScrollView()
        scroll.documentView = table
        scroll.hasVerticalScroller = true
        scroll.borderType = .noBorder
        scroll.drawsBackground = false
        scroll.translatesAutoresizingMaskIntoConstraints = false
        let foot = wrapping("Each request goes to SRN Browser's private bridge, which answers only after a post-quantum handshake with the server named in the address. Non-SRN requests (http, https, ws, wss) never leave the browser; they are listed as blocked.",
                            size: 11.5, color: Theme.dim, width: width)
        let s = vstack([head, scroll, foot], spacing: 10, insets: NSEdgeInsets(top: 16, left: 16, bottom: 14, right: 16))
        addSubview(s)
        tableHeight = scroll.heightAnchor.constraint(equalToConstant: 120)
        NSLayoutConstraint.activate([
            s.leadingAnchor.constraint(equalTo: leadingAnchor), s.trailingAnchor.constraint(equalTo: trailingAnchor),
            s.topAnchor.constraint(equalTo: topAnchor), s.bottomAnchor.constraint(equalTo: bottomAnchor),
            head.widthAnchor.constraint(equalToConstant: width),
            scroll.widthAnchor.constraint(equalToConstant: width), tableHeight,
        ])
        NotificationCenter.default.addObserver(self, selector: #selector(reload), name: .connectionLogChanged, object: log)
        reload()
    }
    required init?(coder: NSCoder) { fatalError() }
    deinit { NotificationCenter.default.removeObserver(self) }

    @objc private func clearLog() { log.clear() }

    private static func isBlocked(_ e: ConnectionEntry) -> Bool { e.outcome == .blockedClassical || e.outcome == .blockedNavigation }

    @objc func reload() {
        rows = log.entries.reversed()
        table.reloadData()
        tableHeight.constant = min(320, CGFloat(max(rows.count, 1)) * (table.rowHeight + table.intercellSpacing.height) + 28)
        let s = log.summary
        let failed = s.failed > 0
        badge.image = !failed ? srnMark.map { m -> NSImage in let c = m.copy() as! NSImage; c.size = NSSize(width: 22, height: 22); return tinted(c, Theme.verified, "All over SRN") }
                              : symbol("exclamationmark.triangle.fill", 18, .semibold)
        badge.contentTintColor = failed ? Theme.warning : nil
        let sent = s.total - s.blocked
        var parts = ["\(s.verified) of \(sent) request\(sent == 1 ? "" : "s") verified over SRN"]
        if s.blocked > 0 { parts.append("\(s.blocked) non-SRN blocked") }
        if s.failed > 0 { parts.append("\(s.failed) failed verification") }
        summary.stringValue = parts.joined(separator: " · ")
        summary.textColor = failed ? Theme.warning : Theme.text
    }

    func numberOfRows(in t: NSTableView) -> Int { rows.count }

    func tableView(_ t: NSTableView, viewFor c: NSTableColumn?, row: Int) -> NSView? {
        guard let c else { return nil }
        let e = rows[row]
        let blocked = Self.isBlocked(e)
        if c.identifier.rawValue == "o" {
            let iv = NSImageView()
            let (sym, color): (String, NSColor) = {
                switch e.outcome {
                case .verified: return ("checkmark.circle.fill", Theme.verified)
                case .blockedClassical, .blockedNavigation: return ("nosign", Theme.dim)
                case .openedExternally: return ("arrow.up.forward.square", Theme.dim)
                case .openedWebTab: return ("plus.square.on.square", Theme.dim)
                case .keyChanged: return ("key.slash", Theme.warning)
                case .nameNotFound, .rejected, .bridgeError, .invalidAddress: return ("xmark.octagon.fill", Theme.warning)
                }
            }()
            iv.image = symbol(sym, 11, .semibold, e.outcome.rawValue)
            iv.contentTintColor = color
            iv.toolTip = e.outcome.rawValue + (e.detail.map { ": " + $0 } ?? "")
            return centered(iv, align: .center)
        }
        var text: String
        var color = Theme.text
        var mono = false
        var align = NSTextAlignment.left
        switch c.identifier.rawValue {
        case "m": text = blocked ? (e.outcome == .blockedNavigation ? "NAV" : "—") : e.method; color = Theme.dim
        case "u":
            text = e.url.hasPrefix("srn://") ? displayAddress(e.url) : e.url
            mono = true
            if blocked { color = Theme.dim }
        case "s":
            switch e.outcome {
            case .blockedClassical, .blockedNavigation: text = "Blocked"; color = Theme.dim
            case .openedExternally: text = "Opened outside"; color = Theme.dim
            case .openedWebTab: text = "New web tab"; color = Theme.dim
            case .keyChanged: text = "Key changed"; color = Theme.warning
            default: text = e.status.map(String.init) ?? "—"; if e.outcome != .verified { color = Theme.warning }
            }
        case "b": text = e.bytes > 0 ? byteString(Int64(e.bytes)) : "—"; color = Theme.dim; align = .right
        case "d": text = e.duration.map { String(format: "%.0f ms", $0 * 1000) } ?? "—"; color = Theme.dim; align = .right
        default:
            if let n = e.name { text = n } else if let p = e.peer { text = shortID(p) } else { text = "—" }
            mono = true
            color = e.outcome == .verified ? Theme.verified : Theme.dim
        }
        let f = NSTextField(labelWithString: text)
        f.font = mono ? .monospacedSystemFont(ofSize: 11.5, weight: .regular) : .monospacedDigitSystemFont(ofSize: 12, weight: .regular)
        f.textColor = color
        f.lineBreakMode = c.identifier.rawValue == "u" ? .byTruncatingMiddle : .byTruncatingTail
        f.toolTip = c.identifier.rawValue == "u" ? e.url + (e.detail.map { "\n" + $0 } ?? "") : nil
        return centered(f, align: align)
    }
}

// MARK: - Downloads

final class DownloadsView: NSView {
    private let store: DownloadStore
    private let list = NSStackView()
    private let width: CGFloat = 380

    init(store: DownloadStore) {
        self.store = store
        super.init(frame: .zero)
        let title = label("Downloads", size: 15, weight: .semibold)
        let clear = NSButton(title: "Clear", target: self, action: #selector(clearFinished))
        clear.bezelStyle = .rounded
        clear.controlSize = .small
        let head = NSStackView(views: [title, NSView(), clear])
        head.translatesAutoresizingMaskIntoConstraints = false
        list.orientation = .vertical
        list.alignment = .leading
        list.spacing = 2
        list.translatesAutoresizingMaskIntoConstraints = false
        let s = vstack([head, list], spacing: 10, insets: NSEdgeInsets(top: 14, left: 14, bottom: 14, right: 14))
        addSubview(s)
        NSLayoutConstraint.activate([
            s.leadingAnchor.constraint(equalTo: leadingAnchor), s.trailingAnchor.constraint(equalTo: trailingAnchor),
            s.topAnchor.constraint(equalTo: topAnchor), s.bottomAnchor.constraint(equalTo: bottomAnchor),
            head.widthAnchor.constraint(equalToConstant: width), list.widthAnchor.constraint(equalToConstant: width),
        ])
        NotificationCenter.default.addObserver(self, selector: #selector(reload), name: .storeChanged, object: store)
        reload()
    }
    required init?(coder: NSCoder) { fatalError() }
    deinit { NotificationCenter.default.removeObserver(self) }

    @objc private func clearFinished() { store.clearFinished() }

    @objc func reload() {
        list.arrangedSubviews.forEach { $0.removeFromSuperview() }
        let items = Array(store.all.prefix(8))
        if items.isEmpty {
            list.addArrangedSubview(wrapping("No downloads yet. Files a site sends as downloads are saved to your Downloads folder, still only over SRN.", size: 12, color: Theme.dim, width: width))
            return
        }
        for r in items { list.addArrangedSubview(row(r)) }
    }

    private func row(_ r: DownloadRecord) -> NSView {
        let icon = NSImageView(image: r.path.map { NSWorkspace.shared.icon(forFile: $0) } ?? (symbol("doc", 20) ?? NSImage()))
        icon.translatesAutoresizingMaskIntoConstraints = false
        icon.widthAnchor.constraint(equalToConstant: 28).isActive = true
        icon.heightAnchor.constraint(equalToConstant: 28).isActive = true
        let name = label(r.filename, size: 12.5, weight: .medium)
        name.lineBreakMode = .byTruncatingMiddle
        name.widthAnchor.constraint(lessThanOrEqualToConstant: width - 110).isActive = true
        let status: String
        var color = Theme.dim
        switch r.state {
        case .inProgress: status = r.bytesExpected > 0 ? "\(byteString(r.bytesReceived)) of \(byteString(r.bytesExpected))" : byteString(r.bytesReceived)
        case .finished: status = "\(byteString(r.bytesReceived)) · from \(displayAddress(r.sourceURL))"
        case .failed: status = "Failed: \(r.error ?? "unknown error")"; color = Theme.warning
        case .cancelled: status = "Cancelled"
        }
        let st = label(status, size: 11, color: color)
        st.lineBreakMode = .byTruncatingMiddle
        st.widthAnchor.constraint(lessThanOrEqualToConstant: width - 110).isActive = true
        var textViews: [NSView] = [name, st]
        if r.state == .inProgress {
            let bar = NSProgressIndicator()
            bar.style = .bar
            bar.controlSize = .small
            bar.isIndeterminate = r.bytesExpected <= 0
            bar.minValue = 0
            bar.maxValue = Double(max(1, r.bytesExpected))
            bar.doubleValue = Double(r.bytesReceived)
            if bar.isIndeterminate { bar.startAnimation(nil) }
            bar.widthAnchor.constraint(equalToConstant: width - 110).isActive = true
            textViews.insert(bar, at: 1)
        }
        let text = vstack(textViews, spacing: 2)
        let id = r.id
        let btn: ChromeButton
        switch r.state {
        case .inProgress: btn = ChromeButton(symbolName: "xmark.circle", tip: "Cancel", target: nil, action: nil)
        case .finished: btn = ChromeButton(symbolName: "magnifyingglass.circle", tip: "Show in Finder", target: nil, action: nil)
        default: btn = ChromeButton(symbolName: "trash", tip: "Remove from list", target: nil, action: nil)
        }
        btn.contentTintColor = Theme.dim
        let handler = BlockTarget { [weak self] in
            switch r.state {
            case .inProgress: DownloadManager.shared.cancel(id: id)
            case .finished: DownloadManager.shared.reveal(id: id)
            default: self?.store.remove(id: id)
            }
        }
        btn.target = handler
        btn.action = #selector(BlockTarget.fire)
        objc_setAssociatedObject(btn, &BlockTarget.key, handler, .OBJC_ASSOCIATION_RETAIN)
        let row = NSStackView(views: [icon, text, NSView(), btn])
        row.alignment = .centerY
        row.spacing = 10
        row.edgeInsets = NSEdgeInsets(top: 6, left: 4, bottom: 6, right: 0)
        row.widthAnchor.constraint(equalToConstant: width).isActive = true
        if r.state == .finished {
            let click = NSClickGestureRecognizer(target: handler, action: #selector(BlockTarget.fireOpen))
            click.numberOfClicksRequired = 2
            handler.open = { DownloadManager.shared.open(id: id) }
            row.addGestureRecognizer(click)
        }
        return row
    }
}

final class BlockTarget: NSObject {
    static var key = 0
    let f: () -> Void
    var open: (() -> Void)?
    init(_ f: @escaping () -> Void) { self.f = f }
    @objc func fire() { f() }
    @objc func fireOpen() { open?() }
}

// MARK: - Bookmark editor (the star)

final class BookmarkEditView: NSView {
    init(store: BookmarkStore, bookmark: Bookmark, isNew: Bool, close: @escaping () -> Void) {
        super.init(frame: .zero)
        let title = label(isNew ? "Bookmark added" : "Edit bookmark", size: 14, weight: .semibold)
        let nameField = NSTextField(string: bookmark.title)
        nameField.widthAnchor.constraint(equalToConstant: 260).isActive = true
        let inBar = NSButton(checkboxWithTitle: "Show in bookmarks bar", target: nil, action: nil)
        inBar.state = bookmark.inBar ? .on : .off
        let addr = label(displayAddress(bookmark.url), size: 11, color: Theme.dim, mono: true)
        addr.lineBreakMode = .byTruncatingMiddle
        addr.widthAnchor.constraint(lessThanOrEqualToConstant: 260).isActive = true
        let remove = NSButton(title: "Remove", target: nil, action: nil)
        remove.bezelStyle = .rounded
        let done = NSButton(title: "Done", target: nil, action: nil)
        done.bezelStyle = .rounded
        done.keyEquivalent = "\r"
        let save = BlockTarget {
            var b = bookmark
            b.title = nameField.stringValue.isEmpty ? bookmark.title : nameField.stringValue
            b.inBar = inBar.state == .on
            store.update(b)
            close()
        }
        let del = BlockTarget { store.remove(id: bookmark.id); close() }
        done.target = save; done.action = #selector(BlockTarget.fire)
        remove.target = del; remove.action = #selector(BlockTarget.fire)
        objc_setAssociatedObject(self, &BlockTarget.key, [save, del], .OBJC_ASSOCIATION_RETAIN)
        let buttons = NSStackView(views: [remove, NSView(), done])
        buttons.widthAnchor.constraint(equalToConstant: 260).isActive = true
        let s = vstack([title, nameField, addr, inBar, buttons], spacing: 10, insets: NSEdgeInsets(top: 14, left: 14, bottom: 14, right: 14))
        addSubview(s)
        NSLayoutConstraint.activate([
            s.leadingAnchor.constraint(equalTo: leadingAnchor), s.trailingAnchor.constraint(equalTo: trailingAnchor),
            s.topAnchor.constraint(equalTo: topAnchor), s.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }
}
