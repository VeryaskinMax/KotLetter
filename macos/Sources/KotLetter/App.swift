import AppKit
import Combine
import SwiftUI

@MainActor final class MailAppDelegate: NSObject, NSApplicationDelegate {
  private weak var mailModel: MailModel?
  private var releaseChecks: Task<Void, Never>?

  func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
    false
  }

  // SwiftUI recreates the window's tasks on Dock reopen. Start mail only once,
  // and keep sleep, wake and quit handling active even without a window.
  func startMail(_ model: MailModel) {
    guard mailModel == nil else { return }
    mailModel = model
    let center = NSWorkspace.shared.notificationCenter
    center.addObserver(self, selector: #selector(willSleep), name: NSWorkspace.willSleepNotification, object: nil)
    center.addObserver(self, selector: #selector(didWake), name: NSWorkspace.didWakeNotification, object: nil)
    Task { await model.start() }
    releaseChecks = Task {
      // Storage may become available later after a retry or recovery.
      for await ready in model.$storageReady.values where ready {
        model.diagnostics.openSession(model, begin: CommandLine.arguments.contains("--measure-48h"))
        break
      }
      while !Task.isCancelled {
        await model.releases.check(manual: false)
        do { try await Task.sleep(for: .seconds(3600)) } catch { return }
      }
    }
  }

  @objc private func willSleep(_ notification: Notification) {
    mailModel?.diagnostics.record(.sleep)
    mailModel?.suspendNotifications()
  }

  @objc private func didWake(_ notification: Notification) {
    mailModel?.resumeNotifications()
    mailModel?.diagnostics.record(.wake)
  }

  func applicationDidBecomeActive(_ notification: Notification) {
    mailModel?.diagnostics.activityChanged()
  }

  func applicationDidResignActive(_ notification: Notification) {
    mailModel?.diagnostics.activityChanged()
  }

  func applicationWillTerminate(_ notification: Notification) {
    releaseChecks?.cancel()
    mailModel?.diagnostics.closeSession()
    mailModel?.suspendNotifications()
    mailModel?.finishDraftEdits()
  }

  #if KOTLETTER_SPARKLE
  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    guard let mailModel, mailModel.releases.installing else { return .terminateNow }
    return mailModel.prepareForUpdate() ? .terminateNow : .terminateCancel
  }
  #endif

  func applicationDidFinishLaunching(_ notification: Notification) {
    guard let url = Bundle.main.url(forResource: "KotLetter", withExtension: "icns"),
      let icon = NSImage(contentsOf: url) else { return }
    NSApp.applicationIconImage = icon
    let tile = NSApp.dockTile
    let view = NSImageView(frame: NSRect(origin: .zero, size: tile.size))
    view.image = icon
    view.imageScaling = .scaleProportionallyUpOrDown
    tile.contentView = view
    tile.display()
  }
}

#if !UI_TEST_HOST
  @main struct KotLetterApp: App {
    @NSApplicationDelegateAdaptor(MailAppDelegate.self) private var appDelegate
    @StateObject private var model = MailModel(deferStorage: true)
    var body: some Scene {
      Window("KotLetter", id: "mail") {
        StorageStartupView(model: model)
          .onAppear { appDelegate.startMail(model) }
          .background(MailWindowLifecycle(model: model))
          .environment(\.locale, AppLanguage.current.locale)
          .frame(minWidth: 900, minHeight: 580)
      }.defaultSize(width: 1170, height: 750)
        .commands { MailCommands(model: model) }
    }
  }

  @MainActor private struct MailCommands: Commands {
    @ObservedObject var model: MailModel
    @Environment(\.openWindow) private var openWindow

    private func showSettings() {
      openWindow(id: "mail")
      model.settingsTab = 0
      model.sheet = .settings
    }

    var body: some Commands {
      CommandGroup(replacing: .appInfo) {
        Button(L("aboutKotLetter")) { ReleaseInfo.showAbout() }
        Button(L("checkForUpdates")) {
          showSettings()
          Task { await model.releases.check(manual: true) }
        }.disabled(!model.storageReady || model.sheet != nil)
      }
      CommandGroup(replacing: .appSettings) {
        Button(L("settingsLabel")) { showSettings() }.keyboardShortcut(",")
      }
    }
  }
