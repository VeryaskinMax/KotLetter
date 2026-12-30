import AppKit
import SwiftUI

enum MailStyle {
  static func folderIcon(_ name: String) -> String {
    [
      "Входящие": "tray", "Отправленные": "paperplane", "Черновики": "doc",
      "Спам": "exclamationmark.shield", "Корзина": "trash",
    ][name] ?? "folder"
  }
  enum CountUnit: String { case message, email }

  static func count(_ n: Int, _ unit: CountUnit, grouped: Bool = false) -> String {
    let suffix = AppLanguage.current.plural(n)
    let number = grouped ? n.formatted(.number.locale(AppLanguage.current.locale)) : String(n)
    return number + " " + L(unit.rawValue + "." + suffix)
  }
  static func adaptive(_ light: Int, _ dark: Int) -> Color {
    Color(
      nsColor: NSColor(name: nil) { appearance in
        let hex = appearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? dark : light
        return NSColor(
          srgbRed: CGFloat(hex >> 16) / 255, green: CGFloat(hex >> 8 & 255) / 255,
          blue: CGFloat(hex & 255) / 255, alpha: 1)
      })
  }
  static let paper = adaptive(0xffffff, 0x20232b)
  static let sidebar = adaptive(0xf7f8fc, 0x191d25)
  static let field = adaptive(0xf3f5f9, 0x2d3240)
  static let ink = adaptive(0x19233a, 0xe7ebf5)
  static let muted = adaptive(0x52617a, 0xb5bfd2)
  static let line = adaptive(0xe6eaf2, 0x363e4c)
  static func accent(_ name: String) -> Color {
    switch name {
    case "Оранжевый": return adaptive(0xb94d14, 0xff9c69)
    case "Зелёный": return adaptive(0x147852, 0x6ad3a4)
    default: return adaptive(0x315de5, 0x839dff)
    }
  }
}

struct SenderAvatar: View {
  let name: String
  var address = ""
  var size: CGFloat = 33
  var allowDownload = false
  @ViewState private var downloaded: (String, NSImage)?
  private var domain: String {
    guard let at = address.lastIndex(of: "@") else { return "" }
    return String(address[address.index(after: at)...]).lowercased()
      .trimmingCharacters(in: CharacterSet.whitespacesAndNewlines.union(CharacterSet(charactersIn: ">")))
  }
  private static let brands = [
    "github.com": "github", "figma.com": "figma", "linear.app": "linear", "ozon.ru": "ozon",
    "notion.so": "notion", "notion.com": "notion", "makenotion.com": "notion",
  ]
  private static let bundled = Dictionary(uniqueKeysWithValues: Set(brands.values).compactMap { key in
    Bundle.main.image(forResource: key).map { (key, $0) }
  })
  private static func brand(for host: String) -> String? {
    if let match = Self.brands[host] { return match }
    return Self.brands.first { host.hasSuffix("." + $0.key) }?.value
  }
  private static let foregrounds = [
    (0x6a43a2,0xc0a1f0), (0x315e9c,0x9ebef8), (0x287057,0x88d1ab),
    (0x9d5629,0xf8b778), (0x9b4777,0xf5aac0), (0x4d53a4,0xb7b9ff)
  ].map(MailStyle.adaptive)
  private static let backgrounds = [
    (0xefe9fc,0x3b3149), (0xe0effe,0x293d53), (0xe5f3ed,0x293f36),
    (0xf9e9dc,0x49382b), (0xf8e9f2,0x493240), (0xe8ebfd,0x31354d)
  ].map(MailStyle.adaptive)
  private static let brandColors = ["figma":0xf1ecfc, "linear":0xeeedff, "notion":0xf0efef]
    .mapValues { MailStyle.adaptive($0,0xc6cbda) }
  private static let logoBackground = MailStyle.adaptive(0xedf0f6,0xc6cbda)
  @MainActor private static let decoded: NSCache<NSString, NSImage> = {
    let cache = NSCache<NSString, NSImage>()
    cache.countLimit = 256
    return cache
  }()
  var body: some View {
    let host = domain
    let brand = Self.brand(for: host)
    let identity = (address.isEmpty ? name : address).lowercased()
    let hash = identity.unicodeScalars.reduce(UInt32(0)) { $0 &* 31 &+ $1.value }
    let key = Int(hash % 6)
    let words = name.split { !$0.isLetter && !$0.isNumber }
    ZStack {
      if let image = brand.flatMap({ Self.bundled[$0] })
        ?? (allowDownload && downloaded?.0 == host ? downloaded?.1 : nil) {
        Circle().fill(Self.brandColors[brand ?? ""] ?? Self.logoBackground)
        Image(nsImage: image).resizable().scaledToFit().frame(
          width: size * 0.58, height: size * 0.58)
      } else {
        Circle().fill(Self.backgrounds[key])
        Text(
          words.isEmpty
            ? "?" : words.prefix(2).compactMap(\.first).map(String.init).joined().uppercased()
        )
        .font(.system(size: size / 3, weight: .bold)).foregroundStyle(Self.foregrounds[key])
      }
    }.frame(width: size, height: size)
      .accessibilityHidden(true)
      .task(id: allowDownload ? host : "") {
        guard allowDownload, brand == nil, !host.isEmpty else { downloaded = nil; return }
        if let cached = Self.decoded.object(forKey: host as NSString) { downloaded = (host, cached); return }
        if let data = await SenderLogos.shared.image(for: host), !Task.isCancelled,
          let image = NSImage(data: data) {
          Self.decoded.setObject(image, forKey: host as NSString)
          downloaded = (host, image)
        }
      }
  }
}

