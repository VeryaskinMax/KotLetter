import AppKit
import SwiftUI

private struct ProfileFrames: PreferenceKey {
  static let defaultValue: [UUID: CGRect] = [:]
  static func reduce(value: inout [UUID: CGRect], nextValue: () -> [UUID: CGRect]) {
    value.merge(nextValue(), uniquingKeysWith: { _, latest in latest })
  }
}

// All positions use the viewport's top-left origin. Rows report their resting
// frames even while their contents slide, so a moving neighbour cannot flip
// the insertion decision back and forth under a stationary mouse.
@MainActor final class ProfileReorderController: ObservableObject {
  struct Flight {
    let source: UUID
    let grab: CGSize
    var origin: CGPoint
    var target: UUID
    var landing = false
  }

  @Published private(set) var flight: Flight?
  weak var viewport: NSView?
  var frames: [UUID: CGRect] = [:]
  var reduceMotion = false
  var motion: Animation { reduceMotion ? .linear(duration: 0.06) : .spring(duration: 0.28, bounce: 0.08) }

  func update(source: UUID, start: CGPoint, point: CGPoint) {
    guard let frame = frames[source], flight?.landing != true else { return }
    let grab = flight?.grab ?? CGSize(width: start.x - frame.minX, height: start.y - frame.minY)
    let origin = CGPoint(x: point.x - grab.width, y: point.y - grab.height)
    let target = destination(source: source, point: point) ?? source
    flight = Flight(source: source, grab: grab, origin: origin, target: target)
  }

  private func destination(source: UUID, point: CGPoint) -> UUID? {
    guard let viewport, viewport.bounds.contains(point), let home = frames[source] else { return nil }
    let rows = frames.sorted { $0.value.minY < $1.value.minY }
    guard let first = rows.first, let last = rows.last,
          point.x >= home.minX, point.x <= home.maxX,
          point.y >= first.value.minY - 5, point.y <= last.value.maxY + 5 else { return nil }
    // Downwards, cross the next title; upwards, enter the previous title
    // from below. A short drag within the original row keeps its slot.
    if point.y < home.minY {
      return rows.first { $0.value.minY < home.minY && point.y <= $0.value.minY + 42 }?.key
    }
    return rows.last { $0.value.minY > home.minY && point.y >= $0.value.minY + 12 }?.key
  }

  func displacement(of id: UUID) -> CGFloat {
    guard let flight, let source = frames[flight.source], let target = frames[flight.target],
          let row = frames[id], id != flight.source else { return 0 }
    let step = source.height + profileSpacing
    if row.minY > source.minY && row.minY <= target.minY { return -step }
    if row.minY < source.minY && row.minY >= target.minY { return step }
    return 0
  }

  func finish(at point: CGPoint?, move: @escaping (UUID, UUID) -> Void) {
    guard var result = flight, !result.landing else { return }
    guard let home = frames[result.source] else { flight = nil; return }
    result.target = point.flatMap { destination(source: result.source, point: $0) } ?? result.source
    let target = frames[result.target] ?? home
    let y = target.minY > home.minY ? target.maxY - home.height : target.minY
    result.origin = CGPoint(x: home.minX, y: y)
    result.landing = true
    withAnimation(motion, completionCriteria: .removed) {
      flight = result
    } completion: {
      var transaction = Transaction()
      transaction.disablesAnimations = true
      withTransaction(transaction) {
        if result.source != result.target { move(result.source, result.target) }
        self.flight = nil
      }
    }
  }
}

private let profileSpacing: CGFloat = 16

struct ReorderableProfileList<Section: View>: View {
  let profiles: [Profile]
  @ViewBuilder let section: (Profile, ProfileReorderController?) -> Section
  @StateObject private var drag = ProfileReorderController()
  @Environment(\.accessibilityReduceMotion) private var reduceMotion

