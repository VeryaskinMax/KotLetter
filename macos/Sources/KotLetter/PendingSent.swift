import CryptoKit
import SwiftUI

struct PendingSent: Decodable, Identifiable {
  let ID, Date: Int64
  let MID, Subject, To, CC, DraftKey, DraftDigest: String
  var id: String { MID }
}

extension Draft {
  func submissionDigest() throws -> String {
    let encoder = JSONEncoder()
    encoder.outputFormatting = .sortedKeys
    return Data(SHA256.hash(data: try encoder.encode(self))).base64EncodedString()
  }
}

extension MailModel {
  // Reserve the confirmed draft, not the profile. SMTP uses its own worker;
  // only filing the accepted copy in IMAP may need to wait for a refresh.
  func submitSavedDraft(_ message: Draft, key: String, profile p: Profile) async throws {
    let url = draftURL(p, key)
    guard message.from == p.address, message.mailing == nil else {
      throw Failure(L("theSenderSAddressHasChanged"))
    }
    guard pendingSent[p.id]?.contains(where: { $0.DraftKey == key }) != true,
          sendingDrafts.insert(url).inserted else { throw Failure(L("waitForSendingToFinish")) }
    defer { sendingDrafts.remove(url) }
    let digest = try message.submissionDigest()
    var r = try await network("send", p)
    r.draft = message
    r.draftKey = key
    r.draftDigest = digest
    guard try await call(r, Bool.self) else { throw Failure(L("sendingCouldNotBeConfirmed")) }
    sentNoticeText = L("messageSentSuccessfully")
    sentNotice = UUID()
    finishSentDraft(p, key: key, digest: digest)
    if !busy.contains(p.id) { statuses[p.id] = L("messageSentACopyWasSaved") }
    requestSync(p, source: .afterSend)
    if selected == p.id { await refresh() }
  }

  func reloadPendingSent(_ p: Profile) async {
    pendingSentRevision[p.id, default: 0] += 1
    let revision = pendingSentRevision[p.id]
    let active = sendingDrafts
    do {
      let pending = try await call(request("pendingSent", p), [PendingSent].self)
      guard revision == pendingSentRevision[p.id] else { return }
      // A live SMTP attempt also has a stage-zero record. Only offer
      // recovery after the originating task has reported a failure.
      let messages = pending.filter {
        let url = draftURL(p, $0.DraftKey)
        return !active.contains(url) && !sendingDrafts.contains(url)
      }
      if !messages.isEmpty || pendingSent[p.id] != nil {
        pendingSent[p.id] = messages.isEmpty ? nil : messages
      }
    } catch { statuses[p.id] = L("couldNotCheckTheSendingStatus") }
  }

  // A reply uses its parent's local ID as its filename. It may now contain a
  // newer reply, so neither the key nor the subject alone permit removal.
  func finishSentDraft(_ p: Profile, key: String, digest: String) {
    guard !digest.isEmpty, key.range(of: #"^[a-zA-Z0-9-]{1,64}$"#, options: .regularExpression) != nil else { return }
    let url = draftURL(p, key)
    let editing = draftProfile?.id == p.id && composing && draftKey == key
    do {
      if editing { try composer.finish() }
      guard FileManager.default.fileExists(atPath: url.path) else { return }
      let saved = try JSONDecoder().decode(Draft.self, from: Data(contentsOf: url))
      guard (!editing || saved == draft), try saved.submissionDigest() == digest else { return }
      try FileManager.default.removeItem(at: url)
      if editing { composing = false }
      refreshDraftFiles(p)
    } catch {
      alert = L("messageSentCheckTheSavedDraft")
    }
  }

  func reviewSubmission(_ message: PendingSent, profile p: Profile, sent: Bool?) async throws -> Bool {
    await acquireFolderEdit(p.id)
    defer { finishProfileOperation(p.id) }
    guard let current = prefs.profiles.first(where: { $0.id == p.id }), current.key == p.key,
      current.imap == p.imap, current.address == p.address else {
      throw Failure(L("profileSettingsHaveChangedReopenThe"))
    }
    var r: Request
    if sent == nil { r = try await network("checkPendingSent", current) }
    else { r = request("resolvePendingSent", current) }
    r.id = message.ID
    r.name = message.MID
    guard let sent else { return try await call(r, Bool.self) }
    r.target = sent ? "sent" : "notSent"
    do {
      guard try await call(r, Bool.self) else { throw Failure(L("couldNotSaveYourChoice")) }
    } catch {
      await reloadPendingSent(current)
      throw error
    }
    if sent {
      finishSentDraft(current, key: message.DraftKey, digest: message.DraftDigest)
      if selected == p.id { await refresh() }
      requestSync(current)
    }
    await reloadPendingSent(current)
    if message.DraftKey.hasPrefix("mail-") { await mailings.reload(current, in: self) }
    return true
  }
}

struct PendingSentIndicator: View {
  @EnvironmentObject var m: MailModel
  let profile: Profile
  var draftKey: String?
  @ViewState private var show = false

