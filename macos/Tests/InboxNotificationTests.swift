// Run with Tests/inbox-notifications.sh using only temporary mailboxes.
import AppKit

@main @MainActor struct InboxNotificationTests {
  static func checkDelays() {
    let drop = SyncDiagnostic(stage: .idle, reason: .disconnected)
    var a = IdleBackoff(), b = IdleBackoff()
    var time = ContinuousClock.now
    for delay in [2, 4, 8, 15, 30, 60, 60] {
      a.ready(at: time)
      time += .seconds(59)
      precondition(a.disconnected(drop, at: time) == delay)
      time += .seconds(delay)
    }
    precondition(b.disconnected(drop, at: time) == 2)
    precondition(b.disconnected(drop, at: time + .seconds(100)) == 4)
    a.ready(at: time)
    precondition(a.disconnected(drop, at: time + .seconds(60)) == 1)
    precondition(a.disconnected(drop, at: time + .seconds(61)) == 2)
    var yandex = IdleBackoff(host: "IMAP.Yandex.ru.")
    for delay in [2, 4, 5, 5, 5, 5] {
      yandex.ready(at: time)
      time += .seconds(15)
      precondition(yandex.disconnected(drop, at: time) == delay)
    }
    for delay in [2, 4, 8, 15, 30, 60, 60] {
      if delay == 8 { yandex.ready(at: time) }
      precondition(yandex.disconnected(drop, at: time) == delay)
    }
    yandex.ready(at: time)
    precondition(yandex.disconnected(drop, at: time + .seconds(29)) == 5)
    yandex.ready(at: time)
    precondition(yandex.disconnected(drop, at: time + .seconds(30)) == 1)
    yandex.ready(at: time)
    precondition(yandex.disconnected(drop, at: time + .seconds(60)) == 1)
    yandex.ready(at: time)
    precondition(yandex.disconnected(drop, at: time + .seconds(5)) == 2)
    for reason: SyncDiagnostic.Reason in [.authentication, .credentials, .tls, .denied, .session, .limit] {
      precondition(a.disconnected(SyncDiagnostic(stage: .login, reason: reason)) == nil)
    }
    print("PASS per-profile retry ladder, stable reset, handshake loss and permanent failures")
  }

  static func wait(_ message: String, _ condition: () -> Bool) async throws {
    let deadline = ContinuousClock.now + .seconds(5)
    while !condition() {
      guard ContinuousClock.now < deadline else { throw Failure(message) }
      try await Task.sleep(for: .milliseconds(10))
    }
  }

