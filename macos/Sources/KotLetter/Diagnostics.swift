import AppKit
import CryptoKit
import Darwin
import SwiftUI

enum ReleaseInfo {
  static let version = Bundle.main.object(forInfoDictionaryKey: "KotLetterVersion") as? String ?? "local"
  static let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "0"
  @MainActor static func showAbout() {
    NSApp.orderFrontStandardAboutPanel(options: [
      .applicationName: "KotLetter",
      .applicationVersion: version,
      .version: build,
      .credits: NSAttributedString(string: L("mailClientForMacOS"),
        attributes: [.font: NSFont.systemFont(ofSize: 12), .foregroundColor: NSColor.secondaryLabelColor])
    ])
  }
}

// A fixed schema keeps addresses, file paths, server responses and message
// text out of diagnostics. Elapsed time includes sleep. No polling during sleep.
struct DiagnosticSample: Codable {
  var time = Date()
  var release: String? = Locations.releaseID
  var event: Event
  var profiles: Int
  var idle: Int
  var syncing: Int
  var syncFailures: Int
  var arrivals: Int
  var processBytes: UInt64 = 0
  var workerBytes: UInt64 = 0
  var workers = 0
  var workerSockets = 0
  var cpuSeconds = 0.0
  // Optional for samples written by older builds and incomplete OS reads.
  var childCPUSeconds: Double?
  var childRetries: Int?
  var totalCPUSeconds: Double?
  var liveChildren: Int?
  var childBytes: UInt64?
  var vault: DiagnosticServiceUsage?
  var webKit: DiagnosticServiceUsage?
  var measuredBytes: UInt64?
  var measuredCPUSeconds: Double?
  var uptimeSeconds: Double?
  var activity: Activity?
  enum Event: String, Codable { case start, sample, activity, wake, sleep, quit, resumed, finished, stopped }
  enum Activity: String, Codable {
    case background, list, reading, editor, dialog

    static func current(active: Bool, sheet: Sheet?, composing: Bool, opened: Bool) -> Self {
      guard active else { return .background }
      if let sheet { return sheet == .compose ? .editor : .dialog }
      if composing { return .editor }
      return opened ? .reading : .list
    }
  }

  private static func cpu(_ who: Int32) -> Double? {
    var usage = rusage()
    guard getrusage(who, &usage) == 0 else { return nil }
    return Double(usage.ru_utime.tv_sec + usage.ru_stime.tv_sec)
      + Double(usage.ru_utime.tv_usec + usage.ru_stime.tv_usec) / 1_000_000
  }

  private static func taskInfo(_ pid: pid_t) -> proc_taskinfo? {
    var task = proc_taskinfo()
    let size = Int32(MemoryLayout<proc_taskinfo>.stride)
    guard proc_pidinfo(pid, PROC_PIDTASKINFO, 0, &task, size) == size else { return nil }
    return task
  }

  private static func children() -> [pid_t]? {
    var capacity = 32
    while capacity <= 32768 {
      var pids = [pid_t](repeating: 0, count: capacity)
      let length = Int32(capacity * MemoryLayout<pid_t>.stride)
      let n = Int(proc_listchildpids(getpid(), &pids, length))
      guard n >= 0 else { return nil }
      if n < capacity { return pids.prefix(n).filter { $0 > 0 } }
      capacity *= 2
    }
    return nil
  }

