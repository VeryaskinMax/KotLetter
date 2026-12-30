import AppKit
import SwiftUI

private extension MailButtonSize {
  var menuRow: CGFloat { 33 + extra * 2 }
}

struct SidebarCommand {
  let title: String, symbol: String
  var destructive = false
  let perform: () -> Void
}

struct SidebarMenu {
  let position: CGPoint
  let commands: [SidebarCommand]
}

struct SidebarMenuAnchor {
  let bounds: Anchor<CGRect>
  let open: (CGPoint) -> Void
}

struct SidebarMenuAnchors: PreferenceKey {
  static let defaultValue: [SidebarMenuAnchor] = []
  static func reduce(value: inout [SidebarMenuAnchor], nextValue: () -> [SidebarMenuAnchor]) {
    value.append(contentsOf: nextValue())
  }
}

extension View {
  func sidebarMenuTarget(_ open: @escaping (CGPoint) -> Void) -> some View {
    anchorPreference(key: SidebarMenuAnchors.self, value: .bounds) {
      [SidebarMenuAnchor(bounds: $0, open: open)]
    }
  }
}

struct SidebarMenuEvents: NSViewRepresentable {
  let open: (CGPoint) -> Bool
  final class Observer: NSView {
    var monitor: Any?
    var open: ((CGPoint) -> Bool)?
    override var isFlipped: Bool { true }
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
    override func viewDidMoveToWindow() {
      super.viewDidMoveToWindow()
      if let monitor { NSEvent.removeMonitor(monitor); self.monitor = nil }
      guard window != nil else { return }
      monitor = NSEvent.addLocalMonitorForEvents(matching: [.rightMouseDown, .leftMouseDown]) { [weak self] event in
        guard let self, let window = self.window, event.window === window,
          window.attachedSheet == nil,
          event.type == .rightMouseDown || event.modifierFlags.contains(.control)
        else { return event }
        let point = self.convert(event.locationInWindow, from: nil)
        return self.open?(point) == true ? nil : event
      }
    }
    deinit { if let monitor { NSEvent.removeMonitor(monitor) } }
  }
  func makeNSView(context: Context) -> Observer { Observer() }
  func updateNSView(_ view: Observer, context: Context) { view.open = open }
}

struct SidebarPopup: View {
  @Environment(\.mailButtonSize) private var buttons
  let menu: SidebarMenu
  let close: () -> Void
  @EnvironmentObject var m: MailModel
  @FocusState private var focused: Bool
  @ViewState private var active: Int?
  var body: some View {
    GeometryReader { area in
      let font = NSFont.systemFont(ofSize: buttons.text)
      let widest = menu.commands.map { ($0.title as NSString).size(withAttributes: [.font: font]).width }.max() ?? 0
      // Match ChoiceRow's icon, padding, spacing and spacer at all three button sizes.
      let width = max(203 + buttons.extra * 12, ceil(widest) + buttons.icon + 52)
      let height = CGFloat(menu.commands.count) * (buttons.menuRow + 2) + 8
      ZStack(alignment: .topLeading) {
        Color.clear.contentShape(Rectangle()).onTapGesture(perform: close)
        VStack(spacing: 2) {
          ForEach(menu.commands.indices, id: \.self) { i in
            let item = menu.commands[i]
            ChoiceRow(title: item.title, active: active == i, selected: false,
                      destructive: item.destructive, accent: MailStyle.accent(m.prefs.accent),
                      action: { close(); item.perform() }) {
              Image(systemName: item.symbol)
            }.accessibilityIdentifier("sidebar-command-" + item.title)
              .onHover { inside in
                if inside { active = i } else if active == i { active = nil }
              }
          }
        }.padding(5).frame(width: width)
          .background(MailStyle.paper, in: RoundedRectangle(cornerRadius: 9))
          .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(MailStyle.line))
          .shadow(color: .black.opacity(0.15), radius: 11, y: 6)
          .offset(x: min(menu.position.x, max(0, area.size.width - width)),
                  y: min(menu.position.y, max(0, area.size.height - height)))
      }.focusable().focusEffectDisabled().focused($focused)
        .onAppear { focused = true }
        .onExitCommand(perform: close)
        .onKeyPress(.downArrow) { active = ((active ?? -1) + 1) % menu.commands.count; return .handled }
        .onKeyPress(.upArrow) { active = ((active ?? 0) + menu.commands.count - 1) % menu.commands.count; return .handled }
        .onKeyPress(.return) { let item = menu.commands[active ?? 0]; close(); item.perform(); return .handled }
        .onChange(of: area.size) { close() }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didResignActiveNotification)) { _ in close() }
    }
  }
}

