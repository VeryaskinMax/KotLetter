import AppKit
import SwiftUI
import UniformTypeIdentifiers

struct CreateFolderPanel: View {
  @EnvironmentObject var m: MailModel
  @ViewState var name = ""
  @ViewState var issue = ""
  @ViewState var working = false
  var body: some View {
    VStack(alignment: .leading, spacing: 14) {
      Text(L("newFolder")).font(.title2.bold())
      Text(m.profile?.address ?? "")
      if let parent = m.folderParent { Text(L("parentFolder", m.profile?.displayFolder(parent) ?? folderTitle(parent))) }
      TextField(L("folderName"), text: $name).disabled(working)
        .accessibilityIdentifier("new-folder-name")
      if working {
        FolderEditProgress(syncing: m.profile.map { m.syncWorkers[$0.id] != nil } ?? false)
      } else if !issue.isEmpty { Text(issue).foregroundStyle(.red) }
      HStack {
        Button(L("cancel")) { m.sheet = nil }.disabled(working).keyboardShortcut(.cancelAction)
        Spacer()
        Button(L("createFolder")) {
          guard !working, let p = m.profile else { return }
          let parent = m.folderParent
          working = true
          Task {
            do {
              try await m.addFolder(p, name: name, parent: parent)
              m.sheet = nil
            } catch { issue = error.localizedDescription }
            working = false
          }
        }.disabled(working || name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
          .accessibilityIdentifier("create-folder").dialogKey()
      }
    }.padding(20).frame(width: 430).interactiveDismissDisabled(working)
  }
}
struct ComposePanel: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.mailButtonSize) private var buttons
  @StateObject var editor = EditorHandle()
  @StateObject private var directory = RecipientDirectory()
  @ViewState var issue = ""
  @ViewState var sending = false
  @ObservedObject var session: DraftSession
  @ViewState var confirm = false
  @StateObject private var preview = FilePreviewController()
  @ViewState private var submitted = false
  @ViewState private var targeted = false
  @ViewState private var audience = MailingList("")
  @ViewState private var editingList = false
  @ViewState private var review: MailingReview?
  private var isMailing: Bool { m.draft.mailing != nil }
  private var toError: String? { RecipientField.error(m.draft.to, required: true) }
  private var ccError: String? { RecipientField.error(m.draft.cc, required: false) }
  private var awaitingConfirmation: Bool {
    guard let id = m.draftProfile?.id else { return false }
    return m.pendingSent[id]?.contains { $0.DraftKey == m.draftKey } == true
  }
  @ViewBuilder private var senderField: some View {
    let profiles = m.prefs.profiles.filter { $0.configured || $0.id == m.draftProfile?.id }
    if m.canChooseSender, let current = m.draftProfile, profiles.count > 1 {
      let byID = Dictionary(uniqueKeysWithValues: profiles.map { ($0.id.uuidString, $0) })
      ChoiceMenu(
        title: L("chooseSender"), choices: profiles.map { $0.id.uuidString },
        selected: current.id.uuidString,
        label: { key in
          guard let p = byID[key] else { return "" }
          return p.displayName == p.address ? p.address : p.address + " · " + p.displayName
        },
        profileIcon: { key in byID[key].map { $0.provider ?? MailProvider.detect($0.address) } },
        width: 350, identifier: "compose-from",
        choose: { key in
          guard let id = byID[key]?.id, id != current.id, !sending else { return }
          do { try m.changeSender(id); issue = "" }
          catch { issue = L("couldNotChangeTheSender") + error.localizedDescription }
        }
      ) {
        HStack(spacing: 4) {
          Text(L("from")).foregroundStyle(MailStyle.muted)
          Text(verbatim: m.draft.from).lineLimit(1).truncationMode(.middle)
          Image(systemName: "chevron.down").font(.system(size: buttons.text - 2, weight: .semibold))
        }.lineLimit(1).foregroundStyle(.tint).padding(.horizontal, 6).frame(minHeight: 24).mailActionLabel()
          .background(Color.accentColor.opacity(0.07), in: RoundedRectangle(cornerRadius: 5))
      }.disabled(awaitingConfirmation)
    } else {
      Text(L("fromPrefix") + m.draft.from).font(.caption).foregroundStyle(MailStyle.muted).lineLimit(1)
    }
  }
  private var subjectError: String? {
    m.draft.subject.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
      ? L("enterASubject") : nil
  }
  private var bodyError: String? {
    m.draft.body.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
      && !m.draft.html.contains("<img ") && m.draft.paths.isEmpty
      ? L("writeAMessageInsertAnImage") : nil
  }
  @ViewBuilder private func fieldError(_ error: String?) -> some View {
    if submitted, let error {
      Text(error).foregroundStyle(.red).font(.caption).frame(
        maxWidth: .infinity, alignment: .leading
      ).padding(.leading, 50)
    }
  }
  private func attach(_ urls: [URL]) {
    var next = m.draft
    for url in urls
    where url.isFileURL
      && (try? url.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile) == true
      && !next.paths.contains(url.path)
    { next.paths.append(url.path) }
    if let p = m.draftProfile { session.edit(next, at: m.draftURL(p, m.draftKey)) { issue = L("couldNotSaveTheDraft") } }
  }
  var body: some View {
    let key = m.draftKey
    let owner = m.draftProfile?.id
    let fields = Binding<Draft>(
      get: { m.draft },
      set: { value in
        guard m.composing, m.draftKey == key, let p = m.draftProfile, p.id == owner else { return }
        session.edit(value, at: m.draftURL(p, key)) { issue = L("couldNotSaveTheDraft") }
      })
    VStack(alignment: .leading, spacing: 0) {
      HStack(spacing: 8) {
        Text(isMailing ? L("mailing") : m.draft.forwardSource != nil ? L("forward") : m.draft.parent.isEmpty ? L("newMessage") : L("reply")).font(.headline).lineLimit(1)
        senderField
        Spacer()
        if m.draft.forwardSource != nil {
          Button { Task { await m.returnFromForward() } } label: {
            AdaptiveActionLabel(L("back"), "arrow.left")
          }.help(L("saveTheDraftAndReturnTo")).accessibilityIdentifier("forward-back")
        }
        Button {
          close()
        } label: {
          Image(systemName: "xmark").mailIcon()
        }
        .help(L("saveAndClose")).accessibilityIdentifier("compose-save")
      }.buttonStyle(MailButtonStyle()).padding(.horizontal, 12).frame(height: 44)
      Divider()
      VStack(spacing: 8) {
        if isMailing {
          MailingFields(draft: fields, audience: audience) { editingList = true }
        } else {
          RecipientField(title: L("to"), value: fields.to, identifier: "compose-to", directory: directory,
                         other: m.draft.cc, invalid: submitted && toError != nil).zIndex(2)
          fieldError(toError)
          RecipientField(title: L("cc"), value: fields.cc, identifier: "compose-cc", directory: directory,
                         other: m.draft.to, invalid: submitted && ccError != nil).zIndex(1)
          fieldError(ccError)
        }
        if m.draft.parent.isEmpty || m.draft.subject.isEmpty {
          HStack(spacing: 6) {
            Text(L("subject")).font(.subheadline.bold()).frame(width: 44, alignment: .leading)
            TextField(L("messageSubject"), text: fields.subject).textFieldStyle(.plain)
              .padding(.horizontal, 7).frame(height: 33)
              .overlay(
                RoundedRectangle(cornerRadius: 7).strokeBorder(submitted && subjectError != nil ? Color.red : MailStyle.line).allowsHitTesting(
                  false)
              ).accessibilityIdentifier(
                "compose-subject")
          }
          fieldError(subjectError)
        }
      }.padding(.horizontal, 12).padding(.vertical, 9).zIndex(1)
      Divider()
      EditorToolbar(editor: editor)
      Divider()
      ResizableMessageBody(reply: !m.draft.parent.isEmpty || Int64(key) != nil) {
        RichEditor(
          draft: fields, handle: editor, accent: m.prefs.accent, font: m.prefs.message,
          attach: { if m.composing && m.draftKey == key { attach($0) } }
        ).id(owner)
      }
      fieldError(bodyError)
      ForEach(m.draft.paths, id: \.self) { p in
        let url = m.draft.attachmentURL(p, in: m.paths)
        let mailName = m.draft.filenames?[p]
        let name = mailName ?? (p as NSString).lastPathComponent
        let managed = mailName != nil || url?.standardizedFileURL.path.hasPrefix(m.paths.attachments.standardizedFileURL.path + "/") == true
        HStack(spacing: 2) {
          Button {
            guard let url else { m.alert = L("attachmentUnavailable"); return }
            preview.show(FilePreview(source: url, name: name, received: managed, paths: m.paths), model: m)
          } label: {
            HStack(spacing: 6) {
              Label(name, systemImage: "paperclip").lineLimit(1).truncationMode(.middle)
              if !managed, let url, let size = try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize {
                Text(ByteCountFormatter.string(fromByteCount: Int64(size), countStyle: .file))
                  .font(.caption).foregroundStyle(MailStyle.muted).fixedSize()
              }
              Image(systemName: "eye").font(.system(size: buttons.icon)).foregroundStyle(.tint)
            }.padding(6).mailActionLabel()
          }.help(L("previewAttachment")).accessibilityLabel(L("previewPrefix") + name)
            .accessibilityIdentifier("compose-preview-" + name)
          Button {
            fields.wrappedValue.paths.removeAll { $0 == p }
          } label: {
            Image(systemName: "xmark").mailIcon()
          }.help(L("removeAttachment")).accessibilityLabel(L("removeAttachmentPrefix") + name)
            .accessibilityIdentifier("compose-remove-" + name)
        }.buttonStyle(MailButtonStyle()).background(
          MailStyle.field, in: RoundedRectangle(cornerRadius: 5)
        ).padding(.horizontal, 12).padding(.bottom, 5)
      }
      if awaitingConfirmation, let p = m.draftProfile {
        PendingSentIndicator(profile: p, draftKey: key)
      } else if !issue.isEmpty { Text(issue).foregroundStyle(.secondary) }
      Divider()
      HStack(spacing: 6) {
        Button {
          submitted = true
          if isMailing {
            guard audience.valid else { editingList = true; return }
            if subjectError == nil, bodyError == nil, let p = m.profile {
              review = MailingReview(profile: p, key: key, draft: m.draft, people: audience.recipients)
            }
          } else {
            confirm = [toError, ccError, subjectError, bodyError].allSatisfy { $0 == nil }
          }
        } label: {
          AdaptiveActionLabel(isMailing ? L("review") : L("send"), isMailing ? "eye" : "paperplane")
            .bold().foregroundStyle(.white).padding(.horizontal, 10).frame(height: 36 + buttons.extra)
            .background(Color.accentColor, in: RoundedRectangle(cornerRadius: 7))
        }
        .accessibilityIdentifier("compose-submit").buttonStyle(MailButtonStyle())
        .disabled(awaitingConfirmation)
        .keyboardShortcut(.return, modifiers: .command)

        Button {
          let panel = NSOpenPanel()
          panel.allowsMultipleSelection = true
          if panel.runModal() == .OK {
            attach(panel.urls)
          }
        } label: {
          AdaptiveActionLabel(L("attachFiles"), "paperclip")
        }
        .buttonStyle(MailButtonStyle())
        ViewThatFits {
          Text(isMailing ? L("enterToReview") : L("enterToSend")).fixedSize().font(.caption2).foregroundStyle(
            MailStyle.muted)
          Color.clear.frame(width: 0)
        }
        Spacer(minLength: 0)
        if let saved = session.saved {
          ViewThatFits(in: .horizontal) {
            Text(L("savedOnThisMacAt") + saved.mailDate(date: .omitted, time: .standard))
              .fixedSize()
            Text(L("saved")).fixedSize()
            Image(systemName: "checkmark").help(L("draftSavedOnThisMac"))
          }.font(.caption2).foregroundStyle(MailStyle.muted)
        }
      }.padding(.horizontal, 12).padding(.vertical, 9)
    }.disabled(sending || m.draftProfile.map { m.sendingDrafts.contains(m.draftURL($0, key)) } == true)
      .background(MailStyle.paper).clipShape(RoundedRectangle(cornerRadius: 11))
      .overlay(
        RoundedRectangle(cornerRadius: 11).strokeBorder(Color.accentColor).allowsHitTesting(false)
      )
      .onDrop(of: [UTType.fileURL.identifier], isTargeted: $targeted) { providers in
        let key = m.draftKey
        let profile = m.selected
        for provider in providers {
          _ = provider.loadObject(ofClass: URL.self) { url, _ in
            Task { @MainActor in
              if let url, m.composing, m.draftKey == key, m.selected == profile { attach([url]) }
            }
          }
        }
        return !providers.isEmpty
      }
      .overlay {
        if targeted {
          RoundedRectangle(cornerRadius: 11).strokeBorder(
            Color.accentColor, style: StrokeStyle(lineWidth: 2, dash: [5])
          ).allowsHitTesting(false)
        }
      }
      .interactiveDismissDisabled(
        sending
      )
      .onDisappear { preview.close() }
      .task(id: m.draft.mailing?.raw) {
        audience = MailingList("")
        guard let value = m.draft.mailing?.raw else { return }
        let parsed = await MailingList.parse(value)
        if !Task.isCancelled { audience = parsed }
      }
      .onAppear { if m.draft.mailing?.raw == "" { editingList = true } }
      .sheet(isPresented: $editingList) {
        MailingAddressPanel(initial: m.draft.mailing?.raw ?? "") { text in
          fields.wrappedValue.mailing?.raw = text
        }.mailControls(accent: m.prefs.accent)
      }
      .sheet(item: $review) { data in
        MailingReviewPanel(data: data).mailControls(accent: m.prefs.accent)
      }
      .sheet(isPresented: $confirm) {
        VStack(alignment: .leading, spacing: 16) {
          Text(L("sendMessage")).font(.title3.bold())
          VStack(alignment: .leading, spacing: 5) {
            Text(L("fromPrefix") + m.draft.from)
            Text(L("toLabel") + m.draft.to)
            if !m.draft.cc.isEmpty { Text(L("ccLabel") + m.draft.cc) }
          }.textSelection(.enabled).lineLimit(4)
          HStack {
            DialogButton(L("cancel")) { confirm = false }.keyboardShortcut(.cancelAction)
            Spacer()
            DialogButton(L("sendMessageLabel"), primary: true) {
              confirm = false
              send()
            }.accessibilityIdentifier("confirm-send").dialogKey()
          }
        }.padding(20).frame(width: 350 + 16 * buttons.extra).background(MailStyle.paper)
          .foregroundStyle(MailStyle.ink).mailControls(accent: m.prefs.accent)
      }
  }
  private func close() {
    do {
      if !m.draftKey.hasPrefix("server-") && (isMailing || session.saved != nil || !m.draft.paths.isEmpty || (!m.draft.body.isEmpty && m.draft.body != "\n\n" + (m.draftProfile?.signature?.text ?? ""))) {
        try m.persistDraft()
      }
      m.composing = false
      if m.inDrafts { Task { await m.refresh() } }
    } catch { issue = error.localizedDescription }
  }
  func send() {
    guard !isMailing, !sending, !awaitingConfirmation, let p = m.draftProfile else { return }
    guard p.address == m.draft.from else { issue = L("theSenderSAddressHasChanged"); return }
    let url = m.draftURL(p, m.draftKey)
    guard !m.sendingDrafts.contains(url) else { return }
    do { try m.persistDraft() } catch { issue = L("couldNotSaveTheDraft"); return }
    let sentDraft = m.draft
    let sentKey = m.draftKey
    issue = ""
    sending = true
    Task {
      defer { sending = false }
      do {
        try await m.submitSavedDraft(sentDraft, key: sentKey, profile: p)
      } catch {
        await m.reloadPendingSent(p)
        if !awaitingConfirmation { issue = error.localizedDescription }
      }
    }
  }
}

