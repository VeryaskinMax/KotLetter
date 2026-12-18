// Isolated UI worker, temporary mailboxes. Timing samples are diagnostic, not CI thresholds.
import AppKit

@main @MainActor struct MailPerformanceTests {
  static func waitUntil(_ condition: () -> Bool) async throws {
    let deadline = ContinuousClock.now + .seconds(8)
    while !condition() {
      guard ContinuousClock.now < deadline else { throw Failure("Истекло время ожидания списка писем") }
      try await Task.sleep(for: .milliseconds(10))
    }
  }

  static func message(_ body: String) throws -> Letter {
    let raw = try JSONSerialization.data(withJSONObject: [
      "ID": 1, "Address": "", "Sender": "", "Subject": "", "To": "", "CC": "",
      "Body": body, "MessageID": "", "Date": 0, "Count": 1, "Seen": true,
    ])
    return try JSONDecoder().decode(Letter.self, from: raw)
  }

  static func main() async throws {
    _ = NSApplication.shared
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let store = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let m = MailModel(paths: store, readCredentials: { account in Credentials().editing(account) })
    let p = Profile()
    var other = Profile()
    other.address = "max@example.test"
    try m.replace(p)
    try m.replace(other)
    m.selected = p.id
    m.folder = "Черновики"
    let payload = String(repeating: "A", count: 1024 * 1024)
    for i in 0..<30 {
      let draft = Draft(to: "a@test.test", subject: "draft \(i)", html: "<img src='data:image/png;base64,\(payload)'>")
      try m.composer.save(draft, to: m.draftURL(p, String(i)))
    }
    let long = try message(String(repeating: "Текст большого сообщения. ", count: 24000))
    for _ in 1...4 {
      let start = ContinuousClock.now
      await m.reloadDrafts(p)
      precondition(m.drafts.count == 30)
      print("drafts", ContinuousClock.now - start)
      let tick = ContinuousClock.now
      let text = long.snippet
      print("snippet", ContinuousClock.now - tick)
      precondition(text == long.Body.prefix(150))
    }
    let mixed = try message("  \t Один\n   👩🏽‍💻  \r\nдва   ")
    let blank = try message("\r\n\t  ")
    precondition(mixed.snippet == "Один 👩🏽‍💻 два" && blank.snippet == L("noMessageText"))
    print("PASS bounded previews with whitespace and grapheme clusters")

    let url = m.draftURL(p, "2")
    let modified = try url.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate!
    let changed = Draft(to: "a@test.test", subject: "other 2", html: "<img src='data:image/png;base64,\(payload)'>")
    try m.composer.save(changed, to: url)
    try FileManager.default.setAttributes([.modificationDate: modified], ofItemAtPath: url.path)
    m.setSearchScope(.folder)
    m.query = "OTHER"
    await m.reloadDrafts(p)
    precondition(m.drafts.map(\.id) == ["2"])
    m.checkedDrafts = ["2"]
    try FileManager.default.removeItem(at: url)
    m.refreshDraftFiles(p)
    precondition(m.sidebarCount(p.id, "Черновики") == 29)
    m.query = ""
    m.setSearchScope(.profile)
    await m.reloadDrafts(p)
    precondition(m.drafts.count == 29 && m.checkedDrafts.isEmpty)
    m.selected = other.id
    await m.reloadDrafts(other)
    await m.reloadDrafts(p)
    precondition(m.drafts.isEmpty)
    print("PASS atomic replacement, filtering, deletion and isolation of drafts")

    m.selected = p.id
    m.folder = "Входящие"
    m.prefs.size = 25
    let created = try await m.call(m.request("scrollFixture", p), Bool.self)
    precondition(created)
    await m.loadFolders(p)
    await m.refresh()
    precondition(m.sidebarCount(p.id, "Черновики") == 30 && m.sidebarCount(other.id, "Черновики") == 0)
    precondition(m.pageIDs.count == 25 && m.total == 100)
    m.folder = "Черновики"
    await m.refresh()
    precondition(!m.groupList && m.draftPage.count == 25 && m.rows.isEmpty)
    m.extendList()
    try await waitUntil { !m.extending }
    let all = DraftEntry.merge(m.draftPage, m.rows, mirrored: ["1"])
    precondition(all.count == 30 && Set(all.map(\.id)).count == 30 && all.filter(\.cloud).count == 2)
    let server = all.last!.remote!
    await m.editServerDraft(server)
    precondition(m.composing && m.draft.subject == server.Subject && m.draftKey == "server-\(server.id)")
    precondition(!FileManager.default.fileExists(atPath: m.draftURL(p, m.draftKey).path))
    m.draft.body = "Правка"
    try m.persistDraft()
    try await waitUntil { m.rows.isEmpty && m.drafts.count == 30 }
    precondition(m.sidebarCount(p.id, "Черновики") == 30)
    precondition(DraftEntry.merge(m.draftPage, [server], mirrored: []).count == 30)
    m.composing = false
    print("PASS merged draft pages, server draft editor and single row after first local save")
    m.folder = "Входящие"
    m.resetSelection()
    try await waitUntil { m.pageIDs.count == 25 && !m.listLoading }
    m.extendList()
    try await waitUntil { !m.extending }
    precondition(m.rows.count == 50 && m.pageIDs == Set(m.rows.map(\.id)))
    let first = m.rows[0]
    let news = m.rows.first { $0.Address == "news@example.test" }!
    await m.read(news)
    try await waitUntil { !m.related.loading }
    precondition(m.related.items.count == 20 && m.related.total == 23)
    let initialIDs = m.related.items.map(\.id)
    m.loadMoreRelated()
    m.loadMoreRelated()
    try await waitUntil { !m.related.loading }
    precondition(m.related.items.count == 23 && Set(m.related.items.map(\.id)).count == 23)
    precondition(m.related.items.prefix(20).map(\.id) == initialIDs && m.related.total == 23)
    m.loadMoreRelated()
    precondition(!m.related.loading)
    var changedSettings = m.prefs
    changedSettings.relatedSize = 7
    try m.save(changedSettings)
    let restored = try store.read()
    precondition(restored.relatedSize == 7 && restored.size == 25)
    m.reloadRelated()
    try await waitUntil { !m.related.loading }
    precondition(m.related.items.count == 7 && m.related.total == 23)
    m.loadMoreRelated()
    m.loadMoreRelated()
    try await waitUntil { !m.related.loading }
    precondition(m.related.items.count == 14 && m.related.total == 23)
    m.loadMoreRelated()
    await m.read(first)
    try await waitUntil { !m.related.loading }
    precondition(m.related.total == 1 && m.related.items.map(\.Subject) == ["Письмо 001"])
    print("PASS contact history, independent batch size, busy/end guards and switching during load")
    m.search("Письмо 001")
    m.search("Письмо 002")
    try await waitUntil { !m.listLoading }
    precondition(m.rows.map(\.Subject) == ["Письмо 002"] && m.pageIDs.count == 1)
    precondition(m.thread.first?.id == first.id && m.opened == first.id)
    m.opened = nil
    precondition(m.thread.isEmpty && m.related.items.isEmpty && m.related.total == 0)
    m.composing = true
    m.draft = changed
    m.composing = false
    precondition(m.draft.html.isEmpty)
    print("PASS incremental loading, latest search, reader and editor lifetime")

    var request = m.request("selectedLetters", p)
    request.ids = Array(repeating: first.id, count: 3000)
    let letters = try await m.call(request, [Letter].self)
    precondition(letters.count == 3000 && letters.allSatisfy { $0.id == first.id })
    let stopped = SyncWorker()
    stopped.stop()
    do {
      _ = try await m.call(request, [Letter].self, worker: stopped)
      throw Failure("Остановленный запрос запущен повторно")
    } catch is CancellationError {}
    precondition(m.inFlight == 0 && m.alert == nil)
    print("PASS multi-chunk reply and cancelled worker")

    m.selected = other.id
    m.query = ""
    let ready = try await m.call(m.request("readerFixture", other), Bool.self)
    precondition(ready)
    await m.refresh()
    let chosen = m.rows[1]
    await m.read(chosen)
    precondition(m.thread.count == 120 && m.thread.filter { $0.BodyDeferred != true }.count == 2)
    let summary = m.thread[1]
    precondition(summary.BodyDeferred == true && summary.HTML == "" && !summary.Seen)
    let original = m.originalMessage(summary.replyParent!, excluding: summary.id)
    precondition(original?.id == m.thread[0].id)
    let peers = m.replyRecipients(chosen)
    precondition(peers.to == ["a@example.test"] && peers.cc == ["cc@example.test"])
    try await m.expandMessage(summary)
    let full = m.thread[1]
    precondition(full.HTML!.utf8.count > 96000 && full.Body.hasPrefix(summary.Body) && full.Files?.first?.Name == "Файл.pdf")
    precondition(!full.Seen && full.FromSent == true && m.opened == chosen.id)
    m.collapseMessage(full.id)
    precondition(m.thread[1].HTML == nil && m.thread[1].Files == nil && m.thread[1].snippet == full.snippet)
    try await m.expandMessage(m.thread[1])
    precondition(m.thread[1] == full)
    let order = m.thread.map(\.id)
    m.forward(other, ids: order)
    try await waitUntil { m.composing || m.alert != nil }
    precondition(m.alert == nil && m.draft.subject == "Fwd: Переписка")
    let parts = m.draft.body.components(separatedBy: L("forwardedMessageFrom")).dropFirst()
    precondition(parts.count == 120 && parts.first!.contains("Ответ 120.") && parts.last!.contains("Ответ 1."))
    precondition(m.draft.paths.count == 1 && m.draft.filenames?[m.draft.paths[0]] == "Файл.pdf")
    let saved = try JSONDecoder().decode(Draft.self, from: Data(contentsOf: m.draftURL(other, m.draftKey)))
    precondition(saved == m.draft)
    print("PASS 120-message forward, newest first, original texts and shared attachment retained")
    m.composing = false
    await m.read(chosen)
    m.forward(other, ids: [chosen.id], source: chosen.id)
    try await waitUntil { m.composing }
    await m.returnFromForward()
    precondition(!m.composing && m.opened == chosen.id && m.thread.count == 120)
    let another = m.thread[4]
    let loading = Task { try await m.expandMessage(another) }
    await Task.yield()
    m.opened = nil
    try await loading.value
    precondition(m.thread.isEmpty && m.originalMessage(summary.replyParent!, excluding: summary.id) == nil)
    print("PASS 120-message reader, recipients, original link, local expansion, collapse and close")
  }
}
