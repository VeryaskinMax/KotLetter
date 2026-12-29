import AppKit
import SwiftUI

// SwiftUI can give a sheet a fixed AppKit style even when its content
// accepts a range of sizes. Enable native edge dragging on this sheet only.
private struct SettingsSheetResize: NSViewRepresentable {
  static let minimum = NSSize(width: 780, height: 500)

  final class Anchor: NSView {
    override func viewDidMoveToWindow() {
      super.viewDidMoveToWindow()
      guard let window else { return }
      DispatchQueue.main.async { [weak window] in
        guard let window, window.isSheet else { return }
        window.styleMask.insert(.resizable)
      }
    }
    // SwiftUI resets the window limits when the sheet changes its content.
    override func viewWillStartLiveResize() {
      super.viewWillStartLiveResize()
      guard let window, window.isSheet else { return }
      window.contentMinSize = SettingsSheetResize.minimum
    }
  }
  func makeNSView(context: Context) -> Anchor { Anchor() }
  func updateNSView(_ view: Anchor, context: Context) {}
}

extension MailModel {
  // A reservation also covers folder edits, draft uploads and trash cleanup.
  // The last sync result in statuses can outlive the worker that produced it.
  func settingsActivity(_ id: UUID) -> String? {
    guard busy.contains(id) else { return nil }
    if syncWorkers[id] != nil { return L("profileSyncing") }
    if let purge = purgeProgress[id], purge.Stage != .waiting { return purge.title }
    return L("profileBusy")
  }
}

private struct ProfileActivityLabel: View {
  let text: String
  var body: some View {
    HStack(spacing: 6) {
      ProgressView().controlSize(.mini).accessibilityHidden(true)
      Text(text).font(.callout).foregroundStyle(.secondary)
    }
  }
}

struct SettingsPanel: View {
  @EnvironmentObject var m: MailModel
  @ViewState var editing: Profile?
  @ViewState private var checkOnOpen = false
  @ViewState private var replacingMissing = false
  @ViewState private var mappingOnOpen = false
  @ViewState var deleting: Profile?
  @ViewState var secret = Credentials()
  @ViewState var issue = ""
  private var tabs: [String] { [L("general"), L("mailProfiles"), L("privacy"), L("diagnostics"), L("transferToAndroid")] }
  var body: some View {
    VStack(alignment: .leading, spacing: 14) {
      HStack {
        Text(editing.map { p in m.prefs.profiles.contains(where: { $0.id == p.id }) ? L("editProfile") : L("addProfile") } ?? L("settings")).font(.title2.bold())
        Spacer()
        Button {
          if editing != nil { editing = nil } else { m.sheet = nil }
        } label: {
          Image(systemName: "xmark").mailIcon()
        }.buttonStyle(MailButtonStyle()).accessibilityLabel(L("closeSettings")).keyboardShortcut(
          .cancelAction
        ).accessibilityIdentifier(
          "done-settings")
      }
      if editing == nil {
      HStack(spacing: 17) {
        ForEach(tabs.indices, id: \.self) { i in
          Button {
            m.settingsTab = i
          } label: {
            Text(tabs[i]).font(.system(size: 13 + m.prefs.buttonSize.extra / 2, weight: .semibold))
              .padding(.vertical, 10)
              .foregroundStyle(m.settingsTab == i ? Color.accentColor : MailStyle.muted)
              .overlay(alignment: .bottom) {
                if m.settingsTab == i { Rectangle().fill(Color.accentColor).frame(height: 2) }
              }
          }.buttonStyle(MailButtonStyle()).accessibilityIdentifier("settings-tab-" + String(i))
        }
        Spacer()
      }.overlay(alignment: .bottom) { Rectangle().fill(MailStyle.line).frame(height: 1) }
      } else { Divider() }
      if m.settingsTab == 0 {
        GeneralPanel()
      } else if m.settingsTab == 2 {
        PrivacyPanel()
      } else if m.settingsTab == 3 {
        DiagnosticsPanel()
      } else if m.settingsTab == 4 {
        AndroidTransferPanel()
      } else if let p = editing {
        ProfileEditor(
          profile: p, credentials: secret, replacingMissing: replacingMissing,
          checkOnOpen: checkOnOpen, mappingOnOpen: mappingOnOpen,
          done: { editing = nil },
          saved: { editing = nil; if mappingOnOpen { m.sheet = nil } }
        ).id(p.id)
      } else {
        HStack {
          Text(L("imapAndSMTPProfiles")).font(.headline)
          if m.prefs.hasRetryableCleanup {
            Button(L("retryCleanup")) {
              do { try m.retryRemovals(); issue = "" } catch { issue = error.localizedDescription }
            }
          }
          Spacer()
          Button(L("addProfile")) {
            mappingOnOpen = false
            checkOnOpen = false
            replacingMissing = false
            secret = Credentials()
            editing = Profile()
          }.accessibilityIdentifier("add-profile")
        }
        if m.needsAttachmentApproval {
          Button(L("verifyAttachmentFolder")) {
            do { try m.requestAttachmentApproval(); issue = "" }
            catch { issue = error.localizedDescription }
          }.accessibilityIdentifier("verify-attachment-folder")
        }
        let recoveredJobs = (m.prefs.pendingRemovals ?? []).filter { $0.needsApproval }
        if m.prefs.profiles.isEmpty && (m.prefs.retainedCredentials ?? []).isEmpty && recoveredJobs.isEmpty {
          Text(L("addYourFirstProfileToSee")).foregroundStyle(.secondary)
        }
        ScrollView {
          VStack(spacing: 8) {
            if !recoveredJobs.isEmpty {
              Text(L("recoveredProfileRemovals")).font(.callout).fixedSize(horizontal: false, vertical: true)
              ForEach(recoveredJobs, id: \.id) { job in
                RecoveredRemovalRow(job: job, issue: $issue)
              }
            }
            if let refs = m.prefs.retainedCredentials, !refs.isEmpty {
              Text(L("profilesOutsideBackup")).font(.callout).fixedSize(horizontal: false, vertical: true)
              ForEach(refs) { ref in
                RetainedProfileRow(ref: ref, issue: $issue)
              }
            }
            ForEach(m.prefs.profiles) { p in
              let activity = m.settingsActivity(p.id)
              HStack(spacing: 10) {
                ServiceIcon(provider: p.provider ?? MailProvider.detect(p.address)).frame(width: 34, height: 34)
                  .background(
                    Color.accentColor.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))
                VStack(alignment: .leading, spacing: 4) {
                  Text(p.displayName).bold().help(p.address)
                  if p.displayName != p.address {
                    Text(p.address).font(.caption).foregroundStyle(MailStyle.muted)
                  }
                  if let activity {
                    ProfileActivityLabel(text: activity)
                      .accessibilityIdentifier("settings-activity-" + p.id.uuidString)
                  }
                }
                Spacer()
                Button(L("chooseFolders")) { edit(p, check: false, mapping: true) }
                  .accessibilityIdentifier("settings-folders-" + p.id.uuidString)
                if !p.configured, let status = m.statuses[p.id] { Image(systemName: "info.circle").help(status) }
                Button(L("review")) { edit(p, check: true) }
                Button {
                  edit(p, check: false)
                } label: {
                  Image(systemName: "pencil").mailIcon()
                }
                .help(L("editProfile")).accessibilityLabel(L("editProfile"))
                Button {
                  deleting = p
                } label: {
                  Image(systemName: "trash").foregroundStyle(.red).mailIcon()
                }
                .help(L("deleteProfile")).accessibilityLabel(L("deleteProfile"))
                .disabled(activity != nil)
              }.buttonStyle(MailButtonStyle(action: true)).padding(10)
                .overlay(
                  RoundedRectangle(cornerRadius: 8).strokeBorder(MailStyle.line).allowsHitTesting(
                    false)
                )
            }
          }
        }
        HStack {
          Spacer()
          Button(L("done")) { m.sheet = nil }.buttonStyle(MailControlButton(prominent: true))
            .dialogKey()
        }
        if !issue.isEmpty { Text(issue).foregroundStyle(.red) }
        if let status = m.alert { Text(status).foregroundStyle(.red) }
        Spacer()
      }
    }.padding(22).frame(
      minWidth: SettingsSheetResize.minimum.width, idealWidth: 860, maxWidth: .infinity,
      minHeight: SettingsSheetResize.minimum.height, idealHeight: 640, maxHeight: .infinity
    ).background(SettingsSheetResize().frame(width: 0, height: 0)).background(MailStyle.paper).foregroundStyle(
      MailStyle.ink
    )
    .onAppear {
      if let id = m.settingsFolderProfile {
        m.settingsFolderProfile = nil
        if let p = m.prefs.profiles.first(where: { $0.id == id }) { edit(p, check: false, mapping: true) }
      }
    }
    .modifier(AttachmentApprovalPrompt(model: m, inSettings: true))
    .alert(
      L("deleteThisProfileAndItsLocal"),
      isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }),
      presenting: deleting
    ) { p in
      Button(L("cancel"), role: .cancel) {}
      Button(L("delete"), role: .destructive) {
        do { try m.delete(p) } catch { issue = error.localizedDescription }
      }.keyboardShortcut(DialogKey.delete.shortcut).disabled(m.busy.contains(p.id))
    } message: { p in
      Text(p.address + L("deleteLabel") + DialogKey.delete.label)
    }
  }
  private func edit(_ p: Profile, check: Bool, mapping: Bool = false) {
    do {
      let entry = try m.credentialsForEditing(p)
      secret = entry.value
      replacingMissing = entry.missing
      mappingOnOpen = mapping
      checkOnOpen = check
      editing = p
    } catch { issue = error.localizedDescription }
  }

}
private struct RecoveredRemovalRow: View {
  @EnvironmentObject var model: MailModel
  let job: ProfileRemoval
  @Binding var issue: String
  @ViewState private var confirm = false
  @ViewState private var proposedStore: Data?