  var body: some View {
    if let messages = m.pendingSent[profile.id]?.filter({ draftKey == nil || $0.DraftKey == draftKey }), !messages.isEmpty {
      Button { show = true } label: {
        HStack(spacing: 5) {
          Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
          Text(L("sendingUnconfirmed")).fontWeight(.semibold)
            .fixedSize(horizontal: false, vertical: true)
          if messages.count > 1 { Text("\(messages.count)").font(.caption.bold()) }
          Image(systemName: "chevron.right").font(.system(size: m.prefs.buttonSize.text - 2))
        }.padding(7).mailActionLabel().background(.orange.opacity(0.13), in: RoundedRectangle(cornerRadius: 7))
      }.buttonStyle(MailButtonStyle()).padding(.horizontal, 4)
        .help(L("checkDeliveryWithoutResending"))
        .accessibilityIdentifier("pending-sent")
        .sheet(isPresented: $show) {
          PendingSentPanel(profile: profile, messages: messages)
            .mailControls(accent: m.prefs.accent)
        }
    }
  }
}

struct PendingSentPanel: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.dismiss) private var dismiss
  let profile: Profile
  let messages: [PendingSent]
  @ViewState private var working = false
  @ViewState private var results: [String: String] = [:]
  @ViewState private var confirm: PendingSent?
  @ViewState private var sent = false

  var body: some View {
    VStack(alignment: .leading, spacing: 12) {
      HStack {
        Text(L("sendingUnconfirmed")).font(.title3.bold())
        Spacer()
        DialogButton(L("close")) { dismiss() }.dialogKey(messages.count == 1 ? nil : .confirm)
      }
      Text(profile.address).font(.subheadline).foregroundStyle(MailStyle.muted)
      Text(L("theMessageMayHaveReachedThe"))
        .fixedSize(horizontal: false, vertical: true)
      Divider()
      ScrollView {
        VStack(alignment: .leading, spacing: 14) {
          ForEach(messages) { message in
            VStack(alignment: .leading, spacing: 6) {
              Text(message.Subject.isEmpty ? L("noSubject") : message.Subject).font(.headline)
              if message.Date > 0 {
                Text(Date(timeIntervalSince1970: TimeInterval(message.Date)).mailDate(date: .long, time: .standard))
                  .font(.caption).foregroundStyle(MailStyle.muted)
              }
              Text(L("toLabel") + message.To).textSelection(.enabled)
              if !message.CC.isEmpty { Text(L("ccLabel") + message.CC).textSelection(.enabled) }
              if let result = results[message.id] { Text(result).foregroundStyle(MailStyle.muted) }
              HStack {
                DialogButton(L("checkServer"), primary: true) { review(message, sent: nil) }
                  .dialogKey(messages.count == 1 ? .confirm : nil)
                DialogButton(L("sent")) { sent = true; confirm = message }
                DialogButton(L("delivery.notSent")) { sent = false; confirm = message }
              }.padding(.top, 4)
            }.frame(maxWidth: .infinity, alignment: .leading)
            Divider()
          }
        }
      }.frame(height: messages.count == 1 ? 206 : 330)
      if working { ProgressView().controlSize(.small) }
    }.padding(20).frame(width: 560).background(MailStyle.paper)
      .disabled(working).interactiveDismissDisabled(working)
      .onExitCommand { if !working { dismiss() } }
      .alert(sent ? L("markThisMessageAsSent") : L("markThisMessageAsNotSent"),
        isPresented: Binding(get: { confirm != nil }, set: { if !$0 { confirm = nil } }),
        presenting: confirm
      ) { message in
        Button(L("cancel"), role: .cancel) {}
        Button(L("confirm")) { review(message, sent: sent) }
          .keyboardShortcut(.defaultAction)
      } message: { message in
        Text(L("quotedTitle", message.Subject) + "\n" + (sent
          ? L("theMessageWillAppearInSent")
          : L("theQueuedCopyWillBeDeleted")) + L("confirmEnter"))
      }
  }

  private func review(_ message: PendingSent, sent: Bool?) {
    guard !working else { return }
    working = true
    Task {
      defer { working = false }
      do {
        let found = try await m.reviewSubmission(message, profile: profile, sent: sent)
        if sent != nil {
          if messages.count == 1 { dismiss() }
        } else {
          results[message.id] = found
            ? L("foundACopyInSentYou")
            : L("noCopyFoundTheServerMay")
        }
      } catch { results[message.id] = error.localizedDescription }
    }
  }
}
