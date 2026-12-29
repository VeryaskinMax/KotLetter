import SwiftUI

struct AndroidTransferPanel: View {
  @EnvironmentObject private var model: MailModel
  @StateObject private var session = AndroidTransferSession()
  @ViewState private var selection = AndroidTransfer.Selection()
  @ViewState private var preview: Data?

  var body: some View {
    VStack(alignment: .leading, spacing: 14) {
      switch session.stage {
      case .idle:
        choices
      case .starting, .sending, .authenticating:
        center {
          ProgressView()
          Text(L("transferConnecting"))
          cancel
        }
      case .offered:
        center {
          ProgressView()
          Text(L("transferPasswordWaiting"))
          cancel
        }
      case .requested(let accounts):
        center {
          Text(L("transferPasswordReview")).font(.title3.bold())
          ScrollView {
            VStack(spacing: 12) {
              ForEach(accounts, id: \.ref) { account in
                VStack {
                  Text(verbatim: account.address).bold()
                  Text(verbatim: "IMAP · \(account.imap.host):\(account.imap.port) · \(account.imap.login)")
                  Text(verbatim: "SMTP · \(account.smtp.host):\(account.smtp.port) · \(account.smtp.login)")
                }.font(.callout)
              }
            }
          }.frame(maxHeight: 225)
          HStack {
            cancel
            Button(L("transferPasswordApprove")) {
              session.authorize { offer, refs in
                try offer.passwordFrame(refs, profiles: model.prefs.profiles, credentials: model.credentials(for:))
              }
            }.buttonStyle(MailControlButton(prominent: true)).accessibilityIdentifier("android-transfer-password-approve")
          }
        }
      case .waiting(let image):
        HStack(spacing: 26) {
          Image(decorative: image, scale: 1).resizable().interpolation(.none).scaledToFit()
            .frame(maxWidth: 310, maxHeight: 310)
            .accessibilityLabel(L("transferQRLabel"))
          VStack(alignment: .leading, spacing: 14) {
            Text(L("transferScanTitle")).font(.title3.bold())
            Text(L("transferScanInstructions"))
            Text(L("transferValid")).foregroundStyle(MailStyle.muted)
            cancel
          }.fixedSize(horizontal: false, vertical: true)
        }.frame(maxWidth: .infinity, maxHeight: .infinity)
      case .confirm(let code):
        center {
          Text(L("transferCompare")).font(.title3.bold())
          Text(verbatim: code).font(.system(size: 36, weight: .bold, design: .monospaced))
            .accessibilityIdentifier("android-transfer-code")
          Text(L("transferCompareHelp")).foregroundStyle(MailStyle.muted)
          HStack(spacing: 14) {
            cancel
            Button(L("transferApprove"), action: approve)
              .buttonStyle(MailControlButton(prominent: true)).accessibilityIdentifier("android-transfer-approve")
          }
        }
      case .sent:
        center {
          Image(systemName: "checkmark.circle").font(.largeTitle).foregroundStyle(.green)
          Text(L("transferSent")).font(.title3.bold())
          Text(L("transferFinishPhone")).foregroundStyle(MailStyle.muted)
          Button(L("done")) { reset() }.buttonStyle(MailControlButton(prominent: true))
        }
      case .failed(let issue):
        center {
          Text(issue).foregroundStyle(.red)
          Button(L("transferBack")) { reset() }
        }
      }
    }
    .onDisappear { reset() }
    .onChange(of: selection.omittedProfiles) { _, omitted in selection.passwords.subtract(omitted) }
    .onReceive(NSWorkspace.shared.notificationCenter.publisher(for: NSWorkspace.willSleepNotification)) { _ in reset() }
    .onReceive(NSWorkspace.shared.notificationCenter.publisher(for: NSWorkspace.sessionDidResignActiveNotification)) { _ in reset() }
    .onReceive(DistributedNotificationCenter.default().publisher(for: Notification.Name("com.apple.screenIsLocked"))) { _ in reset() }
  }

  private var choices: some View {
    VStack(alignment: .leading, spacing: 12) {
      Text(L("transferChoose")).font(.headline)
      Text(L("transferPrivacy")).font(.callout).foregroundStyle(MailStyle.muted)
        .fixedSize(horizontal: false, vertical: true)
      ScrollView {
        VStack(alignment: .leading, spacing: 12) {
          Toggle(L("transferGeneral"), isOn: $selection.settings)
          ForEach(model.prefs.profiles) { p in
            Divider()
            DisclosureGroup {
              options(p).padding(.leading, 22).padding(.top, 6)
                .disabled(selection.omittedProfiles.contains(p.id))
            } label: {
              Toggle(isOn: included(p.id, in: \.omittedProfiles)) {
                HStack {
                  ServiceIcon(provider: p.provider ?? .custom).frame(width: 19, height: 19)
                  Text(p.displayName).bold()
                  if p.displayName != p.address { Text(p.address).foregroundStyle(MailStyle.muted) }
                }
              }
            }
            if !selection.omittedProfiles.contains(p.id) && p.configured && p.needsSignIn != true && p.provider != .outlook {
              Toggle(L("transferPasswordToggle"), isOn: Binding(get: {
                selection.passwords.contains(p.id)
              }, set: { enabled in
                if enabled { selection.passwords.insert(p.id) } else { selection.passwords.remove(p.id) }
              })).padding(.leading, 22)
            }
          }
        }.padding(5).frame(maxWidth: .infinity, alignment: .leading)
      }
      Divider()
      HStack {
        Text(L("transferSameNetwork")).foregroundStyle(MailStyle.muted)
        Spacer()
        Button(L("transferShowQR"), action: start)
          .buttonStyle(MailControlButton(prominent: true)).accessibilityIdentifier("android-transfer-start")
          .disabled(!selection.settings && model.prefs.profiles.allSatisfy { selection.omittedProfiles.contains($0.id) })
      }
    }
  }