struct MailDrag: Codable {
  let profile: UUID
  var ids: [Int64] = []
  var folder: String?

}

struct MoveSelection: Identifiable {
  let id = UUID()
  let profile: Profile
  let ids: [Int64]
  let target: String
  // Folder-wide moves revalidate the exact confirmed IDs against this path.
  var sourceFolder: String?
}

private func senderKey(_ address: String) -> String {
  address.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
}

extension Profile {
  fileprivate func senderRules(to target: String, enabled: Bool) -> [String: Int] {
    var matches: [String: Int] = [:]
    for (index, rule) in rules.enumerated()
    where rule.enabled == enabled && rule.target == target && rule.field == "sender" && rule.op == "equals" {
      matches[senderKey(rule.value)] = index
    }
    return matches
  }

  func missingSenders(_ addresses: [String], to target: String) -> [String] {
    var known = Set(senderRules(to: target, enabled: true).keys)
    if target == "Спам" { known.formUnion(blocked.map(senderKey)) }
    return addresses.map(senderKey).filter { !$0.isEmpty && known.insert($0).inserted }
  }

  mutating func addSenderRules(_ addresses: [String], to target: String) -> [String] {
    guard !addresses.isEmpty else { return [] }
    let added = missingSenders(addresses, to: target)
    if target == "Спам" {
      blocked = (blocked + added).sorted()
    } else {
      let disabled = senderRules(to: target, enabled: false)
      for address in added {
        if let index = disabled[address] {
          rules[index].enabled = true
        } else {
          rules.append(Rule(name: address, field: "sender", op: "equals", value: address, target: target))
        }
      }
    }
    return added
  }
}

extension MailModel {
  func flag(_ p: Profile, ids: [Int64] = [], seen: Bool = true, folder: String? = nil) {
    var r = request(folder == nil ? "batchSeen" : "folderSeen", p)
    r.ids = ids
    r.seen = seen
    r.folder = folder ?? ""
    Task {
      do {
        let _: Bool = try await call(r, Bool.self)
        submitSeen(p)
        if selected == p.id {
          if let index = thread.firstIndex(where: { $0.id == opened && ids.contains($0.id) }) {
            thread[index].Seen = seen
          }
          await refresh()
        } else { await refreshUnread(p) }
      } catch { alert = error.localizedDescription }
    }
  }

  func currentMoveProfile(_ move: MoveSelection) throws -> Profile {
    guard let current = prefs.profiles.first(where: { $0.id == move.profile.id }),
      current.key == move.profile.key, current.pendingFolderRemoval == nil
    else { throw Failure(L("profileSettingsHaveChangedTryMoving")) }
    if let path = move.sourceFolder {
      guard current.imap == move.profile.imap, current.address == move.profile.address,
        canMoveFolderMailToTrash(current, path: path), move.target == "Корзина"
      else { throw Failure(L("profileSettingsHaveChangedTryMoving")) }
    }
    return current
  }