  var body: some View {
    HStack {
      Text(job.id.uuidString).font(.caption.monospaced()).textSelection(.enabled)
      Spacer()
      Button(L("finishProfileRemoval")) {
        do {
          proposedStore = try model.paths.currentAttachmentStoreID()
          confirm = true
        } catch { issue = error.localizedDescription }
      }
        .accessibilityIdentifier("finish-removal-" + job.id.uuidString)
        .alert(L("finishProfileRemoval"), isPresented: $confirm) {
          Button(L("cancel"), role: .cancel) {}
          Button(L("delete"), role: .destructive) {
            do { try model.confirmRecoveredRemoval(job, approving: proposedStore); issue = "" }
            catch { issue = error.localizedDescription }
          }
        } message: {
          if job.verifiedStoreID == nil {
            Text(L("confirmLegacyRemoval", job.id.uuidString, model.paths.attachments.path))
          } else {
            Text(L("confirmRecoveredRemoval", job.id.uuidString))
          }
        }
    }.buttonStyle(MailButtonStyle(action: true)).padding(8)
  }
}

private struct RetainedProfileRow: View {
  @EnvironmentObject var model: MailModel
  let ref: RetainedCredential
  @Binding var issue: String
  @ViewState private var confirmRemoval = false

  var body: some View {
    HStack {
      Text(ref.id.uuidString).font(.caption.monospaced()).textSelection(.enabled)
      Spacer()
      Button(L("restoreOffline")) {
        Task {
          do { try await model.restoreRetained(ref); issue = "" }
          catch { issue = error.localizedDescription }
        }
      }.accessibilityIdentifier("restore-retained-" + ref.id.uuidString)
      Button(L("removeSavedPassword")) { confirmRemoval = true }
        .alert(L("removeSavedPassword"), isPresented: $confirmRemoval) {
          Button(L("cancel"), role: .cancel) {}
          Button(L("delete"), role: .destructive) {
            do { try model.removeRetainedCredential(ref); issue = "" }
            catch { issue = error.localizedDescription }
          }
        } message: { Text(L("confirmRetainedRemoval", ref.id.uuidString)) }
    }.buttonStyle(MailButtonStyle(action: true)).padding(8)
  }
}

