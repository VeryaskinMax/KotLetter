import SwiftUI
import UniformTypeIdentifiers

struct MailingFields: View {
  @Environment(\.mailButtonSize) private var buttons
  @Binding var draft: Draft
  let audience: MailingList
  let open: () -> Void
  var body: some View {
    VStack(alignment: .leading, spacing: 5) {
      Text(L("mailingName")).font(.subheadline.bold())
      TextField(
        L("optionalDefaultsToTheMessageSubject"),
        text: Binding(
          get: { draft.mailing?.title ?? "" },
          set: { draft.mailing?.title = $0.isEmpty ? nil : $0 }
        )
      ).textFieldStyle(.plain).padding(.horizontal, 7).frame(height: 33)
        .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(MailStyle.line).allowsHitTesting(false))
        .accessibilityLabel(L("mailingName")).accessibilityIdentifier("mailing-title")
      Text(L("onlyYouCanSeeThisName")).font(.caption).foregroundStyle(MailStyle.muted)
    }
    HStack(spacing: 6) {
      Text(L("to")).font(.subheadline.bold()).frame(width: 44, alignment: .leading)
      Button(action: open) {
        HStack(spacing: 6) {
          if let first = audience.recipients.first {
            Text(first.address).lineLimit(1).truncationMode(.middle)
              .padding(.horizontal, 7).padding(.vertical, 4)
              .background(Color.accentColor.opacity(0.10), in: RoundedRectangle(cornerRadius: 5))
            if audience.recipients.count > 1 {
              Text("+\(audience.recipients.count - 1)").font(.caption.bold()).fixedSize()
            }
          } else {
            Text(L("addAddresses")).foregroundStyle(MailStyle.muted)
          }
          Spacer(minLength: 0)
          Label(L("list"), systemImage: "list.bullet").font(.system(size: buttons.text, weight: .bold)).fixedSize()
        }.foregroundStyle(.tint).padding(.horizontal, 7).frame(minHeight: 35 + buttons.extra)
          .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(MailStyle.line))
      }.buttonStyle(MailButtonStyle()).accessibilityIdentifier("mailing-list")
    }
    HStack {
      Label(
        L("sendIndividually") + MailStyle.count(audience.recipients.count, .email),
        systemImage: "lock.shield"
      ).font(.subheadline.weight(.medium)).foregroundStyle(.tint)
      Spacer(minLength: 0)
    }
    HStack {
      Toggle(
        L("greetRecipientsByName"),
        isOn: Binding(
          get: { draft.mailing?.greeting == true }, set: { draft.mailing?.greeting = $0 })
      )
      .modifier(HandCursor()).accessibilityIdentifier("mailing-greeting")
      Spacer(minLength: 0)
    }.font(.subheadline)
    if draft.mailing?.greeting == true {
      let template = draft.mailing?.greetingTemplate ?? Catalog.messages[.ru]?["greetingTemplate"] ?? L("greetingTemplate")
      Text(L("greetingExplanation", template))
      .font(.caption).foregroundStyle(MailStyle.muted).frame(maxWidth: .infinity, alignment: .leading)
    }
  }
}

