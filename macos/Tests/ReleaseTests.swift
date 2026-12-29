#if UI_TEST_HOST
import Foundation

@MainActor @main struct ReleaseTests {
  static func checkServices() throws {
    typealias Activity = DiagnosticSample.Activity
    precondition(Activity.current(active: false, sheet: nil, composing: true, opened: true) == .background)
    precondition(Activity.current(active: true, sheet: nil, composing: false, opened: true) == .reading)
    precondition(Activity.current(active: true, sheet: nil, composing: true, opened: true) == .editor)
    precondition(Activity.current(active: true, sheet: nil, composing: false, opened: false) == .list)
    precondition(Activity.current(active: true, sheet: .settings, composing: true, opened: false) == .dialog)
    precondition(DiagnosticServices.role(path: "/tmp/KotLetterVault") == nil)
    precondition(DiagnosticServices.role(path: "/tmp/com.apple.WebKit.GPU") == nil)
    var services = DiagnosticServices()
    func reading(_ pid: pid_t, _ start: UInt64, _ cpu: Double, _ role: DiagnosticServices.Role) -> DiagnosticServices.Reading {
      .init(instance: .init(pid: pid, seconds: start, microseconds: 1), role: role, bytes: 42, cpu: cpu)
    }
    let vault = reading(86753, 10, 0.5, .vault)
    let web = reading(86754, 20, 1, .webKit)
    let first = services.accumulate([web, vault, web])
    precondition(first.webKit.count == 1 && first.webKit.cpuSeconds == 1 && first.vault.count == 1)
    let next = services.accumulate([reading(86754, 20, 2, .webKit)])
    precondition(next.vault.count == 0 && next.vault.residentBytes == 0 && next.vault.cpuSeconds == 0.5)
    precondition(next.webKit.cpuSeconds == 2)
    let replaced = services.accumulate([reading(86754, 21, 0.25, .webKit)])
    precondition(replaced.webKit.cpuSeconds == 2.25 && replaced.webKit.residentBytes == 42)
    var point = DiagnosticSample(event: .activity, profiles: 0, idle: 0, syncing: 1, syncFailures: 0, arrivals: 0)
    point.include(replaced)
    precondition(point.measuredBytes == nil && point.measuredCPUSeconds == nil)
    point.processBytes = 100
    point.workerBytes = 5
    point.childBytes = 12
    point.totalCPUSeconds = 1
    point.include(replaced)
    precondition(point.measuredBytes == 154 && point.measuredCPUSeconds == 3.75)
    let json = String(decoding: try JSONEncoder().encode(point), as: UTF8.self)
    precondition(!json.contains(":86754") && !json.contains("pid") && !json.contains("instance"))
    print("PASS activity modes, service exits, PID reuse, RSS/CPU totals, aggregate-only logs")
  }