struct GeneralPanel: View {
  @EnvironmentObject var m: MailModel
  @ViewState var interval = Preferences().checkInterval
  @ViewState var instantMail = true
  @ViewState private var automaticUpdates = true
  @ViewState var size = 100
  @ViewState private var relatedSize = ""
  @ViewState private var trashDays = "0"
  @ViewState private var spamDays = "0"
  private func period(_ raw: String) -> Int? {
    guard let days = Int(raw.trimmingCharacters(in: .whitespacesAndNewlines)),
          (0...3650).contains(days) else { return nil }
    return days
  }
  private var batchSize: Int? {
    guard let n = Int(relatedSize.trimmingCharacters(in: .whitespacesAndNewlines)), n > 0 else { return nil }
    return n
  }
  @ViewState private var language = AppLanguage.current
  @ViewState var accent = "Синий"
  @ViewState private var buttonSize = MailButtonSize.regular
  @ViewState var side = 13.0
  @ViewState var list = 13.0
  @ViewState var message = 14.0
  @ViewState var issue = ""
  #if KOTLETTER_SPARKLE
  private var hasUnsavedChanges: Bool {
    let p = m.prefs
    return interval != p.checkInterval || instantMail != p.instantMail || size != p.size
      || period(trashDays) != (p.cleanup?.trashDays ?? 0) || period(spamDays) != (p.cleanup?.spamDays ?? 0)
      || batchSize != p.relatedSize || accent != p.accent || side != p.sidebar
      || list != p.list || message != p.message || automaticUpdates != m.releases.automatic
      || language != AppLanguage.current || buttonSize != p.buttonSize
  }
  #endif
  var body: some View {
    VStack(alignment: .leading) {
      ScrollView {
        VStack(alignment: .leading, spacing: 12) {
          HStack {
            Text(L("language")).font(.headline)
            ChoiceMenu(title: L("language"), choices: AppLanguage.allCases.map(\.rawValue),
                       selected: language.rawValue, label: { AppLanguage(rawValue: $0)?.name ?? $0 },
                       symbol: { _ in "globe" }, width: 170, identifier: "app-language",
                       choose: { if let next = AppLanguage(rawValue: $0) { language = next } }) {
              ChoiceCaption(text: language.name).frame(width: 136)
            }
          }
          VStack(alignment: .leading, spacing: 6) {
            HStack {
              Toggle(L("automaticReleaseCheck"), isOn: $automaticUpdates)
                .modifier(HandCursor()).accessibilityIdentifier("automatic-release-checks")
              Spacer()
              Button(L("checkForUpdates")) {
                Task { await m.releases.check(manual: true) }
              }.disabled(m.releases.status == .checking)
                .modifier(HandCursor()).accessibilityIdentifier("check-updates")
            }
            Text(L("releaseCheckPrivacy")).font(.caption).foregroundStyle(MailStyle.muted)
            switch m.releases.status {
            case .idle: EmptyView()
            case .checking:
              HStack { ProgressView().controlSize(.small); Text(L("checkingRelease")) }
            case .current:
              Text(L("releaseCurrent", ReleaseInfo.version)).foregroundStyle(MailStyle.muted)
            case .available(let version):
              UpdateButton(version: version, compact: false)
                #if KOTLETTER_SPARKLE
                .disabled(hasUnsavedChanges)
                #endif
              #if KOTLETTER_SPARKLE
              if hasUnsavedChanges {
                Text(L("saveBeforeUpdate")).font(.caption).foregroundStyle(MailStyle.muted)
              }
              #endif
            case .failed:
              Text(L("releaseCheckFailed")).foregroundStyle(.red)
            }
          }
          HStack(spacing: 16) {
            Text(L("buttonSize")).font(.headline)
            ChoiceMenu(title: L("buttonSize"), choices: MailButtonSize.allCases.map(\.rawValue),
                       selected: buttonSize.rawValue, label: { MailButtonSize(rawValue: $0)?.title ?? $0 },
                       symbol: { _ in "rectangle.and.hand.point.up.left" }, width: 190, identifier: "button-size",
                       choose: { if let size = MailButtonSize(rawValue: $0) { buttonSize = size } }) {
              ChoiceCaption(text: buttonSize.title).frame(width: 136)
            }
            HStack(spacing: 4) {
              Image(systemName: "flag").mailIcon()
              Label(L("read"), systemImage: "envelope.open").mailActionLabel().fixedSize()
            }.environment(\.mailButtonSize, buttonSize)
              .foregroundStyle(MailStyle.muted).accessibilityHidden(true)
          }.frame(maxWidth: .infinity, minHeight: MailButtonSize.large.side, alignment: .leading)
          Text(L("accentColor")).font(.headline)
          HStack {
            ForEach(["Синий", "Оранжевый", "Зелёный"], id: \.self) { name in
              Button {
                accent = name
              } label: {
                HStack(spacing: 5) {
                  Circle().fill(MailStyle.accent(name)).frame(width: 12, height: 12)
                  Text(name == "Синий" ? L("accent.blue") : name == "Зелёный" ? L("accent.green") : L("accent.orange"))
                }
                .font(.system(size: m.prefs.buttonSize.text)).padding(8).background(
                  accent == name ? MailStyle.accent(name).opacity(0.10) : MailStyle.paper,
                  in: RoundedRectangle(cornerRadius: 7)
                )
                .overlay(
                  RoundedRectangle(cornerRadius: 7).strokeBorder(
                    accent == name ? MailStyle.accent(name) : MailStyle.line))
              }.buttonStyle(MailButtonStyle())
            }
          }
          HStack {
            Text(L("messagesPerPage"))
            ChoiceMenu(title: L("messagesPerPage"), choices: ["25", "50", "100", "200"], selected: String(size),
                       symbol: { _ in "list.number" }, width: 130, choose: { if let n = Int($0) { size = n } }) {
              ChoiceCaption(text: String(size)).frame(width: 65)
            }
          }
          HStack {
            Text(L("otherMessagesFromTheSender"))
            TextField("20", text: $relatedSize)
              .frame(width: 65).monospacedDigit()
              .accessibilityLabel(L("otherMessagesPerBatch"))
              .accessibilityIdentifier("batch-size-related")
            Text(L("atATime")).foregroundStyle(MailStyle.muted)
            if batchSize == nil {
              Text(L("enterAWholeNumberGreaterThan")).font(.caption).foregroundStyle(.red)
            }
          }
          VStack(alignment: .leading, spacing: 6) {
            Text(L("cleanupTitle")).font(.headline)
            HStack {
              Text(L("cleanupSpam"))
              TextField("0", text: $spamDays).frame(width: 65).accessibilityLabel(L("cleanupSpam"))
            }
            HStack {
              Text(L("cleanupTrash"))
              TextField("0", text: $trashDays).frame(width: 65).accessibilityLabel(L("cleanupTrash"))
            }
            Text(L("cleanupHelp")).font(.caption).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
            if period(spamDays) == nil || period(trashDays) == nil {
              Text(L("cleanupRange")).font(.caption).foregroundStyle(.red)
            }
          }
          VStack(alignment: .leading, spacing: 5) {
            Toggle(L("receiveNewMailImmediately"), isOn: $instantMail)
              .modifier(HandCursor()).accessibilityIdentifier("instant-mail")
            if instantMail {
              Text(L("ifTheServerSupportsIMAPIDLE"))
                .font(.caption).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
            }
          }
          HStack {
            Text(instantMail ? L("fallbackCheckEvery") : L("checkForNewMailEvery"))
            ChoiceMenu(title: L("checkInterval"), choices: MailCheckInterval.allCases.map(\.title),
                       selected: interval.title, symbol: { _ in "clock" }, width: 180,
                       choose: { title in
                         if let choice = MailCheckInterval.allCases.first(where: { $0.title == title }) { interval = choice }
                       }) {
              ChoiceCaption(text: interval.title).frame(width: 104)
            }
          }
          GroupBox(L("fontSize")) {
            ForEach(
              [(L("sidebar"), $side), (L("messageList"), $list), (L("messageBody"), $message)], id: \.0
            ) { name, value in
              HStack {
                Text(name).frame(width: 105, alignment: .leading)
                Slider(value: value, in: 11...22, step: 1).modifier(HandCursor())
                Text(String(Int(value.wrappedValue))).monospacedDigit()
              }
            }.padding(3)
          }
          GroupBox(L("localStorage")) {
            pathRow(L("settingsAndMailDatabase"), m.paths.root, false)
            pathRow(L("attachmentsLabel"), m.paths.attachments, true)
          }
        }.padding(2)
      }
      Divider()
      if !issue.isEmpty { Text(issue).foregroundStyle(.secondary) }
      HStack {
        Spacer()
        Button(L("cancel")) { m.sheet = nil }
        Button(L("save")) {
          guard let batchSize, let trash = period(trashDays), let spam = period(spamDays) else { return }
          do {
            var prefs = m.prefs
            let intervalChanged = prefs.checkInterval != interval
            let instantChanged = prefs.instantMail != instantMail
            let pageSizeChanged = prefs.size != size
            let relatedSizeChanged = prefs.relatedSize != batchSize
            prefs.checkInterval = interval
            prefs.instantMail = instantMail
            prefs.size = size
            prefs.relatedSize = batchSize
            var policy = prefs.cleanup ?? CleanupPolicy()
            let now = Int64(Date().timeIntervalSince1970 * 1000)
            if policy.trashDays != trash { policy.trashSince = now }
            if policy.spamDays != spam { policy.spamSince = now }
            policy.trashDays = trash
            policy.spamDays = spam
            prefs.cleanup = trash == 0 && spam == 0 ? nil : policy
            prefs.accent = accent
            prefs.buttonSize = buttonSize
            prefs.sidebar = side
            prefs.list = list
            prefs.message = message
            try m.save(prefs)
            m.releases.setAutomatic(automaticUpdates)
            language.select()
            if intervalChanged { m.schedule() }
            if instantChanged { m.notificationPreferenceChanged() }
            if pageSizeChanged { m.resetSelection() }
            else if relatedSizeChanged { m.reloadRelated() }
            issue = L("settingsSaved")
          } catch { issue = error.localizedDescription }
        }.buttonStyle(MailControlButton(prominent: true)).disabled(batchSize == nil || period(trashDays) == nil || period(spamDays) == nil)
          .accessibilityIdentifier("save-general").dialogKey()
      }
    }.onAppear {
      let p = m.prefs
      interval = p.checkInterval
      automaticUpdates = m.releases.automatic
      instantMail = p.instantMail
      size = p.size
      relatedSize = String(p.relatedSize)
      trashDays = String(p.cleanup?.trashDays ?? 0)
      spamDays = String(p.cleanup?.spamDays ?? 0)
      accent = p.accent
      buttonSize = p.buttonSize
      side = p.sidebar
      list = p.list
      message = p.message
    }
  }
  func pathRow(_ title: String, _ url: URL, _ filesOnly: Bool) -> some View {
    HStack {
      VStack(alignment: .leading) {
        Text(title)
        Text(url.path).font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
      }
      Spacer()
      Button(L("choose")) {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.prompt = L("copyHere")
        if panel.runModal() == .OK, let dest = panel.url {
          do {
            guard m.busy.isEmpty && m.inFlight == 0 else {
              throw Failure(L("waitForMailOperationsToFinish"))
            }
            try m.composer.finish()
            m.paths = try m.paths.relocated(to: dest, filesOnly: filesOnly)
            issue = L("dataCopiedTheNewLocationIs")
          } catch { issue = error.localizedDescription }
        }
      }
    }.padding(4)
  }
}
private struct FolderSettings: Decodable {
  let folders: [Folder]
  let counts: [String: Int]
}