  @discardableResult
  func queueMove(_ move: MoveSelection, creatingRulesFor confirmed: [String] = []) async throws -> [String] {
    let allowed = Set(confirmed)
    let addresses = confirmed.isEmpty ? [] : try await selectionAddresses(move).filter { allowed.contains($0) }
    var r = request(move.sourceFolder == nil ? "batchMove" : "folderTrash", try currentMoveProfile(move))
    r.folder = move.sourceFolder ?? ""
    r.ids = move.ids
    r.target = move.target
    let _: Bool = try await call(r, Bool.self)
    var current = try currentMoveProfile(move)
    let added = current.addSenderRules(addresses, to: move.target)
    if !added.isEmpty { try replace(current) }
    if selected == move.profile.id { checked.subtract(move.ids) }
    if selected == move.profile.id, let opened, move.ids.contains(opened) {
      self.opened = nil
      thread = []
    }
    if current.syncPaused == true || (current.localFolderIDs ?? []).contains(move.target) {
      if selected == current.id { await refresh() } else { await refreshUnread(current) }
    } else {
      requestSync(current)
    }
    return added
  }

  func selectionAddresses(_ move: MoveSelection) async throws -> [String] {
    guard move.sourceFolder == nil else { return [] }
    var r = request("addresses", try currentMoveProfile(move))
    r.ids = move.ids
    r.target = move.target
    let senders = try await call(r, [String].self)
    return try currentMoveProfile(move).missingSenders(senders, to: move.target)
  }
}

struct RuleMoveMeter {
  private(set) var status = RuleMoveStatus.counting
  private(set) var counts: RuleMoveProgress?
  private var started: TimeInterval?
  private var baseline = 0
  private(set) var remaining: Int?

  var refreshing: Bool { (counts?.UpdateTotal ?? 0) > 0 }
  var done: Int { refreshing ? counts?.Updated ?? 0 : counts?.Moved ?? 0 }
  var total: Int { refreshing ? counts?.UpdateTotal ?? 0 : counts?.Total ?? 0 }

  mutating func receive(_ event: RuleMoveStatus, now: TimeInterval = ProcessInfo.processInfo.systemUptime) {
    let previousPhase = refreshing
    status = event
    remaining = nil
    switch event {
    case .waiting, .counting: counts = nil
    case .connecting(let value): counts = value
    case .retrying: break
    case .finished(let n): counts = RuleMoveProgress(Moved: n, Total: n)
    case .running(let value):
      counts = value
      // Exclude queueing, login and any previous stage from the estimate.
      if started == nil || refreshing != previousPhase || done < baseline {
        started = now
        baseline = done
      }
      if let started, done - baseline >= 3, done < total, now - started >= 1 {
        remaining = max(1, Int(ceil((now - started) * Double(total - done) / Double(done - baseline))))
      }
      return
    }
    started = nil
  }
}

private struct RuleMoveProgressView: View {
  let meter: RuleMoveMeter
  let destination: String
  private var heading: String {
    switch meter.status {
    case .waiting: return L("waitingForTheProfileToFinish")
    case .counting: return L("findingMatchingMessages")
    case .connecting: return L("preparingToMoveMessagesTo", destination)
    case .retrying: return L("reconnecting")
    case .running(let value):
      return meter.refreshing || value.Moved == value.Total
        ? L("updatingFolder", destination) : L("movingMessagesTo", destination)
    case .finished(let n):
      return n == 0 ? L("noOtherMessagesMatch") : L("moveComplete", destination)
    }
  }
  private var estimate: String {
    guard let seconds = meter.remaining else { return "" }
    if seconds < 60 { return L("time.secondsLeft", seconds) }
    if seconds < 3600 { return L("time.minutesLeft", seconds / 60, seconds % 60) }
    return L("time.hoursLeft", seconds / 3600, seconds % 3600 / 60)
  }
  var body: some View {
    VStack(alignment: .leading, spacing: 10) {
      HStack {
        Text(heading).font(.system(size: 14, weight: .semibold)).lineLimit(1).truncationMode(.middle)
        Spacer()
        if meter.total > 0 {
          Text("\(meter.done * 100 / meter.total) %").bold().foregroundStyle(Color.accentColor)
        }
      }
      if let counts = meter.counts, meter.total > 0 {
        ProgressView(value: Double(meter.done), total: Double(meter.total))
          .progressViewStyle(.linear).accessibilityLabel(meter.refreshing ? L("updatingFolderLabel") : L("movingMessages"))
          .accessibilityIdentifier("move-progress-bar")
        HStack {
          Text(L("movedOf", counts.Moved, counts.Total)).accessibilityIdentifier("move-count")
          if meter.refreshing { Text(L("updatedOf", counts.Updated, counts.UpdateTotal)) }
          Spacer()
          Text(estimate).accessibilityIdentifier("move-estimate")
        }.font(.system(size: 12)).foregroundStyle(MailStyle.muted)
      } else if meter.counts == nil {
        ProgressView().progressViewStyle(.linear)
      }
    }.monospacedDigit().frame(maxWidth: .infinity, minHeight: 66)
  }
}