struct EditorToolbar: View {
  @ObservedObject var editor: EditorHandle
  @Environment(\.mailButtonSize) private var buttons
  private var side: CGFloat { max(28, buttons.side) }
  var body: some View {
    ViewThatFits(in: .horizontal) {
      HStack(spacing: 2) { history; separation; typography; separation; styling; separation; insertions }
        .fixedSize(horizontal: true, vertical: false)
      VStack(alignment: .leading, spacing: 2) {
        HStack(spacing: 2) { history; separation; typography }
        HStack(spacing: 2) { styling; separation; insertions }
      }.fixedSize(horizontal: true, vertical: false)
      LazyVGrid(columns: [GridItem(.adaptive(minimum: side, maximum: side), spacing: 2)],
                alignment: .leading, spacing: 2) {
        history
        typography
        styling
        insertions
      }
    }.padding(.horizontal, 10).padding(.vertical, 4)
      .frame(maxWidth: .infinity, alignment: .leading).background(MailStyle.sidebar)
      .alert(L("image"), isPresented: Binding(get: { editor.imageError != nil }, set: { if !$0 { editor.imageError = nil } })) {
        Button(L("close")) { editor.imageError = nil }.keyboardShortcut(.defaultAction)
      } message: { Text((editor.imageError ?? "") + L("closeEnter")) }
  }
  private var separation: some View { Divider().frame(height: buttons.icon + 4).padding(.horizontal, 3) }
  @ViewBuilder private var history: some View {
    command(L("undo"), "arrow.uturn.backward", "undo", "⌘Z")
    command(L("redo"), "arrow.uturn.forward", "redo", "⇧⌘Z")
  }
  @ViewBuilder private var typography: some View {
    options(L("paragraphStyle"), "textformat", "formatBlock",
            [(L("normalText"), "p"), (L("heading"), "h1"), (L("headingLabel"), "h2"), (L("headingLabelText"), "h3")])
    options(L("fontSizeInPixels"), "textformat.size", "fontSize",
            editor.selection.sizes.enumerated().map { (String($0.element), String($0.offset + 1)) })
    command(L("bold"), "bold", "bold", "⌘B")
    command(L("italic"), "italic", "italic", "⌘I")
    command(L("underline"), "underline", "underline", "⌘U")
    command(L("strikethrough"), "strikethrough", "strikeThrough", "⇧⌘X")
  }
  @ViewBuilder private var styling: some View {
    EditorPalette(title: L("textColor"), symbol: "character", current: editor.selection.ink) {
      editor.format("foreColor", $0)
    }
    EditorPalette(title: L("highlightColor"), symbol: "highlighter", current: editor.selection.highlight, allowsClear: true) {
      editor.format("hiliteColor", $0)
    }
  }
  @ViewBuilder private var insertions: some View {
    command(L("bulletedList"), "list.bullet", "insertUnorderedList")
    command(L("numberedList"), "list.number", "insertOrderedList")
    Button { editor.chooseImages() } label: { icon("photo.badge.plus") }
      .buttonStyle(MailButtonStyle()).accessibilityLabel(L("insertImage")).help(L("insertImage"))
  }
  private func icon(_ symbol: String) -> some View {
    Group {
      switch symbol {
      case "bold": Text(L("editor.boldLetter")).bold()
      case "italic": Text(L("editor.italicLetter")).italic()
      case "underline": Text(L("editor.underlineLetter")).underline()
      default: Image(systemName: symbol)
      }
    }.font(.system(size: buttons.icon)).frame(width: side, height: side)
      .contentShape(Rectangle()).foregroundStyle(MailStyle.muted)
  }
  private func command(_ title: String, _ symbol: String, _ name: String, _ shortcut: String = "") -> some View {
    let selected = editor.selection.commands.contains(name)
    return Button { editor.format(name) } label: {
      icon(symbol).background(selected ? Color.accentColor.opacity(0.20) : .clear, in: RoundedRectangle(cornerRadius: 4))
    }.accessibilityAddTraits(selected ? .isSelected : [])
      .buttonStyle(MailButtonStyle()).help(shortcut.isEmpty ? title : title + " (" + shortcut + ")").accessibilityLabel(title)
  }
  private func options(_ title: String, _ symbol: String, _ name: String, _ choices: [(String, String)]) -> some View {
    let numeric = name == "fontSize"
    let current = numeric ? String(editor.selection.size) : editor.selection.block
    let keys = choices.map(\.1)
    let selected = numeric ? choices.first { $0.0 == current }?.1 ?? "" : current
    return ChoiceMenu(title: title, choices: keys, selected: selected,
                      label: { key in choices.first { $0.1 == key }?.0 ?? key },
                      symbol: { _ in symbol }, width: numeric ? 130 : 215,
                      choose: { editor.format(name, $0) }) {
      if numeric { Text(current).monospacedDigit().mailActionLabel().frame(minWidth: side, minHeight: side) }
      else if current != "p" { Text(current.uppercased()).bold().mailActionLabel().frame(minWidth: side, minHeight: side) }
      else { icon(symbol) }
    }.fixedSize()
      .modifier(HandCursor()).help(title).accessibilityLabel(title).accessibilityValue(current)
  }
}

