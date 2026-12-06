// The smart address bar: identity button, trimmed srn:// address, inline autofill, suggestions popup,
// bookmark star and a load-progress line.
import Cocoa

protocol AddressBarDelegate: AnyObject {
    func addressBarCommit(_ text: String, suggestion: Suggestion?)
    func addressBarIdentityClicked(_ sender: NSView)
    func addressBarStarClicked(_ sender: NSView)
    func addressBarSuggestions(for text: String) -> [Suggestion]
    func addressBarAutofill(for text: String) -> String?
    /// The URL this text opens (the same resolver as Enter: it knows the profile's srn hosts).
    func addressBarResolve(_ text: String) -> URL?
    func addressBarDidCancel()
}

/// Address field that hides "srn://" while not editing and shows the full URL while focused
/// (so select-all + copy, or a drag of the selection, gives the full srn:// URL).
final class AddressField: NSTextField {
    var fullURL = "" { didSet { if currentEditor() == nil { stringValue = trim(fullURL) } } }
    /// The profile's srn hosts, so an https page on one of those names keeps "https://" visible.
    var knownSRN: () -> Set<String> = { [] }
    func trim(_ s: String) -> String { displayAddress(s, knownSRN: s.hasPrefix("https://") ? knownSRN() : []) }
    var onFocus: ((Bool) -> Void)?

    override func becomeFirstResponder() -> Bool {
        stringValue = fullURL
        let ok = super.becomeFirstResponder()
        if ok { currentEditor()?.selectAll(nil); onFocus?(true) }
        return ok
    }

    override func textDidEndEditing(_ n: Notification) {
        super.textDidEndEditing(n) // sends the action (go) first, with the typed text
        stringValue = trim(fullURL)
        onFocus?(false)
    }
}

final class AddressBarView: NSView, NSTextFieldDelegate {
    weak var delegate: AddressBarDelegate?
    let field = AddressField()
    let identity = ChromeButton(frame: .zero)
    let star = ChromeButton(symbolName: "star", tip: "Bookmark this page (⌘D)", target: nil, action: nil, size: 13)
    let zoomLabel = ChromeButton(frame: .zero)
    private let privatePill = NSTextField(labelWithString: "Private")
    var isPrivate = false { didSet { privatePill.isHidden = !isPrivate } }
    private let progress = CALayer()
    private var focused = false { didSet { needsDisplay = true } }
    private let popup = SuggestionsPopup()
    private var lastTyped = ""
    /// True once the user typed in the focused field; until then navigation updates the text (Firefox's userTypedValue).
    private(set) var userEdited = false
    private var suppressAutofill = false

