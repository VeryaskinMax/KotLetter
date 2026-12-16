import Foundation
import Observation
import os

@main struct LocalizationTests {
  @MainActor static func main() throws {
    let defaults = UserDefaults.standard
    let previous = defaults.string(forKey: "KotLetterLanguage")
    defaults.removeObject(forKey: "KotLetterLanguage")
    defer { defaults.set(previous, forKey: "KotLetterLanguage") }
    precondition(AppLanguage.current == .en && AppLanguage.resolve("unknown") == .en)
    for language in AppLanguage.allCases {
      let catalog = Catalog.messages[language]!
      let diagnostics = WorkerText.tables[language]!
      precondition(!catalog.isEmpty && catalog.keys == Catalog.messages[.en]!.keys)
      precondition(!diagnostics.isEmpty && diagnostics.keys == WorkerText.tables[.en]!.keys)
    }
    var profile = Profile()
    profile.folderNames = ["Отправленные": "Мои письма"]
    let draft = LocalDraft(id: "1", subject: "Мой текст", to: "", date: Date(), mailing: true)
    precondition(draft.displaySubject == "Mailing · Мой текст")
    precondition(profile.displayFolder("Входящие") == "Inbox")
    precondition(profile.displayFolder("Отправленные") == "Мои письма")
    precondition(folderTitle("Проекты/Входящие") == "Проекты/Входящие")
    precondition(L("count.of", 20, 1000) == "20 of 1000")
    precondition(Catalog.format("{1} {0}", ["{1} %@", "ok"]) == "ok {1} %@")
    precondition(MailStyle.count(1, .email) == "1 email")
    precondition(MailStyle.count(21, .email) == "21 emails")
    let date = Date(timeIntervalSince1970: 1700000000)
    let english = date.mailDate(date: .long, time: .omitted)
    let status = "IMAP FETCH · UID 22 · соединение прервано"
    precondition(WorkerText.localized(status) == "IMAP FETCH · UID 22 · connection interrupted")
    precondition(WorkerText.localized("ошибка SQLite 11") == "SQLite error 11")
    precondition(WorkerText.localized("соединение прервано Повтор через 5 с…") == "connection interrupted Retrying in 5 sec…")
    precondition(WorkerText.localized("Новый текст 123") == "Новый текст 123")
    let changed = OSAllocatedUnfairLock(initialState: false)
    _ = withObservationTracking { L("folder.inbox") } onChange: { changed.withLock { $0 = true } }
    AppLanguage.ru.select()
    precondition(changed.withLock { $0 } && defaults.string(forKey: "KotLetterLanguage") == "ru")
    precondition(profile.displayFolder("Входящие") == "Входящие")
    precondition(draft.displaySubject == "Рассылка · Мой текст")
    precondition(MailStyle.count(11, .email) == "11 писем")
    precondition(MailStyle.count(21, .email) == "21 письмо")
    precondition(MailStyle.count(32, .email) == "32 письма")
    precondition(L("count.of", 20, 1000) == "20 из 1000")
    precondition(WorkerText.localized(status) == status)
    precondition(date.mailDate(date: .long, time: .omitted) != english)
    AppLanguage.en.select()
    precondition(L("folder.inbox") == "Inbox")
    print("LocalizationTests passed")
  }
}
