import AppKit
import SwiftUI
import UniformTypeIdentifiers

private struct EnclosingHandCursor: EnvironmentKey { static let defaultValue = false }
extension EnvironmentValues {
  var enclosingHandCursor: Bool {
    get { self[EnclosingHandCursor.self] }
    set { self[EnclosingHandCursor.self] = newValue }
  }
}
struct HandCursor: ViewModifier {
  @Environment(\.enclosingHandCursor) private var enclosed
  @Environment(\.isEnabled) private var enabled
  func body(content: Content) -> some View {
    content.overlay { if enabled && !enclosed { PointingHandArea().allowsHitTesting(false) } }
  }
}

extension MailButtonSize {
  var extra: CGFloat { self == .compact ? 0 : self == .regular ? 2 : 4 }
  var icon: CGFloat { 13 + 1.5 * extra }
  var text: CGFloat { 12 + extra }
  var side: CGFloat { self == .compact ? 22 : self == .regular ? 30 : 36 }
  var inline: CGFloat { 20 + 2.5 * extra }
  var control: ControlSize { self == .compact ? .small : self == .regular ? .regular : .large }
}

private struct MailButtonSizeKey: EnvironmentKey {
  static let defaultValue = MailButtonSize.regular
}

extension EnvironmentValues {
  var mailButtonSize: MailButtonSize {
    get { self[MailButtonSizeKey.self] }
    set { self[MailButtonSizeKey.self] = newValue }
  }
}

private struct MailActionLabel: ViewModifier {
  @Environment(\.mailButtonSize) private var buttons
  let iconOnly: Bool
  func body(content: Content) -> some View {
    content.font(.system(size: iconOnly ? buttons.icon : buttons.text))
      .frame(minWidth: buttons.side, minHeight: buttons.side)
      .contentShape(Rectangle())
  }
}

struct AdaptiveActionLabel: View {
  let title: String
  let symbol: String
  init(_ title: String, _ symbol: String) {
    self.title = title
    self.symbol = symbol
  }
  var body: some View {
    ViewThatFits(in: .horizontal) {
      Label(title, systemImage: symbol).mailActionLabel().fixedSize()
      Image(systemName: symbol).mailIcon()
    }.accessibilityLabel(title).help(title)
  }
}

extension View {
  func mailIcon() -> some View { modifier(MailActionLabel(iconOnly: true)) }
  func mailActionLabel() -> some View { modifier(MailActionLabel(iconOnly: false)) }
}

struct MailControlButton: PrimitiveButtonStyle {
  var prominent = false
  @Environment(\.mailButtonSize) private var buttons
  func makeBody(configuration: Configuration) -> some View {
    Group {
      if prominent { Button(configuration).buttonStyle(.borderedProminent) }
      else { Button(configuration).buttonStyle(.bordered) }
    }.controlSize(buttons.control).font(.system(size: buttons.text)).modifier(HandCursor())
  }
}

enum DialogKey {
  case confirm, delete

  var shortcut: KeyboardShortcut {
    self == .delete ? KeyboardShortcut(.return, modifiers: .command) : .defaultAction
  }
  var label: String { self == .delete ? "⌘ Enter" : "Enter" }
}

extension View {
  // Bind the shortcut to the actual button so validation, the active sheet
  // and SwiftUI's disabled state apply equally to clicks and keystrokes.
  func dialogKey(_ key: DialogKey? = .confirm) -> some View {
    HStack(spacing: 7) {
      self.keyboardShortcut(key?.shortcut)
      if let key {
        Text(key.label).font(.system(size: 11, weight: .medium))
          .foregroundStyle(MailStyle.muted).fixedSize().accessibilityHidden(true)
      }
    }
  }

  func mailControls(accent: String) -> some View {
    let color = MailStyle.accent(accent)
    return buttonStyle(MailControlButton()).tint(color).accentColor(color)
  }
}

