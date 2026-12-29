import AppKit
import SwiftUI

// Keep following the last list while the window is minimized, covered or
// hidden. Closing it releases the extra connection. AppKit can reuse the
// same content view when reopening the window from the Dock.
struct MailWindowLifecycle: NSViewRepresentable {
  let model: MailModel
  final class Anchor: NSView {
    weak var model: MailModel?
    override func viewDidMoveToWindow() {
      super.viewDidMoveToWindow()
      let center = NotificationCenter.default
      center.removeObserver(self, name: NSWindow.didBecomeKeyNotification, object: nil)
      center.removeObserver(self, name: NSWindow.willCloseNotification, object: nil)
      if let window {
        center.addObserver(self, selector: #selector(open), name: NSWindow.didBecomeKeyNotification, object: window)
        center.addObserver(self, selector: #selector(close), name: NSWindow.willCloseNotification, object: window)
      }
      model?.setMailWindowOpen(window != nil)
    }
    @objc private func open() { model?.setMailWindowOpen(true) }
    @objc private func close() { model?.setMailWindowOpen(false) }
  }
  func makeNSView(context: Context) -> Anchor {
    let anchor = Anchor()
    anchor.model = model
    return anchor
  }
  func updateNSView(_ view: Anchor, context: Context) {}
}

struct VisiblePage: Equatable {
  let profile: UUID
  let folder: String
  let ids: [Int64]

  init(profile: UUID, folder: String, rows: [Letter], offset: Int, opened: Int64?) {
    self.profile = profile
    self.folder = folder
    // Keep the same session during small scrolls and ordinary flag changes.
    // Include the opened card and each visible row before long conversations.
    let first = min(max(0, offset), max(0, rows.count - 1))
    let window = rows.dropFirst(first / 32 * 32).prefix(64)
    var wanted = Set<Int64>()
    if let opened { wanted.insert(opened) }
    for row in window { wanted.insert(row.id) }
    for row in window where wanted.count < 128 {
      for id in row.memberIDs {
        wanted.insert(id)
        if wanted.count >= 128 { break }
      }
    }
    ids = wanted.sorted()
  }
}

@MainActor final class VisibleMail {
  private(set) var page: VisiblePage?
  private var worker: SyncWorker?
  private var task: Task<Void, Never>?
  private var nextFull = [UUID: ContinuousClock.Instant]()

  deinit { task?.cancel(); worker?.stop() }

  func stop() {
    page = nil
    task?.cancel()
    task = nil
    worker?.stop()
    worker = nil
  }

  func wake(_ id: UUID) {
    if page?.profile == id { worker?.wake() }
  }

  func follow(_ selection: VisiblePage, request: Request, model: MailModel) {
    guard page != selection else { return }
    stop()
    page = selection
    task = Task { [weak self, weak model] in
      // Don't authenticate for each row while scrolling through a long list.
      do { try await Task.sleep(for: .milliseconds(400)) } catch { return }
      let id = selection.profile
      var failures = 0
      while !Task.isCancelled, self?.page == selection {
        let reader = SyncWorker()
        self?.worker = reader
        do {
          let changed = try await Bridge.call(request, as: Bool.self, worker: reader, progress: { [weak self, weak model] progress in
            guard progress.VisibleFlags == true, self?.worker === reader else { return }
            Task { [weak self, weak model] in
              guard self?.worker === reader else { return }
              await model?.refreshVisibleFlags(id)
            }
          })
          guard !Task.isCancelled, self?.worker === reader, changed else { return }
          // Coalesce consecutive changes. A failed or incomplete snapshot
          // must not turn into an unbounded series of full reconciliations.
          if let deadline = self?.nextFull[id], deadline > .now {
            try await Task.sleep(until: deadline, clock: .continuous)
          }
          guard !Task.isCancelled, self?.worker === reader, let p = model?.profile, p.id == id else { return }
          self?.nextFull[id] = .now + .seconds(15)
          model?.sync(p, scheduled: true, source: .visibleChange)
          return
        } catch {
          guard !Task.isCancelled, self?.worker === reader else { return }
          self?.worker = nil
          let reason = SyncDiagnostic.classify(error, fallback: .worker).reason
          guard failures < 2, [.disconnected, .timeout, .connection].contains(reason) else { return }
          failures += 1
          do { try await Task.sleep(for: .seconds(10 * failures)) } catch { return }
        }
      }
    }
  }
}

// A new IMAP name may be a rename, a label or an intentionally excluded
// mailbox. Show it without silently opting in to an additional download.
struct ServerFolderMenu: View {
  @EnvironmentObject private var model: MailModel
  let profile: Profile
  let folders: [Folder]

  var body: some View {
    let other = folders.filter { $0.Selectable && !$0.Selected }
    if !other.isEmpty {
      Menu {
        ForEach(other) { folder in Text(verbatim: folder.Remote) }
        Divider()
        Button(L("selectFolders")) { model.openFolderSettings(profile) }
          .disabled(model.busy.contains(profile.id))
      } label: {
        Label(L("otherServerFolders", other.count), systemImage: "folder.badge.questionmark")
          .mailActionLabel().foregroundStyle(.secondary)
      }.menuStyle(.borderlessButton).padding(.horizontal, 12)
    }
  }
}