struct MovePanel: View {
  @EnvironmentObject var m: MailModel
  let move: MoveSelection
  private enum Step { case loading, choose, moving, confirm, applying, queued }
  @ViewState private var step: Step
  @ViewState private var issue = ""
  @ViewState private var addresses: [String] = []
  @ViewState private var meter = RuleMoveMeter()
  init(move: MoveSelection) {
    self.move = move
    _step = ViewState(initialValue: move.sourceFolder == nil ? .loading : .choose)
  }
  private var busy: Bool { step == .moving || step == .applying }
  private var destination: String { L("quotedTitle", move.profile.displayFolder(move.target)) }
  private var moveKey: DialogKey { move.target == "Корзина" ? .delete : .confirm }
  private var title: String {
    switch step {
    case .confirm:
      return addresses.count == 1 ? L("applyThisRuleToExistingMessages") : L("applyTheseRulesToExistingMessages")
    case .applying, .queued: return L("movingMessages")
    default: return L("moveToLabel", destination)
    }
  }

  var body: some View {
    VStack(alignment: .leading, spacing: 0) {
      HStack {
        Text(title).font(.title2.bold())
        Spacer()
        Button {
          m.moveSelection = nil
        } label: {
          Image(systemName: "xmark").mailIcon()
        }
        .buttonStyle(MailButtonStyle()).accessibilityLabel(L("closeWindow")).disabled(busy)
      }.padding(.horizontal, 22).frame(height: 60)
      Divider()
      VStack(alignment: .leading, spacing: 12) {
        switch step {
        case .applying:
          RuleMoveProgressView(meter: meter, destination: destination)
        case .loading, .moving:
          HStack(spacing: 10) {
            ProgressView().controlSize(.small)
            Text(step == .loading ? L("checkingRules") : L("movingSelectedMessages"))
          }.frame(maxWidth: .infinity, minHeight: 60).accessibilityIdentifier("move-progress")
        case .choose:
          if let path = move.sourceFolder {
            let parents = m.folderTree(move.profile).ancestors(path).reversed()
            let source = (Array(parents) + [path]).map(move.profile.displayFolder).joined(separator: " / ")
            Text(move.profile.address).foregroundStyle(MailStyle.muted)
            Text(source + " → " + destination).font(.headline).lineLimit(3).truncationMode(.middle).help(source)
            Text(MailStyle.count(move.ids.count, .email, grouped: true))
            Text(L("folderTrashScope")).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
          } else {
            Text(MailStyle.count(move.ids.count, .email) + " · " + move.profile.displayName + " → " + destination)
          }
          if !addresses.isEmpty {
            Text(addresses.count == 1 ? L("createARuleForThisSender") : L("createRulesForTheseSenders")).font(.headline)
            senderList
            if move.target != "Спам", !Set(move.profile.senderRules(to: move.target, enabled: false).keys).isDisjoint(with: addresses) {
              Text(L("matchingDisabledRulesWillBeEnabled")).foregroundStyle(MailStyle.muted)
            }
          }
        case .confirm:
          Text(move.profile.displayName + " → " + destination).font(.headline)
          senderList
          Text(L("matchingMoveExplanation", destination))
            .fixedSize(horizontal: false, vertical: true)
          Text(addresses.count == 1 ? L("ifYouSkipThisStepThe") : L("ifYouSkipThisStepTheLabel"))
            .foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
        case .queued:
          Text(issue).fixedSize(horizontal: false, vertical: true)
        }
        if !issue.isEmpty && step != .queued { Text(issue).foregroundStyle(.red) }
      }.padding(22)
      if !busy && step != .loading {
        Divider()
        HStack {
          Spacer()
          if step == .confirm {
            DialogButton(L("skip")) { m.moveSelection = nil }.accessibilityIdentifier("skip-move-rules").keyboardShortcut(.cancelAction)
            DialogButton(L("apply"), primary: true, destructive: move.target == "Корзина") { apply() }
              .accessibilityIdentifier("apply-move-rules").dialogKey(moveKey)
          } else if step == .queued {
            DialogButton(L("close")) { m.moveSelection = nil }.dialogKey()
          } else {
            DialogButton(L("cancel")) { m.moveSelection = nil }.accessibilityIdentifier("cancel-move").keyboardShortcut(.cancelAction)
            DialogButton(addresses.isEmpty ? L("move") : L("moveOnly"),
                         primary: addresses.isEmpty, destructive: move.target == "Корзина") {
              submit(false)
            }.accessibilityIdentifier("confirm-move").dialogKey(addresses.isEmpty ? moveKey : nil)
            if !addresses.isEmpty {
              DialogButton(addresses.count == 1 ? L("moveAndCreateRule") : L("moveAndCreateRules"),
                           primary: true, destructive: move.target == "Корзина") { submit(true) }
                .accessibilityIdentifier("move-with-rule").dialogKey(moveKey)
            }
          }
        }.padding(.horizontal, 22).padding(.vertical, 13)
      }
    }.background(MailStyle.paper).frame(width: 656).interactiveDismissDisabled(busy).task {
      guard step == .loading else { return }
      do { addresses = try await m.selectionAddresses(move) } catch { issue = error.localizedDescription }
      step = .choose
    }
  }
  private var senderList: some View {
    ScrollView {
      LazyVStack(alignment: .leading, spacing: 5) {
        ForEach(addresses, id: \.self) { Text("•  " + $0) }
      }.frame(maxWidth: .infinity, alignment: .leading)
    }.frame(height: min(100, CGFloat(addresses.count) * 21))
  }
  private func submit(_ rules: Bool) {
    guard step == .choose else { return }
    issue = ""
    step = .moving
    Task {
      do {
        let added = try await m.queueMove(move, creatingRulesFor: rules ? addresses : [])
        if added.isEmpty { m.moveSelection = nil; return }
        addresses = added
        step = .confirm
      } catch { issue = error.localizedDescription; step = .choose }
    }
  }
  private func apply() {
    guard step == .confirm else { return }
    issue = ""
    meter = RuleMoveMeter()
    step = .applying
    Task {
      do {
        if let message = try await m.applyMoveRules(move, senders: addresses, progress: { meter.receive($0) }) {
          issue = message
          step = .queued
        } else {
          // Keep the final count readable even for a single local transaction.
          try? await Task.sleep(for: .milliseconds(900))
          if m.moveSelection?.id == move.id { m.moveSelection = nil }
        }
      } catch { issue = error.localizedDescription; step = .confirm }
    }
  }
}

