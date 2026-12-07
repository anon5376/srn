// The tab strip drawn in the title bar: select, close, reorder by drag, middle-click close, new tab.
import Cocoa

protocol TabStripDelegate: AnyObject {
    func stripSelect(_ index: Int)
    func stripClose(_ index: Int)
    func stripMove(from: Int, to: Int)
    func stripNewTab()
}

struct TabItemModel: Equatable {
    var title: String
    var identity: IdentityState
    var isLoading: Bool
}

final class TabItemView: NSView {
    weak var strip: TabStripView?
    let icon = NSImageView()
    let spinner = NSProgressIndicator()
    let title = NSTextField(labelWithString: "")
    let close = ChromeButton(symbolName: "xmark", tip: "Close tab", target: nil, action: nil, size: 9)
    var selected = false { didSet { needsDisplay = true; updateClose() } }
    private var hovering = false { didSet { needsDisplay = true; updateClose() } }
    private var tracking: NSTrackingArea?
    var model = TabItemModel(title: "", identity: .start, isLoading: false) { didSet { apply() } }
    private var iconLeading: NSLayoutConstraint!

    override init(frame: NSRect) {
        super.init(frame: frame)
        wantsLayer = true
        icon.translatesAutoresizingMaskIntoConstraints = false
        icon.imageScaling = .scaleProportionallyDown
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isDisplayedWhenStopped = false
        spinner.translatesAutoresizingMaskIntoConstraints = false
        title.font = .systemFont(ofSize: 12)
        title.lineBreakMode = .byTruncatingTail
        title.translatesAutoresizingMaskIntoConstraints = false
        title.cell?.truncatesLastVisibleLine = true
        close.target = self
        close.action = #selector(closeClicked)
        close.cornerRadius = 4
        close.contentTintColor = Theme.dim
        [icon, spinner, title, close].forEach(addSubview)
        iconLeading = icon.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 10)
        NSLayoutConstraint.activate([
            iconLeading,
            icon.centerYAnchor.constraint(equalTo: centerYAnchor),
            icon.widthAnchor.constraint(equalToConstant: 16), icon.heightAnchor.constraint(equalToConstant: 16),
            spinner.centerXAnchor.constraint(equalTo: icon.centerXAnchor), spinner.centerYAnchor.constraint(equalTo: icon.centerYAnchor),
            spinner.widthAnchor.constraint(equalToConstant: 14), spinner.heightAnchor.constraint(equalToConstant: 14),
            title.leadingAnchor.constraint(equalTo: icon.trailingAnchor, constant: 7),
            title.centerYAnchor.constraint(equalTo: centerYAnchor),
            title.trailingAnchor.constraint(lessThanOrEqualTo: close.leadingAnchor, constant: -2),
            close.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -6),
            close.centerYAnchor.constraint(equalTo: centerYAnchor),
            close.widthAnchor.constraint(equalToConstant: 18), close.heightAnchor.constraint(equalToConstant: 18),
        ])
        title.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        setAccessibilityRole(.radioButton)
    }
    required init?(coder: NSCoder) { fatalError() }

    private func apply() {
        title.stringValue = model.title
        toolTip = model.title
        setAccessibilityLabel(model.title)
        if model.isLoading { spinner.startAnimation(nil); icon.isHidden = true } else { spinner.stopAnimation(nil); icon.isHidden = false }
        switch model.identity {
        case .verified: icon.image = srnMark.map { tinted($0, Theme.verified, "Verified over SRN") }
        case .notVerified, .offline: icon.image = symbol("exclamationmark.triangle.fill", 11, .regular, "Not verified"); icon.contentTintColor = Theme.warning
        case .keyChanged: icon.image = symbol("key.slash", 11, .semibold, "Key changed"); icon.contentTintColor = Theme.warning
        case .notFound: icon.image = symbol("questionmark.circle", 12, .regular, "Not found"); icon.contentTintColor = Theme.dim
        case .wallet: icon.image = symbol("wallet.pass", 11, .regular, nil); icon.contentTintColor = Theme.dim
        case .start, .connecting: icon.image = symbol("square.grid.2x2", 11, .regular, nil); icon.contentTintColor = Theme.dim
        case .tls: icon.image = symbol("globe", 11.5, .regular, "Web page (https)"); icon.contentTintColor = Theme.dim
        case .tlsMixed: icon.image = symbol("globe", 11.5, .regular, "Partly secure web page"); icon.contentTintColor = Theme.caution
        case .notSecure, .httpBlocked: icon.image = symbol("lock.slash", 11, .regular, "Not secure"); icon.contentTintColor = Theme.warning
        case .webFailed: icon.image = symbol("exclamationmark.circle", 11.5, .regular, "Could not load"); icon.contentTintColor = Theme.dim
        }
    }

    private func updateClose() {
        close.isHidden = !(selected || hovering) || bounds.width < 70
        title.isHidden = bounds.width < 52
        let lead = bounds.width < 44 ? max(2, (bounds.width - 16) / 2) : 10
        if iconLeading.constant != lead { iconLeading.constant = lead }
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let t = tracking { removeTrackingArea(t) }
        tracking = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeInActiveApp, .inVisibleRect], owner: self)
        addTrackingArea(tracking!)
    }
    override func mouseEntered(with e: NSEvent) { hovering = true }
    override func mouseExited(with e: NSEvent) { hovering = false }
    override var mouseDownCanMoveWindow: Bool { false }
    /// A click on a tab of a background window selects that tab right away (instead of only activating the window).
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
    override func layout() { super.layout(); updateClose() }

    override func draw(_ r: NSRect) {
        let rect = bounds.insetBy(dx: 2, dy: 4)
        let path = NSBezierPath(roundedRect: rect, xRadius: 7, yRadius: 7)
        if selected {
            NSGraphicsContext.saveGraphicsState()
            let sh = NSShadow()
            sh.shadowColor = NSColor.black.withAlphaComponent(effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? 0.5 : 0.16)
            sh.shadowBlurRadius = 3
            sh.shadowOffset = NSSize(width: 0, height: -1)
            sh.set()
            ((strip?.isPrivate ?? false) ? Theme.toolbarPrivate : Theme.toolbar).setFill()
            path.fill()
            NSGraphicsContext.restoreGraphicsState()
        } else if hovering {
            Theme.hover.setFill()
            path.fill()
        }
    }

    @objc private func closeClicked() { strip?.closeItem(self) }

    override func mouseDown(with e: NSEvent) { strip?.trackDrag(self, e) }
    override func otherMouseUp(with e: NSEvent) { if e.buttonNumber == 2 { strip?.closeItem(self) } }
}

