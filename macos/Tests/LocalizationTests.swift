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
    var folders = ["INBOX", "Other", "Empty", "Container"].map {
      Folder(Remote: $0, Local: "Shared", Delimiter: "/", Selectable: $0 != "Container", Selected: true)
    }
    var counts = ServerFolderCounts(values: ["INBOX": 1234, "Empty": 0], pending: ["Other"])
    precondition(counts.display("INBOX") == "1,234" && counts.display("Other") == "…")
    precondition(counts.summary(folders) == "3 of 3 folders selected · Counting emails…")
    counts.pending = []
    precondition(counts.display("Other") == "—" && counts.display("Empty") == "0")
    precondition(counts.summary(folders) == "3 of 3 folders selected · At least 1,234 emails")
    folders[0].Selected = false
    folders[2].Selected = false
    precondition(counts.summary(folders) == "1 of 3 folders selected · Email count unavailable")
    folders[1].Selected = false
    precondition(counts.summary(folders) == "0 of 3 folders selected · 0 emails")
    let date = Date(timeIntervalSince1970: 1700000000)
    let english = date.mailDate(date: .long, time: .omitted)
    let status = "IMAP FETCH · UID 22 · соединение прервано"
    precondition(WorkerText.localized(status) == "IMAP FETCH · UID 22 · connection interrupted")
    let skipped = ProgressEvent(Skipped: 1, Loaded: 5, Total: 5, Processed: 5, Counted: true, Folder: "")
    precondition(skipped.loadedDescription == "Downloaded 5 of 5")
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
    folders[0].Selected = true
    folders[1].Selected = true
    counts.values = ["INBOX": 20, "Other": 1]
    precondition(counts.summary(folders) == "Выбрано папок 2 из 3 · 21 письмо")
    counts.pending = ["Empty"]
    precondition(counts.summary(folders) == "Выбрано папок 2 из 3 · 21 письмо")
    precondition(L("count.of", 20, 1000) == "20 из 1000")
    precondition(WorkerText.localized(status) == status)
    precondition(skipped.loadedDescription == "Загружено 5 из 5")
    precondition(date.mailDate(date: .long, time: .omitted) != english)
    AppLanguage.en.select()
    precondition(L("folder.inbox") == "Inbox")
    print("LocalizationTests passed")
  }
}
