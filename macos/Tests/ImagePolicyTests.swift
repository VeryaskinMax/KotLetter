// Test only the rendering engine. No work profiles or remote hosts are used.
#if UI_TEST_HOST
import AppKit
import WebKit

@main @MainActor struct ImagePolicyTests {
  static func main() async throws {
    _ = NSApplication.shared
    let config = WKWebViewConfiguration()
    config.websiteDataStore = .nonPersistent()
    let web = WKWebView(frame: NSRect(x: 0, y: 0, width: 440, height: 300), configuration: config)
    let script = """
      window.blocks = 0;
      document.addEventListener('securitypolicyviolation', e => {
        if (e.effectiveDirective === 'img-src') window.blocks++;
      });
      """
    web.configuration.userContentController.addUserScript(WKUserScript(source: script, injectionTime: .atDocumentStart, forMainFrameOnly: true))
    let source = """
      <!-- <head> --><html><head><style>body{color:rgb(1,2,3)}</style></head>
      <body><table><tr><td>test</td></tr></table>
      <img src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==">
      <img src="https://127.0.0.1:1/pixel"></body></html>
      """
    for allow in [false, true, false] {
      web.loadHTMLString(HTMLMessage.document(source, font: 14, allowRemote: allow), baseURL: nil)
      let limit = Date().addingTimeInterval(10)
      repeat {
        try await Task.sleep(nanoseconds: 50_000_000)
        guard Date() < limit else { throw Failure("WebKit load timeout") }
      } while web.isLoading
      let valid = try await web.evaluateJavaScript("""
        document.images.length === 2 && document.images[0].naturalWidth === 1 &&
        getComputedStyle(document.body).color === 'rgb(1, 2, 3)' &&
        document.querySelector('table').offsetWidth > 0 && (window.blocks > 0) === \(!allow)
      """) as? Bool
      guard valid == true else { throw Failure("WebKit image policy mismatch, allowRemote=\(allow)") }
    }
    print("PASS WebKit blocked, allowed, blocked again with local inline content intact")
  }
}
#endif