  static func main() async throws {
    checkDelays()
    _ = NSApplication.shared
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let store = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let m = MailModel(paths: store, readCredentials: { account in
      Credentials(imap: Secret(login:"anna", password:"fixture")).editing(account)
    })
    defer { m.suspendNotifications() }
    func account(_ name: String) throws -> Profile {
      var p = Profile()
      p.imap.host = name + ".example.test"
      p.address = "anna@" + p.imap.host
      p.configured = true
      try m.replace(p)
      return p
    }
    func calls(_ p: Profile) -> String {
      (try? String(contentsOf: root.appendingPathComponent(p.id.uuidString + "-calls"), encoding: .utf8)) ?? ""
    }
    let instant = try account("instant")
    let timer = try account("timer")
    let lost = try account("lost")
    precondition(m.prefs.checkInterval == .tenSeconds && m.prefs.instantMail)
    m.selected = instant.id
    m.diagnostics.openSession(m, begin: true)
    defer { m.diagnostics.record(.stopped); m.diagnostics.closeSession() }
    await m.start()
    try await wait("initial check") {
      m.busy.isEmpty && m.inboxNotifications.listening == [instant.id, lost.id]
    }
    precondition(m.inFlight == 0 && m.syncWorkers.isEmpty)
    let decoder = JSONDecoder()
    decoder.dateDecodingStrategy = .iso8601
    try await wait("activity boundary persisted after child exit") {
      guard let log = try? String(contentsOf: m.diagnostics.log!.output, encoding: .utf8) else { return false }
      let samples = log.split(separator: "\n").compactMap { try? decoder.decode(DiagnosticSample.self, from: Data($0.utf8)) }
      return samples.last(where: { $0.event == .activity })?.syncing == 0
    }
    let snapshots = try String(contentsOf: m.diagnostics.log!.output, encoding: .utf8)
    let modes = try snapshots.split(separator: "\n").map { try decoder.decode(DiagnosticSample.self, from: Data($0.utf8)) }
    let transitions = modes.filter { $0.event == .activity }
    precondition(transitions.first?.syncing ?? 0 > 0 && transitions.last?.syncing == 0)
    precondition(transitions.first!.uptimeSeconds! < transitions.last!.uptimeSeconds!)
    print("PASS sub-minute synchronization captured at start and end")
    let now = ContinuousClock.now
    for tick in 1...29 {
      precondition(m.inboxNotifications.poll(instant.id, now: now + .seconds(10*tick), fallback: {}) == .skip)
    }
    precondition(m.inboxNotifications.poll(instant.id, now: now + .seconds(301), fallback: {}) == .full)
    precondition(m.inboxNotifications.poll(instant.id, full: true, fallback: {}) == .full)
    precondition(m.inboxNotifications.poll(timer.id, fallback: {}) == .full)
    m.pollMail()
    try await wait("unsupported server polling") { m.busy.isEmpty && calls(timer) == "ff" }
    precondition(calls(instant) == "f")
    print("PASS 29 ten-second ticks skipped for IDLE only, fallback timer still checks the other account")

    await m.acquireFolderEdit(instant.id)
    try await wait("disconnect") { !m.inboxNotifications.listening.contains(lost.id) }
    try await Task.sleep(for: .milliseconds(250))
    precondition(calls(instant) == "f")
    m.pollMail()
    precondition(!m.busy.contains(lost.id) && calls(lost) == "f")
    m.pollMail(now: .now + .seconds(6))
    try await wait("outage checks INBOX only") { calls(lost) == "fi" }
    m.finishProfileOperation(instant.id)
    try await wait("one queued inbox check") { m.busy.isEmpty && calls(instant) == "fi" }
    try await Task.sleep(for: .milliseconds(220))
    precondition(calls(instant) == "fi" && m.alert == nil)
    print("PASS eight signals coalesced behind folder edit, disconnected profile falls back independently")

    m.pollMail(now: now + .seconds(301))
    try await wait("periodic full check") { m.busy.isEmpty && calls(instant) == "fif" }
    let accounts = [instant, timer, lost]
    let beforeManual = accounts.map(calls)
    precondition(accounts.allSatisfy { m.statuses.sidebarText($0.id) == nil })
    m.syncProfiles()
    try await wait("manual full check") { m.busy.isEmpty && calls(instant) == "fifm" }
    precondition(accounts.map(calls) == beforeManual.map { $0 + "m" })
    precondition(accounts.allSatisfy { m.statuses.sidebarText($0.id)?.contains(L("checkedAt")) == true })
    print("PASS periodic reconciliation and manual action both check all folders")

    m.sync(instant, scheduled: true, inboxOnly: true, source: .inboxChange)
    m.syncProfiles()
    try await wait("manual request during INBOX refresh") { m.busy.isEmpty && calls(instant) == "fifmim" }
    precondition(m.statuses.sidebarText(instant.id)?.contains(L("checkedAt")) == true)
    m.sync(instant)
    try await wait("manual profile retries skipped UIDs") { m.busy.isEmpty && calls(instant) == "fifmimm" }
    var edited = instant
    edited.name = "Основная почта"
    m.sync(instant)
    try await m.storeProfile(edited, credentials: Credentials(imap: Secret(login: "anna", password: "fixture")).editing(edited), mapping: nil)
    precondition(m.profile?.displayName == edited.name && m.inboxNotifications.listening.contains(instant.id))
    m.sync(instant)
    let remote = try await m.discoverFolders(instant)
    precondition(remote.contains { $0.Remote == "INBOX" })
    m.sync(instant)
    try await m.applyRules(instant)
    try await wait("applied rules and follow-up sync") { m.busy.isEmpty }
    precondition(m.alert == nil)
    print("PASS manual request during inbox refresh, saving settings, discovery and rules during sync")

    m.sync(instant)
    m.pauseSync(instant)
    try await wait("pause") { m.busy.isEmpty && !m.inboxNotifications.listening.contains(instant.id) }
    let paused = calls(instant)
    m.pollMail()
    try await wait("poll while paused") { m.busy.isEmpty }
    precondition(calls(instant) == paused)
    m.resumeSync(instant)
    try await wait("resume") { m.busy.isEmpty && m.inboxNotifications.listening.contains(instant.id) }
    let resumed = calls(instant)
    m.suspendNotifications()
    m.pollMail()
    try await Task.sleep(for: .milliseconds(700))
    precondition(calls(instant) == resumed && m.inboxNotifications.listening.isEmpty)
    m.resumeNotifications()
    try await wait("wake") { m.busy.isEmpty && m.inboxNotifications.listening.contains(instant.id) }
    try await wait("live arrival") { m.busy.isEmpty && calls(instant) == resumed + "fi" }
    print("PASS pause, resume, sleep, wake, automatic inbox refresh without a polling tick")

    var prefs = m.prefs
    prefs.instantMail = false
    try m.save(prefs)
    m.notificationPreferenceChanged()
    m.pollMail()
    try await wait("timer only") { m.busy.isEmpty }
    precondition(m.inboxNotifications.listening.isEmpty && calls(instant) == resumed + "fif")
    print("PASS preference returns to timer without stale notifications")
    try await wait("manual results cleared") { accounts.allSatisfy { m.statuses.sidebarText($0.id) == nil } }
    print("PASS manual results are temporary for all three profiles")

    precondition(m.diagnostics.failures == 0)
    let diagnostic = try account("diagnostic")
    await m.acquireFolderEdit(diagnostic.id)
    m.requestSync(diagnostic, source: .afterSend)
    m.finishProfileOperation(diagnostic.id)
    try await wait("failure after reconnect") { m.busy.isEmpty }
    precondition(m.diagnostics.failures == 1)
    m.pollMail()
    try await wait("automatic recovery") { m.busy.isEmpty }
    let records = try String(contentsOf: m.diagnostics.log!.syncEvents, encoding: .utf8)
    precondition(!records.contains("@") && !records.contains("private mailbox") && !records.contains("fixture"))
    let rows = try records.split(separator: "\n").map { try JSONSerialization.jsonObject(with: Data($0.utf8)) as! [String: Any] }
    let idleErrors = rows.filter { $0["event"] as? String == "idleFailed" }
    precondition(rows.contains { $0["event"] as? String == "syncSucceeded"
      && ($0["timings"] as? [[String:Any]])?.first?["totalMs"] as? Int == 17 })
    precondition(!idleErrors.isEmpty && idleErrors.allSatisfy { $0["profile"] as? String == SyncTrace(lost, source: .idle).entry(.idleReady, detail: nil).profile })
    precondition((idleErrors[0]["detail"] as? [String: Any])?["reason"] as? String == "disconnected")
    precondition((idleErrors[0]["detail"] as? [String: Any])?["retryDelaySeconds"] as? Int == 2)
    precondition(rows.contains { $0["event"] as? String == "idleUnsupported" })
    precondition(rows.contains { $0["event"] as? String == "idlePollDeferred" })
    precondition(rows.contains { $0["source"] as? String == "idleFallback" && $0["inboxOnly"] as? Bool == true })
    precondition(rows.contains { $0["source"] as? String == "inboxChange" && $0["inboxOnly"] as? Bool == true })
    let key = SyncTrace(diagnostic, source: .afterSend).entry(.syncFailed, detail: nil).profile
    let events = rows.filter { $0["profile"] as? String == key }
    precondition(events.compactMap { $0["event"] as? String } == ["syncRetry", "syncFailed", "syncRecovered"])
    precondition(events.compactMap { $0["source"] as? String } == ["afterSend", "afterSend", "timer"])
    let error = events[1]["detail"] as! [String: Any]
    precondition(error["attempt"] as? Int == 2 && error["command"] as? String == "UID_SEARCH_UNSEEN")
    precondition(m.diagnostics.failures == 1)
    print("PASS IDLE loss distinct from sync failure, deferred origin, worker retry and automatic recovery")

    let streams = InboxNotifications()
    defer { streams.stopAll() }
    let id = UUID()
    var watch = Request(action: "watchInbox")
    watch.endpoint = Endpoint(host: "recover.example.test", port: 993)
    watch.secret = Secret(login: "anna", password: "fixture")
    var history = [SyncTrace.Event]()
    var signals = 0
    func subscribe() {
      streams.afterFullCheck(id, request: watch, cursor: InboxCursor(Valid: 1, Next: 1, Count: 0),
        report: { event, _ in history.append(event) }, changed: { signals += 1 })
    }
    let due = ContinuousClock.now + .seconds(301)
    subscribe()
    try await wait("first idle failure") { history.last == .idleFailed }
    var polls = 0
    precondition(streams.poll(id, fallback: { polls += 1 }) == .deferred)
    precondition(streams.poll(id, fallback: { polls += 1 }) == .skip)
    streams.updateCursor(id, InboxCursor(Valid: 1, Next: 2, Count: 1))
    try await wait("independent IDLE reconnect") { signals == 1 }
    precondition(history == [.idleReady, .idleFailed, .idleRetry, .idleReady, .idleChange])
    precondition(streams.poll(id, fallback: {}) == .skip && streams.poll(id, now: due, fallback: {}) == .full)
    streams.stop(id)
    history = []
    subscribe()
    try await wait("repeated loss") { history.filter { $0 == .idleFailed }.count == 2 }
    precondition(streams.poll(id, fallback: { polls += 1 }) == .deferred)
    precondition(history == [.idleReady, .idleFailed, .idleRetry, .idleReady, .idleFailed])
    let waiting = ContinuousClock.now
    streams.afterFullCheck(id, request: watch, cursor: InboxCursor(Valid: 1, Next: 2, Count: 1)) {
      preconditionFailure("Fallback poll created a second listener")
    }
    try await wait("second independent IDLE reconnect") { signals == 2 }
    precondition(ContinuousClock.now - waiting >= .milliseconds(3850))
    precondition(history.suffix(3) == [.idleRetry, .idleReady, .idleChange])
    precondition(streams.poll(id, fallback: {}) == .skip)
    streams.stop(id)
    history = []
    subscribe()
    try await wait("before pause") { history.last == .idleFailed }
    precondition(streams.poll(id, fallback: { polls += 1 }) == .deferred)
    streams.stop(id)
    try await Task.sleep(for: .milliseconds(2200))
    precondition(history == [.idleReady, .idleFailed] && streams.listening.isEmpty && polls == 0)
    print("PASS quick IDLE reconnect, missed change, preserved deadline, bounded retry and pause")

    let quick = InboxNotifications(recoveryWindow: .milliseconds(300))
    defer { quick.stopAll() }
    func lose() async throws {
      history = []
      quick.afterFullCheck(id, request: watch, cursor: InboxCursor(Valid: 1, Next: 1, Count: 0),
        report: { event, _ in history.append(event) }, changed: { preconditionFailure("unexpected signal") })
      try await wait("connection lost") { history.last == .idleFailed }
      precondition(quick.poll(id, fallback: { polls += 1 }) == .deferred)
    }
    try await lose()
    precondition(quick.poll(id, fallback: { polls += 1 }) == .skip)
    try await wait("deferred poll fires once") { polls == 1 }
    precondition(quick.poll(id, fallback: {}) == .inbox)
    quick.stop(id)
    try await lose()
    quick.stop(id)
    try await lose()
    precondition(quick.poll(id, now: .now + .seconds(301), fallback: {}) == .full)
    try await Task.sleep(for: .milliseconds(450))
    precondition(polls == 1)
    print("PASS one deferred fallback, cancellation on stop, replacement and periodic full check")

    // Both streams retry after two seconds. Only the first gets an IDLE
    // acknowledgement. The second failure must not restart its grace period.
    let reconnect = InboxNotifications(recoveryWindow: .seconds(4))
    defer { reconnect.stopAll() }
    let down = UUID()
    var losses = 0, acknowledgements = 0, fallbackIDs = [UUID]()
    for (profile, host) in [(id, "lost.example.test"), (down, "unready.example.test")] {
      watch.endpoint = Endpoint(host: host, port: 993)
      reconnect.afterFullCheck(profile, request: watch, cursor: InboxCursor(Valid: 1, Next: 1, Count: 0),
        report: { event, _ in
          if event == .idleFailed && profile == down { losses += 1 }
          if event == .idleReady && profile == id { acknowledgements += 1 }
        }, changed: { preconditionFailure("unchanged inbox") })
    }
    try await wait("two independent drops") {
      acknowledgements == 1 && losses == 1 && reconnect.listening.isEmpty
    }
    for profile in [id, down] {
      precondition(reconnect.poll(profile, fallback: { fallbackIDs.append(profile) }) == .deferred)
    }
    try await wait("ready cancels, failed retry preserves original deadline") {
      acknowledgements >= 2 && losses >= 2 && !fallbackIDs.isEmpty
    }
    try await Task.sleep(for: .seconds(1))
    precondition(fallbackIDs == [down])
    print("PASS reconnect without a change cancels the tick, failed handshake never delays another profile")
  }
}
