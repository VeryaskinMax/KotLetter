// Exercise the desktop startup path against temporary local mailboxes.
#if UI_TEST_HOST
import Combine
import Foundation

@main @MainActor struct StartupTests {
  // Run each case against the real settings, local mail and startup paths. Only
  // the Keychain and server boundary are replaced by test doubles.
  static func recoveryAfterRotation(_ root: URL) async throws {
    var failures: [String] = []
    for (afterChange, deferred) in [(true, false), (false, false), (false, true), (true, true)] {
      let name = (afterChange ? "new snapshot" : "old snapshot") + (deferred ? ", deferred cleanup" : ", cleaned")
      let base = root.appendingPathComponent(name)
      let paths = Locations(root: base, attachments: base.appendingPathComponent("files"))
      var p = Profile()
      p.configured = true
      p.syncPaused = true
      p.address = "rotation@example.test"
      p.imap = Endpoint(host: "imap.example.test", port: 993)
      p.smtp = Endpoint(host: "smtp.example.test", port: 465)
      var other = Profile()
      other.syncPaused = true
      let secret = Secret(login: "fixture", password: "before-rotation")
      var changed = Credentials(imap: secret, smtp: secret).editing(p)
      var vault = [p.key: changed, other.key: Credentials().editing(other)]
      var refuse = deferred, reads = 0
      func model(cold: Bool = true) -> MailModel {
        let m = MailModel(paths: paths, deferStorage: cold, readCredentials: { profile in
          reads += 1
          guard let entry = vault[profile.key] else { throw Failure("missing test item") }
          return entry
        }, insertCredentials: { key, entry in
          precondition(vault[key] == nil)
          vault[key] = entry
        }, removeCredentials: { key in
          let live = try paths.read()
          precondition(key != other.key && !live.profiles.contains { $0.key == key })
          if refuse { throw Failure("temporarily unavailable") }
          vault.removeValue(forKey: key)
        }, confirmServers: { _ in preconditionFailure("unexpected server prompt") })
        m.disableAutomaticPollingForTests()
        return m
      }
      let original = model(cold: false)
      try original.replace(p)
      try original.replace(other)
      var fixture = original.request("mappingFixture", p)
      fixture.size = 4
      guard try await original.call(fixture, Bool.self) else { throw Failure("local fixture") }
      if !afterChange { _ = try paths.startupPreferences() }
      changed.imap.password = "after-rotation"
      changed.smtp.password = "after-rotation"
      try await original.storeProfile(p, credentials: changed, mapping: nil)
      let live = try paths.read()
      let current = live.profiles[0].key
      guard current != p.key, vault[current] == changed, live.hasPendingCleanup == deferred
      else { throw Failure("invalid rotation fixture") }
      if afterChange { _ = try paths.startupPreferences() }
      try Data("{".utf8).write(to: paths.config)
      let restored = model()
      await restored.start()
      guard let backup = restored.startupIssue?.backup else { throw Failure("no recovery offered") }
      let snapshot = try Data(contentsOf: backup)
      let before = reads
      await restored.start(restoring: backup)
      restored.disableAutomaticPollingForTests()
      let retry = restored.prefs.pendingCredentialRemovals ?? []
      refuse = false
      let restarted = model()
      await restarted.start()
      restarted.disableAutomaticPollingForTests()
      guard let owner = restarted.profile, owner.id == p.id, owner.awaitingRecoveryResume == true,
            owner.syncPaused == true, reads == before, restored.rows.count == 4, restarted.rows.count == 4,
            try Data(contentsOf: backup) == snapshot else { throw Failure("unsafe recovery") }
      let selected = try? restarted.credentials(for: owner)
      let valid = owner.key == current && selected == changed && vault[p.key] == nil &&
        retry == (deferred ? [p.key] : []) && !restarted.prefs.hasPendingCleanup
      try restarted.delete(owner)
      try restarted.retryRemovals()
      let end = try paths.read()
      if valid, vault.count == 1, vault[other.key] != nil, end.profiles.map(\.id) == [other.id], !end.hasPendingCleanup {
        print("PASS recovery after rotation: " + name)
      } else {
        failures.append(name)
      }
    }
    if !failures.isEmpty { throw Failure("credential recovery failed: " + failures.joined(separator: " / ")) }
  }

  static func recoveryBoundaries(_ root: URL) async throws {
    var failed: [String] = []
    for scenario in ["SEC-06 cleaned", "SEC-06 deferred", "SEC-07", "SEC-08 restore", "SEC-08 delete"] {
      do {
        try await checkBoundary(scenario, in: root.appendingPathComponent(scenario))
        print("PASS \(scenario) credential recovery")
      } catch {
        failed.append("\(scenario) \(error.localizedDescription)")
      }
    }
    if !failed.isEmpty { throw Failure(failed.joined(separator: " / ")) }
  }

