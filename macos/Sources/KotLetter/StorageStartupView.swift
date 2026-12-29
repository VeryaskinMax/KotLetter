import SwiftUI

struct AttachmentApprovalPrompt: ViewModifier {
  @ObservedObject var model: MailModel
  let inSettings: Bool

  func body(content: Content) -> some View {
    content.alert(item: Binding(
      get: { (model.sheet != nil) == inSettings ? model.attachmentApproval : nil },
      set: { model.attachmentApproval = $0 }
    )) { proposal in
      Alert(title: Text(L("verifyAttachmentFolder")), message: Text(L("attachmentFolderPrompt", proposal.path)),
            primaryButton: .default(Text(L("confirm"))) {
              do {
                try model.confirmAttachmentStore(proposal)
                Task {
                  for p in model.prefs.profiles where model.prefs.profiles.contains(where: { $0.id == p.id }) {
                    await model.loadFolders(p)
                  }
                }
              } catch { model.alert = error.localizedDescription }
            }, secondaryButton: .cancel(Text(L("cancel"))))
    }
  }
}

struct StorageStartupView: View {
  @ObservedObject var model: MailModel
  @ViewState private var confirmRestore = false

  var body: some View {
    if model.loadingInitialList {
      ProgressView(L("loadingMessagesLabel"))
    } else if model.storageReady {
      Workspace().environmentObject(model).modifier(AttachmentApprovalPrompt(model: model, inSettings: false))
    } else if let issue = model.startupIssue {
      VStack(spacing: 16) {
        Image(systemName: "externaldrive.badge.exclamationmark").font(.largeTitle).foregroundStyle(.orange)
        Text(L("mailStorageUnavailable")).font(.title2.bold())
        Text(issue.message).multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
        HStack {
          Button(L("openFolder")) { NSWorkspace.shared.open(model.paths.root) }
          if let backup = issue.backup {
            Button(L("restoreSettings")) { confirmRestore = true }
              .alert(L("restoreSettingsFromABackup"), isPresented: $confirmRestore) {
                Button(L("cancel"), role: .cancel) {}
                Button(L("restore")) { Task { await model.start(restoring: backup) } }
                  .keyboardShortcut(.defaultAction)
              } message: {
                Text(L("thisWillRestoreYourProfilesRules"))
              }
          }
          Button(L("redo")) { Task { await model.start() } }.buttonStyle(MailControlButton(prominent: true))
            .dialogKey()
        }
      }.frame(maxWidth: 560).padding()
        .mailControls(accent: model.prefs.accent)
        .environment(\.mailButtonSize, model.prefs.buttonSize)
    } else {
      ProgressView(L("checkingMailStorage"))
    }
  }
}
