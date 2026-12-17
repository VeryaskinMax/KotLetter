import AppKit

@main @MainActor struct SearchTests {
  static func main() async throws {
    _ = NSApplication.shared
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let m = MailModel(paths: Locations(root: root, attachments: root.appendingPathComponent("files")),
                      readCredentials: { _ in fatalError("Local search requested credentials") })
    func waitForPage() async throws {
      let deadline = ContinuousClock.now + .seconds(10)
      while m.listLoading || m.extending {
        guard ContinuousClock.now < deadline else { throw Failure("Search timed out") }
        try await Task.sleep(for: .milliseconds(10))
      }
      precondition(m.pageStatus.isEmpty && m.alert == nil)
    }
    var a = Profile(), b = Profile()
    a.address = "a@example.test"
    b.address = "b@example.test"
    b.syncPaused = true
    for p in [a, b] {
      try m.replace(p)
      let _: Bool = try await m.call(m.request("scrollFixture", p), Bool.self)
      try m.composer.save(Draft(subject: "unique draft " + p.address), to: m.draftURL(p, "same"))
    }
    m.prefs.size = 25
    m.choose(a, "Входящие")
    precondition(m.searchScope == .profile)
    m.search("service@example.test")
    try await waitForPage()
    precondition(m.total == 3 && Set(m.searchHits.map(\.folder)) == ["Черновики", "Спам", "Корзина"])
    precondition(m.pageIDs.count == 2 && m.searchHits.allSatisfy { $0.owner == a.id })
    m.checked = m.pageIDs
    m.setSearchScope(.folder)
    try await waitForPage()
    precondition(m.total == 0 && m.query == "service@example.test" && m.checked.isEmpty && m.searchHits.isEmpty)
    m.setSearchScope(.profile)
    m.search("Письмо 100")
    m.setSearchScope(.all)
    try await waitForPage()
    precondition(m.total == 2 && m.searchHits.count == 2 && m.pageIDs.isEmpty)
    let pair = m.searchHits
    guard case .letter(let first) = pair[0].item, case .letter(let second) = pair[1].item else { fatalError() }
    precondition(first.id == second.id && pair[0].id != pair[1].id)
    for owner in [a, b] {
      await m.openSearchHit(pair.first { $0.owner == owner.id }!)
      precondition(m.selected == owner.id && m.opened == first.id && m.thread.first?.Subject == "Письмо 100")
      precondition(m.searchHits.count == 2 && m.query == "Письмо 100")
    }
    print("PASS profile default, folder switch, equal IDs, owner routing and retained query")
    m.search("Предпросмотр")
    try await waitForPage()
    precondition(m.total == 200 && m.searchHits.count == 25)
    let initial = m.searchHits
    m.navigate(to: 2)
    try await waitForPage()
    let secondPage = m.searchHits
    precondition(secondPage.count == 25 && Set((initial + secondPage).map(\.id)).count == 50)
    precondition(initial.last!.stamp >= secondPage.first!.stamp)
    m.navigate(to: 1)
    try await waitForPage()
    m.extendList()
    try await waitForPage()
    precondition(m.searchHits == initial + secondPage)
    print("PASS globally ordered pagination, ties and incremental loading")
    m.search("unique draft")
    try await waitForPage()
    precondition(m.total == 2 && Set(m.searchHits.map(\.id)).count == 2)
    await m.openSearchHit(m.searchHits.first { $0.owner == a.id }!)
    precondition(m.composing && m.draftProfile?.id == a.id && m.draft.subject == "unique draft " + a.address)
    m.composing = false
    m.search("service@example.test")
    try await waitForPage()
    await m.openSearchHit(m.searchHits.first { $0.owner == b.id && $0.folder == "Черновики" }!)
    precondition(m.composing && m.draftProfile?.id == b.id && m.draft.subject == "Служебное письмо")
    m.composing = false
    print("PASS local and remote draft routing across profiles")
    m.chooseUnread(a)
    m.search("pair@example.test")
    m.setSearchScope(.folder)
    try await waitForPage()
    precondition(m.total == 0 && m.unreadOnly)
    m.setSearchScope(.profile)
    try await waitForPage()
    precondition(m.total == 2 && m.rows.count == 2)
    m.search("")
    try await waitForPage()
    precondition(!m.searchesProfile && m.searchHits.isEmpty && m.unreadOnly && m.total == 0)
    print("PASS unread scope, full-profile override and restoration on clear")
  }
}
