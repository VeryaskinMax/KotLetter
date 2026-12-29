import SwiftUI

struct MailingShortcut: View {
  @EnvironmentObject var m: MailModel
  @ObservedObject var center: MailingCenter
  var body: some View {
    if !center.jobs.values.allSatisfy(\.isEmpty) {
      let running = center.active.compactMap { center.job($0.key, $0.value) }.first
      let pending = center.jobs.values.joined().filter { $0.Sent != $0.Total }.count
      Button {
        center.selection = running?.Job
        m.sheet = .mailings
      } label: {
        VStack(spacing: 6) {
          HStack(spacing: 7) {
            Label(L("mailings"), systemImage: "envelope.stack")
            Spacer()
            if let running {
              Text("\(running.completed)/\(running.Total)").monospacedDigit().font(.caption.bold())
            } else if pending > 0 {
              Text("\(pending)").font(.caption.bold()).foregroundStyle(.tint)
            }
          }
          if let running {
            ProgressView(value: Double(running.completed), total: Double(running.Total))
              .progressViewStyle(.linear)
          }
        }.padding(.horizontal, 7).padding(.vertical, 4)
      }.buttonStyle(MailButtonStyle(action: true)).foregroundStyle(MailStyle.muted)
        .accessibilityIdentifier("open-mailings")
    }
  }
}

