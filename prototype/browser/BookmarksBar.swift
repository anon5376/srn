// Bookmarks bar: one row of bookmarks under the toolbar, Safari/Firefox-like. Each item is a 16 pt icon (the
// site's own favicon when its page declared one, else the SRN mark for srn or a globe for web) and a short
// label truncated at a fixed width. Items that do not fit go into a "»" menu at the right end. Click opens,
// ⌘-click or middle-click opens in a new tab, drag reorders, right-click gives Open / New Tab / Edit / Delete.
import Cocoa
import WebKit

enum BarMetrics {
    static let height: CGFloat = 30       // the bar (toolbar is 44, its controls 30)
    static let itemHeight: CGFloat = 24
    static let inset: CGFloat = 8         // same leading inset as the toolbar's controls
    static let spacing: CGFloat = 2
    static let padLeading: CGFloat = 7    // puts the first icon's centre on the Back button's centre (8 + 15)
    static let padTrailing: CGFloat = 9
    static let iconGap: CGFloat = 5
    static let maxLabel: CGFloat = 132
    static let chevronWidth: CGFloat = 24
    static let font = NSFont.systemFont(ofSize: 12)
}

/// The icon a bookmark shows: its site's stored favicon, else the SRN mark (srn) or a globe (web), in one
/// opaque mid grey (a translucent tint would turn the mark's solid parts black), never the verified green.
func bookmarkIcon(_ url: String, favicons: FaviconStore) -> NSImage? {
    if let f = favicons.icon(forURL: url) { return f }
    let grey = Theme.dyn(Theme.rgb(0x76767C), Theme.rgb(0xA4A4AC))
    if url.hasPrefix("srn://"), let m = srnMark {
        let c = m.copy() as! NSImage
        c.size = NSSize(width: 14, height: 14)
        let out = NSImage(size: NSSize(width: 16, height: 16), flipped: false) { r in
            tinted(c, grey, "SRN site").draw(in: NSRect(x: 1, y: 1, width: 14, height: 14))
            return true
        }
        out.accessibilityDescription = "SRN site"
        return out
    }
    return symbol("globe", 12.5, .regular, "Web site").map { tinted($0, grey, "Web site") }
}

final class BookmarkItemView: NSView, NSDraggingSource {
    static let dragType = NSPasteboard.PasteboardType("local.srn.bookmark-bar")
    let bookmark: Bookmark
    let iconView = NSImageView()
    let label: NSTextField
    var onOpen: ((_ newTab: Bool) -> Void)?
    var makeMenu: (() -> NSMenu)?
    var hovering = false { didSet { if hovering != oldValue { needsDisplay = true } } }
    private var pressed = false { didSet { if pressed != oldValue { needsDisplay = true } } }
    private var dragging = false { didSet { alphaValue = dragging ? 0.35 : 1 } }
    private var downAt: NSPoint?
    private var tracking: NSTrackingArea?

    init(_ b: Bookmark, icon: NSImage?) {
        bookmark = b
        label = NSTextField(labelWithString: b.title.isEmpty ? displayAddress(b.url) : b.title)
        super.init(frame: .zero)
        label.font = BarMetrics.font
        label.textColor = Theme.text
        label.lineBreakMode = .byTruncatingTail
        label.cell?.truncatesLastVisibleLine = true
        label.usesSingleLineMode = true
        iconView.image = icon
        iconView.imageScaling = .scaleProportionallyUpOrDown
        addSubview(iconView)
        addSubview(label)
        toolTip = (label.stringValue == b.url ? "" : label.stringValue + "\n") + b.url
        setAccessibilityElement(true)
        setAccessibilityRole(.button)
        setAccessibilityLabel(label.stringValue)
        setAccessibilityHelp(b.url)
    }
    required init?(coder: NSCoder) { fatalError() }

