// Renders prototype/assets/srn-logo.svg into SRN Browser's app icon with built-in tools only:
//   swift browser/icon/make-icon.swift assets/srn-logo.svg /tmp/SRN.iconset && iconutil -c icns /tmp/SRN.iconset -o browser/icon/SRNBrowser.icns
// macOS icon grid: 1024 canvas, an 824 pt rounded square (radius 185) with a soft shadow, the mark centred on it.
import AppKit

let args = CommandLine.arguments
// The SVG uses Firefox's "context-fill" paint, which AppKit does not draw (the lattice lines vanish): use plain black.
guard args.count == 3, let svg = try? String(contentsOfFile: args[1], encoding: .utf8),
      let mark = NSImage(data: Data(svg.replacingOccurrences(of: "context-fill-opacity", with: "1")
                                       .replacingOccurrences(of: "context-fill", with: "#000").utf8)) else { print("usage: make-icon.swift logo.svg out.iconset"); exit(2) }
let out = URL(fileURLWithPath: args[2])
try? FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)

func render(_ px: Int) -> Data {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: px, pixelsHigh: px, bitsPerSample: 8, samplesPerPixel: 4,
                               hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    let s = CGFloat(px) / 1024
    let ctx = NSGraphicsContext.current!.cgContext
    ctx.scaleBy(x: s, y: s)
    let tile = NSRect(x: 100, y: 100, width: 824, height: 824)
    let path = NSBezierPath(roundedRect: tile, xRadius: 185, yRadius: 185)
    // Soft drop shadow, like the system icons.
    NSGraphicsContext.saveGraphicsState()
    let sh = NSShadow()
    sh.shadowColor = NSColor.black.withAlphaComponent(0.28)
    sh.shadowBlurRadius = 28
    sh.shadowOffset = NSSize(width: 0, height: -12)
    sh.set()
    NSColor.white.setFill()
    path.fill()
    NSGraphicsContext.restoreGraphicsState()
    // Plain light background: white to a very light grey.
    NSGradient(starting: NSColor(srgbRed: 1, green: 1, blue: 1, alpha: 1),
               ending: NSColor(srgbRed: 0.925, green: 0.93, blue: 0.945, alpha: 1))!.draw(in: path, angle: -90)
    NSColor.black.withAlphaComponent(0.08).setStroke()
    path.lineWidth = 2
    path.stroke()
    // The mark, filled with one deep blue (draw the SVG, then colour it with sourceAtop on its own layer).
    let m: CGFloat = 600
    let r = NSRect(x: 512 - m / 2, y: 512 - m / 2 - 6, width: m, height: m)
    let layer = NSImage(size: r.size, flipped: false) { b in
        mark.draw(in: b)
        NSColor(srgbRed: 0.04, green: 0.30, blue: 0.62, alpha: 1).set()
        b.fill(using: .sourceAtop)
        return true
    }
    layer.draw(in: r)
    NSGraphicsContext.restoreGraphicsState()
    return rep.representation(using: .png, properties: [:])!
}

for (pt, scale) in [(16, 1), (16, 2), (32, 1), (32, 2), (128, 1), (128, 2), (256, 1), (256, 2), (512, 1), (512, 2)] {
    let name = "icon_\(pt)x\(pt)\(scale == 2 ? "@2x" : "").png"
    try! render(pt * scale).write(to: out.appendingPathComponent(name))
}
print("wrote \(out.path)")
