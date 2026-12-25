import Darwin
import Foundation
import SQLite3

struct StorageIssue: LocalizedError {
  let message: String
  var backup: URL?
  var errorDescription: String? { message }
}

struct MailUsage {
  let messages: Int?
  let bytes: Int64?

  static func total(_ rows: [MailUsage]) -> MailUsage {
    let counts = rows.compactMap(\.messages), sizes = rows.compactMap(\.bytes)
    return MailUsage(messages: counts.count == rows.count ? counts.reduce(0, +) : nil,
                     bytes: sizes.count == rows.count ? sizes.reduce(0, +) : nil)
  }
}

extension Locations {
  var backups: URL { settings.appendingPathComponent("backups", isDirectory: true) }

  static var releaseID: String {
    let info = Bundle.main.infoDictionary ?? [:]
    let version = info["KotLetterVersion"] as? String ?? info["CFBundleShortVersionString"] as? String ?? "local"
    return version + "-" + (info["CFBundleVersion"] as? String ?? "0")
  }

  // Never open a user's database with CREATE or run the worker's schema updates
  // before the inspection. Read-only SQLite also sees committed data in the WAL.
  @discardableResult
  func checkDatabases(_ profiles: [Profile], full: Bool = true) throws -> Int {
    var count = 0
    for profile in profiles {
      let file = root.appendingPathComponent("mail").appendingPathComponent(profile.id.uuidString + ".sqlite")
      if !FileManager.default.fileExists(atPath: file.path) && !profile.configured { continue }
      do {
        let attributes = try file.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
        guard attributes.isRegularFile == true, attributes.isSymbolicLink == false, (attributes.fileSize ?? 0) > 0 else {
          throw Failure(L("theDatabaseFileIsMissingOr"))
        }
        try Self.inspectDatabase(file, full: full)
        count += 1
      } catch {
        throw StorageIssue(message: L("couldNotVerifyTheDatabaseFor", profile.displayName))
      }
    }
    return count
  }

  private struct CannotOpen: Error {}

  // The system SQLite can return CANTOPEN on a read-only schema query
  // after the last writer has checkpointed and removed both WAL files.
  // Never ignore an existing journal or accept an inspection that raced a writer.
  private struct ClosedDatabase: Equatable {
    let device: dev_t
    let inode: ino_t
    let size: off_t
    let modification, change: [Int]

    init?(_ file: URL) {
      var info = stat()
      guard lstat(file.path, &info) == 0, info.st_mode & S_IFMT == S_IFREG else { return nil }
      device = info.st_dev
      inode = info.st_ino
      size = info.st_size
      modification = [info.st_mtimespec.tv_sec, info.st_mtimespec.tv_nsec]
      change = [info.st_ctimespec.tv_sec, info.st_ctimespec.tv_nsec]
      for suffix in ["-wal", "-shm", "-journal"] {
        guard lstat(file.path + suffix, &info) == -1, errno == ENOENT else { return nil }
      }
    }
  }

  private static func inspectDatabase(_ file: URL, full: Bool) throws {
    try readDatabase(file) { scalar in
      guard try scalar("SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('messages','folders')") == "2",
            try !full || scalar("PRAGMA quick_check(1)") == "ok"
      else { throw Failure(L("theMailDatabaseIsUnavailableOr")) }
    }
  }

  // Reuse the read-only WAL handling without running an integrity check
  // or opening the worker when the diagnostics tab is shown.
  func mailUsage(_ ids: [UUID]) -> [MailUsage] {
    let bound = try? boundAttachmentStoreID(readOnly: true)
    let store = bound.flatMap { managedAttachmentStore(bound: $0) }
    return ids.map { id in
      let file = root.appendingPathComponent("mail").appendingPathComponent(id.uuidString + ".sqlite")
      var bytes: Int64 = 0
      for suffix in ["", "-wal", "-shm", "-journal"] {
        var info = stat()
        if lstat(file.path + suffix, &info) != 0 {
          if !suffix.isEmpty && errno == ENOENT { continue }
          return MailUsage(messages: nil, bytes: nil)
        }
        guard info.st_mode & S_IFMT == S_IFREG else { return MailUsage(messages: nil, bytes: nil) }
        bytes += info.st_blocks * 512
      }
      let count = try? Self.readDatabase(file) { scalar in Int(try scalar("SELECT count(*) FROM messages")) }
      let parts = try? store?.allocatedBytes(profile: id)
      return MailUsage(messages: count, bytes: parts.map { bytes + $0 })
    }
  }