    override var isFlipped: Bool { true }
    /// The label's full width (a truncating label reports no intrinsic width, so measure the text; +4 for the cell's insets).
    private var textWidth: CGFloat { ceil((label.stringValue as NSString).size(withAttributes: [.font: BarMetrics.font]).width) + 4 }
    var labelWidth: CGFloat { min(textWidth, BarMetrics.maxLabel) }
    var preferredWidth: CGFloat { BarMetrics.padLeading + 16 + BarMetrics.iconGap + labelWidth + BarMetrics.padTrailing }
    var isTruncated: Bool { textWidth > BarMetrics.maxLabel }

    override func layout() {
        super.layout()
        let h = bounds.height
        iconView.frame = NSRect(x: BarMetrics.padLeading, y: (h - 16) / 2, width: 16, height: 16)
        let lh = ceil(label.cell?.cellSize.height ?? 16)
        let x = iconView.frame.maxX + BarMetrics.iconGap
        label.frame = NSRect(x: x, y: floor((h - lh) / 2), width: max(0, bounds.width - x - BarMetrics.padTrailing), height: lh)
    }

    override func draw(_ r: NSRect) {
        guard hovering || pressed else { return }
        (pressed ? Theme.pressed : Theme.hover).setFill()
        NSBezierPath(roundedRect: bounds, xRadius: 6, yRadius: 6).fill()
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let t = tracking { removeTrackingArea(t) }
        tracking = NSTrackingArea(rect: .zero, options: [.mouseEnteredAndExited, .activeInActiveApp, .inVisibleRect], owner: self)
        addTrackingArea(tracking!)
    }
    override func mouseEntered(with e: NSEvent) { hovering = true }
    override func mouseExited(with e: NSEvent) { hovering = false }

    override func mouseDown(with e: NSEvent) {
        if e.modifierFlags.contains(.control) { rightMouseDown(with: e); return }
        downAt = convert(e.locationInWindow, from: nil)
        pressed = true
    }
    override func mouseDragged(with e: NSEvent) {
        guard let start = downAt else { return }
        let p = convert(e.locationInWindow, from: nil)
        pressed = bounds.contains(p)
        guard hypot(p.x - start.x, p.y - start.y) > 4 else { return }
        downAt = nil
        pressed = false
        beginDrag(e)
    }
    override func mouseUp(with e: NSEvent) {
        defer { downAt = nil; pressed = false }
        guard downAt != nil, bounds.contains(convert(e.locationInWindow, from: nil)) else { return }
        onOpen?(e.modifierFlags.contains(.command))
    }
    override func otherMouseUp(with e: NSEvent) {
        if e.buttonNumber == 2, bounds.contains(convert(e.locationInWindow, from: nil)) { onOpen?(true) }
    }
    override func rightMouseDown(with e: NSEvent) {
        guard let menu = makeMenu?() else { return }
        pressed = true
        NSMenu.popUpContextMenu(menu, with: e, for: self) // tracks until the menu closes
        pressed = false
        hovering = bounds.contains(convert(window?.mouseLocationOutsideOfEventStream ?? .zero, from: nil))
    }
    override func accessibilityPerformPress() -> Bool { onOpen?(false); return true }
    override func acceptsFirstMouse(for e: NSEvent?) -> Bool { true }