#endif
struct Workspace: View {
  private static let logo = Bundle.main.image(forResource: "kotletter")
  @EnvironmentObject var m: MailModel
  @ViewState private var collapsed = Set<String>()
  @ViewState private var hoveredProfile: UUID?
  @ViewState private var renamingFolder: String?
  @ViewState private var renamed = ""
  @ViewState private var removingFolder: FolderRemovalPrompt?
  @ViewState private var sidebarMenu: SidebarMenu?
  @ViewState private var labelEdit: LabelEdit?
  @ViewState private var draggingWidth: CGFloat?
  private var buttons: MailButtonSize { m.prefs.buttonSize }
  private var sidebarWidth: CGFloat { min(420, max(180, draggingWidth ?? m.prefs.sidebarWidth ?? 246)) }
  @ViewState private var draggingListWidth: CGFloat?
  @FocusState private var searchFocus: Bool
  var body: some View {
    VStack(spacing: 0) {
      HStack(spacing: 0) {
        HStack(spacing: 10) {
          if let image = Self.logo {
            Image(nsImage: image).resizable().frame(width: 36, height: 36)
          }
          Text("KotLetter").font(.system(size: 21, weight: .heavy))
        }.padding(.leading, 21).frame(width: sidebarWidth, alignment: .leading)
        HStack(spacing: 9) {
          Image(systemName: "magnifyingglass")
          TextField(m.searchScope == .folder ? (m.unreadOnly ? L("searchUnreadMessages") : L("searchInFolder")) : L("mailSearch"), text: Binding(get: { m.query }, set: m.search)).textFieldStyle(.plain).focused($searchFocus)
            .accessibilityIdentifier("folder-search").frame(minWidth: 54)
          SearchScopeMenu { searchFocus = true }
          if !m.query.isEmpty {
            Button {
              m.search("")
            } label: {
              Image(systemName: "xmark").mailIcon()
            }.accessibilityLabel(L("clearSearch"))
          } else {
            Button { searchFocus = true } label: {
              Text("⌘ K").padding(.horizontal, 3).mailActionLabel()
            }.keyboardShortcut("k")
              .background(MailStyle.paper, in: RoundedRectangle(cornerRadius: 4))
          }
        }.buttonStyle(MailButtonStyle()).foregroundStyle(MailStyle.muted).padding(.horizontal, 12)
          .frame(
            maxWidth: 402
          )
          .frame(height: max(37, buttons.side + 4)).background(MailStyle.field, in: RoundedRectangle(cornerRadius: 9))
          .padding(.leading, 16)
        Spacer(minLength: 16)
        if case let .available(version) = m.releases.status {
          UpdateButton(version: version, compact: true).padding(.trailing, 16)
        }
        Button {
          if m.prefs.profiles.contains(where: \.configured) {
            m.syncProfiles()
          } else if let p = m.profile {
            m.openFolderSettings(p)
          } else {
            m.settingsTab = 1
            m.sheet = .settings
          }
        } label: {
          AdaptiveActionLabel(L("syncAllAccounts"), "arrow.triangle.2.circlepath")
        }.accessibilityIdentifier("sync").padding(.trailing, 24)
        Button {
          m.settingsTab = 0
          m.sheet = .settings
        } label: {
          AdaptiveActionLabel(L("settings"), "gearshape")
        }.accessibilityIdentifier("settings")
        Divider().frame(height: 22).padding(.horizontal, 15)
        if let profile = m.profile {
          SenderAvatar(name: profile.displayName, size: 34)
            .help(L("activeProfile") + profile.displayName)
            .accessibilityLabel(L("activeProfile") + profile.displayName)
        }
      }.buttonStyle(MailButtonStyle()).font(.system(size: 13, weight: .semibold)).padding(
        .trailing, 22
      ).frame(
        height: 64
      )
      .background(MailStyle.paper)
      Divider()
      HStack(spacing: 0) {
        VStack(alignment: .leading, spacing: 14) {
          ChoiceMenu(title: L("compose"), choices: ["regular", "mailing"],
            label: { $0 == "mailing" ? L("mailing") : L("regularMessage") },
            symbol: { $0 == "mailing" ? "envelope.stack" : "square.and.pencil" },
            width: max(186,sidebarWidth - 34), identifier: "compose-new",
            choose: { m.compose(mailing: $0 == "mailing") }) {
            HStack(spacing: 6) {
              Image(systemName: "square.and.pencil")
              Text(L("compose")).lineLimit(1).minimumScaleFactor(0.78)
              Image(systemName: "chevron.down").font(.system(size: buttons.text - 2, weight: .bold))
            }.font(.system(size: 14 + buttons.extra, weight: .bold)).foregroundStyle(.white).frame(maxWidth: .infinity).frame(height: 42 + buttons.extra).background(
              Color.accentColor, in: RoundedRectangle(cornerRadius: 9))
          }.padding(
            .horizontal, 4
          ).disabled(m.profile == nil)
          HStack {
            Text(L("profilesHeading")).font(.system(size: 10.5, weight: .bold)).tracking(1)
              .foregroundStyle(MailStyle.muted)
            Spacer()

          }.buttonStyle(MailButtonStyle())
          ReorderableProfileList(profiles: m.prefs.profiles) { profile, drag in
            profileSection(profile, drag: drag)
          }.font(.system(size: m.prefs.sidebar))
          Spacer(minLength: 0)
          MailingShortcut(center: m.mailings)
          Divider()
          HStack {
            Button {
              m.rulesFolder = nil
              m.sheet = .rules
            } label: {
              AdaptiveActionLabel(L("mailRules"), "line.3.horizontal.decrease.circle")
            }.buttonStyle(MailButtonStyle()).foregroundStyle(MailStyle.muted).padding(.leading, 7)
              .accessibilityIdentifier("open-rules")
              .disabled(
                m.profile == nil)
            Spacer(minLength: 2)
            let dark = m.prefs.theme == .dark
            let title = dark ? L("switchToLightMode") : L("switchToDarkMode")
            Button {
              var next = m.prefs
              next.theme = dark ? .light : .dark
              do { try m.save(next) } catch { m.alert = error.localizedDescription }
            } label: {
              Image(systemName: dark ? "sun.max" : "moon").mailIcon()
            }.buttonStyle(MailButtonStyle()).foregroundStyle(MailStyle.muted)
              .help(title).accessibilityLabel(title).accessibilityIdentifier("sidebar-theme")
          }
        }.padding(.horizontal, 13).padding(.top, 20).padding(.bottom, 10).frame(width: sidebarWidth).frame(
          maxHeight: .infinity
        )
        .background(MailStyle.sidebar).zIndex(1)
        SidebarDivider(width: sidebarWidth) { width, final in
          if final {
            var next = m.prefs
            next.sidebarWidth = width
            do { try m.save(next) } catch { m.alert = error.localizedDescription }
            draggingWidth = nil
          } else { draggingWidth = width }
        }.frame(width: 7)
        if let p = m.profile {
          GeometryReader { area in
            let detail = m.opened != nil || m.composing
            let available = max(1, area.size.width - 7)
            let minimum = min(320, available * 0.46)
            let maximum = max(minimum, available - min(380, available * 0.5))
            let preferred = m.prefs.listWidthFraction.map { available * $0 } ?? (available - 780)
            let listWidth = detail ? min(maximum, max(minimum, draggingListWidth ?? preferred)) : area.size.width
            HStack(spacing: 0) {
              MailList(profile: p, layout: MailListLayout(width: listWidth, font: m.prefs.list)).frame(width: listWidth)
              if detail {
                SidebarDivider(width: listWidth, limits: minimum...maximum, label: L("messageListWidth"), identifier: "list-divider") { width, final in
                  if final {
                    var next = m.prefs
                    next.listWidthFraction = width / available
                    do { try m.save(next) } catch { m.alert = error.localizedDescription }
                    draggingListWidth = nil
                  } else { draggingListWidth = width }
                }.frame(width: 7)
                if m.composing && m.opened == nil {
                  ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                      ComposePanel(session: m.composer).id(m.draftKey)
                      if Int64(m.draftKey) != nil || !m.draft.parent.isEmpty {
                        DraftOriginal(profile: p, key: m.draftKey, parent: m.draft.parent, height: area.size.height)
                          .id(p.id.uuidString + m.draftKey)
                      }
                    }.padding(12).frame(maxWidth: .infinity)
                  }
                } else {
                  Reader().id(p.id)
                }
              }
            }
          }
        } else {
          VStack(spacing: 14) {
            Image(systemName: "envelope.open").font(.system(size: 44)).foregroundStyle(.tint)
            Text(L("noMailProfiles")).font(.title2.bold())
            Button(L("addProfile")) {
              m.settingsTab = 1
              m.sheet = .settings
            }.buttonStyle(MailControlButton(prominent: true))
          }.frame(maxWidth: .infinity, maxHeight: .infinity)
        }
      }
    }.background(MailStyle.paper).foregroundStyle(MailStyle.ink)
      .backgroundPreferenceValue(SidebarMenuAnchors.self) { targets in
        GeometryReader { area in
          SidebarMenuEvents { point in
            guard let target = targets.first(where: { area[$0.bounds].contains(point) }) else { return false }
            target.open(point)
            return true
          }
        }
      }
      .overlay {
        if m.sentNotice != nil {
          Label(m.sentNoticeText, systemImage: "checkmark.circle.fill")
            .font(.system(size: 14, weight: .semibold))
            .labelStyle(SentNoticeLabelStyle())
            .padding(.horizontal, 18).padding(.vertical, 12)
            .background(MailStyle.paper, in: RoundedRectangle(cornerRadius: 12))
            .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(MailStyle.line))
            .shadow(color: .black.opacity(0.13), radius: 8, y: 3)
            .allowsHitTesting(false).accessibilityIdentifier("sent-notice")
        }
      }
      .task(id: m.sentNotice) {
        guard let token = m.sentNotice else { return }
        do { try await Task.sleep(for: .seconds(2)) } catch { return }
        if m.sentNotice == token { m.sentNotice = nil }
      }
      .overlay { if let sidebarMenu { SidebarPopup(menu: sidebarMenu) { self.sidebarMenu = nil } } }
      .alert(
        L("permanentlyDeleteMessages"),
        isPresented: Binding(
          get: { m.purgeSelection != nil }, set: { if !$0 { m.purgeSelection = nil } }),
        presenting: m.purgeSelection
      ) { selection in
        Button(L("cancel"), role: .cancel) {}
        Button(L("deletePermanently"), role: .destructive) { m.purge(selection) }
          .keyboardShortcut(DialogKey.delete.shortcut)
      } message: { selection in
        Text(
          L("purgeConfirmation", selection.profile.address, selection.items.count, DialogKey.delete.label))
      }
      .alert(
        L("renameFolder"),
        isPresented: Binding(
          get: { renamingFolder != nil }, set: { if !$0 { renamingFolder = nil } }),
        presenting: renamingFolder
      ) { path in
        TextField(L("folderName"), text: $renamed)
        Button(L("cancel"), role: .cancel) {}
        Button(L("save")) {
          guard let p = m.profile else { return }
          let title = renamed
          Task { do { try await m.renameFolder(p, path: path, to: title) } catch { m.alert = error.localizedDescription } }
        }.disabled(renamed.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
          .keyboardShortcut(.defaultAction)
      } message: { _ in
        Text(L("saveEnter"))
      }
      .sheet(item: $removingFolder) { prompt in
        FolderRemovalPanel(prompt: prompt).mailControls(accent: m.prefs.accent)
      }
      .sheet(item: $labelEdit) { edit in LabelEditor(edit: edit).mailControls(accent: m.prefs.accent) }
      .sheet(item: $m.moveSelection) { move in MovePanel(move: move).mailControls(accent: m.prefs.accent) }
      .alert(
        L("markAllAsRead"),
        isPresented: Binding(get: { m.readFolder != nil }, set: { if !$0 { m.readFolder = nil } }),
        presenting: m.readFolder
      ) { folder in
        Button(L("cancel"), role: .cancel) {}
        Button(L("markAsRead")) { if let p = m.profile { m.flag(p, folder: folder) } }
          .keyboardShortcut(.defaultAction)
      } message: { folder in
        Text(L("markFolderRead", m.profile?.displayFolder(folder) ?? folderTitle(folder)))
      }
      .sheet(item: $m.sheet, onDismiss: { m.sheetDidDismiss() }) { item in
        Group { switch item {
        case .settings: SettingsPanel()
        case .rules: RulesPanel()
        case .compose: ComposePanel(session: m.composer)
        case .mailings: MailingReports(center: m.mailings)
        case .createFolder: CreateFolderPanel()
        } }.mailControls(accent: m.prefs.accent)
      }
      .alert(L("updateLaunchFailed"), isPresented: Binding(
        get: { m.failedUpdate != nil && m.sheet == nil },
        set: { if !$0 { m.failedUpdate = nil } }), presenting: m.failedUpdate
      ) { version in
        Button(L("releaseAvailable", version.name)) { NSWorkspace.shared.open(version.page) }
        Button(L("cancel"), role: .cancel) {}
      }
      .alert(
        "KotLetter",
        isPresented: Binding(
          get: { m.alert != nil && m.sheet == nil }, set: { if !$0 { m.alert = nil } })
      ) {
        Button(L("close")) { m.alert = nil }.keyboardShortcut(.defaultAction)
      } message: {
        Text((m.alert ?? "") + L("closeEnter"))
      }
      .mailControls(accent: m.prefs.accent)
      .environment(\.mailButtonSize, m.prefs.buttonSize)
      .onChange(of: m.prefs.theme, initial: true) {
        NSApp.appearance = NSAppearance(named: m.prefs.theme == .dark ? .darkAqua : .aqua)
      }
  }
  private func chooseProfile(_ p: Profile) {
    collapsed.remove(p.id.uuidString)
    m.choose(p, "Входящие")
  }

  private func profileSection(_ p: Profile, drag: ProfileReorderController?) -> some View {
    let folded = collapsed.contains(p.id.uuidString)
    let unread = folded ? m.unreadCount(p.id) : 0
    let showingUnread = m.selected == p.id && m.unreadOnly
    let stackControls = sidebarWidth < 122 + 2 * buttons.inline + (unread > 0 ? 52 : 0)
    let header = stackControls ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2)) : AnyLayout(HStackLayout(spacing: 4))
    return VStack(alignment: .leading, spacing: 2) {
      header {
        Button {
          chooseProfile(p)
        } label: {
          HStack {
            let service = p.provider ?? MailProvider.detect(p.address)
            Group {
              if service == .custom { Image(systemName: "envelope").foregroundStyle(.tint) }
              else { ServiceIcon(provider: service) }
            }.frame(width: 32, height: 32).background(
              Color.accentColor.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))
            VStack(alignment: .leading) {
              Text(p.displayName).bold().lineLimit(1).truncationMode(.middle).help(p.address)
              if p.displayName != p.address {
                Text(p.address).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
              }
            }
            Spacer(minLength: 0)
          }
        }.buttonStyle(MailButtonStyle())
        .overlay {
          if let drag {
            ProfileHeaderDrag(controller: drag, id: p.id, choose: { chooseProfile(p) }) { source, target in
              do { try m.moveProfile(source, to: target) }
              catch { m.alert = error.localizedDescription }
            }
          }
        }
        .accessibilityIdentifier("profile-" + p.id.uuidString)
        .accessibilityValue((p.provider ?? MailProvider.detect(p.address)).title)
        .sidebarMenuTarget { point in
          sidebarMenu = SidebarMenu(position: point, commands: [
            SidebarCommand(title: L("addFolder"), symbol: "folder.badge.plus") {
              m.choose(p, "Входящие"); m.folderParent = nil; m.sheet = .createFolder
            }
          ])
        }
        HStack(spacing: 4) {
          if unread > 0 {
            Button { m.chooseUnread(p) } label: {
              Text(String(unread)).font(.system(size: buttons.text, weight: .bold)).monospacedDigit()
                .padding(.horizontal, 6).frame(minWidth: buttons.inline, minHeight: buttons.inline)
                .foregroundStyle(MailStyle.paper).background(Color.accentColor, in: Capsule())
                .frame(minHeight: max(28, buttons.side)).contentShape(Rectangle())
            }.buttonStyle(MailButtonStyle()).fixedSize()
              .help(L("showUnreadMessagesFor", p.displayName))
              .accessibilityLabel(L("unreadMessagesFor") + p.displayName)
              .accessibilityValue(String(unread)).accessibilityAddTraits(showingUnread ? .isSelected : [])
              .accessibilityIdentifier("profile-unread-" + p.id.uuidString)
          }
          ProfileSyncAction(profile: p, hovered: hoveredProfile == p.id)
          Button {
            toggle(p.id.uuidString)
          } label: {
            Image(systemName: folded ? "chevron.right" : "chevron.down").font(.system(size: buttons.text - 1))
              .frame(width: buttons.inline, height: max(24, buttons.inline)).contentShape(Rectangle())
          }.buttonStyle(MailButtonStyle())
            .accessibilityLabel(folded ? L("expandProfile") : L("collapseProfile"))
            .accessibilityIdentifier("toggle-profile-" + p.id.uuidString)
        }
      }.padding(.horizontal, 4).padding(.vertical, 4)
        .background(showingUnread ? Color.accentColor.opacity(0.10) : .clear, in: RoundedRectangle(cornerRadius: 8))
        .contentShape(Rectangle())
        .onHover { inside in
          if inside { hoveredProfile = p.id }
          else if hoveredProfile == p.id { hoveredProfile = nil }
        }
      if p.syncPaused != true {
        ProfileSyncStatus(profile: p, statuses: m.statuses, running: m.syncWorkers[p.id] != nil)
      }
      PendingSentIndicator(profile: p)
      if !p.configured || p.syncPaused == true {
        Button(L("selectFolders")) { m.openFolderSettings(p) }
          .buttonStyle(MailButtonStyle(action: true)).foregroundStyle(.tint)
          .accessibilityIdentifier("setup-folders-" + p.id.uuidString)
          .disabled(m.busy.contains(p.id))
          .padding(.leading, 14).padding(.bottom, 5)
      }
      if !folded {
        let tree = m.folderTree(p)
        ForEach(tree.paths, id: \.self) { path in
          if !tree.ancestors(path).contains(where: {
            collapsed.contains(p.id.uuidString + $0)
          }) {
            FolderRow(
              name: p.displayFolder(path), icon: MailStyle.folderIcon(path),
              depth: tree.depths[path] ?? 0,
              selected: m.selected == p.id && m.tag.isEmpty && m.folder == path,
              count: m.sidebarCount(p.id, path),
              hasChildren: tree.hasChildren.contains(path),
              collapsed: collapsed.contains(p.id.uuidString + path),
              choose: { m.choose(p, path) }, toggle: { toggle(p.id.uuidString + path) },
              path: path
            )
            .onDrag {
              m.beginDrag(MailDrag(profile: p.id, folder: path))
            }
            .modifier(
              FolderDropFeedback(profile: p, path: path, tree: tree) { item, position in
                if let source = item.folder {
                  Task {
                    do {
                      try await m.placeFolder(p, path: source, relativeTo: path,
                        inside: position == .inside, after: position == .after)
                      collapsed.remove(p.id.uuidString + path)
                    } catch { m.alert = error.localizedDescription }
                  }
                  return true
                }
                guard m.selected == p.id, !item.ids.isEmpty,
                  path != m.folder || !m.tag.isEmpty
                else { return false }
                m.moveSelection = MoveSelection(profile: p, ids: item.ids, target: path)
                return true
              })
            .sidebarMenuTarget { point in
              sidebarMenu = SidebarMenu(position: point, commands: folderCommands(p, path))
            }
            .accessibilityAction(named: Text(L("folderActions"))) {
              sidebarMenu = SidebarMenu(position: CGPoint(x: 120, y: 175), commands: folderCommands(p, path))
            }
          }
        }
        if p.configured, let catalog = m.remote[p.id] {
          ServerFolderMenu(profile: p, folders: catalog)
        }
        if let labels = m.profileLabels[p.id], !labels.isEmpty {
          Text(L("labels")).font(.caption).foregroundStyle(.secondary)
          ForEach(labels.keys.sorted(), id: \.self) { label in
            let selected = m.selected == p.id && m.tag == label
            Button {
              m.choose(p, "Метки", tag: label)
            } label: {
              HStack(spacing: 10) {
                Circle().fill(labels[label]?.tint ?? .accentColor).frame(
                  width: 8, height: 8)
                Text(label).lineLimit(1)
                Spacer()
                Text(String(labels[label]?.Count ?? 0)).font(.caption.bold())
              }.padding(.horizontal, 15).frame(height: 32).contentShape(Rectangle())
                .fontWeight(selected ? .bold : .regular)
                .foregroundStyle(selected ? Color.accentColor : MailStyle.muted)
                .background(
                  selected ? Color.accentColor.opacity(0.12) : .clear,
                  in: RoundedRectangle(cornerRadius: 7))
            }.buttonStyle(MailButtonStyle()).sidebarMenuTarget { point in
              sidebarMenu = SidebarMenu(position: point, commands: labelCommands(p, label))
            }.accessibilityAction(named: Text(L("labelActions"))) {
              sidebarMenu = SidebarMenu(position: CGPoint(x: 120, y: 235), commands: labelCommands(p, label))
            }
          }
        }
      }
    }
  }

  private func labelCommands(_ p: Profile, _ label: String) -> [SidebarCommand] {
    [
      SidebarCommand(title: L("rename"), symbol: "pencil") {
        labelEdit = LabelEdit(profile: p, name: label, deleting: false)
      },
      SidebarCommand(title: L("delete"), symbol: "trash", destructive: true) {
        labelEdit = LabelEdit(profile: p, name: label, deleting: true)
      },
    ]
  }
  private func folderCommands(_ p: Profile, _ path: String) -> [SidebarCommand] {
    func command(_ title: String, _ symbol: String, destructive: Bool = false,
                 _ action: @escaping () -> Void) -> SidebarCommand {
      SidebarCommand(title: title, symbol: symbol, destructive: destructive) {
        m.choose(p, path)
        action()
      }
    }
    var items = [
      command(L("rename"), "pencil") { renamed = p.displayFolder(path); renamingFolder = path },
      command(L("editRules"), "slider.horizontal.3") { m.rulesFolder = path; m.sheet = .rules },
    ]
    if path == "Входящие" || !systemFolders.contains(path) {
      items.append(command(L("addSubfolder"), "folder.badge.plus") { m.folderParent = path; m.sheet = .createFolder })
    }
    if !systemFolders.dropFirst().contains(path) {
      items.append(command(L("markAllMessagesAsRead"), "envelope.open") { m.readFolder = path })
    }
    if m.canMoveFolderMailToTrash(p, path: path) {
      items.append(command(L("moveFolderMailToTrash"), "envelope.stack", destructive: true) {
        Task { await m.confirmFolderTrash(p, path: path) }
      })
    }
    if path == "Корзина" && !m.purging.contains(p.id) {
      items.append(command(L("emptyTrash"), "trash", destructive: true) { m.confirmPurge(p) })
    }
    if !systemFolders.contains(path) {
      items.append(command(L("delete"), "trash", destructive: true) {
        let tree = m.folderTree(p)
        removingFolder = FolderRemovalPrompt(profileID: p.id, path: path,
          paths: tree.paths.filter { $0 == path || tree.ancestors($0).contains(path) })
      })
    }
    return items
  }
  func toggle(_ key: String) {
    if collapsed.contains(key) { collapsed.remove(key) } else { collapsed.insert(key) }
  }
}
private struct DeferredMessage: View {
  @EnvironmentObject var m: MailModel
  let message: Letter
  @ViewState private var failure: String?
  @ViewState private var attempt = 0

