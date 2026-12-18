// Exercise the real model, draft writer and mail worker, with test-only IMAP/SMTP.
#if UI_TEST_HOST
import CryptoKit
import Foundation

@main @MainActor struct AttachmentMigrationTests {
  enum Upgrade: String, CaseIterable { case correct39, wrong39, empty39, cancel39 }
  enum Move: String, CaseIterable { case filesOnly, entireMail, preview, send, cleanup, otherProfile }
  struct State: Decodable { let cleanup: Bool }

  static func main() async throws {
    guard let bridge = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail"),
          try String(contentsOf: bridge, encoding: .utf8).contains("TestUIBridge")
    else { throw Failure("Only the isolated test bridge is allowed") }
    setbuf(stdout, nil)
    let base = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: base) }
    for test in Upgrade.allCases {
      try await upgrade(test, base.appendingPathComponent(test.rawValue))
      print("PASS SEC-11 migration", test.rawValue)
    }
    for test in Move.allCases {
      try await relocate(test, base.appendingPathComponent(test.rawValue))
      print("PASS SEC-14", test.rawValue)
    }
  }

  static func account(_ address: String) -> Profile {
    var p = Profile()
    p.configured = true
    p.syncPaused = true
    p.address = address
    p.imap.host = "attachments.example.test"
    p.smtp.host = p.imap.host
    return p
  }

  static func session(_ paths: Locations, remove: @escaping (UUID) throws -> Void = { _ in
    throw Failure("unexpected credential removal")
  }) -> MailModel {
    let m = MailModel(paths: paths, deferStorage: true, readCredentials: { profile in
      let secret = Secret(login: "fixture", password: "fixture")
      return Credentials(imap: secret, smtp: secret).editing(profile)
    }, removeCredentials: remove)
    m.disableAutomaticPollingForTests()
    return m
  }

  static func seed(_ paths: Locations, _ accounts: [Profile], jobs: [ProfileRemoval]? = nil) async throws {
    try paths.prepare()
    let model = session(paths)
    var prefs = Preferences()
    prefs.profiles = accounts
    prefs.pendingRemovals = jobs
    for p in accounts {
      var r = model.request("mappingFixture", p)
      r.size = 2
      guard try await model.call(r, Bool.self) else { throw Failure("mail fixture") }
    }
    try paths.save(prefs)
  }

  static func upgrade(_ test: Upgrade, _ base: URL) async throws {
    let fm = FileManager.default
    let folder = base.appendingPathComponent("external/attachments")
    let parked = base.appendingPathComponent("original")
    let paths = Locations(root: base.appendingPathComponent("local"), attachments: folder)
    let p = account("one@example.test")
    let source = folder.appendingPathComponent(p.id.uuidString + "/" + String(repeating: "a", count: 64))
    let bytes = Data("original".utf8)
    try PrivateFiles.directory(source.deletingLastPathComponent())
    try bytes.write(to: source)
    let original = try paths.currentAttachmentStoreID()
    let swapped = test == .wrong39 || test == .empty39
    if swapped {
      try fm.moveItem(at: folder, to: parked)
      try PrivateFiles.directory(folder)
      if test == .wrong39 {
        try PrivateFiles.directory(source.deletingLastPathComponent())
        try Data("different".utf8).write(to: source)
      }
    }
    let recorded = try paths.currentAttachmentStoreID()
    let jobs = (0..<2).map { _ in ProfileRemoval(id: UUID(), key: UUID(), attachmentStoreID: recorded) }
    let pending = test == .cancel39 ? jobs : nil
    try await seed(paths, [p], jobs: pending)
    // Exact build 39 format, with no evidence of a user's decision.
    let binding = paths.settings.appendingPathComponent("attachment-store.id")
    try PrivateFiles.write(recorded, to: binding)
    guard recorded.count == 32, swapped == (original != recorded) else { throw Failure("old binding") }
    var removed: [UUID] = []
    func start() async -> MailModel {
      let m = session(paths) { removed.append($0) }
      await m.start()
      return m
    }
    let first = await start()
    guard first.needsAttachmentApproval, first.attachmentApproval?.id == recorded,
          first.rows.count == 2, try paths.boundAttachmentStoreID() == nil,
          (try? paths.verifiedAttachments()) == nil, removed.isEmpty else { throw Failure("implicit approval") }
    do { try first.delete(p); throw Failure("unapproved deletion") } catch is AttachmentStoreUnavailable {}
    first.attachmentApproval = nil
    let second = await start()
    guard second.needsAttachmentApproval, second.rows.count == 2, try Data(contentsOf: binding) == recorded,
          removed.isEmpty else { throw Failure("approval persisted after cancellation") }
    if swapped {
      let other = base.appendingPathComponent("other")
      if test == .empty39 {
        guard try fm.contentsOfDirectory(atPath: folder.path).isEmpty else { throw Failure("empty drive changed") }
      } else {
        guard try Data(contentsOf: source) == Data("different".utf8) else { throw Failure("replacement modified") }
      }
      guard let stale = second.attachmentApproval else { throw Failure("missing proposal") }
      try fm.moveItem(at: folder, to: other)
      try fm.moveItem(at: parked, to: folder)
      do { try second.confirmAttachmentStore(stale); throw Failure("stale approval") }
      catch is AttachmentStoreUnavailable {}
    }
    try second.requestAttachmentApproval()
    guard let proposal = second.attachmentApproval, proposal.id == original else { throw Failure("original missing") }
    try second.confirmAttachmentStore(proposal)
    let next = await start()
    guard !next.needsAttachmentApproval, next.attachmentApproval == nil,
          try paths.boundAttachmentStoreID() == original, try paths.readAttachment(source) == bytes,
          removed.isEmpty else { throw Failure("wrong binding after restart") }
    if let pending {
      guard next.prefs.pendingRemovals == pending, !next.prefs.hasRetryableCleanup else { throw Failure("old jobs") }
      try next.confirmRecoveredRemoval(pending[0], approving: original)
      let last = await start()
      guard removed == [pending[0].key], last.prefs.pendingRemovals == [pending[1]],
            !last.prefs.hasRetryableCleanup else { throw Failure("approval leaked to another removal") }
    }
  }

  static func relocate(_ test: Move, _ base: URL) async throws {
    let fm = FileManager.default
    let root = base.appendingPathComponent("local")
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let p = account("one@example.test")
    let owner = test == .otherProfile ? account("two@example.test") : p
    try await seed(paths, owner.id == p.id ? [p] : [p, owner])
    let m = session(paths)
    await m.start()
    var sync = try await m.network("sync", p)
    sync.folder = "Входящие"
    guard try await m.call(sync, Bool.self) else { throw Failure("test IMAP") }
    await m.refresh()
    guard let id = m.rows.first(where: { $0.Subject == "Sample" })?.id else { throw Failure("sample mail") }
    m.forward(p, ids: [id], source: id)
    for _ in 0..<200 where m.draft.paths.isEmpty { try await Task.sleep(for: .milliseconds(20)) }
    let bytes = Data("received attachment".utf8)
    let key = SHA256.hash(data: bytes).map { String(format: "%02x", $0) }.joined()
    let stable = p.id.uuidString + "/" + key
    let original = paths.attachments.appendingPathComponent(stable)
    guard m.draft.paths == [stable], let name = m.draft.filenames?[stable],
          try paths.readAttachment(original) == bytes else { throw Failure("portable forward") }
    let draftKey = m.draftKey
    var saved = m.draft
    saved.to = "to@example.test"
    saved.from = owner.address
    if [.preview, .send, .cleanup].contains(test) {
      // Existing absolute references must survive even before the next edit.
      saved.paths = [original.path]
      saved.filenames = [original.path: name]
    }
    if owner.id != p.id {
      try m.composer.transfer(saved, from: m.draftURL(p, draftKey), to: m.draftURL(owner, draftKey))
    } else {
      m.draft = saved
      try m.persistDraft()
    }
    let suite = "ru.kotletter.tests." + UUID().uuidString
    let defaults = UserDefaults(suiteName: suite)!
    defer { defaults.removePersistentDomain(forName: suite) }
    let next = try paths.relocated(to: base, filesOnly: ![.entireMail, .send, .otherProfile].contains(test), defaults: defaults)
    let current = next.attachments.appendingPathComponent(stable)
    guard try next.readAttachment(current) == bytes else { throw Failure("file missing after copy") }
    // Neither preview nor the worker may follow a saved absolute path.
    try Data("obsolete".utf8).write(to: original)
    let later = session(next)
    await later.start()
    later.choose(owner, "Черновики")
    later.compose(savedKey: draftKey)
    let local = base.appendingPathComponent("local.txt")
    guard later.draft == saved, let reference = later.draft.paths.first,
          let url = later.draft.attachmentURL(reference, in: next), url.path == current.path,
          later.draft.attachmentURL(local.path, in: next)?.path == local.path
    else { throw Failure("draft moved incorrectly") }
    let preview = FilePreview(source: url, name: name, received: true, paths: next)
    defer { preview.close() }
    guard try Data(contentsOf: preview.prepare()) == bytes else { throw Failure("stale preview") }
    if test == .cleanup || test == .otherProfile {
      var change = later.request("confirm", p)
      change.folders = [Folder(Remote: "INBOX", Local: "Входящие", Delimiter: "/", Selectable: true, Selected: false),
                        Folder(Remote: "Filed", Local: "Архив", Delimiter: "/", Selectable: true, Selected: true)]
      change.discardFolders = ["INBOX"]
      guard try await later.call(change, Bool.self) else { throw Failure("discard") }
      await later.loadFolders(p)
      let state = try await later.call(later.request("folderState", p), State.self)
      guard state.cleanup, try next.readAttachment(current) == bytes else { throw Failure("draft attachment lost") }
      if test == .cleanup {
        try fm.removeItem(at: later.draftURL(owner, draftKey))
        await later.loadFolders(p)
        let done = try await later.call(later.request("folderState", p), State.self)
        guard !done.cleanup, !fm.fileExists(atPath: current.path) else { throw Failure("cleanup never finished") }
        return
      }
    }
    var send = try await later.network("send", owner)
    send.draft = later.draft
    send.draftKey = draftKey
    send.draftDigest = try later.draft.submissionDigest()
    let sent = next.attachments.appendingPathComponent(owner.id.uuidString + "/" + key)
    let obsolete = SHA256.hash(data: Data("obsolete".utf8)).map { String(format: "%02x", $0) }.joined()
    let wrong = sent.deletingLastPathComponent().appendingPathComponent(obsolete)
    guard try await later.call(send, Bool.self), try next.readAttachment(sent) == bytes,
          !fm.fileExists(atPath: wrong.path), try Data(contentsOf: original) == Data("obsolete".utf8)
    else { throw Failure("wrong sent copy") }
  }
}
#endif
