import Foundation
import Observation

struct IdleBackoff {
  private static let delays = [2, 4, 8, 15, 30, 60]
  private var step = 0
  private var shortSessions = 0
  private let isYandex: Bool
  private var connectedAt: ContinuousClock.Instant?

  init(host: String = "") {
    let name = host.lowercased()
    isYandex = ["imap.yandex.ru", "imap.yandex.com", "imap.ya.ru"].contains(
      name.hasSuffix(".") ? String(name.dropLast()) : name)
  }

  mutating func ready(at now: ContinuousClock.Instant = .now) {
    connectedAt = now
  }

  mutating func disconnected(_ error: SyncDiagnostic, at now: ContinuousClock.Instant = .now) -> Int? {
    defer { connectedAt = nil }
    guard [.disconnected, .timeout, .session, .connection].contains(error.reason),
      !(error.reason == .session && error.stage == .login) else { return nil }
    // Measure uninterrupted listening, not time spent waiting for the next attempt.
    if let connectedAt, now - connectedAt >= .seconds(isYandex ? 30 : 60) {
      step = 0
      shortSessions = 0
      return 1
    }
    // Repeated short but established sessions are not a continuous outage.
    // A failed handshake or immediate disconnect still climbs the normal ladder.
    if isYandex, let connectedAt, now - connectedAt >= .seconds(5) {
      step = 0
      let delay = min(5, Self.delays[shortSessions])
      shortSessions = min(2, shortSessions + 1)
      return delay
    }
    let delay = Self.delays[step]
    step = min(step + 1, Self.delays.count - 1)
    return delay
  }
}

// One read-only process per selected INBOX. It never acquires the profile's
// writer reservation and does not keep a second copy of the account in settings.
@MainActor @Observable final class InboxNotifications {
  enum Poll { case full, skip, deferred, inbox }
  private let recoveryWindow: Duration
  init(recoveryWindow: Duration = .seconds(5)) { self.recoveryWindow = recoveryWindow }

  private final class Stream {
    let worker = SyncWorker()
    var nextCheck = ContinuousClock.now + .seconds(300)
    var cursor: InboxCursor
    var backoff = IdleBackoff()
    var reconnect: Task<Void, Never>?
    var fallbackAt: ContinuousClock.Instant?
    var deferredPoll: Task<Void, Never>?
    func cancelPoll() {
      deferredPoll?.cancel()
      deferredPoll = nil
    }
    var watch = Request(action: "watchInbox")
    init(_ cursor: InboxCursor) { self.cursor = cursor }
    deinit { deferredPoll?.cancel(); reconnect?.cancel(); worker.stop() }
  }
  @ObservationIgnored private var streams: [UUID: Stream] = [:]
  @ObservationIgnored private var unsupported = Set<UUID>()
  @ObservationIgnored private var retry: [UUID: (after: ContinuousClock.Instant, delay: Int)] = [:]
  private(set) var listening = Set<UUID>()

  // Only delay a tick that actually falls inside the recovery window. Never
  // move the full reconciliation deadline on a reconnect or an INBOX check.
  func poll(_ id: UUID, now: ContinuousClock.Instant = .now, full: Bool = false,
            fallback: @escaping @MainActor () -> Void) -> Poll {
    guard let stream = streams[id] else { return .full }
    if full || now >= stream.nextCheck {
      stream.cancelPoll()
      return .full
    }
    if listening.contains(id) { return .skip }
    guard let deadline = stream.fallbackAt, now < deadline else {
      stream.cancelPoll()
      return .inbox
    }
    guard stream.deferredPoll == nil else { return .skip }
    stream.deferredPoll = Task { [weak self, weak stream] in
      do { try await Task.sleep(until: deadline, clock: .continuous) } catch { return }
      guard !Task.isCancelled, let self, let stream, self.streams[id] === stream,
            !self.listening.contains(id) else { return }
      stream.deferredPoll = nil
      fallback()
    }
    return .deferred
  }