    override init(frame: NSRect) {
        super.init(frame: frame)
        translatesAutoresizingMaskIntoConstraints = false
        wantsLayer = true
        field.isBordered = false
        field.drawsBackground = false
        field.focusRingType = .none
        field.font = .systemFont(ofSize: 13.5)
        field.placeholderString = "Site name, server key or web address"
        field.lineBreakMode = .byTruncatingTail
        field.cell?.isScrollable = true
        field.cell?.wraps = false
        field.delegate = self
        field.target = self
        field.action = #selector(commit)
        field.translatesAutoresizingMaskIntoConstraints = false
        field.onFocus = { [weak self] f in self?.focused = f; self?.userEdited = false; if !f { self?.popup.close() } }
        field.setAccessibilityLabel("Address")

        identity.imagePosition = .imageLeading
        identity.font = .systemFont(ofSize: 12, weight: .semibold)
        identity.target = self
        identity.action = #selector(identityClicked)
        identity.cornerRadius = 5
        identity.setContentHuggingPriority(.required, for: .horizontal)
        identity.setContentCompressionResistancePriority(.required, for: .horizontal)

        star.target = self
        star.action = #selector(starClicked)
        star.cornerRadius = 5
        zoomLabel.font = .monospacedDigitSystemFont(ofSize: 11, weight: .medium)
        zoomLabel.isHidden = true
        zoomLabel.cornerRadius = 5
        zoomLabel.toolTip = "Reset zoom (⌘0)"
        zoomLabel.action = #selector(BrowserWindow.actualSize)

        privatePill.font = .systemFont(ofSize: 11, weight: .semibold)
        privatePill.textColor = Theme.privateTint
        privatePill.wantsLayer = true
        privatePill.isHidden = true
        privatePill.setContentHuggingPriority(.required, for: .horizontal)
        privatePill.setAccessibilityLabel("Private window")
        let row = hstack([identity, field, privatePill, zoomLabel, star], spacing: 4)
        addSubview(row)
        NSLayoutConstraint.activate([
            row.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 3),
            row.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -3),
            row.centerYAnchor.constraint(equalTo: centerYAnchor),
            identity.heightAnchor.constraint(equalToConstant: 26),
            star.widthAnchor.constraint(equalToConstant: 26), star.heightAnchor.constraint(equalToConstant: 26),
            zoomLabel.heightAnchor.constraint(equalToConstant: 22),
            heightAnchor.constraint(equalToConstant: 32),
        ])
        field.setContentHuggingPriority(.defaultLow, for: .horizontal)
        progress.backgroundColor = NSColor.controlAccentColor.cgColor
        progress.cornerRadius = 1
        layer?.addSublayer(progress)
        popup.onPick = { [weak self] s in self?.pick(s) }
    }
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }

    override func draw(_ r: NSRect) {
        let path = NSBezierPath(roundedRect: bounds.insetBy(dx: 0.5, dy: 0.5), xRadius: 8, yRadius: 8)
        (focused ? Theme.fieldFocus : Theme.field).setFill()
        path.fill()
        if focused {
            Theme.accent.withAlphaComponent(0.85).setStroke()
            path.lineWidth = 1.5
            path.stroke()
        }
    }

    override func viewDidChangeEffectiveAppearance() {
        super.viewDidChangeEffectiveAppearance()
        effectiveAppearance.performAsCurrentDrawingAppearance { self.progress.backgroundColor = NSColor.controlAccentColor.cgColor }
    }

    /// 0...1 while loading, nil when idle.
    func setProgress(_ p: Double?) {
        CATransaction.begin()
        CATransaction.setDisableActions(p == nil || p! < 0.05)
        if let p {
            progress.opacity = 1
            progress.frame = CGRect(x: 8, y: bounds.height - 2.5, width: max(0, (bounds.width - 16) * CGFloat(p)), height: 2)
        } else {
            progress.opacity = 0
        }
        CATransaction.commit()
    }

    func setIdentity(image: NSImage?, title: String, color: NSColor, tip: String) {
        identity.image = image
        identity.title = title
        identity.contentTintColor = color
        identity.attributedTitle = NSAttributedString(string: title, attributes: [.foregroundColor: color, .font: NSFont.systemFont(ofSize: 12, weight: .semibold)])
        identity.imagePosition = title.isEmpty ? .imageOnly : .imageLeading
        identity.toolTip = tip
        identity.setAccessibilityLabel(tip)
        identity.invalidateIntrinsicContentSize()
    }

    func setStarred(_ on: Bool, enabled: Bool) {
        star.image = symbol(on ? "star.fill" : "star", 13, .regular, on ? "Edit bookmark" : "Bookmark this page")
        star.contentTintColor = on ? Theme.accent : Theme.dim
        star.isEnabled = enabled
    }

    func setZoom(_ z: Double) {
        zoomLabel.isHidden = abs(z - 1) < 0.001
        zoomLabel.title = "\(Int((z * 100).rounded()))%"
        zoomLabel.invalidateIntrinsicContentSize()
    }

    /// Shows a new page address; while focused, only if the user has not typed anything yet.
    func showURL(_ url: String) {
        if field.currentEditor() == nil { field.fullURL = url; return }
        guard !userEdited, field.fullURL != url else { return }
        field.fullURL = url
        field.stringValue = url
        field.currentEditor()?.selectAll(nil)
    }

    var isSuggesting: Bool { popup.isVisible }
    var suggestionsWindow: NSWindow? { popup.window }

    // MARK: Typing, autofill and suggestions

    func controlTextDidChange(_ n: Notification) {
        guard let editor = field.currentEditor() else { return }
        let text = field.stringValue
        userEdited = true
        let deleting = text.count < lastTyped.count
        lastTyped = text
        if !deleting, !suppressAutofill, editor.selectedRange.location == (text as NSString).length,
           let full = delegate?.addressBarAutofill(for: text), full.count > text.count, full.lowercased().hasPrefix(text.lowercased()) {
            let typedLen = (text as NSString).length
            field.stringValue = text + String(full.dropFirst(text.count))
            editor.selectedRange = NSRange(location: typedLen, length: (field.stringValue as NSString).length - typedLen)
        }
        refreshSuggestions(text)
    }

    private func refreshSuggestions(_ text: String) {
        var rows = delegate?.addressBarSuggestions(for: text) ?? []
        // With an inline completion, the first row opens what the field now shows (Firefox behaviour).
        let shown = field.stringValue
        if shown != text, let u = delegate?.addressBarResolve(shown), let first = rows.first, first.kind == .go || first.kind == .invalid {
            rows[0] = Suggestion(kind: .go, title: shown, url: u.absoluteString, detail: "")
            rows = [rows[0]] + rows.dropFirst().filter { $0.url != u.absoluteString }
        }
        if rows.isEmpty || text.isEmpty { popup.close(); return }
        popup.show(rows, below: self)
    }

    func control(_ c: NSControl, textView: NSTextView, doCommandBy sel: Selector) -> Bool {
        switch sel {
        case #selector(NSResponder.moveDown(_:)):
            if popup.isVisible { popup.move(1) } else { refreshSuggestions(field.stringValue) }
            return true
        case #selector(NSResponder.moveUp(_:)):
            if popup.isVisible { popup.move(-1); return true }
            return false
        case #selector(NSResponder.cancelOperation(_:)):
            if popup.isVisible { popup.close(); return true }
            field.stringValue = field.fullURL
            window?.makeFirstResponder(nil)
            delegate?.addressBarDidCancel()
            return true
        case #selector(NSResponder.deleteBackward(_:)):
            // Remove the autofilled tail first, like Firefox, instead of deleting a typed character.
            if textView.selectedRange.length > 0, textView.selectedRange.location + textView.selectedRange.length == (textView.string as NSString).length {
                suppressAutofill = true
                textView.deleteBackward(nil)
                suppressAutofill = false
                return true
            }
            return false
        default:
            return false
        }
    }

    @objc private func commit() {
        let chosen = popup.isVisible && popup.userMoved ? popup.selected : nil
        popup.close()
        let text = field.stringValue
        userEdited = false
        if text.isEmpty && chosen == nil { return }
        delegate?.addressBarCommit(text, suggestion: chosen?.kind == .go || chosen?.kind == .invalid ? nil : chosen)
    }

    private func pick(_ s: Suggestion) {
        popup.close()
        delegate?.addressBarCommit(s.url, suggestion: s)
    }

    @objc private func identityClicked() { delegate?.addressBarIdentityClicked(identity) }
    @objc private func starClicked() { delegate?.addressBarStarClicked(star) }
}

