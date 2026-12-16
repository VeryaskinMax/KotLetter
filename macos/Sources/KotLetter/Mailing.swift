import Foundation
import SwiftUI

struct MailingOptions: Codable, Equatable {
  var raw = ""
  var interval = 5
  var greeting = false
  // Keep the original greeting when reopening a draft in another UI language.
  // Older drafts have no template and the worker retains their Russian greeting.
  var greetingTemplate: String?
  var title: String?
  var displayTitle: String { title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "" }
}

struct MailingRecipient: Codable, Equatable, Identifiable {
  let name, address: String
  var id: String { address.lowercased() }
}

struct MailingList {
  struct Problem: Identifiable {
    let id: Int
    let duplicate: Bool
    let value: String
  }
  let entries: [String]
  var recipients: [MailingRecipient] = []
  var problems: [Problem] = []
  var errors: Int { problems.filter { !$0.duplicate }.count }
  var valid: Bool { !recipients.isEmpty && errors == 0 }

  // Large imports can contain tens of thousands of addresses. Run the
  // existing recipient parser outside the main actor and discard stale edits.
  nonisolated static func parse(_ text: String) async -> MailingList {
    MailingList(text)
  }

  init(_ text: String) {
    entries = text.components(separatedBy: .newlines)
      .flatMap { RecipientField.split($0) }.filter { !$0.isEmpty }
    var seen = Set<String>()
    for (i, raw) in entries.enumerated() {
      if i.isMultiple(of: 256), Task.isCancelled { break }
      let entry = RecipientField.parts(raw)
      let name = entry.title == entry.address ? "" : entry.title
      let address = entry.address
      // An angle address must never hide a second pasted address in the name.
      guard !name.contains(where: { "@<>".contains($0) }),
        !address.contains(where: { ",;\"".contains($0) }),
        RecipientField.error(address, required: true) == nil
      else {
        problems.append(Problem(id: i, duplicate: false, value: raw))
        continue
      }
      guard seen.insert(address.lowercased()).inserted else {
        problems.append(Problem(id: i, duplicate: true, value: raw))
        continue
      }
      recipients.append(MailingRecipient(name: name, address: address))
    }
  }
  var normalized: String {
    recipients.map {
      $0.name.isEmpty
        ? $0.address
        : "\"" + $0.name.replacingOccurrences(of: "\"", with: "") + "\" <" + $0.address + ">"
    }.joined(separator: "\n")
  }
}

struct MailingJob: Decodable, Equatable, Identifiable {
  let Job, Sender, Subject, Title: String
  let Created, Delay, Total, Sent, Failed, Uncertain, Next: Int
  var displayTitle: String { Title.isEmpty ? Subject : Title }
  var id: String { Job }
  var completed: Int { Sent + Failed + Uncertain }
  var pending: Int { Total - completed }
}

struct MailingResult: Decodable, Identifiable {
  let Pos: Int
  let Name, Address, State, Issue, Mid: String
  var id: Int { Pos }
}

// The transport database owns all durable recipient state. A run permit is
// deliberately limited to this session. Relaunching cannot send any mail.
@MainActor final class MailingCenter: ObservableObject {
  @Published private(set) var jobs: [UUID: [MailingJob]] = [:]
  @Published private(set) var active: [UUID: String] = [:]
  @Published private(set) var current: [UUID: Int] = [:]
  @Published private(set) var issues: [String: String] = [:]
  @Published private(set) var stopping = Set<UUID>()
  @Published var selection: String?
  private var tasks: [UUID: Task<Void, Never>] = [:]
  private var removing = Set<String>()
  private var versions: [UUID: Int] = [:]
  private var nextAllowed: [UUID: ContinuousClock.Instant] = [:]

  func isActive(_ id: UUID) -> Bool { active[id] != nil }
  func job(_ profile: UUID, _ key: String) -> MailingJob? { jobs[profile]?.first { $0.Job == key } }
  func forget(_ id: UUID) {
    versions[id, default: 0] += 1
    jobs[id] = nil
    nextAllowed[id] = nil
  }

  @discardableResult
  func reload(_ p: Profile, in model: MailModel) async -> Bool {
    versions[p.id, default: 0] += 1
    let version = versions[p.id]
    do {
      let list = try await model.call(model.request("mailings", p), [MailingJob].self)
      guard versions[p.id] == version else { return false }
      for updated in list where updated.Uncertain < (job(p.id, updated.Job)?.Uncertain ?? 0) {
        issues[updated.Job] = nil
      }
      jobs[p.id] = list
      return true
    } catch {
      model.alert = L("couldNotRefreshMailingReports") + error.localizedDescription
      return false
    }
  }