struct MailButtonStyle: ButtonStyle {
  // Many buttons contain whole messages or rows with their own typography.
  var action = false
  @ViewBuilder func makeBody(configuration: Configuration) -> some View {
    if action {
      configuration.label.mailActionLabel().modifier(ButtonFeedback(pressed: configuration.isPressed))
    } else {
      configuration.label.modifier(ButtonFeedback(pressed: configuration.isPressed))
    }
  }
  private struct ButtonFeedback: ViewModifier {
    let pressed: Bool
    @Environment(\.isEnabled) var enabled
    @ViewState var hovered = false
    func body(content: Content) -> some View {
      content.overlay {
        RoundedRectangle(cornerRadius: 6).fill(
          Color.primary.opacity(enabled && (hovered || pressed) ? (pressed ? 0.12 : 0.06) : 0)
        )
        .allowsHitTesting(false)
      }.contentShape(Rectangle()).onHover { hovered = $0 }.modifier(HandCursor())
        .opacity(enabled ? 1 : 0.45)
    }
  }
}

struct WrappingRow: Layout {
  var trailingInputWidth: CGFloat?
  var minHeight: CGFloat = 0

  private func layout(_ subviews: Subviews, width: CGFloat, origin: CGPoint, place: Bool) -> CGSize
  {
    var x: CGFloat = 0
    var y: CGFloat = 0
    var line: CGFloat = 0
    for (index, view) in subviews.enumerated() {
      let input = index == subviews.count - 1 ? trailingInputWidth : nil
      var size = view.sizeThatFits(.unspecified)
      size.width = min(width, input ?? size.width)
      size.height = max(minHeight, size.height)
      if x > 0 && x + size.width > width {
        y += line + 4
        x = 0
        line = 0
      }
      if input != nil { size.width = max(0, width - x) }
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

private let mailDragType = "ru.kotletter.mail-selection"
private final class DragProvider: NSItemProvider, @unchecked Sendable {
  var releaseSession: (() -> Void)?
  deinit { releaseSession?() }
}
extension MailModel {
  func beginDrag(_ item: MailDrag) -> NSItemProvider {
    let token = UUID()
    dragSession = token
    dragItem = item
    // AppKit can retain the provider after Escape or a drop outside our window.
    // The mouse button is released even when none of our destinations receives the drop.
    Task { @MainActor [weak self] in
      while self?.dragSession == token, self?.dragItem != nil {
        try? await Task.sleep(for: .milliseconds(120))
        if NSEvent.pressedMouseButtons & 1 == 0 {
          if self?.dragSession == token { self?.dragItem = nil }
          return
        }
      }
    }
    let provider = DragProvider()
    provider.registerDataRepresentation(forTypeIdentifier: mailDragType, visibility: .ownProcess) {
      done in
      do { done(try JSONEncoder().encode(item), nil) } catch { done(nil, error) }
      return nil
    }
    provider.releaseSession = { [weak self] in
      Task { @MainActor in if self?.dragSession == token { self?.dragItem = nil } }
    }
    return provider
  }
}

struct FolderDropFeedback: ViewModifier {
  let profile: Profile
  let path: String
  let tree: FolderTree
  let commit: (MailDrag, Position) -> Bool
  @EnvironmentObject var m: MailModel
  @ViewState private var position: Position?
  enum Position { case inside, before, after }
  func body(content: Content) -> some View {
    let item = m.dragItem
    let mailTarget =
      item?.profile == profile.id && item?.folder == nil && (m.folder != path || !m.tag.isEmpty)
    return content.overlay {
      if item != nil {
        if position == .inside {
          RoundedRectangle(cornerRadius: 6).fill(Color.accentColor.opacity(0.12))
            .overlay(
              RoundedRectangle(cornerRadius: 6).strokeBorder(Color.accentColor, lineWidth: 2))
        } else if position == .before || position == .after {
          Capsule().fill(Color.accentColor).frame(height: 2)
            .padding(.leading, 5 + CGFloat(tree.depths[path] ?? 0) * 12).padding(.trailing, 4).frame(
            maxHeight: .infinity, alignment: position == .before ? .top : .bottom)
        }
      }
    }.onDrop(
      of: [mailDragType],
      delegate: FolderDelegate(
        position: $position,
        placement: { point in
          guard let item = m.dragItem, item.profile == profile.id else { return nil }
          guard let source = item.folder else { return mailTarget ? .inside : nil }
          let inside = point.y >= 35 * 0.28 && point.y <= 35 * 0.72
          guard
            tree.placing(
              source, relativeTo: path, inside: inside, after: point.y > 35 * 0.72,
              layout: profile.folderLayout ?? [:]) != nil
          else { return nil }
          return inside ? .inside : point.y < 35 * 0.28 ? .before : .after
        },
        finish: { placement in
          guard let item = m.dragItem else { return false }
          defer { m.dragItem = nil }
          return commit(item, placement)
        })
    ).onChange(of: m.dragSession) { position = nil }
  }
  private struct FolderDelegate: DropDelegate {
    @Binding var position: Position?
    let placement: (CGPoint) -> Position?
    let finish: (Position) -> Bool
    func dropEntered(info: DropInfo) { position = placement(info.location) }
    func dropUpdated(info: DropInfo) -> DropProposal? {
      position = placement(info.location)
      return DropProposal(operation: position == nil ? .forbidden : .move)
    }
    func dropExited(info: DropInfo) { position = nil }
    func performDrop(info: DropInfo) -> Bool {
      defer { position = nil }
      guard let target = placement(info.location) else { return false }
      return finish(target)
    }
  }
}

struct FolderRow: View {
  @Environment(\.mailButtonSize) private var buttons
  let name: String, icon: String, depth: Int, selected: Bool, count: Int, hasChildren: Bool,
    collapsed: Bool
  let choose: () -> Void, toggle: () -> Void
  let path: String
  @ViewState private var hover = false
  var body: some View {
    HStack(spacing: 0) {
      Button(action: choose) {
        HStack(spacing: 9) {
          Image(systemName: icon).frame(width: 16)
          Text(name).fontWeight(selected ? .bold : .regular).lineLimit(1)
          Spacer(minLength: 2)
          if count > 0 || path == "Черновики" { Text(String(count)).font(.caption.bold()).padding(.horizontal, 5) }
        }.padding(.leading, 15 + CGFloat(depth) * 12).padding(.trailing, 8)
          .frame(maxWidth: .infinity, minHeight: 35).contentShape(Rectangle())
      }.accessibilityIdentifier("folder-" + path)
      if hasChildren {
        Button(action: toggle) {
          Image(systemName: collapsed ? "chevron.right" : "chevron.down")
            .font(.system(size: buttons.text - 2)).frame(width: max(24, buttons.inline), height: 35).contentShape(Rectangle())
        }.padding(.trailing, 3).accessibilityLabel((collapsed ? L("expand") : L("collapse")) + name)
      }
    }.buttonStyle(.plain)
      .foregroundStyle(selected ? Color.accentColor : hover ? MailStyle.ink : MailStyle.muted)
      .background(
        selected
          ? Color.accentColor.opacity(0.12)
          : hover ? MailStyle.adaptive(0xeef1f7, 0x303645) : .clear,
        in: RoundedRectangle(cornerRadius: 7)
      )
      .contentShape(Rectangle()).onHover { hover = $0 }.modifier(HandCursor())
  }
}

struct ReplyReference: View {
  @Environment(\.mailButtonSize) private var buttons
  let original: Letter
  let jump: () -> Void
  var body: some View {
    Button(action: jump) {
      HStack(spacing: 7) {
        Image(systemName: "arrowshape.turn.up.left").foregroundStyle(.tint)
          .font(.system(size: buttons.icon)).frame(width: max(24, buttons.inline), height: max(24, buttons.inline)).background(
            Color.accentColor.opacity(0.1), in: RoundedRectangle(cornerRadius: 6))
        VStack(alignment: .leading, spacing: 3) {
          Text(L("replyToMessage")).font(.system(size: 10, weight: .bold)).foregroundStyle(.tint)
          HStack(spacing: 7) {
            Text(original.Sender.isEmpty ? original.Address : original.Sender).bold()
            Text(original.snippet).foregroundStyle(MailStyle.muted)
          }.lineLimit(1).font(.system(size: 12))
        }
        Spacer(minLength: 3)
        Text(
          Date(timeIntervalSince1970: Double(original.Date)).formatted(
            .dateTime.day().month(.abbreviated).hour().minute().locale(AppLanguage.current.locale))
        )
        .font(.caption).foregroundStyle(MailStyle.muted)
        Image(systemName: "chevron.right").font(.system(size: buttons.text - 2)).foregroundStyle(.tint)
      }.padding(.vertical, 7).padding(.horizontal, 11).contentShape(Rectangle())
    }.buttonStyle(MailButtonStyle()).help(original.snippet)
      .accessibilityLabel(
        L("goToOriginalMessage") + original.Sender + ". " + original.snippet)
  }
}

struct PointingHandArea: NSViewRepresentable {
  final class Area: NSView {
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
    private var area: NSTrackingArea?
    override func updateTrackingAreas() {
      super.updateTrackingAreas()
      // inVisibleRect follows scrolling automatically.
      guard area == nil else { return }
      let area = NSTrackingArea(rect: .zero, options: [.activeInKeyWindow, .inVisibleRect,
        .cursorUpdate, .mouseEnteredAndExited, .mouseMoved], owner: self, userInfo: nil)
      addTrackingArea(area)
      self.area = area
    }
    private func showHand() {
      // The enclosing SwiftUI drag source also updates the system cursor.
      // Set ours after its event handling, only while still over this visible row.
      DispatchQueue.main.async { [weak self] in
        guard let self, let window = self.window, window.isKeyWindow,
          NSEvent.pressedMouseButtons == 0,
          self.visibleRect.contains(self.convert(window.mouseLocationOutsideOfEventStream, from: nil)) else { return }
        NSCursor.pointingHand.set()
      }
    }
    override func cursorUpdate(with event: NSEvent) { showHand() }
    override func mouseEntered(with event: NSEvent) { showHand() }
    override func mouseMoved(with event: NSEvent) { showHand() }
    override func mouseExited(with event: NSEvent) { window?.invalidateCursorRects(for: self) }
    override func resetCursorRects() {
      super.resetCursorRects()
      addCursorRect(visibleRect, cursor: .pointingHand)
    }
  }
  func sizeThatFits(_ proposal: ProposedViewSize, nsView: Area, context: Context) -> CGSize? {
    proposal.replacingUnspecifiedDimensions()
  }
  func makeNSView(context: Context) -> Area { Area() }
  func updateNSView(_ view: Area, context: Context) {

  }
}

struct SidebarDivider: NSViewRepresentable {
  let width: CGFloat
  var limits: ClosedRange<CGFloat> = 180...420
  var label = L("sidebarWidth")
  var identifier = "sidebar-divider"
  let change: (CGFloat, Bool) -> Void
  func makeNSView(context: Context) -> Handle { Handle() }
  func updateNSView(_ view: Handle, context: Context) {
    view.width = width
    view.change = change
    view.limits = limits
    view.setAccessibilityRole(.splitter)
    view.setAccessibilityLabel(label)
    view.setAccessibilityIdentifier(identifier)
    view.setAccessibilityElement(true)
  }

  final class Handle: NSView {
    var limits: ClosedRange<CGFloat> = 180...420
    var width: CGFloat = 246
    var change: ((CGFloat, Bool) -> Void)?
    private var startX: CGFloat = 0
    private var startWidth: CGFloat = 0
    override func draw(_ dirtyRect: NSRect) {
      NSColor.separatorColor.setFill()
      NSRect(x: floor(bounds.midX), y: 0, width: 1, height: bounds.height).fill()
    }
    override func resetCursorRects() { addCursorRect(bounds, cursor: .resizeLeftRight) }
    override func mouseDown(with event: NSEvent) {
      startX = event.locationInWindow.x
      startWidth = width
    }
    private func adjust(_ event: NSEvent, final: Bool) {
      change?(max(limits.lowerBound, min(limits.upperBound, startWidth + event.locationInWindow.x - startX)), final)
    }
    override func mouseDragged(with event: NSEvent) { adjust(event, final: false) }
    override func mouseUp(with event: NSEvent) { adjust(event, final: true) }
  }
}
