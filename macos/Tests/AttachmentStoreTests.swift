// Real Swift requests and local Go operations, with the test-only IMAP/SMTP fixture.
#if UI_TEST_HOST
import CryptoKit
import Foundation

@main @MainActor struct AttachmentStoreTests {
  enum Scenario: String, CaseIterable {
    case upgradeConnected, upgradeOffline, upgradeDifferentStore, restartEmptyDrive, cancel, changeDuringPrompt
    case receive, send, previewAndExport, discardOffline, retryOnReplacement, returnBothQueues
  }
  struct State: Decodable { let cleanup: Bool }

  static func main() async throws {
    guard let bridge = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail"),
          try String(contentsOf: bridge, encoding: .utf8).contains("TestUIBridge")
    else { throw Failure("Only the isolated test bridge is allowed") }
    setbuf(stdout, nil)
    let base = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: base) }
    for scenario in Scenario.allCases {
      try await check(scenario, base.appendingPathComponent(scenario.rawValue))
      print("PASS SEC-11/12/13", scenario.rawValue)
    }
  }

  static func check(_ scenario: Scenario, _ base: URL) async throws {
    let fm = FileManager.default
    let folder = base.appendingPathComponent("external/attachments")
    let offline = base.appendingPathComponent("offline")
    let paths = Locations(root: base.appendingPathComponent("local"), attachments: folder)
    try PrivateFiles.directory(folder)
    try paths.prepare()
    let original = try paths.currentAttachmentStoreID()
    var p = Profile()
    p.configured = true
    p.address = "test@example.test"
    p.syncPaused = true
    p.imap.host = "attachments.example.test"
    p.smtp.host = p.imap.host
    var second = p
    second.address = "second@example.test"
    second.id = UUID()
    second.key = UUID()
    var removed: [UUID] = []
    func session() -> MailModel {
      let m = MailModel(paths: paths, deferStorage: true,
        readCredentials: { account in
          let secret = Secret(login: "fixture", password: "dummy")
          return Credentials(imap: secret, smtp: secret).editing(account)
        }, removeCredentials: { removed.append($0) })
      m.disableAutomaticPollingForTests()
      return m
    }
    if scenario == .upgradeConnected {
      let empty = session()
      await empty.start()
      guard empty.prefs.profiles.isEmpty, empty.attachmentApproval?.id == original,
            try paths.boundAttachmentStoreID() == nil else { throw Failure("missing first profile approval") }
      try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: folder.path)
    }
    let initial = session()
    var prefs = Preferences()
    prefs.profiles = scenario == .returnBothQueues ? [p, second] : [p]
    for account in prefs.profiles {
      var r = initial.request("mappingFixture", account)
      r.size = 2
      guard try await initial.call(r, Bool.self) else { throw Failure("fixture") }
    }
    try paths.save(prefs)
    _ = try paths.startupPreferences(release: "1.2.4-38")
    let managed = folder.appendingPathComponent(p.id.uuidString)
    let incoming = Data("received attachment".utf8)
    let outgoing = Data("sent attachment".utf8)
    func hash(_ data: Data) -> String { SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined() }
    let received = managed.appendingPathComponent(hash(incoming))
    let sent = managed.appendingPathComponent(hash(outgoing))
    let secondFile = folder.appendingPathComponent(second.id.uuidString + "/second.txt")
    func disconnect() throws { try fm.moveItem(at: folder, to: offline) }
    func connect() throws {
      if fm.fileExists(atPath: folder.path) { try fm.moveItem(at: folder, to: base.appendingPathComponent("other")) }
      try fm.moveItem(at: offline, to: folder)
    }
    func requireBlocked(_ action: () async throws -> Void) async throws {
      do { try await action(); throw Failure("unexpected success in " + scenario.rawValue) }
      catch is AttachmentStoreUnavailable {}
    }
    func noBinding(_ m: MailModel) throws {
      guard try paths.boundAttachmentStoreID() == nil, m.needsAttachmentApproval, removed.isEmpty,
            m.storageReady, m.rows.count == 2, m.prefs.profiles.first?.id == p.id else {
        throw Failure("lost offline access or granted trust")
      }
    }
    if scenario == .upgradeOffline || scenario == .upgradeDifferentStore || scenario == .restartEmptyDrive {
      try disconnect()
      if scenario == .upgradeDifferentStore {
        try PrivateFiles.directory(managed)
        try outgoing.write(to: received)
        try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: managed.path)
      }
    }
    await initial.start()
    try noBinding(initial)
    switch scenario {
    case .upgradeOffline, .upgradeDifferentStore, .restartEmptyDrive:
      try await requireBlocked { try initial.delete(p) }
      if scenario == .restartEmptyDrive {
        let another = session()
        await another.start()
        try noBinding(another)
        try await requireBlocked { try another.delete(p) }
      }
      if scenario == .upgradeDifferentStore {
        guard try Data(contentsOf: received) == outgoing,
              try fm.attributesOfItem(atPath: managed.path)[.posixPermissions] as? Int == 0o755
        else { throw Failure("unconfirmed folder modified") }
      } else {
        guard initial.attachmentApproval == nil, !fm.fileExists(atPath: folder.path) else { throw Failure("replacement created") }
      }
      try connect()
      try initial.requestAttachmentApproval()
    case .cancel:
      initial.attachmentApproval = nil
      try await requireBlocked { try initial.delete(p) }
      try noBinding(initial)
      let next = session()
      await next.start()
      try noBinding(next)
      try initial.requestAttachmentApproval()
    case .changeDuringPrompt:
      guard let stale = initial.attachmentApproval else { throw Failure("missing initial prompt") }
      try disconnect()
      try PrivateFiles.directory(folder)
      try await requireBlocked { try initial.confirmAttachmentStore(stale) }
      try noBinding(initial)
      try connect()
      try initial.requestAttachmentApproval()
    default: break
    }
    guard let proposal = initial.attachmentApproval, proposal.path == folder.path, proposal.id == original
    else { throw Failure("incorrect folder prompt") }
    if scenario == .upgradeConnected {
      guard try fm.attributesOfItem(atPath: folder.path)[.posixPermissions] as? Int == 0o755
      else { throw Failure("changed permissions before approval") }
    }
    try initial.confirmAttachmentStore(proposal)
    guard try fm.attributesOfItem(atPath: folder.path)[.posixPermissions] as? Int == 0o700
    else { throw Failure("confirmed folder permissions") }
    let m = session()
    await m.start()
    guard !m.needsAttachmentApproval, m.attachmentApproval == nil, try paths.boundAttachmentStoreID() == original
    else { throw Failure("approval not persisted") }

    func receive() async throws {
      var r = try await m.network("sync", p)
      r.folder = "Входящие"
      guard try await m.call(r, Bool.self) else { throw Failure("fixture IMAP") }
    }
    func send() async throws {
      let local = base.appendingPathComponent("local.txt")
      try outgoing.write(to: local)
      var r = try await m.network("send", p)
      let draft = Draft(from: p.address, to: "to@example.test", subject: "sample", body: "body", paths: [local.path])
      r.draft = draft
      r.draftKey = UUID().uuidString
      r.draftDigest = try draft.submissionDigest()
      guard try await m.call(r, Bool.self) else { throw Failure("fixture SMTP") }
    }
    func discard() async throws {
      var change = m.request("confirm", p)
      change.folders = [Folder(Remote: "INBOX", Local: "Входящие", Delimiter: "/", Selectable: true, Selected: false),
        Folder(Remote: "Filed", Local: "Архив", Delimiter: "/", Selectable: true, Selected: true)]
      change.discardFolders = ["INBOX"]
      guard try await m.call(change, Bool.self) else { throw Failure("retention") }
    }
    func queued() async throws -> Bool { try await m.call(m.request("folderState", p), State.self).cleanup }
    switch scenario {
    case .receive, .send:
      try disconnect()
      try PrivateFiles.directory(folder)
      if scenario == .receive { try await requireBlocked { try await receive() } }
      else { try await requireBlocked { try await send() } }
      guard try fm.contentsOfDirectory(atPath: folder.path).isEmpty else { throw Failure("wrote to another volume") }
      try connect()
      if scenario == .receive { try await receive() } else { try await send() }
      guard try Data(contentsOf: scenario == .receive ? received : sent) == (scenario == .receive ? incoming : outgoing)
      else { throw Failure("missing attachment") }
    case .previewAndExport:
      try await receive()
      let preview = FilePreview(source: received, name: "file.txt", received: true, paths: paths)
      defer { preview.close() }
      let dest = base.appendingPathComponent("existing.txt")
      try outgoing.write(to: dest)
      try disconnect()
      try PrivateFiles.directory(managed)
      try outgoing.write(to: received)
      try await requireBlocked { _ = try preview.prepare() }
      try await requireBlocked { try AttachmentExport.save(received, to: dest, in: paths) }
      guard try Data(contentsOf: dest) == outgoing else { throw Failure("overwrote export") }
      try connect()
      let temp = try preview.prepare()
      try AttachmentExport.save(received, to: dest, in: paths)
      guard try Data(contentsOf: temp) == incoming, try Data(contentsOf: dest) == incoming else { throw Failure("wrong bytes") }
    case .discardOffline, .retryOnReplacement, .returnBothQueues:
      try await receive()
      guard try Data(contentsOf: received) == incoming else { throw Failure("missing incoming") }
      if scenario == .returnBothQueues {
        try PrivateFiles.directory(secondFile.deletingLastPathComponent())
        try outgoing.write(to: secondFile)
      }
      if scenario != .discardOffline { try await discard() }
      try disconnect()
      if scenario == .discardOffline { try await discard() }
      if scenario == .retryOnReplacement {
        try PrivateFiles.directory(managed)
        try outgoing.write(to: received)
      }
      if scenario == .returnBothQueues { try await requireBlocked { try m.delete(second) } }
      await m.loadFolders(p)
      let next = session()
      await next.start()
      guard try await queued(), next.prefs.hasPendingCleanup == (scenario == .returnBothQueues) else { throw Failure("lost job") }
      if scenario == .retryOnReplacement {
        guard try Data(contentsOf: received) == outgoing else { throw Failure("modified foreign file") }
      } else if fm.fileExists(atPath: folder.path) { throw Failure("created absent store") }
      try connect()
      guard try Data(contentsOf: received) == incoming else { throw Failure("early cleanup") }
      let last = session()
      await last.start()
      guard try await !queued(), !last.prefs.hasPendingCleanup, !fm.fileExists(atPath: received.path),
            !fm.fileExists(atPath: secondFile.path), last.prefs.profiles.map(\.id) == [p.id],
            (scenario != .returnBothQueues || last.prefs.removedProfileIDs == [second.id]) else { throw Failure("retry") }
    default:
      try m.delete(p)
      guard removed == [p.key], m.prefs.removedProfileIDs == [p.id] else { throw Failure("approved removal") }
    }
  }
}
#endif
