// Compiled with the app sources by Tests/release.sh.
import Foundation
import SQLite3

@main struct StorageCheckTests {
  static func mustFail(line: Int = #line, _ operation: () throws -> Preferences) throws -> StorageIssue {
    do { _ = try operation() }
    catch let issue as StorageIssue { return issue }
    throw Failure("Expected preflight to stop at \(line)")
  }

  static func recoveryPrivacy(in root: URL, database: Data, mode: ImageLoading?, expected: ImageLoading) throws {
    let store = Locations(root: root, attachments: root.appendingPathComponent("files"))
    try store.prepare()
    var profile = Profile()
    profile.configured = true
    let sender = "sender@example.test"
    profile.imageSenders = [sender]
    try database.write(to: root.appendingPathComponent("mail/\(profile.id.uuidString).sqlite"))
    var prefs = Preferences()
    prefs.profiles = [profile]
    if let mode {
      prefs.imageLoading = mode
      prefs.downloadSenderLogos = true
    }
    try store.save(prefs)
    let original = try Data(contentsOf: store.config)
    let healthy = try store.startupPreferences(release: "2")
    guard healthy.imageLoading == (mode ?? .ask), healthy.downloadSenderLogos == prefs.downloadSenderLogos,
          healthy.profiles.first?.awaitingRecoveryResume == nil
    else { throw Failure("normal upgrade changed privacy settings") }

    // The user revoked access after the snapshot. Recovery cannot infer that from the backup.
    prefs.imageLoading = .never
    prefs.downloadSenderLogos = false
    try store.save(prefs)
    if mode == nil { try FileManager.default.removeItem(at: store.config) }
    else { try Data("{".utf8).write(to: store.config) }
    let issue = try mustFail { try store.startupPreferences(release: "2") }
    guard let backup = issue.backup else { throw Failure("missing recovery snapshot") }
    let restored = try store.startupPreferences(release: "2", restoring: backup)
    let reopened = try store.startupPreferences(release: "2")
    for value in [restored, reopened] {
      guard value.imageLoading == expected, !value.allowLogoRequests, value.downloadSenderLogos != true,
            value.profiles.first?.syncPaused == true, value.profiles.first?.awaitingRecoveryResume == true,
            value.profiles.first?.imageSenders == [sender],
            !value.allowsImages(from: sender, in: profile.id),
            value.allowsImages(from: sender, in: profile.id, requested: true) == (expected == .ask)
      else { throw Failure("unsafe image permissions after restoring \(root.lastPathComponent)") }
    }
    guard try Data(contentsOf: backup) == original else { throw Failure("backup modified during recovery") }
    print("PASS recovery privacy for \(root.lastPathComponent), including restart")
  }

  static func checkAttachmentStorage(_ base: URL) throws {
    let fm = FileManager.default
    let root = base.appendingPathComponent("original")
    let initial = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let suite = "ru.kotletter.tests." + UUID().uuidString
    let defaults = UserDefaults(suiteName: suite)!
    defer { defaults.removePersistentDomain(forName: suite) }
    try initial.prepare()
    try initial.save(Preferences())
    let original = try initial.currentAttachmentStoreID()
    try initial.rememberAttachmentStore(original)
    let content = Data("attachment".utf8)
    try content.write(to: initial.attachments.appendingPathComponent("object"))
    let moved = try initial.relocated(to: base, filesOnly: false, defaults: defaults)
    let second = try moved.currentAttachmentStoreID()
    guard second != original, try moved.boundAttachmentStoreID() == second,
          try initial.boundAttachmentStoreID() == original else { throw Failure("mail relocation") }
    let files = try moved.relocated(to: base, filesOnly: true, defaults: defaults)
    let third = try files.currentAttachmentStoreID()
    guard third != second, try files.boundAttachmentStoreID() == third,
          try Data(contentsOf: files.attachments.appendingPathComponent("object")) == content
    else { throw Failure("attachment relocation") }
    var pending = Preferences()
    let job = ProfileRemoval(id: UUID(), key: UUID(), attachmentStoreID: third)
    pending.pendingRemovals = [job]
    try files.save(pending)
    do {
      _ = try files.relocated(to: root, filesOnly: true, defaults: defaults)
      throw Failure("moved with pending cleanup")
    } catch let error as Failure where error.message == L("cleanupIncomplete") {}
    let child = files.attachments.appendingPathComponent(job.id.uuidString)
    try fm.createSymbolicLink(at: child, withDestinationURL: initial.attachments)
    do {
      try files.removeAttachments(job.id, expected: third)
      throw Failure("accepted a link as a profile folder")
    } catch let error as Failure where error.message == L("cleanupIncomplete") {}
    guard try Data(contentsOf: initial.attachments.appendingPathComponent("object")) == content,
          try files.read().pendingRemovals == pending.pendingRemovals else { throw Failure("linked folder changed") }
    print("PASS relocation rebinds storage, pending cleanup blocks relocation, linked folder rejected")
  }

