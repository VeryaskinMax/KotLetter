import AppKit
import SwiftUI

// The native field editor consumes arrow keys before SwiftUI's onKeyPress.
// Install this monitor only while a suggestion list is actually visible.
private struct SuggestionKeys: NSViewRepresentable {
  let handle: (UInt16) -> Bool
  final class Observer: NSView {
    var handle: ((UInt16) -> Bool)?
    private var monitor: Any?
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
    override func viewDidMoveToWindow() {
      super.viewDidMoveToWindow()
      if let monitor { NSEvent.removeMonitor(monitor); self.monitor = nil }
      guard window != nil else { return }
      monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
        guard let self, let window = self.window, event.window === window,
          let field = window.firstResponder as? NSTextView, field.isFieldEditor, !field.hasMarkedText(),
          event.modifierFlags.intersection([.command, .option, .control, .shift]).isEmpty,
          self.handle?(event.keyCode) == true else { return event }
        return nil
      }
    }
    deinit { if let monitor { NSEvent.removeMonitor(monitor) } }
  }
  func makeNSView(context: Context) -> Observer { Observer() }
  func updateNSView(_ view: Observer, context: Context) { view.handle = handle }
}

private struct ChipLayout: Layout {
  private func layout(_ subviews: Subviews, width: CGFloat, origin: CGPoint, place: Bool) -> CGSize
  {
    var x: CGFloat = 0
    var y: CGFloat = 0
    var line: CGFloat = 0
    for (index, view) in subviews.enumerated() {
      let input = index == subviews.count - 1
      var size = view.sizeThatFits(.unspecified)
      size.width = min(width, input ? 120 : size.width)
      if x > 0 && x + size.width > width {
        y += line + 4
        x = 0
        line = 0
      }
      if input { size.width = max(0, width - x) }
      if place {
        view.place(
          at: CGPoint(x: origin.x + x, y: origin.y + y), anchor: .topLeading,
          proposal: ProposedViewSize(size))
      }
      x += size.width + 4
      line = max(line, size.height)
    }
    return CGSize(width: width, height: y + line)
  }
  func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
    layout(subviews, width: proposal.width ?? 250, origin: .zero, place: false)
  }
  func placeSubviews(
    in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()
  ) {
    _ = layout(subviews, width: bounds.width, origin: bounds.origin, place: true)
  }
}

