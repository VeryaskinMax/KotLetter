// Run with Tests/folder-priority.sh. Only the test worker and temporary mailboxes are used.
import AppKit

@main @MainActor struct FolderPriorityTests {
  static func waitUntil(_ condition: () -> Bool) async throws {
    let deadline = ContinuousClock.now + .seconds(5)
    while !condition() {
      guard ContinuousClock.now < deadline else { throw Failure("Истекло время ожидания операции") }
      try await Task.sleep(for: .milliseconds(10))
    }
  }

  static func profile(_ host: String) -> Profile {
    var p = Profile()
    p.imap.host = host + ".example.test"
    p.address = "anna@" + p.imap.host
    p.configured = true
    return p
  }

  static func testMoveRules(_ m: MailModel, otherProfile: Profile) async throws {
    var meter = RuleMoveMeter()
    meter.receive(.connecting(.init(Moved: 0, Total: 20)), now: 0)
    meter.receive(.running(.init(Moved: 0, Total: 20)), now: 10)
    meter.receive(.running(.init(Moved: 2, Total: 20)), now: 11)
    precondition(meter.remaining == nil)
    meter.receive(.running(.init(Moved: 5, Total: 20)), now: 12)
    precondition(meter.remaining == 6)
    meter.receive(.retrying, now: 13)
    precondition(meter.remaining == nil && meter.done == 5)
    meter.receive(.running(.init(Moved: 5, Total: 20)), now: 25)
    meter.receive(.running(.init(Moved: 10, Total: 20)), now: 26)
    precondition(meter.remaining == 2)
    meter.receive(.running(.init(Moved: 20, Total: 20, Updated: 0, UpdateTotal: 25)), now: 28)
    precondition(meter.refreshing && meter.total == 25 && meter.done == 0 && meter.remaining == nil)
    meter.receive(.running(.init(Moved: 20, Total: 20, Updated: 10, UpdateTotal: 25)), now: 30)
    precondition(meter.remaining == 3)
    meter.receive(.finished(20), now: 33)
    precondition(meter.done == 20 && meter.total == 20 && meter.remaining == nil)
    print("PASS time estimates exclude login, retries and previous stages")

    let dest = "Работа"
    var p = profile("bin")
    p.localFolderIDs = [dest]
    let pair = "pair@example.test", other = "news@notion.so"
    p.rules = [Rule(op: "equals", value: "  PAIR@example.TEST ", target: dest)]
    p.blocked = ["  OTHER@Example.test "]
    precondition(p.missingSenders(["other@example.test"], to: "Спам").isEmpty)
    precondition(p.missingSenders([pair, pair.uppercased()], to: "Другая") == [pair])
    var disabled = p
    disabled.rules[0].enabled = false
    let reactivated = disabled.addSenderRules([pair, pair], to: dest)
    precondition(reactivated == [pair] && disabled.rules.count == 1 && disabled.rules[0].enabled)
    precondition(Profile().missingSenders([pair], to: dest) == [pair])
    try m.replace(p)
    let _: Bool = try await m.call(m.request("scrollFixture", p), Bool.self)
    m.prefs.size = 25
    m.selected = p.id
    m.folder = "Входящие"
    await m.refresh()
    let ids = m.rows.prefix(2).map(\.id)
    let move = MoveSelection(profile: p, ids: ids, target: dest)
    let offered = try await m.selectionAddresses(move)
    precondition(offered == [other])
    let created = try await m.queueMove(move, creatingRulesFor: offered)
    precondition(created == [other] && m.total == 98 && m.profile?.rules.count == 2)
    let next = MoveSelection(profile: p, ids: [m.rows.first { $0.Address == other }!.id], target: dest)
    let repeatOffer = try await m.selectionAddresses(next)
    precondition(repeatOffer.isEmpty)
    let duplicate = try await m.queueMove(next, creatingRulesFor: offered)
    precondition(duplicate.isEmpty && m.profile?.rules.count == 2 && m.total == 97)
    print("PASS mixed selection only offers missing rules, skip preserves history, stale selection cannot duplicate")

    m.sync(p)
    var events = [RuleMoveStatus]()
    let notice = try await m.applyMoveRules(move, senders: created) { events.append($0) }
    precondition(notice == nil && !m.busy.contains(p.id) && m.total == 74)
    precondition(events == [.waiting, .counting, .finished(23)])
    m.folder = dest
    await m.refresh()
    precondition(m.total == 26 && m.alert == nil)
    print("PASS confirmed history waits for sync, moves only the newly added sender across pages")

    var paused = m.profile!
    paused.syncPaused = true
    try m.replace(paused)
    let spam = MoveSelection(profile: paused, ids: [ids[0]], target: "Спам")
    let blocked = try await m.queueMove(spam, creatingRulesFor: [pair])
    let again = try await m.selectionAddresses(spam)
    let queued = try await m.applyMoveRules(spam, senders: blocked)
    precondition(again.isEmpty && queued != nil)
    precondition(!m.busy.contains(p.id) && m.syncWorkers[p.id] == nil)
    paused.syncPaused = false
    paused.blocked = m.profile!.blocked
    try m.replace(paused)
    events.removeAll()
    let complete = try await m.applyMoveRules(spam, senders: blocked) { event in
      events.append(event)
      if event == .finished(0) {
        // The move still owns this profile until applyMoveRules returns.
        // A timer tick can already start work on a different profile.
        m.pollMail()
        precondition(m.syncWorkers[otherProfile.id] != nil)
        precondition(m.busy.contains(p.id) && m.syncWorkers[p.id] == nil)
      }
    }
    precondition(complete == nil)
    precondition(!m.busy.contains(p.id))
    precondition(m.syncWorkers[p.id] == nil)
    precondition(events == [.counting, .finished(0)])
    try await waitUntil { m.busy.isEmpty }
    precondition(m.syncWorkers.isEmpty)
    print("PASS polling skips the reserved profile and other profiles finish independently")
    print("PASS spam sender deduplicated, paused moves remain queued, no false progress on empty batch")

    let server = profile("moves")
    try m.replace(server)
    let _: Bool = try await m.call(m.request("scrollFixture", server), Bool.self)
    m.selected = server.id
    m.folder = "Входящие"
    await m.refresh()
    let sample = m.rows.first { $0.Address == other }!
    let remote = MoveSelection(profile: server, ids: [sample.id], target: "Спам")
    let senders = try await m.queueMove(remote, creatingRulesFor: [other])
    events.removeAll()
    let message = try await m.applyMoveRules(remote, senders: senders) { events.append($0) }
    precondition(message == nil && m.total == 75 && !m.busy.contains(server.id))
    precondition(events.contains(.connecting(.init(Moved: 0, Total: 24))))
    precondition(events.contains(.running(.init(Moved: 1, Total: 24))))
    precondition(events.contains(.running(.init(Moved: 24, Total: 24, Updated: 25, UpdateTotal: 25))))
    precondition(events.last == .finished(24))
    print("PASS real move events through the bridge, separate refresh count, finished only after list update")
  }