  static func checkMailUsage(_ base: URL) throws {
    let fm = FileManager.default
    let paths = Locations(root: base, attachments: base.appendingPathComponent("files"))
    try paths.prepare()
    try paths.rememberAttachmentStore(paths.currentAttachmentStoreID())
    let id = UUID(), missing = UUID()
    let file = base.appendingPathComponent("mail/\(id.uuidString).sqlite")
    var db: OpaquePointer?
    guard sqlite3_open(file.path, &db) == SQLITE_OK else { throw Failure("usage fixture") }
    defer { sqlite3_close(db) }
    let sql = "PRAGMA journal_mode=WAL; CREATE TABLE messages(m TEXT); INSERT INTO messages VALUES('a'),('a');"
    guard sqlite3_exec(db, sql, nil, nil, nil) == SQLITE_OK else { throw Failure("usage WAL") }
    func allocated(_ path: String) throws -> Int64 {
      var info = stat()
      guard lstat(path, &info) == 0 else { throw Failure("missing usage fixture") }
      return info.st_blocks * 512
    }
    let initial = paths.mailUsage([id, missing])
    let databaseBytes = try ["", "-wal", "-shm"].map { try allocated(file.path + $0) }.reduce(0, +)
    guard initial[0].messages == 2, initial[0].bytes == databaseBytes,
          initial[1].messages == nil, MailUsage.total(initial).bytes == nil,
          !fm.fileExists(atPath: base.appendingPathComponent("mail/\(missing.uuidString).sqlite").path)
    else { throw Failure("usage must see WAL and leave missing profiles alone") }
    let folder = paths.attachments.appendingPathComponent(id.uuidString)
    try fm.createDirectory(at: folder, withIntermediateDirectories: true)
    let part = folder.appendingPathComponent(String(repeating: "a", count: 64))
    try Data("fixture".utf8).write(to: part)
    try Data("excluded".utf8).write(to: folder.appendingPathComponent(".temporary"))
    let row = paths.mailUsage([id])[0]
    let expected = try databaseBytes + allocated(part.path)
    let total = MailUsage.total([row, initial[0]])
    guard row.bytes == expected, total.messages == 4, total.bytes == expected + databaseBytes
    else { throw Failure("incorrect attachment or total size") }
    let link = folder.appendingPathComponent(String(repeating: "b", count: 64))
    try fm.createSymbolicLink(at: link, withDestinationURL: part)
    let unsafe = paths.mailUsage([id])[0]
    guard unsafe.messages == 2, unsafe.bytes == nil, MailUsage.total([row, unsafe]).bytes == nil
    else { throw Failure("unsafe attachment must not produce a partial total") }
    let offline = Locations(root: base, attachments: base.appendingPathComponent("disconnected"))
    let detached = offline.mailUsage([id])[0]
    guard detached.messages == 2, detached.bytes == nil else { throw Failure("unavailable attachment store") }
    print("PASS mail usage counts local copies, WAL and allocated files, handles missing data")
  }

