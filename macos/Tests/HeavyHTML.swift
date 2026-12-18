import AppKit
import SwiftUI
import WebKit

private struct HeavyPane: View {
  let html: String
  let files: [Attachment]
  let directory: URL
  let locations: Locations
  @ViewState var height = 480.0
  var body: some View {
    HTMLMessage(html: html, attachments: files, directory: directory,
                fontSize: 14, viewportHeight: 480, height: $height, locations: locations)
      .frame(height: 480)
  }
}

@main @MainActor struct HeavyHTML {
  static func find(_ view: NSView) -> WKWebView? {
    if let web = view as? WKWebView { return web }
    for child in view.subviews { if let web = find(child) { return web } }
    return nil
  }
  static func value(_ web: WKWebView, _ script: String) async throws -> Int {
    guard let result = try await web.evaluateJavaScript(script, in: nil, contentWorld: .defaultClient) as? Int
    else { throw Failure("WebKit не вернул результат замера") }
    return result
  }
  static func main() async throws {
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    let base = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: base) }
    let locations = Locations(root: base, attachments: base.appendingPathComponent("attachments"))
    try locations.prepare()
    try locations.rememberAttachmentStore(locations.currentAttachmentStoreID())
    let directory = locations.attachments.appendingPathComponent(UUID().uuidString)
    try PrivateFiles.directory(directory)
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 768, pixelsHigh: 512,
      bitsPerSample: 8, samplesPerPixel: 3, hasAlpha: false, isPlanar: false,
      colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    let files = try (1...16).map { i in
      let key = String(format: "%064x", i)
      memset(bitmap.bitmapData!, Int32(i * 13), bitmap.bytesPerRow * 512)
      try bitmap.representation(using: .png, properties: [:])!.write(to: directory.appendingPathComponent(key))
      return Attachment(Name: "image.png", Key: key, Media: "image/png")
    }
    let block = String(repeating: "<p>Новости магазина. <b>Тестовая строка</b> с текстом.</p>", count: 100)
    func pane(_ i: Int) -> HeavyPane {
      let html = "<div id='mail\(i)'>" + files.map {
        "<img src='kotletter-image://local/\($0.Key)?mail=\(i)'>" + block
      }.joined() + "</div>"
      return HeavyPane(html: html, files: files, directory: directory, locations: locations)
    }
    let window = NSWindow(contentRect: NSRect(x:0,y:0,width:800,height:480),
                          styleMask: [.titled], backing: .buffered, defer: false)
    window.contentView = NSHostingView(rootView: pane(0))
    window.orderBack(nil)
    weak var lastWeb: WKWebView?
    var samples = [Int]()
    var layouts = [Int]()
    for i in 0..<12 {
      guard let host = window.contentView as? NSHostingView<HeavyPane> else { throw Failure("Нет окна просмотра") }
      if i > 0 { host.rootView = pane(i) }
      var ready: WKWebView?
      for _ in 0..<160 {
        try await Task.sleep(for: .milliseconds(50))
        guard let web = find(host), !web.isLoading else { continue }
        if try await value(web, "Number(!!document.getElementById('mail\(i)') && document.images.length===16 && Array.from(document.images).every(n=>n.naturalWidth===768))") == 1 {
          ready = web
          break
        }
      }
      guard let web = ready else { throw Failure("Не загрузились картинки письма \(i)") }
      lastWeb = web
      try await Task.sleep(for: .milliseconds(100))
      // Count full range measurements while scrolling a document with stable dimensions.
      let elapsed = try await value(web, """
        (() => {
          const saved = Range.prototype.getBoundingClientRect;
          window.measured = 0;
          Range.prototype.getBoundingClientRect=function() { window.measured++; return saved.call(this) };
          const start = performance.now();
          for (let j = 0; j < 80; ++j) {
            scrollBy(0, 10); dispatchEvent(new Event('scroll'));
          }
          return Math.round(performance.now()-start);
        })()
        """)
      try await Task.sleep(for: .milliseconds(120))
      let layout = try await value(web, "window.measured")
      guard try await value(web, "Math.round(scrollY)") >= 800 else { throw Failure("Прокрутка не сработала") }
      layouts.append(layout)
      samples.append(elapsed)
      print("mail \(i+1) layout=\(layout) time_ms=\(elapsed)")
    }
    func median(_ values: [Int]) -> Double {
      let sorted = values.sorted()
      return Double(sorted[5] + sorted[6]) / 2
    }
    print("median 80 scroll events: \(median(samples)) ms, measurements: \(median(layouts))")
    guard median(layouts) < 2 else { throw Failure("При прокрутке повторно измерялся весь документ") }
    window.contentView = nil
    window.orderOut(nil)
    for _ in 0..<50 where lastWeb != nil { try await Task.sleep(for: .milliseconds(50)) }
    guard lastWeb == nil else { throw Failure("После закрытия удерживается WKWebView") }
    print("PASS image dimensions, scrolling, bounded layout work and release of WKWebView")
  }
}