    private func beginDrag(_ e: NSEvent) {
        let item = NSPasteboardItem()
        item.setString(bookmark.id.uuidString, forType: Self.dragType)
        item.setString(bookmark.url, forType: .string)
        if let u = URL(string: bookmark.url) { item.setString(u.absoluteString, forType: .URL) }
        let di = NSDraggingItem(pasteboardWriter: item)
        let wasHover = hovering
        hovering = true
        let rep = bitmapImageRepForCachingDisplay(in: bounds)
        if let rep { cacheDisplay(in: bounds, to: rep) }
        hovering = wasHover
        let img = NSImage(size: bounds.size)
        if let rep { img.addRepresentation(rep) }
        di.setDraggingFrame(bounds, contents: img)
        dragging = true
        beginDraggingSession(with: [di], event: e, source: self)
    }
    func draggingSession(_ s: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation {
        context == .withinApplication ? [.move, .copy, .link] : [.copy, .link]
    }
    func draggingSession(_ s: NSDraggingSession, endedAt p: NSPoint, operation: NSDragOperation) {
        dragging = false
        hovering = false
    }
}

final class BookmarksBarView: FillView {
    var onOpen: ((URL, Bool) -> Void)?
    var onEdit: ((Bookmark, NSView) -> Void)?
    private(set) var items: [BookmarkItemView] = []
    let overflow = ChromeButton(symbolName: "chevron.right.2", tip: "More bookmarks", target: nil, action: nil, size: 10.5)
    private let hint = label("Press ⌘D to bookmark a page. Bookmarks in the bar show up here.", size: 11.5, color: Theme.dim)
    private let store: BookmarkStore
    private let favicons: FaviconStore
    private var dropIndex: Int? { didSet { if dropIndex != oldValue { needsDisplay = true } } }