  static func testFolderTrash(_ m: MailModel) async throws {
    var p = profile("folder-trash")
    p.syncPaused = true
    p.localFolderIDs = ["Group/News"]
    try m.replace(p)
    let _: Bool = try await m.call(m.request("scrollFixture", p), Bool.self)
    m.selected = p.id
    m.folder = "Входящие"
    m.prefs.size = 25
    precondition(m.folderTree(p).paths.contains("Group"))
    for path in ["Group", "Корзина", "Черновики"] {
      precondition(!m.canMoveFolderMailToTrash(p, path: path))
    }
    for path in ["Group/News", "Входящие", "Спам", "Отправленные"] {
      precondition(m.canMoveFolderMailToTrash(p, path: path))
    }
    await m.confirmFolderTrash(p, path: m.folder)
    let first = m.moveSelection!
    precondition(first.ids.count == 100 && first.profile.id == p.id)
    precondition(first.sourceFolder == "Входящие" && first.target == "Корзина")
    let addresses = try await m.selectionAddresses(first)
    precondition(addresses.isEmpty)
    m.moveSelection = nil // Cancel, then reopen. No IDs should be pending yet.
    await m.confirmFolderTrash(p, path: m.folder)
    let confirmed = m.moveSelection!
    precondition(Set(confirmed.ids) == Set(first.ids))
    let added = try await m.queueMove(confirmed, creatingRulesFor: ["news@github.com"])
    m.moveSelection = nil
    precondition(added.isEmpty && m.profile?.rules.isEmpty == true && m.syncWorkers[p.id] == nil)
    await m.confirmFolderTrash(p, path: m.folder)
    precondition(m.moveSelection == nil && m.alert == L("noMessagesToMove"))
    m.alert = nil
    m.folder = "Спам"
    await m.confirmFolderTrash(p, path: m.folder)
    precondition(m.moveSelection?.ids.count == 1)
    m.moveSelection = nil
    print("PASS folder trash confirms all pages, excludes synthetic groups and drafts, preserves other folders and never creates rules")
  }