// Keep server observations separate from the editable mapping. A count change
// must never mark the profile as edited or reset a local destination.
struct ServerFolderCounts {
  var values: [String: Int] = [:]
  var pending: Set<String> = []

  func display(_ remote: String) -> String {
    if let n = values[remote] { return n.formatted(.number.locale(AppLanguage.current.locale)) }
    return pending.contains(remote) ? "…" : "—"
  }

  func summary(_ folders: [Folder]) -> String {
    let available = folders.filter(\.Selectable)
    let selected = available.filter(\.Selected)
    let known = selected.compactMap { values[$0.Remote] }
    let total = MailStyle.count(known.reduce(0, +), .email, grouped: true)
    let result: String
    if selected.contains(where: { pending.contains($0.Remote) }) {
      result = L("folderCountLoading")
    } else if known.count == selected.count {
      result = total
    } else if known.isEmpty {
      result = L("folderCountUnknown")
    } else {
      result = L("folderCountPartial", total)
    }
    return L("folderSelectionSummary", selected.count, available.count, result)
  }
}

struct ProfileEditor: View {
  @EnvironmentObject var m: MailModel
  @ViewState var profile: Profile
  @ViewState var credentials: Credentials
  var replacingMissing = false
  let checkOnOpen: Bool
  let mappingOnOpen: Bool
  let done: () -> Void, saved: () -> Void
  @StateObject private var signatureEditor = EditorHandle()
  @ViewState private var mapping: [Folder] = []
  @ViewState private var loadedMapping: [Folder]?
  @ViewState private var counts = ServerFolderCounts()
  @ViewState private var countWorker: SyncWorker?
  @ViewState private var countRevision = 0
  @ViewState private var countsRequested = false
  @ViewState private var retention: [String: FolderCacheChoice] = [:]
  @ViewState private var mappingOpen = false
  @ViewState private var saving = false
  @ViewState private var loadingFolders = false
  @ViewState var imapResult = ""
  @ViewState var smtpResult = ""
  @ViewState var issue = ""
  @ViewState var checking = false
  @ViewState private var pickedManually = false
  @ViewState private var showPassword = false
  @ViewState private var serversOpen = false
  @ViewState private var signatureOpen = false
  @ViewState private var checkedOK = false
  @ViewState private var connecting = false
  @FocusState private var editingSignature: Bool
  private var isNew: Bool { !m.prefs.profiles.contains { $0.id == profile.id } }
  private var busy: Bool { m.busy.contains(profile.id) }
  private var showsSave: Bool { checkedOK || profile.configured || (!isNew && loadedMapping != nil) }
  private var saveKey: DialogKey? {
    guard !editingSignature else { return nil }
    return mapping.contains { !$0.Selected && retention[$0.Remote] == .discard } ? .delete : .confirm
  }
  private var provider: MailProvider { profile.provider ?? .custom }
  private var valid: Bool {
    profile.address.range(of: #"^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$"#, options: .regularExpression) != nil
      && profile.imap.valid && profile.smtp.valid && !credentials.imap.login.isEmpty && !credentials.smtp.login.isEmpty
      && (credentials.grant != nil || (provider != .outlook && !credentials.imap.password.isEmpty && !credentials.smtp.password.isEmpty))
  }
  private func invalidate() {
    if !profile.configured {
      loadedMapping = nil; mapping = []; mappingOpen = false
      counts = ServerFolderCounts()
    }
    checkedOK = false
    imapResult = ""
    smtpResult = ""
    issue = ""
  }
  private func select(_ service: MailProvider, manual: Bool) {
    if manual { pickedManually = true }
    if provider != service {
      credentials = Credentials()
      profile.imap = Endpoint(port: 993)
      profile.smtp = Endpoint(port: 465)
    }
    service.apply(to: &profile, credentials: &credentials)
    credentials = credentials.editing(profile)
    invalidate()
  }
  private func server(_ key: WritableKeyPath<Profile, Endpoint>) -> Binding<Endpoint> {
    Binding(get: { profile[keyPath: key] }, set: { endpoint in
      profile[keyPath: key] = endpoint
      credentials = credentials.editing(profile)
    })
  }
  private func addressChanged(_ value: String) {
    guard value != profile.address else { return }
    profile.address = value.trimmingCharacters(in: .whitespacesAndNewlines)
    credentials.grant = nil
    if isNew && !pickedManually {
      let detected = MailProvider.detect(value)
      if detected != .custom || value.range(of: #"^[^@ ]+@[^@ ]+\.[^@ ]+$"#, options: .regularExpression) != nil {
        select(detected, manual: false)
      } else {
        if provider != .custom { select(.custom, manual: false) }
        profile.provider = nil
      }
    }
    else if provider != .custom { select(provider, manual: false) }
    invalidate()
  }
  private func field<Content: View>(_ title: String, @ViewBuilder _ content: () -> Content) -> some View {
    VStack(alignment: .leading, spacing: 5) {
      Text(title).font(.subheadline.bold())
      content().textFieldStyle(.plain).padding(.horizontal, 10).frame(height: 35)
        .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(MailStyle.line).allowsHitTesting(false))
    }
  }
  var body: some View {
    VStack(spacing: 0) {
      ScrollViewReader { reader in
      ScrollView {
       VStack(alignment: .leading, spacing: 12) {
        if !isNew || loadedMapping != nil {
          ProfileDisclosure(L("foldersToSync"), id: "folder-mapping", expanded: $mappingOpen) {
            if loadingFolders {
              ProgressView(L("fetchingFolders")).controlSize(.small)
            } else if loadedMapping != nil {
              FolderMappingFields(folders: $mapping, retention: $retention, configured: profile.configured,
                                  destinations: m.localFolders(profile.id), counts: counts)
                .task(id: countRevision) { await refreshCounts() }
                .onDisappear { countWorker?.stop(); countWorker = nil }
            }
            if !isNew {
              Button(L("refreshFromServer")) { Task { await loadFolderList(refresh: true) } }
                .buttonStyle(MailButtonStyle(action: true)).disabled(loadingFolders || busy)
            }
          }.id("mapping-top")
        }
        if replacingMissing {
          Label(L("missingAccountCredentials"), systemImage: "key")
            .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
        }
        field(L("emailAddress")) {
          TextField("name@example.com", text: Binding(get: { profile.address }, set: addressChanged))
            .accessibilityIdentifier("profile-address")
        }.disabled(replacingMissing)
        ProfileMenuField(title: L("emailProvider"), choices: MailProvider.allCases.map(\.rawValue),
          selected: profile.provider == nil && isNew ? "" : provider.rawValue,
          label: { MailProvider(rawValue: $0)?.title ?? L("detectFromAddress") },
          symbol: { $0 == "custom" ? "slider.horizontal.3" : "envelope" }, providerIcons: true, separateLast: true) {
            if let picked = MailProvider(rawValue: $0) { select(picked, manual: true) }
        }.disabled(replacingMissing)
        if provider == .custom {
          if !isNew || profile.provider != nil || pickedManually {
            ServerFields(title: L("incomingMailIMAP"), ep: server(\.imap), secret: $credentials.imap, fixedServer: replacingMissing)
            ServerFields(title: L("outgoingMailSMTP"), ep: server(\.smtp), secret: $credentials.smtp, fixedServer: replacingMissing)
          }
        } else {
          if provider == .outlook || (provider == .gmail && provider.clientID != nil) {
            Button(provider == .gmail ? L("signInWithGoogle") : L("signInWithMicrosoft")) {
              let service = provider
              connecting = true
              Task {
                defer { connecting = false }
                do {
                  credentials.grant = try await MailAuthorization().signIn(service)
                  credentials.imap.password = ""; credentials.smtp.password = ""
                } catch { issue = error.localizedDescription }
              }
            }.disabled(provider.clientID == nil)
            if provider.clientID == nil {
              Text(L("microsoftSignInWillBeAvailable"))
                .font(.caption).foregroundStyle(MailStyle.muted)
            }
          }
          if provider != .outlook && credentials.grant == nil {
            field(L("appPassword")) {
              HStack {
                let password = Binding(get: { credentials.imap.password }, set: {
                  credentials.imap.password = $0; credentials.smtp.password = $0
                })
                Group {
                  if showPassword { TextField(L("appPassword"), text: password) }
                  else { SecureField(L("appPassword"), text: password) }
                }.accessibilityIdentifier("profile-app-password")
                Button { showPassword.toggle() } label: { Image(systemName: showPassword ? "eye.slash" : "eye").mailIcon() }
                  .buttonStyle(MailButtonStyle()).accessibilityLabel(showPassword ? L("hidePassword") : L("showPassword"))
              }
            }
          }
          if let target = provider.instruction, let url = URL(string: target) {
            Link(destination: url) {
              Label(provider == .outlook ? L("howToEnableAccessInOutlook") : L("howToGetAnAppPassword"), systemImage: "arrow.up.right.square")
            }.modifier(HandCursor())
          }
          ProfileDisclosure(L("serverSettings"), id: "server-details", expanded: $serversOpen) {
            ForEach(["IMAP", "SMTP"], id: \.self) { kind in
              let endpoint = kind == "IMAP" ? profile.imap : profile.smtp
              let login = kind == "IMAP" ? credentials.imap.login : credentials.smtp.login
              Text("\(kind) · \(endpoint.host) · \(endpoint.port) · \(endpoint.security) · \(login)")
                .frame(maxWidth: .infinity, alignment: .leading).textSelection(.enabled)
            }
          }
        }
        field(L("profileName")) {
          TextField(L("leaveBlankToUseTheEmail"), text: $profile.name)
            .accessibilityIdentifier("profile-name")
        }
        Toggle(L("mirrorLocalFolderChangesOnThe"), isOn: Binding(
          get: { profile.mirrorFolderOperations == true }, set: { profile.mirrorFolderOperations = $0 }
        )).modifier(HandCursor()).accessibilityIdentifier("mirror-folders")
        ProfileDisclosure(L("emailSignature"), id: "signature-details", expanded: $signatureOpen) {
          VStack(spacing: 0) {
            EditorToolbar(editor: signatureEditor)
            Divider()
            RichEditor(draft: Binding(get: {
              Draft(body: profile.signature?.text ?? "", html: profile.signature?.html ?? "")
            }, set: { edited in
              profile.signature = MailSignature(text: edited.body, html: edited.html)
            }), handle: signatureEditor, accent: m.prefs.accent, font: m.prefs.message,
              placeholder: L("enterYourSignature"), accessibilityTitle: L("emailSignature"), focusOnOpen: false).frame(height: 100)
              .focused($editingSignature)
          }
        }

       }.padding(12)
      }.onChange(of: checkedOK) { _, passed in
        if passed && mappingOpen { reader.scrollTo("mapping-top", anchor: .top) }
      }
      }
      Divider()
      if !saving && !loadingFolders, let activity = m.settingsActivity(profile.id) {
        HStack(spacing: 8) {
          ProfileActivityLabel(text: activity)
          Text(L("profileSaveWhenIdle")).font(.callout).foregroundStyle(.secondary)
        }.frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 10).padding(.top, 8)
      }
      if checking || !imapResult.isEmpty || !smtpResult.isEmpty {
        VStack(alignment: .leading, spacing: 5) {
          Text(checking ? L("checkingConnection") : (checkedOK ? L("connectionVerified") : L("connectionCheckFailed"))).font(.headline)
          checkRow("IMAP", imapResult)
          checkRow("SMTP", smtpResult)
        }.padding(10).frame(maxWidth: .infinity, alignment: .leading)
          .background((checking ? Color.secondary : checkedOK ? Color.green : Color.red).opacity(0.10),
                      in: RoundedRectangle(cornerRadius: 8)).padding(.horizontal, 10).padding(.top, 6)
      }
      if !issue.isEmpty {
        Text(issue).foregroundStyle(.red).padding(.horizontal, 10)
      } else if !isNew, !replacingMissing, credentials.grant == nil,
                credentials.imap.password.isEmpty || credentials.smtp.password.isEmpty {
        // invalidate() clears transient check results after every edit.
        Text(L("newServerPassword")).foregroundStyle(.red).padding(.horizontal, 10)
          .accessibilityIdentifier("server-password-required")
      }
      HStack {
        Button(L("cancel"), action: done).accessibilityIdentifier("cancel-profile")
        Spacer()
        if showsSave {
          Button(L("saveProfile")) {
            guard !saving, !busy else { return }
            saving = true
            Task {
              defer { saving = false }
              do {
                let changes = loadedMapping.flatMap { original -> [Folder]? in
                  guard !profile.configured || mapping != original || !retention.isEmpty else { return nil }
                  return mapping.map { row in
                    var updated = row
                    updated.Local = row.Local.trimmingCharacters(in: .whitespacesAndNewlines)
                    if updated.Local.isEmpty && !row.Selected {
                      updated.Local = original.first(where: { $0.Remote == row.Remote })?.Local ?? row.Remote
                    }
                    return updated
                  }
                }
                let disabled = Set(mapping.filter { $0.Selectable && !$0.Selected }.map(\.Remote))
                try await m.storeProfile(profile, credentials: credentials.editing(profile), mapping: changes,
                  retention: retention.filter { disabled.contains($0.key) }, replacingMissing: replacingMissing)
                saved()
              } catch { issue = error.localizedDescription }
            }
          }.accessibilityIdentifier("confirm-folders").buttonStyle(ProfileActionStyle(primary: true))
            .disabled(busy || !valid || loadingFolders || mapping.contains { $0.Selected && $0.Local.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty })
            .dialogKey(busy ? nil : saveKey)
        }
        if !checkedOK {
          Button(L("checkConnection")) { check() }.buttonStyle(ProfileActionStyle(primary: true)).disabled(!valid)
            .accessibilityIdentifier("profile-check")
            .dialogKey(showsSave || editingSignature ? nil : .confirm)
        }
      }.buttonStyle(MailButtonStyle(action: true)).padding(10)
    }.disabled(checking || connecting || saving).interactiveDismissDisabled(saving)
      .onChange(of: credentials) { invalidate() }
      .onChange(of: profile.imap) { invalidate() }
      .onChange(of: profile.smtp) { invalidate() }
      .task {
        if replacingMissing { serversOpen = true }
        mappingOpen = mappingOnOpen
        if !isNew { await loadFolderList(refresh: false) }
        if checkOnOpen && valid { check() }
      }
  }
  private func refreshCounts() async {
    // Keep the local counts while a sync owns this profile. Opening settings
    // must not add a second IMAP sweep of the same folders.
    guard !busy else { return }
    guard profile.awaitingRecoveryResume != true || countsRequested else { return }
    countsRequested = false
    let list = mapping.filter(\.Selectable)
    guard !list.isEmpty, !Task.isCancelled else { return }
    let worker = SyncWorker()
    countWorker?.stop()
    countWorker = worker
    counts.pending = Set(list.map(\.Remote))
    defer {
      if countWorker === worker {
        // A connection failure leaves some rows without a STATUS response.
        for name in counts.pending { counts.values[name] = nil }
        counts.pending.removeAll()
        countWorker = nil
      }
    }
    do {
      var request: Request
      if let saved = m.prefs.profiles.first(where: { $0.id == profile.id }) {
        // Never send saved credentials to an edited, unverified endpoint.
        request = try await m.network("serverFolderCounts", saved)
      } else {
        request = Request(action: "serverFolderCounts")
        request.endpoint = profile.imap
        request.secret = try credentials.editing(profile).secret(smtp: false, for: profile)
      }
      request.folders = list
      try Task.checkCancellation()
      let _: Bool = try await withTaskCancellationHandler {
        try await Bridge.call(request, as: Bool.self, worker: worker, progress: { update in
          guard countWorker === worker, counts.pending.remove(update.Folder) != nil else { return }
          counts.values[update.Folder] = update.Counted ? update.Total : nil
        })
      } onCancel: { worker.stop() }
    } catch {
      // Counts are optional. Keep editing and saving available, even offline.
    }
  }
  private func loadFolderList(refresh: Bool) async {
    guard !loadingFolders, !refresh || !busy else { return }
    loadingFolders = true
    defer { loadingFolders = false }
    do {
      var list: [Folder]
      if refresh {
        list = try await m.discoverFolders(profile)
      } else {
        let settings = try await m.call(m.request("folderSettings", profile), FolderSettings.self)
        list = settings.folders
        counts.values = settings.counts
        if list.isEmpty && mappingOnOpen && !busy && !profile.configured && profile.awaitingRecoveryResume != true {
          list = try await m.discoverFolders(profile)
        }
      }
      if refresh && loadedMapping != nil {
        let edits = Dictionary(uniqueKeysWithValues: mapping.map { ($0.Remote, $0) })
        for i in list.indices {
          if let edit = edits[list[i].Remote] {
            list[i].Local = edit.Local
            list[i].Selected = list[i].Selectable && edit.Selected
          }
        }
        // Keep the original snapshot so Save also records newly discovered folders.
        mapping = list
      } else {
        loadedMapping = list
        mapping = list
      }
      countsRequested = refresh
      countRevision += 1
      issue = ""
    } catch { issue = error.localizedDescription }
  }
  private let successMessage = L("tlsAndSignInVerified")
  private func checkRow(_ name: String, _ result: String) -> some View {
    let pending = result == L("checking") || result.isEmpty
    return HStack(spacing: 7) {
      Image(systemName: pending ? "clock" : result == successMessage ? "checkmark.circle.fill" : "exclamationmark.triangle.fill")
        .foregroundStyle(pending ? Color.secondary : result == successMessage ? Color.green : Color.red)
      Text(name).bold()
      Text(result)
    }.font(.subheadline)
  }
  func check() {
    guard !checking else { return }
    if replacingMissing && !profile.acceptsReplacement(login: credentials.imap.login) {
      issue = L("addASeparateProfileToUse")
      return
    }
    invalidate()
    checking = true
    imapResult = L("checking")
    smtpResult = L("checking")
    let p = profile
    let entered = credentials.editing(p)
    Task {
      var c = entered
      do {
        if entered.grant != nil && !isNew { c = try await MailAuthorization.credentials(entered, key: p.key); if entered.grant != c.grant { credentials = c } }
      } catch {
        issue = error.localizedDescription; checking = false; return
      }
      await withTaskGroup(of: (String, String, [Folder]?).self) { group in
        for kind in ["imap", "smtp"] {
          let needsFolders = kind == "imap" && !p.configured
          var r = Request(action: needsFolders ? "checkFolders" : kind)
          r.endpoint = kind == "imap" ? p.imap : p.smtp
          do { r.secret = try c.secret(smtp: kind == "smtp", for: p) } catch {
            if kind == "imap" { imapResult = error.localizedDescription } else { smtpResult = error.localizedDescription }; continue
          }
          group.addTask {
            do {
              if needsFolders {
                let folders = try await Bridge.call(r, as: [Folder].self)
                return (kind, successMessage, folders)
              }
              let _: Bool = try await Bridge.call(r, as: Bool.self)
              return (kind, successMessage, nil)
            } catch { return (kind, error.localizedDescription, nil) }
          }
        }
        for await (kind, result, folders) in group {
          if kind == "imap" {
            imapResult = result
            if let folders {
              loadedMapping = folders; mapping = folders; countRevision += 1; mappingOpen = true
            }
          } else { smtpResult = result }
        }
      }
      checkedOK = imapResult == successMessage && smtpResult == imapResult
      checking = false
    }
  }
}
struct ServerFields: View {
  let title: String
  @Binding var ep: Endpoint
  @Binding var secret: Secret
  var fixedServer = false
  @ViewState var visible = false
  var body: some View {
    GroupBox(title) {
      VStack(alignment: .leading, spacing: 8) {
        HStack {
          TextField(L("server"), text: $ep.host)
          Text(L("port"))
          TextField(L("port"), value: $ep.port, format: .number.grouping(.never)).frame(width: 60)
          Text(L("encryption"))
          ChoiceMenu(title: L("encryption"), choices: ["TLS", "STARTTLS"], selected: ep.security,
                     symbol: { _ in "lock.shield" }, width: 160, choose: { ep.security = $0 }) {
            ChoiceCaption(text: ep.security).frame(width: 90)
          }
        }.disabled(fixedServer)
        TextField(L("username"), text: $secret.login)
        HStack {
          if visible {
            TextField(L("password"), text: $secret.password)
          } else {
            SecureField(L("password"), text: $secret.password)
          }
          Button {
            visible.toggle()
          } label: {
            Image(systemName: visible ? "eye.slash" : "eye").mailIcon()
          }.buttonStyle(MailButtonStyle()).accessibilityLabel(visible ? L("hidePassword") : L("showPassword"))
        }
      }.padding(6)
    }
  }
}
enum FolderCacheChoice { case keep, discard }

