import AppKit
import Observation
import SwiftUI

enum Sheet: String, Identifiable {
  case settings, rules, compose, createFolder, mailings
  var id: String { rawValue }
}

@MainActor final class DraftSession: ObservableObject {
  @Published var value = Draft()
  @Published private(set) var saved: Date?
  var didSave: ((URL) -> Void)?
  private var pending: (draft: Draft, url: URL)?
  private var nextCheckpoint: ContinuousClock.Instant?
  private var revision = 0
  private var timer: Task<Void, Never>?
  private let writer = DispatchQueue(label: "ru.kotletter.drafts", qos: .utility)

  func edit(_ draft: Draft, at url: URL, onError: @escaping () -> Void) {
    value = draft
    pending = (draft, url)
    revision += 1
    let current = revision
    let now = ContinuousClock.now
    let checkpoint = nextCheckpoint ?? now.advanced(by: .seconds(3))
    nextCheckpoint = checkpoint
    timer?.cancel()
    timer = Task {
      do { try await Task.sleep(until: min(checkpoint, now.advanced(by: .milliseconds(350))), clock: .continuous) } catch { return }
      guard current == revision else { return }
      nextCheckpoint = nil
      let ok = await withCheckedContinuation { result in
        writer.async {
          do { try Self.write(draft, to: url); result.resume(returning: true) }
          catch { result.resume(returning: false) }
        }
      }
      guard current == revision else { return }
      if ok { pending = nil; saved = Date(); didSave?(url) } else { onError() }
    }
  }

  nonisolated private static func write(_ draft: Draft, to url: URL) throws {
    try PrivateFiles.directory(url.deletingLastPathComponent())
    try PrivateFiles.write(JSONEncoder().encode(draft), to: url)
  }
  func save(_ draft: Draft, to url: URL) throws {
    timer?.cancel()
    revision += 1
    nextCheckpoint = nil
    try writer.sync { try Self.write(draft, to: url) }
    pending = nil
    saved = Date()
    didSave?(url)
  }
  func finish() throws {
    if let pending { try save(pending.draft, to: pending.url) }
    saved = nil
  }

  func transfer(_ next: Draft, from source: URL, to destination: URL) throws {
    // Drain both the debounce timer and the serial writer before changing ownership.
    try finish()
    let files = FileManager.default
    guard !files.fileExists(atPath: destination.path) else {
      throw Failure(L("anotherDraftInTheSelectedProfile"))
    }
    if files.fileExists(atPath: source.path) {
      guard try JSONDecoder().decode(Draft.self, from: Data(contentsOf: source)) == value else {
        throw Failure(L("theDraftHasChangedReopenIt"))
      }
      try writer.sync { try Self.write(next, to: destination) }
      do { try files.removeItem(at: source) }
      catch {
        try files.removeItem(at: destination)
        throw error
      }
      saved = Date()
      didSave?(destination)
    }
    value = next
  }
}

private struct FolderCounts: Decodable {
  let mirrored: [String]?
  let unread: [String: Int]
  let drafts: Int
  let labels: [String: LabelInfo]
}
private struct MailViewResult: Decodable {
  let page: MailPage
  let counts: FolderCounts
}

private struct FolderState: Decodable {
  let folders: [Folder]
  let offlinePaths: [String]
  let importing: Bool
  let cleanup: Bool
}

@MainActor @Observable final class ProfileStatuses {
  private var values: [UUID: String] = [:]
  var importing = Set<UUID>()
  private var manual = Set<UUID>()
  private var results: [UUID: (token: UUID, text: String)] = [:]

  subscript(_ id: UUID) -> String? {
    get { values[id] }
    set { if values[id] != newValue { values[id] = newValue } }
  }
  func showManualSync(_ id: UUID) {
    results[id] = nil
    manual.insert(id)
  }
  func hideManualSync(_ id: UUID) {
    manual.remove(id)
    results[id] = nil
  }
  func finishSync(_ id: UUID) {
    guard manual.remove(id) != nil, let text = values[id] else { return }
    // Keep this result stable even if the timer starts a silent check immediately.
    let token = UUID()
    results[id] = (token, text)
    Task { [weak self] in
      try? await Task.sleep(for: .seconds(3))
      if self?.results[id]?.token == token { self?.results[id] = nil }
    }
  }
  func sidebarText(_ id: UUID) -> String? {
    if manual.contains(id) || importing.contains(id) { return values[id] }
    return results[id]?.text
  }
  func remove(_ id: UUID) {
    values[id] = nil
    hideManualSync(id)
    importing.remove(id)
  }
}

// Only the "Черновики" row reads these values. The first autosave must
// update that row without publishing a change to the entire mail window.
@MainActor @Observable private final class DraftCounts {
  var remote: [UUID: Int] = [:]
  var localFiles: [UUID: Set<String>] = [:]
  func total(_ id: UUID) -> Int { (remote[id] ?? 0) + (localFiles[id]?.count ?? 0) }
}

// Only the reader observes changes as more contact history becomes visible.
@MainActor @Observable final class RelatedMail {
  fileprivate(set) var items: [Letter] = []
  fileprivate(set) var total = 0
  fileprivate(set) var failed = false
  fileprivate var worker: SyncWorker?
  var loading: Bool { worker != nil }

  fileprivate func reset() {
    worker?.stop()
    worker = nil
    items = []
    total = 0
    failed = false
  }
}

@MainActor final class MailModel: ObservableObject {
  @Published var prefs = Preferences()
  @Published var paths: Locations
  @Published private(set) var needsAttachmentApproval = false
  @Published var attachmentApproval: AttachmentApproval?
  private let readCredentials: ((Profile) throws -> Credentials)?
  private let updateCredentials: (UUID, Credentials) throws -> Void
  private let removeCredentials: (UUID) throws -> Void
  private let confirmServers: @MainActor (Profile) -> Bool
  private let senderLogos: SenderLogos
  private var declinedServers = Set<UUID>()
  private var migratedKeys = Set<UUID>()
  private var rotatingKeys = Set<UUID>()
  private let insertCredentials: (UUID, Credentials) throws -> Void
  @Published var selected: UUID? {
    willSet { if selected != newValue { finishDraftEdits() } }
    didSet { if selected != oldValue { visibleMail.stop(); visibleOffset = 0 } }
  }
  @Published var folder = "Входящие" {
    didSet { if oldValue != folder { visibleMail.stop(); visibleOffset = 0 } }
  }
  @Published var tag = ""
  @Published private(set) var unreadOnly = false
  @Published private(set) var searchScope: MailSearchScope = .profile
  @Published private(set) var searchHits: [MailSearchHit] = []
  @Published private(set) var searchWarning = ""
  var searchesProfile: Bool { !query.isEmpty && searchScope != .folder }
  var searchesAll: Bool { searchesProfile && searchScope == .all }
  var inDrafts: Bool { !searchesProfile && folder == "Черновики" && tag.isEmpty && !unreadOnly }
  var groupList: Bool { !searchesProfile && prefs.grouped && !unreadOnly && !inDrafts }
  @Published var importantOnly = false
  @Published var query = "" { didSet { if oldValue != query { updateVisibleMail() } } }
  @Published var page = 1
  @Published private var offlinePaths: [UUID: [String]] = [:]
  @Published var remote: [UUID: [Folder]] = [:]
  var tags: [String] { labelCounts.keys.sorted() }
  @Published private(set) var rows: [Letter] = [] {
    didSet {
      pageIDs = Set(rows.lazy.flatMap(\.memberIDs))
      updateVisibleMail()
    }
  }
  private(set) var pageIDs = Set<Int64>()
  @Published var thread: [Letter] = [] {
    didSet {
      // Build once per change, not once for every quote in every redraw.
      parentIndices.removeAll(keepingCapacity: !thread.isEmpty)
      for (index, item) in thread.enumerated() where !item.MessageID.isEmpty {
        parentIndices[item.MessageID] = index
      }
    }
  }
  private var parentIndices: [String: Int] = [:]
  func originalMessage(_ reference: String, excluding id: Int64) -> Letter? {
    guard let index = parentIndices[reference], thread[index].id != id else { return nil }
    return thread[index]
  }
  @Published var sentNotice: UUID?
  var sentNoticeText = L("messageSentSuccessfully")
  @Published var pendingSent: [UUID: [PendingSent]] = [:]
  var pendingSentRevision: [UUID: Int] = [:]
  @Published var memberToReveal: Int64?
  @Published var total = 0
  @Published var mailCount = 0
  @Published var remaining = 0
  @Published var listLoading = false { didSet { if oldValue != listLoading { updateVisibleMail() } } }
  @Published var pageStatus = ""
  @Published private(set) var profileLabels: [UUID: [String: LabelInfo]] = [:]
  var labelCounts: [String: LabelInfo] { selected.flatMap { profileLabels[$0] } ?? [:] }
  @Published var drafts: [LocalDraft] = []
  @Published private(set) var mirroredDrafts: [UUID: Set<String>] = [:]
  @Published private(set) var draftIssues: [UUID: String] = [:]
  private var draftUploads: [UUID: Task<Void, Never>] = [:]
  private var draftRange: Range<Int>?
  @Published private(set) var pageCount = 1
  @Published private(set) var extending = false
  @Published private(set) var listRevision = 0
  @Published private(set) var scrollTarget: Int64?
  private var pendingReveal: Int64?
  var lastPage: Int { page + pageCount - 1 }
  private var pageWindow = 0
  private var navigation = 0
  private let draftCounts = DraftCounts()
  func sidebarCount(_ id: UUID, _ path: String) -> Int {
    path == "Черновики" ? draftCounts.total(id) : unreadCounts[id]?[path] ?? 0
  }
  func unreadCount(_ id: UUID) -> Int {
    unreadCounts[id]?.values.reduce(0, +) ?? 0
  }
  @Published var opened: Int64? {
    didSet {
      guard oldValue != opened else { return }
      if (oldValue == nil) != (opened == nil) { diagnostics.activityChanged() }
      updateVisibleMail()
      related.reset()
      if !thread.isEmpty && !thread.contains(where: { $0.id == opened }) { thread = [] }
    }
  }
  private var searchWorker: SyncWorker?
  @Published var checked = Set<Int64>()
  @Published var checkedDrafts = Set<String>()
  @Published var unreadCounts: [UUID: [String: Int]] = [:]
  @Published var dragItem: MailDrag?
  var dragSession = UUID()
  @Published var moveSelection: MoveSelection?
  @Published var folderParent: String?
  @Published var purgeSelection: PurgeSelection?
  @Published private(set) var purgeProgress: [UUID: PurgeProgress] = [:]
  var purging: Dictionary<UUID, PurgeProgress>.Keys { purgeProgress.keys }
  @Published private(set) var lastPurge: (profile: UUID, selection: UUID, result: PurgeProgress)?
  @Published var readFolder: String?
  let related = RelatedMail()
  @Published var composing = false {
    didSet {
      if oldValue != composing { diagnostics.activityChanged(); updateVisibleMail() }
      guard oldValue && !composing else { return }
      senderID = nil
      do {
        try composer.finish()
        composer.value = Draft()
      } catch { alert = L("couldNotSaveTheDraft") }
    }
  }
  @Published var rulesFolder: String?
  @Published private(set) var busy: Set<UUID> = [] {
    didSet { if let selected, busy.contains(selected) != oldValue.contains(selected) { updateVisibleMail() } }
  }
  private var folderWaiters: [UUID: [CheckedContinuation<Void, Never>]] = [:]
  @Published private(set) var syncWorkers: [UUID: SyncWorker] = [:] {
    didSet { if oldValue.isEmpty != syncWorkers.isEmpty { diagnostics.activityChanged() } }
  }
  private var syncCheckpoints: [UUID: (expires: ContinuousClock.Instant, folders: [String: MailboxCheckpoint])] = [:]
  let statuses = ProfileStatuses()
  @Published var alert: String?
  @Published var sheet: Sheet? {
    didSet { if oldValue != sheet { diagnostics.activityChanged(); updateVisibleMail() } }
  }
  @Published var settingsTab = 0
  @Published var settingsFolderProfile: UUID?
  let composer = DraftSession()
  let mailings = MailingCenter()
  var draft: Draft {
    get { composer.value }
    set { composer.value = newValue }
  }
  func finishDraftEdits() {
    do { try composer.finish() } catch { alert = L("couldNotSaveTheDraft") }
  }
  @Published var draftKey = "new" { willSet { finishDraftEdits(); senderID = nil } }
  @Published private var senderID: UUID?
  // The list keeps its own profile. A standalone draft can belong to a different one.
  var draftProfile: Profile? {
    guard let senderID else { return profile }
    return prefs.profiles.first { $0.id == senderID }
  }
  var canChooseSender: Bool {
    // Bulk forwards also carry the original attachment name map, even without a single source ID.
    composing && !draftKey.hasPrefix("server-") && draft.mailing == nil && draft.parent.isEmpty && Int64(draftKey) == nil
      && draft.forwardSource == nil && draft.filenames == nil
  }
  @Published var sendingDrafts: Set<URL> = []
  private var profileCalls: [UUID: Int] = [:]
  private(set) var inFlight = 0
  private var generation = 0, readerGeneration = 0
  private var timer: Timer?
  let inboxNotifications = InboxNotifications()
  let diagnostics = LocalDiagnostics()
  let releases = ReleaseChecker()
  var updateAfterSettings: (@MainActor () -> Void)?
  @Published var failedUpdate: StableVersion?
  private var pendingInbox = Set<UUID>()
  private var checkingInboxOnly = Set<UUID>()
  private var sleeping = false
  private var deferredSync: [UUID: SyncTrace.Source] = [:]
  private var flagWrites: Set<UUID> = [] {
    didSet { if let selected, flagWrites.contains(selected) != oldValue.contains(selected) { updateVisibleMail() } }
  }
  private var flagsChanged: Set<UUID> = []
  @Published private(set) var storageReady = false
  @Published private(set) var loadingInitialList = false
  @Published private(set) var startupIssue: StorageIssue?
  private var checkingStorage = false
  var profile: Profile? { prefs.profiles.first { $0.id == selected } }
  var localFolders: [String] { localFolders(selected) }
  func localFolders(_ id: UUID?) -> [String] {
    let custom = id.flatMap { remote[$0] }?.filter { $0.Selected && $0.Selectable }.map(\.Local) ?? []
    let profile = prefs.profiles.first { $0.id == id }
    return systemFolders + Set(custom + (id.flatMap { offlinePaths[$0] } ?? []) + (profile?.localFolderIDs ?? []))
      .subtracting(profile?.removedFolders ?? []).subtracting(systemFolders).sorted()
  }
  init(
    paths: Locations = .current,
    deferStorage: Bool = false,
    senderLogos: SenderLogos = .shared,
    readCredentials: ((Profile) throws -> Credentials)? = nil,
    insertCredentials: @escaping (UUID, Credentials) throws -> Void = Vault.insert,
    updateCredentials: @escaping (UUID, Credentials) throws -> Void = Vault.update,
    removeCredentials: @escaping (UUID) throws -> Void = Vault.remove,
    confirmServers: @escaping @MainActor (Profile) -> Bool = { MailServers.confirm($0) }
  ) {
    self.paths = paths
    self.senderLogos = senderLogos
    self.readCredentials = readCredentials
    self.insertCredentials = insertCredentials
    self.updateCredentials = updateCredentials
    self.removeCredentials = removeCredentials
    self.confirmServers = confirmServers
    composer.didSave = { [weak self] url in
      guard let self, let id = UUID(uuidString: url.deletingLastPathComponent().lastPathComponent) else { return }
      if self.draftCounts.localFiles[id]?.contains(url.lastPathComponent) != true {
        self.draftCounts.localFiles[id, default: []].insert(url.lastPathComponent)
        if url.lastPathComponent.hasPrefix("draft-server-"),
           let row = Int64(url.deletingPathExtension().lastPathComponent.dropFirst("draft-server-".count)) {
          self.draftCounts.remote[id] = max(0, (self.draftCounts.remote[id] ?? 0) - 1)
          if self.selected == id && self.inDrafts && self.checked.remove(row) != nil {
            self.checkedDrafts.insert("server-\(row)")
          }
        }
        if self.composing && self.selected == id && self.inDrafts { Task { await self.refresh() } }
      }
      if self.draft.mailing == nil { self.scheduleDraftSync(id) }
    }
    // Test hosts build isolated profiles before calling start(). The desktop
    // app leaves the model empty until the preflight has finished.
    if !deferStorage {
      do { loadPreferences(try paths.read()) }
      catch { alert = L("couldNotOpenMailStorageCheck") }
    }
  }
  private func loadPreferences(_ value: Preferences) {
    // Learn the active store before it can go offline. A legacy removal needs
    // the user's approval before we can associate it with the mounted volume.
    if (try? paths.boundAttachmentStoreID()) == nil {
      if value.pendingRemovals?.isEmpty != false, let store = paths.managedAttachmentStore(bound: nil) {
        do { try paths.rememberAttachmentStore(store.id) }
        catch { alert = L("connectOriginalAttachmentStore") }
      } else if !value.profiles.isEmpty || value.pendingRemovals?.isEmpty != false || !paths.localAttachments {
        needsAttachmentApproval = true
        if let id = try? paths.currentAttachmentStoreID() {
          attachmentApproval = AttachmentApproval(id: id, path: paths.attachments.path)
        } else { alert = L("connectOriginalAttachmentStore") }
      }
    }
    prefs = value
    selected = prefs.profiles.first?.id
    for p in prefs.profiles { refreshDraftFiles(p) }
    storageReady = true
    schedule()
  }
  func requestAttachmentApproval() throws {
    guard needsAttachmentApproval else { return }
    attachmentApproval = AttachmentApproval(id: try paths.currentAttachmentStoreID(), path: paths.attachments.path)
  }

