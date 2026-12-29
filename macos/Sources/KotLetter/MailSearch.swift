import SwiftUI

enum MailSearchScope: String, CaseIterable {
  case folder, profile, all

  var symbol: String {
    switch self {
    case .folder: "folder"
    case .profile: "person.crop.circle"
    case .all: "person.2"
    }
  }
}

// SQLite IDs and draft filenames are unique only within one mailbox.
struct MailSearchHit: Identifiable, Equatable {
  enum Item: Equatable {
    case letter(Letter)
    case draft(LocalDraft)
  }
  let owner: UUID
  let item: Item
  var id: String {
    switch item {
    case .letter(let row): owner.uuidString + "/mail/" + String(row.id)
    case .draft(let file): owner.uuidString + "/draft/" + file.id
    }
  }
  var stamp: Int64 {
    switch item {
    case .letter(let row): row.Date
    case .draft(let file): Int64(file.date.timeIntervalSince1970)
    }
  }
  var folder: String {
    switch item {
    case .letter(let row): row.LocalFolder ?? "Входящие"
    case .draft: "Черновики"
    }
  }
}

struct SearchScopeMenu: View {
  @EnvironmentObject private var m: MailModel
  let focus: () -> Void

  private func title(_ scope: MailSearchScope) -> String {
    switch scope {
    case .folder: m.unreadOnly ? L("unreadLabel") : (m.tag.isEmpty ? L("scopeFolder") : L("scopeTag"))
    case .profile: L("scopeProfile")
    case .all: L("scopeAll")
    }
  }

  var body: some View {
    ChoiceMenu(title: L("searchScope"), choices: MailSearchScope.allCases.map(\.rawValue),
      selected: m.searchScope.rawValue, label: { title(MailSearchScope(rawValue: $0) ?? .profile) },
      symbol: { MailSearchScope(rawValue: $0)?.symbol ?? "magnifyingglass" },
      identifier: "search-scope", choose: { key in
        if let scope = MailSearchScope(rawValue: key) { m.setSearchScope(scope); focus() }
      }) {
        HStack(spacing: 5) {
          ViewThatFits(in: .horizontal) {
            Text(title(m.searchScope)).fixedSize()
            Image(systemName: m.searchScope.symbol)
          }
          Image(systemName: "chevron.down").font(.system(size: m.prefs.buttonSize.text - 2, weight: .bold))
        }.mailActionLabel().fontWeight(.semibold).foregroundStyle(Color.accentColor)
      }
  }
}

// Mixed-profile rows have no profile-local selection, drag or bulk action.
struct SearchResultRow: View {
  @EnvironmentObject private var m: MailModel
  let hit: MailSearchHit
  let profile: Profile
  @ViewState private var hovered = false

  private var content: (name: String, subject: String, snippet: String, seen: Bool, current: Bool) {
    let active = m.selected == profile.id
    switch hit.item {
    case .letter(let row):
      let name = row.FromSent == true || hit.folder == "Черновики" ? row.To : (row.Sender.isEmpty ? row.Address : row.Sender)
      return (name, row.displaySubject, row.snippet, row.Seen, active && m.opened == row.id)
    case .draft(let file):
      return (file.to, file.displaySubject, file.snippet, true, active && m.composing && m.draftKey == file.id)
    }
  }

  var body: some View {
    let text = content
    let source = profile.displayName + " · " + profile.displayFolder(hit.folder)
    Button {
      Task { await m.openSearchHit(hit) }
    } label: {
      HStack(spacing: 10) {
        SenderAvatar(name: text.name, size: 33)
        VStack(alignment: .leading, spacing: 4) {
          HStack {
            Text(verbatim: text.name).fontWeight(text.seen ? .medium : .bold)
            Spacer(minLength: 4)
            Text(Date(timeIntervalSince1970: Double(hit.stamp)).mailDate(date: .abbreviated, time: .shortened))
              .font(.caption).foregroundStyle(MailStyle.muted).fixedSize()
          }
          Text(verbatim: text.subject).fontWeight(.semibold)
          Text(verbatim: text.snippet).foregroundStyle(MailStyle.muted)
          Label(source, systemImage: MailStyle.folderIcon(hit.folder)).font(.caption).foregroundStyle(Color.accentColor)
            .help(profile.address + " · " + hit.folder)
        }.lineLimit(1)
      }.font(.system(size: m.prefs.list)).frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 14).padding(.vertical, 10).contentShape(Rectangle())
    }.buttonStyle(MailButtonStyle()).accessibilityIdentifier("search-hit-" + hit.id)
      .accessibilityLabel([source, text.name, text.subject].joined(separator: ", "))
      .background(text.current ? Color.accentColor.opacity(0.10) : hovered ? MailStyle.field : MailStyle.paper)
      .onHover { hovered = $0 }
    Divider()
  }
}
