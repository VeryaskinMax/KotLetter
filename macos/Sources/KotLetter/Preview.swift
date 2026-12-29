import CoreServices
import Quartz
import SwiftUI
import UniformTypeIdentifiers

enum AttachmentExport {
  static func save(_ source: URL, to destination: URL, in paths: Locations) throws {
    let data = try paths.readAttachment(source)
    try PrivateFiles.write(data, to: destination) { staged in
      let properties = [kLSQuarantineTypeKey as String: kLSQuarantineTypeEmailAttachment as String]
      try (staged as NSURL).setResourceValue(properties, forKey: .quarantinePropertiesKey)
      guard getxattr(staged.path, "com.apple.quarantine", nil, 0, 0, XATTR_NOFOLLOW) > 0 else {
        throw Failure(L("couldNotSaveTheAttachment"))
      }
    }
  }
}

struct FilePreview: Identifiable, Sendable {
  let id = UUID()
  let source: URL
  let name: String
  let received: Bool
  let paths: Locations
  var media: String?
  private var directory: URL {
    FileManager.default.temporaryDirectory.appendingPathComponent(
      "KotLetter-preview-" + id.uuidString)
  }
  // Quick Look gets a private copy with the original extension, including on forwards.
  func prepare() throws -> URL {
    guard source.isFileURL else { throw Failure(L("attachmentUnavailable")) }
    if !received {
      guard try source.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile == true
      else { throw Failure(L("attachmentUnavailable")) }
    }
    try FileManager.default.createDirectory(
      at: directory, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
    let filename = (name as NSString).lastPathComponent
    var target = directory.appendingPathComponent(
      ["", ".", "..", "/"].contains(filename) ? L("attachment") : filename)
    if target.pathExtension.isEmpty, let media, media != "application/octet-stream",
      let ext = UTType(mimeType: media)?.preferredFilenameExtension
    {
      target.appendPathExtension(ext)
    }
    do {
      if received {
        try AttachmentExport.save(source, to: target, in: paths)
      } else {
        try FileManager.default.copyItem(at: source, to: target)
      }
    } catch {
      close()
      throw error
    }
    return target
  }
  func close() { try? FileManager.default.removeItem(at: directory) }
}

// A Quick Look plug-in can consume Return before the SwiftUI default button.
// Only handle keys sent to this window, never keys typed into the composer.
private final class FilePreviewWindow: NSWindow {
  override func sendEvent(_ event: NSEvent) {
    if event.type == .keyDown, event.modifierFlags.intersection([.command, .control, .option, .shift]).isEmpty,
      [36, 76, 53].contains(event.keyCode), (firstResponder as? NSTextView)?.isFieldEditor != true {
      performClose(nil)
      return
    }
    super.sendEvent(event)
  }
}

// A sheet is anchored to the mail window. Give Quick Look a standard window
// with its own title bar, zoom button and resize handles on every edge.
@MainActor final class FilePreviewController: NSObject, ObservableObject, NSWindowDelegate {
  private var window: NSWindow?
  private var preparing: Task<Void, Never>?
  private var prepared: FilePreview?

  func show(_ item: FilePreview, model: MailModel) {
    close()
    let parent = NSApp.keyWindow ?? NSApp.mainWindow
    let screen = parent?.screen ?? NSScreen.main
    let area = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1200, height: 900)
    let size = NSSize(width: min(1080, floor(area.width * 0.9)), height: min(820, floor(area.height * 0.9)))
    let frame = NSRect(x: area.midX - size.width / 2, y: area.midY - size.height / 2,
      width: size.width, height: size.height)
    let style: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .resizable]
    let panel = FilePreviewWindow(contentRect: NSWindow.contentRect(forFrameRect: frame, styleMask: style),
      styleMask: style, backing: .buffered, defer: false)
    panel.isReleasedWhenClosed = false
    panel.isRestorable = false
    panel.tabbingMode = .disallowed
    panel.delegate = self
    panel.title = (item.name as NSString).lastPathComponent
    panel.setAccessibilityIdentifier("preview-title")
    panel.contentMinSize = NSSize(width: min(360, size.width), height: min(240, size.height))
    let content = FilePreviewContent(model: model) { [weak panel] in panel?.close() }
    let host = NSHostingView(rootView: content)
    host.sizingOptions = []
    panel.contentView = host
    window = panel
    panel.makeKeyAndOrderFront(nil)
    preparing = Task { [weak self, weak panel, weak host] in
      do {
        let url = try await Task.detached(priority: .userInitiated) { try item.prepare() }.value
        guard !Task.isCancelled, let self, let panel, self.window === panel, let host else {
          item.close()
          return
        }
        self.prepared = item
        panel.title = url.lastPathComponent
        host.rootView.url = url
        panel.setAccessibilityIdentifier("preview-ready")
      } catch {
        if !Task.isCancelled { host?.rootView.failed = true }
      }
    }
  }

  func close() { window?.close() }

  func windowWillClose(_ notification: Notification) {
    guard let panel = notification.object as? NSWindow, window === panel else { return }
    preparing?.cancel()
    preparing = nil
    panel.contentView = nil
    prepared?.close()
    prepared = nil
    window = nil
  }
}

private struct FilePreviewContent: View {
  @ObservedObject var model: MailModel
  let dismiss: () -> Void
  var url: URL?
  var failed = false

  var body: some View {
    VStack(spacing: 0) {
      Group {
        if let url { AttachmentPreview(url: url) }
        else if failed {
          Label(L("couldNotOpenTheAttachmentCheck"), systemImage: "exclamationmark.triangle")
        } else { ProgressView(L("preparingAttachment")) }
      }.frame(maxWidth: .infinity, maxHeight: .infinity)
      Divider()
      Button(L("close"), action: dismiss).accessibilityIdentifier("close-preview").dialogKey().padding(.vertical, 10)
    }.mailControls(accent: model.prefs.accent)
      .environment(\.mailButtonSize, model.prefs.buttonSize)
      .onExitCommand { dismiss() }
      .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in dismiss() }
  }
}
struct AttachmentPreview: NSViewRepresentable {
  let url: URL
  func makeNSView(context: Context) -> QLPreviewView {
    let preview = QLPreviewView(frame: .zero, style: .normal)!
    preview.shouldCloseWithWindow = false
    preview.previewItem = url as NSURL
    return preview
  }
  func updateNSView(_ view: QLPreviewView, context: Context) {
    if (view.previewItem as? NSURL) != url as NSURL { view.previewItem = url as NSURL }
  }
  static func dismantleNSView(_ view: QLPreviewView, coordinator: ()) { view.close() }
}