private struct EditorPalette: View {
  @Environment(\.mailButtonSize) private var buttons
  let title: String
  let symbol: String
  let current: String
  var allowsClear = false
  let apply: (String) -> Void
  @ViewState private var open = false
  private static let swatches = [
    "000000","800000","864000","344B49","008080","000080","460080","666666",
    "B22222","A52A2A","D49E20","008000","40DFCB","0000D5","800080","888888",
    "FF0000","FF8000","FFD700","00BA00","00E4E4","0080FF","EE82EE","AAAAAA",
    "FFA07A","FFB000","FFFF00","00FF00","AFEEEE","ACD8EF","D8BFD8","D3D3D3",
    "FFF0F5","FAEBD7","FFFFE0","F0FFF0","F0FFFF","F0F8FF","F8F8FF","FFFFFF"
  ]
  private func color(_ hex: String) -> Color {
    guard let rgb = UInt32(hex.trimmingCharacters(in: CharacterSet(charactersIn: "#")), radix: 16) else { return .clear }
    return Color(.sRGB, red: Double(rgb >> 16) / 255, green: Double((rgb >> 8) & 255) / 255,
      blue: Double(rgb & 255) / 255, opacity: 1)
  }
  var body: some View {
    Button { open.toggle() } label: {
      VStack(spacing: 1) {
        Image(systemName: symbol).font(.system(size: buttons.icon))
        RoundedRectangle(cornerRadius: 1).fill(color(current)).frame(width: buttons.icon + 3, height: 3)
          .overlay(Rectangle().strokeBorder(MailStyle.muted.opacity(0.4), lineWidth: 0.5))
      }.frame(width: max(28, buttons.side), height: max(28, buttons.side))
    }.buttonStyle(MailButtonStyle()).accessibilityLabel(title).accessibilityValue(current).help(title)
      .popover(isPresented: $open) {
        VStack(alignment: .leading, spacing: 6) {
          LazyVGrid(columns: Array(repeating: GridItem(.fixed(buttons.inline), spacing: 3), count: 8), spacing: 3) {
            ForEach(Self.swatches, id: \.self) { hex in
              let value = "#" + hex
              Button { open = false; apply(value) } label: {
                RoundedRectangle(cornerRadius: 3).fill(color(hex)).frame(width: buttons.inline, height: buttons.inline)
                  .overlay(RoundedRectangle(cornerRadius: 3).strokeBorder(.gray.opacity(0.48)))
                  .overlay { if value == current { Image(systemName: "checkmark").font(.system(size: buttons.text, weight: .bold)).foregroundStyle(.white).shadow(color: .black, radius: 1) } }
              }.buttonStyle(.plain).modifier(HandCursor()).help(value).accessibilityLabel(title + " " + value)
                .accessibilityAddTraits(value == current ? .isSelected : [])
            }
          }
          if allowsClear {
            Button(L("noHighlight")) { open = false; apply("transparent") }.buttonStyle(MailButtonStyle(action: true))
          }
        }.padding(9)
      }
  }
}