  mutating func measure() {
    uptimeSeconds = ProcessInfo.processInfo.systemUptime
    childBytes = nil
    vault = nil
    webKit = nil
    measuredBytes = nil
    measuredCPUSeconds = nil
    let own = Self.cpu(RUSAGE_SELF)
    cpuSeconds = own ?? 0
    processBytes = Self.taskInfo(getpid())?.pti_resident_size ?? 0
    childCPUSeconds = nil
    totalCPUSeconds = nil
    liveChildren = nil
    var base = mach_timebase_info_data_t()
    mach_timebase_info(&base)
    // RUSAGE_CHILDREN includes reaped processes, even short-lived workers
    // missed by the minute timer. Retry if a live PID was reaped mid-scan.
    for _ in 0..<3 {
      workers = 0
      workerBytes = 0
      workerSockets = 0
      let before = Self.cpu(RUSAGE_CHILDREN)
      guard let children = Self.children() else { return }
      var ticks: UInt64 = 0
      var bytes: UInt64 = 0
      var complete = true
      for pid in children {
        guard let info = Self.taskInfo(pid) else { complete = false; continue }
        bytes += info.pti_resident_size
        // Darwin task CPU counters use Mach ticks, not nanoseconds on Apple Silicon.
        ticks += info.pti_total_user + info.pti_total_system
        var name = [CChar](repeating: 0, count: 256)
        guard proc_name(pid, &name, 256) > 0, String(cString: name) == "kotletter-mail" else { continue }
        workers += 1
        workerBytes += info.pti_resident_size
        var fds = [proc_fdinfo](repeating: proc_fdinfo(), count: 256)
        let stride = MemoryLayout<proc_fdinfo>.stride
        let length = Int32(fds.count * stride)
        let n = Int(proc_pidinfo(pid, PROC_PIDLISTFDS, 0, &fds, length))
        if n > 0 { workerSockets += fds.prefix(n / stride).filter { $0.proc_fdtype == PROX_FDTYPE_SOCKET }.count }
      }
      guard complete, let before, before == Self.cpu(RUSAGE_CHILDREN), base.denom > 0 else { continue }
      let live = Double(ticks) * Double(base.numer) / Double(base.denom) / 1_000_000_000
      liveChildren = children.count
      childBytes = bytes
      childCPUSeconds = before + live
      if let own { totalCPUSeconds = own + before + live }
      return
    }
  }

  mutating func include(_ services: DiagnosticServices.Totals) {
    vault = services.vault
    webKit = services.webKit
    // workerBytes is already part of childBytes.
    if let childBytes, processBytes > 0 {
      measuredBytes = processBytes + childBytes + services.vault.residentBytes + services.webKit.residentBytes
    }
    if let totalCPUSeconds {
      measuredCPUSeconds = totalCPUSeconds + services.vault.cpuSeconds + services.webKit.cpuSeconds
    }
  }
}

// Capture the origin before asynchronous work starts. Neither the request nor
// the mailbox address is retained by a long-lived IDLE observer.
struct SyncTrace {
  enum Source: String, Encodable {
    case startup, timer, inboxChange, visibleChange, idleFallback, afterSend, manual, manualAll, resume, wake, edit, page, idle, purge
  }
  enum Event: String, Encodable {
    case syncRetry, syncFailed, syncSucceeded, syncRecovered
    case purgeStarted, purgeRetry, purgeFailed, purgeSucceeded
    case idleReady, idleRenewed, idleChange, idleFailed, idleRetry, idleUnsupported, idlePollDeferred
  }
  let id: UUID
  let provider: MailProvider
  let source: Source
  let started = ContinuousClock.now
  let idleActive: Bool
  let inboxOnly: Bool

  init(_ profile: Profile, source: Source, idleActive: Bool = false, inboxOnly: Bool = false) {
    id = profile.id
    provider = profile.provider ?? MailProvider.detect(profile.address)
    self.source = source
    self.idleActive = idleActive
    self.inboxOnly = inboxOnly
  }

  struct Entry: Encodable {
    var time = Date()
    let release = Locations.releaseID
    let profile: String
    let provider: MailProvider
    let source: Source
    let event: Event
    let durationMs: Int64
    let idleActive: Bool?
    let inboxOnly: Bool?
    let detail: SyncDiagnostic?
    var timings: SyncTimings?
    var purgeDeleted: Int?
    var purgeTotal: Int?
    var purgeSkipped: Int?
    var purgeInFlight: Int?
  }

  func entry(_ event: Event, detail: SyncDiagnostic?) -> Entry {
    let digest = SHA256.hash(data: Data(id.uuidString.utf8))
    let key = digest.prefix(6).map { String(format: "%02x", $0) }.joined()
    let elapsed = started.duration(to: .now).components
    return Entry(profile: key, provider: provider, source: source, event: event,
      durationMs: elapsed.seconds * 1000 + elapsed.attoseconds / 1_000_000_000_000_000,
      idleActive: source == .idle ? nil : idleActive, inboxOnly: source == .idle ? nil : inboxOnly,
      detail: detail)
  }
}

extension SyncDiagnostic {
  static func classify(_ error: Error, fallback: Stage) -> Self {
    if let detail = (error as? Failure)?.diagnostic { return detail }
    if error is DecodingError { return Self(stage: .worker, reason: .invalid_response) }
    return Self(stage: fallback, reason: fallback == .login ? .credentials : .unknown)
  }
}

