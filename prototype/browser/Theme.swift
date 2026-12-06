// Colours, the SRN mark and small view helpers shared by the UI files.
import Cocoa

enum Theme {
    /// A colour that resolves per appearance at draw time.
    static func dyn(_ light: NSColor, _ dark: NSColor) -> NSColor {
        NSColor(name: nil) { $0.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? dark : light }
    }
    static func rgb(_ hex: UInt32, _ a: CGFloat = 1) -> NSColor {
        NSColor(srgbRed: CGFloat((hex >> 16) & 0xff) / 255, green: CGFloat((hex >> 8) & 0xff) / 255, blue: CGFloat(hex & 0xff) / 255, alpha: a)
    }
    // Chrome surfaces (tab strip behind, toolbar and the active tab in front), Firefox-like layering.
    static let strip = dyn(rgb(0xE6E6EB), rgb(0x1C1B22))
    static let stripPrivate = dyn(rgb(0xE3DAF5), rgb(0x1F1A30))
    static let toolbar = dyn(rgb(0xF9F9FB), rgb(0x2B2A33))
    static let toolbarPrivate = dyn(rgb(0xF4F0FB), rgb(0x2D2640))
    static let field = dyn(rgb(0xEDEDF0), rgb(0x1C1B22))
    static let fieldFocus = dyn(.white, rgb(0x42414D))
    static let hover = dyn(rgb(0x000000, 0.07), rgb(0xFFFFFF, 0.08))
    static let pressed = dyn(rgb(0x000000, 0.13), rgb(0xFFFFFF, 0.14))
    static let separator = dyn(rgb(0x000000, 0.10), rgb(0x000000, 0.45))
    static let text = NSColor.labelColor
    static let dim = NSColor.secondaryLabelColor
    static let accent = dyn(rgb(0x0B6BCB), rgb(0x6CB4FF))
    static let verified = dyn(rgb(0x14804A), rgb(0x4ADE80))
    static let warning = dyn(rgb(0xB42318), rgb(0xFF7A70))
    static let caution = dyn(rgb(0xB54708), rgb(0xFDB022))
    static let privateTint = dyn(rgb(0x6B3FD4), rgb(0xB197FC))
    static let popover = dyn(.white, rgb(0x2B2A33))
    static let card = dyn(rgb(0xF4F4F6), rgb(0x1F1E25))
}

/// The SRN mark (prototype/assets/srn-logo.svg, bundled in Resources) as a template image.
/// Shown only for a verified srn page (NAMES-CONTRACT.md, Display).
let srnMark: NSImage? = {
    // The SVG paints with Firefox's "context-fill", which AppKit does not draw (the lattice lines vanish): use plain black.
    guard let u = Bundle.main.url(forResource: "srn-logo", withExtension: "svg"), let svg = try? String(contentsOf: u, encoding: .utf8),
          let i = NSImage(data: Data(svg.replacingOccurrences(of: "context-fill-opacity", with: "1")
                                        .replacingOccurrences(of: "context-fill", with: "#000").utf8)) else { return nil }
    i.isTemplate = true
    i.size = NSSize(width: 16, height: 16)
    i.accessibilityDescription = "SRN verified"
    return i
}()

/// A copy of a template image filled with one colour (resolved at draw time, so light/dark both work).
func tinted(_ img: NSImage, _ color: NSColor, _ description: String) -> NSImage {
    let out = NSImage(size: img.size, flipped: false) { r in
        img.draw(in: r)
        color.set()
        r.fill(using: .sourceAtop)
        return true
    }
    out.accessibilityDescription = description
    return out
}

func symbol(_ name: String, _ size: CGFloat = 13, _ weight: NSFont.Weight = .regular, _ label: String? = nil) -> NSImage? {
    NSImage(systemSymbolName: name, accessibilityDescription: label)?
        .withSymbolConfiguration(.init(pointSize: size, weight: weight))
}

/// Flat icon button with a rounded hover/pressed background, like Firefox's toolbar buttons.
class ChromeButton: NSButton {
    var hoverColor: NSColor = Theme.hover
    var cornerRadius: CGFloat = 6
    var isOn = false { didSet { needsDisplay = true } }
    private var hovering = false { didSet { needsDisplay = true } }
    private var tracking: NSTrackingArea?