  static func testMirroredFolders(_ m: MailModel, root: URL) async throws {
    var p = profile("pause")
    p.mirrorFolderOperations = true
    p.localFolderIDs = ["Local"]
    try m.replace(p)
    var confirm = m.request("confirm", p)
    confirm.folders = ["Remote", "Other"].map {
      Folder(Remote: $0, Local: $0, Delimiter: "/", Selectable: true, Selected: true)
    }
    let _: Bool = try await m.call(confirm, Bool.self)
    await m.loadFolders(p)
    m.sync(p)
    try await waitUntil { m.statuses[p.id]?.contains(L("downloadedOf", 4, 20)) == true }
    let worker = m.syncWorkers[p.id]!
    let log = root.appendingPathComponent(p.id.uuidString + "-folder-edits")
    var started = 0
    let create = Task {
      started += 1
      try await m.addFolder(p, name: "New", parent: nil)
    }
    try await waitUntil { started == 1 }
    let rename = Task {
      started += 1
      try await m.renameFolder(p, path: "Remote", to: "Server")
    }
    try await waitUntil { started == 2 }
    let move = Task {
      started += 1
      try await m.placeFolder(p, path: "Remote", relativeTo: "Other", inside: true, after: false)
    }
    try await waitUntil { started == 3 }
    try await m.placeFolder(p, path: "Other", relativeTo: "Входящие", inside: false, after: false)
    try await m.placeFolder(p, path: "Local", relativeTo: "Other", inside: true, after: false)
    try await m.renameFolder(p, path: "Local", to: "Personal")
    try await m.renameFolder(p, path: "Спам", to: "Junk")
    let live = m.prefs.profiles.first { $0.id == p.id }!
    precondition(!FileManager.default.fileExists(atPath: log.path))
    precondition(m.syncWorkers[p.id] === worker && m.busy.contains(p.id))
    precondition(m.folderTree(live).paths.first == "Other" && m.folderTree(live).parents["Local"] == "Other")
    precondition(live.displayFolder("Remote") == "Remote" && m.folderTree(live).parents["Remote"] == nil)
    precondition(live.displayFolder("Local") == "Personal" && live.displayFolder("Спам") == "Junk")
    m.pauseSync(p)
    try await create.value
    try await rename.value
    try await move.value
    let actions = try String(contentsOf: log, encoding: .utf8).split(separator: "\n").map { $0.split(separator: " ").map(String.init) }
    precondition(actions == [["newFolder","New","New"],["renameFolder","Remote","Server"],["reparentFolder","Remote","Other"]])
    let final = m.prefs.profiles.first { $0.id == p.id }!
    precondition(final.syncPaused == true && !m.busy.contains(p.id))
    precondition(final.displayFolder("Remote") == "Server" && final.displayFolder("Local") == "Personal")
    precondition(m.folderTree(final).paths.first == "Other")
    precondition(m.folderTree(final).parents["Remote"] == "Other" && m.folderTree(final).parents["Local"] == "Other")
    print("PASS mirrored commands queue in order, local edits survive server changes and pause")
  }