  var body: some View {
    HStack {
      if let failure {
        Text(failure).foregroundStyle(MailStyle.muted)
        Button(L("redo")) { attempt += 1 }.buttonStyle(MailButtonStyle(action: true))
      } else {
        ProgressView().controlSize(.small)
        Text(L("loadingMessage")).foregroundStyle(MailStyle.muted)
      }
    }.padding(12).task(id: [m.opened, Int64(attempt)]) {
      failure = nil
      do { try await m.expandMessage(message) }
      catch { if !Task.isCancelled { failure = error.localizedDescription } }
    }
  }
}

private struct RelatedMessages: View {
  @EnvironmentObject private var m: MailModel
  let participants: [String]

  var body: some View {
    let history = m.related
    let shown = history.items.count
    if shown > 0 || history.failed || history.loading {
      VStack(alignment: .leading, spacing: 10) {
        HStack(spacing: 8) {
          Text(participants.count > 1
            ? L("otherMessagesFromParticipants") : L("otherMessagesFrom") + (participants.first ?? ""))
            .font(.headline).lineLimit(2)
          if shown > 0 {
            Text(verbatim: L("count.of", shown, history.total))
              .font(.callout.weight(.semibold)).monospacedDigit().foregroundStyle(MailStyle.muted)
              .padding(.horizontal, 8).padding(.vertical, 3)
              .background(MailStyle.field, in: Capsule()).fixedSize()
              .accessibilityIdentifier("count-related")
          }
        }
        LazyVStack(alignment: .leading, spacing: 0) {
          ForEach(history.items) { row in
            Button {
              Task { await m.revealRelated(row) }
            } label: {
              HStack {
                SenderAvatar(name: row.Sender, address: row.Address, allowDownload: m.prefs.allowLogoRequests)
                VStack(alignment: .leading) {
                  Text(row.Sender).bold()
                  Text(row.displaySubject)
                  Text(row.Body).font(.caption).foregroundStyle(MailStyle.muted)
                }.lineLimit(1)
                Spacer()
                Text(Date(timeIntervalSince1970: Double(row.Date)), style: .date).font(.caption)
              }.contentShape(Rectangle()).padding(8)
            }.buttonStyle(MailButtonStyle()).accessibilityIdentifier("related-" + String(row.id))
              .overlay(alignment: .bottom) { Divider() }
          }
        }
        if history.failed {
          HStack {
            Text(L("couldNotLoadOtherMessages")).foregroundStyle(MailStyle.muted)
            Button(L("redo")) { m.loadMoreRelated() }.buttonStyle(MailButtonStyle(action: true))
          }
        } else if history.loading {
          ProgressView().controlSize(.small).frame(maxWidth: .infinity)
        } else if shown < history.total {
          // Recheck the end after each batch, including when a small batch fits on screen.
          Color.clear.frame(height: 1)
            .onGeometryChange(for: Bool.self) { marker in
              guard let viewport = marker.bounds(of: .scrollView) else { return false }
              return viewport.maxY >= -64
            } action: { nearEnd in
              if nearEnd && history.items.count == shown { m.loadMoreRelated() }
            }.id(shown)
        }
      }
    }
  }
}

