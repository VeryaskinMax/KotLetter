import AppKit
import SwiftUI

extension MailModel {
  // A send or a new edit can start between downloading and confirming a restart.
  func prepareForUpdate() -> Bool {
    guard sendingDrafts.isEmpty, mailings.active.isEmpty else {
      alert = L("updateWaitForSending")
      return false
    }
    do { try composer.finish(); return true }
    catch { alert = L("couldNotSaveTheDraft"); return false }
  }
}

@MainActor struct UpdateButton: View {
  let version: StableVersion
  let compact: Bool
  @EnvironmentObject private var model: MailModel
  @ViewState private var failed = false

  var body: some View {
    #if KOTLETTER_SPARKLE
    Button {
      guard model.prepareForUpdate() else { return }
      model.releases.install(version) { failed = true }
    } label: {
      label(L("installRelease", version.name))
    }
    .disabled(model.releases.installing)
    .alert(L("updateLaunchFailed"), isPresented: $failed) {
      Button(L("releaseAvailable", version.name)) { NSWorkspace.shared.open(version.page) }
      Button(L("cancel"), role: .cancel) {}
    }
    #else
    Link(destination: version.page) { label(L("releaseAvailable", version.name)) }
    #endif
  }

  @ViewBuilder private func label(_ title: String) -> some View {
    if compact {
      Label(version.name, systemImage: "arrow.down.circle.fill")
        .help(title).accessibilityLabel(title)
    } else {
      Text(title)
    }
  }
}
