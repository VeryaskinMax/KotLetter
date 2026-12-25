import AppKit

// The test drives the real MailModel timer, IMAP worker and SQLite store.
// --background uses real AppKit windows. No user credentials are required.
@main @MainActor struct LiveBench {
  static func main() {
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    Task { @MainActor in
      do {
        try await measure()
        exit(0)
      } catch {
        FileHandle.standardError.write(Data("FAIL \(error)\n".utf8))
        exit(1)
      }
    }
    app.run()
  }

  static func measure() async throws {
    let root = URL(fileURLWithPath: ProcessInfo.processInfo.environment["KOTLETTER_WORK"]!, isDirectory: true)
    let data = root.appendingPathComponent("test")
    let m = MailModel(
      paths: Locations(root: data, attachments: data.appendingPathComponent("attachments")),
      readCredentials: { Credentials(imap: Secret(login: "reader@example.test", password: "Fixture123")).editing($0) }
    )
    var p = Profile()
    p.imap = Endpoint(host: "127.0.0.1", port: Int(CommandLine.arguments[1])!)
    p.address = "reader@example.test"
    p.configured = true
    try m.replace(p)
    var confirm = m.request("confirm", p)
    confirm.folders = ["INBOX", "Archive", "Trash"].map {
      Folder(Remote: $0, Local: $0 == "INBOX" ? "Входящие" : $0, Delimiter: "/", Selectable: true, Selected: true)
    }
    let _: Bool = try await m.call(confirm, Bool.self)
    precondition(m.prefs.instantMail && m.prefs.checkInterval == .tenSeconds)
    m.choose(p, "Archive")
    defer { m.suspendNotifications() }
    await m.start()
    let limit = ContinuousClock.now + .seconds(12)
    while !m.busy.isEmpty || !m.inboxNotifications.listening.contains(p.id) {
      guard ContinuousClock.now < limit else { throw Failure("no sync: \(m.alert ?? "-") \(m.statuses[p.id] ?? "-")") }
      try await Task.sleep(for: .milliseconds(50))
    }
    await m.refresh()
    precondition(m.rows.count == 3 && m.rows.allSatisfy { !$0.Seen })
    #if FAST
      let mode = ProcessInfo.processInfo.environment["WINDOW_TEST"] ?? "list"
      var window: NSWindow?
      var cover: NSWindow?
      if mode == "list" {
        m.setMailWindowOpen(true)
      } else {
        let mail = NSWindow(contentRect: NSRect(x: 36, y: 80, width: 170, height: 35),
          styleMask: [.titled, .miniaturizable, .closable], backing: .buffered, defer: false)
        window = mail
        mail.isReleasedWhenClosed = false
        mail.title = "KotLetter • Test"
        let anchor = MailWindowLifecycle.Anchor()
        anchor.model = m
        mail.contentView = anchor
        mail.orderFrontRegardless()
        try await Task.sleep(for: .milliseconds(500))
        guard m.mailWindowOpen && mail.occlusionState.contains(.visible) else { throw Failure("window did not open") }
        if mode == "covered" {
          let other = NSWindow(contentRect: mail.frame.insetBy(dx: -15, dy: -15),
            styleMask: .borderless, backing: .buffered, defer: false)
          other.isReleasedWhenClosed = false
          other.backgroundColor = .windowBackgroundColor
          other.isOpaque = true
          other.orderFrontRegardless()
          cover = other
        } else {
          mail.miniaturize(nil)
        }
      }
      defer { cover?.close(); window?.close(); m.setMailWindowOpen(false) }
    #endif
    let start = ContinuousClock.now
    try await Task.sleep(for: .seconds(1))
    try Data().write(to: root.appendingPathComponent("ready"))
    var done = Set<String>()
    while done.count < 3 {
      #if FAST
        if let window {
          guard m.mailWindowOpen, !window.occlusionState.contains(.visible),
            mode == "covered" ? window.isVisible : window.isMiniaturized
          else { throw Failure("invalid window state: \(mode)") }
        }
        guard ContinuousClock.now < start + .seconds(55) else { throw Failure("fast check timed out: \(done)") }
      #endif
      guard ContinuousClock.now < start + .seconds(345) else { throw Failure("missing change: \(done)") }
      let checks = [
        ("flags", m.rows.contains { $0.Subject == "Архив 1" && $0.Seen && $0.Flagged == true }),
        ("move", m.rows.count == 2 && !m.rows.contains { $0.Subject == "Архив 2" }),
        ("list", m.remote[p.id]?.contains { $0.Remote == "NewFolder" } == true),
      ]
      for (name, ok) in checks where ok && done.insert(name).inserted {
        print(name, Date().timeIntervalSince1970)
        fflush(stdout)
      }
      try await Task.sleep(for: .milliseconds(30))
    }
    #if FAST
      // Model a cancelled UI callback after the worker committed both flags.
      // Even a timer check that finds SQLite current must refresh the card.
      let deadline = ContinuousClock.now + .seconds(12)
      while !m.busy.isEmpty {
        guard ContinuousClock.now < deadline else { throw Failure("catalog sync did not finish") }
        try await Task.sleep(for: .milliseconds(30))
      }
      precondition(m.remote[p.id]?.first { $0.Remote == "NewFolder" }?.Selected == false)
      var stale = m.rows.first { $0.Subject == "Архив 1" }!
      stale.Seen = false
      stale.Flagged = false
      m.opened = stale.id
      m.thread = [stale]
      m.sync(p, scheduled: true, source: .timer)
      while !m.busy.isEmpty {
        guard ContinuousClock.now < deadline else { throw Failure("timer check did not finish") }
        try await Task.sleep(for: .milliseconds(30))
      }
      precondition(m.opened == stale.id && m.thread.first?.Seen == true && m.thread.first?.Flagged == true)
      if let window {
        window.close()
        precondition(!m.mailWindowOpen)
        // Reopening the same window from the Dock can reuse the same anchor.
        NotificationCenter.default.post(name: NSWindow.didBecomeKeyNotification, object: window)
        precondition(m.mailWindowOpen)
        window.contentView = nil
        precondition(!m.mailWindowOpen)
      }
    #endif
  }
}