  static func checkChildCPU() throws {
    func sample() -> DiagnosticSample {
      var point = DiagnosticSample(event: .sample, profiles: 0, idle: 0, syncing: 0, syncFailures: 0, arrivals: 0)
      point.measure()
      return point
    }
    let before = sample()
    // Not named kotletter-mail. The CPU metric must include every child,
    // independently of the filter used for socket and memory counts.
    let child = Process()
    child.executableURL = URL(fileURLWithPath: "/usr/bin/yes")
    child.standardOutput = FileHandle.nullDevice
    try child.run()
    defer { if child.isRunning { child.terminate() } }
    Thread.sleep(forTimeInterval: 0.2)
    let live = sample()
    child.terminate()
    child.waitUntilExit()
    let after = sample()
    precondition(live.liveChildren! >= 1 && live.workers == 0)
    precondition(live.childBytes! > 0 && live.workerBytes == 0)
    let active = live.childCPUSeconds! - before.childCPUSeconds!
    let exited = after.childCPUSeconds! - before.childCPUSeconds!
    precondition(active > 0.01 && active <= exited + 0.002 && exited < active * 1.5 + 0.02)
    precondition(abs(after.totalCPUSeconds! - after.cpuSeconds - after.childCPUSeconds!) < 0.00001)
    // Entire lifetime between two samples.
    let short = Process()
    short.executableURL = child.executableURL
    short.standardOutput = FileHandle.nullDevice
    try short.run()
    Thread.sleep(forTimeInterval: 0.1)
    short.terminate()
    short.waitUntilExit()
    let last = sample()
    precondition(last.childCPUSeconds! > after.childCPUSeconds! + 0.005)
    let old = try JSONDecoder().decode(DiagnosticSample.self, from: Data(#"{"event":"sample","time":0,"profiles":1,"idle":0,"syncing":0,"syncFailures":0,"arrivals":0,"processBytes":0,"workerBytes":0,"workers":0,"workerSockets":0,"cpuSeconds":5}"#.utf8))
    precondition(old.childCPUSeconds == nil && old.totalCPUSeconds == nil && old.cpuSeconds == 5)
    precondition(old.vault == nil && old.webKit == nil && old.uptimeSeconds == nil && old.activity == nil)
    print("PASS CPU of live, reaped and short-lived children, no double count, legacy samples")
  }

  static func checkDelayedSamples() async throws {
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let model = MailModel(paths: Locations(root: root, attachments: root.appendingPathComponent("attachments")))
    var attempts = 0
    let diagnostics = LocalDiagnostics { point in
      point.measure()
      if point.event == .sample {
        attempts += 1
        if attempts != 3 {
          point.totalCPUSeconds = nil
          point.childBytes = nil
          point.childCPUSeconds = nil
        }
      }
    }
    diagnostics.openSession(model, begin: true)
    diagnostics.record(.sample)
    precondition(attempts == 1)
    let limit = ContinuousClock.now + .seconds(3)
    while attempts < 3 && ContinuousClock.now < limit { try await Task.sleep(for: .milliseconds(10)) }
    precondition(attempts == 3)
    diagnostics.record(.sample)
    diagnostics.closeSession()
    try await Task.sleep(for: .milliseconds(100))
    let text = try String(contentsOf: diagnostics.log!.output, encoding: .utf8)
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let rows = try text.split(separator: "\n").map { try decoder.decode(DiagnosticSample.self, from: Data($0.utf8)) }
    precondition(rows.map(\.event) == [.start,.sample,.sample,.quit])
    precondition(rows[1].childRetries == 2 && rows[1].totalCPUSeconds != nil && rows[1].childBytes != nil)
    precondition(rows[2].childRetries == 1 && rows[2].measuredCPUSeconds == nil && rows[2].measuredBytes == nil)
    print("PASS non-blocking child retry, flush before quit, no fabricated or duplicate totals")
  }

  static func main() async throws {
    try checkServices()
    try checkChildCPU()
    try await checkDelayedSamples()
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let model = MailModel(paths: paths)
    var prefs = model.prefs
    let address = "sender@example.test"
    var a = Profile()
    a.address = "a@example.test"
    var b = Profile()
    b.address = "b@example.test"
    prefs.profiles = [a, b]
    try model.save(prefs)
    let migrated = try paths.read()
    precondition(migrated.imageLoading == .ask && !migrated.allowLogoRequests)
    precondition(Preferences().buttonSize == .regular && migrated.buttonSize == .regular)
    for size in MailButtonSize.allCases {
      prefs.buttonSize = size
      try model.save(prefs)
      let restored = try paths.read()
      precondition(restored.buttonSize == size && restored.profiles.map(\.id) == [a.id, b.id])
      precondition(restored.sidebar == migrated.sidebar && restored.list == migrated.list && restored.message == migrated.message)
    }
    precondition(MailButtonSize.compact.side < MailButtonSize.regular.side && MailButtonSize.regular.side < MailButtonSize.large.side)
    print("PASS button sizes persist independently of font settings and default to regular for older profiles")
    prefs.downloadSenderLogos = true
    precondition(!migrated.allowsImages(from: address, in: a.id))
    precondition(migrated.allowsImages(from: address, in: a.id, requested: true))
    prefs.profiles[0].imageSenders = [address]
    for mode in ImageLoading.allCases {
      prefs.imageLoading = mode
      try model.save(prefs)
      let saved = try paths.read()
      precondition(saved.imageLoading == mode && saved.allowLogoRequests == (mode != .never))
      precondition(saved.profiles.first?.imageSenders == [address])
      precondition(saved.allowsImages(from: address.uppercased(), in: a.id) == (mode == .always))
      precondition(saved.allowsImages(from: address, in: b.id) == (mode == .always))
      precondition(saved.allowsImages(from: "other@example.test", in: a.id) == (mode == .always))
      precondition(saved.allowsImages(from: address, in: a.id, requested: true) == (mode != .never))
    }
    print("PASS image modes, persistence, legacy settings and inactive per-profile exceptions and logo opt-in")

    let html = "<!-- <head> --><html><head></head><body><img src='https://cdn.example.test/p.png'></body></html>"
    precondition(HTMLMessage.hasRemoteImages(html))
    precondition(HTMLMessage.hasRemoteImages("background:url('https://cdn.example.test/img')"))
    precondition(HTMLMessage.hasRemoteImages("background:image-set(&quot;https://cdn.example.test/img&quot; 1x)"))
    precondition(!HTMLMessage.hasRemoteImages("background:url('data:image/png;base64,abc')"))
    precondition(!HTMLMessage.hasRemoteImages("<img src='kotletter-image://local/abc'><a href='https://example.test/'>"))
    for allow in [true, false] {
      let doc = HTMLMessage.document(html, font: 14, allowRemote: allow)
      let head = doc.components(separatedBy: "<!--")[0]
      precondition(head.contains("Content-Security-Policy") && head.contains("connect-src 'none'"))
      precondition(head.contains("img-src data: kotletter-image:" + (allow ? " https:" : "") + ";"))
      precondition(head.contains("https:") == allow)
      precondition(doc.contains(html))
    }
    print("PASS WebKit policy precedes mail markup and preserves inline images")

    let diag = model.diagnostics
    diag.openSession(model, begin: false)
    let log = diag.log!
    precondition(diag.end == nil && !FileManager.default.fileExists(atPath: log.output.path))
    let trace = SyncTrace(a, source: .afterSend, idleActive: true)
    diag.report(trace, .syncFailed)
    precondition(!FileManager.default.fileExists(atPath: log.syncEvents.path))
    diag.start()
    diag.activityChanged()
    diag.activityChanged()
    precondition((172790...172801).contains(diag.end!.timeIntervalSinceNow))
    let deadline = diag.end
    let raw = #"{"command":"UID_SEARCH_ALL","stage":"snapshot","reason":"limit","folder":"inbox","attempt":2,"status":"NO","code":"LIMIT","raw":"secret"}"#
    let detail = try JSONDecoder().decode(SyncDiagnostic.self, from: Data(raw.utf8))
    precondition(detail.command == .UID_SEARCH_ALL && detail.reason == .limit && detail.folder == .inbox)
    precondition(detail.attempt == 2 && detail.code == .LIMIT && detail.status == .NO)
    let drop = #"{"stage":"idle","command":"IDLE","status":"BYE","reason":"disconnected","state":"logout","transport":"reset","phase":"listening","commandMs":1200}"#
    let dropped = try JSONDecoder().decode(SyncDiagnostic.self, from: Data(drop.utf8))
    precondition(dropped.status == .BYE && dropped.state == .logout && dropped.phase == .listening)
    precondition(dropped.transport == .reset && dropped.commandMs == 1200)
    for kind in ["tcpEOF", "tlsNotify", "private"] {
      let raw = Data(#"{"transport":"eof","closure":"\#(kind)"}"#.utf8)
      let decoded = try JSONDecoder().decode(SyncDiagnostic.self, from: raw)
      precondition(decoded.closure?.rawValue == (kind == "private" ? nil : kind))
    }
    let invalid = #"{"stage":"secret","reason":"a@example.test","folder":"private","command":"secret","attempt":999999,"status":"secret","code":"secret","transport":"secret","state":"secret","phase":"secret","commandMs":-5}"#
    let sanitized = try JSONDecoder().decode(SyncDiagnostic.self, from: Data(invalid.utf8))
    precondition(sanitized.reason == .unknown && sanitized.command == nil && sanitized.attempt == nil)
    precondition(sanitized.folder == nil && sanitized.code == nil && sanitized.status == nil)
    precondition(sanitized.state == nil && sanitized.transport == nil && sanitized.phase == nil && sanitized.commandMs == nil)
    let row = #"{"command":"UID_FETCH_FLAGS","folder":"custom","index":1,"count":2,"totalMs":120,"maxMs":90,"address":"secret@example.test"}"#
    let dns = try JSONDecoder().decode(SyncTimings.self, from: Data("[\(row)]".replacingOccurrences(of: "UID_FETCH_FLAGS", with: "DNS").utf8))
    precondition(dns.rows.first?.command == .DNS)
    let summary = try JSONDecoder().decode(SyncTimings.self, from: Data("[\(row)]".utf8))
    precondition(summary.rows.count == 1 && summary.rows.first?.totalMs == 120)
    for invalid in [row.replacingOccurrences(of: "custom", with: "secret"),
                    row.replacingOccurrences(of: "UID_FETCH_FLAGS", with: "secret"),
                    row.replacingOccurrences(of: "120", with: "-1")] {
      let update = #"{"Timings":[\#(invalid)],"Processed":0,"Loaded":0,"Total":0,"Counted":false,"Folder":""}"#
      let decoded = try JSONDecoder().decode(ProgressEvent.self, from: Data(update.utf8))
      precondition(decoded.Timings?.rows.isEmpty == true)
    }
    diag.report(trace, .syncFailed, detail: detail, timings: summary)
    diag.report(SyncTrace(b, source: .timer), .syncSucceeded)
    diag.report(SyncTrace(a, source: .timer), .syncRetry, detail: sanitized)
    diag.report(SyncTrace(a, source: .timer), .syncSucceeded)
    let events = try String(contentsOf: log.syncEvents, encoding: .utf8)
    precondition(!events.contains("@") && !events.contains("secret") && !events.contains("private"))
    precondition(!events.contains(a.id.uuidString) && !events.contains(root.path))
    let values = try events.split(separator: "\n").map { try JSONSerialization.jsonObject(with: Data($0.utf8)) as! [String: Any] }
    precondition(values.compactMap { $0["event"] as? String } == ["syncFailed", "syncSucceeded", "syncRetry", "syncRecovered"])
    let keys = values.compactMap { $0["profile"] as? String }
    precondition(keys.count == 4 && keys[0] != keys[1] && keys[0] == keys[3])
    let attributes = try FileManager.default.attributesOfItem(atPath: log.syncEvents.path)
    precondition((attributes[.posixPermissions] as? NSNumber)?.intValue == 0o600)
    precondition(values[0]["release"] as? String == Locations.releaseID && values[0]["idleActive"] as? Bool == true)
    precondition((values[0]["timings"] as? [[String:Any]])?.first?["command"] as? String == "UID_FETCH_FLAGS")
    print("PASS per-profile recovery, restricted diagnostic fields, release identifier and file permissions")
    diag.arrivals += 1
    diag.record(.sample)
    diag.closeSession()
    diag.report(trace, .syncFailed)
    let resumed = LocalDiagnostics()
    resumed.openSession(model, begin: true)
    precondition(!resumed.previousInterrupted && resumed.end == deadline)
    resumed.record(.stopped)
    resumed.report(trace, .syncFailed)
    precondition(resumed.end == nil && log.resumeDate() == nil)
    try JSONEncoder().encode(Date.distantPast).write(to: log.deadline)
    let expired = LocalDiagnostics()
    expired.openSession(model, begin: false)
    precondition(expired.previousInterrupted && expired.end == nil && log.resumeDate() == nil)
    expired.closeSession()
    expired.report(trace, .syncFailed)
    let finalEvents = try String(contentsOf: log.syncEvents, encoding: .utf8)
    precondition(finalEvents == events)
    let text = try String(contentsOf: log.output, encoding: .utf8)
    precondition(!text.contains("@") && !text.contains(a.id.uuidString) && !text.contains(root.path))
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    let rows = try text.split(separator: "\n").map { try decoder.decode(DiagnosticSample.self, from: Data($0.utf8)) }
    precondition(rows.map(\.event) == [.start, .sample, .quit, .resumed, .stopped, .finished])
    precondition(rows[1].profiles == 2 && rows[1].arrivals == 1 && rows[1].processBytes > 0)
    precondition(rows.allSatisfy { $0.childCPUSeconds != nil && $0.totalCPUSeconds != nil })
    precondition(rows.allSatisfy { $0.activity != nil && $0.uptimeSeconds! > 0 && $0.childBytes != nil })
    print("PASS diagnostic opt-in, restart, stop, expiry and private metrics")

    // A symlink in the diagnostic directory must not redirect log writes.
    let isolated = DiagnosticLog(directory: root.appendingPathComponent("isolated"))
    try isolated.prepare()
    try FileManager.default.createSymbolicLink(at: isolated.syncEvents, withDestinationURL: log.syncEvents)
    do {
      try isolated.write(trace.entry(.syncFailed, detail: detail))
      preconditionFailure("followed symlink")
    } catch is Failure {}
    print("PASS diagnostics refuse symbolic links")
  }
}
#endif