struct ChoiceRow<Icon: View>: View {
  @Environment(\.mailButtonSize) private var buttons
  let title: String, active: Bool, selected: Bool, destructive: Bool
  let accent: Color
  let action: () -> Void
  @ViewBuilder let icon: () -> Icon
  var body: some View {
    let tint = destructive ? Color.red : accent
    Button(action: action) {
      HStack(spacing: 8) {
        icon().font(.system(size: buttons.icon)).frame(width: buttons.icon + 4)
        Text(title).lineLimit(1)
        Spacer(minLength: 4)
        if selected { Image(systemName: "checkmark").font(.system(size: buttons.text - 2, weight: .bold)) }
      }.font(.system(size: buttons.text)).padding(.horizontal, 9).frame(height: buttons.menuRow)
        .foregroundStyle(destructive || active || selected ? tint : MailStyle.ink)
        .background(active ? tint.opacity(0.10) : .clear, in: RoundedRectangle(cornerRadius: 5))
        .contentShape(Rectangle())
    }.buttonStyle(.plain).modifier(HandCursor()).help(title)
      .accessibilityLabel(title).accessibilityAddTraits(selected ? .isSelected : [])
  }
}

// A popover keeps the choices usable inside sheets, narrow panels and scroll views.
struct ChoiceMenu<Trigger: View>: View {
  @Environment(\.mailButtonSize) private var buttons
  let title: String, choices: [String]
  var selected = ""
  var label: (String) -> String = { $0 }
  var symbol: (String) -> String = { _ in "list.bullet" }
  var providerIcons = false
  var profileIcon: ((String) -> MailProvider?)?
  var separateLast = false
  var destructive: (String) -> Bool = { _ in false }
  var width: CGFloat = 230
  var identifier: String?
  let choose: (String) -> Void
  @ViewBuilder let trigger: () -> Trigger
  @ViewState private var open = false
  @ViewState private var active: String?
  @FocusState private var focused: Bool
  private func pick(_ key: String) { open = false; choose(key) }
  private func advance(_ direction: Int) -> KeyPress.Result {
    guard !choices.isEmpty else { return .ignored }
    let previous = active.flatMap { choices.firstIndex(of: $0) } ?? (direction > 0 ? -1 : 0)
    active = choices[(previous + direction + choices.count) % choices.count]
    return .handled
  }
  var body: some View {
    Button { active = nil; open = true } label: { trigger().contentShape(Rectangle()) }
      .buttonStyle(MailButtonStyle()).disabled(choices.isEmpty)
      .accessibilityLabel(title).accessibilityValue(choices.contains(selected) ? label(selected) : "")
      .accessibilityIdentifier(identifier ?? "popup-" + title).help(title)
      .popover(isPresented: $open, arrowEdge: .bottom) {
        ScrollViewReader { proxy in
          ScrollView {
            VStack(spacing: 2) {
              ForEach(choices, id: \.self) { key in
                if separateLast && key == choices.last { Divider() }
                ChoiceRow(title: label(key), active: active == key, selected: selected == key,
                          destructive: destructive(key), accent: .accentColor, action: { pick(key) }) {
                  if let provider = profileIcon?(key) { ServiceIcon(provider: provider) }
                  else if providerIcons, let service = MailProvider(rawValue: key) { ServiceIcon(provider: service) }
                  else { Image(systemName: symbol(key)) }
                }.accessibilityIdentifier("choice-" + key).id(key)
                  .onHover { inside in
                    if inside { active = key } else if active == key { active = nil }
                  }
              }
            }.padding(5)
          }.onChange(of: active) { if let active { proxy.scrollTo(active) } }
        }.frame(width: width + buttons.extra * 10,
                height: min(320, CGFloat(choices.count) * (buttons.menuRow + 2) + (separateLast ? 12 : 8)))
          .background(MailStyle.paper).focusable().focusEffectDisabled().focused($focused)
          .onAppear { focused = true }
          .onExitCommand { open = false }
          .onKeyPress(.downArrow) { advance(1) }.onKeyPress(.upArrow) { advance(-1) }
          .onKeyPress(.return) {
            guard let item = active ?? (choices.contains(selected) ? selected : choices.first) else { return .ignored }
            pick(item); return .handled
          }
      }
  }
}

struct ChoiceCaption: View {
  @Environment(\.mailButtonSize) private var buttons
  let text: String
  var body: some View {
    HStack(spacing: 6) {
      Text(text).lineLimit(1)
      Spacer(minLength: 2)
      Image(systemName: "chevron.down").font(.system(size: buttons.text - 2))
    }.mailActionLabel().frame(minHeight: 28)
  }
}