  static func main() async throws {
    _ = NSApplication.shared
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let store = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let a = profile("counter"), b = profile("pause"), c = profile("offline")
    var snapshots: [[String]] = []
    let m = MailModel(paths: store, readCredentials: { account in
      if account.key == a.key {
        // Record exactly which changes were committed before each sync started.
        let saved = try store.read().profiles.first { $0.id == a.id }
        snapshots.append(saved?.localFolderIDs ?? [])
      }
      return Credentials(imap: Secret(login: "anna", password: "fixture")).editing(account)
    })
    m.disableAutomaticPollingForTests()
    for p in [a, b, c] { try m.replace(p) }
    precondition(m.prefs.checkInterval == .tenSeconds)
    m.sync(a)
    try await waitUntil { snapshots.count == 1 }
    m.requestSync(a)
    m.requestSync(a)
    try await m.addFolder(a, name: "First", parent: nil)
    try await waitUntil { !m.busy.contains(a.id) }
    let calls = try Data(contentsOf: root.appendingPathComponent(a.id.uuidString + "-calls"))
    precondition(calls.count == 2 && snapshots == [[], ["First"]])
    print("PASS creation precedes a coalesced follow-up sync")

    m.sync(b)
    try await waitUntil { m.statuses[b.id]?.contains(L("downloadedOf", 4, 20)) == true }
    let worker = m.syncWorkers[b.id]!
    precondition(m.settingsActivity(b.id) == L("profileSyncing") && m.settingsActivity(a.id) == nil)
    let entry = try m.credentialsForEditing(b)
    precondition(!entry.missing && entry.value.imap.login == "anna")
    do {
      try m.delete(b)
      preconditionFailure("Cannot delete a syncing profile")
    } catch { precondition(error.localizedDescription == L("waitForMailOperationsToFinish")) }
    try await m.addFolder(b, name: "Parent", parent: nil)
    try await m.addFolder(b, name: "Child", parent: "Parent")
    try await m.renameFolder(b, path: "Parent", to: "Renamed")
    try await m.placeFolder(b, path: "Parent", relativeTo: "Входящие", inside: true, after: false)
    try await m.placeFolder(b, path: "Спам", relativeTo: "Входящие", inside: false, after: false)
    let saved = try store.read().profiles.first { $0.id == b.id }!
    precondition(saved.displayFolder("Parent") == "Renamed")
    precondition(m.folderTree(saved).ancestors("Parent/Child") == ["Parent", "Входящие"])
    precondition(m.folderTree(saved).paths.first == "Спам")
    precondition(m.syncWorkers[b.id] === worker && m.busy.contains(b.id))
    print("PASS local creation, rename, nesting and reorder saved during the same sync")

    m.sync(a)
    try await m.renameFolder(a, path: "First", to: "Renamed")
    try await m.placeFolder(a, path: "First", relativeTo: "Входящие", inside: true, after: false)
    try await waitUntil { !m.busy.contains(a.id) }
    let current = m.prefs.profiles.first { $0.id == a.id }!
    precondition(current.displayFolder("First") == "Renamed")
    precondition(m.folderTree(current).parents["First"] == "Входящие")
    precondition(m.syncWorkers[b.id] === worker)
    print("PASS completion preserves local changes and another profile keeps syncing")
    m.pauseSync(b)
    try await waitUntil { !m.busy.contains(b.id) }
    precondition(m.settingsActivity(b.id) == nil)
    await m.acquireFolderEdit(b.id)
    precondition(m.settingsActivity(b.id) == L("profileBusy"))
    m.finishProfileOperation(b.id)
    precondition(m.settingsActivity(b.id) == nil)
    print("PASS profile settings remain readable during sync and follow reservation changes")
    let paused = m.prefs.profiles.first { $0.id == b.id }!
    precondition(paused.syncPaused == true && paused.displayFolder("Parent") == "Renamed")
    precondition(m.folderTree(paused).parents["Parent"] == "Входящие")
    print("PASS pause preserves local edits")
    try await testMirroredFolders(m, root: root)

    let stale = FolderRemovalPrompt(profileID: b.id, path: "Parent", paths: ["Parent"])
    do {
      try await m.removeFolder(b, prompt: stale, target: "Корзина")
      fatalError("A new child must invalidate deletion")
    } catch let error as Failure { precondition(error.message.contains(L("theFolderContentsHaveChangedReopen"))) }
    precondition(!m.busy.contains(b.id) && m.localFolders(b.id).contains("Parent/Child"))
    print("PASS changed subtree protected and reservation released")

    m.sync(c)
    try await m.addFolder(c, name: "Offline", parent: nil)
    try await waitUntil { !m.busy.contains(c.id) }
    precondition(m.localFolders(c.id).contains("Offline") && m.syncWorkers[c.id] == nil)
    print("PASS local edit survives sync failure")

    let prompt = FolderRemovalPrompt(profileID: a.id, path: "First", paths: ["First"])
    m.sync(a)
    try await m.removeFolder(a, prompt: prompt, target: "Корзина")
    precondition(!m.localFolders(a.id).contains("First") && m.busy.isEmpty)
    precondition(m.prefs.profiles.first { $0.id == a.id }?.pendingFolderRemoval == nil)
    print("PASS removal waits for sync and completes without leaving a pending job")

    let bin = profile("bin")
    try m.replace(bin)
    let _: Bool = try await m.call(m.request("scrollFixture", bin), Bool.self)
    var request = m.request("trashItems", bin)
    request.group = true
    let items = try await m.call(request, [TrashItem].self)
    precondition(items.count == 1)
    let purge = PurgeSelection(profile: bin, items: items)
    m.selected = bin.id
    m.folder = "Корзина"
    m.checked = [items[0].ID]
    m.sync(bin)
    try await waitUntil { m.statuses[bin.id]?.contains(L("downloadedOf", 1, 50)) == true }
    m.requestSync(bin)
    m.purge(purge)
    m.purge(purge)
    precondition(m.purging.contains(bin.id))
    precondition(m.purgeProgress[bin.id]?.Stage == .waiting && m.purgeProgress[bin.id]?.remaining == 1)
    precondition(m.settingsActivity(bin.id) == L("profileSyncing"))
    m.selected = a.id
    m.folder = "Входящие"
    m.checked = [42]
    try await waitUntil { !m.purging.contains(bin.id) && !m.busy.contains(bin.id) }
    let history = try String(contentsOf: root.appendingPathComponent(bin.id.uuidString + "-calls"), encoding: .utf8)
    precondition(history == "xpx" && m.checked == [42] && m.alert == nil)
    print("PASS sync, one confirmed purge, one follow-up sync, unrelated selection intact")

    var pausedBin = bin
    pausedBin.syncPaused = true
    try m.replace(pausedBin)
    m.selected = bin.id
    m.folder = "Корзина"
    m.checked = [items[0].ID, 42]
    m.confirmPurge(pausedBin, ids: Array(m.checked))
    try await waitUntil { m.purgeSelection != nil }
    let confirmed = m.purgeSelection!
    m.purgeSelection = nil
    precondition(confirmed.items.count == 1 && confirmed.items[0].ID == items[0].ID)
    m.purge(confirmed)
    try await waitUntil { m.purgeProgress[bin.id]?.InFlight == 1 }
    precondition(m.purgeProgress[bin.id]?.Deleted == 0 && m.purgeProgress[bin.id]?.Stage == .deleting)
    precondition(m.settingsActivity(bin.id) == L("deletingTrash"))
    try await waitUntil { !m.purging.contains(bin.id) }
    precondition(m.lastPurge?.selection == confirmed.id && m.lastPurge?.result.Stage == .done)
    precondition(m.lastPurge?.result.Deleted == 1 && m.lastPurge?.result.remaining == 0)
    precondition(m.checked.isEmpty && m.syncWorkers[bin.id] == nil && m.alert == nil)
    print("PASS only trash IDs confirmed, no hidden selection or restart while paused")

    m.purge(PurgeSelection(profile: c, items: items))
    try await waitUntil { m.purgeProgress[c.id]?.Stage == .retry }
    precondition(m.purgeProgress[c.id]?.RetrySeconds == 3 && m.purgeProgress[c.id]?.Deleted == 0)
    try await waitUntil { !m.purging.contains(c.id) }
    precondition(!m.busy.contains(c.id) && m.alert?.contains(L("purgeDialTimeout", c.imap.host, c.imap.port, 2)) == true)
    let partial = PurgeProgress(Stage: .deleting, Total: 503, Deleted: 250, Skipped: 1, InFlight: 250)
    precondition(partial.remaining == 252)
    let failure = partial.failure(Failure("test"), detail: .init(stage: .purge, reason: .disconnected), endpoint: c.imap)
    precondition(failure == L("purgeUncertain", 250, 503, 250, "test"))
    print("PASS trash waiting, batch progress, success, timeout and partial failure")
    m.alert = nil
    var changed = bin
    changed.imap.host = "changed.example.test"
    try m.replace(changed)
    m.purge(purge)
    try await waitUntil { !m.purging.contains(bin.id) }
    precondition(!m.busy.contains(bin.id) && m.alert?.contains(L("profileSettingsHaveChangedCheckTrash")) == true)
    m.alert = nil
    print("PASS server failure and a changed profile release the queue safely")

    let firstIdle = profile("idle"), secondIdle = profile("idle")
    let marker = Folder(Remote: "Marker", Local: "Marker", Delimiter: "/", Selectable: true, Selected: true)
    for p in [firstIdle, secondIdle] {
      try m.replace(p)
      m.sync(p)
      try await waitUntil { !m.busy.contains(p.id) }
      precondition(m.remote[p.id] == [])
      m.remote[p.id] = [marker]
    }
    for p in [firstIdle, secondIdle] {
      m.sync(p, scheduled: true)
      try await waitUntil { !m.busy.contains(p.id) }
      precondition(m.remote[p.id] == [marker])
      m.sync(p)
      try await waitUntil { !m.busy.contains(p.id) }
      precondition(m.remote[p.id] == [])
    }
    print("PASS per-profile checkpoints, idle timer skips refresh, manual check still reloads")
    try await testMoveRules(m, otherProfile: a)
    try await testFolderTrash(m)
  }
}
