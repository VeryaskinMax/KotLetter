#if UI_TEST_HOST
  import Foundation

  @main @MainActor struct MailingTests {
    static func wait(_ condition: () -> Bool) async throws {
      for _ in 0..<250 {
        if condition() { return }
        try await Task.sleep(for: .milliseconds(50))
      }
      throw Failure("Превышено время ожидания рассылки.")
    }
    static func main() async throws {
      guard let bridge = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail"),
        try String(contentsOf: bridge, encoding: .utf8).contains("TestUIBridge")
      else { throw Failure("Нужен изолированный тестовый модуль.") }
      let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
      defer { try? FileManager.default.removeItem(at: dir) }
      let paths = Locations(root: dir, attachments: dir.appendingPathComponent("attachments"))
      func model() -> MailModel {
        MailModel(
          paths: paths,
          readCredentials: { account in
            let secret = Secret(login: "sender", password: "fixture")
            return Credentials(imap: secret, smtp: secret).editing(account)
          })
      }
      let people = MailingList("Анна <anna@example.test>\r\nB@example.test; ANNA@example.test, bad")
      precondition(!people.valid && people.problems.count == 2 && people.errors == 1 && people.recipients.count == 2)
      precondition(MailingList(people.normalized).recipients == people.recipients)
      precondition(!MailingList("one@example.test <two@example.test>").valid)
      precondition(MailingList("\"Анна, отдел\" <anna@example.test>").recipients.first?.name == "Анна, отдел")
      let candidates =
        (1...8).map { MailingRecipient(name: "Анна №\($0)", address: "team\($0)@example.test") }
        + [MailingRecipient(name: "Марина Садова", address: "anna@example.test")]
      let local = await RecipientDirectory.matches(" eAM ", among: candidates, excluding: ["team1@example.test"])
      precondition(local.map(\.id) == (2...6).map { "team\($0)@example.test" })
      let surname = await RecipientDirectory.matches("САДО", among: candidates, excluding: [])
      precondition(surname.isEmpty)
      let boundary = await RecipientDirectory.matches("AM7@Ex", among: candidates, excluding: [])
      precondition(boundary.map(\.id) == ["team7@example.test"])
      let services = [
        MailingRecipient(name: "Mail", address: "other@example.test"),
        MailingRecipient(name: "Mail", address: "security@id.mail.ru"),
        MailingRecipient(name: "Ozon", address: "Mailer@sender.ozon.ru")
      ]
      let mail = await RecipientDirectory.matches("maiL", among: services, excluding: [])
      precondition(mail.map(\.address) == ["Mailer@sender.ozon.ru", "security@id.mail.ru"])
      let domain = await RecipientDirectory.matches("EnDeR.Oz", among: services, excluding: [])
      precondition(domain.map(\.id) == ["mailer@sender.ozon.ru"])
      let empty = await RecipientDirectory.matches("  ", among: services, excluding: [])
      precondition(empty.isEmpty)
      let full = await RecipientDirectory.matches("team7@example.test", among: candidates, excluding: [])
      precondition(full.map(\.address) == ["team7@example.test"])
      print("PASS address-only substring lookup, ranking, case, exclusions and limit")
      let old = try JSONDecoder().decode(
        MailingOptions.self, from: Data(#"{"raw":"","interval":5,"greeting":true}"#.utf8))
      precondition(old.displayTitle.isEmpty)
      var p = Profile()
      p.address = "sender@example.test"
      p.imap.host = "ready.example.test"
      p.smtp.host = "smtp.example.test"
      p.syncPaused = true
      p.configured = true
      p.signature = MailSignature(text: "Signature", html: "<b>Signature</b>")
      let first = model()
      try first.replace(p)
      first.selected = p.id
      first.compose(mailing: true)
      precondition(first.draft.mailing?.greetingTemplate == L("greetingTemplate"))
      let key = first.draftKey
      precondition(first.draft.to.isEmpty && first.draft.cc.isEmpty && first.draft.body.contains("Signature"))
      first.draft.mailing = MailingOptions(raw: people.normalized, interval: 2, greeting: true, title: "Внутреннее имя")
      first.draft.subject = "Personal"
      first.draft.body = "Текст" + first.draft.body
      first.draft.html = "<div>Текст</div>" + first.draft.html
      try first.persistDraft()
      let indexed = await DraftIndex().list(
        in: first.draftURL(p, key).deletingLastPathComponent(), filter: "внутреннее")
      precondition(indexed.first?.displaySubject == L("mailing") + " · Внутреннее имя · Personal")
      let snapshot = first.draft
      first.composing = false
      first.compose(savedKey: key)
      precondition(first.draft == snapshot)
      var preview = first.request("previewMailing", p)
      preview.draft = first.draft
      preview.recipients = [people.recipients[0]]
      let one = try await first.call(preview, MailingPreview.self)
      precondition(one.To == "anna@example.test" && one.HTML.contains("Анна") && one.Body.contains("Signature"))
      precondition(!one.Body.contains("B@example.test"))
      precondition(one.Subject == "Personal" && !one.HTML.contains("Внутреннее имя"))
      try await first.mailings.enqueue(first.draft, key: key, profile: p, in: first)
      precondition(!first.composing && !FileManager.default.fileExists(atPath: first.draftURL(p, key).path))
      try await wait { first.mailings.job(p.id, key)?.Sent == 1 }
      if let current = first.mailings.job(p.id, key) {
        do {
          try await first.mailings.remove(current, profile: p, in: first)
          preconditionFailure("Removed an active job")
        } catch is Failure {}
      }
      first.mailings.pause(p.id)
      try await wait { !first.mailings.isActive(p.id) }
      precondition(first.mailings.job(p.id, key)?.Next == 2)
      let second = model()
      await second.start()
      precondition(!second.mailings.isActive(p.id) && second.mailings.job(p.id, key)?.Sent == 1)
      precondition(second.mailings.job(p.id, key)?.displayTitle == "Внутреннее имя")
      second.mailings.start(key, profile: p, in: second)
      second.compose()
      let unrelated = second.draftKey
      precondition(second.draft.mailing == nil)
      try await wait { !second.mailings.isActive(p.id) }
      precondition(second.mailings.job(p.id, key)?.Sent == 2 && second.draftKey == unrelated && second.composing)
      var r = second.request("mailingReport", p)
      r.name = key
      let report = try await second.call(r, [MailingResult].self)
      precondition(report.count == 2 && report[0].Mid != report[1].Mid)
      r.action = "mailingMessage"
      r.id = 1
      let letter = try await second.call(r, Letter.self)
      await second.revealRelated(letter)
      precondition(second.thread.count == 1 && second.thread.first?.MessageID == report.first?.Mid)
      let peers = second.replyRecipients(second.thread.first)
      precondition(peers.to == ["anna@example.test"] && peers.cc.isEmpty)
      let contacts = await RecipientDirectory().contacts(for: p, in: second)
      precondition(Set(contacts.map(\.id)) == ["anna@example.test", "b@example.test"])
      try await second.mailings.remove(second.mailings.job(p.id, key)!, profile: p, in: second)
      await second.mailings.reload(p, in: second)
      precondition(second.mailings.job(p.id, key) == nil)
      second.compose(mailing: true)
      let failKey = second.draftKey
      second.draft.mailing = MailingOptions(
        raw: "unknown@example.test\nreject@example.test\nlast@example.test", interval: 1)
      second.draft.subject = "Test"
      try await second.mailings.enqueue(second.draft, key: failKey, profile: p, in: second)
      try await wait { !second.mailings.isActive(p.id) }
      guard let unknown = second.pendingSent[p.id]?.first else { throw Failure("No pending message") }
      precondition(second.mailings.job(p.id, failKey)?.Uncertain == 1)
      precondition(second.mailings.job(p.id, failKey)?.displayTitle == "Test")
      _ = try await second.reviewSubmission(unknown, profile: p, sent: true)
      precondition(second.mailings.issues[failKey] == nil)
      second.mailings.start(failKey, profile: p, in: second)
      try await wait { !second.mailings.isActive(p.id) }
      precondition(second.mailings.job(p.id, failKey)?.Sent == 2 && second.mailings.job(p.id, failKey)?.Failed == 1)
      r.action = "mailingReport"
      r.name = failKey
      let before = try await second.call(r, [MailingResult].self)
      precondition(before.map(\.State) == ["sent", "failed", "sent"] && before[1].Issue.contains("550"))
      try await second.mailings.retry(failKey, position: 0, profile: p, in: second)
      try await wait { !second.mailings.isActive(p.id) }
      let after = try await second.call(r, [MailingResult].self)
      precondition(after.map(\.State) == before.map(\.State))
      precondition(after[0].Mid == before[0].Mid && after[1].Mid != before[1].Mid && after[2].Mid == before[2].Mid)
      print("PASS mailing parser, draft, preview, pause, restart, personal reply, rejection and uncertain delivery")
    }
  }
#endif