  static func checkBoundary(_ scenario: String, in root: URL) async throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    var items: [UUID: Credentials] = [:]
    var removals: [UUID] = []
    var reads = 0
    var deferred = scenario == "SEC-06 deferred"
    func model() -> MailModel {
      let m = MailModel(paths: paths, deferStorage: true, readCredentials: { profile in
        reads += 1
        guard let value = items[profile.key] else { throw Vault.MissingItem() }
        return value
      }, insertCredentials: { id, value in
        guard items[id] == nil else { throw Failure("duplicate test item") }
        items[id] = value
      }, removeCredentials: { id in
        if deferred { throw Failure("temporarily unavailable") }
        removals.append(id)
        items[id] = nil
      }, confirmServers: { _ in preconditionFailure("unexpected prompt") })
      m.disableAutomaticPollingForTests()
      return m
    }
    let app = model()
    await app.start()
    func add(_ name: String) async throws -> Profile {
      var p = Profile()
      p.address = "\(name)@example.test"
      p.provider = .custom
      p.imap = Endpoint(host: "imap.example.test", port: 993)
      p.smtp = Endpoint(host: "smtp.example.test", port: 465)
      p.syncPaused = true
      var r = app.request("mappingFixture", p)
      r.size = 4
      guard try await app.call(r, Bool.self) else { throw Failure("local mail") }
      let mapping = try await app.call(app.request("folders", p), [Folder].self)
      let s = Secret(login: "custom-" + name, password: "old-fixture")
      try await app.storeProfile(p, credentials: Credentials(imap: s, smtp: s).editing(p), mapping: mapping)
      guard let saved = app.prefs.profiles.first(where: { $0.id == p.id }), saved.configured else { throw Failure("add") }
      return saved
    }
    let a = try await add("one")
    _ = try paths.startupPreferences(release: "snapshot")
    var later: Profile?
    if scenario.hasPrefix("SEC-08") { later = try await add("two") }
    var changed = try app.credentials(for: a)
    changed.imap.password = "new-fixture"
    try await app.storeProfile(a, credentials: changed, mapping: nil)
    guard let live = app.profile, live.key != a.key, items[live.key] == changed,
          (items[a.key] != nil) == deferred else { throw Failure("rotation") }
    if scenario.hasPrefix("SEC-06") { try FileManager.default.removeItem(at: paths.credentialIndexURL) }
    if scenario == "SEC-07" { items[live.key] = nil }
    let originalItems = items
    let priorReads = reads, priorRemovals = removals
    deferred = false
    try Data("{".utf8).write(to: paths.config)
    let recovery = model()
    await recovery.start()
    guard let backup = recovery.startupIssue?.backup else { throw Failure("missing backup") }
    await recovery.start(restoring: backup)
    let reopened = model()
    await reopened.start()
    guard let owner = reopened.profile, owner.id == a.id, owner.syncPaused == true,
          owner.awaitingRecoveryResume == true, reopened.rows.count == 4, reads == priorReads,
          items == originalItems, removals == priorRemovals else { throw Failure("offline recovery") }
    if scenario.hasPrefix("SEC-06") {
      reopened.resumeSync(owner)
      guard owner.key != a.key, items[owner.key] == nil, reopened.profile?.syncPaused == true,
            try paths.credentialIndex()?.active[owner.id] == nil, !reopened.prefs.hasPendingCleanup
      else { throw Failure("snapshot key reused after index loss") }
      for operation in ["sync", "send", "sendMailing"] {
        for candidate in [owner, a, live] {
          if (try? await reopened.network(operation, candidate)) != nil { throw Failure("historical password used") }
        }
      }
      guard reads == priorReads else { throw Failure("searched for untrusted key") }
      try Data("{".utf8).write(to: paths.config)
      let again = model()
      await again.start(restoring: backup)
      guard let offline = again.profile, offline.needsSignIn == true, offline.syncPaused == true,
            again.rows.count == 4, reads == priorReads else { throw Failure("repeated recovery") }
      var entry = try again.credentialsForEditing(offline).value
      entry.imap = changed.imap
      entry.smtp = changed.smtp
      try await again.storeProfile(offline, credentials: entry, mapping: nil, replacingMissing: true)
      guard let linked = again.profile, linked.needsSignIn != true, linked.syncPaused == true,
            linked.key != a.key, linked.key != live.key, items[linked.key] == entry,
            try paths.credentialIndex()?.active[a.id] == linked.key, !again.prefs.hasPendingCleanup,
            removals == priorRemovals, originalItems.allSatisfy({ items[$0.key] == $0.value })
      else { throw Failure("offline re-entry touched untrusted keys") }
    } else if scenario == "SEC-07" {
      let editor = try reopened.credentialsForEditing(owner)
      guard editor.missing else { throw Failure("missing item was not detected") }
      var entered = editor.value
      entered.imap.password = "replacement"
      entered.smtp = changed.smtp
      let before = try Data(contentsOf: paths.config)
      let index = try Data(contentsOf: paths.credentialIndexURL)
      for data in [before, index] {
        guard !String(decoding: data, as: UTF8.self).contains(changed.imap.login) else { throw Failure("plaintext login") }
      }
      for login in ["custom-two", owner.address] {
        entered.imap.login = login
        do {
          try await reopened.storeProfile(owner, credentials: entered, mapping: nil, replacingMissing: true)
          throw Failure("different IMAP login accepted")
        } catch let error as Failure where error.message == L("addASeparateProfileToUse") {}
        guard items == originalItems, removals == priorRemovals, try Data(contentsOf: paths.config) == before,
              try Data(contentsOf: paths.credentialIndexURL) == index else { throw Failure("rejected edit changed storage") }
      }
      entered.imap.login = changed.imap.login
      try await reopened.storeProfile(owner, credentials: entered, mapping: nil, replacingMissing: true)
      guard let saved = reopened.profile, saved.id == a.id, saved.key != owner.key, saved.syncPaused == true,
            saved.awaitingRecoveryResume == true, items[saved.key] == entered else { throw Failure("correct login rejected") }
    } else if let b = later {
      try reopened.retryRemovals()
      try reopened.save(reopened.prefs)
      _ = try paths.startupPreferences()
      guard let index = try paths.credentialIndex(), index.active[b.id] == b.key, index.active[a.id] == live.key,
            !index.retired.contains(b.key), items == originalItems, removals == priorRemovals,
            try paths.checkDatabases([b]) == 1 else { throw Failure("later profile reference lost") }
      guard let ref = reopened.prefs.retainedCredentials?.first, ref.id == b.id, ref.key == b.key,
            reopened.prefs.profiles.count == 1, reads == priorReads else { throw Failure("retained entry activated") }
      guard (try? await reopened.network("sync", b)) == nil, reads == priorReads else { throw Failure("retained login used") }
      var conflict = reopened.prefs
      conflict.retireCredential(b.key)
      guard (try? paths.save(conflict)) == nil else { throw Failure("retained key scheduled for deletion") }
      if scenario == "SEC-08 restore" {
        items[b.key] = items[live.key]
        do {
          try await reopened.restoreRetained(ref)
          throw Failure("wrong account accepted")
        } catch let error as Failure where error.message == L("cannotRecoverProfileIdentity") {}
        items[b.key] = originalItems[b.key]
        try await reopened.restoreRetained(ref)
        let saved = try paths.read()
        guard let added = saved.profiles.last, added.id == b.id, added.key == b.key,
              added.address == b.address, added.provider == b.provider, added.imap == b.imap,
              added.syncPaused == true, added.awaitingRecoveryResume == true, saved.profiles.count == 2,
              saved.retainedCredentials?.isEmpty != false, items == originalItems, removals == priorRemovals
        else { throw Failure("unsafe manual restore") }
        let fresh = model()
        let before = reads
        await fresh.start()
        guard fresh.prefs.profiles.count == 2, reads == before else { throw Failure("retained profile used network") }
      } else {
        deferred = true
        do { try reopened.removeRetainedCredential(ref); throw Failure("failed cleanup ignored") }
        catch let error as Failure where error.message == "temporarily unavailable" {}
        guard try paths.read().pendingCredentialRemovals == [b.key] else { throw Failure("cleanup not durable") }
        deferred = false
        let fresh = model()
        await fresh.start()
        guard items[b.key] == nil, items[live.key] == changed, removals == priorRemovals + [b.key],
              try paths.checkDatabases([b]) == 1, !fresh.prefs.hasPendingCleanup,
              try paths.credentialIndex()?.active[b.id] == nil else { throw Failure("unsafe retained credential cleanup") }
      }
    }
  }

  private enum RemovalCase: String, CaseIterable {
    case interrupted, addedLater, repeatedRecovery, removedLast, healthyNeighbor
    case historicalJobs, credentialOnly, missingActiveDatabase
  }

  private static func removalRecovery(_ scenario: RemovalCase, at root: URL) async throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    let fm = FileManager.default
    var keys = Set<UUID>(), deleted: [UUID] = []
    var refuse = false
    func model() -> MailModel {
      let m = MailModel(paths: paths, deferStorage: true,
        readCredentials: { _ in preconditionFailure("unexpected credential read") },
        removeCredentials: { key in
          if refuse { throw Failure("offline vault") }
          deleted.append(key)
          keys.remove(key)
        }, confirmServers: { _ in preconditionFailure("unexpected approval") })
      m.disableAutomaticPollingForTests()
      return m
    }
    try paths.prepare()
    let worker = model()
    func mailbox(_ name: String, _ count: Int) async throws -> Profile {
      var p = Profile()
      p.configured = true
      p.syncPaused = true
      p.address = name + "@example.test"
      var request = worker.request("mappingFixture", p)
      request.size = count
      guard try await worker.call(request, Bool.self) else { throw Failure("mail fixture") }
      keys.insert(p.key)
      return p
    }
    let other = scenario == .removedLast ? nil : try await mailbox("kept", 3)
    let target = try await mailbox("removed", 6)
    let database = root.appendingPathComponent("mail/\(target.id).sqlite")
    let files = paths.attachments.appendingPathComponent(target.id.uuidString)
    let drafts = paths.settings.appendingPathComponent(target.id.uuidString)
    let attachment = files.appendingPathComponent("example.txt")
    let draft = drafts.appendingPathComponent("draft-test.json")
    for file in [attachment, draft] {
      try PrivateFiles.directory(file.deletingLastPathComponent())
      try Data("fixture".utf8).write(to: file)
    }
    var snapshot = Preferences()
    if let other { snapshot.profiles = [other] }
    var live = snapshot
    live.profiles.insert(target, at: 0)
    switch scenario {
    case .addedLater, .credentialOnly: break
    case .historicalJobs:
      // The backup alone must never authorize deletion or suppress a database.
      snapshot.pendingRemovals = [ProfileRemoval(id: target.id, key: target.key)]
      snapshot.pendingCredentialRemovals = [UUID()]
      snapshot.removedProfileIDs = [UUID()]
    default: snapshot = live
    }
    try paths.save(snapshot)
    _ = try paths.startupPreferences()
    try paths.save(live)
    let interrupted = [.interrupted, .addedLater, .repeatedRecovery].contains(scenario)
    if interrupted || scenario == .removedLast || scenario == .healthyNeighbor {
      let original = model()
      await original.start()
      refuse = interrupted
      do { try original.delete(target) }
      catch let error as Failure where interrupted && error.message == L("cleanupIncomplete") {}
      let state = try paths.read()
      guard !state.profiles.contains(where: { $0.id == target.id }),
            state.hasPendingCleanup == interrupted, keys.contains(target.key) == interrupted,
            fm.fileExists(atPath: database.path) == interrupted else { throw Failure("deletion fixture") }
      refuse = false
    } else if scenario == .missingActiveDatabase {
      try fm.removeItem(at: database)
    }

    func recover() async throws -> MailModel {
      let damage = Data("{".utf8)
      try damage.write(to: paths.config)
      let m = model()
      await m.start()
      guard !m.storageReady, let backup = m.startupIssue?.backup else { throw Failure("expected offer") }
      let bytes = try Data(contentsOf: backup)
      let index = try Data(contentsOf: paths.credentialIndexURL)
      await m.start(restoring: backup)
      guard try Data(contentsOf: backup) == bytes else { throw Failure("modified snapshot") }
      if scenario == .missingActiveDatabase {
        guard !m.storageReady, m.startupIssue?.message == L("couldNotVerifyTheDatabaseFor", target.displayName),
              try Data(contentsOf: paths.config) == damage, try Data(contentsOf: paths.credentialIndexURL) == index,
              !fm.fileExists(atPath: database.path), deleted.isEmpty
        else { throw Failure("missing active database accepted or storage modified") }
        return m
      }
      guard m.storageReady, m.startupIssue == nil, m.selected == other?.id,
            m.prefs.profiles.map(\.id) == [other?.id].compactMap({ $0 }),
            m.rows.count == (other == nil ? 0 : 3),
            m.prefs.profiles.allSatisfy({ $0.syncPaused == true && $0.awaitingRecoveryResume == true })
      else { throw Failure("recovery exposed the wrong mailbox or blocked healthy mail") }
      return m
    }
    var recovered = try await recover()
    if scenario == .missingActiveDatabase { return }
    if scenario == .repeatedRecovery { recovered = try await recover() }
    let restarted = model()
    await restarted.start()
    try restarted.retryRemovals()
    guard restarted.storageReady, restarted.selected == other?.id else { throw Failure("restart") }
    if interrupted {
      let pending = try paths.read()
      guard let job = pending.pendingRemovals?.first, job.id == target.id, job.key == target.key,
            job.requiresConfirmation == true, pending.hasPendingCleanup, !pending.hasRetryableCleanup,
            pending.retainedCredentials?.isEmpty != false, deleted.isEmpty, keys.contains(target.key),
            [database, attachment, draft].allSatisfy({ fm.fileExists(atPath: $0.path) })
      else { throw Failure("lost or automatically executed removal") }
      refuse = true
      do { try restarted.confirmRecoveredRemoval(job); throw Failure("ignored vault failure") }
      catch let error as Failure where error.message == "offline vault" {}
      guard try paths.read().pendingRemovals == [job], fm.fileExists(atPath: attachment.path)
      else { throw Failure("lost confirmation after failure") }
      refuse = false
      try restarted.confirmRecoveredRemoval(job)
      do { try recovered.confirmRecoveredRemoval(job); throw Failure("stale confirmation") }
      catch let error as Failure where error.message == L("profileSettingsHaveChangedReopenThem") {}
      _ = try await recover()
    } else if scenario == .credentialOnly || scenario == .historicalJobs {
      guard let ref = restarted.prefs.retainedCredentials?.first, ref.id == target.id, ref.key == target.key,
            !restarted.prefs.hasPendingCleanup, restarted.prefs.removedProfileIDs == nil, deleted.isEmpty
      else { throw Failure("historical removal replayed") }
      if scenario == .credentialOnly {
        try restarted.removeRetainedCredential(ref)
        let again = try await recover()
        guard again.prefs.retainedCredentials?.isEmpty != false, deleted == [target.key],
              again.prefs.removedProfileIDs == nil, !again.prefs.hasPendingCleanup
        else { throw Failure("password-only removal became a profile removal") }
      }
      guard [database, attachment, draft].allSatisfy({ fm.fileExists(atPath: $0.path) }),
            try paths.checkDatabases([target]) == 1 else { throw Failure("local data lost") }
    }
    if interrupted || scenario == .removedLast || scenario == .healthyNeighbor {
      let state = try paths.read()
      guard !state.hasPendingCleanup, state.removedProfileIDs == [target.id],
            try paths.credentialIndex()?.removedProfileIDs == [target.id],
            deleted == [target.key], !keys.contains(target.key),
            [database, files, drafts].allSatisfy({ !fm.fileExists(atPath: $0.path) })
      else { throw Failure("incomplete removal or replay") }
    }
    if let other {
      guard try paths.checkDatabases([other]) == 1, keys.contains(other.key),
            try paths.credentialIndex()?.active[other.id] == other.key else { throw Failure("neighbor changed") }
    }
  }

  private enum AttachmentCase: String, CaseIterable {
    case connected, disconnected, retryOffline, reconnect, recoveryOffline
    case differentStore, absentProfileFolder, keyAlreadyRemoved, neighbor, upgrade38
  }

  private static func attachmentCleanup(_ scenario: AttachmentCase, at base: URL) async throws {
    let fm = FileManager.default
    let root = base.appendingPathComponent("local")
    let store = base.appendingPathComponent("drive/attachments")
    let offline = base.appendingPathComponent("disconnected")
    let paths = Locations(root: root, attachments: store)
    try PrivateFiles.directory(store)
    try paths.prepare()
    if scenario != .upgrade38 { try paths.rememberAttachmentStore(paths.currentAttachmentStoreID()) }
    var target = Profile(), other = Profile()
    target.address = "remove@example.test"
    other.address = "keep@example.test"
    target.configured = true
    other.configured = true
    target.syncPaused = true
    other.syncPaused = true
    var keys: Set<UUID> = [target.key, other.key]
    var denied = false
    func model() -> MailModel {
      let m = MailModel(paths: paths, deferStorage: true,
        readCredentials: { _ in preconditionFailure("unexpected credential read") },
        removeCredentials: { key in
          guard key == target.key else { preconditionFailure("wrong account") }
          if denied { throw Failure("test vault unavailable") }
          keys.remove(key) // Removing a missing key is idempotent.
        }, confirmServers: { _ in preconditionFailure("unexpected approval") })
      m.disableAutomaticPollingForTests()
      return m
    }
    let creator = model()
    for p in [other, target] {
      var request = creator.request("mappingFixture", p)
      request.size = 2
      guard try await creator.call(request, Bool.self) else { throw Failure("mail fixture") }
    }
    let folder = store.appendingPathComponent(target.id.uuidString)
    let file = folder.appendingPathComponent("local.txt")
    let kept = store.appendingPathComponent(other.id.uuidString + "/keep.txt")
    let db = root.appendingPathComponent("mail/\(target.id).sqlite")
    let draft = paths.settings.appendingPathComponent(target.id.uuidString + "/draft-new.json")
    let bytes = Data("mail attachment".utf8)
    for item in [file, kept, draft] {
      try PrivateFiles.directory(item.deletingLastPathComponent())
      try bytes.write(to: item)
    }
    var prefs = Preferences()
    prefs.profiles = [other, target]
    try paths.save(prefs)
    _ = try paths.startupPreferences(release: "38")
    if scenario == .upgrade38 {
      prefs.profiles = [other]
      prefs.pendingRemovals = [ProfileRemoval(id: target.id, key: target.key)]
      try paths.save(prefs)
      guard !String(decoding: try Data(contentsOf: paths.config), as: UTF8.self).contains("attachmentStoreID")
      else { throw Failure("legacy fixture contains a binding") }
    }
    let m = model()
    await m.start()
    guard m.storageReady, m.rows.count == 2 else { throw Failure("startup") }
    let original = try paths.currentAttachmentStoreID()
    func disconnect() throws { try fm.moveItem(at: store, to: offline) }
    func reconnect() throws { try fm.moveItem(at: offline, to: store) }
    func requireOffline(_ operation: () throws -> Void) throws {
      do { try operation(); throw Failure("accepted absent or changed store") }
      catch is AttachmentStoreUnavailable {}
      let state = try paths.read()
      guard state.hasPendingCleanup, state.removedProfileIDs?.contains(target.id) != true,
            state.profiles.map(\.id) == [other.id],
            try paths.credentialIndex()?.pendingRemovals == state.pendingRemovals,
            fm.fileExists(atPath: db.path), try Data(contentsOf: draft) == bytes else {
        throw Failure("premature completion or lost data")
      }
    }
    func substitute() throws {
      try disconnect()
      try PrivateFiles.directory(folder)
      try Data("another store".utf8).write(to: file)
      guard try paths.currentAttachmentStoreID() != original else { throw Failure("same identity") }
    }
    func returnOriginal() throws {
      guard try Data(contentsOf: file) == Data("another store".utf8) else { throw Failure("wrong store modified") }
      try fm.moveItem(at: store, to: base.appendingPathComponent("other-drive"))
      try reconnect()
    }
    switch scenario {
    case .connected:
      try m.delete(target)
    case .absentProfileFolder:
      try fm.removeItem(at: folder)
      try m.delete(target)
    case .upgrade38:
      try m.retryRemovals()
      guard let job = m.prefs.pendingRemovals?.first, job.needsApproval, !m.prefs.hasRetryableCleanup,
            keys.contains(target.key), try Data(contentsOf: file) == bytes else { throw Failure("automatic legacy cleanup") }
      do { try m.confirmRecoveredRemoval(job); throw Failure("no store approval") }
      catch is AttachmentStoreUnavailable {}
      try substitute()
      try requireOffline { try m.confirmRecoveredRemoval(job, approving: original) }
      try returnOriginal()
      denied = true
      do { try m.confirmRecoveredRemoval(job, approving: original); throw Failure("ignored denial") }
      catch let error as Failure where error.message == "test vault unavailable" {}
      guard try paths.read().pendingRemovals?.first?.attachmentStoreID == original,
            m.prefs.hasRetryableCleanup else { throw Failure("lost one-time approval") }
      denied = false
      let next = model()
      await next.start()
    case .recoveryOffline:
      denied = true
      do { try m.delete(target); throw Failure("expected interrupted deletion") }
      catch let error as Failure where error.message == L("cleanupIncomplete") {}
      denied = false
      try Data("{".utf8).write(to: paths.config)
      let recovery = model()
      await recovery.start()
      guard let backup = recovery.startupIssue?.backup else { throw Failure("missing backup") }
      await recovery.start(restoring: backup)
      guard let job = recovery.prefs.pendingRemovals?.first, job.needsApproval,
            job.attachmentStoreID == original else { throw Failure("lost live store reference") }
      try disconnect()
      try requireOffline { try recovery.confirmRecoveredRemoval(job) }
      try reconnect()
      try recovery.retryRemovals()
      guard try Data(contentsOf: file) == bytes else { throw Failure("approval bypassed") }
      try recovery.confirmRecoveredRemoval(job)
    case .differentStore:
      try substitute()
      try requireOffline { try m.delete(target) }
      let foreign = kept.deletingLastPathComponent()
      try PrivateFiles.directory(foreign)
      try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: foreign.path)
      _ = try paths.startupPreferences(release: "other-disk")
      guard try fm.attributesOfItem(atPath: foreign.path)[.posixPermissions] as? Int == 0o755
      else { throw Failure("changed permissions on another drive") }
      try requireOffline { try m.retryRemovals() }
      try returnOriginal()
      try m.retryRemovals()
    case .disconnected, .retryOffline, .reconnect, .keyAlreadyRemoved, .neighbor:
      if scenario == .keyAlreadyRemoved { keys.remove(target.key) }
      try disconnect()
      try requireOffline { try m.delete(target) }
      guard try paths.read().pendingRemovals?.first?.attachmentStoreID == original,
            !fm.fileExists(atPath: store.path) else { throw Failure("missing store replaced") }
      if scenario == .retryOffline {
        for _ in 0..<2 { try requireOffline { try m.retryRemovals() } }
      }
      if scenario == .neighbor {
        guard try Data(contentsOf: offline.appendingPathComponent(other.id.uuidString + "/keep.txt")) == bytes,
              keys.contains(other.key) else { throw Failure("neighbor changed while offline") }
      }
      try reconnect()
      if scenario == .reconnect {
        let next = model()
        await next.start()
      } else { try m.retryRemovals() }
    }
    let state = try paths.read()
    guard state.removedProfileIDs == [target.id], !state.hasPendingCleanup,
          try paths.credentialIndex()?.pendingRemovals == nil,
          !fm.fileExists(atPath: folder.path), !fm.fileExists(atPath: db.path), !fm.fileExists(atPath: draft.path),
          keys == [other.key], try Data(contentsOf: kept) == bytes, try paths.checkDatabases([other]) == 1
    else { throw Failure("cleanup incomplete or affected another profile") }
  }

  static func recoveryReading(_ root: URL) async throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    try paths.prepare()
    var attempts: [UUID] = []
    func model() -> MailModel {
      MailModel(paths: paths, deferStorage: true, readCredentials: { p in
        // Stop at the credential boundary, before any network operation.
        attempts.append(p.id)
        throw Failure("offline fixture")
      })
    }
    var prefs = Preferences()
    let maker = model()
    for name in ["first", "second"] {
      var p = Profile()
      p.address = name + "@example.test"
      p.configured = true
      var create = maker.request("mappingFixture", p)
      create.size = 2
      guard try await maker.call(create, Bool.self) else { throw Failure("unread fixture") }
      prefs.profiles.append(p)
    }
    let first = prefs.profiles[0], second = prefs.profiles[1]
    try paths.save(prefs)
    _ = try paths.startupPreferences()
    try Data("{".utf8).write(to: paths.config)
    let recovered = model()
    await recovered.start()
    guard let backup = recovered.startupIssue?.backup else { throw Failure("missing backup") }
    await recovered.start(restoring: backup)
    recovered.disableAutomaticPollingForTests()
    guard let unread = recovered.rows.first(where: { !$0.Seen }), attempts.isEmpty
    else { throw Failure("expected offline unread mail") }
    await recovered.read(unread)
    guard let opened = recovered.thread.first, opened.Seen, (opened.Version ?? 0) < 1
    else { throw Failure("local reading failed") }
    await recovered.restoreIfNeeded(opened)
    guard attempts.isEmpty else { throw Failure("automatic server request during recovery") }
    print("PASS recovery opens an unread legacy message locally without pushSeen or restore")

    let reopened = model()
    await reopened.start()
    reopened.disableAutomaticPollingForTests()
    guard try await reopened.localMessage(unread.id, in: first).Seen else { throw Failure("lost read flag") }
    // The caller may still hold the original profile from before recovery.
    reopened.submitSeen(first)
    await reopened.restoreIfNeeded(opened)
    await reopened.refresh()
    guard attempts.isEmpty else { throw Failure("recovery pause lost after restart") }
    print("PASS recovery persists after restart, including local read status and stale profile inputs")

    let manual = try JSONDecoder().decode(Letter.self, from: Data("""
      {"ID":1,"Sender":"","Address":"","Subject":"","To":"","CC":"","MessageID":"",
       "Body":"","Date":1,"Count":1,"Seen":true,"NeedsDownload":true,"Version":2}
      """.utf8))
    await reopened.restoreIfNeeded(manual, requested: true)
    await reopened.restoreIfNeeded(opened)
    guard attempts == [first.id] else { throw Failure("manual download changed recovery permissions") }
    attempts.removeAll()
    print("PASS explicit download is allowed once without enabling automatic requests")

    // No settings directory here. A failed resume must not enable networking in memory.
    reopened.paths = Locations(root: root.appendingPathComponent("missing"), attachments: paths.attachments)
    reopened.resumeSync(first)
    reopened.paths = paths
    await reopened.restoreIfNeeded(opened)
    guard attempts.isEmpty, reopened.profile?.syncPaused == true, reopened.busy.isEmpty
    else { throw Failure("failed resume enabled networking") }
    print("PASS failed settings write keeps the profile paused after recovery")

    reopened.resumeSync(first)
    let limit = ContinuousClock.now + .seconds(5)
    while reopened.busy.contains(first.id) {
      guard ContinuousClock.now < limit else { throw Failure("resume timeout") }
      try await Task.sleep(for: .milliseconds(10))
    }
    guard attempts == [first.id], try paths.read().profiles[1].syncPaused == true
    else { throw Failure("wrong profile resumed") }
    attempts.removeAll()
    reopened.submitSeen(second)
    await reopened.restoreIfNeeded(opened)
    await reopened.refresh()
    guard attempts == [first.id] else { throw Failure("recovery state leaked across profiles") }
    print("PASS explicit resume allows automatic retrieval for that profile alone")

    // A later ordinary pause must retain its pre-recovery behavior.
    var normal = try paths.read()
    normal.profiles[0].syncPaused = true
    try paths.save(normal)
    attempts.removeAll()
    let paused = model()
    await paused.start()
    paused.disableAutomaticPollingForTests()
    guard let another = paused.rows.first(where: { !$0.Seen }) else { throw Failure("missing second message") }
    await paused.read(another)
    guard attempts == [first.id] else { throw Failure("ordinary pause suppressed pushSeen") }
    await paused.restoreIfNeeded(opened)
    guard attempts == [first.id, first.id] else { throw Failure("ordinary pause suppressed restore") }
    print("PASS an ordinary pause still allows read status updates and fetching the original")
  }

  static func main() async throws {
    guard let bridge = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail"),
      try String(contentsOf: bridge, encoding: .utf8).contains("TestUIBridge")
    else { throw Failure("Use the test bridge only.") }
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    try await recoveryAfterRotation(root.appendingPathComponent("rotation"))
    try await recoveryBoundaries(root.appendingPathComponent("boundaries"))
    for scenario in AttachmentCase.allCases {
      try await attachmentCleanup(scenario, at: root.appendingPathComponent("attachments-" + scenario.rawValue))
      print("PASS SEC-11 \(scenario.rawValue)")
    }
    for scenario in RemovalCase.allCases {
      try await removalRecovery(scenario, at: root.appendingPathComponent(scenario.rawValue))
      print("PASS SEC-09/10 \(scenario.rawValue)")
    }
    try await recoveryReading(root.appendingPathComponent("recovery"))
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))

    func launch(profiles: [Profile], expectedRows: Int, readError: Bool = false) async throws -> MailModel {
      var prefs = Preferences()
      prefs.profiles = profiles
      prefs.size = 25
      prefs.grouped = false
      if !profiles.isEmpty { try paths.save(prefs) }
      let model = MailModel(paths: paths, deferStorage: true, readCredentials: { _ in
        preconditionFailure("Startup must not need credentials for paused profiles")
      })
      // Check the transitions synchronously, even if the worker returns immediately.
      var started = false, finished = false
      let loading = model.$loadingInitialList.dropFirst().sink { active in
        if active {
          precondition(!model.storageReady && !started)
          started = true
        } else if started {
          precondition(model.rows.count == expectedRows && model.pageStatus.isEmpty != readError)
          finished = true
        }
      }
      let ready = model.$storageReady.sink { ready in
        if ready { precondition(model.loadingInitialList == !profiles.isEmpty) }
      }
      await model.start()
      withExtendedLifetime((loading, ready)) {}
      precondition(model.storageReady && model.startupIssue == nil && !model.loadingInitialList)
      precondition(started == !profiles.isEmpty && finished == started)
      return model
    }

    _ = try await launch(profiles: [], expectedRows: 0)
    print("PASS first launch skips the mail loader")
    var first = Profile()
    first.address = "first@example.test"
    first.syncPaused = true
    let empty = try await launch(profiles: [first], expectedRows: 0)
    print("PASS a genuinely empty folder appears only after the local read")
    let created = try await empty.call(empty.request("scrollFixture", first), Bool.self)
    precondition(created)
    first.configured = true
    var second = Profile()
    second.address = "second@example.test"
    second.syncPaused = true
    let populated = try await launch(profiles: [first, second], expectedRows: 25)
    precondition(populated.selected == first.id && populated.total == 100)
    print("PASS first local page is ready before the loader disappears with two profiles")

    // A local read must be independent of the attachment directory.
    var broken = Profile()
    broken.address = "broken@example.test"
    try Data().write(to: paths.attachments.appendingPathComponent(broken.id.uuidString))
    broken.syncPaused = true
    _ = try await launch(profiles: [broken], expectedRows: 0)
    print("PASS local database read with unavailable attachments")
    broken.imap.host = "read-error.example.test"
    _ = try await launch(profiles: [broken], expectedRows: 0, readError: true)
    print("PASS a failed first read ends the loader with an error")
  }
}
#endif
