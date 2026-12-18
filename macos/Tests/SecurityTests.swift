import Foundation
import CoreServices

@main @MainActor struct SecurityTests {
  static func missingItem(_ root: URL) async throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    var p = Profile()
    p.address = "fixture@yandex.ru"
    p.configured = true
    p.syncPaused = true
    p.awaitingRecoveryResume = true
    var original = Credentials()
    MailProvider.yandex.apply(to: &p, credentials: &original)
    var locked = true
    var vault: [UUID: Credentials] = [:]
    var removals: [UUID] = []
    let model = MailModel(paths: paths, readCredentials: { profile in
      if locked { throw Failure("test service unavailable") }
      guard let found = vault[profile.key] else { throw Vault.MissingItem() }
      return found
    }, insertCredentials: { key, entry in
      precondition(vault[key] == nil)
      vault[key] = entry
    }, removeCredentials: { key in
      removals.append(key)
      vault.removeValue(forKey: key)
    }, confirmServers: { _ in preconditionFailure("unrequested confirmation") })
    model.disableAutomaticPollingForTests()
    try model.replace(p)
    let before = try Data(contentsOf: paths.config)
    let mail = root.appendingPathComponent("mail/\(p.id.uuidString).sqlite")
    try Data("local mail".utf8).write(to: mail)
    do { _ = try model.credentialsForEditing(p); preconditionFailure("unavailable vault accepted") }
    catch let error as Failure { precondition(error.message == "test service unavailable") }
    locked = false
    let editor = try model.credentialsForEditing(p)
    guard editor.missing, editor.value.imap.login == "fixture", editor.value.smtp.login == "fixture",
          editor.value.imap.password.isEmpty, editor.value.smtp.password.isEmpty, editor.value.grant == nil
    else { throw Failure("missing credential editor") }
    var entered = editor.value
    entered.imap.password = "replacement-password"
    entered.smtp.password = "replacement-password"
    func mustReject(_ profile: Profile, missing: Bool = true) async throws {
      do {
        try await model.storeProfile(profile, credentials: entered.editing(profile), mapping: nil, replacingMissing: missing)
        preconditionFailure("unsafe credential replacement")
      } catch {
        guard try Data(contentsOf: paths.config) == before, removals.isEmpty else { throw Failure("failed edit changed storage") }
      }
    }
    try await mustReject(p, missing: false)
    entered.imap.login = "different"
    try await mustReject(p)
    entered.imap.login = editor.value.imap.login
    var other = p
    other.imap.host = "other.example.test"
    try await mustReject(other)
    locked = true
    try await mustReject(p)
    locked = false
    vault[p.key] = original.editing(p)
    try await mustReject(p)
    vault[p.key] = nil
    try await model.storeProfile(p, credentials: entered, mapping: nil, replacingMissing: editor.missing)
    let saved = try paths.read()
    guard let current = saved.profiles.first, current.id == p.id, current.key != p.key, vault[current.key] == entered,
          current.syncPaused == true, current.awaitingRecoveryResume == true, !saved.hasPendingCleanup,
          removals == [p.key], try Data(contentsOf: mail) == Data("local mail".utf8),
          try model.credentialsForEditing(current).missing == false else { throw Failure("re-entry did not preserve mail") }
    let index = try String(contentsOf: paths.credentialIndexURL, encoding: .utf8)
    guard !index.contains(p.address), !index.contains(entered.imap.password), !index.contains(p.imap.host),
          !index.contains(p.key.uuidString), index.contains(current.key.uuidString),
          try FileManager.default.attributesOfItem(atPath: paths.credentialIndexURL.path)[.posixPermissions] as? Int == 0o600
    else { throw Failure("unsafe credential index") }
    print("PASS missing Keychain item, service failure, entry reappearing, private references, offline re-entry")
  }

  static func legacyLogin(_ root: URL) async throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    var p = Profile()
    p.provider = .custom
    p.address = "alias@example.test"
    p.imap = Endpoint(host: "imap.example.test", port: 993)
    p.smtp = Endpoint(host: "smtp.example.test", port: 465)
    p.configured = true
    p.syncPaused = true
    let secret = Secret(login: "different-from-address", password: "fixture")
    var item: Credentials?
    let m = MailModel(paths: paths, readCredentials: { _ in
      guard let item else { throw Vault.MissingItem() }
      return item
    }, insertCredentials: { _, _ in preconditionFailure("unverified insert") },
       removeCredentials: { _ in preconditionFailure("unverified removal") })
    m.disableAutomaticPollingForTests()
    try m.replace(p)
    do {
      _ = try m.credentialsForEditing(p)
      throw Failure("guessed a legacy custom login")
    } catch let error as Failure where error.message == L("cannotRecoverProfileIdentity") {}
    let input = Credentials(imap: secret, smtp: secret).editing(p)
    do {
      try await m.storeProfile(p, credentials: input, mapping: nil, replacingMissing: true)
      throw Failure("unknown legacy login accepted")
    } catch let error as Failure where error.message == L("addASeparateProfileToUse") {}
    item = Credentials(imap: secret, smtp: secret, servers: MailServers(p))
    _ = try await m.network("sync", p)
    try m.replace(p) // A stale, non-credential edit cannot discard the proof.
    guard let linked = try paths.read().profiles.first, linked.key == p.key,
          linked.acceptsReplacement(login: secret.login), !linked.acceptsReplacement(login: p.address),
          try paths.credentialIndex()?.mailboxDigests?[p.id] == linked.mailboxDigest
    else { throw Failure("legacy login migration") }
    item = nil
    let editor = try m.credentialsForEditing(linked)
    guard editor.missing, editor.value.imap.login.isEmpty else { throw Failure("prefilled custom login") }
    print("PASS legacy custom login learned only from a bound credential, no address fallback")
  }

  static func rotation(_ root: URL) async throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    var p = Profile()
    p.configured = true
    p.syncPaused = true
    p.address = "local@example.test"
    p.imap = Endpoint(host: "imap.example.test", port: 993)
    p.smtp = Endpoint(host: "smtp.example.test", port: 465)
    let secret = Secret(login: "example", password: "fixture-old")
    var changed = Credentials(imap: secret, smtp: secret).editing(p)
    var items = [p.key: changed]
    let other = Profile()
    items[other.key] = Credentials().editing(other)
    var refuse = true, failInsert = false, attempts = 0
    func model() -> MailModel {
      let m = MailModel(paths: paths, readCredentials: { items[$0.key]! },
        insertCredentials: { key, value in
          let staged = try paths.read()
          precondition(staged.pendingCredentialRemovals?.contains(key) == true)
          items[key] = value
          if failInsert { throw Failure("lost insert reply") }
        }, removeCredentials: { key in
          let saved = try paths.read()
          precondition(!saved.profiles.contains { $0.key == key })
          attempts += 1
          if refuse { throw Failure("unavailable") }
          items.removeValue(forKey: key)
        })
      m.disableAutomaticPollingForTests()
      return m
    }
    let m = model()
    try m.replace(p)
    try m.replace(other)
    let folder = paths.attachments.appendingPathComponent(p.id.uuidString)
    try PrivateFiles.directory(folder)
    let local = folder.appendingPathComponent("local")
    try Data("kept".utf8).write(to: local)
    changed.imap.password = "fixture-new"
    try await m.storeProfile(p, credentials: changed, mapping: nil)
    let saved = try paths.read()
    guard let active = saved.profiles.first, active.key != p.key, items[active.key] == changed,
          items[p.key] != nil, saved.pendingCredentialRemovals == [p.key], saved.pendingRemovals == nil,
          m.alert == L("cleanupIncomplete") else { throw Failure("rotation retry missing") }
    let json = try String(contentsOf: paths.config, encoding: .utf8)
    precondition(!json.contains("fixture-new") && !json.contains("fixture-old"))
    let reopened = model()
    refuse = false
    try reopened.retryRemovals()
    try reopened.retryRemovals()
    guard attempts == 2, items[p.key] == nil, items[active.key] == changed, items[other.key] != nil,
          try !paths.read().hasPendingCleanup, try Data(contentsOf: local) == Data("kept".utf8)
    else { throw Failure("unsafe credential cleanup") }
    var conflict = saved
    conflict.retireCredential(active.key)
    precondition((try? Locations.decodePreferences(JSONEncoder().encode(conflict))) == nil)
    reopened.prefs = conflict
    do { try reopened.retryRemovals(); preconditionFailure("active key accepted") } catch {}
    precondition(items[active.key] == changed && attempts == 2)
    print("PASS credential rotation, durable retry, active key protection and preserved attachments")

    let rollback = model()
    refuse = true
    failInsert = true
    changed.smtp.password = "replacement"
    do {
      try await rollback.storeProfile(active, credentials: changed, mapping: nil)
      preconditionFailure("lost reply accepted")
    } catch let error as Failure { precondition(error.message == "lost insert reply") }
    let aborted = try paths.read()
    guard aborted.profiles.first?.key == active.key, let orphan = aborted.pendingCredentialRemovals?.first,
          items[orphan] == changed else { throw Failure("lost pending insert") }
    refuse = false
    let recovered = model()
    try recovered.retryRemovals()
    precondition(items[orphan] == nil && items[active.key] != nil)
    try recovered.delete(active)
    guard items.count == 1, items[other.key] != nil, try !paths.read().hasPendingCleanup
    else { throw Failure("orphaned credential") }
    print("PASS interrupted insert, rollback, restart and deletion after password rotation")
  }

  static func cancelLogos(_ root: URL, never: Bool) async throws {
    let child = Process()
    child.executableURL = URL(fileURLWithPath: "/bin/sleep")
    child.arguments = ["10"]
    defer { if child.isRunning { child.terminate() } }
    let cache = root.appendingPathComponent("icons")
    let logos = SenderLogos(directory: cache) { request, worker in
      precondition(request.action == "senderIcon" && request.name == "example.test")
      return try await withCheckedThrowingContinuation { reply in
        child.terminationHandler = { _ in reply.resume(returning: Data()) }
        do { try worker.launch(child) } catch { reply.resume(throwing: error) }
      }
    }
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    let model = MailModel(paths: paths, senderLogos: logos)
    model.disableAutomaticPollingForTests()
    var prefs = model.prefs
    prefs.downloadSenderLogos = true
    try model.save(prefs)
    let loading = Task { await logos.image(for: "example.test") }
    let deadline = ContinuousClock.now + .seconds(5)
    while !child.isRunning {
      guard ContinuousClock.now < deadline else { throw Failure("icon worker did not start") }
      try await Task.sleep(for: .milliseconds(10))
    }
    if never { prefs.imageLoading = .never } else { prefs.downloadSenderLogos = false }
    try model.save(prefs)
    let result = await loading.value
    guard result == nil, !child.isRunning, child.terminationReason == .uncaughtSignal,
          child.terminationStatus == SIGTERM, !FileManager.default.fileExists(atPath: cache.path)
    else { throw Failure("icon worker continued after opt-out") }
    print("PASS running logo worker stopped without caching after " + (never ? "Never" : "opt-out"))
  }

  static func main() async throws {
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let fm = FileManager.default
    defer { try? fm.removeItem(at: root) }
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    try paths.prepare()
    var a = Profile()
    a.address = "a@example.test"
    a.imap = Endpoint(host: "imap.example.test", port: 993)
    a.smtp = Endpoint(host: "smtp.example.test", port: 465)
    let fixture = Secret(login: "fixture", password: "test-only")
    let legacy = Credentials(imap: fixture, smtp: fixture)
    var stored = legacy
    var consent = false
    var prompts = 0, writes = 0
    var denyDelete = true
    let m = MailModel(paths: paths, readCredentials: { _ in stored },
      updateCredentials: { id, value in
        precondition(id == a.key)
        writes += 1
        stored = value
      }, removeCredentials: { id in
        precondition(id == a.key)
        if denyDelete { throw Failure("test unavailable") }
      }, confirmServers: { p in
        precondition(MailServers(p) == MailServers(a))
        prompts += 1
        return consent
      })
    m.disableAutomaticPollingForTests()
    try m.replace(a)
    for operation in ["sync", "send", "sendMailing"] {
      let blocked = try? await m.network(operation, a)
      precondition(blocked == nil)
    }
    precondition(prompts == 1 && writes == 0 && stored == legacy)
    consent = true
    let approved = try m.verified(stored, for: a, interactive: true)
    let stale = try m.verified(legacy, for: a)
    precondition(stale == approved && prompts == 2 && writes == 1)
    let reopened = try JSONDecoder().decode(Credentials.self, from: JSONEncoder().encode(approved))
    let checked = try await m.network("sync", a)
    let sent = try await m.network("send", a)
    precondition(checked.secret == fixture && sent.secret == fixture && prompts == 2 && writes == 1)
    precondition(reopened == stored && stored.servers == MailServers(a))
    for index in 0...6 {
      var changed = a
      switch index {
      case 0: changed.imap.host = "other.example.test"
      case 1: changed.imap.port = 999
      case 2: changed.imap.security = "STARTTLS"
      case 3: changed.smtp.host = "other.example.test"
      case 4: changed.smtp.port = 587
      case 5: changed.smtp.security = "STARTTLS"
      default: changed.id = UUID()
      }
      let outgoing = index >= 3
      let rejected = try? reopened.secret(smtp: outgoing, for: changed)
      precondition(rejected == nil && (try? reopened.forSave(changed)) == nil)
      let edit = reopened.editing(changed)
      precondition(edit.smtp.password.isEmpty == outgoing && edit.imap.password.isEmpty == (index <= 2 || index == 6))
      if index < 6 { precondition((try? reopened.secret(smtp: !outgoing, for: changed)) == fixture) }
    }
    print("PASS profile-specific server approval, refusal, restart, protocol isolation and endpoint changes")

    func mode(_ url: URL) throws -> Int {
      try fm.attributesOfItem(atPath: url.path)[.posixPermissions] as! Int
    }
    let draft = m.draftURL(a, "test")
    try m.composer.save(Draft(body: "test"), to: draft)
    try fm.setAttributes([.posixPermissions: 0o644], ofItemAtPath: paths.config.path)
    try paths.prepare()
    guard try mode(paths.config) == 0o600, try mode(draft) == 0o600,
      try mode(draft.deletingLastPathComponent()) == 0o700 else { throw Failure("file modes") }
    let dest = root.appendingPathComponent("output.txt")
    try Data("old".utf8).write(to: dest)
    do {
      try PrivateFiles.write(Data("new".utf8), to: dest) { _ in throw Failure("metadata unavailable") }
      preconditionFailure("metadata failure ignored")
    } catch {}
    guard try Data(contentsOf: dest) == Data("old".utf8) else { throw Failure("file replaced") }
    let link = root.appendingPathComponent("link")
    try fm.createSymbolicLink(at: link, withDestinationURL: dest)
    try fm.setAttributes([.posixPermissions: 0o644], ofItemAtPath: dest.path)
    do { try PrivateFiles.protect(link); preconditionFailure("symlink followed") } catch {}
    guard try mode(dest) == 0o644 else { throw Failure("symlink target modified") }
    let managed = paths.attachments.appendingPathComponent(a.id.uuidString).appendingPathComponent(String(repeating: "b", count: 64))
    try PrivateFiles.directory(managed.deletingLastPathComponent())
    try Data(contentsOf: draft).write(to: managed)
    try AttachmentExport.save(managed, to: dest, in: paths)
    guard try Data(contentsOf: dest) == Data(contentsOf: draft), try mode(dest) == 0o600,
      getxattr(dest.path, "com.apple.quarantine", nil, 0, 0, XATTR_NOFOLLOW) > 0 else { throw Failure("attachment quarantine") }
    print("PASS private file modes, preserved destination on failure and macOS quarantine after rename")

    let received = FilePreview(source: managed, name: "message.txt", received: true, paths: paths)
    let own = FilePreview(source: draft, name: "local.txt", received: false, paths: paths)
    defer { received.close(); own.close() }
    let copy = try received.prepare()
    let localCopy = try own.prepare()
    guard try Data(contentsOf: copy) == Data(contentsOf: draft), try mode(copy) == 0o600,
          try mode(copy.deletingLastPathComponent()) == 0o700,
          getxattr(copy.path, "com.apple.quarantine", nil, 0, 0, XATTR_NOFOLLOW) > 0,
          getxattr(localCopy.path, "com.apple.quarantine", nil, 0, 0, XATTR_NOFOLLOW) < 0,
          getxattr(draft.path, "com.apple.quarantine", nil, 0, 0, XATTR_NOFOLLOW) < 0
    else { throw Failure("preview quarantine") }
    received.close()
    precondition(!fm.fileExists(atPath: copy.path))
    print("PASS Quick Look quarantine only for received copies, original untouched")

    let other = Profile()
    try m.replace(other)
    let db = root.appendingPathComponent("mail/\(a.id.uuidString).sqlite")
    try Data("test".utf8).write(to: db)
    let otherDB = root.appendingPathComponent("mail/\(other.id.uuidString).sqlite")
    try Data("other".utf8).write(to: otherDB)
    do { try m.delete(a); preconditionFailure("failure not reported") } catch {}
    let pending = try paths.read()
    precondition(pending.pendingRemovals?.count == 1 && pending.profiles.map(\.id) == [other.id])
    denyDelete = false
    var removals = 0
    let restarted = MailModel(paths: paths, removeCredentials: { id in
      precondition(id == a.key)
      removals += 1
    })
    restarted.disableAutomaticPollingForTests()
    try restarted.retryRemovals()
    try restarted.retryRemovals()
    guard try paths.read().pendingRemovals == nil, removals == 1,
      !fm.fileExists(atPath: db.path), !fm.fileExists(atPath: draft.path),
      fm.fileExists(atPath: otherDB.path) else { throw Failure("retry") }
    print("PASS failed Keychain operation, durable retry, profile isolation and idempotent cleanup")
    try await rotation(root.appendingPathComponent("rotation"))
    try await missingItem(root.appendingPathComponent("missing-item"))
    try await legacyLogin(root.appendingPathComponent("legacy-login"))
    try await cancelLogos(root.appendingPathComponent("opt-out"), never: false)
    try await cancelLogos(root.appendingPathComponent("never"), never: true)
  }
}