  private static func readDatabase<T>(_ file: URL, _ read: ((String) throws -> String) throws -> T) throws -> T {
    do {
      return try readDatabase(at: file.path, flags: SQLITE_OPEN_READONLY, read)
    } catch is CannotOpen {
      guard let before = ClosedDatabase(file) else { throw CannotOpen() }
      let handle = try FileHandle(forReadingFrom: file)
      defer { try? handle.close() }
      // Both format bytes must explicitly specify WAL.
      guard let header = try handle.read(upToCount: 20), header.count == 20,
            header[18] == 2, header[19] == 2 else { throw CannotOpen() }
      let result = try readDatabase(at: file.absoluteString + "?immutable=1",
        flags: SQLITE_OPEN_READONLY | SQLITE_OPEN_URI, read)
      guard ClosedDatabase(file) == before else { throw CannotOpen() }
      return result
    }
  }

  private static func readDatabase<T>(at path: String, flags: Int32,
                                      _ read: ((String) throws -> String) throws -> T) throws -> T {
    let failure = Failure(L("theMailDatabaseIsUnavailableOr"))
    var database: OpaquePointer?
    defer { sqlite3_close(database) }
    let opened = sqlite3_open_v2(path, &database, flags, nil)
    if opened == SQLITE_CANTOPEN { throw CannotOpen() }
    guard opened == SQLITE_OK else { throw failure }
    sqlite3_busy_timeout(database, 3000)
    func scalar(_ sql: String) throws -> String {
      var statement: OpaquePointer?
      defer { sqlite3_finalize(statement) }
      let prepared = sqlite3_prepare_v2(database, sql, -1, &statement, nil)
      if prepared == SQLITE_CANTOPEN { throw CannotOpen() }
      guard prepared == SQLITE_OK else { throw failure }
      let step = sqlite3_step(statement)
      if step == SQLITE_CANTOPEN { throw CannotOpen() }
      guard step == SQLITE_ROW, let value = sqlite3_column_text(statement, 0) else { throw failure }
      return String(cString: value)
    }
    return try read(scalar)
  }

  private func latestBackup() -> URL? {
    guard let files = try? FileManager.default.contentsOfDirectory(at: backups,
      includingPropertiesForKeys: [.contentModificationDateKey, .isRegularFileKey, .isSymbolicLinkKey]) else { return nil }
    return files.compactMap { url -> (URL, Date)? in
      guard url.lastPathComponent.hasPrefix("preferences-before-"), url.pathExtension == "json",
            let info = try? url.resourceValues(forKeys: [.contentModificationDateKey, .isRegularFileKey, .isSymbolicLinkKey]),
            info.isRegularFile == true, info.isSymbolicLink == false, let date = info.contentModificationDate else { return nil }
      return (url, date)
    }.sorted { $0.1 > $1.1 }.first { (try? Self.decodePreferences(Data(contentsOf: $0.0))) != nil }?.0
  }

  // Backups stay inside settings when the user relocates their storage. Each
  // snapshot contains only preferences.json, never the mail store or Keychain.
  private func archive(_ bytes: Data, prefix: String, available: Int?) throws {
    let remaining = available ?? (try? backups.resourceValues(forKeys: [.volumeAvailableCapacityKey]))?.volumeAvailableCapacity
    guard remaining.map({ $0 >= bytes.count }) ?? true else { throw CocoaError(.fileWriteOutOfSpace) }
    let file = backups.appendingPathComponent(prefix + "-" + UUID().uuidString + ".json")
    try PrivateFiles.write(bytes, to: file)
    guard try Data(contentsOf: file) == bytes else {
      throw StorageIssue(message: L("couldNotVerifyTheBackupCheck"))
    }
  }

