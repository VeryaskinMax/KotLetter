import AppKit
import SwiftUI

struct MailList: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.colorScheme) private var scheme
  @Environment(\.locale) private var locale
  @Environment(\.mailButtonSize) private var buttons
  let profile: Profile
  let layout: MailListLayout
  private var compact: Bool { layout != .columns }
  private var narrow: Bool { layout == .narrow }
  @ViewState private var expanded: [Int64: [Letter]] = [:]
  @ViewState private var loadingThreads: [Int64: UUID] = [:]
  @ViewState private var anchor: Int64?
  @ViewState private var labeling: Letter?

  private struct DraftRemoval {
    let local: Set<String>
    let remote: Set<Int64>
    let description: String
  }
  @ViewState private var removing: DraftRemoval?
  private var listedTotal: Int { m.total + m.drafts.count }
  private var inset: CGFloat { narrow ? 6 : compact ? 14 : 32 }
  private enum Columns {
    static let avatar: CGFloat = 33
    static let gap: CGFloat = 10
    static let sender: CGFloat = 195
  }
  private var unreadWidth: CGFloat { buttons.inline + 2 }
  private var rowGap: CGFloat { narrow ? 4 : compact ? 8 : 13 }
  @ViewState private var scrollbarWidth: CGFloat = 0
  private var pages: Int { max(1, (listedTotal + m.prefs.size - 1) / m.prefs.size) }

  private func purgeBanner(_ state: PurgeProgress) -> some View {
    HStack(spacing: 10) {
      if state.Stage == .done {
        Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
      } else {
        ProgressView().controlSize(.small)
      }
      VStack(alignment: .leading, spacing: 4) {
        Text(state.title).font(.callout.weight(.medium))
        Text(state.counts).monospacedDigit().font(.caption).foregroundStyle(MailStyle.muted)
        if state.Stage == .deleting {
          ProgressView(value: Double(state.Total - state.remaining), total: Double(max(1, state.Total)))
            .progressViewStyle(.linear)
        }
      }.frame(maxWidth: .infinity, alignment: .leading)
    }.padding(.horizontal, inset).padding(.vertical, 10)
      .background(Color.accentColor.opacity(0.07))
      .accessibilityElement(children: .combine).accessibilityIdentifier("trash-progress")
  }

  var body: some View {
    let rows = m.rows
    VStack(alignment: .leading, spacing: 0) {
      folderHeader
      Divider()
      if let state = m.purgeProgress[profile.id] ?? (m.lastPurge?.profile == profile.id ? m.lastPurge?.result : nil) {
        purgeBanner(state)
        Divider()
      }
      if !m.searchWarning.isEmpty {
        Text(m.searchWarning).font(.caption).foregroundStyle(MailStyle.muted).padding(8)
      }
      if !m.searchesAll {
        selectionBar
        Divider()
      }
      if !m.listLoading && m.pageStatus.isEmpty && !m.searchesProfile && m.folder != "Черновики" && !rows.isEmpty {
        MailRowsTable(rows: rows, expanded: expanded, appearance: .init(layout: layout, listFont: m.prefs.list, buttons: buttons,
            grouped: m.groupList, accent: m.prefs.accent, scheme: scheme, folder: m.folder, tag: m.tag),
            opened: m.opened, checked: m.checked, target: m.scrollTarget, extend: m.extendList,
            scrollbarChanged: { scrollbarWidth = $0 }, visibleStart: m.visibleStart) { row, startsDay, child in
          displayEntry(row, startsDay: startsDay, child: child)
            .foregroundStyle(MailStyle.ink).environmentObject(m).mailControls(accent: m.prefs.accent)
            .environment(\.mailButtonSize, buttons).environment(\.colorScheme, scheme).environment(\.locale, locale)
        }.id(m.listRevision).frame(maxHeight: .infinity)
      } else {
      ScrollViewReader { proxy in
        GeometryReader { viewport in
          ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
              if m.listLoading {
                ProgressView(m.query.isEmpty ? L("loadingMessages") : L("searchingDownloadedMessages"))
                  .padding(32).frame(maxWidth: .infinity)
              } else if !m.pageStatus.isEmpty {
                Text(m.pageStatus).padding().foregroundStyle(MailStyle.muted)
              }
              if !m.listLoading && m.inDrafts {
                draftList
              }
              if !m.listLoading && m.pageStatus.isEmpty && (m.searchesProfile ? m.searchHits.isEmpty : m.rows.isEmpty)
                && (m.folder != "Черновики" || m.drafts.isEmpty)
              {
                VStack(spacing: 12) {
                  Image(systemName: "tray").font(.largeTitle)
                  Text(emptyTitle).font(.headline)
                  if !profile.configured {
                    Button(L("chooseFoldersToSync")) { m.openFolderSettings(profile) }.disabled(
                      m.busy.contains(profile.id))
                  }
                }.foregroundStyle(MailStyle.muted).padding(.vertical, 50).frame(maxWidth: .infinity)
              }
              if m.searchesProfile && !m.listLoading {
                ForEach(m.searchHits) { hit in
                  if !m.searchesAll, case .letter(let row) = hit.item, hit.folder != "Черновики" {
                    datedRow(row, startsDay: false)
                  } else if let owner = m.prefs.profiles.first(where: { $0.id == hit.owner }) {
                    SearchResultRow(hit: hit, profile: owner)
                  }
                }
              }
              ForEach(Array((m.listLoading || m.inDrafts || m.searchesProfile ? [] : rows).enumerated()), id: \.element.id) { index, row in
                datedRow(row, startsDay: index == 0 || !Calendar.current.isDate(
                  Date(timeIntervalSince1970: Double(row.Date)),
                  inSameDayAs: Date(timeIntervalSince1970: Double(rows[index - 1].Date))
                )).id(row.id)
                ForEach(expanded[row.id] ?? []) { child in
                  memberRow(child)
                }
              }
              if m.extending { ProgressView().controlSize(.small).padding(6).frame(maxWidth: .infinity) }
            }
            .onGeometryChange(for: Bool.self) { geometry in
              let rect = geometry.frame(in: .named("mail-list-scroll"))
              return rect.minY < -1 && rect.maxY <= viewport.size.height + 16
            } action: { atBottom in
              if atBottom { m.extendList() }
            }
          }
          .coordinateSpace(name: "mail-list-scroll")
          .id(m.listRevision)
        }
          .task(id: m.scrollTarget) {
            guard let target = m.scrollTarget else { return }
            await Task.yield()
            if !Task.isCancelled { proxy.scrollTo(target, anchor: .center) }
          }
      }.frame(maxHeight: .infinity)
      }
      Divider()
      let footer = narrow ? AnyLayout(VStackLayout(spacing: 2)) : AnyLayout(HStackLayout(spacing: 10))
      footer {
        let offset = (m.page - 1) * m.prefs.size
        let displayed = m.searchesProfile ? m.searchHits.count : rows.count + m.draftPage.count
        if displayed == 0 && listedTotal > 0 {
          Text(L("pageNumber", m.page))
        } else {
          Text(L("page.range", displayed == 0 ? 0 : offset + 1, displayed == 0 ? 0 : offset + displayed, listedTotal))
            .help(m.searchesProfile ? L("mailSearchResults") : L("resultsForTheCurrentFolderAnd") + profile.displayName)
        }
        if m.extending { ProgressView().controlSize(.small).accessibilityLabel(L("loadingMoreMessages")) }
        if !narrow { Spacer() }
        if m.lastPage >= pages && m.remaining > 0 && !m.busy.contains(profile.id) && profile.syncPaused != true {
          Button(L("loadMore")) { m.loadMore(profile) }.buttonStyle(MailButtonStyle(action: true))
        }
        HStack(spacing: 6) {
          action(L("previousPage"), "chevron.left", iconOnly: true) { changePage(-1) }.disabled(
            m.lastPage <= 1)
          Text("\(min(m.lastPage, pages)) / \(pages)").fontWeight(.semibold)
          action(L("nextPage"), "chevron.right", iconOnly: true) { changePage(1) }.disabled(
            m.lastPage >= pages || m.listLoading)
        }.fixedSize()
      }.font(.system(size: 12)).foregroundStyle(MailStyle.muted).padding(.horizontal, inset)
        .frame(minHeight: 54).fixedSize(horizontal: false, vertical: true)
    }.background(MailStyle.paper)
      .onChange(of: m.listRevision) { expanded.removeAll(); loadingThreads.removeAll() }
      .onChange(of: m.rows) { old, new in
        for id in Array(expanded.keys) {
          guard let group = new.first(where: { $0.id == id && $0.Count > 1 }) else {
            expanded[id] = nil
            loadingThreads[id] = nil
            continue
          }
          if let previous = old.first(where: { $0.id == id }),
             previous.Count != group.Count || previous.Members != group.Members || previous.ThreadMembers != group.ThreadMembers {
            loadMembers(group)
          }
        }
      }
      .alert(
        L("deleteSelectedDrafts"),
        isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
        presenting: removing
      ) { item in
        Button(L("cancel"), role: .cancel) {}
        Button(L("delete"), role: .destructive) {
          Task {
            do {
              if !item.remote.isEmpty {
                try await m.queueMove(MoveSelection(profile: profile, ids: Array(item.remote), target: "Корзина"))
              }
              await m.deleteDrafts(profile, ids: item.local)
            } catch { m.alert = error.localizedDescription }
          }
        }.keyboardShortcut(DialogKey.delete.shortcut)
      } message: {
        Text($0.description + L("deleteLabel") + DialogKey.delete.label)
      }
      .sheet(item: $labeling) { row in
        MessageLabelsPanel(row: row, profile: profile)

      }
  }

  private var selectionBar: some View {
    let pageIDs = m.pageIDs
    let pageDrafts = Set(m.draftPage.map(\.id))
    let allSelected = (!pageIDs.isEmpty || !pageDrafts.isEmpty)
      && pageIDs.isSubset(of: m.checked) && pageDrafts.isSubset(of: m.checkedDrafts)
    let someSelected = !pageIDs.isDisjoint(with: m.checked) || !pageDrafts.isDisjoint(with: m.checkedDrafts)
    let selecting = !m.checked.isEmpty || !m.checkedDrafts.isEmpty
    let bar = selecting && compact ? AnyLayout(WrappingRow(minHeight: buttons.side)) : AnyLayout(HStackLayout(spacing: selecting ? 8 : 0))
    return bar {
      HStack(spacing: 0) {
        selectionBox(allSelected, partial: someSelected, L("selectMessagesOnThisPage")) {
          if allSelected {
            m.checked.subtract(pageIDs)
            m.checkedDrafts.subtract(pageDrafts)
          } else {
            m.checked.formUnion(pageIDs)
            m.checkedDrafts.formUnion(pageDrafts)
          }
          anchor = nil
        }.disabled(m.listLoading || (pageIDs.isEmpty && pageDrafts.isEmpty)).accessibilityIdentifier("select-page").help(L("selectMessagesOnLoadedPages"))
        FolderSelectionMenu(profile: profile)
          .id(FolderSelectionScope(profile: profile.id, folder: m.folder, tag: m.tag,
                                   query: m.query, scope: m.searchScope, important: m.importantOnly, unread: m.unreadOnly))
      }.frame(minHeight: buttons.side).frame(width: selecting || compact ? nil : buttons.inline + rowGap + Columns.avatar + unreadWidth,
              alignment: .leading)
      if !selecting {
        if !compact {
          Text(m.inDrafts ? L("recipient") : L("sender")).frame(width: Columns.sender, alignment: .leading)
          Text(L("subject")).padding(.leading, Columns.gap)
          Spacer()
          Text(m.unreadOnly || m.searchesProfile ? L("timeAndFolder") : L("time")).padding(.trailing, 2 * (rowGap + buttons.inline) + scrollbarWidth)
        }
      } else {
        Group {
          if m.inDrafts || !m.checkedDrafts.isEmpty {
            let count = m.checked.count + m.checkedDrafts.count
            Text(L("selected", count)).font(.system(size: buttons.text, weight: .semibold)).fixedSize().frame(minHeight: buttons.side)
            action(L("deleteDrafts"), "trash", iconOnly: compact, destructive: true) {
              let detail = L("draftsSelectedLocalCopiesAndTheir", count)
              removing = DraftRemoval(local: m.checkedDrafts, remote: m.checked, description: detail)
            }
            action(L("clearSelection"), "xmark", iconOnly: true) { m.checked = []; m.checkedDrafts = [] }
          } else {
            Text(L("selected", m.checked.count)).font(.system(size: buttons.text, weight: .semibold)).fixedSize().frame(minHeight: buttons.side)
            action(L("read"), "envelope.open", iconOnly: compact) {
              m.flag(profile, ids: Array(m.checked))
            }
            action(L("unread"), "envelope", iconOnly: compact) {
              m.flag(profile, ids: Array(m.checked), seen: false)
            }
            let source = m.searchesProfile ? "" : m.folder
            let destinations = m.localFolders.filter { $0 != source && $0 != "Корзина" }
              + (source == "Корзина" ? [] : ["Корзина"])
            ChoiceMenu(title: L("moveToFolder"), choices: destinations,
                       label: { $0 == "Корзина" ? L("moveToTrashLabel") : profile.displayFolder($0) },
                       symbol: MailStyle.folderIcon, separateLast: destinations.last == "Корзина",
                       destructive: { $0 == "Корзина" }, choose: move) {
              HStack(spacing: 3) {
                Image(systemName: "folder").font(.system(size: buttons.icon))
                Image(systemName: "chevron.down").font(.system(size: buttons.text - 2))
              }.mailActionLabel()
            }.fixedSize()
            action(L("forwardLabel"), "arrowshape.turn.up.right", iconOnly: true) {
              m.forward(profile, ids: Array(m.checked))
            }
            if source != "Спам" {
              action(L("markAsSpam"), "exclamationmark.octagon", iconOnly: true) { move("Спам") }
            }
            if source != "Корзина" {
              action(L("trash"), "trash", iconOnly: true, destructive: true) { move("Корзина") }
            }
            if source == "Корзина" {
              action(L("deletePermanently"), "trash", iconOnly: true, destructive: true) {
                m.confirmPurge(profile, ids: Array(m.checked))
              }.disabled(m.purging.contains(profile.id))
            }
            action(L("clearSelection"), "xmark", iconOnly: true) { m.checked = [] }
          }
        }
      }
    }.font(.system(size: 11, weight: .semibold)).foregroundStyle(MailStyle.muted)
      .padding(.horizontal, inset).padding(.vertical, 5)
      .frame(maxWidth: .infinity, minHeight: max(40, buttons.side + 10), alignment: .leading)
      .fixedSize(horizontal: false, vertical: true)
  }

  private var emptyTitle: String {
    if !m.query.isEmpty { return L("noResults") }
    if m.unreadOnly { return m.importantOnly ? L("noUnreadFlaggedMessages") : L("noUnreadMessages") }
    return m.importantOnly ? L("noFlaggedMessages") : L("noMessagesInThisFolder")
  }
  private var folderHeader: some View {
    GeometryReader { area in
      let iconsOnly = area.size.width < 570 + 32 * buttons.extra
      let header = narrow ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4)) : AnyLayout(HStackLayout(spacing: 6))
      header {
        VStack(alignment: .leading, spacing: 4) {
          Text(m.searchesProfile ? L("mailSearchResults") : (m.unreadOnly ? L("unreadLabel") : (m.tag.isEmpty ? profile.displayFolder(m.folder) : m.tag)))
            .font(.system(size: 23, weight: .bold)).lineLimit(1)
          HStack(spacing: 6) {
            Text(m.searchesAll ? L("scopeAll") : profile.displayName).lineLimit(1).truncationMode(.middle)
            if m.searchesProfile || !["Отправленные", "Спам", "Корзина"].contains(m.folder) || !m.tag.isEmpty {
              Text(MailStyle.count(m.mailCount + m.drafts.count, .email))
                .fixedSize().padding(.horizontal, 5).padding(.vertical, 2)
                .background(MailStyle.field, in: RoundedRectangle(cornerRadius: 4))
            }
          }.font(.system(size: 11, weight: .medium)).foregroundStyle(MailStyle.muted)
        }
        if !narrow { Spacer(minLength: 2) }
        HStack(spacing: iconsOnly ? 6 : 10) {
          if !m.searchesProfile && !m.unreadOnly && !m.inDrafts {
            filterButton(L("conversations"), "bubble.left.and.bubble.right", active: m.prefs.grouped,
                         iconsOnly: iconsOnly, id: "group-threads", run: toggleThreads)
          }
          filterButton(L("flaggedOnly"), "flag", active: m.importantOnly,
                       iconsOnly: iconsOnly, id: "important-only") {
            m.importantOnly.toggle()
            anchor = nil
            m.resetList()
          }
          if !m.searchesProfile && m.tag.isEmpty && m.folder == "Корзина" {
            if m.purging.contains(profile.id) {
              ProgressView().controlSize(.small).accessibilityLabel(L("deletingTrash"))
                .help(L("deletingTrashPending"))
            } else {
              action(L("emptyTrash"), "trash", iconOnly: true, destructive: true) { m.confirmPurge(profile) }
            }
          }
          if !m.searchesProfile && !m.unreadOnly && m.tag.isEmpty && !systemFolders.dropFirst().contains(m.folder) {
            action(L("markAllAsRead"), "envelope.open", iconOnly: true) { m.readFolder = m.folder }
          }
        }
      }.padding(.horizontal, inset).frame(width: area.size.width, height: area.size.height, alignment: .leading)
    }.frame(height: narrow ? 104 : 75)
  }

  private func filterButton(_ title: String, _ symbol: String, active: Bool, iconsOnly: Bool,
                            id: String, run: @escaping () -> Void) -> some View {
    Button(action: run) {
      HStack(spacing: 5) {
        Image(systemName: symbol).font(.system(size: buttons.icon))
        if !iconsOnly { Text(title) }
      }.font(.system(size: buttons.text, weight: .semibold)).fixedSize()
        .padding(.horizontal, iconsOnly ? 4 : 8).frame(minWidth: buttons.side, minHeight: max(28, buttons.side))
        .foregroundStyle(active ? Color.accentColor : MailStyle.muted)
        .background(active ? Color.accentColor.opacity(0.12) : MailStyle.field, in: RoundedRectangle(cornerRadius: 7))
    }.buttonStyle(MailButtonStyle()).help(title).accessibilityLabel(title)
      .accessibilityValue(active ? L("enabled") : L("disabled")).accessibilityAddTraits(active ? .isSelected : [])
      .accessibilityIdentifier(id)
  }

  private func toggleThreads() {
    var prefs = m.prefs
    prefs.grouped.toggle()
    do {
      try m.save(prefs)
      anchor = nil
      m.navigate(to: 1)
      Task {
        let folder = m.folder
        if prefs.grouped && m.tag.isEmpty && !m.checked.isEmpty {
          var r = m.request("folderIDs", profile)
          r.folder = folder
          do {
            let ids = try await m.call(r, [Int64].self)
            if m.selected == profile.id && m.folder == folder && m.tag.isEmpty
              && m.prefs.grouped
            {
              m.checked.formIntersection(ids)
            }
          } catch { m.alert = error.localizedDescription }
        }
      }
    } catch { m.alert = error.localizedDescription }
  }

  @ViewBuilder private var draftList: some View {
    let entries = DraftEntry.merge(m.draftPage, m.rows, mirrored: m.mirroredDrafts[profile.id] ?? [])
    if let issue = m.draftIssues[profile.id] {
      Label(issue, systemImage: "icloud.slash").font(.caption).foregroundStyle(MailStyle.muted)
        .padding(.horizontal, inset).padding(.vertical, 8)
    }
    ForEach(Array(entries.enumerated()), id: \.element.id) { index, entry in
      if index == 0 || !Calendar.current.isDate(entry.date, inSameDayAs: entries[index - 1].date) {
        Text(dayTitle(entry.date)).font(.system(size: 11, weight: .bold)).foregroundStyle(MailStyle.muted)
          .padding(.horizontal, inset).frame(maxWidth: .infinity, alignment: .leading)
          .frame(height: 29).background(MailStyle.sidebar)
      }
      draftRow(entry)
      Divider()
    }
  }

  private func draftRow(_ entry: DraftEntry) -> some View {
    let checked = entry.remote.map { m.checked.contains($0.id) } ?? m.checkedDrafts.contains(entry.id)
    let editing = m.composing && m.draftProfile?.id == profile.id && m.draftKey == entry.id
    let source = entry.cloud ? L("onServer") : L("onThisMac")
    return HoverMailRow { hovered in
      HStack(spacing: rowGap) {
        selectionBox(checked, L("selectDraft")) {
          if let row = entry.remote { select(row) }
          else if !m.checkedDrafts.insert(entry.id).inserted { m.checkedDrafts.remove(entry.id) }
        }.accessibilityIdentifier("select-draft-" + entry.id)
        Button {
          if editing { return }
          if let row = entry.remote { Task { await m.editServerDraft(row) } }
          else { m.compose(savedKey: entry.id) }
        } label: {
          HStack(spacing: rowGap) {
            Image(systemName: entry.cloud ? "cloud" : "desktopcomputer")
              .font(.system(size: 15, weight: .medium)).foregroundStyle(entry.cloud ? Color.accentColor : MailStyle.muted)
              .frame(width: Columns.avatar, height: Columns.avatar)
              .background(MailStyle.field, in: Circle()).help(source)
              .frame(width: compact ? Columns.avatar : Columns.avatar + unreadWidth, alignment: .leading)
            if !compact {
              Text(verbatim: entry.recipient).fontWeight(.semibold).lineLimit(1)
                .frame(width: Columns.sender, alignment: .leading).help(entry.recipient)
            }
            VStack(alignment: .leading, spacing: 4) {
              if compact { Text(verbatim: entry.recipient).fontWeight(.semibold).lineLimit(1) }
              Text(verbatim: entry.subject).fontWeight(.medium).lineLimit(1)
              Text(verbatim: entry.preview).lineLimit(1).foregroundStyle(MailStyle.muted).font(.system(size: CGFloat(m.prefs.list) - 1))
            }.frame(maxWidth: .infinity, alignment: .leading).padding(.leading, compact ? 0 : Columns.gap)
            HStack(spacing: 5) {
              if entry.hasFiles { Image(systemName: "paperclip") }
              Text(entry.date.mailDate(date: .omitted, time: .shortened)).monospacedDigit()
                .help(entry.date.mailDate(date: .complete, time: .shortened))
            }.font(.caption).foregroundStyle(MailStyle.muted).fixedSize()
          }.font(.system(size: CGFloat(m.prefs.list))).frame(maxWidth: .infinity, alignment: .leading)
            .padding(.vertical, 9).contentShape(Rectangle())
        }.buttonStyle(MailButtonStyle()).accessibilityIdentifier("draft-" + entry.id)
          .accessibilityLabel([entry.recipient, entry.subject, source].joined(separator: ", "))
        Button {
          let remote = entry.remote.map { Set([$0.id]) } ?? []
          let warning = entry.remote != nil ? L("moveDraftToTrash")
            : L("deleteThisDraftFromYourMac")
          removing = DraftRemoval(local: remote.isEmpty ? [entry.id] : [], remote: remote,
                                  description: "\(entry.subject)\n\(warning)")
        } label: {
          Image(systemName: "trash").foregroundStyle(.red).font(.system(size: buttons.icon)).frame(width: buttons.inline, height: max(24, buttons.inline))
        }.buttonStyle(MailButtonStyle()).help(L("deleteDraft")).accessibilityLabel(L("deleteDraft"))
          .accessibilityIdentifier("delete-draft-" + entry.id)
          .padding(.leading, compact ? 0 : rowGap + buttons.inline)
      }.padding(.horizontal, inset)
        .background(checked || editing ? Color.accentColor.opacity(0.10) : hovered ? MailStyle.field : Color.clear)
    }
  }

  private func datedRow(_ row: Letter, startsDay: Bool) -> some View {
    let date = Date(timeIntervalSince1970: Double(row.Date))
    return VStack(alignment: .leading, spacing: 0) {
      if startsDay {
        Text(dayTitle(date)).font(.system(size: 11, weight: .bold)).foregroundStyle(MailStyle.muted)
          .padding(.horizontal, inset).frame(maxWidth: .infinity, alignment: .leading)
          .frame(height: 29).background(MailStyle.sidebar)
      }
      HoverMailRow { hovered in mailRow(row, date: date, hovered: hovered) }
      Rectangle().fill(MailStyle.line).frame(height: 1)
    }
  }

  private func mailRow(_ row: Letter, date: Date, hovered: Bool) -> some View {
    let ids = Set(row.selectionIDs)
    let current = m.opened == row.id || m.opened.map(ids.contains) == true
    let showRecipient =
      row.FromSent == true && (m.folder == "Отправленные" || !m.tag.isEmpty || row.LocalFolder == "Отправленные")
      && !(m.groupList && (row.Count > 1 || row.replyParent != nil))
    let name =
      showRecipient && !row.To.isEmpty ? row.To : (row.Sender.isEmpty ? row.Address : row.Sender)
    return HStack(spacing: rowGap) {
      selectionBox(ids.isSubset(of: m.checked), partial: !ids.isDisjoint(with: m.checked), L("selectMessage")) { select(row) }.accessibilityIdentifier(
        "select-" + String(row.id))
      ZStack {
        Button { activate(row) } label: {
          Rectangle().fill(.clear).contentShape(Rectangle())
        }.buttonStyle(.plain).focusEffectDisabled()
          .accessibilityLabel([name, row.displaySubject, row.snippet].joined(separator: ", "))
          .accessibilityValue(row.Seen ? L("read") : L("unread"))
          .accessibilityAddTraits(current ? .isSelected : [])
          .accessibilityAction(named: Text(L("messageLabels"))) { labeling = row }
          .accessibilityIdentifier("letter-" + String(row.id))
        HStack(spacing: layout == .outline && row.Count > 1 ? Columns.gap : 0) {
          if narrow && row.Count > 1 {
            VStack(alignment: .leading, spacing: 4) {
              HStack(spacing: 3) {
                threadButton(row, arrowOnly: true)
                Text(row.topic).fontWeight(.semibold).allowsHitTesting(false)
              }
              HStack(spacing: 3) {
                if !row.Seen { unreadButton(row) }
                threadButton(row)
                Spacer(minLength: 0)
                compactMetadata(row, date: date, hovered: hovered)
              }
            }
          } else if layout == .outline && row.Count > 1 {
            threadButton(row, arrowOnly: true)
            if !row.Seen { unreadButton(row) }
            Text(row.topic).fontWeight(.semibold).allowsHitTesting(false).frame(maxWidth: .infinity, alignment: .leading)
            threadButton(row)
            compactMetadata(row, date: date, hovered: hovered)
          } else {
            if !narrow {
              SenderAvatar(name: name, address: showRecipient ? row.Recipients?.first ?? "" : row.Address,
                           size: Columns.avatar, allowDownload: m.prefs.allowLogoRequests)
                .allowsHitTesting(false).accessibilityHidden(true)
            }
            if row.Seen {
              Color.clear.frame(width: unreadWidth, height: unreadWidth).allowsHitTesting(false)
            } else {
              unreadButton(row)
            }
            if layout == .columns {
              sender(name, row).frame(width: Columns.sender, alignment: .leading).allowsHitTesting(false)
              VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 7) {
                  subject(row)
                  if row.Count > 1 { threadButton(row) }
                }
                preview(row).allowsHitTesting(false)
              }.frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, Columns.gap)
              VStack(alignment: .trailing, spacing: 4) {
                metadata(row, date)
                folderCaption(row)
              }.allowsHitTesting(false)
            } else {
              VStack(alignment: .leading, spacing: 4) {
                HStack {
                  sender(name, row).allowsHitTesting(false)
                  Spacer(minLength: 3)
                  compactMetadata(row, date: date, hovered: hovered)
                }
                HStack {
                  subject(row)
                  Spacer(minLength: 2)
                  folderCaption(row)
                  if row.Count > 1 { threadButton(row) }
                }
                if layout == .stacked { preview(row).allowsHitTesting(false) }
              }
            }
          }
        }.font(.system(size: m.prefs.list))
      }.frame(maxWidth: .infinity)
      if !compact { rowActions(row, hovered: hovered) }
    }.lineLimit(1).padding(.horizontal, inset).frame(height: layout.height(font: m.prefs.list, group: row.Count > 1, buttons: buttons))
      .background(
        current || !ids.isDisjoint(with: m.checked) ? Color.accentColor.opacity(0.10)
          : row.Flagged == true ? MailStyle.adaptive(0xfffacb, 0x494024)
          : hovered ? MailStyle.adaptive(0xf8faff, 0x293040) : MailStyle.paper
      )
      .environment(\.enclosingHandCursor, true)
      .overlay { PointingHandArea().allowsHitTesting(false) }
      .contentShape(.dragPreview, Rectangle())
      .onDrag {
        m.beginDrag(MailDrag(profile: profile.id, ids: Array(ids.isDisjoint(with: m.checked) ? ids : m.checked)))
      }
  }
  @ViewBuilder private func rowActions(_ row: Letter, hovered: Bool) -> some View {
      ImportantButton(marked: row.Flagged == true, inline: true) { m.setImportant(row, profile: profile) }
        .frame(width: buttons.inline)
        .accessibilityIdentifier("important-" + String(row.id))
        .opacity(hovered || row.Flagged == true ? 1 : 0)
        .allowsHitTesting(hovered || row.Flagged == true)
      Button {
        labeling = row
      } label: {
        Image(systemName: "tag").font(.system(size: buttons.icon)).frame(width: buttons.inline, height: buttons.inline)
      }
      .buttonStyle(MailButtonStyle()).foregroundStyle(MailStyle.muted).help(L("messageLabels")).opacity(
        hovered ? 1 : 0
      ).allowsHitTesting(hovered).accessibilityHidden(!hovered)
      .accessibilityIdentifier("tag-" + String(row.id))
  }

  @ViewBuilder private func compactMetadata(_ row: Letter, date: Date, hovered: Bool) -> some View {
    if hovered {
      HStack(spacing: 4) { rowActions(row, hovered: true) }.fixedSize()
    } else {
      HStack(spacing: 3) {
        if row.Flagged == true { Image(systemName: "flag.fill").font(.caption).foregroundStyle(.red) }
        metadata(row, date)
      }.allowsHitTesting(false)
    }
  }

  @ViewBuilder private func displayEntry(_ row: Letter, startsDay: Bool, child: Letter?) -> some View {
    if let child { memberRow(child).id(child.id) }
    else { datedRow(row, startsDay: startsDay).id(row.id) }
  }

  private func threadButton(_ row: Letter, arrowOnly: Bool = false) -> some View {
    let open = expanded[row.id] != nil
    let count = MailStyle.count(row.Count, .email)
    return Button {
      if open { expanded[row.id] = nil; loadingThreads[row.id] = nil }
      else { loadMembers(row) }
    } label: {
      if arrowOnly {
        Image(systemName: open ? "chevron.down" : "chevron.right")
          .font(.system(size: buttons.text, weight: .semibold)).frame(width: buttons.inline, height: max(24, buttons.inline))
      } else {
        HStack(spacing: 4) {
          if layout == .stacked { Image(systemName: "bubble.left.and.bubble.right") }
          Text(layout == .columns ? count : String(row.Count)).monospacedDigit()
        }.font(.system(size: max(buttons.text, m.prefs.list - 2), weight: .bold)).fixedSize()
          .padding(.horizontal, 7).frame(minHeight: max(22, buttons.inline))
          .foregroundStyle(scheme == .dark ? Color.black : Color.white)
          .background(MailStyle.accent(m.prefs.accent), in: RoundedRectangle(cornerRadius: 6))
      }
    }.buttonStyle(MailButtonStyle()).help(open ? L("collapseConversation") : L("expandConversation"))
      .accessibilityLabel((open ? L("collapseConversationPrefix") : L("expandConversationPrefix")) + count)
      .accessibilityIdentifier((arrowOnly ? "thread-chevron-" : "thread-count-") + String(row.id))
  }

  private func loadMembers(_ row: Letter) {
    let token = UUID(), revision = m.listRevision
    loadingThreads[row.id] = token
    if expanded[row.id] == nil { expanded[row.id] = [] }
    var r = m.request("threadOutline", profile)
    r.id = row.id
    r.importantOnly = m.importantOnly
    if r.importantOnly { r.ids = row.memberIDs }
    Task {
      do {
        let children = try await m.call(r, [Letter].self)
        guard m.selected == profile.id, revision == m.listRevision, loadingThreads[row.id] == token else { return }
        expanded[row.id] = children
        loadingThreads[row.id] = nil
      } catch {
        guard m.selected == profile.id, revision == m.listRevision, loadingThreads[row.id] == token else { return }
        expanded[row.id] = nil
        loadingThreads[row.id] = nil
        m.alert = error.localizedDescription
      }
    }
  }

  private func memberRow(_ child: Letter) -> some View {
    let mine = child.FromSent == true || child.Address.caseInsensitiveCompare(profile.address) == .orderedSame
    let name = mine ? L("you") : (child.Sender.isEmpty ? child.Address : child.Sender)
    let ids = Set(child.memberIDs)
    let selected = m.opened == child.id || !ids.isDisjoint(with: m.checked)
    return VStack(spacing: 0) {
      HStack(spacing: 8) {
        Rectangle().fill(MailStyle.line).frame(width: 2)
        selectionBox(ids.isSubset(of: m.checked), partial: !ids.isDisjoint(with: m.checked), L("selectMessage")) {
          if ids.isSubset(of: m.checked) { m.checked.subtract(ids) } else { m.checked.formUnion(ids) }
        }.accessibilityIdentifier("select-member-" + String(child.id))
        Button {
          Task { await m.read(child, revealMember: true) }
        } label: {
          HStack(spacing: 8) {
            SenderAvatar(name: name, address: child.Address, size: 26, allowDownload: m.prefs.allowLogoRequests)
            VStack(alignment: .leading, spacing: 3) {
              HStack {
                Text(name).fontWeight(.semibold)
                Spacer(minLength: 2)
                Text(Date(timeIntervalSince1970: Double(child.Date)), style: .time)
                  .font(.caption).foregroundStyle(MailStyle.muted)
              }
              preview(child)
            }
          }.lineLimit(1).contentShape(Rectangle())
        }.buttonStyle(MailButtonStyle()).accessibilityIdentifier("thread-member-" + String(child.id))
          .accessibilityAddTraits(selected ? .isSelected : [])
      }.padding(.leading, inset + buttons.inline + rowGap).padding(.trailing, inset)
        .font(.system(size: m.prefs.list))
        .frame(height: MailListLayout.memberHeight(m.prefs.list))
        .background(selected ? Color.accentColor.opacity(0.13) : MailStyle.sidebar)
      Rectangle().fill(MailStyle.line).frame(height: 1)
    }
  }

  private func activate(_ row: Letter) {
    if !NSEvent.modifierFlags.intersection([.command, .shift, .control]).isEmpty {
      select(row)
    } else {
      Task { await m.read(row, revealMember: m.searchesProfile) }
    }
  }
  private func selectionBox(_ all: Bool, partial: Bool = false, _ title: String, _ change: @escaping () -> Void)
    -> some View
  {
    return Button(action: change) {
      Image(systemName: all ? "checkmark.square.fill" : partial ? "minus.square.fill" : "square")
        .font(.system(size: 16 + buttons.extra)).foregroundStyle(
          all || partial ? Color.accentColor : MailStyle.muted)
        .frame(width: buttons.inline, height: max(24, buttons.inline)).contentShape(Rectangle())
    }.buttonStyle(MailButtonStyle()).accessibilityLabel(title).accessibilityValue(
      all ? L("selectedLabel") : partial ? L("partiallySelected") : L("notSelected"))
  }
  private func select(_ row: Letter) {
    var ids = Set(row.selectionIDs)
    let remove = ids.isSubset(of: m.checked)
    if NSEvent.modifierFlags.contains(.shift), let anchor,
      let a = m.rows.firstIndex(where: { $0.id == anchor }),
      let b = m.rows.firstIndex(where: { $0.id == row.id })
    {
      ids = Set(m.rows[min(a, b)...max(a, b)].flatMap(\.selectionIDs))
    }
    if remove { m.checked.subtract(ids) } else { m.checked.formUnion(ids) }
    anchor = row.id
  }
  private func changePage(_ step: Int) {
    m.navigate(to: max(1, m.lastPage + step))
    anchor = nil
  }
  private func move(_ target: String) {
    m.moveSelection = MoveSelection(profile: profile, ids: Array(m.checked), target: target)
  }
  private func unreadButton(_ row: Letter) -> some View {
    let title = row.Count > 1 ? L("markConversationAsRead") : L("markMessageAsRead")
    return Button {
      m.flag(profile, ids: row.selectionIDs)
    } label: {
      Circle().fill(Color.accentColor).frame(width: 10 + buttons.extra, height: 10 + buttons.extra)
        .frame(width: unreadWidth, height: unreadWidth).contentShape(Rectangle())
    }.buttonStyle(MailButtonStyle()).help(title).accessibilityLabel(title)
      .accessibilityIdentifier("mark-read-" + String(row.id))
  }
  private func sender(_ name: String, _ row: Letter) -> some View {
    Text(name).fontWeight(row.Seen ? .semibold : .bold)
  }
  private func subject(_ row: Letter) -> some View {
    Text(row.displaySubject).fontWeight(.semibold).allowsHitTesting(false)
  }
  private func preview(_ row: Letter) -> some View {
    Text(row.Body.split(whereSeparator: \.isWhitespace).joined(separator: " ")).font(
      .system(size: m.prefs.list - 1)
    ).foregroundStyle(MailStyle.muted)
  }
  @ViewBuilder private func folderCaption(_ row: Letter) -> some View {
    if let folder = row.LocalFolder {
      HStack(spacing: 4) {
        Image(systemName: MailStyle.folderIcon(folder))
        Text(profile.folderNames?[folder] ?? folderTitle(folder)).truncationMode(.middle)
      }.font(.caption).foregroundStyle(MailStyle.muted)
        .frame(maxWidth: layout == .outline ? 92 : 150, alignment: .trailing)
        .help(folderTitle(folder)).accessibilityElement(children: .combine)
        .accessibilityLabel(L("folder") + profile.displayFolder(folder))
        .accessibilityIdentifier("letter-folder-" + String(row.id))
        .allowsHitTesting(false)
    }
  }
  private func metadata(_ row: Letter, _ date: Date) -> some View {
    HStack(spacing: 5) {
      if let tags = row.Tags, let first = tags.first {
        MailTag(name: first, dotOnly: compact, extra: tags.count - 1)
          .help(tags.joined(separator: ", ")).accessibilityLabel(
            L("labelsLabel") + tags.joined(separator: ", "))
      }
      if row.FromSent == true && !m.unreadOnly && m.tag.isEmpty && m.folder != "Отправленные" && !m.prefs.grouped {
        Image(systemName: "paperplane").help(L("fromSent")).accessibilityLabel(
          L("fromSent"))
      }
      if row.HasFiles == true { Image(systemName: "paperclip") }
      Text(date.mailDate(date: .omitted, time: .shortened)).monospacedDigit()
        .help(date.mailDate(date: .complete, time: .shortened))
    }.font(.caption).foregroundStyle(MailStyle.muted)
  }
  private func dayTitle(_ d: Date) -> String {
    if Calendar.current.isDateInToday(d) { return L("today") }
    if Calendar.current.isDateInYesterday(d) { return L("yesterday") }
    return d.formatted(.dateTime.day().month(.wide).locale(AppLanguage.current.locale))
  }
  private func action(_ title: String, _ image: String, iconOnly: Bool, destructive: Bool = false, _ run: @escaping () -> Void)
    -> some View
  {
    Button(action: run) {
      HStack(spacing: 5) {
        Image(systemName: image).font(.system(size: buttons.icon))
        if !iconOnly { Text(title).fontWeight(.semibold) }
      }.mailActionLabel()
    }
    .buttonStyle(MailButtonStyle()).foregroundStyle(destructive ? Color.red : MailStyle.muted).accessibilityLabel(title).accessibilityIdentifier(
      "action-" + title
    ).help(
      title)
  }
}