struct MailingAddressPanel: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.mailButtonSize) private var buttons
  @Environment(\.dismiss) private var dismiss
  @ViewState private var raw: String
  @ViewState private var checked = ""
  @ViewState private var list = MailingList("")
  @ViewState private var importing = false
  @ViewState private var issue = ""
  @FocusState private var focus: Bool
  let apply: (String) -> Void
  init(initial: String, apply: @escaping (String) -> Void) {
    _raw = ViewState(initialValue: initial)
    self.apply = apply
  }

  var body: some View {
    let checking = checked != raw
    let errors = list.errors
    let duplicates = list.problems.count - errors
    VStack(alignment: .leading, spacing: 14) {
      HStack {
        Text(L("mailingRecipients")).font(.title2.bold())
        Spacer()
        Button(action: importList) {
          Label(L("importFromFile"), systemImage: "square.and.arrow.down").mailActionLabel()
        }.buttonStyle(MailButtonStyle()).foregroundStyle(.tint).disabled(importing)
      }
      Text(
        L("enterOneAddressPerLineOr")
      )
      .foregroundStyle(MailStyle.muted).fixedSize(horizontal: false, vertical: true)
      TextEditor(text: $raw).font(.body).scrollContentBackground(.hidden).padding(7)
        .frame(height: 155).background(MailStyle.paper)
        .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(focus ? Color.accentColor : MailStyle.line))
        .focused($focus).accessibilityIdentifier("mailing-addresses")
      HStack {
        if checking && raw.utf8.count > 4096 {
          Text(L("checkingAddresses")).foregroundStyle(MailStyle.muted)
        } else {
          Label(L("ready", list.recipients.count), systemImage: "checkmark.circle").foregroundStyle(.green)
        }
        Spacer()
        if duplicates > 0 { Text(L("duplicatesToSkip", duplicates)).foregroundStyle(.orange) }
        if errors > 0 { Text(L("errors", errors)).foregroundStyle(.red) }
      }.font(.subheadline.weight(.semibold)).lineLimit(1).frame(height: 18)
      // Keep the sheet centered at the same point during validation. Never act on stale rows.
      ScrollView {
        LazyVStack(alignment: .leading, spacing: 0) {
          if !issue.isEmpty { Text(issue).foregroundStyle(.red).font(.caption) }
          ForEach(list.problems) { error in
            Divider()
            HStack {
              Image(systemName: error.duplicate ? "doc.on.doc" : "exclamationmark.circle")
              Text(error.value).lineLimit(1).truncationMode(.middle).foregroundStyle(MailStyle.ink)
              Spacer()
              Text(error.duplicate ? L("duplicate") : L("checkAddress")).font(.caption)
              Button {
                guard checked == raw, !importing, list.entries.indices.contains(error.id) else { return }
                var entries = list.entries
                entries.remove(at: error.id)
                raw = entries.joined(separator: "\n")
              } label: {
                Image(systemName: "xmark").mailIcon()
              }
              .buttonStyle(MailButtonStyle()).help(L("removeFromList")).accessibilityLabel(L("removeFromList"))
              .disabled(checking || importing)
            }.foregroundStyle(error.duplicate ? Color.orange : Color.red).frame(height: 34 + buttons.extra)
          }
        }
      }.frame(height: 70 + 2 * buttons.extra)
      Divider()
      HStack {
        DialogButton(L("cancel")) { dismiss() }.keyboardShortcut(.cancelAction)
        Spacer()
        if importing { ProgressView().controlSize(.small) }
        DialogButton(L("backToMessage"), primary: true) {
          guard checked == raw, !importing, list.valid else { return }
          apply(list.normalized)
          dismiss()
        }
        .disabled(checking || !list.valid || importing).accessibilityIdentifier("mailing-apply").dialogKey()
      }
    }.padding(20).frame(width: 570).background(MailStyle.paper).onAppear { focus = true }
      .task(id: raw) {
        let text = raw
        if text.utf8.count > 4096 {
          do { try await Task.sleep(for: .milliseconds(150)) } catch { return }
        }
        let result = await MailingList.parse(text)
        guard !Task.isCancelled, text == raw else { return }
        list = result
        checked = text
      }
  }

  private func importList() {
    guard let p = m.profile else { return }
    let panel = NSOpenPanel()
    panel.allowedContentTypes =
      [.commaSeparatedText, .plainText] + [UTType(filenameExtension: "xlsx")].compactMap { $0 }
    panel.message = L("txtCSVOrTheFirstSheet")
    guard panel.runModal() == .OK, let file = panel.url else { return }
    importing = true
    issue = ""
    Task {
      defer { importing = false }
      do {
        var request = m.request("importAddresses", p)
        request.name = file.path
        let text = try await m.call(request, String.self)
        raw += (raw.isEmpty ? "" : "\n") + text
      } catch { issue = error.localizedDescription }
    }
  }
}

struct MailingReview: Identifiable {
  let profile: Profile
  let key: String
  let draft: Draft
  let people: [MailingRecipient]
  var id: String { key }
}

struct MailingPreview: Decodable {
  let To, Subject, Body, HTML: String
}

struct MailingReviewPanel: View {
  @EnvironmentObject var m: MailModel
  @Environment(\.dismiss) private var dismiss
  let data: MailingReview
  @ViewState private var position = 0
  @ViewState private var height = 180.0
  @ViewState private var sample: MailingPreview?
  @ViewState private var issue = ""
  @ViewState private var working = false
  @ViewState private var delay = ""
  @ViewState private var greeting = false
  private var editedDraft: Draft {
    var value = data.draft
    value.mailing?.interval = Int(delay) ?? 5
    value.mailing?.greeting = greeting
    return value
  }
  private func keepSettings() {
    guard m.composing, m.draftKey == data.key, m.selected == data.profile.id else { return }
    var current = m.draft
    if validDelay { current.mailing?.interval = Int(delay) ?? 5 }
    current.mailing?.greeting = greeting
    m.composer.edit(current, at: m.draftURL(data.profile, data.key)) { issue = L("couldNotSaveTheDraft") }
  }
  private var person: MailingRecipient { data.people[position] }
  private var validDelay: Bool { (1...3600).contains(Int(delay) ?? 0) }

