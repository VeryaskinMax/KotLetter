import SwiftUI

struct RulesPanel: View {
  @EnvironmentObject var m: MailModel
  @ViewState private var owner: UUID?
  @ViewState private var search = ""
  @ViewState private var editing: Rule?
  @ViewState private var deleting: Rule?
  @ViewState private var draft = Rule()
  @ViewState private var blockAddress = ""
  @ViewState private var addingBlock = false
  @ViewState private var issue = ""
  @ViewState private var apply = false
  @FocusState private var nameFocus: Bool
  @FocusState private var searchFocus: Bool
  private var account: Profile? { m.prefs.profiles.first { $0.id == owner } ?? m.profile }
  private let fields = [
    ("sender", L("senderAddress")), ("domain", L("senderDomain")), ("subject", L("subject")),
  ]
  private func fieldName(_ rule: Rule) -> String { fields.first { $0.0 == rule.field }?.1 ?? "" }
  private func description(_ rule: Rule) -> String {
    let target = account?.displayFolder(rule.target) ?? folderTitle(rule.target)
    return rule.op == "equals"
      ? L("ruleEquals", fieldName(rule), rule.value, target)
      : L("ruleContains", fieldName(rule), rule.value, target)
  }
  private func save(_ change: (inout Profile) -> Void) -> Bool {
    guard var p = account else { return false }
    change(&p)
    do {
      try m.replace(p)
      issue = ""
      return true
    } catch {
      issue = error.localizedDescription
      return false
    }
  }
  private func begin(_ rule: Rule) {
    draft = rule
    editing = rule
    issue = ""
    nameFocus = true
  }
  private func close() {
    if editing != nil {
      editing = nil
      issue = ""
    } else {
      m.sheet = nil
    }
  }
  private func icon(_ title: String, _ symbol: String, _ action: @escaping () -> Void) -> some View
  {
    Button(action: action) { Image(systemName: symbol).frame(width: 24, height: 26) }
      .buttonStyle(MailButtonStyle()).foregroundStyle(symbol == "trash" ? Color.red : MailStyle.muted).help(title)
      .accessibilityLabel(title)
  }
  private func button(_ title: String, primary: Bool = false, action: @escaping () -> Void)
    -> some View
  {
    DialogButton(title, primary: primary, action: action)
  }
  private func field<V: View>(_ title: String, @ViewBuilder content: () -> V) -> some View {
    VStack(alignment: .leading, spacing: 5) {
      Text(title).font(.system(size: 13, weight: .semibold))
      content().labelsHidden().textFieldStyle(.plain).padding(.horizontal, 9)
        .frame(maxWidth: .infinity, alignment: .leading).frame(height: 36)
        .background(MailStyle.paper, in: RoundedRectangle(cornerRadius: 7))
        .overlay(
          RoundedRectangle(cornerRadius: 7).strokeBorder(MailStyle.line).allowsHitTesting(false)
        )
        .accessibilityLabel(title)
    }
  }
  var body: some View {
    VStack(alignment: .leading, spacing: 0) {
      HStack {
        Text(
          editing != nil
            ? (account?.rules.contains(where: { $0.id == draft.id }) == true
              ? L("editRule") : L("newRule"))
            : m.rulesFolder.map { L("rulesFor", account?.displayFolder($0) ?? folderTitle($0)) } ?? L("mailRules")
        )
        .font(.system(size: 19, weight: .bold))
        Spacer()
        icon(L("closeWindow"), "xmark", close)
      }.padding(.horizontal, 22).frame(height: 60)
      Divider()
      if let p = account {
        if editing != nil { editor(p) } else { list(p) }
      }
      if !issue.isEmpty { Text(issue).foregroundStyle(.red).padding(.horizontal, 22) }
      Divider()
      HStack {
        if editing != nil {
          Spacer()
          button(L("cancel"), action: close).keyboardShortcut(.cancelAction)
          button(L("saveRule"), primary: true) {
            if save({ p in
              if let i = p.rules.firstIndex(where: { $0.id == draft.id }) {
                p.rules[i] = draft
              } else {
                p.rules.append(draft)
              }
            }) {
              editing = nil
              search = ""
            }
          }.disabled(
            draft.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
              || draft.value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            .accessibilityIdentifier("save-rule").dialogKey()
        } else {
          if m.rulesFolder != nil { button(L("allRules")) { m.rulesFolder = nil } }
          if m.rulesFolder == nil
            && (account?.rules.isEmpty == false || account?.blocked.isEmpty == false)
          {
            button(L("applyToExistingMessages")) { apply = true }
          }
          Spacer()
          if m.rulesFolder != "Спам" {
            button(L("addRule"), primary: true) {
              begin(Rule(target: m.rulesFolder ?? "Входящие"))
            }.accessibilityIdentifier("new-rule").dialogKey(addingBlock || searchFocus ? nil : .confirm)
          }
        }
      }.padding(.horizontal, 22).padding(.vertical, 13)
    }.font(.system(size: 13)).foregroundStyle(MailStyle.ink).background(MailStyle.paper)
      .frame(width: editing != nil ? 524 : 656)
      .onAppear { owner = m.selected }
      .alert(L("applyTheseRulesToExistingMessages"), isPresented: $apply) {
        Button(L("cancel"), role: .cancel) {}
        Button(L("moveUsingRules")) {
          guard let p = account else { return }
          Task {
            do {
              try await m.applyRules(p)
              m.sheet = nil
            } catch { issue = error.localizedDescription }
          }
        }.keyboardShortcut(.defaultAction)
      } message: {
        Text(
          L("matchingMessagesIn") + (account?.address ?? "")
            + L("applyRulesSuffix"))
      }
      .alert(
        L("deleteRule"),
        isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }),
        presenting: deleting
      ) { rule in
        Button(L("cancel"), role: .cancel) {}
        Button(L("delete"), role: .destructive) {
          _ = save { $0.rules.removeAll { $0.id == rule.id } }
        }.keyboardShortcut(DialogKey.delete.shortcut)
      } message: {
        Text($0.name + L("deleteLabel") + DialogKey.delete.label)
      }
  }
  private func list(_ p: Profile) -> some View {
    ScrollView {
      VStack(alignment: .leading, spacing: 16) {
        if m.rulesFolder != nil {
          Text(p.displayName).foregroundStyle(MailStyle.muted).help(p.address)
        } else {
          field(L("account")) {
            ChoiceMenu(title: L("account"), choices: m.prefs.profiles.map { $0.id.uuidString },
                       selected: p.id.uuidString,
                       label: { key in m.prefs.profiles.first { $0.id.uuidString == key }?.displayName ?? key },
                       symbol: { _ in "envelope" }, choose: { key in
              owner = UUID(uuidString: key)
              search = ""
              addingBlock = false
            }) { ChoiceCaption(text: p.displayName) }.help(p.address)
          }
        }
        field(L("searchRules")) { TextField(L("nameConditionOrFolder"), text: $search).focused($searchFocus) }
        Text(
          L("rulesRunFromTopToBottom")
        )
        .font(.callout).foregroundStyle(MailStyle.muted)
        let visible = p.rules.indices.filter { i in
          let r = p.rules[i]
          return (m.rulesFolder == nil || r.target == m.rulesFolder)
            && (search.isEmpty
              || (r.name + " " + description(r)).localizedCaseInsensitiveContains(search))
        }
        if visible.isEmpty {
          Text(search.isEmpty ? L("thereAreNoRegularRulesFor") : L("noMatchingRules"))
            .foregroundStyle(MailStyle.muted)
        }
        VStack(spacing: 6) {
          ForEach(visible, id: \.self) { i in ruleRow(p.rules[i], i, p.rules.count) }
        }
        if m.rulesFolder == nil || m.rulesFolder == "Спам" {
          Divider()
          HStack {
            Text(L("spamSenders")).font(.headline)
            Spacer()
            icon(L("addAddress"), "plus") { addingBlock.toggle() }
          }
          if addingBlock {
            HStack {
              TextField(L("senderAddress"), text: $blockAddress)
                .accessibilityIdentifier("spam-address")
              button(L("add")) {
                let address = blockAddress.trimmingCharacters(in: .whitespacesAndNewlines)
                  .lowercased()
                if save({ if !$0.blocked.contains(address) { $0.blocked.append(address) } }) {
                  addingBlock = false
                  blockAddress = ""
                }
              }.disabled(!blockAddress.contains("@")).dialogKey(searchFocus ? nil : .confirm)
            }
          }
          ForEach(
            p.blocked.filter { search.isEmpty || $0.localizedCaseInsensitiveContains(search) },
            id: \.self
          ) { address in
            HStack {
              VStack(alignment: .leading, spacing: 3) {
                Text(address).bold()
                Text(L("newMessagesGoStraightToSpam")).font(.caption).foregroundStyle(
                  MailStyle.muted)
              }
              Spacer()
              button(L("removeRule")) { _ = save { $0.blocked.removeAll { $0 == address } } }
            }.modifier(RuleCard())
          }
        }
      }.padding(22)
    }.frame(height: 400)
  }
  private func ruleRow(_ rule: Rule, _ i: Int, _ count: Int) -> some View {
    HStack(spacing: 4) {
      VStack(alignment: .leading, spacing: 3) {
        Text("\(i+1). " + rule.name).bold()
        Text(description(rule)).font(.caption).foregroundStyle(MailStyle.muted)
      }
      Spacer()
      icon(L("moveUp"), "arrow.up") { _ = save { $0.rules.swapAt(i, i - 1) } }.disabled(i == 0)
      icon(L("moveDown"), "arrow.down") { _ = save { $0.rules.swapAt(i, i + 1) } }.disabled(i + 1 == count)
      icon(L("editRuleLabel"), "pencil") { begin(rule) }
      Button {
        _ = save { $0.rules[i].enabled.toggle() }
      } label: {
        Text(rule.enabled ? L("enabled") : L("disabled")).font(.caption).padding(5)
          .foregroundStyle(rule.enabled ? Color.green : MailStyle.muted)
          .background(
            rule.enabled ? Color.green.opacity(0.13) : MailStyle.field,
            in: RoundedRectangle(cornerRadius: 5))
      }.buttonStyle(MailButtonStyle())
      icon(L("deleteRuleLabel"), "trash") { deleting = rule }
    }.modifier(RuleCard())
  }
  private func editor(_ p: Profile) -> some View {
    VStack(alignment: .leading, spacing: 15) {
      Text(p.displayName).foregroundStyle(MailStyle.muted)
      field(L("ruleName")) {
        TextField(L("ruleName"), text: $draft.name, prompt: Text("")).focused($nameFocus)
          .accessibilityIdentifier("rule-name")
      }
      HStack(spacing: 10) {
        field(L("field")) {
          ChoiceMenu(title: L("field"), choices: fields.map(\.0), selected: draft.field,
                     label: { key in fields.first { $0.0 == key }?.1 ?? key },
                     symbol: { ["sender": "person", "domain": "globe", "subject": "text.alignleft"][$0] ?? "textformat" },
                     choose: { draft.field = $0 }) { ChoiceCaption(text: fieldName(draft)) }
        }
        field(L("condition")) {
          ChoiceMenu(title: L("condition"), choices: ["contains", "equals"], selected: draft.op,
                     label: { $0 == "equals" ? L("matchesLabel") : L("containsLabel") },
                     symbol: { $0 == "equals" ? "equal" : "text.magnifyingglass" },
                     choose: { draft.op = $0 }) { ChoiceCaption(text: draft.op == "equals" ? L("matchesLabel") : L("containsLabel")) }
        }
      }
      field(L("value")) { TextField(L("value"), text: $draft.value, prompt: Text("")).accessibilityIdentifier("rule-value") }
      field(L("moveToFolder")) {
        ChoiceMenu(title: L("moveToFolder"), choices: m.localFolders(p.id).filter { $0 != "Спам" },
                   selected: draft.target, label: p.displayFolder, symbol: MailStyle.folderIcon,
                   destructive: { $0 == "Корзина" }, choose: { draft.target = $0 }) {
          ChoiceCaption(text: p.displayFolder(draft.target))
        }
      }
    }.padding(20)
  }
}
private struct RuleCard: ViewModifier {
  func body(content: Content) -> some View {
    content.padding(8).frame(maxWidth: .infinity, alignment: .leading)
      .overlay(
        RoundedRectangle(cornerRadius: 8).strokeBorder(MailStyle.line).allowsHitTesting(false))
  }
}