struct DiagnosticLog {
  let directory: URL
  var deadline: URL { directory.appendingPathComponent("until") }
  var lastRun: URL { directory.appendingPathComponent("running") }
  var output: URL { directory.appendingPathComponent("measurements.jsonl") }
  var syncEvents: URL { directory.appendingPathComponent("sync-events.jsonl") }

  func prepare() throws {
    try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
      attributes: [.posixPermissions: 0o700])
    guard try directory.resourceValues(forKeys: [.isSymbolicLinkKey]).isSymbolicLink == false else {
      throw Failure(L("theDiagnosticsFolderIsUnavailable"))
    }
  }

  func write(_ value: DiagnosticSample) throws {
    try append(value, to: output)
  }

  func write(_ value: SyncTrace.Entry) throws {
    try append(value, to: syncEvents)
  }

  private func append(_ value: some Encodable, to url: URL) throws {
    let encoder = JSONEncoder()
    encoder.dateEncodingStrategy = .iso8601
    encoder.outputFormatting = .sortedKeys
    var line = try encoder.encode(value)
    line.append(10)
    let descriptor = open(url.path, O_WRONLY | O_APPEND | O_CREAT | O_NOFOLLOW, 0o600)
    guard descriptor >= 0 else { throw Failure(L("theDiagnosticsLogIsUnavailable")) }
    let file = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
    defer { try? file.close() }
    try file.write(contentsOf: line)
  }

  func resumeDate() -> Date? {
    guard let data = try? Data(contentsOf: deadline),
          let end = try? JSONDecoder().decode(Date.self, from: data) else { return nil }
    return end
  }
}

@MainActor final class LocalDiagnostics: ObservableObject {
  @Published private(set) var end: Date?
  @Published private(set) var previousInterrupted = false
  @Published private(set) var failed = false
  private(set) var log: DiagnosticLog?
  private var timer: Timer?
  private weak var model: MailModel?
  private var awaitingRecovery = Set<UUID>()
  private var eventWriteFailed = false
  private var services = DiagnosticServices()
  private let measure: (inout DiagnosticSample) -> Void
  private var pending: DiagnosticSample?
  private var retry: Task<Void, Never>?
  private var lastActivity: DiagnosticSample.Activity?
  private var lastSyncing = false
  private var sleeping = false
  var failures = 0
  var arrivals = 0

  init(measure: @escaping (inout DiagnosticSample) -> Void = { $0.measure() }) {
    self.measure = measure
  }

  func openSession(_ model: MailModel, begin: Bool) {
    guard log == nil, model.storageReady else { return }
    self.model = model
    let dest = DiagnosticLog(directory: model.paths.root.appendingPathComponent("diagnostics", isDirectory: true))
    do {
      try dest.prepare()
      previousInterrupted = FileManager.default.fileExists(atPath: dest.lastRun.path)
      try PrivateFiles.write(Data(Locations.releaseID.utf8), to: dest.lastRun)
      log = dest
      if let date = dest.resumeDate() {
        end = date
        record(.resumed)
      }
      if end == nil && begin { start() }
      if end != nil { schedule() }
    } catch { failed = true }
  }

  func start() {
    guard end == nil, let log else { return }
    let until = Date().addingTimeInterval(48 * 3600)
    do {
      try PrivateFiles.write(JSONEncoder().encode(until), to: log.deadline)
      end = until
      failures = 0
      arrivals = 0
      awaitingRecovery.removeAll()
      eventWriteFailed = false
      record(.start)
      schedule()
    } catch { failed = true }
  }

  private func schedule() {
    timer?.invalidate()
    let tick = Timer(timeInterval: 60, repeats: true) { [weak self] _ in
      Task { @MainActor in self?.record(.sample) }
    }
    tick.tolerance = 3
    RunLoop.main.add(tick, forMode: .common)
    timer = tick
  }

