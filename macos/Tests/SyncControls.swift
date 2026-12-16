// Run against KotLetterUITests launched with --three-profiles.
import AppKit
import ApplicationServices

func testApp() -> NSRunningApplication {
  let deadline = Date().addingTimeInterval(5)
  repeat {
    if let app = NSRunningApplication.runningApplications(withBundleIdentifier: "ru.kotletter.ui-tests").first {
      return app
    }
    Thread.sleep(forTimeInterval: 0.1)
  } while Date() < deadline
  fatalError("Запустите тестовое приложение с --three-profiles")
}
let app = testApp()
let root = AXUIElementCreateApplication(app.processIdentifier)
func attribute(_ element: AXUIElement, _ key: String) -> CFTypeRef? {
  var result: CFTypeRef?
  guard AXUIElementCopyAttributeValue(element, key as CFString, &result) == .success else { return nil }
  return result
}
func element(_ id: String) -> AXUIElement? {
  var queue = attribute(root, kAXWindowsAttribute) as? [AXUIElement] ?? []
  var offset = 0
  while offset < queue.count {
    let candidate = queue[offset]
    if attribute(candidate, kAXIdentifierAttribute) as? String == id { return candidate }
    queue += attribute(candidate, kAXChildrenAttribute) as? [AXUIElement] ?? []
    offset += 1
  }
  return nil
}
let ids = (1...3).map { String(format: "00000000-0000-0000-0000-%012d", $0) }
func expectCounts(_ counts: [Int], visible: Bool = false) {
  let deadline = Date().addingTimeInterval(15)
  repeat {
    let matches = zip(ids, counts).allSatisfy { id, expected in
      guard let button = element("sync-profile-" + id), attribute(button, kAXEnabledAttribute) as? Bool == true,
            let status = attribute(button, kAXValueAttribute) as? String else { return false }
      if visible {
        guard let row = element("sync-status-" + id),
              attribute(row, kAXValueAttribute) as? String == status else { return false }
      } else if element("sync-status-" + id) != nil { return false }
      return status.contains("Проверено в") && status.contains("Загружено \(expected) из 50")
    }
    if matches { print("PASS \(counts)"); return }
    Thread.sleep(forTimeInterval: 0.1)
  } while Date() < deadline
  fatalError("Не получены ожидаемые счётчики \(counts)")
}
func press(_ id: String) {
  let deadline = Date().addingTimeInterval(5)
  var button = element(id)
  while button == nil && Date() < deadline {
    Thread.sleep(forTimeInterval: 0.1)
    button = element(id)
  }
  guard let button, AXUIElementPerformAction(button, kAXPressAction as CFString) == .success else {
    fatalError("Недоступна кнопка \(id)")
  }
}
// Wait for one timer tick so manual checks have a full interval before the next one.
func initialCount() -> Int {
  let deadline = Date().addingTimeInterval(10)
  repeat {
    if let button = element("sync-profile-" + ids[0]),
       let status = attribute(button, kAXValueAttribute) as? String,
       let number = status.components(separatedBy: "Загружено ").last?.split(separator: " ").first,
       let count = Int(number) { return count }
    Thread.sleep(forTimeInterval: 0.1)
  } while Date() < deadline
  fatalError("Проверьте запуск тестового окна с --three-profiles")
}
let start = initialCount()
expectCounts([start, start, start])
let base = start + 1
expectCounts([base, base, base])
print("PASS default timer silently checks all three configured profiles")
if CommandLine.arguments.contains("--interval") {
  exit(0)
}
press("sync-profile-" + ids[1])
expectCounts([base, base + 1, base])
guard let all = element("sync"),
      attribute(all, kAXDescriptionAttribute) as? String == "Синхронизировать все ящики" else {
  fatalError("Название общей кнопки")
}
press("sync")
expectCounts([base + 1, base + 2, base + 1], visible: true)
expectCounts([base + 1, base + 2, base + 1])
print("PASS manual results disappear after the check")
