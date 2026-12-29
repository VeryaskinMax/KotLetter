import AppKit
import SwiftUI

extension MailModel {
  func requestUpdate(fromSettings: Bool, launch: @escaping @MainActor () -> Void) {
    guard updateAfterSettings == nil, sheet == (fromSettings ? .settings : nil),
          prepareForUpdate() else { return }
    guard fromSettings else { launch(); return }
    // AppKit can refuse Sparkle's quit request while a modal sheet is attached.
    // Clearing the binding only starts dismissal. Wait for the sheet's onDismiss.
    updateAfterSettings = launch
    sheet = nil
  }

  func sheetDidDismiss() {
    guard let launch = updateAfterSettings else { return }
    updateAfterSettings = nil
    guard sheet == nil, prepareForUpdate() else { return }
    launch()
  }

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

  var body: some View {
    #if KOTLETTER_SPARKLE
    Button { [model] in
      model.requestUpdate(fromSettings: !compact) { [weak model, version] in
        model?.releases.install(version) { [weak model] in model?.failedUpdate = version }
      }
    } label: {
      label(L("installRelease", version.name))
    }
    .disabled(model.releases.installing)
    .accessibilityIdentifier(compact ? "install-toolbar-update" : "install-settings-update")
    #else
    Link(destination: version.page) { label(L("releaseAvailable", version.name)) }
    #endif
  }

  @ViewBuilder private func label(_ title: String) -> some View {
    if compact {
      AdaptiveActionLabel(version.name, "arrow.down.circle.fill")
        .help(title).accessibilityLabel(title)
    } else {
      Text(title)
    }
  }
}