  func stop(_ id: UUID) {
    let stream = streams.removeValue(forKey: id)
    stream?.cancelPoll()
    stream?.reconnect?.cancel()
    stream?.worker.stop()
    listening.remove(id)
    unsupported.remove(id)
    retry[id] = nil
  }

  func stopAll() {
    for id in Array(streams.keys) { stop(id) }
    unsupported.removeAll()
    retry.removeAll()
  }

  func updateCursor(_ id: UUID, _ cursor: InboxCursor?) {
    if let cursor, cursor.Valid != 0, let stream = streams[id] {
      stream.cursor = cursor
      stream.cancelPoll()
    }
  }

  func afterFullCheck(_ id: UUID, request: Request, cursor: InboxCursor?,
                      report: @escaping @MainActor (SyncTrace.Event, SyncDiagnostic?) -> Void = { _, _ in },
                      changed: @escaping @MainActor () -> Void) {
    guard let cursor, cursor.Valid != 0 else { stop(id); return }
    if let stream = streams[id] {
      stream.cancelPoll()
      stream.cursor = cursor
      stream.watch.endpoint = request.endpoint
      stream.watch.secret = request.secret
      stream.nextCheck = .now + .seconds(300)
      return
    }
    guard !unsupported.contains(id), retry[id].map({ $0.after <= .now }) ?? true else { return }
    let stream = Stream(cursor)
    stream.backoff = IdleBackoff(host: request.endpoint?.host ?? "")
    stream.fallbackAt = .now + recoveryWindow
    streams[id] = stream
    // Reuse the credentials of the successful check. Do not query Keychain
    // again or forward rules, drafts, labels or any message content.
    stream.watch.endpoint = request.endpoint
    stream.watch.secret = request.secret
    listen(id, stream: stream, report: report, changed: changed)
  }

  private func listen(_ id: UUID, stream: Stream,
                      report: @escaping @MainActor (SyncTrace.Event, SyncDiagnostic?) -> Void,
                      changed: @escaping @MainActor () -> Void) {
    let worker = stream.worker
    var watch = stream.watch
    watch.inbox = stream.cursor
    Task { [weak self, weak stream] in
      let supported: Bool?
      var detail: SyncDiagnostic?
      do {
        supported = try await Bridge.call(watch, as: Bool.self, worker: worker, progress: { [weak self, weak stream] event in
          guard let self, let stream, self.streams[id] === stream else { return }
          if event.InboxReady == true {
            stream.cancelPoll()
            stream.fallbackAt = nil
            if self.listening.contains(id) {
              report(.idleRenewed, nil)
            } else {
              stream.backoff.ready()
              self.listening.insert(id)
              report(.idleReady, nil)
            }
            self.retry[id] = nil
          }
          if event.InboxChanged == true {
            report(.idleChange, nil)
            changed()
          }
        })
      } catch {
        supported = nil
        detail = .classify(error, fallback: .idle)
      }
      // Ignore expected termination on pause, sleep or a profile change.
      guard let self, let stream, self.streams[id] === stream else { return }
      self.listening.remove(id)
      if supported == false {
        report(.idleUnsupported, nil)
        self.unsupported.insert(id)
      } else {
        let delay = detail.flatMap { stream.backoff.disconnected($0) }
        detail?.retryDelaySeconds = delay
        report(.idleFailed, detail)
        guard self.streams[id] === stream else { return }
        if let delay {
          // Failed retries belong to the same outage and cannot extend it.
          if stream.fallbackAt == nil { stream.fallbackAt = .now + self.recoveryWindow }
          stream.reconnect = Task { [weak self, weak stream] in
            do { try await Task.sleep(for: .seconds(delay)) } catch { return }
            guard let self, let stream, self.streams[id] === stream else { return }
            stream.reconnect = nil
            report(.idleRetry, nil)
            self.listen(id, stream: stream, report: report, changed: changed)
          }
          return
        }
        // Authentication and policy failures need a fresh successful check.
        let cooldown = min(300, (self.retry[id]?.delay ?? 5) * 2)
        self.retry[id] = (.now + .seconds(cooldown), cooldown)
      }
      self.streams[id] = nil
    }
  }
}