  var body: some View {
    ScrollView {
      VStack(alignment: .leading, spacing: profileSpacing) {
        ForEach(profiles) { p in
          section(p, profiles.count > 1 ? drag : nil)
            .overlay(alignment: .top) {
              if p.id != profiles.first?.id {
                Divider().padding(.horizontal, 6).offset(y: -profileSpacing / 2)
              }
            }
            .offset(y: drag.displacement(of: p.id))
            .animation(drag.motion, value: drag.flight?.target)
            .opacity(drag.flight == nil ? 1 : (drag.flight?.source == p.id ? 0 : 0.48))
            .background {
              GeometryReader { area in
                Color.clear.preference(key: ProfileFrames.self, value: [p.id: area.frame(in: .named("profile-list"))])
              }
            }
        }
      }
    }
    .coordinateSpace(name: "profile-list")
    .onPreferenceChange(ProfileFrames.self) { drag.frames = $0 }
    .onChange(of: reduceMotion, initial: true) { drag.reduceMotion = reduceMotion }
    .background(ProfileViewport(controller: drag))
    .overlay(alignment: .topLeading) {
      if let flight = drag.flight, let p = profiles.first(where: { $0.id == flight.source }),
         let frame = drag.frames[p.id] {
        section(p, nil)
          .frame(width: frame.width, height: frame.height, alignment: .topLeading)
          .background(MailStyle.sidebar, in: RoundedRectangle(cornerRadius: 9))
          .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(Color.accentColor.opacity(0.35)))
          .shadow(color: .black.opacity(0.18), radius: 8, y: 4)
          .offset(x: flight.origin.x, y: flight.origin.y)
          .allowsHitTesting(false).accessibilityHidden(true).transition(.identity)
      }
    }
  }
}

private struct ProfileViewport: NSViewRepresentable {
  let controller: ProfileReorderController
  final class Surface: NSView {
    override var isFlipped: Bool { true }
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
  }
  func makeNSView(context: Context) -> Surface {
    let view = Surface()
    controller.viewport = view
    return view
  }
  func updateNSView(_ view: Surface, context: Context) {}
  func sizeThatFits(_ proposal: ProposedViewSize, nsView: Surface, context: Context) -> CGSize? {
    proposal.replacingUnspecifiedDimensions()
  }
}

struct ProfileHeaderDrag: NSViewRepresentable {
  let controller: ProfileReorderController
  let id: UUID
  let choose: () -> Void
  let move: (UUID, UUID) -> Void

  func makeNSView(context: Context) -> Surface { Surface() }
  func updateNSView(_ view: Surface, context: Context) {
    view.controller = controller
    view.profile = id
    view.choose = choose
    view.move = move
    view.toolTip = L("dragTheNameToReorderProfiles")
  }
  func sizeThatFits(_ proposal: ProposedViewSize, nsView: Surface, context: Context) -> CGSize? {
    proposal.replacingUnspecifiedDimensions()
  }

  final class Surface: NSView {
    weak var controller: ProfileReorderController?
    var profile: UUID?
    var choose: (() -> Void)?
    var move: (UUID, UUID) -> Void = { _, _ in }
    private var start: CGPoint?
    private var trackingDrag = false
    private var cancelMonitor: Any?
    override func resetCursorRects() {
      super.resetCursorRects()
      // Offscreen profile headers have a null intersection with infinite origins.
      let rect = bounds.intersection(visibleRect)
      guard !rect.isNull, !rect.isEmpty else { return }
      addCursorRect(rect, cursor: .openHand)
    }
    override func mouseDown(with event: NSEvent) {
      guard controller?.flight == nil else { return }
      start = event.locationInWindow
    }
    override func mouseDragged(with event: NSEvent) {
      guard let start, let controller, let viewport = controller.viewport, let profile else { return }
      let point = event.locationInWindow
      if !trackingDrag {
        guard hypot(point.x - start.x, point.y - start.y) >= 4 else { return }
        trackingDrag = true
        cancelMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] key in
          guard key.keyCode == 53 else { return key }
          self?.end(nil)
          return nil
        }
        NotificationCenter.default.addObserver(self, selector: #selector(cancelDrag), name: NSWindow.didResignKeyNotification, object: window)
      }
      NSCursor.closedHand.set()
      if viewport.bounds.contains(viewport.convert(point, from: nil)) { autoscroll(with: event) }
      controller.update(source: profile, start: viewport.convert(start, from: nil), point: viewport.convert(point, from: nil))
    }
    override func mouseUp(with event: NSEvent) {
      guard start != nil else { return }
      let click = !trackingDrag && bounds.contains(convert(event.locationInWindow, from: nil))
      end(controller?.viewport?.convert(event.locationInWindow, from: nil))
      if click { choose?() }
    }
    @objc private func cancelDrag() { end(nil) }
    private func end(_ point: CGPoint?) {
      if let cancelMonitor { NSEvent.removeMonitor(cancelMonitor); self.cancelMonitor = nil }
      NotificationCenter.default.removeObserver(self, name: NSWindow.didResignKeyNotification, object: nil)
      start = nil
      if trackingDrag { trackingDrag = false; controller?.finish(at: point, move: move) }
      window?.invalidateCursorRects(for: self)
    }
    override func viewWillMove(toWindow newWindow: NSWindow?) {
      if newWindow == nil && trackingDrag { end(nil) }
      super.viewWillMove(toWindow: newWindow)
    }
  }
}