struct MailingReports: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.dismiss) private var dismiss
  @ObservedObject var center: MailingCenter
  @ViewState private var results: [MailingResult] = []
  @ViewState private var issue = ""
  @ViewState private var working = false
  @ViewState private var pending: PendingSent?
  private struct Removal: Identifiable {
    let profile: Profile
    let job: MailingJob
    var id: String { job.id }
  }
  @ViewState private var removal: Removal?

  private var profiles: [Profile] {
    m.prefs.profiles.filter { center.jobs[$0.id]?.isEmpty == false }
  }
  private var current: (Profile, MailingJob)? {
    for profile in profiles {
      if let key = center.selection, let job = center.job(profile.id, key) { return (profile, job) }
    }
    guard let p = profiles.first, let job = center.jobs[p.id]?.first else { return nil }
    return (p, job)
  }
  private var history: some View {
    ScrollView {
      LazyVStack(alignment: .leading, spacing: 4) {
        ForEach(profiles) { p in
          Text(p.displayName).font(.caption.bold()).foregroundStyle(MailStyle.muted)
            .lineLimit(1).padding(.horizontal, 8).padding(.top, 10)
          ForEach(center.jobs[p.id] ?? []) { job in
            Button {
              center.selection = job.id
            } label: {
              VStack(alignment: .leading, spacing: 5) {
                Text(job.displayTitle).fontWeight(.semibold).lineLimit(2)
                HStack {
                  Text(
                    Date(timeIntervalSince1970: Double(job.Created)), format: .dateTime.day().month().hour().minute())
                  Spacer()
                  if center.active[p.id] == job.id {
                    Image(systemName: "paperplane")
                  } else if job.pending > 0 {
                    Image(systemName: "pause.circle")
                  }
                  if job.Uncertain + job.Failed > 0 {
                    Image(systemName: "exclamationmark.triangle").foregroundStyle(.orange)
                  }
                  Text("\(job.Sent)/\(job.Total)").monospacedDigit()
                }.font(.caption).foregroundStyle(MailStyle.muted)
              }.frame(maxWidth: .infinity, alignment: .leading).padding(9)
                .background(
                  current?.1.id == job.id ? Color.accentColor.opacity(0.13) : .clear,
                  in: RoundedRectangle(cornerRadius: 7))
            }.buttonStyle(MailButtonStyle())
          }
        }
      }.padding(9)
    }.frame(width: 210).background(MailStyle.sidebar)
  }

  var body: some View {
    VStack(spacing: 0) {
      HStack {
        Text(L("mailings")).font(.title2.bold())
        Spacer()
        if !center.active.isEmpty {
          Text(L("sendingWillContinueAfterYouClose")).font(.caption).foregroundStyle(MailStyle.muted)
        }
        DialogButton(L("close")) { dismiss() }.keyboardShortcut(.cancelAction)
      }.padding(14)
      Divider()
      HStack(spacing: 0) {
        history
        Divider()
        if let (p, job) = current {
          detail(p, job)
            .task(id: job) {
              if lastKey != job.id {
                results = []
                issue = ""
              }
              lastKey = job.id
              var r = m.request("mailingReport", p)
              r.name = job.id
              do {
                let fresh = try await m.call(r, [MailingResult].self)
                if !Task.isCancelled { results = fresh }
              } catch { if !Task.isCancelled { issue = error.localizedDescription } }
            }
            .sheet(item: $pending) { message in
              PendingSentPanel(profile: p, messages: [message]).mailControls(accent: m.prefs.accent)
            }
        }
      }.frame(height: 430)
    }.frame(width: 790).background(MailStyle.paper)
      .sheet(item: $removal) { item in
        confirmation(item).mailControls(accent: m.prefs.accent)
      }
  }
  @ViewState private var lastKey = ""

  private func confirmation(_ item: Removal) -> some View {
    let job = item.job
    return VStack(alignment: .leading, spacing: 14) {
      Text(L("deleteFromMailingHistory", job.displayTitle)).font(.title3.bold()).lineLimit(3)
      Text(job.Sender).foregroundStyle(MailStyle.muted)
      if job.pending > 0 {
        Text(L("remainingMessagesWillNotBeSent", job.pending)).bold()
      }
      Text(
        L("theReportRecipientListAndQueued")
      )
      .fixedSize(horizontal: false, vertical: true)
      if job.Uncertain > 0 {
        Text(L("unconfirmedMessagesWillRemainUnderThe")).foregroundStyle(.orange)
      }
      Divider()
      HStack {
        DialogButton(L("cancel")) { removal = nil }.keyboardShortcut(.cancelAction)
        Spacer()
        if working { ProgressView().controlSize(.small) }
        DialogButton(L("deleteFromHistory"), primary: true, destructive: true) {
          guard !working else { return }
          working = true
          issue = ""
          Task {
            do { try await center.remove(job, profile: item.profile, in: m) } catch {
              issue = error.localizedDescription
            }
            working = false
            removal = nil
            if profiles.isEmpty { dismiss() }
          }
        }.accessibilityIdentifier("mailing-confirm-remove").dialogKey(.delete)
      }
    }.padding(20).frame(width: 475).background(MailStyle.paper)
      .disabled(working).interactiveDismissDisabled(working)
  }

  private func detail(_ p: Profile, _ job: MailingJob) -> some View {
    let running = center.active[p.id] == job.id
    let busy = center.isActive(p.id)
    return VStack(alignment: .leading, spacing: 10) {
      HStack(alignment: .top) {
        VStack(alignment: .leading, spacing: 3) {
          Text(job.displayTitle).font(.title3.bold()).lineLimit(2)
          if job.displayTitle != job.Subject {
            Text(L("subjectLabelText") + job.Subject).font(.subheadline).lineLimit(1).foregroundStyle(MailStyle.muted)
          }
        }
        Spacer()
        Button {
          removal = Removal(profile: p, job: job)
        } label: {
          Label(L("deleteFromHistory"), systemImage: "trash").foregroundStyle(.red)
            .padding(.horizontal, 5).mailActionLabel().fixedSize()
        }.buttonStyle(MailButtonStyle()).disabled(busy || working)
          .help(busy ? L("pauseThisProfileSMailingFirstLabel") : L("deleteTheReportAndQueueKeeping"))
          .accessibilityIdentifier("mailing-remove")
      }
      Text(L("fromIntervalSec", job.Sender, job.Delay)).font(.caption).foregroundStyle(MailStyle.muted)
      HStack {
        Text(L("acceptedByServerOf", job.Sent, job.Total)).font(.headline).monospacedDigit()
        Spacer()
        if job.Failed > 0 { Text(L("errors", job.Failed)).foregroundStyle(.red) }
        if job.Uncertain > 0 { Text(L("check", job.Uncertain)).foregroundStyle(.orange) }
      }
      ProgressView(value: Double(job.completed), total: Double(job.Total)).progressViewStyle(.linear)
      ScrollView {
        LazyVStack(alignment: .leading, spacing: 0) {
          ForEach(results) { item in
            resultRow(item, p, job)
            Divider()
          }
        }
      }
      if !issue.isEmpty || center.issues[job.id] != nil {
        Text(!issue.isEmpty ? issue : center.issues[job.id] ?? "").foregroundStyle(.red).font(.caption)
          .fixedSize(horizontal: false, vertical: true)
      }
      HStack {
        if working { ProgressView().controlSize(.small) }
        if running {
          Text(center.stopping.contains(p.id) ? L("finishingTheCurrentMessage") : L("queued", job.pending))
          Spacer()
          DialogButton(L("pause")) { center.pause(p.id) }.disabled(center.stopping.contains(p.id))
            .accessibilityIdentifier("mailing-pause")
        } else if job.pending > 0 {
          Text(busy ? L("anotherMailingIsRunningInThis") : L("pausedQueued", job.pending))
          Spacer()
          DialogButton(L("resume"), primary: true) { center.start(job.id, profile: p, in: m) }
            .disabled(busy || working).accessibilityIdentifier("mailing-resume")
        } else if job.Failed > 0 {
          Spacer()
          DialogButton(L("retryUnsentOnly", job.Failed), primary: true) { retry(p, job, 0) }
            .disabled(busy || working)
        } else {
          Label(
            job.Uncertain > 0 ? L("reviewUnconfirmedMessages") : L("mailingComplete"),
            systemImage: job.Uncertain > 0 ? "exclamationmark.triangle" : "checkmark.circle"
          )
          .foregroundStyle(job.Uncertain > 0 ? Color.orange : Color.green)
        }
      }.font(.subheadline)
    }.frame(maxWidth: .infinity, alignment: .leading).padding(15)
  }

  private func resultRow(_ item: MailingResult, _ p: Profile, _ job: MailingJob) -> some View {
    let sending = center.active[p.id] == job.id && center.current[p.id] == item.Pos
    return HStack(spacing: 9) {
      VStack(alignment: .leading, spacing: 3) {
        if !item.Name.isEmpty { Text(item.Name).fontWeight(.semibold) }
        Text(item.Address).font(.subheadline).textSelection(.enabled)
        if !item.Issue.isEmpty { Text(WorkerText.localized(item.Issue)).font(.caption).foregroundStyle(.red) }
      }
      Spacer(minLength: 2)
      if sending {
        ProgressView().controlSize(.small)
        Text(L("sending"))
      } else if item.State == "sent" {
        Label(L("accepted"), systemImage: "checkmark.circle").foregroundStyle(.green)
        Button(L("conversation")) { reveal(p, job, item) }.foregroundStyle(.tint).disabled(working)
      } else if item.State == "unknown" {
        Button {
          pending = m.pendingSent[p.id]?.first { $0.MID == item.Mid }
          if pending == nil { issue = L("refreshTheListOfUnconfirmedMessages") }
        } label: {
          Label(L("review"), systemImage: "exclamationmark.triangle").foregroundStyle(.orange)
        }
      } else if item.State == "failed" {
        Button(L("redo")) { retry(p, job, item.Pos) }.foregroundStyle(.tint)
          .disabled(center.isActive(p.id) || working || job.pending > 0)
          .help(job.pending > 0 ? L("finishTheQueueFirst") : L("retryThisMessage"))
      } else {
        Text(L("queuedLabel")).foregroundStyle(MailStyle.muted)
      }
    }.buttonStyle(MailButtonStyle(action: true)).padding(.vertical, 9)
  }

  private func retry(_ p: Profile, _ job: MailingJob, _ pos: Int) {
    working = true
    issue = ""
    Task {
      defer { working = false }
      do { try await center.retry(job.id, position: pos, profile: p, in: m) } catch {
        issue = error.localizedDescription
      }
    }
  }

  private func reveal(_ p: Profile, _ job: MailingJob, _ item: MailingResult) {
    working = true
    issue = ""
    Task {
      defer { working = false }
      do {
        var r = m.request("mailingMessage", p)
        r.name = job.id
        r.id = Int64(item.Pos)
        let message = try await m.call(r, Letter.self)
        guard m.sheet == .mailings, current?.1.id == job.id else { return }
        dismiss()
        if m.selected != p.id { m.choose(p, "Отправленные") }
        await m.revealRelated(message)
      } catch { issue = error.localizedDescription }
    }
  }
}
