#if VAULT_TEST && KOTLETTER_VAULT && UI_TEST_HOST
import AppKit
import WebKit

// Run from a signed test .app via LaunchServices. No mail model, network
// requests, credentials or application preferences are needed.
@main @MainActor struct DiagnosticWindow {
  static func finish(_ message: String) -> Never {
    let output = Bundle.main.bundleURL.deletingLastPathComponent().appendingPathComponent("result")
    try? Data(message.utf8).write(to: output, options: .atomic)
    exit(message.hasPrefix("PASS") ? 0 : 1)
  }

  static func main() {
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    Task { @MainActor in
      let connection = NSXPCConnection(serviceName: VaultPolicy.serviceID)
      connection.remoteObjectInterface = NSXPCInterface(with: VaultIPC.self)
      connection.setCodeSigningRequirement(VaultPolicy.requirement(VaultPolicy.serviceID))
      connection.resume()
      let proxy = connection.synchronousRemoteObjectProxyWithErrorHandler { _ in }
      var version = 0
      (proxy as? VaultIPC)?.handshake { version = $0 }
      guard version == VaultPolicy.version else { finish("FAIL test XPC handshake") }

      let config = WKWebViewConfiguration()
      config.websiteDataStore = .nonPersistent()
      let frame = NSRect(x: 0, y: 0, width: 300, height: 100)
      let view = WKWebView(frame: frame, configuration: config)
      let window = NSWindow(contentRect: frame, styleMask: [.titled], backing: .buffered, defer: false)
      window.contentView = view
      window.orderBack(nil)
      view.loadHTMLString("<p>KotLetter · local test</p>", baseURL: nil)
      var sampler = DiagnosticServices()
      var last = "unavailable"
      for _ in 0..<40 {
        try? await Task.sleep(for: .milliseconds(200))
        guard let point = sampler.sample() else { continue }
        last = "vault=\(point.vault.count) webKit=\(point.webKit.count)"
        guard !view.isLoading, point.vault.count == 1, point.webKit.count > 0,
          point.vault.residentBytes > 0, point.webKit.residentBytes > 0 else { continue }
        let start = ContinuousClock.now
        for _ in 0..<10 {
          guard let again = sampler.sample(), again.vault.cpuSeconds >= point.vault.cpuSeconds,
            again.webKit.cpuSeconds >= point.webKit.cpuSeconds else { finish("FAIL incomplete or regressing sample") }
        }
        let elapsed = ContinuousClock.now - start
        connection.invalidate()
        window.orderOut(nil)
        finish("PASS \(last) nonzero RSS, monotonic CPU, 10 samples in \(elapsed)\n")
      }
      finish("FAIL \(last)")
    }
    app.run()
  }
}
#endif