  func confirmAttachmentStore(_ proposal: AttachmentApproval) throws {
    guard storageReady, needsAttachmentApproval, proposal.path == paths.attachments.path
    else { throw AttachmentStoreUnavailable() }
    let folder = try AttachmentStore(paths.attachments)
    guard folder.id == proposal.id else { throw AttachmentStoreUnavailable() }
    for profile in prefs.profiles { try folder.protect(profile: profile.id) }
    try paths.rememberAttachmentStore(proposal.id)
    needsAttachmentApproval = false
    attachmentApproval = nil
    if alert == L("connectOriginalAttachmentStore") { alert = nil }
  }

  func refreshDraftFiles(_ p: Profile) {
    let dir = draftURL(p, "new").deletingLastPathComponent()
    let names = (try? FileManager.default.contentsOfDirectory(atPath: dir.path)) ?? []
    let files = Set(names.filter { $0.hasPrefix("draft-") && $0.hasSuffix(".json") })
    if draftCounts.localFiles[p.id] != files { draftCounts.localFiles[p.id] = files }
  }
  func start(restoring backup: URL? = nil) async {
    if !storageReady {
      guard !checkingStorage else { return }
      checkingStorage = true
      defer { checkingStorage = false }
      startupIssue = nil
      let locations = paths
      do {
        let loaded = try await Task.detached(priority: .userInitiated) {
          try locations.startupPreferences(restoring: backup)
        }.value
        // Keep the empty-folder view hidden until the first local page is known.
        loadingInitialList = !loaded.profiles.isEmpty
        loadPreferences(loaded)
      } catch {
        startupIssue = error as? StorageIssue ?? StorageIssue(message: L("couldNotCheckMailStorage"))
        return
      }
    }
    if prefs.hasRetryableCleanup {
      do { try retryRemovals() } catch { alert = error.localizedDescription }
    }
    // Display the selected profile before doing local work for other accounts.
    await refresh()
    if loadingInitialList { loadingInitialList = false }
    for p in prefs.profiles {
      await loadFolders(p)
      await reloadPendingSent(p)
      await mailings.reload(p, in: self)
      if p.id != selected { await refreshUnread(p) }
    }
    for p in prefs.profiles where p.configured { sync(p, source: .startup) }
  }
  func save(_ value: Preferences) throws {
    guard storageReady else { throw Failure(L("mailStorageIsNotWritable")) }
    try paths.save(value, previous: prefs)
    if prefs.allowLogoRequests && !value.allowLogoRequests {
      Task { [senderLogos] in await senderLogos.cancelDownloads() }
    }
    prefs = value
  }
  func schedule() {
    timer?.invalidate()
    timer = Timer.scheduledTimer(withTimeInterval: TimeInterval(prefs.checkInterval.rawValue), repeats: true) {
      [weak self] _ in
      Task { @MainActor in
        guard let self else { return }
        self.pollMail()
      }
    }
    timer?.tolerance = 1
  }
  #if UI_TEST_HOST
  // Tests that drive pollMail() explicitly must not also poll on wall-clock time.
  func disableAutomaticPollingForTests() {
    timer?.invalidate()
    timer = nil
  }
  #endif
  func pollMail(now: ContinuousClock.Instant = .now) {
    guard !sleeping else { return }
    for p in prefs.profiles where p.configured && p.syncPaused != true && !declinedServers.contains(p.id) {
      let action = inboxNotifications.poll(p.id, now: now, full: prefs.checkInterval.rawValue >= 300) {
        [weak self, id = p.id] in
        guard let self, self.prefs.instantMail,
          let current = self.prefs.profiles.first(where: { $0.id == id }), current.configured else { return }
        self.sync(current, scheduled: true, inboxOnly: true, source: .idleFallback)
      }
      switch action {
      case .full: sync(p, scheduled: true, source: .timer)
      case .inbox: sync(p, scheduled: true, inboxOnly: true, source: .idleFallback)
      case .deferred: diagnostics.report(SyncTrace(p, source: .timer), .idlePollDeferred)
      case .skip: break
      }
    }
  }
  private let visibleMail = VisibleMail()
  private(set) var mailWindowOpen = false
  private var visibleOffset = 0

  func setMailWindowOpen(_ open: Bool) {
    guard open != mailWindowOpen else { return }
    mailWindowOpen = open
    updateVisibleMail()
  }

  func visibleStart(_ index: Int) {
    let offset = max(0, index / 32 * 32)
    guard offset != visibleOffset else { return }
    visibleOffset = offset
    updateVisibleMail()
  }

  private func updateVisibleMail() {
    guard mailWindowOpen, !sleeping, prefs.instantMail, !composing, sheet == nil,
      !searchesProfile, !listLoading, let p = profile, p.configured, p.syncPaused != true,
      p.needsSignIn != true, p.awaitingRecoveryResume != true, p.pendingFolderRemoval == nil,
      !statuses.importing.contains(p.id), !busy.contains(p.id), !flagWrites.contains(p.id),
      var request = inboxNotifications.visibleRequest(p.id, endpoint: p.imap)
    else { visibleMail.stop(); return }
    let selection = VisiblePage(profile: p.id, folder: folder, rows: rows, offset: visibleOffset, opened: opened)
    request.profile = p.id.uuidString
    request.root = paths.root.path
    request.folder = folder
    request.ids = selection.ids
    visibleMail.follow(selection, request: request, model: self)
  }

  func refreshVisibleFlags(_ id: UUID) async {
    guard selected == id, let p = profile, !busy.contains(id) else { return }
    await refreshOpenFlags(p)
    if selected == id && !busy.contains(id) { await refresh() }
  }