  func report(_ trace: SyncTrace, _ event: SyncTrace.Event, detail: SyncDiagnostic? = nil,
              timings: SyncTimings? = nil, purge: PurgeProgress? = nil) {
    guard let end, Date() < end, let log else { return }
    if event == .syncFailed { awaitingRecovery.insert(trace.id) }
    let recovered = event == .syncSucceeded && awaitingRecovery.remove(trace.id) != nil
    do {
      var entry = trace.entry(recovered ? .syncRecovered : event, detail: detail)
      if let timings, !timings.rows.isEmpty { entry.timings = timings }
      entry.purgeDeleted = purge?.Deleted
      entry.purgeTotal = purge?.Total
      entry.purgeSkipped = purge?.Skipped
      entry.purgeInFlight = purge?.InFlight
      try log.write(entry)
    } catch {
      eventWriteFailed = true
      failed = true
    }
  }

  func activityChanged() {
    guard end != nil, !sleeping else { return }
    record(.activity)
  }

  func record(_ event: DiagnosticSample.Event) {
    guard let end, let log, let model else { return }
    let kind = Date() >= end ? DiagnosticSample.Event.finished : event
    if kind == .start || kind == .resumed { services = DiagnosticServices() }
    if kind == .sleep { sleeping = true }
    if kind == .wake || kind == .start || kind == .resumed { sleeping = false }
    let activity = DiagnosticSample.Activity.current(active: NSApp?.isActive == true && NSApp?.isHidden == false,
      sheet: model.sheet, composing: model.composing, opened: model.opened != nil)
    let syncing = !model.syncWorkers.isEmpty
    // Adjacent records delimit an interval in the *first* record's mode.
    // A second profile joining the same sync does not start a new interval.
    if kind == .activity && activity == lastActivity && syncing == lastSyncing { return }
    // Preserve event order, including quit/sleep during a pending retry.
    retry?.cancel()
    retry = nil
    if pending != nil { capture(allowRetry: false) }
    var point = DiagnosticSample(event: kind, profiles: model.prefs.profiles.count,
      idle: model.inboxNotifications.listening.count, syncing: model.syncWorkers.count,
      syncFailures: failures, arrivals: arrivals)
    point.activity = activity
    lastActivity = activity
    lastSyncing = syncing
    pending = point
    capture(allowRetry: kind == .activity || kind == .sample)
    if kind == .finished || kind == .stopped {
      timer?.invalidate()
      self.end = nil
      do { try FileManager.default.removeItem(at: log.deadline) } catch { failed = true }
    }
  }

  private func capture(allowRetry: Bool) {
    guard var point = pending, let log else { return }
    let attempt = point.childRetries.map { $0 + 1 } ?? 0
    point.childRetries = attempt
    measure(&point)
    // A just-exited PID can remain listed until Foundation reaps the worker.
    // Give it time without blocking the main thread or inventing zero usage.
    let delays = [20, 60, 150]
    if allowRetry, point.totalCPUSeconds == nil, attempt < delays.count {
      pending = point
      retry = Task { [weak self] in
        do { try await Task.sleep(for: .milliseconds(delays[attempt])) } catch { return }
        guard !Task.isCancelled else { return }
        self?.capture(allowRetry: true)
      }
      return
    }
    pending = nil
    retry = nil
    if let snapshot = services.sample() { point.include(snapshot) }
    do {
      try log.write(point)
      if failed != eventWriteFailed { failed = eventWriteFailed }
    } catch { if !failed { failed = true } }
  }

  func closeSession() {
    timer?.invalidate()
    record(.quit)
    end = nil
    if let log { try? FileManager.default.removeItem(at: log.lastRun) }
  }
}

struct DiagnosticsPanel: View {
  @EnvironmentObject private var model: MailModel
  @ViewState private var checking = false
  @ViewState private var message = ""