    convenience init(symbolName: String, tip: String, target: AnyObject?, action: Selector?, size: CGFloat = 14) {
        self.init(frame: .zero)
        image = symbol(symbolName, size, .regular, tip)
        toolTip = tip
        setAccessibilityLabel(tip)
        self.target = target
        self.action = action
    }

    override init(frame: NSRect) {
        super.init(frame: frame)
        isBordered = false
        bezelStyle = .regularSquare
        imagePosition = .imageOnly
        contentTintColor = Theme.text
        translatesAutoresizingMaskIntoConstraints = false
        focusRingType = .none
    }
    required init?(coder: NSCoder) { fatalError() }

    override var intrinsicContentSize: NSSize {
        title.isEmpty ? NSSize(width: 30, height: 30) : NSSize(width: super.intrinsicContentSize.width + 16, height: 28)
    }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        if let t = tracking { removeTrackingArea(t) }
        tracking = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeInActiveApp, .inVisibleRect], owner: self)
        addTrackingArea(tracking!)
    }
    override func mouseEntered(with e: NSEvent) { hovering = true }
    override func mouseExited(with e: NSEvent) { hovering = false }

    override func draw(_ r: NSRect) {
        if isEnabled && (hovering || isHighlighted || isOn) {
            (isHighlighted || isOn ? Theme.pressed : hoverColor).setFill()
            NSBezierPath(roundedRect: bounds.insetBy(dx: 1, dy: 1), xRadius: cornerRadius, yRadius: cornerRadius).fill()
        }
        super.draw(r)
    }
}

/// A plain view with a background colour that follows the appearance.
class FillView: NSView {
    var fill: NSColor { didSet { needsDisplay = true } }
    var bottomLine: NSColor? { didSet { needsDisplay = true } }
    init(_ fill: NSColor) { self.fill = fill; super.init(frame: .zero); translatesAutoresizingMaskIntoConstraints = false }
    required init?(coder: NSCoder) { fatalError() }
    override func draw(_ r: NSRect) {
        fill.setFill(); bounds.fill()
        if let l = bottomLine { l.setFill(); NSRect(x: 0, y: 0, width: bounds.width, height: 1).fill() }
    }
    override var isFlipped: Bool { true }
}

func label(_ s: String, size: CGFloat = 12, weight: NSFont.Weight = .regular, color: NSColor = Theme.text, mono: Bool = false) -> NSTextField {
    let t = NSTextField(labelWithString: s)
    t.font = mono ? .monospacedSystemFont(ofSize: size, weight: weight) : .systemFont(ofSize: size, weight: weight)
    t.textColor = color
    t.translatesAutoresizingMaskIntoConstraints = false
    return t
}

func wrapping(_ s: String, size: CGFloat = 12, color: NSColor = Theme.text, width: CGFloat, mono: Bool = false) -> NSTextField {
    let t = NSTextField(wrappingLabelWithString: s)
    t.font = mono ? .monospacedSystemFont(ofSize: size, weight: .regular) : .systemFont(ofSize: size)
    t.textColor = color
    t.preferredMaxLayoutWidth = width
    t.isSelectable = true
    t.translatesAutoresizingMaskIntoConstraints = false
    t.widthAnchor.constraint(equalToConstant: width).isActive = true
    return t
}

func vstack(_ views: [NSView], spacing: CGFloat = 8, insets: NSEdgeInsets = NSEdgeInsets()) -> NSStackView {
    let s = NSStackView(views: views)
    s.orientation = .vertical
    s.alignment = .leading
    s.spacing = spacing
    s.edgeInsets = insets
    s.translatesAutoresizingMaskIntoConstraints = false
    return s
}

func hstack(_ views: [NSView], spacing: CGFloat = 6) -> NSStackView {
    let s = NSStackView(views: views)
    s.orientation = .horizontal
    s.alignment = .centerY
    s.spacing = spacing
    s.translatesAutoresizingMaskIntoConstraints = false
    return s
}

/// "1.2 MB" style sizes.
func byteString(_ n: Int64) -> String {
    n < 0 ? "?" : ByteCountFormatter.string(fromByteCount: n, countStyle: .file)
}

/// Shortens a 52-char server id for compact display: "fmmh6wc6…a7oa".
func shortID(_ id: String) -> String { id.count > 16 ? "\(id.prefix(8))…\(id.suffix(4))" : id }