struct Reader: View {
  @Environment(\.mailButtonSize) private var buttons
  @EnvironmentObject var m: MailModel
  @StateObject private var preview = FilePreviewController()
  @ViewState private var quotes: [Int64: String] = [:]
  @ViewState private var overrides: [Int64: Bool] = [:]
  @ViewState private var replyTarget: Int64?
  @ViewState private var editingTags: Letter?
  var current: Letter? { m.thread.first { $0.id == m.opened } }
  var participants: [String] {
    let people = m.participants(for: current)
    return people.to + people.cc
  }
  var body: some View {
    let participants = self.participants
    GeometryReader { geometry in
      VStack(spacing: 0) {
        HStack(spacing: 8) {
          Spacer(minLength: 0)
          if let item = current, let p = m.profile {
            ImportantButton(marked: item.Flagged == true) { m.setImportant(item, profile: p) }
            Button {
              m.flag(p, ids: [item.id], seen: !item.Seen)
            } label: {
              AdaptiveActionLabel(item.Seen ? L("markAsUnread") : L("markAsReadLabel"),
                                  item.Seen ? "envelope" : "envelope.open")
            }
            Button {
              m.moveSelection = MoveSelection(
                profile: p, ids: [item.id], target: (item.LocalFolder ?? m.folder) == "Спам" ? "Входящие" : "Спам")
            } label: {
              Image(systemName: "exclamationmark.octagon").mailIcon()
            }.help((item.LocalFolder ?? m.folder) == "Спам" ? L("notSpam") : L("markAsSpam"))
          }
          Button {
            m.opened = nil
            m.thread = []
            m.composing = false
          } label: {
            Image(systemName: "xmark").mailIcon()
          }.help(L("closeMessage")).accessibilityLabel(L("closeMessage")).accessibilityIdentifier("close-reader")
        }.buttonStyle(MailButtonStyle()).foregroundStyle(MailStyle.muted).padding(.horizontal, 22)
          .frame(
            height: 54)
        Divider()
        ScrollViewReader { proxy in
          ScrollView {
            VStack(alignment: .leading, spacing: 16) {
              Text(m.thread.first?.topic ?? "").id("top").font(.system(size: 28, weight: .bold))
                .textSelection(.enabled)
              LazyVStack(alignment: .leading, spacing: 11) {
                HStack {
                  Text(participants.count > 1 ? L("groupConversation") : L("conversation")).font(.headline)
                  Text(MailStyle.count(m.thread.count, .message)).font(
                    .caption.bold()
                  ).padding(5).background(
                    MailStyle.paper, in: RoundedRectangle(cornerRadius: 5))
                }
                if participants.count > 1 {
                  Text(L("participantsYou") + participants.joined(separator: " · ")).font(.caption)
                    .foregroundStyle(MailStyle.muted)
                }
                ForEach(m.thread.reversed()) { msg in
                  let expanded =
                    overrides[msg.id] ?? (msg.id == m.opened || msg.id == m.thread.last?.id)
                  let own =
                    msg.FromSent == true
                    || (!msg.Address.isEmpty
                      && msg.Address.caseInsensitiveCompare(m.profile?.address ?? "")
                        == .orderedSame)
                  VStack(alignment: .leading, spacing: 0) {
                    if let parent = msg.replyParent {
                      if let original = m.originalMessage(parent, excluding: msg.id) {
                        ReplyReference(original: original) {
                          overrides[original.id] = true
                          replyTarget = original.id
                          withAnimation { proxy.scrollTo(original.id, anchor: .top) }
                        }.accessibilityIdentifier("original-" + String(original.id))
                      } else {
                        Label(
                          L("originalMessageUnavailableInThisConversation"),
                          systemImage: "arrowshape.turn.up.left"
                        )
                        .font(.caption).foregroundStyle(MailStyle.muted).padding(10)
                      }
                      Divider()
                    }
                    Button {
                      overrides[msg.id] = !expanded
                      if expanded {
                        quotes[msg.id] = nil
                        m.collapseMessage(msg.id)
                      }
                    } label: {
                      HStack(spacing: 8) {
                        SenderAvatar(
                          name: msg.Sender.isEmpty ? msg.Address : msg.Sender, address: msg.Address, allowDownload: m.prefs.allowLogoRequests)
                        VStack(alignment: .leading, spacing: 3) {
                          HStack(spacing: 6) {
                            Text(msg.Sender.isEmpty ? msg.Address : msg.Sender).bold().lineLimit(1)
                            if own {
                              Text(L("you")).font(.system(size: 10, weight: .bold)).foregroundStyle(
                                .tint
                              )
                              .padding(.horizontal, 6).padding(.vertical, 2).background(
                                MailStyle.paper, in: RoundedRectangle(cornerRadius: 5))
                            }
                          }
                          if !expanded {
                            Text(msg.snippet).lineLimit(1).font(.caption).foregroundStyle(
                              MailStyle.muted)
                          }
                        }
                        Spacer()
                        Text(
                          Date(timeIntervalSince1970: Double(msg.Date)).mailDate(
                            date: .abbreviated, time: .shortened)
                        ).font(.caption).foregroundStyle(MailStyle.muted)
                        Image(systemName: expanded ? "chevron.up" : "chevron.down").font(.system(size: buttons.text - 1))
                      }.padding(9).frame(minHeight: 50).contentShape(Rectangle())
                    }.buttonStyle(MailButtonStyle())
                      .accessibilityIdentifier("card-" + String(msg.id))
                      .background(
                      own ? Color.accentColor.opacity(0.10) : MailStyle.adaptive(0xf9fafe, 0x262b35)
                    )
                    if expanded {
                      if msg.BodyDeferred == true {
                        DeferredMessage(message: msg)
                      } else {
                        cardContent(msg, height: geometry.size.height).task(id: m.profile?.awaitingRecoveryResume == true ? nil : msg.id) {
                          await m.restoreIfNeeded(msg)
                        }
                      }
                    }
                  }.background(MailStyle.paper).clipShape(RoundedRectangle(cornerRadius: 9))
                    .overlay(
                      RoundedRectangle(cornerRadius: 9).strokeBorder(
                        replyTarget == msg.id ? Color.accentColor : MailStyle.line
                      ).allowsHitTesting(false)
                    ).id(
                      msg.id)
                }
              }.padding(13).frame(maxWidth: .infinity, alignment: .leading).background(
                MailStyle.field, in: RoundedRectangle(cornerRadius: 13))
              RelatedMessages(participants: participants)
            }.frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 12).padding(.vertical, 18)
          }.onChange(of: m.opened) {
            replyTarget = nil
            overrides = [:]
            quotes = [:]
            editingTags = nil
            proxy.scrollTo("top")
          }.task(id: m.memberToReveal) {
            guard let id = m.memberToReveal, m.opened == id else { return }
            await Task.yield()
            guard !Task.isCancelled, m.opened == id else { return }
            overrides[id] = true
            proxy.scrollTo(id, anchor: .top)
            m.memberToReveal = nil
          }
        }
      }.background(MailStyle.paper)
    }.sheet(item: $editingTags) { row in
      if let p = m.profile { MessageLabelsPanel(row: row, profile: p) }
    }.onDisappear { preview.close() }
  }
  @ViewBuilder func cardContent(_ msg: Letter, height: CGFloat) -> some View {
    if let p = m.profile {
      VStack(alignment: .leading, spacing: 12) {
        HStack {
          Button {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(msg.Address, forType: .string)
          } label: {
            Label(msg.Address, systemImage: "doc.on.doc").lineLimit(1).mailActionLabel()
          }.buttonStyle(MailButtonStyle())
          Text(L("toLabel") + msg.To).foregroundStyle(MailStyle.muted).textSelection(.enabled)
        }.font(.caption)
        if !msg.CC.isEmpty { Text(L("ccLabel") + msg.CC).font(.caption) }
        ProtectedMessageBody(
          message: msg, profileID: p.id, files: m.paths.attachments.appendingPathComponent(p.id.uuidString),
          fontSize: m.prefs.message, viewportHeight: max(160, height - 220),
          selectedText: { quotes[msg.id] = $0 }
        ).id(msg.id)
        if msg.NeedsDownload == true {
          Button(L("downloadMessage")) { Task { await m.restoreIfNeeded(msg, requested: true) } }
            .disabled(m.isDownloading(msg.id))
        }
        if let warning = msg.Warning, !warning.isEmpty { Text(WorkerText.localized(warning)).font(.caption) }
        if let files = msg.Files, !files.isEmpty {
          Divider()
          Text(L("attachments") + String(files.count)).font(.headline)
          ForEach(files.indices, id: \.self) { i in
            let file = files[i]
            HStack {
              Button {
                show(file)
              } label: {
                Label(file.Name, systemImage: "doc").lineLimit(1).mailActionLabel()
              }.accessibilityIdentifier("attachment-\(msg.id)-\(i)")
              Spacer()
              Button { show(file) } label: { Image(systemName: "eye").mailIcon() }
                .help(L("previewAttachment")).accessibilityLabel(L("previewPrefix") + file.Name)
              Button {
                export(file)
              } label: {
                Image(systemName: "arrow.down.to.line").mailIcon()
              }.help(L("saveAttachment"))
            }.padding(9).overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(MailStyle.line))
          }.buttonStyle(MailButtonStyle())
        }
        if let tags = msg.Tags, !tags.isEmpty {
          ViewThatFits(in: .horizontal) {
            HStack { ForEach(tags, id: \.self) { tag in tagButton(tag, msg) } }
            VStack(alignment: .leading) { ForEach(tags, id: \.self) { tag in tagButton(tag, msg) } }
          }
        }
        Divider()
        if m.composing && m.draftKey == String(msg.id) {
          ComposePanel(session: m.composer).id(m.draftKey)
        } else {
          WrappingRow(minHeight: buttons.side) {
            Button {
              m.compose(msg)
            } label: {
              AdaptiveActionLabel(L("replyLabel"), "arrowshape.turn.up.left")
            }.accessibilityIdentifier("reply-" + String(msg.id))
            Button {
              m.forward(p, ids: [msg.id], source: msg.id)
            } label: {
              AdaptiveActionLabel(L("forwardLabel"), "arrowshape.turn.up.right")
            }.accessibilityIdentifier("forward-" + String(msg.id))
            Button {
              m.compose(msg, quote: quotes[msg.id] ?? "")
            } label: {
              Image(systemName: "text.quote").mailIcon()
            }
            .disabled(quotes[msg.id]?.isEmpty != false).help(L("replyWithQuote"))
            Button {
              editingTags = msg
            } label: {
              Image(systemName: "tag").mailIcon()
            }.help(L("messageLabels")).accessibilityLabel(L("messageLabels"))
          }.buttonStyle(MailButtonStyle())
        }
      }.padding(12)
    }
  }

  private func tagButton(_ name: String, _ msg: Letter) -> some View {
    Button { editingTags = msg } label: { MailTag(name: name, interactive: true).mailActionLabel() }
      .buttonStyle(.plain).modifier(HandCursor()).help(L("messageLabels"))
  }
  func show(_ file: Attachment) {
    guard let p = m.profile else { return }
    let source = m.paths.attachments.appendingPathComponent(p.id.uuidString).appendingPathComponent(
      file.Key)
    preview.show(FilePreview(source: source, name: file.Name, received: true, paths: m.paths, media: file.Media), model: m)
  }
  func export(_ f: Attachment) {
    guard let p = m.profile else { return }
    let panel = NSSavePanel()
    panel.nameFieldStringValue = (f.Name as NSString).lastPathComponent
    if panel.runModal() == .OK, let url = panel.url {
      do {
        let source = m.paths.attachments.appendingPathComponent(p.id.uuidString)
          .appendingPathComponent(f.Key)
        try AttachmentExport.save(source, to: url, in: m.paths)
      } catch is AttachmentStoreUnavailable { m.alert = L("connectOriginalAttachmentStore") }
      catch { m.alert = L("couldNotSaveTheAttachment") }
    }
  }
}