private struct FolderSelectionScope: Hashable {
  let profile: UUID
  let folder, tag, query: String
  let scope: MailSearchScope
  let important, unread: Bool
}

private struct FolderSelectionMenu: View {
  @Environment(\.mailButtonSize) private var buttons
  let profile: Profile
  @EnvironmentObject private var m: MailModel
  @ViewState private var selecting = false

  var body: some View {
    let filtered = m.unreadOnly || !m.tag.isEmpty || !m.query.isEmpty || m.importantOnly
    let select = m.searchesProfile ? L("selectWithoutDrafts") : filtered ? L("selectAllResults") : L("selectEntireFolder")
    let clear = L("clearSelection")
    let choices = m.checked.isEmpty && m.checkedDrafts.isEmpty ? [select] : [select, clear]
    ChoiceMenu(title: L("selectMessages"), choices: choices,
               symbol: { $0 == clear ? "xmark" : filtered ? "line.3.horizontal.decrease.circle" : "folder" },
               choose: { key in
                 if key == clear { m.checked = []; m.checkedDrafts = [] }
                 else { selecting = true }
               }) {
      Image(systemName: "chevron.down").font(.system(size: buttons.text - 2, weight: .semibold))
        .frame(width: buttons.side, height: max(24, buttons.side))
    }.disabled(selecting || m.listLoading || (m.mailCount == 0 && m.drafts.isEmpty))
      .task(id: selecting) {
        guard selecting else { return }
        let request = m.listRequest("folderIDs", profile)
        defer { if !Task.isCancelled { selecting = false } }
        do {
          let matches = try await m.call(request, [Int64].self)
          guard !Task.isCancelled, m.selected == profile.id, !m.searchesAll,
                m.searchesProfile == request.allFolders,
                (m.searchesProfile || (m.folder == request.folder && m.unreadOnly == request.unreadOnly && m.tag == request.tag)),
                m.query == request.query,
                m.importantOnly == request.importantOnly else { return }
          m.checked = Set(matches)
          m.checkedDrafts = Set(m.drafts.map(\.id))
        } catch { if !Task.isCancelled { m.alert = error.localizedDescription } }
      }
  }
}