struct FolderMappingFields: View {
  @Binding var folders: [Folder]
  @Binding var retention: [String: FolderCacheChoice]
  let configured: Bool
  @ViewState private var deciding: [String] = []
  let destinations: [String]
  let counts: ServerFolderCounts
  private let countWidth: CGFloat = 100
  var body: some View {
    VStack(alignment: .leading, spacing: 10) {
      HStack {
        Toggle(
          L("selectAll"),
          isOn: Binding(
            get: {
              !folders.filter(\.Selectable).isEmpty
                && folders.filter(\.Selectable).allSatisfy(\.Selected)
            },
            set: { value in
              select(folders.filter { $0.Selectable && $0.Selected != value }.map(\.Remote), value)
            })
        ).modifier(HandCursor()).accessibilityIdentifier("all-folders")
        Spacer()
        Text(counts.summary(folders)).font(.subheadline.weight(.medium)).monospacedDigit()
          .accessibilityIdentifier("folder-count-summary").help(L("folderCountHelp"))
      }
      HStack(spacing: 16) {
        HStack {
          Text(L("serverFolder"))
          Spacer()
          Text(L("serverMessages")).frame(width: countWidth, alignment: .trailing)
            .help(L("folderCountHelp"))
        }.frame(minWidth: 0, maxWidth: .infinity)
        Text(L("localFolder")).frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
      }.font(.headline)
        VStack(alignment: .leading) {
          ForEach($folders) { $f in
            HStack(spacing: 16) {
              let depth =
                f.Delimiter.isEmpty ? 0 : f.Remote.components(separatedBy: f.Delimiter).count - 1
              if f.Selectable {
                HStack {
                  Toggle(f.Remote, isOn: Binding(get: { f.Selected }, set: { select([f.Remote], $0) }))
                    .accessibilityIdentifier("map-select-" + f.Remote).modifier(HandCursor())
                    .lineLimit(1).truncationMode(.middle).help(f.Remote).padding(.leading, CGFloat(depth) * 9)
                  Spacer(minLength: 0)
                  Text(counts.display(f.Remote)).monospacedDigit().lineLimit(1).minimumScaleFactor(0.8)
                    .frame(width: countWidth, alignment: .trailing)
                    .foregroundStyle(counts.pending.contains(f.Remote) ? MailStyle.muted : MailStyle.ink)
                    .accessibilityIdentifier("map-count-" + f.Remote)
                }.frame(minWidth: 0, maxWidth: .infinity)
                HStack(spacing: 10) {
                  TextField(L("localFolder"), text: Binding(
                    get: { folderTitle(f.Local) }, set: { f.Local = $0 })).accessibilityIdentifier("map-local-" + f.Remote)
                    .help(folderTitle(f.Local))
                  ChoiceMenu(title: L("chooseLocalFolder"), choices: destinations, selected: f.Local,
                             label: folderTitle, symbol: MailStyle.folderIcon, width: 300, choose: { f.Local = $0 }) {
                    ChoiceCaption(text: L("chooseLabel"))
                  }.frame(width: 106)
                }.frame(minWidth: 0, maxWidth: .infinity).disabled(!f.Selected)
              } else {
                Label(f.Remote, systemImage: "folder").padding(.leading, CGFloat(depth) * 9)
                  .lineLimit(1).truncationMode(.middle).help(f.Remote)
                  .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
                Text(L("container")).foregroundStyle(.secondary)
                  .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
              }
            }
            if let choice = retention[f.Remote], !f.Selected {
              Text(choice == .keep ? L("downloadedMessagesWillStayOnThis") : L("downloadedMessagesWillBeDeletedWhen"))
                .font(.caption).foregroundStyle(choice == .discard ? Color.red : MailStyle.muted)
            }
            Divider()
          }
        }
    }
    .alert(L("whatShouldHappenToDownloadedMessages"), isPresented: Binding(
      get: { !deciding.isEmpty }, set: { _ in }
    )) {
      Button(L("keepOnThisMac")) { apply(deciding, selected: false, choice: .keep); deciding = [] }
        .keyboardShortcut(.defaultAction)
      Button(L("deleteLocally"), role: .destructive) { apply(deciding, selected: false, choice: .discard); deciding = [] }
        .keyboardShortcut(DialogKey.delete.shortcut)
      Button(L("cancel"), role: .cancel) { deciding = [] }
    } message: {
      Text(deciding.joined(separator: ", ") + L("downloadedChoiceExplanation") + DialogKey.delete.label)
    }
  }

  private func select(_ names: [String], _ value: Bool) {
    if !value && configured { deciding = names }
    else { apply(names, selected: value, choice: nil) }
  }
  private func apply(_ names: [String], selected: Bool, choice: FolderCacheChoice?) {
    let affected = Set(names)
    for i in folders.indices where affected.contains(folders[i].Remote) {
      folders[i].Selected = selected
      retention[folders[i].Remote] = choice
    }
  }
}