private struct ProfileSyncAction: View {
  @Environment(\.mailButtonSize) private var buttons
  @EnvironmentObject var m: MailModel
  let profile: Profile
  let hovered: Bool

  var body: some View {
    let id = profile.id
    let paused = profile.syncPaused == true
    let running = m.syncWorkers[id] != nil
    let title = paused ? L("resumeSyncing") : running ? L("stopSyncing") : L("sync") + profile.displayName
    let visible = hovered || paused || (running && m.statuses.sidebarText(id) != nil)
    let delivery = m.inboxNotifications.listening.contains(id)
      ? L("inboxIMAPIDLEConnected") : L("pollingEvery") + m.prefs.checkInterval.title
    if profile.configured {
      Button {
        if paused { m.resumeSync(profile) }
        else if running { m.pauseSync(profile) }
        else { m.sync(profile) }
      } label: {
        Image(systemName: paused ? "play.circle" : running ? "stop.circle" : "arrow.clockwise.circle")
          .font(.system(size: buttons.icon)).frame(width: buttons.inline, height: buttons.inline).opacity(visible ? 1 : 0)
      }
      .buttonStyle(MailButtonStyle())
      .help(hovered ? title + (paused ? "" : "\n" + delivery) + (m.statuses[id].map { "\n" + $0 } ?? "") : title)
      .accessibilityLabel(title)
      .accessibilityValue(m.statuses[id] ?? "")
      .accessibilityIdentifier((paused ? "resume-sync-" : running ? "pause-sync-" : "sync-profile-") + id.uuidString)
      .disabled(m.busy.contains(id) && (!running || paused))
    }
  }
}

private struct ProfileSyncStatus: View {
  let profile: Profile
  let statuses: ProfileStatuses
  let running: Bool

  var body: some View {
    if let text = statuses.sidebarText(profile.id) {
      HStack(alignment: .top, spacing: 5) {
        if running { ProgressView().controlSize(.mini) }
        Text(text)
          .accessibilityLabel(L("syncProfile") + profile.displayName).accessibilityValue(text)
          .font(.caption).foregroundStyle(MailStyle.muted)
          .fixedSize(horizontal: false, vertical: true)
          .accessibilityIdentifier("sync-status-" + profile.id.uuidString)
      }.padding(.leading, 14).padding(.bottom, 5)
    }
  }
}

private struct SentNoticeLabelStyle: LabelStyle {
  func makeBody(configuration: Configuration) -> some View {
    HStack(spacing: 8) {
      configuration.icon.foregroundStyle(Color.green).font(.title3)
      configuration.title
    }
  }
}
