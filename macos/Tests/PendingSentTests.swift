// Isolated bridge from Transport/mailcore/ui_test.go. No real mail or credentials.
#if UI_TEST_HOST
import Foundation

@main @MainActor struct PendingSentTests {
  static func main() async throws {
    guard let bridge = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail"),
      try String(contentsOf: bridge, encoding: .utf8).contains("TestUIBridge")
    else { throw Failure("Use the test bridge only.") }
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    func model() -> MailModel {
      MailModel(paths: paths, readCredentials: { account in
        let secret = Secret(login: "anna", password: "fixture")
        return Credentials(imap: secret, smtp: secret).editing(account)
      })
    }
    var p = Profile()
    p.address = "anna@example.test"
    p.imap.host = "ready.example.test"
    p.smtp.host = p.imap.host
    p.configured = true
    p.syncPaused = true

    func submit(_ m: MailModel, _ to: String, expectSuccess: Bool = false) async throws -> String {
      m.compose()
      m.draft = Draft(from: p.address, to: to, subject: "Demo", body: "Test")
      try m.persistDraft()
      var r = try await m.network("send", p)
      r.draft = m.draft
      r.draftKey = m.draftKey
      r.draftDigest = try m.draft.submissionDigest()
      do {
        let ok = try await m.call(r, Bool.self)
        precondition(ok && expectSuccess)
        m.finishSentDraft(p, key: m.draftKey, digest: r.draftDigest!)
      } catch {
        if expectSuccess { throw error }
      }
      return m.draftKey
    }

    let first = model()
    try first.replace(p)
    first.selected = p.id
    let key = try await submit(first, "unknown@example.test")
    let m = model()
    await m.start()
    precondition(m.prefs.profiles.first?.syncPaused == true)
    guard let message = m.pendingSent[p.id]?.first, message.DraftKey == key else {
      throw Failure("Lost pending send during restart.")
    }
    let found = try await m.reviewSubmission(message, profile: p, sent: nil)
    precondition(!found && m.pendingSent[p.id]?.count == 1)
    m.compose(savedKey: key)
    _ = try await m.reviewSubmission(message, profile: p, sent: true)
    precondition(m.pendingSent[p.id] == nil && !m.composing)
    precondition(!FileManager.default.fileExists(atPath: m.draftURL(p,key).path))
    for sent in [true, false] {
      let next = try await submit(m, "unknown@example.test")
      await m.reloadPendingSent(p)
      guard let pending = m.pendingSent[p.id]?.first else { throw Failure("Missing pending send.") }
      if sent {
        m.draft.body += " edited"
        try m.persistDraft()
      }
      _ = try await m.reviewSubmission(pending, profile: p, sent: sent)
      precondition(m.pendingSent[p.id] == nil && m.composing)
      precondition(FileManager.default.fileExists(atPath: m.draftURL(p,next).path))
    }
    let ok = try await submit(m, "accepted@example.test", expectSuccess: true)
    precondition(!m.composing && !FileManager.default.fileExists(atPath: m.draftURL(p,ok).path))
    let rejected = try await submit(m, "reject@example.test")
    await m.reloadPendingSent(p)
    precondition(m.pendingSent[p.id] == nil && FileManager.default.fileExists(atPath: m.draftURL(p,rejected).path))
    precondition(m.prefs.profiles.first?.syncPaused == true && m.busy.isEmpty)
    print("SMTP recovery tests passed")

    p.signature = MailSignature(text: "Anna", html: "<b>Anna</b>")
    var other = p
    other.id = UUID()
    other.key = UUID()
    other.address = "second@example.test"
    other.smtp.host = "other.example.test"
    other.signature = MailSignature(text: "Second", html: "<i>Second</i>")
    try m.replace(p)
    try m.replace(other)
    m.compose()
    let switchingKey = m.draftKey
    let oldURL = m.draftURL(p, switchingKey), newURL = m.draftURL(other, switchingKey)
    let attachment = root.appendingPathComponent("example.txt")
    try Data("fixture".utf8).write(to: attachment)
    let edited = Draft(from: p.address, to: "other@example.test", cc: "copy@example.test", subject: "Switched",
      body: "Body\nAnna", html: "<div>Body</div><div class=\"kotletter-signature\"><b>Anna</b></div>", paths: [attachment.path])
    m.composer.edit(edited, at: oldURL) { fatalError("Autosave failed") }
    m.sendingDrafts.insert(oldURL)
    precondition((try? m.changeSender(other.id)) == nil && m.draft == edited)
    m.sendingDrafts.remove(oldURL)
    try m.changeSender(other.id)
    try await Task.sleep(for: .milliseconds(500))
    guard m.selected == p.id, m.draftProfile?.id == other.id, m.draft.from == other.address,
          m.draft.to == edited.to, m.draft.cc == edited.cc, m.draft.paths == edited.paths,
          m.draft.body == "Body\nSecond", m.draft.html.contains("<i>Second</i>"),
          !FileManager.default.fileExists(atPath: oldURL.path),
          try JSONDecoder().decode(Draft.self, from: Data(contentsOf: newURL)) == m.draft
    else { throw Failure("Sender switch lost content or draft ownership") }
    let sentDraft = m.draft
    m.composing = false
    m.choose(other, "Черновики")
    m.compose(savedKey: switchingKey)
    precondition(m.draft == sentDraft && m.draftProfile?.id == other.id)
    try m.changeSender(p.id)
    m.draft.body = "Body\nPersonal"
    m.draft.html = "<div>Body</div><div class=\"kotletter-signature\">Personal</div>"
    try m.persistDraft()
    try m.changeSender(other.id)
    precondition(m.draft.body == "Body\nPersonal" && m.draft.html.contains("Personal"))
    try m.changeSender(p.id)
    var r = try await m.network("send", m.draftProfile!)
    r.draft = m.draft
    r.draftKey = switchingKey
    r.draftDigest = try m.draft.submissionDigest()
    let success = try await m.call(r, Bool.self)
    precondition(success && r.profile == p.id.uuidString && r.endpoint == p.smtp)
    m.finishSentDraft(p, key: switchingKey, digest: r.draftDigest!)
    precondition(!m.composing && !FileManager.default.fileExists(atPath: oldURL.path))
    for mailbox in [p, other] {
      var query = m.request("list", mailbox)
      query.folder = "Отправленные"
      let page = try await m.call(query, MailPage.self)
      precondition(page.items.filter { $0.Subject == "Switched" }.count == (mailbox.id == p.id ? 1 : 0))
    }
    m.compose()
    precondition(m.draft.from == other.address)
    let conflictingURL = m.draftURL(p, m.draftKey)
    try FileManager.default.createDirectory(at: conflictingURL.deletingLastPathComponent(), withIntermediateDirectories: true)
    try Data("existing".utf8).write(to: conflictingURL)
    guard (try? m.changeSender(p.id)) == nil, m.draft.from == other.address,
          try Data(contentsOf: conflictingURL) == Data("existing".utf8)
    else { throw Failure("Conflicting draft was overwritten") }
    m.draft.replaceAutomaticSignature(other.signature, with: nil)
    precondition(m.draft.body.isEmpty && m.draft.html.isEmpty)
    m.draft.replaceAutomaticSignature(nil, with: p.signature)
    precondition(m.draft.body == "\n\nAnna" && m.draft.html.contains("<b>Anna</b>"))
    m.compose(mailing: true)
    precondition(!m.canChooseSender)
    print("PASS draft ownership, delayed autosave, attachment, edited signature, reopened draft, Sent isolation and default sender")

    var live = Profile()
    live.address = "parallel@example.test"
    live.imap.host = "parallel.example.test"
    live.smtp.host = live.imap.host
    live.configured = true
    live.syncPaused = false
    let concurrent = model()
    try concurrent.replace(live)
    concurrent.selected = live.id
    func marker(_ name: String) -> URL { root.appendingPathComponent(live.id.uuidString + "-" + name) }
    func exists(_ name: String) -> Bool { FileManager.default.fileExists(atPath: marker(name).path) }
    func waitFor(_ reason: String, _ done: () -> Bool) async throws {
      let end = ContinuousClock.now + .seconds(10)
      while !done() {
        guard ContinuousClock.now < end else { throw Failure(reason) }
        try await Task.sleep(for: .milliseconds(25))
      }
    }
    func checkSentCopy() async throws {
      var query = concurrent.request("list", live)
      query.folder = "Отправленные"
      query.group = false
      let page = try await concurrent.call(query, MailPage.self)
      precondition(page.total == 1 && page.items.first?.Subject == "Parallel send")
    }
    concurrent.sync(live)
    try await waitFor("Test sync failed to acquire the profile lock") { exists("held") }
    guard let worker = concurrent.syncWorkers[live.id] else { throw Failure("Missing active sync worker") }
    concurrent.compose()
    concurrent.draft = Draft(from: live.address, to: "accepted@example.test", subject: "Parallel send",
      body: "Test", paths: [attachment.path])
    try concurrent.persistDraft()
    let liveKey = concurrent.draftKey
    try await concurrent.submitSavedDraft(concurrent.draft, key: liveKey, profile: live)
    precondition(!concurrent.composing && concurrent.sendingDrafts.isEmpty)
    precondition(!FileManager.default.fileExists(atPath: concurrent.draftURL(live, liveKey).path))
    try await checkSentCopy()
    guard concurrent.busy.contains(live.id), concurrent.syncWorkers[live.id] === worker,
      exists("smtp"), !exists("filed") else { throw Failure("SMTP waited for the IMAP refresh") }
    try Data().write(to: marker("release"))
    try await waitFor("Sent copy was not filed after the refresh") {
      exists("filed") && !concurrent.busy.contains(live.id)
    }
    try await checkSentCopy()
    print("PASS one SMTP submission with attachment during locked sync and one deferred Sent copy")
  }
}
#endif