  private func options(_ p: Profile) -> some View {
    VStack(alignment: .leading, spacing: 10) {
      Toggle(L("transferFolders"), isOn: included(p.id, in: \.omittedFolders))
      if !selection.omittedFolders.contains(p.id) {
        let sources = (model.remote[p.id] ?? []).filter(\.Selectable)
        if !sources.contains(where: { $0.Remote == "INBOX" && $0.Selected }) {
          Text(L("transferMissingFolders")).foregroundStyle(MailStyle.muted)
        }
        ForEach(sources) { f in
          Toggle(isOn: included(f.Remote, profile: p.id, in: \.omittedSources)) {
            Text(verbatim: f.Remote + " → " + p.displayFolder(f.Local))
            if !f.Selected { Text(L("transferUnselected")).foregroundStyle(MailStyle.muted) }
          }.disabled(f.Remote == "INBOX").padding(.leading, 22)
        }
      }
      Toggle(L("mailRules"), isOn: included(p.id, in: \.omittedRules))
      if !selection.omittedRules.contains(p.id) {
        ForEach(p.rules) { rule in
          Toggle(isOn: included(rule.id, profile: p.id, in: \.omittedConditions)) {
            Text(verbatim: rule.name + " → " + p.displayFolder(rule.target))
            if !rule.enabled { Text(L("disabled")).foregroundStyle(MailStyle.muted) }
          }.padding(.leading, 22)
        }
      }
      Toggle(L("transferBlocked", p.blocked.count), isOn: included(p.id, in: \.omittedBlocked))
    }.frame(maxWidth: .infinity, alignment: .leading)
  }

  private func included(_ id: UUID, in key: WritableKeyPath<AndroidTransfer.Selection, Set<UUID>>) -> Binding<Bool> {
    Binding(get: { !selection[keyPath: key].contains(id) }, set: { included in
      if included { selection[keyPath: key].remove(id) } else { selection[keyPath: key].insert(id) }
    })
  }

  private func included<T: Hashable>(_ item: T, profile: UUID,
                                     in key: WritableKeyPath<AndroidTransfer.Selection, [UUID: Set<T>]>) -> Binding<Bool> {
    Binding(get: { selection[keyPath: key][profile]?.contains(item) != true }, set: { included in
      if included { selection[keyPath: key][profile]?.remove(item) }
      else { selection[keyPath: key][profile, default: []].insert(item) }
    })
  }

  private func center<Content: View>(@ViewBuilder content: () -> Content) -> some View {
    VStack(spacing: 16, content: content).multilineTextAlignment(.center)
      .frame(maxWidth: 520).frame(maxWidth: .infinity, maxHeight: .infinity)
  }

  private var cancel: some View {
    Button(L("cancel")) { reset() }.accessibilityIdentifier("android-transfer-cancel")
  }

  private func reset() {
    session.cancel()
    preview = nil
    selection.passwords.removeAll()
  }

  // MailModel.remote is populated from the saved folder state and updated
  // on mapping edits. Never trigger discovery or open a mailbox for export.
  private func snapshot() throws -> Data {
    var metadata = selection
    metadata.passwords.removeAll()
    return try AndroidTransfer(preferences: model.prefs, language: .current, selection: metadata,
                               folders: model.remote, credentials: { _ in Credentials() }).encoded()
  }

  private func start() {
    do {
      preview = try snapshot()
      session.start()
    } catch { session.fail(error.localizedDescription) }
  }

  private func approve() {
    guard case .confirm = session.stage else { return }
    do {
      guard try snapshot() == preview else { throw Failure(L("transferChanged")) }
      let transfer = try AndroidTransfer(preferences: model.prefs, language: .current, selection: selection,
                                         folders: model.remote, credentials: model.credentials(for:))
      let payload = try transfer.encoded()
      guard try snapshot() == preview else { throw Failure(L("transferChanged")) }
      preview = nil
      session.approve(payload, offer: transfer)
    } catch { session.fail(error.localizedDescription) }
  }
}