struct PurgeSelection: Identifiable {
  let id = UUID()
  let profile: Profile
  let items: [TrashItem]
}
extension MailModel {
  func confirmPurge(_ p: Profile, ids: [Int64]? = nil) {
    guard !purging.contains(p.id) else { return }
    Task {
      var r = request("trashItems", p)
      r.group = ids == nil
      r.ids = ids ?? []
      do {
        let items = try await call(r, [TrashItem].self)
        if selected == p.id && !purging.contains(p.id) {
          if items.isEmpty {
            alert = L("trashIsEmpty")
          } else {
            purgeSelection = PurgeSelection(profile: p, items: items)
          }
        }
      } catch { alert = error.localizedDescription }
    }
  }
  func canMoveFolderMailToTrash(_ p: Profile, path: String) -> Bool {
    // The sidebar also shows implicit parents that have no mailbox of their own.
    path != "Корзина" && path != "Черновики" && localFolders(p.id).contains(path)
  }
  func confirmFolderTrash(_ p: Profile, path: String) async {
    guard canMoveFolderMailToTrash(p, path: path) else { return }
    var r = request("folderTrashIDs", p)
    r.folder = path
    do {
      let ids = try await call(r, [Int64].self)
      guard selected == p.id, folder == path, tag.isEmpty, moveSelection == nil else { return }
      let move = MoveSelection(profile: p, ids: ids, target: "Корзина", sourceFolder: path)
      _ = try currentMoveProfile(move)
      if ids.isEmpty {
        alert = L("noMessagesToMove")
      } else {
        moveSelection = move
      }
    } catch {
      if selected == p.id && folder == path { alert = error.localizedDescription }
    }
  }
}

struct LabelEdit: Identifiable {
  let id = UUID()
  let profile: Profile
  let name: String
  let deleting: Bool
}

