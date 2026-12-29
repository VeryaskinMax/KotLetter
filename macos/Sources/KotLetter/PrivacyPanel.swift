import SwiftUI

struct PrivacyPanel: View {
  @EnvironmentObject private var model: MailModel
  @ViewState private var problem = ""

  var body: some View {
    ScrollView {
      VStack(alignment: .leading, spacing: 12) {
        Text(L("imagesInMessages")).font(.headline)
        ForEach(ImageLoading.allCases, id: \.self) { mode in
          Button {
            save { $0.imageLoading = mode }
          } label: {
            HStack(spacing: 9) {
              Image(systemName: model.prefs.imageLoading == mode ? "largecircle.fill.circle" : "circle")
                .foregroundStyle(model.prefs.imageLoading == mode ? Color.accentColor : MailStyle.muted)
              Text(mode.title)
              Spacer()
            }.padding(.vertical, 4).contentShape(Rectangle())
          }.buttonStyle(MailButtonStyle(action: true))
            .accessibilityAddTraits(model.prefs.imageLoading == mode ? .isSelected : [])
            .accessibilityIdentifier("external-images-" + mode.rawValue)
        }
        Text(L("loadingRemoteImagesMayTellThe"))
          .font(.callout).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
        Divider()
        Toggle(L("senderLogoDownloads"), isOn: Binding(
          get: { model.prefs.downloadSenderLogos == true },
          set: { enabled in save { $0.downloadSenderLogos = enabled } }
        )).disabled(model.prefs.imageLoading == .never).accessibilityIdentifier("sender-logo-downloads")
        Text(L("senderLogoPrivacy")).font(.callout).foregroundStyle(MailStyle.muted)
          .fixedSize(horizontal: false, vertical: true)
        Divider()
        Text(L("allowedSenders")).font(.headline)
        Text(L("exceptionsApplyOnlyWhenImagesLoad"))
          .font(.callout).foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
        ForEach(model.prefs.profiles) { profile in
          if let senders = profile.imageSenders, !senders.isEmpty {
            Text(profile.displayName).bold().lineLimit(1)
            ForEach(senders, id: \.self) { address in
              HStack {
                Text(address).lineLimit(1).truncationMode(.middle)
                Spacer()
                Button(L("removePermission")) {
                  save { next in
                    guard let i = next.profiles.firstIndex(where: { $0.id == profile.id }) else { return }
                    next.profiles[i].imageSenders?.removeAll { $0 == address }
                  }
                }.buttonStyle(MailButtonStyle(action: true)).foregroundStyle(.red)
              }
            }
          }
        }
        if model.prefs.profiles.allSatisfy({ $0.imageSenders?.isEmpty != false }) {
          Text(L("noAllowedSendersYet")).foregroundStyle(MailStyle.muted)
        }
        if !problem.isEmpty { Text(problem).foregroundStyle(.red) }
      }.padding(3).frame(maxWidth: .infinity, alignment: .leading)
    }
    HStack {
      Text(L("changesAreSavedImmediately")).font(.caption).foregroundStyle(MailStyle.muted)
      Spacer()
      Button(L("done")) { model.sheet = nil }.buttonStyle(MailControlButton(prominent: true))
        .dialogKey()
    }
  }

  private func save(_ change: (inout Preferences) -> Void) {
    var prefs = model.prefs
    change(&prefs)
    do { try model.save(prefs); problem = "" }
    catch { problem = L("couldNotSaveSettingsCheckDisk") }
  }
}
