// swiftc -parse-as-library Sources/KotLetter/{Models,StorageCheck}.swift Tests/StorageCheckTests.swift -o .build/StorageCheck
import Foundation
import SQLite3

@main struct StorageCheckTests {
  static func mustFail(line: Int = #line, _ operation: () throws -> Preferences) throws -> StorageIssue {
    do { _ = try operation() }
    catch let issue as StorageIssue { return issue }
    throw Failure("Expected preflight to stop at \(line)")
  }

  static func main() throws {
    let fm = FileManager.default
    let dir = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? fm.removeItem(at: dir) }
    let store = Locations(root: dir, attachments: dir.appendingPathComponent("files"))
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
    // A cleanly closed Go SQLite connection removes the WAL sidecars. Use
    // only the checkpointed bytes of this fixture in a separate directory.
    let closed = Locations(root: dir.appendingPathComponent("Closed #1 ? 100%"), attachments: store.attachments)
    let closedFile = closed.root.appendingPathComponent("mail").appendingPathComponent(db.lastPathComponent)
    try fm.createDirectory(at: closedFile.deletingLastPathComponent(), withIntermediateDirectories: true)
    try validDB.write(to: closedFile)
    guard try closed.checkDatabases([profile]) == 1, try closed.checkDatabases([profile], full: false) == 1,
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
    let restored = try store.read().profiles.first
    let quarantine = try fm.contentsOfDirectory(at: store.backups, includingPropertiesForKeys: nil)
      .first { $0.lastPathComponent.hasPrefix("damaged-preferences-") }
    guard let quarantine, try Data(contentsOf: quarantine) == damaged,
          restored?.signature?.html == profile.signature?.html, restored?.rules.first?.target == "Работа",
          restored?.key == profile.key, restored?.syncPaused == true,
          restored?.pendingFolderRemoval == nil else { throw Failure("restore") }
    print("PASS recovery requires confirmation, keeps damaged original, restores profile references, signature and rules on pause")

    preferences.profiles.append(profile)
    try store.save(preferences)
    let duplicate = try mustFail { try store.startupPreferences(release: "3") }
    guard duplicate.backup == snapshot, try snapshots().count == 1 else { throw Failure("duplicate IDs backed up") }
    try fm.removeItem(at: store.config)
    let absent = try mustFail { try store.startupPreferences(release: "3") }
    guard absent.backup == snapshot, !fm.fileExists(atPath: store.config.path) else { throw Failure("missing preferences") }
    print("PASS duplicate profile identifiers and missing settings do not replace the last valid backup")
  }
}