  func enqueue(_ draft: Draft, key: String, profile p: Profile, in model: MailModel) async throws {
    guard let options = draft.mailing, p.address == draft.from, p.id == model.selected,
      model.draftKey == key, model.draft == draft, model.composing, draft.parent.isEmpty,
      draft.cc.isEmpty, draft.to.isEmpty, draft.forwardSource == nil, !isActive(p.id)
    else { throw Failure(L("checkTheProfileAndWaitFor")) }
    let list = await MailingList.parse(options.raw)
    try Task.checkCancellation()
    guard model.selected == p.id, model.draftKey == key, model.draft == draft, model.composing, !isActive(p.id)
    else { throw Failure(L("openTheDraftAndReviewThe")) }
    guard list.valid else { throw Failure(L("checkTheRecipientList")) }
    try model.persistDraft()
    let digest = try draft.submissionDigest()
    var request = model.request("createMailing", p)
    request.draft = draft
    request.name = key
    request.target = p.address
    request.recipients = list.recipients
    do {
      guard try await model.call(request, Bool.self) else { throw Failure(L("theMailingWasNotSaved")) }
    } catch {
      await reload(p, in: model)
      throw error
    }
    model.finishSentDraft(p, key: key, digest: digest)
    if model.folder == "Черновики", model.selected == p.id { await model.reloadDrafts(p) }
    guard await reload(p, in: model) else { return }
    start(key, profile: p, in: model)
  }

  func pause(_ id: UUID) {
    guard isActive(id) else { return }
    stopping.insert(id)
    // Interrupt the delay, never terminate a live SMTP transaction.
    tasks[id]?.cancel()
  }

  func retry(_ key: String, position: Int, profile p: Profile, in model: MailModel) async throws {
    guard !isActive(p.id), !removing.contains(key) else { return }
    var r = model.request("mailingRetry", p)
    r.name = key
    r.id = Int64(position)
    guard try await model.call(r, Bool.self), await reload(p, in: model) else { return }
    start(key, profile: p, in: model)
  }

  func remove(_ summary: MailingJob, profile p: Profile, in model: MailModel) async throws {
    let key = summary.id
    guard !isActive(p.id), job(p.id, key) == summary, removing.insert(key).inserted else {
      throw Failure(L("stopTheMailingAndCheckIts"))
    }
    defer { removing.remove(key) }
    var request = model.request("removeMailing", p)
    request.name = key
    request.target = summary.Sender
    request.size = summary.pending
    request.id = Int64(summary.Uncertain)
    do {
      guard try await model.call(request, Bool.self) else { throw Failure(L("couldNotDeleteTheMailing")) }
    } catch {
      await reload(p, in: model)
      throw error
    }
    versions[p.id, default: 0] += 1
    jobs[p.id]?.removeAll { $0.id == key }
    issues[key] = nil
    if selection == key { selection = jobs[p.id]?.first?.id }
  }

  func start(_ key: String, profile p: Profile, in model: MailModel) {
    guard !isActive(p.id), !removing.contains(key), let summary = job(p.id, key), summary.Next > 0 else { return }
    guard summary.Sender == p.address else {
      issues[key] = L("theSenderSAddressHasChangedLabel")
      return
    }
    issues[key] = nil
    active[p.id] = key
    tasks[p.id] = Task {
      await run(key, p, model)
      current[p.id] = nil
      stopping.remove(p.id)
      active[p.id] = nil
      tasks[p.id] = nil
      if let job = job(p.id, key), job.Sent == job.Total {
        model.sentNoticeText =
          L("mailingCompleteServerAccepted") + MailStyle.count(job.Sent, .email)
        model.sentNotice = UUID()
      }
      if let fresh = model.prefs.profiles.first(where: { $0.id == p.id }), fresh.syncPaused != true {
        model.requestSync(fresh, source: .afterSend)
      }
    }
  }

  private func run(_ key: String, _ p: Profile, _ model: MailModel) async {
    func matches() -> Bool {
      guard let fresh = model.prefs.profiles.first(where: { $0.id == p.id }) else { return false }
      return fresh.address == p.address && fresh.key == p.key && fresh.smtp == p.smtp
    }
    while !Task.isCancelled, let before = job(p.id, key), before.Next > 0 {
      if let until = nextAllowed[p.id] {
        do { try await Task.sleep(until: until, clock: .continuous) } catch { return }
      }
      guard !Task.isCancelled, matches() else { return }
      var failure: String?
      do {
        var request = try await model.network("sendMailing", p)
        guard !Task.isCancelled, matches(), request.root == model.paths.root.path else { return }
        request.name = key
        request.id = Int64(before.Next)
        request.target = before.Sender
        current[p.id] = before.Next
        guard try await model.call(request, Bool.self) else { throw Failure(L("checkTheSendingStatus")) }
      } catch { failure = error.localizedDescription }
      nextAllowed[p.id] = ContinuousClock.now.advanced(by: .seconds(before.Delay))
      guard await reload(p, in: model), let after = job(p.id, key) else { return }
      current[p.id] = nil
      if after.Uncertain > before.Uncertain { await model.reloadPendingSent(p) }
      if let failure {
        issues[key] =
          after.Uncertain > before.Uncertain
          ? L("checkTheSendingStatusUnconfirmedMessages")
          : failure
        return
      }
      if model.selected == p.id && model.folder == "Отправленные" { await model.refresh() }
    }
  }
}
