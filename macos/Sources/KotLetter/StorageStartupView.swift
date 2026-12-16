import SwiftUI

struct StorageStartupView: View {
  @ObservedObject var model: MailModel
  @ViewState private var confirmRestore = false

  var body: some View {
    if model.loadingInitialList {
      ProgressView(L("loadingMessagesLabel"))
    } else if model.storageReady {
      Workspace().environmentObject(model)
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
          Button(L("redo")) { Task { await model.start() } }.buttonStyle(.borderedProminent)
            .dialogKey()
        }
      }.frame(maxWidth: 560).padding()
    } else {
      ProgressView(L("checkingMailStorage"))
    }
  }
}