// MARK: - Suggestions popup

final class SuggestionRow: NSTableCellView {
    let icon = NSImageView()
    let title = NSTextField(labelWithString: "")
    let detail = NSTextField(labelWithString: "")
    let kind = NSTextField(labelWithString: "")

    init() {
        super.init(frame: .zero)
        icon.translatesAutoresizingMaskIntoConstraints = false
        title.font = .systemFont(ofSize: 13)
        title.lineBreakMode = .byTruncatingTail
        detail.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
        detail.textColor = Theme.dim
        detail.lineBreakMode = .byTruncatingMiddle
        kind.font = .systemFont(ofSize: 11)
        kind.textColor = Theme.dim
        kind.alignment = .right
        kind.widthAnchor.constraint(equalToConstant: 64).isActive = true
        let row = hstack([icon, title, detail, kind], spacing: 8)
        title.setContentCompressionResistancePriority(.defaultLow + 1, for: .horizontal)
        detail.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        kind.setContentHuggingPriority(.required, for: .horizontal)
        kind.setContentCompressionResistancePriority(.required, for: .horizontal)
        addSubview(row)
        NSLayoutConstraint.activate([
            row.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 12),
            row.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -12),
            row.centerYAnchor.constraint(equalTo: centerYAnchor),
            icon.widthAnchor.constraint(equalToConstant: 16), icon.heightAnchor.constraint(equalToConstant: 16),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    func set(_ s: Suggestion) {
        let kindText: String = {
            switch s.kind {
            case .go: return "Open"
            case .history: return "History"
            case .bookmark: return "Bookmark"
            case .name: return "SRN name"
            case .invalid: return ""
            }
        }()
        // The icon says which network a row opens on: the SRN mark for srn rows, a globe for web rows.
        if s.kind == .invalid {
            icon.image = symbol("exclamationmark.circle", 13, .regular, nil)
            icon.contentTintColor = Theme.caution
        } else if s.isSRN, let m = srnMark {
            icon.image = tinted(m, Theme.accent, "SRN")
            icon.contentTintColor = nil
        } else {
            icon.image = symbol("globe", 13, .regular, "Web")
            icon.contentTintColor = Theme.dim
        }
        title.stringValue = s.kind == .go ? displayAddress(s.url) : s.title
        title.textColor = s.kind == .invalid ? Theme.dim : Theme.text
        detail.stringValue = s.kind == .invalid ? s.detail : (s.kind == .go ? s.detail : displayAddress(s.detail))
        detail.font = s.kind == .invalid ? .systemFont(ofSize: 12) : .monospacedSystemFont(ofSize: 11.5, weight: .regular)
        kind.stringValue = kindText
    }
}

final class SuggestionsPopup: NSObject, NSTableViewDataSource, NSTableViewDelegate {
    private(set) var window: NSPanel?
    private let table = NSTableView()
    private var rows: [Suggestion] = []
    /// True once the user moved through the rows with the arrow keys; only then does Enter open the selected row.
    private(set) var userMoved = false
    var onPick: ((Suggestion) -> Void)?
    var isVisible: Bool { window?.isVisible == true && window?.parent != nil }
    var selected: Suggestion? { rows.indices.contains(table.selectedRow) ? rows[table.selectedRow] : nil }