  var body: some View {
    VStack(alignment: .leading, spacing: 14) {
      HStack(spacing: 12) {
        Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 50, height: 50)
        VStack(alignment: .leading) {
          Text("KotLetter").font(.title2.bold())
          Text(L("versionBuild", ReleaseInfo.version, ReleaseInfo.build)).foregroundStyle(MailStyle.muted)
        }
        Spacer()
        Button(L("about")) { ReleaseInfo.showAbout() }.modifier(HandCursor())
      }
      Divider()
      ScrollView {
        VStack(alignment: .leading, spacing: 14) {
          MailUsagePanel(paths: model.paths, profiles: model.prefs.profiles)
            .id(model.prefs.profiles.map(\.id))
          Divider()
          storageCheck
          Divider()
          MeasurementPanel(diagnostics: model.diagnostics)
        }.padding(3).frame(maxWidth: .infinity, alignment: .leading)
      }
      HStack {
        Spacer()
        Button(L("done")) { model.sheet = nil }.buttonStyle(.borderedProminent).modifier(HandCursor())
          .dialogKey()
      }
    }.padding(3).frame(maxWidth: .infinity, alignment: .leading)
  }

  @ViewBuilder private var storageCheck: some View {
    Text(L("storageCheck")).font(.headline)
    Text(L("kotletterBacksUpSettingsRulesAnd"))
      .font(.callout).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
    HStack {
      Button(L("checkMailDatabases")) {
        checking = true
        message = L("checkingDatabases")
        let profiles = model.prefs.profiles, paths = model.paths
        Task {
          do {
            let n = try await Task.detached(priority: .utility) { try paths.checkDatabases(profiles) }.value
            message = n == 0 ? L("thereAreNoMailDatabasesYet") : L("databasesCheckedNoErrorsFound", n)
          } catch { message = error.localizedDescription }
          checking = false
        }
      }.disabled(checking).modifier(HandCursor()).accessibilityIdentifier("check-storage")
      Button(L("openBackups")) { NSWorkspace.shared.open(model.paths.backups) }
        .modifier(HandCursor())
    }
    if !message.isEmpty { Text(message).font(.caption) }
  }
}

private struct MailUsagePanel: View {
  let paths: Locations
  let profiles: [Profile]
  @ViewState private var rows: [MailUsage]?
  @ViewState private var refresh = 0

  private func summary(_ usage: MailUsage) -> String {
    let count = usage.messages.map { MailStyle.count($0, .email, grouped: true) } ?? L("mailUsageCountUnknown")
    let size = usage.bytes.map { $0.formatted(.byteCount(style: .file).locale(AppLanguage.current.locale)) }
      ?? L("mailUsageSizeUnknown")
    return L("mailUsageSummary", count, size)
  }

  var body: some View {
    VStack(alignment: .leading, spacing: 8) {
      HStack {
        Text(L("mailUsageTitle")).font(.headline)
        Spacer()
        Button(L("mailUsageRefresh")) { rows = nil; refresh += 1 }
          .disabled(rows == nil).modifier(HandCursor())
      }
      if let rows {
        Text(summary(.total(rows))).font(.title3.bold()).accessibilityIdentifier("mail-usage-total")
        ForEach(Array(zip(profiles, rows)), id: \.0.id) { profile, usage in
          HStack {
            Text(profile.displayName).lineLimit(1).truncationMode(.middle).help(profile.address)
            Spacer()
            Text(summary(usage)).monospacedDigit().layoutPriority(1)
          }
        }
        Text(L("mailUsageNote")).font(.callout).foregroundStyle(MailStyle.muted)
          .fixedSize(horizontal: false, vertical: true)
      } else {
        Text(L("mailUsageLoading")).foregroundStyle(MailStyle.muted)
      }
    }.task(id: refresh) {
      let ids = profiles.map(\.id), locations = paths
      let result = await Task.detached(priority: .utility) { locations.mailUsage(ids) }.value
      if !Task.isCancelled { rows = result }
    }
  }
}

private struct MeasurementPanel: View {
  @ObservedObject var diagnostics: LocalDiagnostics
  var body: some View {
    Text(L("hourMeasurement")).font(.headline)
    Text(L("everyMinuteAndWhenActivityChanges"))
      .font(.callout).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
    if diagnostics.previousInterrupted {
      Text(L("thePreviousSessionDidNotRecord")).font(.caption).foregroundStyle(.orange)
    }
    if diagnostics.failed {
      Text(L("couldNotSaveDiagnosticsCheckDisk")).foregroundStyle(.red)
    }
    if let end = diagnostics.end {
      Text(L("recordingUntil") + end.mailDate(date: .abbreviated, time: .shortened)).bold()
    }
    HStack {
      if diagnostics.end != nil {
        Button(L("stopRecording")) { diagnostics.record(.stopped) }.modifier(HandCursor())
      } else {
        Button(L("startRecording")) { diagnostics.start() }.modifier(HandCursor()).disabled(diagnostics.log == nil)
      }
      Button(L("openLog")) {
        if let log = diagnostics.log { NSWorkspace.shared.open(log.directory) }
      }.modifier(HandCursor()).disabled(diagnostics.log == nil)
    }
  }
}