  private func refreshOpenFlags(_ p: Profile) async {
    guard selected == p.id, !searchesProfile, !composing else { return }
    // readMessage does not mark a message read. Keep the current HTML,
    // attachments, scroll position and partially expanded conversation.
    if let source = opened, let updated = try? await localMessage(source, in: p),
      selected == p.id, opened == source, !flagWrites.contains(p.id),
      let i = thread.firstIndex(where: { $0.id == source }) {
      if thread[i].Seen != updated.Seen { thread[i].Seen = updated.Seen }
      if thread[i].Flagged != updated.Flagged { thread[i].Flagged = updated.Flagged }
    }
  }

  func suspendNotifications() {
    visibleMail.stop()
    sleeping = true
    pendingInbox.removeAll()
    inboxNotifications.stopAll()
  }
  func resumeNotifications(source: SyncTrace.Source = .wake) {
    sleeping = false
    for p in prefs.profiles where p.configured && p.syncPaused != true && !declinedServers.contains(p.id) {
      requestSync(p, source: source)
    }
  }
  func notificationPreferenceChanged() {
    visibleMail.stop()
    pendingInbox.removeAll()
    inboxNotifications.stopAll()
    if prefs.instantMail && !sleeping { resumeNotifications(source: .edit) }
  }
  private func stopNotifications(_ id: UUID) {
    if visibleMail.page?.profile == id { visibleMail.stop() }
    pendingInbox.remove(id)
    inboxNotifications.stop(id)
  }
  private func inboxChanged(_ id: UUID) {
    diagnostics.arrivals += 1
    guard pendingInbox.insert(id).inserted, !busy.contains(id) else { return }
    // Collect a burst of EXISTS into one fetch. A full check consumes the
    // signal too. If a folder operation wins, its completion drains the queue.
    Task { [weak self] in
      try? await Task.sleep(for: .milliseconds(150))
      guard let self, self.pendingInbox.contains(id),
        let p = self.prefs.profiles.first(where: { $0.id == id })
      else { return }
      self.sync(p, scheduled: true, inboxOnly: true, source: .inboxChange)
    }
  }
  func moveProfile(_ source: UUID, to target: UUID) throws {
    var next = prefs
    guard let from = next.profiles.firstIndex(where: { $0.id == source }),
          let to = next.profiles.firstIndex(where: { $0.id == target }), from != to else { return }
    let moving = next.profiles.remove(at: from)
    next.profiles.insert(moving, at: to)
    try save(next)
  }