final class TabStripView: NSView {
    weak var delegate: TabStripDelegate?
    private(set) var items: [TabItemView] = []
    let newTab = ChromeButton(symbolName: "plus", tip: "New tab (⌘T)", target: nil, action: nil, size: 13)
    let privateBadge = NSImageView()
    /// Shown when the tabs no longer fit at their minimum width: a menu of every tab.
    let overflow = ChromeButton(symbolName: "chevron.down", tip: "All tabs", target: nil, action: nil, size: 11)
    private var firstVisible = 0
    var leadingInset: CGFloat = 80 { didSet { needsLayout = true } }
    var isPrivate = false { didSet { privateBadge.isHidden = !isPrivate; needsDisplay = true } }
    var selectedIndex = 0 { didSet { for (i, v) in items.enumerated() { v.selected = i == selectedIndex }; needsLayout = true } }
    private var dragging: TabItemView?

    override init(frame: NSRect) {
        super.init(frame: frame)
        translatesAutoresizingMaskIntoConstraints = false
        newTab.target = self
        newTab.action = #selector(newTabClicked)
        newTab.translatesAutoresizingMaskIntoConstraints = true
        privateBadge.image = symbol("eyeglasses", 15, .medium, "Private window")
        privateBadge.contentTintColor = Theme.privateTint
        privateBadge.toolTip = "Private window: history, downloads and new keys stay in memory"
        privateBadge.isHidden = true
        overflow.target = self
        overflow.action = #selector(showAllTabs)
        overflow.translatesAutoresizingMaskIntoConstraints = true
        overflow.isHidden = true
        addSubview(newTab)
        addSubview(overflow)
        addSubview(privateBadge)
    }
    required init?(coder: NSCoder) { fatalError() }

    override var mouseDownCanMoveWindow: Bool { true }

    override func draw(_ r: NSRect) {
        (isPrivate ? Theme.stripPrivate : Theme.strip).setFill()
        bounds.fill()
    }

    func setItems(_ models: [TabItemModel], selected: Int) {
        while items.count < models.count {
            let v = TabItemView(frame: .zero)
            v.strip = self
            addSubview(v, positioned: .below, relativeTo: newTab)
            items.append(v)
        }
        while items.count > models.count { items.removeLast().removeFromSuperview() }
        for (v, m) in zip(items, models) where v.model != m { v.model = m }
        selectedIndex = selected
        needsLayout = true
    }

    func update(_ index: Int, _ m: TabItemModel) {
        guard items.indices.contains(index), items[index].model != m else { return }
        items[index].model = m
    }

