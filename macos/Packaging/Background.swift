// Installer artwork at both Finder backing scales, generated without design tools.
import AppKit

let version = CommandLine.arguments[1]
let output = URL(fileURLWithPath: CommandLine.arguments[2], isDirectory: true)
let size = NSSize(width: 660, height: 408)

func draw() {
  let paper = NSRect(origin: .zero, size: size)
  NSGradient(colors: [
    NSColor(srgbRed: 0.94, green: 0.96, blue: 1, alpha: 1),
    .white,
    NSColor(srgbRed: 0.95, green: 0.97, blue: 1, alpha: 1)
  ])!.draw(in: paper, angle: 90)
  let accent = NSColor(srgbRed: 0.19, green: 0.35, blue: 0.91, alpha: 1)
  let ink = NSColor(srgbRed: 0.09, green: 0.14, blue: 0.26, alpha: 1)
  let muted = NSColor(srgbRed: 0.27, green: 0.34, blue: 0.5, alpha: 1)

  // Two folds of an envelope. The empty centre belongs to Finder's real icons.
  for side: CGFloat in [0, size.width] {
    let sign: CGFloat = side == 0 ? 1 : -1
    let triangle = NSBezierPath()
    triangle.move(to: NSPoint(x: side, y: 16))
    triangle.line(to: NSPoint(x: side + sign * 175, y: size.height))
    triangle.line(to: NSPoint(x: side, y: size.height))
    triangle.close()
    accent.withAlphaComponent(0.047).setFill()
    triangle.fill()
  }
  let flap = NSBezierPath()
  flap.move(to: NSPoint(x: 0, y: 311))
  flap.line(to: NSPoint(x: 139, y: size.height))
  flap.line(to: NSPoint(x: 0, y: size.height))
  flap.close()
  flap.move(to: NSPoint(x: size.width, y: 311))
  flap.line(to: NSPoint(x: size.width - 139, y: size.height))
  flap.line(to: NSPoint(x: size.width, y: size.height))
  flap.close()
  accent.withAlphaComponent(0.085).setFill()
  flap.fill()

  func text(_ label: String, y: CGFloat, font: NSFont, color: NSColor) {
    let line = NSAttributedString(string: label, attributes: [.font: font, .foregroundColor: color])
    let metrics = line.size()
    line.draw(at: NSPoint(x: round((size.width - metrics.width) / 2), y: round(y - metrics.height / 2)))
  }
  text("KotLetter", y: 63, font: .systemFont(ofSize: 33, weight: .bold), color: ink)
  text("Drag KotLetter to Applications", y: 100,
       font: .systemFont(ofSize: 17, weight: .medium), color: muted)

  text("Перетащите KotLetter в папку «Программы»", y: 123,
       font: .systemFont(ofSize: 13, weight: .regular), color: muted)
  let trail = NSBezierPath()
  trail.move(to: NSPoint(x: 250, y: 224))
  trail.curve(to: NSPoint(x: 370, y: 215), controlPoint1: NSPoint(x: 283, y: 194),
              controlPoint2: NSPoint(x: 322, y: 215))
  trail.lineCapStyle = .round
  trail.lineWidth = 3.5
  trail.setLineDash([0.3, 10], count: 2, phase: 0)
  accent.withAlphaComponent(0.62).setStroke()
  trail.stroke()
  let arrow = NSBezierPath()
  arrow.move(to: NSPoint(x: 376, y: 215))
  arrow.line(to: NSPoint(x: 408, y: 215))
  arrow.move(to: NSPoint(x: 395, y: 202))
  arrow.line(to: NSPoint(x: 408, y: 215))
  arrow.line(to: NSPoint(x: 395, y: 228))
  arrow.lineWidth = 5
  arrow.lineCapStyle = .round
  arrow.lineJoinStyle = .round
  accent.setStroke()
  arrow.stroke()

  text("KotLetter \(version)   ·   Apple Silicon   ·   macOS 14+", y: 357,
       font: .systemFont(ofSize: 12, weight: .medium), color: muted)
}

for scale in 1...2 {
  let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(size.width) * scale,
    pixelsHigh: Int(size.height) * scale, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
    isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
  bitmap.size = size
  let context = NSGraphicsContext(bitmapImageRep: bitmap)!
  NSGraphicsContext.saveGraphicsState()
  NSGraphicsContext.current = NSGraphicsContext(cgContext: context.cgContext, flipped: true)
  context.cgContext.translateBy(x: 0, y: size.height)
  context.cgContext.scaleBy(x: 1, y: -1)
  draw()
  NSGraphicsContext.restoreGraphicsState()
  try bitmap.tiffRepresentation(using: .lzw, factor: 1)!.write(to: output.appendingPathComponent("paper-\(scale).tiff"))
}