    private func makeWindow() -> NSPanel {
        let p = NSPanel(contentRect: .zero, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: true)
        p.isOpaque = false
        p.backgroundColor = .clear
        p.hasShadow = true
        p.level = .popUpMenu
        let bg = FillView(Theme.popover)
        bg.wantsLayer = true
        bg.layer?.cornerRadius = 10
        bg.layer?.masksToBounds = true
        bg.layer?.borderWidth = 1
        bg.layer?.borderColor = NSColor.black.withAlphaComponent(0.12).cgColor
        let col = NSTableColumn(identifier: .init("s"))
        table.addTableColumn(col)
        table.headerView = nil
        table.rowHeight = 32
        table.intercellSpacing = .zero
        table.backgroundColor = .clear
        table.style = .plain
        table.selectionHighlightStyle = .regular
        table.dataSource = self
        table.delegate = self
        table.target = self
        table.action = #selector(clicked)
        table.refusesFirstResponder = true
        table.translatesAutoresizingMaskIntoConstraints = false
        bg.addSubview(table)
        NSLayoutConstraint.activate([
            table.leadingAnchor.constraint(equalTo: bg.leadingAnchor), table.trailingAnchor.constraint(equalTo: bg.trailingAnchor),
            table.topAnchor.constraint(equalTo: bg.topAnchor, constant: 6), table.bottomAnchor.constraint(equalTo: bg.bottomAnchor, constant: -6),
        ])
        p.contentView = bg
        return p
    }

    func show(_ rows: [Suggestion], below anchor: NSView) {
        guard let parent = anchor.window else { return }
        let w = window ?? makeWindow()
        window = w
        self.rows = rows
        userMoved = false
        table.reloadData()
        let firstSelectable = rows.firstIndex { $0.kind != .invalid } ?? -1
        if firstSelectable >= 0 { table.selectRowIndexes([firstSelectable], byExtendingSelection: false) } else { table.deselectAll(nil) }
        let r = anchor.window!.convertToScreen(anchor.convert(anchor.bounds, to: nil))
        let h = CGFloat(rows.count) * table.rowHeight + 12
        w.setFrame(NSRect(x: r.minX - 6, y: r.minY - h - 4, width: r.width + 12, height: h), display: true)
        if w.parent == nil { parent.addChildWindow(w, ordered: .above) }
        w.orderFront(nil)
    }

    func close() {
        guard let w = window else { return }
        w.parent?.removeChildWindow(w)
        w.orderOut(nil)
    }

    func move(_ d: Int) {
        guard !rows.isEmpty else { return }
        userMoved = true
        var i = table.selectedRow
        repeat { i = (i + d + rows.count) % rows.count } while rows[i].kind == .invalid && rows.contains { $0.kind != .invalid }
        table.selectRowIndexes([i], byExtendingSelection: false)
        table.scrollRowToVisible(i)
    }

    @objc private func clicked() {
        guard rows.indices.contains(table.clickedRow), rows[table.clickedRow].kind != .invalid else { return }
        onPick?(rows[table.clickedRow])
    }

    func numberOfRows(in t: NSTableView) -> Int { rows.count }
    func tableView(_ t: NSTableView, viewFor c: NSTableColumn?, row: Int) -> NSView? {
        let v = (t.makeView(withIdentifier: .init("row"), owner: nil) as? SuggestionRow) ?? {
            let r = SuggestionRow(); r.identifier = .init("row"); return r
        }()
        v.set(rows[row])
        return v
    }
    func tableView(_ t: NSTableView, shouldSelectRow row: Int) -> Bool { rows[row].kind != .invalid }
}