    private static let minTab: CGFloat = 24
    private var trailing: CGFloat { (isPrivate ? 30 : 0) + 8 }
    private var avail: CGFloat { bounds.width - leadingInset - trailing - 36 }
    /// How many tabs fit; fewer than items.count means overflow (the rest are reached through the menu).
    private var visibleCount: Int {
        let n = items.count
        if CGFloat(n) * Self.minTab <= avail { return n }
        return max(1, Int((avail - 30) / Self.minTab))
    }
    var tabWidth: CGFloat {
        let n = visibleCount
        let room = n < items.count ? avail - 30 : avail
        return max(Self.minTab, min(240, room / CGFloat(max(1, n))))
    }
    private func slotX(_ i: Int) -> CGFloat { leadingInset + CGFloat(i - firstVisible) * tabWidth }

    override func layout() {
        super.layout()
        let n = visibleCount
        // Keep the selected tab inside the visible range.
        if selectedIndex < firstVisible { firstVisible = selectedIndex }
        if selectedIndex >= firstVisible + n { firstVisible = selectedIndex - n + 1 }
        firstVisible = max(0, min(firstVisible, items.count - n))
        let w = tabWidth
        for (i, v) in items.enumerated() where v !== dragging {
            let shown = i >= firstVisible && i < firstVisible + n
            v.isHidden = !shown
            if shown { v.frame = NSRect(x: slotX(i), y: 0, width: w, height: bounds.height) }
        }
        let overflowing = n < items.count
        overflow.isHidden = !overflowing
        let end = min(slotX(firstVisible + n), bounds.width - trailing - 34 - (overflowing ? 30 : 0))
        newTab.frame = NSRect(x: end + 2, y: (bounds.height - 28) / 2, width: 28, height: 28)
        overflow.frame = NSRect(x: bounds.width - trailing - 28, y: (bounds.height - 26) / 2, width: 26, height: 26)
        privateBadge.frame = NSRect(x: bounds.width - 32, y: (bounds.height - 20) / 2, width: 22, height: 20)
    }

    @objc private func showAllTabs() {
        let m = NSMenu()
        for (i, v) in items.enumerated() {
            let it = NSMenuItem(title: String(v.model.title.prefix(60)), action: #selector(pickTab(_:)), keyEquivalent: "")
            it.target = self
            it.tag = i
            it.state = i == selectedIndex ? .on : .off
            m.addItem(it)
        }
        m.popUp(positioning: nil, at: NSPoint(x: overflow.frame.minX, y: overflow.frame.minY), in: self)
    }
    @objc private func pickTab(_ sender: NSMenuItem) { delegate?.stripSelect(sender.tag) }

    func closeItem(_ v: TabItemView) { if let i = items.firstIndex(of: v) { delegate?.stripClose(i) } }
    @objc private func newTabClicked() { delegate?.stripNewTab() }

    /// Click selects; dragging more than 4 pt reorders, with the other tabs sliding into place.
    func trackDrag(_ v: TabItemView, _ down: NSEvent) {
        guard let start = items.firstIndex(of: v), let win = window else { return }
        delegate?.stripSelect(start)
        let x0 = convert(down.locationInWindow, from: nil).x
        let offset = x0 - v.frame.minX
        var moved = false
        var index = start
        while let e = win.nextEvent(matching: [.leftMouseDragged, .leftMouseUp]) {
            if e.type == .leftMouseUp { break }
            let x = convert(e.locationInWindow, from: nil).x
            if !moved && abs(x - x0) < 4 { continue }
            if !moved { moved = true; dragging = v; addSubview(v, positioned: .above, relativeTo: nil) }
            let lastVisible = min(items.count, firstVisible + visibleCount) - 1
            let maxX = slotX(lastVisible)
            v.frame.origin.x = min(max(leadingInset, x - offset), maxX)
            let target = max(firstVisible, min(lastVisible, firstVisible + Int(((v.frame.midX - leadingInset) / tabWidth).rounded(.down))))
            if target != index {
                items.remove(at: index)
                items.insert(v, at: target)
                index = target
                NSAnimationContext.runAnimationGroup { ctx in
                    ctx.duration = 0.15
                    for (i, o) in items.enumerated() where o !== v {
                        o.animator().frame = NSRect(x: slotX(i), y: 0, width: tabWidth, height: bounds.height)
                    }
                }
            }
        }
        dragging = nil
        if moved {
            NSAnimationContext.runAnimationGroup { ctx in
                ctx.duration = 0.12
                v.animator().frame = NSRect(x: slotX(index), y: 0, width: tabWidth, height: bounds.height)
            }
            if index != start {
                // Undo the local reorder; the owner reorders its model and calls setItems.
                items.remove(at: index)
                items.insert(v, at: start)
                delegate?.stripMove(from: start, to: index)
            }
        }
    }

    override func mouseDown(with e: NSEvent) {
        if e.clickCount == 2 {
            // Double-click on the empty strip: like a title bar (zoom), Firefox opens a tab; we follow macOS.
            window?.performZoom(nil)
        } else {
            window?.performDrag(with: e)
        }
    }
}