  static func main() throws {
    let fm = FileManager.default
    let dir = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? fm.removeItem(at: dir) }
    let store = Locations(root: dir, attachments: dir.appendingPathComponent("files"))
    try checkMailUsage(dir.appendingPathComponent("usage"))
    try checkCredentialIndex(dir.appendingPathComponent("index"))
    try checkRemovalIndex(dir.appendingPathComponent("removals"))
    try checkAttachmentStorage(dir.appendingPathComponent("relocation"))
    let first = try store.startupPreferences(release: "1")
    guard first.profiles.isEmpty, !fm.fileExists(atPath: store.config.path) else { throw Failure("first launch") }
    var profile = Profile()
    profile.configured = true
    profile.address = "fixture@example.test"
    profile.signature = MailSignature(text: "Имя", html: "<b>Имя</b>")
    profile.rules = [Rule(name: "Договоры", target: "Работа")]
    profile.pendingFolderRemoval = FolderRemoval(
      path: "Архив", paths: ["Архив"], boxes: [], target: "Входящие", mirror: true)
    let db = dir.appendingPathComponent("mail/\(profile.id.uuidString).sqlite")
    let marker = store.backups.appendingPathComponent("checked-build")
    var preferences = Preferences()
    preferences.profiles.append(profile)
    preferences.retireCredential(UUID())
    try store.save(preferences)
    let original = try Data(contentsOf: store.config)
    let missing = try mustFail { try store.startupPreferences(release: "2") }
    guard missing.backup == nil, !fm.fileExists(atPath: db.path), try Data(contentsOf: store.config) == original else {
      throw Failure("missing database silently replaced")
    }
    let corrupt = Data("invalid database".utf8)
    try corrupt.write(to: db)
    _ = try mustFail { try store.startupPreferences(release: "2") }
    guard try Data(contentsOf: db) == corrupt, try String(contentsOf: marker, encoding: .utf8) == "1" else {
      throw Failure("damaged database changed or marked as checked")
    }
    print("PASS missing and malformed databases stop startup, original files remain untouched")

    try fm.removeItem(at: db)
    var connection: OpaquePointer?
    guard sqlite3_open(db.path, &connection) == SQLITE_OK else { throw Failure("sqlite open") }
    let setup = "PRAGMA page_size=4096; PRAGMA journal_mode=WAL; CREATE TABLE messages(m TEXT); CREATE TABLE folders(id INTEGER);"
    guard sqlite3_exec(connection, setup, nil, nil, nil) == SQLITE_OK else { throw Failure("fixture failed") }
    guard try store.checkDatabases([profile]) == 1 else { throw Failure("uncheckpointed WAL ignored") }
    guard sqlite3_close(connection) == SQLITE_OK else { throw Failure("fixture close") }
    let validDB = try Data(contentsOf: db)
    try recoveryPrivacy(in: dir.appendingPathComponent("always"), database: validDB, mode: .always, expected: .ask)
    try recoveryPrivacy(in: dir.appendingPathComponent("ask"), database: validDB, mode: .ask, expected: .ask)
    try recoveryPrivacy(in: dir.appendingPathComponent("never"), database: validDB, mode: .never, expected: .never)
    try recoveryPrivacy(in: dir.appendingPathComponent("legacy"), database: validDB, mode: nil, expected: .ask)
    // A cleanly closed Go SQLite connection removes the WAL sidecars. Use
    // only the checkpointed bytes of this fixture in a separate directory.
    let closed = Locations(root: dir.appendingPathComponent("Closed #1 ? 100%"), attachments: store.attachments)
    let closedFile = closed.root.appendingPathComponent("mail").appendingPathComponent(db.lastPathComponent)
    try fm.createDirectory(at: closedFile.deletingLastPathComponent(), withIntermediateDirectories: true)
    try validDB.write(to: closedFile)
    guard try closed.checkDatabases([profile]) == 1, try closed.checkDatabases([profile], full: false) == 1,
          closed.mailUsage([profile.id])[0].messages == 0,
          try Data(contentsOf: closedFile) == validDB else { throw Failure("closed WAL without sidecars") }
    print("PASS read-only inspection after a clean WAL shutdown, including URI-sensitive paths")
    // Break the first b-tree page of the temporary messages table, but keep
    // the schema intact. A header check alone cannot catch this case.
    var brokenPage = validDB
    brokenPage[4096] = 0xff
    try brokenPage.write(to: closedFile)
    do {
      _ = try closed.checkDatabases([profile])
      throw Failure("damaged closed WAL accepted")
    } catch is StorageIssue {}
    try brokenPage.write(to: db, options: .atomic)
    guard try store.checkDatabases([profile], full: false) == 1 else { throw Failure("schema unreadable") }
    _ = try mustFail { try store.startupPreferences(release: "2") }
    guard try String(contentsOf: marker, encoding: .utf8) == "1",
      try Data(contentsOf: db) == brokenPage else { throw Failure("damaged page was modified") }
    try validDB.write(to: db, options: .atomic)
    print("PASS read-only database check sees pending WAL changes and detects integrity violations")