  // Run off the main thread. A successful marker is scoped to this storage
  // directory, so a failed attempt never skips the inspection on the next launch.
  func startupPreferences(release: String = Locations.releaseID, restoring backup: URL? = nil,
                          availableBytes: Int? = nil) throws -> Preferences {
    do {
      try prepare()
      let fm = FileManager.default
      try PrivateFiles.directory(backups)
      guard try backups.resourceValues(forKeys: [.isSymbolicLinkKey]).isSymbolicLink == false else {
        throw StorageIssue(message: L("theBackupFolderMustNotBe"))
      }
      let marker = backups.appendingPathComponent("checked-build")
      let previous = try? String(contentsOf: marker, encoding: .utf8)
      let update = previous != release
      let existing = fm.fileExists(atPath: config.path) ? try Data(contentsOf: config) : nil
      let mail = root.appendingPathComponent("mail")
      if existing == nil, backup == nil, latestBackup() == nil,
         try !fm.contentsOfDirectory(atPath: mail.path).contains(where: { $0.hasSuffix(".sqlite") }) {
        if update { try release.write(to: marker, atomically: true, encoding: .utf8) }
        return Preferences()
      }
      let current = existing.flatMap { try? Self.decodePreferences($0) }
      if let backup {
        guard current == nil, backup == latestBackup() else {
          throw StorageIssue(message: L("theSettingsOrBackupHaveChanged"))
        }
        var restored = try Self.decodePreferences(Data(contentsOf: backup))
        // Never reuse historical keys, including after loss of the whole index.
        // A healthy live settings file takes a different path on upgrade below.
        let index = try credentialIndex()
        // Only the live index can attest to deletion. A missing database or
        // password is not evidence, and old snapshots cannot authorize cleanup.
        restored.removedProfileIDs = index?.removedProfileIDs
        restored.pendingRemovals = index?.pendingRemovals?.map {
          var job = $0
          job.requiresConfirmation = true
          return job
        }
        restored.pendingCredentialRemovals = index.flatMap { $0.retired.isEmpty ? nil : $0.retired }
        let excluded = (restored.removedProfileIDs ?? []).union((restored.pendingRemovals ?? []).map(\.id))
        restored.profiles.removeAll { excluded.contains($0.id) }
        var remaining = index?.active ?? [:]
        for i in restored.profiles.indices {
          let id = restored.profiles[i].id
          let current = remaining.removeValue(forKey: id)
          restored.profiles[i].key = current ?? UUID()
          restored.profiles[i].needsSignIn = current == nil ? true : nil
          if let digest = index?.mailboxDigests?[id] { restored.profiles[i].mailboxDigest = digest }
        }
        restored.retainedCredentials = remaining.isEmpty ? nil : remaining.map { id, key in
          RetainedCredential(id: id, key: key, mailboxDigest: index?.mailboxDigests?[id])
        }
        // A snapshot may predate revoked consent. Pausing sync does not block image requests.
        restored.downloadSenderLogos = false
        if restored.imageLoading == .always { restored.imageLoading = .ask }
        try checkDatabases(restored.profiles)
        for i in restored.profiles.indices {
          // A historical snapshot must not replay old server-side actions.
          restored.profiles[i].pendingFolderRemoval = nil
          restored.profiles[i].syncPaused = true
          restored.profiles[i].awaitingRecoveryResume = true
        }
        if let existing { try archive(existing, prefix: "damaged-preferences", available: availableBytes) }
        let unchanged = fm.fileExists(atPath: config.path) ? try Data(contentsOf: config) : nil
        guard existing == unchanged, try credentialIndex() == index else {
          throw StorageIssue(message: L("settingsHaveChangedCheckAgain"))
        }
        try save(restored)
        try release.write(to: marker, atomically: true, encoding: .utf8)
        return restored
      }
      guard let current, let existing else {
        throw StorageIssue(message: L("theSettingsFileIsMissingOr"), backup: latestBackup())
      }
      try checkDatabases(current.profiles, full: update)
      // A valid live configuration is authoritative after an interrupted
      // two-file write, and supplies the initial index on upgrade.
      let index = try CredentialIndex(current)
      if try credentialIndex(liveSettingsVerified: true) != index { try writeCredentialIndex(index) }
      if update {
        // Only managed regular files, never symlink targets or user-selected source attachments.
        let store = managedAttachmentStore(bound: try boundAttachmentStoreID())
        for p in current.profiles {
          let drafts = settings.appendingPathComponent(p.id.uuidString)
          try store?.protect(profile: p.id)
          if fm.fileExists(atPath: drafts.path) {
            try PrivateFiles.protect(drafts, directory: true)
            for url in try fm.contentsOfDirectory(at: drafts, includingPropertiesForKeys: nil)
              where url.lastPathComponent.hasPrefix("draft-") && url.pathExtension == "json" {
              try PrivateFiles.protect(url)
            }
          }
          let db = mail.appendingPathComponent(p.id.uuidString + ".sqlite")
          if fm.fileExists(atPath: db.path) { try PrivateFiles.protect(db) }
        }
      }
      if update {
        let safeRelease = release.filter { $0.isLetter || $0.isNumber || ".-".contains($0) }
        try archive(existing, prefix: "preferences-before-" + safeRelease, available: availableBytes)
        try release.write(to: marker, atomically: true, encoding: .utf8)
      }
      return current
    } catch let failure as StorageIssue {
      throw failure
    } catch let failure as Failure {
      throw StorageIssue(message: failure.localizedDescription)
    } catch let error as CocoaError where error.code == .fileWriteOutOfSpace {
      throw StorageIssue(message: L("notEnoughDiskSpaceForA"))
    } catch {
      throw StorageIssue(message: L("couldNotOpenMailStorageOr"))
    }
  }
}