    init(store: BookmarkStore, favicons: FaviconStore) {
        self.store = store
        self.favicons = favicons
        super.init(Theme.toolbar)
        overflow.translatesAutoresizingMaskIntoConstraints = true
        overflow.cornerRadius = 6
        overflow.contentTintColor = Theme.dim
        overflow.target = self
        overflow.action = #selector(showOverflow)
        overflow.setAccessibilityLabel("More bookmarks")
        hint.translatesAutoresizingMaskIntoConstraints = true
        addSubview(hint)
        addSubview(overflow)
        registerForDraggedTypes([BookmarkItemView.dragType])
        NotificationCenter.default.addObserver(self, selector: #selector(reload), name: .storeChanged, object: store)
        NotificationCenter.default.addObserver(self, selector: #selector(reload), name: .storeChanged, object: favicons)
        reload()
    }
    required init?(coder: NSCoder) { fatalError() }
    deinit { NotificationCenter.default.removeObserver(self) }

    var hiddenItems: [BookmarkItemView] { items.filter(\.isHidden) }

    @objc func reload() {
        items.forEach { $0.removeFromSuperview() }
        items = store.bar.map { b in
            let v = BookmarkItemView(b, icon: bookmarkIcon(b.url, favicons: favicons))
            v.onOpen = { [weak self] newTab in if let u = URL(string: b.url) { self?.onOpen?(u, newTab) } }
            v.makeMenu = { [weak self, weak v] in self?.contextMenu(for: b, anchor: v) ?? NSMenu() }
            addSubview(v, positioned: .below, relativeTo: overflow)
            return v
        }
        hint.isHidden = !items.isEmpty
        needsLayout = true
    }

    override func layout() {
        super.layout()
        let h = BarMetrics.itemHeight
        let y = floor((bounds.height - 1 - h) / 2) // centred above the 1 pt bottom line
        let hs = hint.intrinsicContentSize
        hint.frame = NSRect(x: BarMetrics.inset + BarMetrics.padLeading, y: floor((bounds.height - 1 - hs.height) / 2), width: hs.width, height: hs.height)
        let widths = items.map(\.preferredWidth)
        let right = bounds.width - BarMetrics.inset
        let total = widths.reduce(0, +) + BarMetrics.spacing * CGFloat(max(0, items.count - 1))
        let limit = total <= right - BarMetrics.inset ? right : right - BarMetrics.chevronWidth - 4
        var x = BarMetrics.inset
        var full = false
        for (v, w) in zip(items, widths) {
            if !full && x + w <= limit {
                v.isHidden = false
                v.frame = NSRect(x: x, y: y, width: w, height: h)
                x += w + BarMetrics.spacing
            } else {
                full = true
                v.isHidden = true
            }
        }
        overflow.isHidden = !full
        overflow.frame = NSRect(x: right - BarMetrics.chevronWidth, y: y, width: BarMetrics.chevronWidth, height: h)
    }

    override func draw(_ r: NSRect) {
        super.draw(r)
        // One hairline under the bar, between the chrome and the page; none between the toolbar and the bar.
        Theme.separator.setFill()
        NSRect(x: 0, y: bounds.height - 1, width: bounds.width, height: 1).fill()
        guard let i = dropIndex else { return }
        let visible = items.filter { !$0.isHidden }
        let x: CGFloat
        if i < visible.count { x = visible[i].frame.minX - BarMetrics.spacing / 2 }
        else { x = (visible.last?.frame.maxX ?? BarMetrics.inset) + BarMetrics.spacing / 2 }
        Theme.accent.setFill()
        let y = floor((bounds.height - 1 - BarMetrics.itemHeight) / 2) + 3
        NSBezierPath(roundedRect: NSRect(x: x - 1, y: y, width: 2, height: BarMetrics.itemHeight - 6), xRadius: 1, yRadius: 1).fill()
    }

    // MARK: Menus

    func contextMenu(for b: Bookmark, anchor: NSView?) -> NSMenu {
        let menu = NSMenu()
        func add(_ title: String, _ f: @escaping () -> Void) {
            let h = BlockTarget(f)
            let i = NSMenuItem(title: title, action: #selector(BlockTarget.fire), keyEquivalent: "")
            i.target = h
            i.representedObject = h // the menu item keeps its handler alive
            menu.addItem(i)
        }
        add("Open") { [weak self] in if let u = URL(string: b.url) { self?.onOpen?(u, false) } }
        add("Open in New Tab") { [weak self] in if let u = URL(string: b.url) { self?.onOpen?(u, true) } }
        menu.addItem(.separator())
        add("Edit…") { [weak self] in guard let self else { return }; self.onEdit?(b, anchor.flatMap { $0.isHidden ? nil : $0 } ?? self.overflow) }
        add("Delete") { [weak self] in self?.store.remove(id: b.id) }
        return menu
    }

    func overflowMenu() -> NSMenu {
        let menu = NSMenu()
        for v in hiddenItems {
            let b = v.bookmark
            let t = v.label.stringValue
            let open = BlockTarget { [weak self] in if let u = URL(string: b.url) { self?.onOpen?(u, false) } }
            let i = NSMenuItem(title: t.count > 48 ? String(t.prefix(47)) + "…" : t, action: #selector(BlockTarget.fire), keyEquivalent: "")
            i.target = open
            i.representedObject = open
            i.image = v.iconView.image
            i.toolTip = b.url
            menu.addItem(i)
            let newTab = BlockTarget { [weak self] in if let u = URL(string: b.url) { self?.onOpen?(u, true) } }
            let alt = NSMenuItem(title: "Open “\(i.title)” in New Tab", action: #selector(BlockTarget.fire), keyEquivalent: "")
            alt.target = newTab
            alt.representedObject = newTab
            alt.image = i.image
            alt.isAlternate = true
            alt.keyEquivalentModifierMask = .command
            menu.addItem(alt)
        }
        return menu
    }

    @objc private func showOverflow() {
        overflow.isOn = true
        overflowMenu().popUp(positioning: nil, at: NSPoint(x: 0, y: overflow.isFlipped ? overflow.bounds.maxY + 4 : -4), in: overflow)
        overflow.isOn = false
    }

    // MARK: Drag to reorder

    private func index(at p: NSPoint) -> Int {
        let visible = items.filter { !$0.isHidden }
        return visible.firstIndex { p.x < $0.frame.midX } ?? visible.count
    }
    override func draggingEntered(_ s: NSDraggingInfo) -> NSDragOperation { draggingUpdated(s) }
    override func draggingUpdated(_ s: NSDraggingInfo) -> NSDragOperation {
        guard s.draggingPasteboard.string(forType: BookmarkItemView.dragType) != nil else { return [] }
        dropIndex = index(at: convert(s.draggingLocation, from: nil))
        return .move
    }
    override func draggingExited(_ s: NSDraggingInfo?) { dropIndex = nil }
    override func draggingEnded(_ s: NSDraggingInfo) { dropIndex = nil }
    override func performDragOperation(_ s: NSDraggingInfo) -> Bool {
        defer { dropIndex = nil }
        guard let raw = s.draggingPasteboard.string(forType: BookmarkItemView.dragType), let id = UUID(uuidString: raw) else { return false }
        let visible = items.filter { !$0.isHidden }
        let i = index(at: convert(s.draggingLocation, from: nil))
        move(id, before: i < visible.count ? visible[i].bookmark.id : hiddenItems.first?.bookmark.id)
        return true
    }

    /// Moves a bar bookmark before another bar bookmark (nil: to the end of the bar), keeping bookmarks that are
    /// not in the bar where they are.
    func move(_ id: UUID, before target: UUID?) {
        guard id != target else { return }
        var ids = store.all.map(\.id)
        ids.removeAll { $0 == id }
        let barIDs = Set(store.bar.map(\.id))
        let to = target.flatMap { ids.firstIndex(of: $0) } ?? (ids.lastIndex { barIDs.contains($0) }.map { $0 + 1 } ?? ids.count)
        store.move(id: id, to: to)
    }
}

// MARK: - Favicons

/// Reads the icon a page declares (`<link rel=icon>`, closest to 32 px) and redraws it as a 32 x 32 PNG.
/// Runs in WebKit's client world, so page scripts cannot see or alter it; the image is fetched like any
/// other subresource of the page (srn pages through the SRN proxy). No /favicon.ico guess.
enum FaviconGrabber {
    static let script = """
    const links = Array.from(document.querySelectorAll('link[rel]')).filter(l => /(^|\\s)icon(\\s|$)/i.test(l.rel));
    if (!links.length) return null;
    const score = l => {
      const s = ((l.sizes && l.sizes.value) || '').toLowerCase();
      if (s.includes('any')) return 0;
      const n = s.split(/\\s+/).map(x => parseInt(x, 10)).filter(x => x > 0);
      return n.length ? Math.min(...n.map(x => x >= 32 ? (x - 32) / 64 : (32 - x) / 8 + 1)) : 0.5;
    };
    links.sort((a, b) => score(a) - score(b));
    const load = (href, cors) => new Promise((ok, fail) => {
      const i = new Image(); if (cors) i.crossOrigin = 'anonymous';
      const t = setTimeout(() => fail('timeout'), 5000);
      i.onload = () => { clearTimeout(t); ok(i); }; i.onerror = () => { clearTimeout(t); fail('error'); }; i.src = href;
    });
    const draw = img => {
      const c = document.createElement('canvas'); c.width = c.height = 32;
      const w = img.naturalWidth || 32, h = img.naturalHeight || 32, k = 32 / Math.max(w, h);
      c.getContext('2d').drawImage(img, (32 - w * k) / 2, (32 - h * k) / 2, w * k, h * k);
      return c.toDataURL('image/png');
    };
    for (const l of links.slice(0, 3)) {
      if (!l.href) continue;
      for (const cors of [false, true]) { try { return draw(await load(l.href, cors)); } catch (e) {} }
    }
    return null;
    """

    /// A WebKit-side failure (not "no icon") is retried once.
    static func grab(_ web: WKWebView, retry: Bool = true, _ done: @escaping (Data?) -> Void) {
        web.callAsyncJavaScript(script, arguments: [:], in: nil, in: .defaultClient) { [weak web] r in
            switch r {
            case .failure where retry:
                if let web { DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { grab(web, retry: false, done) } } else { done(nil) }
            case .success(let v as String) where v.hasPrefix("data:image/png;base64,") && v.count < 64 * 1024:
                let d = Data(base64Encoded: String(v.dropFirst("data:image/png;base64,".count)))
                done(d.flatMap { NSImage(data: $0) != nil ? $0 : nil })
            default:
                done(nil)
            }
        }
    }
}