    // Even when the main file is healthy, a committed schema change in WAL
    // takes precedence over the checkpointed copy.
    var pending: OpaquePointer?
    guard sqlite3_open(closedFile.path, &pending) == SQLITE_OK else { throw Failure("open fixture") }
    guard sqlite3_exec(pending, "DROP TABLE folders", nil, nil, nil) == SQLITE_OK else { throw Failure("WAL fixture") }
    do {
      _ = try closed.checkDatabases([profile])
      throw Failure("accepted obsolete schema despite a newer WAL")
    } catch is StorageIssue {}
    sqlite3_close(pending)
    print("PASS valid checkpoint cannot mask a missing table in the active WAL")

    let noSpace = try mustFail { try store.startupPreferences(release: "2", availableBytes: 0) }
    guard noSpace.message == L("notEnoughDiskSpaceForA"), try String(contentsOf: marker, encoding: .utf8) == "1",
          try Data(contentsOf: store.config) == original else { throw Failure("disk full") }
    func snapshots() throws -> [URL] {
      try fm.contentsOfDirectory(at: store.backups, includingPropertiesForKeys: nil).filter {
        $0.lastPathComponent.hasPrefix("preferences-before-")
      }
    }
    let loaded = try store.startupPreferences(release: "2")
    guard let snapshot = try snapshots().first, loaded.profiles.first?.id == profile.id,
          try Data(contentsOf: snapshot) == original, try snapshots().count == 1,
          try fm.attributesOfItem(atPath: snapshot.path)[.posixPermissions] as? Int == 0o600 else {
      throw Failure("first backup")
    }
    preferences.profiles[0].name = "Edited"
    // Cleanup completed after the snapshot. Recovery must not replay it.
    preferences.pendingCredentialRemovals = nil
    try store.save(preferences)
    _ = try store.startupPreferences(release: "2")
    guard try snapshots().count == 1, try Data(contentsOf: snapshot) == original else { throw Failure("overwritten snapshot") }
    _ = try mustFail { try store.startupPreferences(release: "2", restoring: snapshot) }
    guard try store.read().profiles.first?.name == "Edited" else { throw Failure("healthy preferences overwritten") }
    print("PASS disk-full refuses upgrade, retry creates one owner-only backup, healthy settings cannot be overwritten")

    let damaged = Data("{".utf8)
    try damaged.write(to: store.config)
    let issue = try mustFail { try store.startupPreferences(release: "2") }
    guard issue.backup == snapshot, try Data(contentsOf: store.config) == damaged else { throw Failure("auto restore") }
    _ = try mustFail { try store.startupPreferences(release: "2", restoring: snapshot, availableBytes: 0) }
    guard try Data(contentsOf: store.config) == damaged else { throw Failure("out of space during recovery") }
    _ = try store.startupPreferences(release: "2", restoring: snapshot)
    let recovered = try store.read()
    precondition(!recovered.hasPendingCleanup)
    let restored = recovered.profiles.first
    let quarantine = try fm.contentsOfDirectory(at: store.backups, includingPropertiesForKeys: nil)
      .first { $0.lastPathComponent.hasPrefix("damaged-preferences-") }
    guard let quarantine, try Data(contentsOf: quarantine) == damaged,
          restored?.signature?.html == profile.signature?.html, restored?.rules.first?.target == "Работа",
          restored?.key == profile.key, restored?.syncPaused == true,
          restored?.pendingFolderRemoval == nil else { throw Failure("restore") }
    print("PASS recovery requires confirmation, keeps damaged original, restores profile references, signature and rules on pause")