  func replace(_ p: Profile, rotating: Bool = false) throws {
    var value = prefs
    // Switch the active key and the retry record in the same preferences write.
    if rotating { value.forgetRetiredCredential(p.key) }
    if let i = value.profiles.firstIndex(where: { $0.id == p.id }) {
      if rotating && value.profiles[i].needsSignIn != true { value.retireCredential(value.profiles[i].key) }
      var replacement = p
      if !rotating {
        // A pending folder edit can predate learning an existing mailbox's login.
        replacement.mailboxDigest = value.profiles[i].mailboxDigest ?? p.mailboxDigest
      }
      value.profiles[i] = replacement
    } else {
      value.profiles.append(p)
    }
    try save(value)
  }
  func storeProfile(_ p: Profile, credentials: Credentials, mapping: [Folder]?,
                    retention: [String: FolderCacheChoice] = [:], replacingMissing: Bool = false) async throws {
    if syncWorkers[p.id] != nil && statuses.importing.contains(p.id) {
      throw Failure(L("stopTheInitialDownloadAndTry"))
    }
    await acquireFolderEdit(p.id)
    defer { finishProfileOperation(p.id) }
    try Task.checkCancellation()
    let old = prefs.profiles.first { $0.id == p.id }
    if let old, old.key != p.key { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
    let credentials = try credentials.forSave(p)
    var previous: Credentials?
    do {
      previous = try old.map { try self.credentials(for: $0) }
      // An entry may have reappeared while the password form was open.
      if replacingMissing { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
    } catch is Vault.MissingItem where replacingMissing {
      guard let old, old.address == p.address, old.imap == p.imap, old.smtp == p.smtp,
            old.provider == p.provider, !credentials.imap.login.isEmpty, !credentials.smtp.login.isEmpty,
            credentials.grant != nil || (!credentials.imap.password.isEmpty && !credentials.smtp.password.isEmpty)
      else { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
      guard old.acceptsReplacement(login: credentials.imap.login) else {
        throw Failure(L("addASeparateProfileToUse"))
      }
      previous = nil
    }
    if let old, old.configured, let previous, old.imap.host.lowercased() != p.imap.host.lowercased()
      || previous.imap.login != credentials.imap.login {
      throw Failure(L("addASeparateProfileToUse"))
    }
    guard p.configured || mapping != nil else { throw Failure(L("checkTheConnectionAndChooseFolders")) }
    var update = old ?? p
    update.address = p.address
    update.name = p.name
    update.signature = p.signature
    update.provider = p.provider
    update.imap = p.imap
    update.smtp = p.smtp
    update.mailboxDigest = p.digest(for: credentials.imap.login)
    update.needsSignIn = nil
    update.mirrorFolderOperations = p.mirrorFolderOperations
    let rotate = previous != credentials
    var reserved = Set<UUID>()
    defer { rotatingKeys.subtract(reserved) }
    if rotate {
      update.key = UUID()
      // Record the intended insert first. A crash before activation leaves a
      // retryable, inactive key. Keep both keys available during folder edits.
      reserved.insert(update.key)
      if let old { reserved.insert(old.key) }
      rotatingKeys.formUnion(reserved)
      var staged = prefs
      staged.retireCredential(update.key)
      try save(staged)
    }
    var confirmed = false
    var prior: [Folder] = []
    let alreadyConfigured = old?.configured == true
    var wrotePreferences = false
    do {
      if rotate { try insertCredentials(update.key, credentials) }
      // Finish the fallible preferences write before committing any local deletion.
      if alreadyConfigured {
        try replace(update, rotating: rotate)
        wrotePreferences = true
      }
      if let mapping {
        prior = try await call(request("folders", update), [Folder].self)
        if mapping != prior || !update.configured || !retention.isEmpty {
          let selected = Set(prior.filter { $0.Selected }.map(\.Remote))
          var r = request("confirm", update)
          r.initial = !update.configured || mapping.contains { $0.Selected && !selected.contains($0.Remote) }
          r.folders = mapping
          if alreadyConfigured {
            r.keepFolders = retention.filter { $0.value == .keep }.map(\.key)
            r.discardFolders = retention.filter { $0.value == .discard }.map(\.key)
          }
          let _: Bool = try await call(r, Bool.self)
          confirmed = true
        }
        update.configured = true
      }
      if !alreadyConfigured { try replace(update, rotating: rotate) }
    } catch {
      if wrotePreferences, let old { try replace(old, rotating: rotate) }
      if confirmed {
        var rollback = request("confirm", update)
        rollback.folders = prior
        let _: Bool? = try? await call(rollback, Bool.self)
      }
      if rotate { cleanupAfterRotation(update.key) }
      throw error
    }
    declinedServers.remove(p.id)
    syncCheckpoints[p.id] = nil
    let restart = confirmed || rotate || old?.imap != update.imap
    if restart { stopNotifications(p.id) }
    if let old, rotate, old.needsSignIn != true { cleanupAfterRotation(old.key) }
    if let mapping { remote[p.id] = mapping }
    if confirmed {
      await loadFolders(update)
      await refreshUnread(update)
    }
    choose(update, "Входящие")
    if restart && update.syncPaused != true { deferredSync[update.id] = .edit }
  }
  // Only an explicit settings action may inspect a retained record. Rebuild
  // the account from the bound entry, never from an inferred email address.
  func restoreRetained(_ ref: RetainedCredential) async throws {
    guard let original = prefs.retainedCredentials?.first(where: { $0.id == ref.id && $0.key == ref.key }) else {
      throw Failure(L("profileSettingsHaveChangedReopenThem"))
    }
    var profile = Profile()
    profile.id = ref.id
    profile.key = ref.key
    let saved = try credentials(for: profile)
    guard let servers = saved.servers, servers.profile == ref.id,
          let address = saved.recoveryAddress, !address.isEmpty, !saved.imap.login.isEmpty
    else { throw Failure(L("cannotRecoverProfileIdentity")) }
    profile.address = address
    profile.provider = saved.recoveryProvider
    profile.imap = servers.imap
    profile.smtp = servers.smtp
    profile.mailboxDigest = profile.digest(for: saved.imap.login)
    guard original.mailboxDigest == nil || original.mailboxDigest == profile.mailboxDigest else {
      throw Failure(L("cannotRecoverProfileIdentity"))
    }
    profile.configured = true
    profile.syncPaused = true
    profile.awaitingRecoveryResume = true
    let locations = paths, candidate = profile
    _ = try await Task.detached(priority: .userInitiated) {
      try locations.checkDatabases([candidate])
    }.value
    guard paths.root == locations.root, prefs.retainedCredentials?.contains(where: {
      $0.id == original.id && $0.key == original.key && $0.mailboxDigest == original.mailboxDigest
    }) == true else { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
    var next = prefs
    next.retainedCredentials?.removeAll { $0.id == ref.id }
    next.profiles.append(profile)
    try save(next)
    refreshDraftFiles(profile)
    await loadFolders(profile)
    choose(profile, "Входящие")
  }

  func removeRetainedCredential(_ ref: RetainedCredential) throws {
    var next = prefs
    guard let i = next.retainedCredentials?.firstIndex(where: { $0.id == ref.id && $0.key == ref.key }) else {
      throw Failure(L("profileSettingsHaveChangedReopenThem"))
    }
    next.retainedCredentials?.remove(at: i)
    next.retireCredential(ref.key)
    try save(next)
    try finishCredentialRemoval(ref.key)
  }

  func delete(_ p: Profile) throws {
    guard !composing || senderID != p.id else { throw Failure(L("closeTheMessageFromThisProfile")) }
    guard !mailings.isActive(p.id) else { throw Failure(L("pauseThisProfileSMailingFirst")) }
    guard !busy.contains(p.id), profileCalls[p.id, default: 0] == 0, !flagWrites.contains(p.id) else {
      throw Failure(L("waitForMailOperationsToFinish"))
    }
    var value = prefs
    guard value.profiles.contains(where: { $0.id == p.id && $0.key == p.key }),
          !value.profiles.contains(where: { $0.id != p.id && $0.key == p.key })
    else { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
    guard !needsAttachmentApproval, let storeID = try paths.boundAttachmentStoreID() else {
      throw AttachmentStoreUnavailable()
    }
    value.profiles.removeAll { $0.id == p.id }
    // Commit the deletion intent and removal from the active set together.
    let job = ProfileRemoval(id: p.id, key: p.key, attachmentStoreID: storeID, storeVerified: true)
    value.pendingRemovals = (value.pendingRemovals ?? []) + [job]
    try save(value)
    statuses.remove(p.id)
    mailings.forget(p.id)
    pendingSent[p.id] = nil
    pendingSentRevision[p.id] = nil
    stopNotifications(p.id)
    syncCheckpoints[p.id] = nil
    remote[p.id] = nil
    offlinePaths[p.id] = nil
    unreadGeneration[p.id] = nil
    draftCounts.remote.removeValue(forKey: p.id)
    draftCounts.localFiles.removeValue(forKey: p.id)
    unreadCounts.removeValue(forKey: p.id)
    profileLabels.removeValue(forKey: p.id)
    updateDockBadge()
    if selected == p.id {
      selected = value.profiles.first?.id
      if unreadOnly { unreadOnly = false; folder = "Входящие" }
      resetSelection()
    } else if searchesAll { resetList() }
    declinedServers.remove(p.id)
    try retryRemovals()
  }

  private func cleanupAfterRotation(_ key: UUID) {
    // A failure here does not undo an already committed profile change.
    do { try finishCredentialRemoval(key) }
    catch { alert = L("cleanupIncomplete") }
  }

  private func finishCredentialRemoval(_ key: UUID) throws {
    guard prefs.pendingCredentialRemovals?.contains(key) == true,
          prefs.retainedCredentials?.contains(where: { $0.key == key }) != true,
          !prefs.profiles.contains(where: { $0.key == key })
    else { throw Failure(L("cleanupIncomplete")) }
    try removeCredentials(key)
    var next = prefs
    next.forgetRetiredCredential(key)
    try save(next)
  }

  func retryRemovals() throws {
    // Reject the whole batch before touching Keychain or files if its state
    // cannot be persisted safely, even after partial progress.
    guard !prefs.cleanupConflictsWithProfiles else { throw Failure(L("cleanupIncomplete")) }
    var failed = false
    for key in prefs.pendingCredentialRemovals ?? [] where !rotatingKeys.contains(key) {
      do { try finishCredentialRemoval(key) } catch { failed = true }
    }
    var storageError: AttachmentStoreUnavailable?
    for job in prefs.pendingRemovals ?? [] where !job.needsApproval {
      do { try finishRemoval(job) }
      catch let problem as AttachmentStoreUnavailable { storageError = problem }
      catch { failed = true }
    }
    if let storageError { throw storageError }
    if failed { throw Failure(L("cleanupIncomplete")) }
    if alert == L("connectOriginalAttachmentStore") || alert == L("cleanupIncomplete") { alert = nil }
  }

  func confirmRecoveredRemoval(_ job: ProfileRemoval, approving storeID: Data? = nil) throws {
    // The dialog may outlive a change of storage or a repair of the index.
    let expected = try CredentialIndex(prefs)
    guard storageReady, job.needsApproval,
          let i = prefs.pendingRemovals?.firstIndex(of: job),
          try CredentialIndex(paths.read()) == expected, try paths.credentialIndex() == expected
    else { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
    var approved = job
    if let expectedID = job.verifiedStoreID {
      guard try paths.currentAttachmentStoreID() == expectedID else { throw AttachmentStoreUnavailable() }
    } else {
      // Pin the store shown by the dialog, even if a subsequent Keychain
      // operation fails. Never adopt a different disk on a later retry.
      guard let storeID, try paths.currentAttachmentStoreID() == storeID else {
        throw AttachmentStoreUnavailable()
      }
      try paths.rememberAttachmentStore(storeID)
      needsAttachmentApproval = false
      attachmentApproval = nil
      approved.attachmentStoreID = storeID
      approved.storeVerified = true
      approved.requiresConfirmation = nil
      var next = prefs
      next.pendingRemovals?[i] = approved
      try save(next)
    }
    try finishRemoval(approved)
  }

  private func finishRemoval(_ p: ProfileRemoval) throws {
    guard let expected = p.verifiedStoreID, try paths.boundAttachmentStoreID() == expected
    else { throw AttachmentStoreUnavailable() }
    // Vault.remove treats a missing item as success. A crash at any boundary is retryable.
    try removeCredentials(p.key)
    try paths.removeAttachments(p.id, expected: expected)
    let base = paths.root.appendingPathComponent("mail")
    let files =
      [paths.settings.appendingPathComponent(p.id.uuidString)]
      + [".sqlite", ".sqlite-wal", ".sqlite-shm", ".sqlite-journal", ".lock", ".gmail-check"].map {
        base.appendingPathComponent(p.id.uuidString + $0)
      }
    for f in files {
      do { try FileManager.default.removeItem(at: f) }
      catch let error as CocoaError where error.code == .fileNoSuchFile { continue }
    }
    // Keep the ID for as long as an earlier snapshot can refer to this mailbox.
    var next = prefs
    next.pendingRemovals?.removeAll { $0 == p }
    if next.pendingRemovals?.isEmpty == true { next.pendingRemovals = nil }
    next.removedProfileIDs = (next.removedProfileIDs ?? []).union([p.id])
    try save(next)
  }
  func request(_ action: String, _ p: Profile) -> Request {
    var r = Request(action: action)
    r.root = paths.root.path
    r.attachments = paths.attachments.path
    r.profile = p.id.uuidString
    // Local list and flag requests also need to know whether Gmail labels
    // can expose the same message through multiple IMAP mailboxes.
    r.endpoint = p.imap
    r.localOnly = p.localFolderIDs ?? []
    r.rules = p.rules
    r.blocked = p.blocked
    r.size = prefs.size
    return r
  }
  func credentials(for profile: Profile) throws -> Credentials {
    guard profile.needsSignIn != true else { throw Vault.MissingItem() }
    if let readCredentials { return try readCredentials(profile) }
    return try Vault.load(profile.key)
  }

  func credentialsForEditing(_ profile: Profile) throws -> (value: Credentials, missing: Bool) {
    do {
      let saved = try credentials(for: profile)
      return (try verified(saved, for: profile, interactive: true).editing(profile), false)
    } catch is Vault.MissingItem {
      // Do not turn a locked Keychain, an IPC failure or invalid data into a
      // blank password form. Only a confirmed missing item permits re-entry.
      if (profile.provider ?? .custom) == .custom, profile.mailboxDigest == nil {
        throw Failure(L("cannotRecoverProfileIdentity"))
      }
      var blank = Credentials()
      var proposed = profile
      profile.provider?.apply(to: &proposed, credentials: &blank)
      return (blank.editing(profile), true)
    }
  }

  // Manual editing can reopen a declined prompt. Background checks cannot.
  func verified(_ value: Credentials, for p: Profile, interactive: Bool = false) throws -> Credentials {
    if let servers = value.servers, servers.profile != p.id { throw Failure(L("verifyServerOffline")) }
    guard value.grant == nil, value.servers == nil else {
      try rememberMailbox(value, for: p)
      return value
    }
    guard (interactive || !declinedServers.contains(p.id)),
          let current = prefs.profiles.first(where: { $0.id == p.id }),
          current.key == p.key, MailServers(current) == MailServers(p),
          p.imap.valid, p.smtp.valid, ["TLS", "STARTTLS"].contains(p.imap.security),
          ["TLS", "STARTTLS"].contains(p.smtp.security)
    else { throw Failure(L("verifyServerOffline")) }
    // Two background Keychain reads may both have started before the first
    // approval. Never overwrite a newer secret with the stale result.
    if migratedKeys.contains(p.key) {
      let fresh = try credentials(for: p)
      guard fresh.servers == MailServers(p) else { throw Failure(L("verifyServerOffline")) }
      return fresh
    }
    guard p.address.rangeOfCharacter(from: .controlCharacters.union(.newlines)) == nil else {
      throw Failure(L("verifyServerOffline"))
    }
    declinedServers.insert(p.id)
    guard confirmServers(p), prefs.profiles.contains(where: {
      $0.id == p.id && $0.key == p.key && MailServers($0) == MailServers(p)
    }) else { throw Failure(L("verifyServerOffline")) }
    let approved = value.editing(p)
    try updateCredentials(p.key, approved)
    migratedKeys.insert(p.key)
    declinedServers.remove(p.id)
    try rememberMailbox(approved, for: p)
    return approved
  }

  // Migrate on the first approved read, without unlocking paused profiles on startup.
  private func rememberMailbox(_ value: Credentials, for p: Profile) throws {
    guard value.servers == MailServers(p), !value.imap.login.isEmpty,
          var current = prefs.profiles.first(where: { $0.id == p.id }),
          current.key == p.key, MailServers(current) == MailServers(p), current.mailboxDigest == nil
    else { return }
    current.mailboxDigest = current.digest(for: value.imap.login)
    try replace(current)
  }

  func network(_ action: String, _ p: Profile) async throws -> Request {
    guard let current = prefs.profiles.first(where: { $0.id == p.id }), current.key == p.key,
          current.needsSignIn != true, p.needsSignIn != true else { throw Vault.MissingItem() }
    var r = request(action, p)
    let stored: Credentials
    if readCredentials == nil {
      // A system Keychain prompt can block until the user gets back.
      stored = try await withCheckedThrowingContinuation { continuation in
        DispatchQueue.global(qos: .userInitiated).async {
          continuation.resume(with: Result { try Vault.load(p.key) })
        }
      }
    } else {
      stored = try credentials(for: p)
    }
    let verified = try self.verified(stored, for: p)
    let credentials = try await MailAuthorization.credentials(verified, key: p.key)
    guard prefs.profiles.contains(where: { $0.id == p.id && $0.key == p.key && $0.needsSignIn != true }) else {
      throw Failure(L("profileSettingsHaveChangedReopenThem"))
    }
    let sending = action == "send" || action == "sendMailing"
    r.endpoint = sending ? p.smtp : p.imap
    r.secret = try credentials.secret(smtp: sending, for: p)
    return r
  }
  func call<T: Decodable & Sendable>(
    _ r: Request, _ type: T.Type, worker: SyncWorker? = nil,
    retry: @escaping @MainActor (SyncDiagnostic) -> Void = { _ in },
    progress: @escaping @MainActor (ProgressEvent) -> Void = { _ in }
  ) async throws -> T {
    inFlight += 1
    let id = UUID(uuidString: r.profile)
    if let id { profileCalls[id, default: 0] += 1 }
    defer {
      inFlight -= 1
      if let id { profileCalls[id, default: 0] -= 1 }
    }
    return try await Bridge.call(r, as: type, worker: worker, retry: retry, progress: progress)
  }
  func loadFolders(_ p: Profile) async {
    do {
      let state = try await call(request("folderState", p), FolderState.self)
      if remote[p.id] != state.folders { remote[p.id] = state.folders }
      if offlinePaths[p.id] != state.offlinePaths { offlinePaths[p.id] = state.offlinePaths }
      if statuses.importing.contains(p.id) != state.importing {
        if state.importing { statuses.importing.insert(p.id) }
        else { statuses.importing.remove(p.id) }
      }
      if state.cleanup {
        let _: Bool = try await call(request("cleanDiscardedFiles", p), Bool.self)
      }
    } catch {
      statuses[p.id] = error.localizedDescription
    }
  }
  func choose(_ p: Profile, _ name: String, tag label: String = "") {
    selected = p.id
    unreadOnly = false
    folder = name
    tag = label
    query = ""
    resetSelection()
  }
  func chooseUnread(_ p: Profile) {
    selected = p.id
    unreadOnly = true
    folder = ""
    tag = ""
    query = ""
    importantOnly = false
    resetSelection()
  }
  func listRequest(_ action: String, _ p: Profile) -> Request {
    var r = request(action, p)
    r.allFolders = searchesProfile
    r.folder = searchesProfile ? "" : folder
    r.tag = searchesProfile ? "" : tag
    r.query = query
    r.unreadOnly = !searchesProfile && unreadOnly
    r.importantOnly = importantOnly
    r.group = groupList
    return r
  }
  func setSearchScope(_ scope: MailSearchScope) {
    guard scope != searchScope else { return }
    searchScope = scope
    if !query.isEmpty { resetList() }
  }
  func search(_ text: String) {
    guard query != text else { return }
    query = text
    resetList()
  }
  func resetSelection() {
    composing = false
    opened = nil
    thread = []
    resetList()
  }
  func resetList() {
    searchHits = []
    searchWarning = ""
    draftRange = nil
    checked = []
    checkedDrafts = []
    page = 1
    rows = []
    total = 0
    mailCount = 0
    drafts = []
    remaining = 0
    pageWindow = 0
    navigate(to: 1)
  }
  func navigate(to next: Int, refreshImmediately: Bool = true) {
    page = next
    pageCount = 1
    extending = false
    pendingReveal = nil
    scrollTarget = nil
    visibleOffset = 0
    listRevision += 1
    navigation += 1
    generation += 1
    searchWorker?.stop()
    let token = navigation
    listLoading = true
    pageStatus = ""
    if prefs.grouped && next > 1 && remaining > 0 && next * prefs.size > total {
      pageWindow = max(pageWindow + prefs.size, next * prefs.size)
    }
    guard refreshImmediately else { return }
    Task {
      if !query.isEmpty { try? await Task.sleep(nanoseconds: 180_000_000) }
      guard token == navigation else { return }
      await refresh()
      guard token == navigation else { return }
      if let p = profile, p.configured, p.syncPaused != true, query.isEmpty, tag.isEmpty, remaining > 0
      {
        requestSync(p, source: .page)
      } else {
        listLoading = false
      }
    }
  }
  func extendList() {
    guard let p = profile, !extending, !listLoading, pageStatus.isEmpty else { return }
    let moreLocal = lastPage * prefs.size < total + drafts.count
    let moreRemote = remaining > 0 && p.configured && p.syncPaused != true && query.isEmpty && tag.isEmpty && !importantOnly
    guard moreLocal || moreRemote else { return }
    if moreLocal || rows.count + draftPage.count >= pageCount * prefs.size {
      pageCount += 1
      extending = true
      let requestedPage = lastPage, revision = navigation
      Task {
        guard navigation == revision, lastPage == requestedPage else { return }
        await refresh(appending: requestedPage)
      }
    }
    if !moreLocal && moreRemote {
      let needed = lastPage * prefs.size
      guard pageWindow < needed || !busy.contains(p.id) else { return }
      pageWindow = max(pageWindow, needed)
      requestSync(p, source: .page)
    }
  }
  func refresh(appending nextPage: Int? = nil) async {
    generation += 1
    let token = generation
    guard let p = profile else {
      rows = []
      thread = []
      total = 0
      mailCount = 0
      remaining = 0
      drafts = []
      listLoading = false
      return
    }
    if searchesProfile {
      if !drafts.isEmpty { drafts = [] }
      await refreshSearch(p, token: token)
      return
    }
    if !searchHits.isEmpty { searchHits = [] }
    if !searchWarning.isEmpty { searchWarning = "" }
    if inDrafts && !importantOnly {
      await reloadDrafts(p)
      guard token == generation else { return }
    } else if !drafts.isEmpty { drafts = [] }
    let unreadToken = beginUnreadRefresh(p)
    var r = listRequest("mailView", p)
    if unreadOnly && !checked.isEmpty { r.ids = Array(checked) }
    r.localDraftCount = drafts.count
    if !drafts.isEmpty { r.draftTimes = drafts.map { Int64($0.date.timeIntervalSince1970) } }
    let appendPage = inDrafts ? nil : nextPage
    r.page = appendPage ?? page
    r.pageCount = appendPage == nil ? pageCount : 1
    let worker = query.isEmpty ? nil : SyncWorker()
    searchWorker?.stop()
    searchWorker = worker
    defer { if searchWorker === worker { searchWorker = nil } }
    do {
      let view = try await call(r, MailViewResult.self, worker: worker)
      let data = view.page
      guard token == generation else { return }
      if let removed = data.removedSelection, !removed.isEmpty { checked.subtract(removed) }
      if let start = data.localStart, let count = data.localCount {
        draftRange = start..<(start + count)
      } else { draftRange = nil }
      if appendPage != nil {
        // A concurrent import or deletion can shift OFFSET across a page boundary.
        // Rebuild the visible range when the old boundary is no longer reliable.
        let shown = Set(rows.map(\.id))
        if total != data.total || data.items.contains(where: { shown.contains($0.id) }) {
          await refresh()
          return
        }
        rows.append(contentsOf: data.items)
      } else if rows != data.items { rows = data.items }
      if extending { extending = false }
      if !pageStatus.isEmpty { pageStatus = "" }
      if total != data.total { total = data.total }
      if mailCount != (data.mailCount ?? data.total) { mailCount = data.mailCount ?? data.total }
      if remaining != (data.remaining ?? 0) { remaining = data.remaining ?? 0 }
      if listLoading { listLoading = false }
      let availablePages = max(1, (total + drafts.count + prefs.size - 1) / prefs.size - page + 1)
      if remaining == 0 && pageCount > availablePages { pageCount = availablePages }
      if let target = pendingReveal, let item = rows.first(where: { $0.id == target || $0.memberIDs.contains(target) }) {
        pendingReveal = nil
        scrollTarget = item.id
      }
      if page > max(1, (total + drafts.count + prefs.size - 1) / prefs.size) {
        page = max(1, (total + drafts.count + prefs.size - 1) / prefs.size)
        await refresh()
        return
      }
      receiveUnread(view.counts, p, unreadToken)
    } catch {
      if token == generation {
        extending = false
        listLoading = false
        pageStatus = error.localizedDescription
      }
    }
  }
  // A single profile can page directly in SQLite. For a combined page ending
  // at K, no item below rank K in its own profile can enter the result.
  private func refreshSearch(_ active: Profile, token: Int) async {
    searchWorker?.stop()
    let combined = searchesAll
    let profiles = combined ? prefs.profiles : [active]
    let offset = combined ? (page - 1) * prefs.size : 0
    let limit = pageCount * prefs.size
    var matches: [MailSearchHit] = []
    var count = 0
    var failed: [String] = []
    for p in profiles {
      guard token == generation else { return }
      var r = listRequest("mailView", p)
      r.page = combined ? 1 : page
      r.pageCount = combined ? lastPage : pageCount
      let directory = draftURL(p, "new").deletingLastPathComponent()
      let files = importantOnly ? [] : await draftIndex.list(in: directory, filter: r.query)
      guard token == generation else { return }
      if !files.isEmpty { r.draftTimes = files.map { Int64($0.date.timeIntervalSince1970) } }
      let worker = SyncWorker()
      searchWorker = worker
      defer { if searchWorker === worker { searchWorker = nil } }
      let unreadToken = beginUnreadRefresh(p)
      do {
        let view = try await call(r, MailViewResult.self, worker: worker)
        guard token == generation else { return }
        receiveUnread(view.counts, p, unreadToken)
        let data = view.page
        count += data.total + files.count
        // Stable sort preserves local-first timestamp ties and the database's ID order.
        for file in files.dropFirst(data.localStart ?? 0).prefix(data.localCount ?? 0) {
          matches.append(MailSearchHit(owner: p.id, item: .draft(file)))
        }
        matches += data.items.map { MailSearchHit(owner: p.id, item: .letter($0)) }
      } catch {
        guard token == generation else { return }
        if !combined { pageStatus = error.localizedDescription }
        failed.append(p.displayName)
      }
    }
    guard token == generation else { return }
    let pages = max(1, (count + prefs.size - 1) / prefs.size)
    if page > pages && failed.isEmpty {
      page = pages
      await refresh()
      return
    }
    pageCount = min(pageCount, max(1, pages - page + 1))
    matches.sort { $0.stamp > $1.stamp }
    let visible = Array(matches.dropFirst(offset).prefix(limit))
    if searchHits != visible { searchHits = visible }
    // The selection model uses database IDs. Never feed it mixed accounts or drafts.
    let selectable: [Letter] = combined ? [] : visible.compactMap {
      if case .letter(let row) = $0.item, $0.folder != "Черновики" { return row }
      return nil
    }
    if rows != selectable { rows = selectable }
    searchWarning = combined && !failed.isEmpty ? L("incompleteSearch", failed.joined(separator: ", ")) : ""
    if combined || failed.isEmpty { pageStatus = "" }
    total = count
    mailCount = count
    remaining = 0
    extending = false
    listLoading = false
  }

  func openSearchHit(_ hit: MailSearchHit) async {
    guard searchesProfile, searchHits.contains(where: { $0.id == hit.id }),
          let owner = prefs.profiles.first(where: { $0.id == hit.owner }) else { return }
    if selected != owner.id {
      guard searchesAll else { return }
      composing = false
      opened = nil
      thread = []
      selected = owner.id
      folder = hit.folder
      tag = ""
      unreadOnly = false
    }
    switch hit.item {
    case .draft(let file):
      guard FileManager.default.fileExists(atPath: draftURL(owner, file.id).path) else {
        await refresh()
        return
      }
      compose(savedKey: file.id)
    case .letter(let row):
      if hit.folder == "Черновики" { await editServerDraft(row) }
      else { await read(row, revealMember: true) }
    }
  }

  private var unreadGeneration: [UUID: Int] = [:]
  private func beginUnreadRefresh(_ p: Profile) -> Int {
    let token = (unreadGeneration[p.id] ?? 0) + 1
    unreadGeneration[p.id] = token
    return token
  }
  func refreshUnread(_ p: Profile) async {
    let token = beginUnreadRefresh(p)
    if let counts = try? await call(request("folderCounts", p), FolderCounts.self) { receiveUnread(counts, p, token) }
  }
  private func receiveUnread(_ result: FolderCounts, _ p: Profile, _ token: Int) {
    guard unreadGeneration[p.id] == token, prefs.profiles.contains(where: { $0.id == p.id }) else { return }
    if profileLabels[p.id] != result.labels { profileLabels[p.id] = result.labels }
    let counts = result.unread
    if draftCounts.remote[p.id] != result.drafts { draftCounts.remote[p.id] = result.drafts }
    let mirrored = Set(result.mirrored ?? [])
    if (mirroredDrafts[p.id] ?? []) != mirrored { mirroredDrafts[p.id] = mirrored }
    if unreadCounts[p.id] != counts { unreadCounts[p.id] = counts }
    updateDockBadge()
  }
  private func updateDockBadge() {
    guard let dockTile = NSApp?.dockTile else { return }
    let count = unreadCounts.keys.reduce(0) { $0 + unreadCount($1) }
    let label = count > 0 ? String(count) : nil
    if dockTile.badgeLabel != label {
      dockTile.badgeLabel = label
      dockTile.display()
    }
  }
  func revealRelated(_ row: Letter) async {
    guard let p = profile else { return }
    let source = opened, revision = navigation, reader = readerGeneration
    struct Location: Decodable { let folder: String; let position: Int; let id: Int64 }
    var r = request("locate", p)
    r.id = row.id
    r.group = prefs.grouped
    do {
      let location = try await call(r, Location.self)
      guard selected == p.id, source == opened, navigation == revision, readerGeneration == reader else { return }
      unreadOnly = false
      folder = location.folder
      tag = ""
      query = ""
      importantOnly = false
      checked = []
      checkedDrafts = []
      pageWindow = 0
      if folder == "Черновики" {
        await reloadDrafts(p)
        guard selected == p.id, source == opened, navigation == revision, readerGeneration == reader else { return }
      }
      let position = location.position + (folder == "Черновики" ? drafts.count : 0)
      navigate(to: position / prefs.size + 1, refreshImmediately: false)
      pendingReveal = location.id
      await read(id: location.id, seen: row.Seen)
    } catch { if selected == p.id && source == opened { alert = error.localizedDescription } }
  }
  func read(_ row: Letter, revealMember: Bool = false) async {
    await read(id: row.id, seen: row.Seen, revealMember: revealMember)
  }
  private func read(id: Int64, seen: Bool, revealMember: Bool = false) async {
    memberToReveal = nil
    guard let p = profile else { return }
    readerGeneration += 1
    let token = readerGeneration
    composing = false
    opened = id
    var r = request("open", p)
    r.compactThread = true
    r.id = id
    do {
      let items = try await call(r, [Letter].self)
      guard token == readerGeneration && opened == id && selected == p.id else {
        await refreshUnread(p)
        return
      }
      guard !items.isEmpty else { throw Failure(L("theMessageIsNoLongerAvailable")) }
      thread = items
      if revealMember { memberToReveal = id }
      reloadRelated()
      generation += 1
      if !seen { submitSeen(p) }
      await refresh()
    } catch {
      if token == readerGeneration, selected == p.id, opened == id {
        opened = nil
        alert = error.localizedDescription
        await refresh()
      }
    }
  }
  func reloadRelated() {
    related.reset()
    loadMoreRelated()
  }

  func loadMoreRelated() {
    guard !related.loading, related.items.isEmpty || related.items.count < related.total,
      let p = profile, let source = opened, let original = thread.first(where: { $0.id == source })
    else { return }
    let peers = participants(for: original)
    var history = request("related", p)
    history.addresses = peers.to + peers.cc
    guard !history.addresses.isEmpty else { return }
    history.id = source
    history.size = prefs.relatedSize
    if let last = related.items.last {
      history.before = .init(date: last.Date, id: last.id)
    }
    let worker = SyncWorker()
    let token = readerGeneration
    related.worker = worker
    related.failed = false
    Task {
      defer { if related.worker === worker { related.worker = nil } }
      do {
        let batch = try await call(history, MailPage.self, worker: worker)
        guard related.worker === worker, readerGeneration == token, opened == source, selected == p.id else { return }
        // The query counts results after the cursor, including the new batch.
        related.total = related.items.count + batch.total
        related.items.append(contentsOf: batch.items)
      } catch {
        if related.worker === worker, readerGeneration == token, opened == source, selected == p.id {
          related.failed = true
        }
      }
    }
  }

  func localMessage(_ id: Int64, in profile: Profile) async throws -> Letter {
    var request = request("readMessage", profile)
    request.id = id
    let messages = try await call(request, [Letter].self)
    guard let item = messages.first, item.id == id else {
      throw Failure(L("theMessageIsNoLongerAvailableLabel"))
    }
    return item
  }
  func expandMessage(_ item: Letter) async throws {
    guard let p = profile, let source = opened, item.BodyDeferred == true else { return }
    let generation = readerGeneration
    var full = try await localMessage(item.id, in: p)
    try Task.checkCancellation()
    guard generation == readerGeneration, selected == p.id, source == opened,
      let index = thread.firstIndex(where: { $0.id == item.id && $0.MessageID == item.MessageID }),
      thread[index].BodyDeferred == true else { return }
    // Preserve flag and tag changes made while the worker was reading.
    full.Seen = thread[index].Seen
    full.Flagged = thread[index].Flagged
    full.Tags = thread[index].Tags
    thread[index] = full
  }
  func collapseMessage(_ id: Int64) {
    guard let index = thread.firstIndex(where: { $0.id == id }), thread[index].BodyDeferred != true else { return }
    var summary = thread[index]
    guard summary.HTML?.isEmpty == false || summary.Body.utf8.count > 1024 || summary.Files?.isEmpty == false else { return }
    summary.Body = summary.snippet
    summary.HTML = nil
    summary.Files = nil
    summary.BodyDeferred = true
    thread[index] = summary
  }
  private struct Download: Hashable {
    let profile: UUID
    let id: Int64
  }
  @Published private var downloading = Set<Download>()
  func isDownloading(_ id: Int64) -> Bool {
    guard let selected else { return false }
    return downloading.contains(Download(profile: selected, id: id))
  }
  func restoreIfNeeded(_ item: Letter, requested: Bool = false) async {
    guard let p = profile, requested || p.awaitingRecoveryResume != true,
      (requested && item.NeedsDownload == true) || (item.Version ?? 0) < 1
        || (item.Version == 1
          && item.HTML?.range(
            of: #"<img\b(?![^>]*\ssrc=)[^>]*>"#, options: [.regularExpression, .caseInsensitive])
            != nil)
    else { return }
    let key = Download(profile: p.id, id: item.id)
    guard downloading.insert(key).inserted else { return }
    defer { downloading.remove(key) }
    let token = readerGeneration
    do {
      var restore = try await network("restore", p)
      restore.id = item.id
      guard try await call(restore, Bool.self) else { return }
      let updated = try await localMessage(item.id, in: p)
      if !Task.isCancelled, token == readerGeneration, selected == p.id,
        let index = thread.firstIndex(where: { $0.id == item.id && $0.BodyDeferred != true })
      {
        thread[index] = updated
      }
    } catch {
      if token == readerGeneration {
        if requested { alert = error.localizedDescription }
        statuses[p.id] = L("openedTheLocalCopy") + error.localizedDescription
      }
    }
  }
  // Persist the click first. A long history import must not delay the server flag.
  func submitSeen(_ profile: Profile) {
    // The local write already queued this flag. A full sync flushes it on resume.
    guard let p = prefs.profiles.first(where: { $0.id == profile.id }),
          p.awaitingRecoveryResume != true else { return }
    flagsChanged.insert(p.id)
    guard flagWrites.insert(p.id).inserted else { return }
    Task {
      defer { flagWrites.remove(p.id) }
      while flagsChanged.remove(p.id) != nil {
        do { let _: Bool = try await call(network("pushSeen", p), Bool.self) } catch {
          statuses[p.id] = L("markedAsReadLocallyTheChange")
          return
        }
      }
    }
  }
  func requestSync(_ p: Profile, source: SyncTrace.Source = .edit) {
    if busy.contains(p.id) { deferredSync[p.id] = source } else { sync(p, source: source) }
  }
  func purge(_ selection: PurgeSelection) {
    let original = selection.profile
    let id = original.id
    guard !selection.items.isEmpty, !purging.contains(id) else { return }
    let trace = SyncTrace(original, source: .purge)
    if lastPurge?.profile == id { lastPurge = nil }
    purgeProgress[id] = PurgeProgress(Stage: busy.contains(id) ? .waiting : .preparing, Total: selection.items.count)
    diagnostics.report(trace, .purgeStarted, purge: purgeProgress[id])
    let revision = listRevision, previousSelection = checked
    Task {
      await acquireFolderEdit(id)
      defer {
        purgeProgress[id] = nil
        finishProfileOperation(id)
      }
      do {
        try Task.checkCancellation()
        guard let p = prefs.profiles.first(where: { $0.id == id }), p.configured,
          p.key == original.key, p.address == original.address, p.imap == original.imap,
          p.pendingFolderRemoval == nil
        else { throw Failure(L("profileSettingsHaveChangedCheckTrash")) }
        purgeProgress[id]?.Stage = .preparing
        var r = try await network("purge", p)
        // Never expand a confirmed selection to include mail received while waiting.
        r.trash = selection.items
        syncCheckpoints[id] = nil
        let success = try await call(r, Bool.self, retry: { detail in
          self.diagnostics.report(trace, .purgeRetry, detail: detail, purge: self.purgeProgress[id])
        }, progress: { event in
          if let update = event.Purge { self.purgeProgress[id] = update }
        })
        guard success else { throw Failure(L("couldNotDeleteMessagesFromTrash")) }
        diagnostics.report(trace, .purgeSucceeded, purge: purgeProgress[id])
        requestSync(p)
        if selected == id {
          let ids = Set(selection.items.map(\.ID))
          // A selected thread may also contain replies outside Trash. Do not
          // leave those hidden IDs selected or reset a new selection.
          if folder == "Корзина", listRevision == revision, checked == previousSelection {
            checked.removeAll()
          } else {
            checked.subtract(ids)
          }
          if !composing, let opened, ids.contains(opened) { self.opened = nil }
          await refresh()
        }
        if var result = purgeProgress[id], result.remaining == 0 {
          result.Stage = .done
          lastPurge = (id, selection.id, result)
          let token = selection.id
          Task {
            try? await Task.sleep(for: .seconds(5))
            if lastPurge?.selection == token { lastPurge = nil }
          }
        }
      } catch {
        let detail = SyncDiagnostic.classify(error, fallback: .worker)
        let state = purgeProgress[id]
        diagnostics.report(trace, .purgeFailed, detail: detail, purge: state)
        let message = state?.failure(error, detail: detail, endpoint: original.imap) ?? error.localizedDescription
        alert = original.displayName + "\n" + message
        // Show already committed batches even on a paused profile. Never
        // issue another destructive request to resolve an uncertain batch.
        if selected == id, let state, state.Deleted > 0 || state.InFlight > 0 {
          await refresh()
        }
      }
    }
  }
  // Keep the reservation during handoff: neither a timer tick nor a follow-up
  // sync can slip in between resuming a waiter and running it on MainActor.
  func acquireFolderEdit(_ id: UUID) async {
    if busy.insert(id).inserted { return }
    await withCheckedContinuation { folderWaiters[id, default: []].append($0) }
  }
  func finishProfileOperation(_ id: UUID) {
    if let next = folderWaiters[id]?.removeFirst() {
      if folderWaiters[id]?.isEmpty == true { folderWaiters[id] = nil }
      next.resume()
      return
    }
    busy.remove(id)
    if let source = deferredSync.removeValue(forKey: id), let current = prefs.profiles.first(where: { $0.id == id }) {
      sync(current, source: source)
    } else if pendingInbox.contains(id), let current = prefs.profiles.first(where: { $0.id == id }) {
      sync(current, scheduled: true, inboxOnly: true, source: .inboxChange)
    }
  }
  func pauseSync(_ p: Profile) {
    guard let worker = syncWorkers[p.id], var current = prefs.profiles.first(where: { $0.id == p.id }) else { return }
    current.syncPaused = true
    do { try replace(current) } catch { statuses[p.id] = error.localizedDescription; return }
    deferredSync[p.id] = nil
    stopNotifications(p.id)
    statuses.hideManualSync(p.id)
    statuses[p.id] = L("stoppingDownload")
    worker.stop()
  }
  func resumeSync(_ p: Profile) {
    guard !busy.contains(p.id), var current = prefs.profiles.first(where: { $0.id == p.id }) else { return }
    guard current.needsSignIn != true else { alert = L("missingAccountCredentials"); return }
    current.syncPaused = false
    current.awaitingRecoveryResume = nil
    do { try replace(current) } catch { statuses[p.id] = error.localizedDescription; return }
    sync(current, source: .resume)
  }
  func sync(_ input: Profile, scheduled: Bool = false, inboxOnly: Bool = false, source: SyncTrace.Source = .manual) {
    guard !sleeping, let p = prefs.profiles.first(where: { $0.id == input.id }), p.syncPaused != true, !busy.contains(p.id) else { return }
    pendingInbox.remove(p.id)
    if let pending = p.pendingFolderRemoval {
      busy.insert(p.id)
      Task {
        defer { finishProfileOperation(p.id) }
        do { try await finishFolderRemoval(p, pending) }
        catch { statuses[p.id] = error.localizedDescription }
      }
      return
    }
    guard p.configured else {
      openFolderSettings(p)
      return
    }
    busy.insert(p.id)
    _ = startSync(p, scheduled: scheduled, inboxOnly: inboxOnly, source: source)
  }
  // The caller already owns the profile. Keep it reserved until the worker
  // has finished and the list and counts have been refreshed.
  private func startSync(
    _ p: Profile, scheduled: Bool, inboxOnly: Bool, source: SyncTrace.Source,
    move: RuleMoveBatch? = nil, onMove: @escaping @MainActor (RuleMoveStatus) -> Void = { _ in }
  ) -> Task<Bool, Never> {
    let worker = SyncWorker()
    syncWorkers[p.id] = worker
    if inboxOnly { checkingInboxOnly.insert(p.id) }
    statuses[p.id] = L("checkingMail")
    return Task { [self] in
      defer {
        checkingInboxOnly.remove(p.id)
        if !inboxOnly || deferredSync[p.id] == nil { statuses.finishSync(p.id) }
        syncWorkers[p.id] = nil
        finishProfileOperation(p.id)
      }
      let trace = SyncTrace(p, source: source,
        idleActive: inboxNotifications.listening.contains(p.id), inboxOnly: inboxOnly)
      var stage = SyncDiagnostic.Stage.login
      var succeeded = false
      var timings: SyncTimings?
      do {
        // Check the full UID list periodically, after edits and after any failed check.
        let previous = syncCheckpoints.removeValue(forKey: p.id)
        var r = try await network("sync", p)
        r.move = move
        stage = .worker
        r.inboxOnly = inboxOnly
        if !inboxOnly && move == nil { r.cleanup = prefs.cleanup }
        r.retrySkipped = !scheduled && !inboxOnly && (source == .manual || source == .manualAll)
        r.backgroundPoll = source == .timer && !statuses.importing.contains(p.id)
        if let end = diagnostics.end, end > Date() { r.measureSync = true }
        if !inboxOnly {
          r.draftOwner = p.address
          if composing && draftProfile?.id == p.id { r.draftKey = draftKey }
        }
        let validUntil = previous?.expires ?? .now
        let reuse = validUntil > .now
        if reuse { r.checkpoints = previous?.folders }
        let currentFolder = selected == p.id && tag.isEmpty && !unreadOnly
        r.folder = currentFolder ? folder : "Входящие"
        r.page = currentFolder && query.isEmpty ? page : 1
        r.window = currentFolder && query.isEmpty ? pageWindow : 0
        let pageSize = r.size
        var lastRefresh = Date.distantPast
        var refreshingProgress = false
        var lastProgress: ProgressEvent?
        let _: Bool = try await Bridge.call(r, as: Bool.self, worker: worker, retry: { detail in
          if self.syncWorkers[p.id] === worker && self.prefs.profiles.first(where: { $0.id == p.id })?.syncPaused != true {
            self.diagnostics.report(trace, .syncRetry, detail: detail)
            if move != nil { onMove(.retrying) }
          }
        }) { progress in
          guard self.prefs.profiles.first(where: { $0.id == p.id })?.syncPaused != true else { return }
          if let summary = progress.Timings { timings = summary; return }
          // A rule batch has its own totals. Keep the profile's download
          // counters and IDLE cursor tied to normal sync events.
          if let value = progress.Move { onMove(.running(value)); return }
          if let status = progress.Status { self.statuses[p.id] = WorkerText.localized(status); return }
          lastProgress = progress
          let detail = progress.Counted ? folderTitle(progress.Folder) : L("countingMessagesOnTheServer")
          let status = L("selectedFolders") + progress.loadedDescription + (detail.isEmpty ? "" : " · " + detail)
          self.statuses[p.id] = status
          if self.selected == p.id && self.query.isEmpty && !refreshingProgress && progress.Processed > 0
            && (progress.Processed == pageSize || Date().timeIntervalSince(lastRefresh) > 0.4)
          {
            lastRefresh = Date()
            refreshingProgress = true
            Task {
              defer { refreshingProgress = false }
              guard self.selected == p.id, self.query.isEmpty, self.syncWorkers[p.id] === worker else { return }
              await self.refresh()
            }
          }
        }
        if prefs.profiles.first(where: { $0.id == p.id })?.syncPaused != true {
          diagnostics.report(trace, .syncSucceeded, timings: timings)
        }
        var hints = lastProgress?.Checkpoints ?? [:]
        if inboxOnly, reuse, let previous {
          hints.merge(previous.folders.filter { $0.key.lowercased() != "inbox" }) { current, _ in current }
        }
        // Each hit still checks server generation, high-water mark, count,
        // local membership and flags. Force a fresh list at least twice/hour.
        // Never slide the deadline forward on a cache hit.
        syncCheckpoints[p.id] = (reuse ? validUntil : .now + .seconds(1800), hints)
        if inboxOnly { inboxNotifications.updateCursor(p.id, lastProgress?.Inbox) }
        if !inboxOnly {
          if lastProgress?.Unchanged != true { refreshDraftFiles(p) }
          let issue = lastProgress?.DraftIssue.map(WorkerText.localized)
          if draftIssues[p.id] != issue { draftIssues[p.id] = issue }
        }
        if !inboxOnly && prefs.instantMail && !sleeping &&
          prefs.profiles.first(where: { $0.id == p.id })?.syncPaused != true {
          let listener = SyncTrace(p, source: .idle)
          inboxNotifications.afterFullCheck(p.id, request: r, cursor: lastProgress?.Inbox,
            report: { [weak diagnostics = self.diagnostics] event, detail in diagnostics?.report(listener, event, detail: detail) },
            activity: { [weak self, id = p.id] in self?.visibleMail.wake(id) }
          ) { [weak self, id = p.id] in
            self?.inboxChanged(id)
          }
        }
        statuses[p.id] =
          L("checkedAt") + Date().mailDate(date: .omitted, time: .shortened)
          + (lastProgress.map { "\n" + $0.loadedDescription } ?? "")
        succeeded = true
        // A visible worker may have committed just before this sync stopped it,
        // without its UI update being delivered. Unchanged refers to SQLite.
        let followingList = mailWindowOpen && selected == p.id && prefs.instantMail && !searchesProfile
        if scheduled && !followingList && source != .visibleChange && reuse && lastProgress?.Unchanged == true && remote[p.id] != nil
          && !statuses.importing.contains(p.id) && deferredSync[p.id] == nil
          && !listLoading && !extending && pageStatus.isEmpty
          && prefs.profiles.first(where: { $0.id == p.id })?.syncPaused != true {
          return true
        }
      } catch {
        // A server can limit concurrent sessions. Release the listener and
        // fall back to the normal timer after an unsuccessful fetch.
        if prefs.profiles.first(where: { $0.id == p.id })?.syncPaused != true {
          diagnostics.failures += 1
          diagnostics.report(trace, .syncFailed, detail: .classify(error, fallback: stage), timings: timings)
        }
        stopNotifications(p.id)
        statuses[p.id] = error.localizedDescription
        if selected == p.id && listLoading { pageStatus = error.localizedDescription }
      }
      if prefs.profiles.first(where: { $0.id == p.id })?.syncPaused == true {
        statuses[p.id] = L("downloadPaused")
        if selected == p.id { await refresh(); listLoading = false; pageStatus = "" }
        return false
      }
      let previousFolder = selected == p.id && localFolders.contains(folder) ? folder : nil
      await loadFolders(p)
      if selected == p.id, previousFolder == folder, !localFolders.contains(folder),
        !composing, sheet == nil, checked.isEmpty, query.isEmpty, tag.isEmpty {
        choose(p, "Входящие")
      }
      if mailWindowOpen && prefs.instantMail { await refreshOpenFlags(p) }
      if selected != p.id && !searchesAll { await refreshUnread(p) }
      if selected == p.id || searchesAll {
        await refresh()
        if selected == p.id && deferredSync[p.id] == nil && !searchesProfile {
          if listLoading { listLoading = false }
          if rows.isEmpty && page > 1 && remaining > 0 && pageStatus.isEmpty {
            page = max(1, (total + drafts.count + prefs.size - 1) / prefs.size)
            await refresh()
          }
        }
      }
      return succeeded
    }
  }
  func syncProfiles() {
    for profile in prefs.profiles where profile.configured && profile.syncPaused != true {
      // Only a full check can satisfy a manual request. Queue it behind
      // a short INBOX fetch or an edit without interrupting either.
      if syncWorkers[profile.id] == nil || checkingInboxOnly.contains(profile.id) {
        requestSync(profile, source: .manualAll)
      }
      if syncWorkers[profile.id] != nil { statuses.showManualSync(profile.id) }
    }
  }
  func openFolderSettings(_ p: Profile) {
    settingsTab = 1
    settingsFolderProfile = p.id
    sheet = .settings
  }
  func loadMore(_ p: Profile) {
    pageWindow = max(pageWindow, page * prefs.size) + prefs.size
    sync(p, source: .page)
  }
  func discoverFolders(_ p: Profile) async throws -> [Folder] {
    await acquireFolderEdit(p.id)
    defer { finishProfileOperation(p.id) }
    try Task.checkCancellation()
    guard let current = prefs.profiles.first(where: { $0.id == p.id }), current.key == p.key else {
      throw Failure(L("profileSettingsHaveChangedReopenThem"))
    }
    return try await call(network("discover", current), [Folder].self)
  }
  // A non-nil notice means the changes are queued for a later IMAP sync.
  func applyMoveRules(
    _ move: MoveSelection, senders: [String],
    progress: @escaping @MainActor (RuleMoveStatus) -> Void = { _ in }
  ) async throws -> String? {
    let id = move.profile.id
    if busy.contains(id) { progress(.waiting) }
    await acquireFolderEdit(id)
    var syncing = false
    defer { if !syncing { finishProfileOperation(id) } }
    try Task.checkCancellation()
    let p = try currentMoveProfile(move)
    guard !senders.isEmpty, p.missingSenders(senders, to: move.target).isEmpty
    else { throw Failure(L("rulesOrProfileSettingsHaveChanged")) }
    var r = request("applyMoveRules", p)
    r.addresses = senders
    r.target = move.target
    progress(.counting)
    let batch = try await call(r, RuleMoveBatch.self)
    var counts = RuleMoveProgress(Moved: batch.Total - batch.Pending.count, Total: batch.Total)
    if batch.Pending.isEmpty {
      if selected == id { await refresh() } else { await refreshUnread(p) }
      progress(.finished(batch.Total))
      return nil
    }
    guard !sleeping, p.configured, prefs.profiles.first(where: { $0.id == id })?.syncPaused != true else {
      return L("queuedToMoveMovingWillContinue", MailStyle.count(batch.Pending.count, .email))
    }
    progress(.connecting(counts))
    syncing = true
    let worker = startSync(p, scheduled: false, inboxOnly: false, source: .edit, move: batch) { event in
      if case .running(let value) = event { counts = value }
      progress(event)
    }
    let completed = await worker.value
    let summary = L("confirmedMovesOf", counts.Moved, counts.Total)
    guard completed else {
      return summary + L("syncCouldNotFinishKotLetterWill")
    }
    guard counts.Moved == counts.Total else {
      return summary + L("theRemainingMovesCouldNotBe")
    }
    progress(.finished(batch.Total))
    return nil
  }
  func applyRules(_ p: Profile) async throws {
    await acquireFolderEdit(p.id)
    defer { finishProfileOperation(p.id) }
    try Task.checkCancellation()
    guard let current = prefs.profiles.first(where: { $0.id == p.id }), current.key == p.key else {
      throw Failure(L("profileSettingsHaveChangedReviewThe"))
    }
    let _: Bool = try await call(request("apply", current), Bool.self)
    requestSync(current)
    guard selected == p.id else { return }
    await refresh()
    if let opened, let row = thread.first(where: { $0.id == opened }) { await read(row) }
  }
  func draftURL(_ p: Profile, _ key: String) -> URL {
    paths.settings.appendingPathComponent(p.id.uuidString).appendingPathComponent(
      "draft-" + key + ".json")
  }
  func participants(for original: Letter?) -> (to: [String], cc: [String]) {
    guard let original, let p = profile else { return ([], []) }
    var seen = Set([p.address.lowercased()])
    var to: [String] = []
    var cc: [String] = []
    func add(_ addresses: [String], to list: inout [String]) {
      for address in addresses where !address.isEmpty && seen.insert(address.lowercased()).inserted
      { list.append(address) }
    }
    add([original.Address] + (original.Recipients ?? []), to: &to)
    add(original.Copies ?? [], to: &cc)
    for msg in thread.reversed() {
      add(msg.Recipients ?? [], to: &to)
      add(msg.Copies ?? [], to: &cc)
    }
    add(thread.reversed().map(\.Address), to: &to)
    return (to, cc)
  }
  func replyRecipients(_ parent: Letter?) -> (to: [String], cc: [String]) {
    var peers = participants(for: parent)
    if peers.to.isEmpty, let parent {
      if !peers.cc.isEmpty {
        peers.to = [peers.cc.removeFirst()]
      } else if !parent.Address.isEmpty {
        peers.to = [parent.Address]
      }
    }
    return peers
  }
  func compose(_ parent: Letter? = nil, savedKey: String? = nil, quote: String = "", mailing: Bool = false) {
    readerGeneration += 1
    guard let p = profile else { return }
    if let savedKey, mailings.job(p.id, savedKey) != nil {
      mailings.selection = savedKey
      sheet = .mailings
      return
    }
    draftKey = savedKey ?? parent.map { String($0.id) } ?? UUID().uuidString
    let url = draftURL(p, draftKey)
    var restored = false
    if savedKey != nil || parent != nil, let data = try? Data(contentsOf: url),
      let old = try? JSONDecoder().decode(Draft.self, from: data)
    {
      restored = true
      draft = old
      if let parent, draft.to.isEmpty && draft.cc.isEmpty {
        let peers = replyRecipients(parent)
        draft.to = peers.to.joined(separator: ", ")
        draft.cc = peers.cc.joined(separator: ", ")
      }
    } else {
      let recipients = replyRecipients(parent)
      draft = Draft(
        mailing: mailing && parent == nil ? MailingOptions(greetingTemplate: L("greetingTemplate")) : nil,
        from: p.address, to: recipients.to.joined(separator: ", "),
        cc: recipients.cc.joined(separator: ", "),
        subject: parent.map {
          "Re: " + $0.topic
        } ?? "", parent: parent?.MessageID ?? "", refs: parent?.Refs ?? [])
    }
    if !quote.isEmpty {
      draft.appendQuote(quote)
    }
    if !restored { draft.appendSignature(p.signature) }
    if !quote.isEmpty {
      do { try persistDraft() } catch { alert = error.localizedDescription }
    }
    if parent == nil {
      opened = nil
      thread = []
    }
    composing = true
  }
  // Joining a large selection and formatting each date should not block scrolling.
  private nonisolated static func forwardDraft(
    _ letters: [Letter], source: Int64?, from: String, profileID: UUID
  ) async -> Draft? {
    guard let first = letters.first else { return nil }
    var copy = Draft(forwardSource: source, from: from, subject: "Fwd: " + first.Subject)
    var names: [String: String] = [:]
    for msg in letters {
      if !copy.body.isEmpty { copy.body += "\n\n" }
      copy.body += L("forwardedMessageFrom") + msg.Sender + " <" + msg.Address + L("toLabelText") + msg.To
      copy.body += L("date") + Date(timeIntervalSince1970: Double(msg.Date)).mailDate()
      copy.body += L("subjectLabel") + msg.Subject + "\n\n"
      copy.body += msg.Body
      for file in msg.Files ?? [] {
        let path = Draft.attachmentReference(profile: profileID, key: file.Key)
        if names[path] == nil {
          copy.paths.append(path)
          names[path] = file.Name
        }
      }
    }
    copy.filenames = names
    return copy
  }
  func forward(_ p: Profile, ids: [Int64], source: Int64? = nil) {
    let previousKey = draftKey, previousMessage = opened, revision = navigation
    Task {
      do {
        var r = request("forwardLetters", p)
        r.ids = ids
        let letters = try await call(r, [Letter].self)
        guard !letters.contains(where: { $0.NeedsDownload == true }) else { throw Failure(L("downloadBeforeForward")) }
        guard let copy = await Self.forwardDraft(letters, source: source, from: p.address, profileID: p.id),
          selected == p.id, navigation == revision, draftKey == previousKey, opened == previousMessage
        else { return }
        draftKey = UUID().uuidString
        draft = copy
        opened = nil
        thread = []
        composing = true
        try persistDraft()
      } catch { alert = error.localizedDescription }
    }
  }
  func returnFromForward() async {
    guard let p = profile, let id = draft.forwardSource else { return }
    let key = draftKey
    do {
      try persistDraft()
      let source = try await localMessage(id, in: p)
      guard composing, key == draftKey, selected == p.id else { return }
      await read(source)
    } catch { alert = error.localizedDescription }
  }
  func setImportant(_ row: Letter, profile p: Profile) {
    var r = request("setImportant", p)
    r.ids = row.memberIDs
    r.flagged = row.Flagged != true
    Task {
      do {
        let _: Bool = try await call(r, Bool.self)
        if selected == p.id {
          if importantOnly && !r.flagged { checked.subtract(r.ids) }
          for i in thread.indices where r.ids.contains(thread[i].id) { thread[i].Flagged = r.flagged }
          await refresh()
        }
        if p.configured { requestSync(p) }
      } catch { alert = error.localizedDescription }
    }
  }
  func changeSender(_ id: UUID) throws {
    guard canChooseSender, let source = draftProfile, source.id != id,
      let destination = prefs.profiles.first(where: { $0.id == id && $0.configured }),
      !sendingDrafts.contains(draftURL(source, draftKey)),
      pendingSent[source.id]?.contains(where: { $0.DraftKey == draftKey }) != true,
      pendingSent[id]?.contains(where: { $0.DraftKey == draftKey }) != true
    else { throw Failure(L("youCannotChangeTheSenderOf")) }
    var next = draft
    next.from = destination.address
    next.replaceAutomaticSignature(source.signature, with: destination.signature)
    let previousURL = draftURL(source, draftKey)
    try composer.transfer(next, from: previousURL, to: draftURL(destination, draftKey))
    senderID = destination.id
    refreshDraftFiles(source)
    let key = draftKey
    Task {
      await acquireFolderEdit(source.id)
      defer { finishProfileOperation(source.id) }
      guard prefs.profiles.contains(where: { $0.id == source.id }),
        !FileManager.default.fileExists(atPath: previousURL.path) else { return }
      do {
        var r = request("retireDrafts", source)
        r.paths = [key]
        let _: Bool = try await call(r, Bool.self)
        scheduleDraftSync(source.id)
      } catch { draftIssues[source.id] = error.localizedDescription }
    }
    if inDrafts { Task { await refresh() } }
  }
  // Autosave remains local and immediate. Coalesce changes before taking the
  // profile reservation. A full sync also drains saved drafts after a restart.
  func scheduleDraftSync(_ id: UUID) {
    draftUploads[id]?.cancel()
    draftUploads[id] = Task { [weak self] in
      do { try await Task.sleep(for: .seconds(4)) } catch { return }
      guard let self, !self.sleeping, self.remote[id]?.contains(where: {
        $0.Selected && $0.Selectable && $0.Local == "Черновики"
      }) == true else { return }
      await self.acquireFolderEdit(id)
      defer { self.finishProfileOperation(id) }
      guard !Task.isCancelled, !self.sleeping,
        let p = self.prefs.profiles.first(where: { $0.id == id && $0.configured && $0.syncPaused != true })
      else { return }
      self.draftUploads[id] = nil
      do {
        var r = try await self.network("syncDrafts", p)
        r.draftOwner = p.address
        let _: Bool = try await self.call(r, Bool.self)
        self.draftIssues[id] = nil
      } catch { self.draftIssues[id] = error.localizedDescription }
      if self.selected == id && self.inDrafts { await self.refresh() }
      else { await self.refreshUnread(p) }
    }
  }

  func editServerDraft(_ row: Letter) async {
    guard let p = profile, inDrafts || (searchesProfile && row.LocalFolder == "Черновики") else { return }
    readerGeneration += 1
    let token = readerGeneration, revision = navigation
    let key = "server-\(row.id)"
    do {
      var r = request("editDraft", p)
      r.id = row.id
      var letter = try await call(r, Letter.self)
      if letter.NeedsDownload == true {
        guard token == readerGeneration, navigation == revision, selected == p.id else { return }
        let prompt = NSAlert()
        prompt.messageText = L("downloadDraft")
        prompt.addButton(withTitle: L("cancel"))
        prompt.addButton(withTitle: L("downloadMessage"))
        guard prompt.runModal() == .alertSecondButtonReturn else { return }
        var download = try await network("restore", p)
        download.id = row.id
        guard try await call(download, Bool.self) else { return }
        letter = try await call(r, Letter.self)
        guard letter.NeedsDownload != true else { return }
      }
      guard token == readerGeneration, navigation == revision, selected == p.id, inDrafts || searchesProfile else { return }
      if FileManager.default.fileExists(atPath: draftURL(p, key).path) {
        compose(savedKey: key)
        return
      }
      var copy = Draft(from: p.address, to: letter.To, cc: letter.CC, subject: letter.Subject,
                       body: letter.Body, html: letter.HTML ?? "", parent: letter.replyParent ?? "", refs: letter.Refs ?? [])
      for file in letter.Files ?? [] {
        let path = Draft.attachmentReference(profile: p.id, key: file.Key)
        if !copy.paths.contains(path) { copy.paths.append(path) }
        if copy.filenames == nil { copy.filenames = [:] }
        copy.filenames?[path] = file.Name
      }
      draftKey = key
      draft = copy
      opened = nil
      thread = []
      composing = true
    } catch { if token == readerGeneration { alert = error.localizedDescription } }
  }
  func persistDraft() throws {
    guard let p = draftProfile else { throw Failure(L("theSenderSProfileIsUnavailable")) }
    try composer.save(draft, to: draftURL(p, draftKey))
  }
  var draftPage: ArraySlice<LocalDraft> {
    if let range = draftRange { return drafts.dropFirst(range.lowerBound).prefix(range.count) }
    return drafts.dropFirst((page - 1) * prefs.size).prefix(pageCount * prefs.size)
  }
  private let draftIndex = DraftIndex()
  func reloadDrafts(_ p: Profile) async {
    let dir = draftURL(p, "new").deletingLastPathComponent()
    let revision = navigation, filter = query
    let list = await draftIndex.list(in: dir, filter: filter)
    guard selected == p.id, revision == navigation, inDrafts, query == filter else { return }
    if drafts != list { drafts = list }
    if !checkedDrafts.isEmpty { checkedDrafts.formIntersection(list.map(\.id)) }
  }
  func deleteDrafts(_ p: Profile, ids: Set<String>) async {
    guard !ids.isEmpty else { return }
    await acquireFolderEdit(p.id)
    defer { finishProfileOperation(p.id) }
    guard selected == p.id, inDrafts else { return }
    do {
      let editingHere = draftProfile?.id == p.id
      if editingHere && ids.contains(draftKey) { try composer.finish() }
      let keys = drafts.map(\.id).filter(ids.contains)
      guard !keys.contains(where: { sendingDrafts.contains(draftURL(p,$0)) }) else {
        throw Failure(L("waitForSendingToFinish"))
      }
      var r = request("retireDrafts", p)
      r.paths = keys
      let _: Bool = try await call(r, Bool.self)
      for key in keys {
        if editingHere && draftKey == key { composing = false }
        try FileManager.default.removeItem(at: draftURL(p, key))
      }
      scheduleDraftSync(p.id)
    } catch { alert = error.localizedDescription }
    refreshDraftFiles(p)
    await refresh()
  }
}
struct LocalDraft: Identifiable, Equatable {
  let id: String, subject: String, to: String, date: Date
  var snippet = ""
  var hasFiles = false
  var mailing = false
  var displaySubject: String {
    guard mailing else { return subject }
    return subject.isEmpty ? L("mailing") : L("mailing") + " · " + subject
  }
}