struct RecipientField: View {
  @EnvironmentObject private var m: MailModel
  let title: String
  @Binding var value: String
  let identifier: String
  let directory: RecipientDirectory
  let other: String
  var invalid = false
  @ViewState private var chips: [String] = []
  @ViewState private var input = ""
  @FocusState private var focused: Bool
  @ViewState private var suggestions: [MailingRecipient] = []
  @ViewState private var highlighted: Int?
  private struct Search: Equatable {
    let profile: UUID?
    let text, other: String
    let chips: [String]
  }
  private var search: Search {
    Search(profile: m.draftProfile?.id, text: focused ? input : "", other: other, chips: chips)
  }
  private func hideSuggestions() {
    highlighted = nil
    suggestions = []
  }
  private func suggest(_ query: Search) async {
    hideSuggestions()
    guard let p = m.draftProfile, p.id == query.profile, !query.text.trimmingCharacters(in: .whitespaces).isEmpty else { return }
    let entries = await directory.contacts(for: p, in: m)
    guard !Task.isCancelled else { return }
    let excluded = Set((query.chips + Self.split(query.other)).map { Self.parts($0).address.lowercased() })
    let found = await RecipientDirectory.matches(query.text, among: entries, excluding: excluded)
    guard !Task.isCancelled, search == query else { return }
    suggestions = found
  }
  private func choose(_ entry: MailingRecipient) {
    guard suggestions.contains(entry) else { return }
    hideSuggestions()
    input = entry.address
    commit()
    focused = true
  }
  private func handleKey(_ code: UInt16) -> Bool {
    guard focused, !suggestions.isEmpty else { return false }
    switch code {
    case 125, 126:
      let step = code == 125 ? 1 : -1
      highlighted = ((highlighted ?? (step > 0 ? -1 : 0)) + step + suggestions.count) % suggestions.count
    case 36, 76:
      guard let highlighted, suggestions.indices.contains(highlighted) else { return false }
      choose(suggestions[highlighted])
    case 53: hideSuggestions()
    default: return false
    }
    return true
  }
  private var suggestionMenu: some View {
    VStack(spacing: 2) {
      ForEach(Array(suggestions.enumerated()), id: \.element.id) { index, entry in
        Button { choose(entry) } label: {
          HStack(spacing: 8) {
            Image(systemName: "person.crop.circle").font(.title3).foregroundStyle(.tint)
            VStack(alignment: .leading, spacing: 1) {
              Text(verbatim: entry.address).lineLimit(1).truncationMode(.middle)
                .font(.body.weight(.medium)).foregroundStyle(MailStyle.ink)
              if !entry.name.isEmpty {
                Text(verbatim: entry.name).lineLimit(1).font(.caption).foregroundStyle(MailStyle.muted)
              }
            }
            Spacer(minLength: 0)
          }.padding(.horizontal, 9).frame(height: 37)
            .background(highlighted == index ? Color.accentColor.opacity(0.12) : .clear, in: RoundedRectangle(cornerRadius: 5))
            .contentShape(Rectangle())
        }.buttonStyle(.plain).modifier(HandCursor())
          .help(entry.address)
          .accessibilityIdentifier(identifier + "-suggest-" + entry.id)
          .onHover { inside in
            if inside { highlighted = index } else if highlighted == index { highlighted = nil }
          }
      }
    }.padding(5).frame(maxWidth: 390).fixedSize(horizontal: false, vertical: true)
      .background(MailStyle.paper, in: RoundedRectangle(cornerRadius: 9))
      .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(MailStyle.line))
      .shadow(color: .black.opacity(0.14), radius: 10, y: 5)
      .background(SuggestionKeys(handle: handleKey))
  }
  nonisolated static func split(_ raw: String) -> [String] {
    var result = [""]
    var quoted = false
    var escaped = false
    var angle = false
    for c in raw {
      if !escaped && c == "\"" { quoted.toggle() }
      if !quoted && c == "<" { angle = true }
      if !quoted && c == ">" { angle = false }
      if !quoted && !angle && (c == "," || c == ";") {
        result.append("")
      } else {
        result[result.count - 1].append(c)
      }
      escaped = quoted && c == "\\" && !escaped
    }
    return result.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
  }
  nonisolated static func parts(_ raw: String) -> (title: String, address: String) {
    if let a = raw.lastIndex(of: "<"), raw.hasSuffix(">") {
      let address = String(raw[raw.index(after: a)..<raw.index(before: raw.endIndex)])
      let name = String(raw[..<a]).trimmingCharacters(
        in: CharacterSet.whitespaces.union(CharacterSet(charactersIn: "\"")))
      return (name.isEmpty ? address : name, address)
    }
    return (raw, raw)
  }
  nonisolated static func error(_ raw: String, required: Bool) -> String? {
    let entries = split(raw).filter { !$0.isEmpty }
    if required && entries.isEmpty { return L("enterAtLeastOneRecipient") }
    for entry in entries {
      let address = parts(entry).address
      if entry.contains("\r") || entry.contains("\n")
        || address.range(
          of:
            #"^[^\s@<>,;]+@(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$"#,
          options: [.regularExpression, .caseInsensitive]) == nil
      {
        return L("enterAFullEmailAddressFor")
      }
    }
    return nil
  }
  private func publish() {
    value = (chips + [input]).filter { !$0.isEmpty }.joined(separator: ", ")
  }
  private func commit() {
    chips += Self.split(input).filter { !$0.isEmpty }
    input = ""
    publish()
  }
  var body: some View {
    HStack(spacing: 6) {
      Text(title).font(.subheadline.bold()).frame(width: 44, alignment: .leading)
      ChipLayout {
        ForEach(chips.indices, id: \.self) { i in
          let entry = Self.parts(chips[i])
          HStack(spacing: 4) {
            Text(entry.title).lineLimit(1)
            Button {
              chips.remove(at: i)
              publish()
            } label: {
              Image(systemName: "xmark").font(.caption2)
            }
            .buttonStyle(MailButtonStyle()).accessibilityLabel(L("remove") + entry.address)
          }.font(.caption).foregroundStyle(.tint).padding(.horizontal, 6).frame(height: 23)
            .background(Color.accentColor.opacity(0.10), in: RoundedRectangle(cornerRadius: 5))
            .help(entry.address)
        }
        TextField(
          chips.isEmpty ? "name@example.com" : L("addAddress"),
          text: Binding(
            get: { input },
            set: { raw in
              hideSuggestions()
              let segments = Self.split(raw)
              if segments.count > 1 {
                chips += segments.dropLast().filter { !$0.isEmpty }
                input = segments.last ?? ""
              } else {
                input = raw
              }
              publish()
            })
        ).textFieldStyle(.plain).focused($focused)
          .onSubmit { commit() }.frame(height: 23)
          .accessibilityLabel(title).accessibilityIdentifier(identifier)
      }.padding(.horizontal, 7).padding(.vertical, 4).frame(minHeight: 33)
        .overlay(
          RoundedRectangle(cornerRadius: 7).strokeBorder(
            invalid ? Color.red : (focused ? Color.accentColor : MailStyle.line)
          ).allowsHitTesting(false))
        .overlay(alignment: .topLeading) {
          if focused && !suggestions.isEmpty {
            GeometryReader { field in
              suggestionMenu.offset(y: field.size.height + 4)
            }
          }
        }
    }.onAppear {
      chips = Self.split(value).filter { !$0.isEmpty }
      input = ""
    }
    .onChange(of: focused) {
      if !focused { hideSuggestions(); commit() }
      else if let p = m.draftProfile { Task { _ = await directory.contacts(for: p, in: m) } }
    }
    .task(id: search) { await suggest(search) }
  }
}