  var body: some View {
    VStack(spacing: 0) {
      HStack {
        Text(L("reviewMailing")).font(.title2.bold())
        Spacer()
        Text(L("count.of", position+1, data.people.count)).font(.subheadline.monospacedDigit())
        Button {
          position -= 1
        } label: {
          Image(systemName: "chevron.left").mailIcon()
        }
        .disabled(position == 0).accessibilityLabel(L("previousMessage"))
        Button {
          position += 1
        } label: {
          Image(systemName: "chevron.right").mailIcon()
        }
        .disabled(position + 1 == data.people.count).accessibilityLabel(L("nextMessage"))
      }.buttonStyle(MailButtonStyle()).padding(16)
      Divider()
      HStack(spacing: 0) {
        ScrollViewReader { proxy in
          ScrollView {
            LazyVStack(alignment: .leading, spacing: 4) {
              ForEach(Array(data.people.enumerated()), id: \.element.id) { index, recipient in
                Button {
                  position = index
                } label: {
                  HStack(spacing: 7) {
                    Image(systemName: "person.crop.circle").font(.title2)
                    VStack(alignment: .leading, spacing: 3) {
                      if !recipient.name.isEmpty { Text(recipient.name).fontWeight(.semibold) }
                      Text(recipient.address).font(.caption)
                    }.lineLimit(1).truncationMode(.middle)
                    Spacer(minLength: 0)
                  }.padding(8).foregroundStyle(position == index ? Color.accentColor : MailStyle.ink)
                    .background(
                      position == index ? Color.accentColor.opacity(0.12) : .clear,
                      in: RoundedRectangle(cornerRadius: 7))
                }.buttonStyle(MailButtonStyle()).id(index).help(recipient.address)
              }
            }.padding(8)
          }.onChange(of: position) { proxy.scrollTo(position) }
        }.frame(width: 205).background(MailStyle.sidebar)
        Divider()
        ScrollView {
          VStack(alignment: .leading, spacing: 12) {
            HStack {
              Label(L("recipientPreview"), systemImage: "eye").foregroundStyle(MailStyle.muted)
              Spacer()
              Toggle(L("greetRecipientsByName"), isOn: $greeting).modifier(HandCursor())
            }.font(.caption)
            if let sample, sample.To == person.address {
              Text(sample.Subject).font(.title2.bold())
              VStack(alignment: .leading, spacing: 4) {
                Text(L("fromPrefix") + data.profile.address)
                Text(L("toLabel") + sample.To).fontWeight(.semibold)
              }.textSelection(.enabled)
              Divider()
              if sample.HTML.isEmpty {
                Text(sample.Body).textSelection(.enabled)
              } else {
                HTMLMessage(
                  html: sample.HTML, attachments: [], directory: m.paths.attachments,
                  fontSize: m.prefs.message, viewportHeight: 230, height: $height
                )
                .frame(height: min(260, max(65, height))).id(person.id)
              }
              ForEach(data.draft.paths, id: \.self) { path in
                Label(
                  data.draft.filenames?[path] ?? URL(fileURLWithPath: path).lastPathComponent,
                  systemImage: "paperclip"
                ).font(.caption)
              }
            } else if issue.isEmpty {
              ProgressView().controlSize(.small)
            }
          }.frame(maxWidth: .infinity, alignment: .leading).padding(16)
        }
      }.frame(height: 315)
      Divider()
      VStack(alignment: .leading, spacing: 10) {
        HStack {
          Label(L("eachRecipientSeesOnlyTheirOwn"), systemImage: "lock.shield").foregroundStyle(MailStyle.muted)
          Spacer()
          Text(L("interval"))
          TextField("5", text: $delay).frame(width: 54).accessibilityIdentifier("mailing-interval")
          Text(L("sec"))
        }
        if !validDelay { Text(L("enterAWholeNumberBetweenAnd")).foregroundStyle(.red) }
        if !issue.isEmpty { Text(issue).foregroundStyle(.red).fixedSize(horizontal: false, vertical: true) }
        HStack {
          DialogButton(L("back")) {
            keepSettings()
            dismiss()
          }.keyboardShortcut(.cancelAction)
          Spacer()
          if working { ProgressView().controlSize(.small) }
          DialogButton(L("sendLabel") + MailStyle.count(data.people.count, .email), primary: true) {
            submit()
          }
          .disabled(!validDelay || sample?.To != person.address)
          .accessibilityIdentifier("mailing-confirm").dialogKey()
        }
      }.padding(16)
    }.frame(width: 740).background(MailStyle.paper).disabled(working).interactiveDismissDisabled(working)
      .onAppear {
        delay = String(data.draft.mailing?.interval ?? 5)
        greeting = data.draft.mailing?.greeting == true
      }
      .task(id: person.id + String(greeting)) {
        let target = person
        sample = nil
        issue = ""
        do {
          var request = m.request("previewMailing", data.profile)
          request.draft = editedDraft
          request.recipients = [target]
          let result = try await m.call(request, MailingPreview.self)
          if !Task.isCancelled, person == target { sample = result }
        } catch { if !Task.isCancelled { issue = error.localizedDescription } }
      }
  }

  private func submit() {
    guard validDelay, !working, sample?.To == person.address else { return }
    var original = m.draft
    original.mailing = data.draft.mailing
    guard original == data.draft, m.draft.mailing?.raw == data.draft.mailing?.raw else {
      issue = L("theMessageHasChangedReturnTo")
      return
    }
    keepSettings()
    working = true
    Task {
      do {
        try await m.mailings.enqueue(editedDraft, key: data.key, profile: data.profile, in: m)
        dismiss()
      } catch { issue = error.localizedDescription }
      working = false
    }
  }
}