    preferences.profiles.append(profile)
    // Simulate external corruption, bypassing the writer's duplicate ID check.
    try JSONEncoder().encode(preferences).write(to: store.config)
    let duplicate = try mustFail { try store.startupPreferences(release: "3") }
    guard duplicate.backup == snapshot, try snapshots().count == 1 else { throw Failure("duplicate IDs backed up") }
    try fm.removeItem(at: store.config)
    let absent = try mustFail { try store.startupPreferences(release: "3") }
    guard absent.backup == snapshot, !fm.fileExists(atPath: store.config.path) else { throw Failure("missing preferences") }
    print("PASS duplicate profile identifiers and missing settings do not replace the last valid backup")
  }

  static func checkRemovalIndex(_ root: URL) throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    try paths.prepare()
    let kept = Profile(), job = ProfileRemoval(id: UUID(), key: UUID())
    var live = Preferences()
    live.profiles = [kept]
    live.pendingRemovals = [job]
    try JSONEncoder().encode(live).write(to: paths.config)
    // Build 37 only put the key into the index. Healthy settings can upgrade it.
    struct Legacy: Encodable {
      let active: [UUID: UUID]
      let retired: Set<UUID>
    }
    let legacy = Legacy(active: [kept.id: kept.key], retired: [job.key])
    try JSONEncoder().encode(legacy).write(to: paths.credentialIndexURL)
    guard try paths.credentialIndex()?.pendingRemovals == nil else { throw Failure("inferred removal") }
    _ = try paths.startupPreferences(release: "38")
    guard let index = try paths.credentialIndex(), index.pendingRemovals == [job], index.retired.isEmpty
    else { throw Failure("old pending removal not migrated") }
    let damaged = Data("{".utf8)
    try damaged.write(to: paths.config)
    let issue = try mustFail { try paths.startupPreferences(release: "38") }
    guard let backup = issue.backup else { throw Failure("migration snapshot") }
    let data = try JSONEncoder().encode(index)
    for conflict in [
      ProfileRemoval(id: kept.id, key: job.key), ProfileRemoval(id: job.id, key: kept.key),
      ProfileRemoval(id: job.id, key: UUID()), ProfileRemoval(id: UUID(), key: job.key)
    ] {
      var invalid = try JSONSerialization.jsonObject(with: data) as! [String: Any]
      invalid["pendingRemovals"] = try JSONSerialization.jsonObject(with: JSONEncoder().encode([job, conflict]))
      try JSONSerialization.data(withJSONObject: invalid).write(to: paths.credentialIndexURL)
      _ = try mustFail { try paths.startupPreferences(release: "38", restoring: backup) }
      guard try Data(contentsOf: paths.config) == damaged else { throw Failure("conflict changed storage") }
    }
    print("PASS migration from build 37 and rejection of conflicting live removal records")
  }

  static func checkCredentialIndex(_ root: URL) throws {
    let paths = Locations(root: root, attachments: root.appendingPathComponent("files"))
    try paths.prepare()
    let p = Profile()
    var live = Preferences()
    live.profiles = [p]
    // Simulate an upgrade from a version without a separate index.
    let bytes = try JSONEncoder().encode(live)
    try bytes.write(to: paths.config)
    _ = try paths.startupPreferences(release: "36")
    let expected = try CredentialIndex(live)
    guard try paths.credentialIndex() == expected else { throw Failure("index migration") }
    let broken = Data("{".utf8)
    try broken.write(to: paths.credentialIndexURL)
    _ = try paths.startupPreferences(release: "36")
    guard try paths.credentialIndex() == expected, try Data(contentsOf: paths.config) == bytes
    else { throw Failure("repair from healthy preferences") }
    // A rename failure must put the old index back before any Keychain change.
    let fm = FileManager.default
    try fm.removeItem(at: paths.config)
    try fm.createDirectory(at: paths.config, withIntermediateDirectories: false)
    var updated = live
    updated.profiles[0].key = UUID()
    do { try paths.save(updated, previous: live); preconditionFailure("overwrote a directory") } catch {}
    guard try paths.credentialIndex() == expected else { throw Failure("index rollback") }
    try fm.removeItem(at: paths.config)
    let issue = try mustFail { try paths.startupPreferences(release: "36") }
    guard let backup = issue.backup else { throw Failure("no recovery candidate") }
    try broken.write(to: paths.credentialIndexURL)
    _ = try mustFail { try paths.startupPreferences(release: "36", restoring: backup) }
    guard !fm.fileExists(atPath: paths.config.path), try Data(contentsOf: paths.credentialIndexURL) == broken
    else { throw Failure("untrusted snapshot replaced broken index") }
    try fm.removeItem(at: paths.credentialIndexURL)
    try fm.createSymbolicLink(at: paths.credentialIndexURL, withDestinationURL: backup)
    _ = try mustFail { try paths.startupPreferences(release: "36", restoring: backup) }
    guard try Data(contentsOf: backup) == bytes else { throw Failure("followed index symlink") }
    print("PASS migration, index repair, failed commit rollback and rejection of damaged or linked references")
  }
}
