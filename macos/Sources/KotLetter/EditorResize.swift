import AppKit
import SwiftUI

// Persist only the final height, keeping drag updates local to the editor.
struct ResizableMessageBody<Content: View>: View {
  let reply: Bool
  @ViewBuilder let content: () -> Content
  @AppStorage("ComposeBodyHeight") private var composeHeight = 180.0
  @AppStorage("ReplyBodyHeight") private var replyHeight = 120.0
  @ViewState private var dragging: CGFloat?
  private var height: CGFloat { dragging ?? (reply ? replyHeight : composeHeight) }

  var body: some View {
    VStack(spacing: 0) {
      content().frame(height: height)
      EditorResizeHandle(height: height, original: reply ? 120 : 180) { value, final in
        if final {
          if reply { replyHeight = value } else { composeHeight = value }
          dragging = nil
        } else {
          dragging = value
        }
      }
      .frame(maxWidth: .infinity).frame(height: 13)
      .help(L("dragToResizeDoubleClickTo"))
    }
  }
}

private struct EditorResizeHandle: NSViewRepresentable {
  let height, original: CGFloat
  let change: (CGFloat, Bool) -> Void
  func makeNSView(context: Context) -> Handle { Handle() }
  func updateNSView(_ view: Handle, context: Context) {
    view.height = height
    view.original = original
    view.change = change
    view.setAccessibilityElement(true)
    view.setAccessibilityRole(.splitter)
    view.setAccessibilityLabel(L("messageBodyHeight"))
    view.setAccessibilityValue(NSNumber(value: Double(height)))
    view.setAccessibilityIdentifier("compose-resize")
  }

  final class Handle: NSView {
    var height: CGFloat = 0
    var original: CGFloat = 0
    var change: ((CGFloat, Bool) -> Void)?
    private var startHeight: CGFloat = 0
    private var startY: CGFloat?
    private var tracking: NSTrackingArea?
    private var hovered = false { didSet { needsDisplay = true } }

    override func updateTrackingAreas() {
      super.updateTrackingAreas()
      if let tracking { removeTrackingArea(tracking) }
      let area = NSTrackingArea(
        rect: .zero, options: [.inVisibleRect, .mouseEnteredAndExited, .activeInKeyWindow],
        owner: self, userInfo: nil)
      addTrackingArea(area)
      tracking = area
    }
    override func mouseEntered(with event: NSEvent) { hovered = true }
    override func mouseExited(with event: NSEvent) { hovered = false }
    override func resetCursorRects() { addCursorRect(visibleRect, cursor: .resizeUpDown) }
    override func draw(_ dirtyRect: NSRect) {
      let active = hovered || startY != nil
      (active ? NSColor.controlAccentColor : NSColor.tertiaryLabelColor).setFill()
      let rect = NSRect(x: floor(bounds.midX) - 16, y: floor(bounds.midY) - 1, width: 32, height: 3)
      NSBezierPath(roundedRect: rect, xRadius: 1.5, yRadius: 1.5).fill()
    }
    override func mouseDown(with event: NSEvent) {
      if event.clickCount == 2 {
        change?(original, true)
        return
      }
      startY = event.locationInWindow.y
      startHeight = height
      needsDisplay = true
    }
    private func adjust(_ event: NSEvent, final: Bool) {
      guard let startY else { return }
      let value = (startHeight + startY - event.locationInWindow.y).rounded()
      change?(min(1200, max(80, value)), final)
    }
    override func mouseDragged(with event: NSEvent) { adjust(event, final: false) }
    override func mouseUp(with event: NSEvent) {
      adjust(event, final: true)
      startY = nil
      needsDisplay = true
    }
  }
}