struct LabelEditor: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.dismiss) var dismiss
  let edit: LabelEdit
  @ViewState private var name = ""
  @ViewState private var issue = ""
  @ViewState private var working = false
  var body: some View {
    VStack(alignment: .leading, spacing: 16) {
      Text(edit.deleting ? L("deleteLabelConfirmation", edit.name) : L("renameLabel")).font(
        .title2.bold())
      if edit.deleting {
        Text(L("theLabelWillBeRemovedFrom"))
      } else {
        TextField(L("labelName"), text: $name)
      }
      if !issue.isEmpty { Text(issue).foregroundStyle(.red) }
      HStack {
        Button(L("cancel")) { dismiss() }.keyboardShortcut(.cancelAction)
        Spacer()
        Button(edit.deleting ? L("delete") : L("save")) {
          guard !working else { return }
          working = true
          var r = m.request(edit.deleting ? "deleteTag" : "renameTag", edit.profile)
          r.name = edit.name
          r.target = name
          Task {
            defer { working = false }
            do {
              let _: Bool = try await m.call(r, Bool.self)
              if m.selected != edit.profile.id {
                await m.refreshUnread(edit.profile)
              } else if m.tag == edit.name {
                m.choose(
                  edit.profile, edit.deleting ? "Входящие" : "Метки", tag: edit.deleting ? "" : name
                )
              } else {
                await m.refresh()
              }
              dismiss()
            } catch { issue = error.localizedDescription }
          }
        }.disabled(!edit.deleting && name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
          .dialogKey(edit.deleting ? .delete : .confirm)
      }
    }.padding(20).frame(width: 420).onAppear { name = edit.name }
      .disabled(working).interactiveDismissDisabled(working)
  }
}

struct LabelInfo: Decodable, Equatable {
  let Count: Int, Color: Int
  var tint: SwiftUI.Color {
    let light = [0x6a43a2, 0x315e9c, 0x287057, 0x9d5629, 0x9b4777, 0x4d53a4]
    let dark = [0xccb4ed, 0x9ebef8, 0x99dbb3, 0xf5bd92, 0xffbbd0, 0xb7baff]
    return MailStyle.adaptive(light[Color % light.count], dark[Color % dark.count])
  }
}

struct MailTag: View {
  @Environment(\.mailButtonSize) private var buttons

  let name: String
  var interactive = false
  var dotOnly = false
  var extra = 0
  @EnvironmentObject var m: MailModel
  var body: some View {
    let color = m.labelCounts[name]?.tint ?? .accentColor
    HStack(spacing: 4) {
      Circle().frame(width: 6, height: 6)
      if !dotOnly { Text(name).lineLimit(1) }
      if extra > 0 { Text("+\(extra)") }
    }.font(.system(size: interactive ? buttons.text : 11)).foregroundStyle(color)
      .padding(.horizontal, 6).padding(.vertical, 3)
      .background(color.opacity(0.13), in: RoundedRectangle(cornerRadius: 5))
  }
}

struct ImportantButton: View {
  @Environment(\.mailButtonSize) private var buttons
  let marked: Bool
  var inline = false
  let action: () -> Void
  var body: some View {
    Button(action: action) {
      Image(systemName: marked ? "flag.fill" : "flag")
        .foregroundStyle(marked ? Color.red : MailStyle.muted)
        .font(.system(size: buttons.icon))
        .frame(width: inline ? buttons.inline : buttons.side, height: inline ? max(22, buttons.inline) : buttons.side)
    }.buttonStyle(MailButtonStyle())
      .help(marked ? L("removeFlag") : L("flagAsImportant"))
      .accessibilityLabel(L("important")).accessibilityValue(marked ? L("yes") : L("no"))
  }
}

struct DialogButton: View {
  @Environment(\.mailButtonSize) private var buttons
  let title: String, primary: Bool, destructive: Bool, action: () -> Void
  init(_ title: String, primary: Bool = false, destructive: Bool = false, action: @escaping () -> Void) {
    self.title = title
    self.primary = primary
    self.destructive = destructive
    self.action = action
  }
  var body: some View {
    Button(action: action) {
      Text(title).font(.system(size: max(13, buttons.text), weight: .semibold))
        .padding(.horizontal, 12).frame(minHeight: 36 + buttons.extra)
      .foregroundStyle(primary ? Color.white : (destructive ? Color.red : MailStyle.ink))
      .background(
        primary ? (destructive ? Color.red : Color.accentColor) : MailStyle.paper, in: RoundedRectangle(cornerRadius: 7)
      )
      .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(primary ? .clear : MailStyle.line))
    }.buttonStyle(MailButtonStyle())
  }
}