private struct HoverMailRow<Content: View>: View {
  @ViewState private var hovered = false
  @ViewBuilder let content: (Bool) -> Content
  var body: some View { content(hovered).onHover { hovered = $0 } }
}

struct MessageLabelsPanel: View {
  @Environment(\.mailButtonSize) private var buttons
  let row: Letter, profile: Profile
  @EnvironmentObject var m: MailModel
  @Environment(\.dismiss) var dismiss
  @ViewState private var chosenLabels = Set<String>()
  @ViewState private var labelName = ""
  @ViewState private var saving = false

  var body: some View {
    VStack(alignment: .leading, spacing: 0) {
      HStack {
        Text(L("messageLabels")).font(.title2.bold())
        Spacer()
        Button {
          dismiss()
        } label: {
          Image(systemName: "xmark").mailIcon()
        }
        .buttonStyle(MailButtonStyle()).accessibilityLabel(L("closeWindow"))
      }.padding(.horizontal, 22).frame(height: 58)
      Divider()
      VStack(alignment: .leading, spacing: 13) {
        Text(row.displaySubject).foregroundStyle(MailStyle.muted).lineLimit(2)
        VStack(alignment: .leading, spacing: 5) {
          Text(L("availableLabels")).bold()
          if m.tags.isEmpty {
            Text(L("noLabelsYet")).foregroundStyle(MailStyle.muted)
          } else {
            ScrollView {
              VStack(spacing: 4) {
                ForEach(m.tags, id: \.self) { tag in
                  Button {
                    if !chosenLabels.insert(tag).inserted { chosenLabels.remove(tag) }
                  } label: {
                    HStack(spacing: 8) {
                      Image(systemName: chosenLabels.contains(tag) ? "checkmark.square.fill" : "square")
                        .foregroundStyle(chosenLabels.contains(tag) ? Color.accentColor : MailStyle.muted)
                        .font(.system(size: 16 + buttons.extra))
                      Circle().fill(m.labelCounts[tag]?.tint ?? .accentColor).frame(width: 8, height: 8)
                      Text(tag)
                      Spacer()
                    }.padding(.horizontal, 7).frame(height: 32 + buttons.extra).contentShape(Rectangle())
                  }.buttonStyle(MailButtonStyle()).accessibilityLabel(tag)
                    .accessibilityValue(chosenLabels.contains(tag) ? L("selectedLabel") : L("noneSelected"))
                }
              }
            }.frame(height: min(220, CGFloat(m.tags.count) * (36 + buttons.extra) - 4))
          }
        }
        VStack(alignment: .leading, spacing: 5) {
          Text(L("newLabel")).bold()
          TextField(L("forExampleReview"), text: $labelName).textFieldStyle(.plain)
            .accessibilityIdentifier("new-label-name")
            .padding(.horizontal, 9).frame(height: 37)
            .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(MailStyle.line).allowsHitTesting(false))
        }
      }.font(.system(size: 13)).padding(22)
      Divider()
      HStack(spacing: 8) {
        Spacer()
        DialogButton(L("cancel")) { dismiss() }.accessibilityIdentifier("cancel-labels").keyboardShortcut(.cancelAction)
        DialogButton(L("saveLabels"), primary: true) { save() }.dialogKey()
      }.padding(.horizontal, 22).padding(.vertical, 13)
    }.frame(width: 530).background(MailStyle.paper).mailControls(accent: m.prefs.accent).onAppear { chosenLabels = Set(row.Tags ?? []) }
      .disabled(saving).interactiveDismissDisabled(saving)
  }
  private func save() {
    guard !saving else { return }
    saving = true
    var r = m.request("replaceTags", profile)
    r.id = row.id
    r.labels = Array(chosenLabels) + [labelName]
    Task {
      do {
        let _: Bool = try await m.call(r, Bool.self)
        await m.refresh()
        if m.selected == profile.id && m.thread.contains(where: { $0.id == row.id }) {
          let updated = try await m.localMessage(row.id, in: profile)
          if m.selected == profile.id, let i = m.thread.firstIndex(where: { $0.id == row.id }) {
            m.thread[i].Tags = updated.Tags
          }
        }
        dismiss()
      } catch {
        m.alert = error.localizedDescription
        dismiss()
      }
    }
  }
}
