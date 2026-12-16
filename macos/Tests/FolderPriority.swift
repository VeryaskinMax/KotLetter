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

  static func testMoveRules(_ m: MailModel) async throws {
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
    precondition(again.isEmpty && queued != nil && m.busy.isEmpty && m.syncWorkers.isEmpty)
    paused.syncPaused = false
    paused.blocked = m.profile!.blocked
    try m.replace(paused)
    events.removeAll()
    let complete = try await m.applyMoveRules(spam, senders: blocked) { events.append($0) }
    precondition(complete == nil && m.busy.isEmpty && m.syncWorkers.isEmpty)
    precondition(events == [.counting, .finished(0)])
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

  static func main() async throws {
    _ = NSApplication.shared
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let store = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let a = profile("counter"), b = profile("pause"), c = profile("offline")
    var snapshots: [[String]] = []
    let m = MailModel(paths: store, readCredentials: { key in
      if key == a.key {
        // Record exactly which changes were committed before each sync started.
        let saved = try store.read().profiles.first { $0.id == a.id }
        snapshots.append(saved?.localFolderIDs ?? [])
      }
      return Credentials(imap: Secret(login: "anna", password: "fixture"))
    })
    for p in [a, b, c] { try m.replace(p) }
    precondition(m.prefs.checkInterval == .tenSeconds)
    m.sync(a)
    m.requestSync(a)
    m.requestSync(a)
    try await m.addFolder(a, name: "First", parent: nil)
    try await waitUntil { !m.busy.contains(a.id) }
    let calls = try Data(contentsOf: root.appendingPathComponent(a.id.uuidString + "-calls"))
    precondition(calls.count == 2 && snapshots == [[], ["First"]])
    print("PASS creation precedes a coalesced follow-up sync")

    m.sync(b)
    try await waitUntil { m.statuses[b.id]?.contains(L("downloadedOf", 4, 20)) == true }
    let first = Task { try await m.addFolder(b, name: "Parent", parent: nil) }
    let second = Task { try await m.addFolder(b, name: "Child", parent: "Parent") }
    m.sync(a)
    try await m.renameFolder(a, path: "First", to: "Renamed")
    m.sync(a)
    try await m.placeFolder(a, path: "First", relativeTo: "Входящие", inside: true, after: false)
    let current = m.prefs.profiles.first { $0.id == a.id }!
    precondition(current.displayFolder("First") == "Renamed")
    precondition(m.folderTree(current).parents["First"] == "Входящие")
    precondition(!m.localFolders(b.id).contains("Parent") && m.syncWorkers[b.id] != nil)
    print("PASS rename and move wait for their own profile only")
    m.pauseSync(b)
    try await first.value
    try await second.value
    precondition(m.localFolders(b.id).contains("Parent/Child"))
    precondition(m.prefs.profiles.first { $0.id == b.id }?.syncPaused == true)
    print("PASS paused sync releases queued edits in order without losing pause")

    let stale = FolderRemovalPrompt(profileID: b.id, path: "Parent", paths: ["Parent"])
    do {
      try await m.removeFolder(b, prompt: stale, target: "Корзина")
      fatalError("A new child must invalidate deletion")
    } catch let error as Failure { precondition(error.message.contains(L("theFolderContentsHaveChangedReopen"))) }
    precondition(!m.busy.contains(b.id) && m.localFolders(b.id).contains("Parent/Child"))
    print("PASS changed subtree protected and reservation released")

    m.sync(c)
    try await m.addFolder(c, name: "Offline", parent: nil)
    precondition(m.localFolders(c.id).contains("Offline") && m.syncWorkers[c.id] == nil)
    print("PASS sync failure releases a waiting local edit")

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
    try await waitUntil { !m.purging.contains(bin.id) }
    precondition(m.checked.isEmpty && m.syncWorkers[bin.id] == nil && m.alert == nil)
    print("PASS only trash IDs confirmed, no hidden selection or restart while paused")

    m.purge(PurgeSelection(profile: c, items: items))
    try await waitUntil { !m.purging.contains(c.id) }
    precondition(!m.busy.contains(c.id) && m.alert != nil)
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
    try await testMoveRules(m)
  }
}
