import Foundation
import Observation
import os

enum AppLanguage: String, CaseIterable, Sendable {
  case en, ru

  var name: String {
    switch self {
    case .en: return "English"
    case .ru: return "Русский"
    }
  }

  var locale: Locale { Locale(identifier: rawValue) }

  static func resolve(_ code: String?) -> Self {
    code.flatMap(Self.init(rawValue:)) ?? .en
  }

  static var current: Self { LanguageSelection.shared.language }

  @MainActor func select() {
    LanguageSelection.shared.language = self
  }

  func plural(_ n: Int) -> String {
    switch self {
    case .en: return n == 1 ? "one" : "other"
    case .ru:
      if (11...14).contains(n % 100) { return "other" }
      if n % 10 == 1 { return "one" }
      return (2...4).contains(n % 10) ? "few" : "other"
    }
  }
}

// The app can show a storage failure before the mail preferences can be read.
// Observe the language separately. Background tasks can format errors as well.
@Observable private final class LanguageSelection {
  static let shared = LanguageSelection()
  static let key = "KotLetterLanguage"
  @ObservationIgnored private let value = OSAllocatedUnfairLock(initialState:
    AppLanguage.resolve(UserDefaults.standard.string(forKey: LanguageSelection.key)))

  var language: AppLanguage {
    get {
      access(keyPath: \.language)
      return value.withLock { $0 }
    }
    set {
      if newValue == language { return }
      UserDefaults.standard.set(newValue.rawValue, forKey: Self.key)
      withMutation(keyPath: \.language) { value.withLock { $0 = newValue } }
    }
  }
}

enum Catalog {
  static func load(_ name: String, _ language: AppLanguage) -> [String: String] {
    var root = Bundle.main.resourceURL
    #if UI_TEST_HOST
    if Bundle.main.bundleURL.pathExtension != "app" {
      root = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("Resources")
    }
    #endif
    guard let file = root?.appendingPathComponent(language.rawValue + ".lproj/" + name + ".strings"),
          let data = try? Data(contentsOf: file),
          let values = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: String]
    else { return [:] }
    return values
  }

  static let messages = Dictionary(uniqueKeysWithValues: AppLanguage.allCases.map { ($0, load("Localizable", $0)) })

  // Substitute only placeholders in the template. A user value may itself contain "{1}" or "%@".
  static func format(_ template: String, _ arguments: [Any]) -> String {
    guard !arguments.isEmpty else { return template }
    var remaining = template[...]
    var result = ""
    while let start = remaining.firstIndex(of: "{"), let end = remaining[start...].firstIndex(of: "}") {
      result += remaining[..<start]
      if let index = Int(remaining[remaining.index(after: start)..<end]), arguments.indices.contains(index) {
        result += String(describing: arguments[index])
      } else {
        result += remaining[start...end]
      }
      remaining = remaining[remaining.index(after: end)...]
    }
    return result + remaining
  }
}

func L(_ key: String, _ arguments: Any...) -> String {
  let template = Catalog.messages[AppLanguage.current]?[key] ?? Catalog.messages[.en]?[key] ?? key
  return Catalog.format(template, arguments)
}

extension Date {
  func mailDate(date: FormatStyle.DateStyle = .numeric, time: FormatStyle.TimeStyle = .shortened) -> String {
    formatted(FormatStyle(date: date, time: time, locale: AppLanguage.current.locale))
  }
}

// Only system IDs have translated titles. User-defined names and server paths are data.
func folderTitle(_ id: String) -> String {
  switch id {
  case "Входящие": return L("folder.inbox")
  case "Отправленные": return L("folder.sent")
  case "Черновики": return L("folder.drafts")
  case "Спам": return L("folder.spam")
  case "Корзина": return L("folder.trash")
  default: return id
  }
}

extension Catalog {
  static func javascript(_ key: String) -> String {
    guard let data = try? JSONEncoder().encode(L(key)) else { return "\"\"" }
    return String(decoding: data, as: UTF8.self)
  }
}

// The worker's existing notice strings are also stored in older mailing reports.
// Only interpret known diagnostic fields, never subjects, names or message contents.
enum WorkerText {
  static let sourceAttached = ". Исходное письмо доступно во вложении."
  static let syncSuffix = ". Загруженные письма сохранены. Загрузка продолжится при следующей проверке."
  static let tables = Dictionary(uniqueKeysWithValues: AppLanguage.allCases.map { ($0, Catalog.load("Worker", $0)) })

  static func localized(_ value: String) -> String {
    guard !value.isEmpty, let strings = tables[AppLanguage.current] else { return value }
    if let direct = strings[value] { return direct }
    if value.hasSuffix(syncSuffix) {
      return localized(String(value.dropLast(syncSuffix.count))) + (strings[syncSuffix] ?? syncSuffix)
    }
    if value.contains(" · ") {
      return value.components(separatedBy: " · ").map(localized).joined(separator: " · ")
    }
    // Existing protocol uses a single nonnegative integer in SMTP, SQLite,
    // import row and retry messages. No input ever becomes a printf format.
    guard let digits = value.range(of: "[0-9]+", options: .regularExpression) else { return value }
    let key = value.replacingCharacters(in: digits, with: "%d")
    let number = String(value[digits])
    if let template = strings[key] { return template.replacingOccurrences(of: "%d", with: number) }
    let retry = "%s Повтор через %d с…"
    let tail = retry.dropFirst(2)
    if key.hasSuffix(tail), let text = strings[retry] {
      let reason = String(key.dropLast(tail.count))
      return text.replacingOccurrences(of: "%d", with: number)
        .replacingOccurrences(of: "%s", with: strings[reason] ?? reason)
    }
    return value
  }
}
