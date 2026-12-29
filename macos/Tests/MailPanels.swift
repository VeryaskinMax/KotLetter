// Run with the isolated --scroll-fixture --inspect-pointer UI host.
// For --mailing, also pass --sender-fixture to the host. An unconfigured
// account opens folder setup after delivery, replacing the mailing report.
import AppKit
import ApplicationServices

func fail(_ reason: String) -> Never { FileHandle.standardError.write(Data((reason + "\n").utf8)); exit(1) }
guard let app = NSRunningApplication.runningApplications(withBundleIdentifier: "ru.kotletter.ui-tests").first else { fail("Нет тестового окна") }
app.activate(options: [])
let root = AXUIElementCreateApplication(app.processIdentifier)
func attr(_ e: AXUIElement, _ key: String) -> CFTypeRef? {
  var value: CFTypeRef?
  guard AXUIElementCopyAttributeValue(e,key as CFString,&value) == .success else { return nil }
  return value
}
func string(_ e: AXUIElement, _ key: String) -> String { attr(e,key) as? String ?? "" }
func find(_ predicate: (AXUIElement) -> Bool) -> AXUIElement? {
  var queue = attr(root,kAXWindowsAttribute) as? [AXUIElement] ?? []
  // During a sheet transition AppKit can expose the same element twice.
  var visited = Set<AXUIElement>()
  var i = 0
  while i < queue.count {
    let e = queue[i]; i += 1
    guard visited.insert(e).inserted else { continue }
    if predicate(e) { return e }
    queue += attr(e,kAXChildrenAttribute) as? [AXUIElement] ?? []
  }
  return nil
}
func control(_ id: String) -> AXUIElement? { find { string($0,kAXIdentifierAttribute) == id } }
func wait(_ label: String, _ check: () -> Bool) {
  let end = Date().addingTimeInterval(10)
  repeat { if check() { return }; Thread.sleep(forTimeInterval: 0.1) } while Date() < end
  fail("Не выполнено: " + label)
}
func press(_ id: String) {
  guard let e = control(id), AXUIElementPerformAction(e,kAXPressAction as CFString) == .success else { fail(id) }
}
func composeNew(_ choice: String = "regular") {
  press("compose-new")
  wait("меню нового письма") { control("choice-" + choice) != nil }
  press("choice-" + choice)
}
func text(_ value: String) -> Bool { find { string($0,kAXValueAttribute) == value } != nil }
func set(_ id: String, _ value: String) {
  guard let e = control(id) else { fail(id) }
  AXUIElementSetAttributeValue(e,kAXFocusedAttribute as CFString,kCFBooleanTrue)
  AXUIElementSetAttributeValue(e,kAXValueAttribute as CFString,value as CFString)
  AXUIElementPerformAction(e,kAXConfirmAction as CFString)
}
func rect(_ e: AXUIElement) -> CGRect {
  guard let pos = attr(e,kAXPositionAttribute), let size = attr(e,kAXSizeAttribute) else { fail("Нет размеров элемента") }
  var p = CGPoint.zero, s = CGSize.zero
  AXValueGetValue(pos as! AXValue,.cgPoint,&p); AXValueGetValue(size as! AXValue,.cgSize,&s)
  return CGRect(origin:p,size:s)
}
func row(_ subject: String) -> AXUIElement? {
  find { string($0,kAXIdentifierAttribute).hasPrefix("letter-") && string($0,kAXDescriptionAttribute).contains(subject) }
}
func mouse(_ type: CGEventType, _ at: CGPoint) {
  guard NSWorkspace.shared.frontmostApplication?.processIdentifier == app.processIdentifier else { fail("Тестовое окно потеряло фокус") }
  CGEvent(mouseEventSource:nil,mouseType:type,mouseCursorPosition:at,mouseButton:.left)?.post(tap:.cghidEventTap)
}
func keyPress(_ code: CGKeyCode = 36, command: Bool = false) {
  guard app.isActive else { fail("Тестовое окно потеряло фокус") }
  for down in [true, false] {
    let event = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: down)!
    event.flags = command ? .maskCommand : []
    event.postToPid(app.processIdentifier)
  }
  Thread.sleep(forTimeInterval: 0.25)
}
func enterText(_ id: String, _ value: String) {
  wait(id) { control(id) != nil }
  guard let e = control(id),
        AXUIElementSetAttributeValue(e,kAXFocusedAttribute as CFString,kCFBooleanTrue) == .success,
        AXUIElementSetAttributeValue(e,kAXValueAttribute as CFString,value as CFString) == .success
  else { fail("Ввод в " + id) }
  Thread.sleep(forTimeInterval: 0.15)
}
func sidebarCommand(_ id: String, _ name: String) {
  guard let folder = control(id), app.isActive else { fail(id) }
  let bounds = rect(folder)
  let point = CGPoint(x: bounds.midX,y: bounds.midY)
  mouse(.mouseMoved,point)
  for type in [CGEventType.rightMouseDown, .rightMouseUp] {
    guard app.isActive else { fail("Тестовое окно потеряло фокус") }
    CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: point,
            mouseButton: .right)?.post(tap: .cghidEventTap)
  }
  wait(name) { control("sidebar-command-" + name) != nil }
  press("sidebar-command-" + name)
}
func buttonNamed(_ name: String) -> AXUIElement? {
  find { string($0,kAXRoleAttribute) == "AXButton" &&
    [string($0,kAXTitleAttribute),string($0,kAXDescriptionAttribute)].contains(name) }
}
// A saved small window can leave virtualized rows and the resize handle offscreen.
if CommandLine.arguments.contains("--tall-window") {
  wait("окно приложения") { (attr(root,kAXWindowsAttribute) as? [AXUIElement])?.first != nil }
  guard let main = (attr(root,kAXWindowsAttribute) as? [AXUIElement])?.first,
        let screen = NSScreen.main else { fail("Окно приложения") }
  var origin = CGPoint(x:screen.visibleFrame.minX + 10, y:screen.frame.maxY - screen.visibleFrame.maxY + 4)
  var bounds = CGSize(width:min(1120, screen.visibleFrame.width - 20), height:min(960, screen.visibleFrame.height - 8))
  guard let point = AXValueCreate(.cgPoint, &origin), let size = AXValueCreate(.cgSize, &bounds),
        AXUIElementSetAttributeValue(main, kAXPositionAttribute as CFString, point) == .success,
        AXUIElementSetAttributeValue(main, kAXSizeAttribute as CFString, size) == .success else { fail("Размер окна") }
  Thread.sleep(forTimeInterval:0.5)
  print("Window", rect(main).size)
}
if !Set(CommandLine.arguments).isDisjoint(with: ["--compose-extras", "--mailing-layout", "--mailing", "--sender"]) {
  // Give NSWorkspace time to deliver the activation notification before sending events.
  wait("активация тестового окна") {
    RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    return NSWorkspace.shared.frontmostApplication?.processIdentifier == app.processIdentifier
  }
}
// The default UI host has a custom profile with two synthetic passwords.
if CommandLine.arguments.contains("--server-change") {
  wait("настройки") { control("settings") != nil }
  press("settings")
  wait("выбор вкладки") { control("settings-tab-1") != nil }
  press("settings-tab-1")
  wait("редактор профиля") { buttonNamed("Редактировать профиль") != nil }
  guard let edit = buttonNamed("Редактировать профиль"),
        AXUIElementPerformAction(edit, kAXPressAction as CFString) == .success else { fail("Профиль недоступен") }
  func field(_ host: String) -> AXUIElement? {
    find { string($0, kAXRoleAttribute) == "AXTextField" && string($0, kAXValueAttribute) == host }
  }
  let original = "smtp.example.test", changed = "other.example.test"
  wait("сервер отправки") { field(original) != nil }
  guard control("server-password-required") == nil else { fail("Пароль очищен до изменения сервера") }
  for (before, after) in [(original, changed), (changed, original)] {
    guard let input = field(before),
          AXUIElementSetAttributeValue(input, kAXFocusedAttribute as CFString, kCFBooleanTrue) == .success,
          AXUIElementSetAttributeValue(input, kAXValueAttribute as CFString, after as CFString) == .success
    else { fail("Поле сервера") }
    keyPress(48)
    wait("предупреждение и запрет проверки со старым паролем") {
      field(after) != nil && control("server-password-required") != nil &&
        control("profile-check").map { attr($0,kAXEnabledAttribute) as? Bool == false } == true
    }
  }
  press("cancel-profile")
  print("PASS changing the server clears saved authorization and keeps the prompt until re-entry")
  exit(0)
}
// Start the host with --mapping-fixture, optionally -KotLetterLanguage en.
if CommandLine.arguments.contains("--folder-counts") {
  let english = CommandLine.arguments.contains("--english")
  func value(_ id: String) -> String { control(id).map { string($0, kAXValueAttribute) } ?? "" }
  func summary(_ ru: String, _ en: String) {
    wait("итог " + ru) { value("folder-count-summary") == (english ? en : ru) }
  }
  func canSave() -> Bool {
    control("confirm-folders").map { attr($0,kAXEnabledAttribute) as? Bool == true } == true
  }
  let setup = "setup-folders-00000000-0000-0000-0000-000000000001"
  wait("тестовый профиль") { control(setup) != nil }
  press(setup)
  wait("последнее число писем и ожидание ответа") {
    value("map-count-INBOX").filter(\.isNumber) == "16637" && value("map-count-Filed") == "…"
  }
  guard canSave() else { fail("Подсчёт заблокировал сохранение") }
  press("map-select-Filed")
  enterText("map-local-Filed","Events")
  summary("Выбрано папок 2 из 2 · 6 писем", "2 of 2 folders selected · 6 emails")
  guard value("map-count-INBOX") == "5", value("map-count-Filed") == "1",
        value("map-local-Filed") == "Events" else { fail("Изменение папки во время подсчёта") }
  let left = rect(control("map-select-Filed")!), middle = rect(control("map-count-Filed")!)
  let right = rect(control("map-local-Filed")!)
  guard left.maxX <= middle.minX && middle.maxX <= right.minX && right.width > 172
  else { fail("Колонки пересекаются или сужено поле локальной папки") }
  print("PASS cached and live counts, edit during refresh, column positions", left, middle, right)
  guard let refresh = buttonNamed(english ? "Refresh from Server" : "Обновить список с сервера"),
        AXUIElementPerformAction(refresh, kAXPressAction as CFString) == .success else { fail("Обновление папок") }
  wait("ошибка подсчёта только для одной папки") { value("map-count-Container/Team") == "—" }
  summary("Выбрано папок 4 из 4 · ≥ 6 писем", "4 of 4 folders selected · At least 6 emails")
  guard control("map-count-Container") == nil, value("map-count-Junk") == "0",
        value("map-local-Filed") == "Events", canSave() else { fail("Контейнер или сохранение после отказа") }
  print("PASS refresh preserves edits, ignores containers, distinguishes unavailable counts and keeps Save enabled")
  press("cancel-profile")
  wait("список профилей") { control("add-profile") != nil }
  press("add-profile")
  enterText("profile-address","anna@yandex.ru")
  enterText("profile-app-password","fixture")
  press("profile-check")
  wait("редактирование до загрузки количества") { value("map-count-INBOX") == "…" && canSave() }
  press("all-folders")
  summary("Выбрано папок 0 из 3 · 0 писем", "0 of 3 folders selected · 0 emails")
  press("map-select-INBOX")
  summary("Выбрано папок 1 из 3 · 5 писем", "1 of 3 folders selected · 5 emails")
  wait("невыбранные папки") { value("map-count-Filed") == "1" && value("map-count-Junk") == "0" }
  press("all-folders")
  summary("Выбрано папок 3 из 3 · 6 писем", "3 of 3 folders selected · 6 emails")
  press("cancel-profile")
  press("done-settings")
  print("PASS new profile, zero and unchecked counts, individual and bulk totals")
  exit(0)
}
if CommandLine.arguments.contains("--search-scope") {
  let english = CommandLine.arguments.contains("--english")
  func range(_ n: Int) -> Bool { text("1–" + String(min(n, 25)) + (english ? " of " : " из ") + String(n)) }
  func scope(_ raw: String) {
    press("search-scope")
    wait("меню поиска") { control("choice-" + raw) != nil }
    press("choice-" + raw)
    wait("закрытие меню") { control("choice-" + raw) == nil }
  }
  wait("два тестовых профиля") { range(7) }
  let window = (attr(root,kAXWindowsAttribute) as! [AXUIElement])[0]
  var size = CGSize(width: 950, height: 620)
  AXUIElementSetAttributeValue(window,kAXSizeAttribute as CFString,AXValueCreate(.cgSize,&size)!)
  Thread.sleep(forTimeInterval: 0.4)
  guard let field = control("folder-search"), let picker = control("search-scope"),
    rect(field).width > 40, rect(picker).minX >= rect(field).maxX - 1,
    rect(picker).maxX < rect(control("sync")!).minX else { fail("Поле поиска и меню перекрываются") }
  set("folder-search", "Test copy")
  wait("локальный черновик из другой папки") { range(1) }
  scope("folder")
  wait("папка без совпадений") { text(english ? "No results" : "Ничего не найдено") }
  set("folder-search", "Письмо")
  wait("одна папка") { range(7) }
  scope("all")
  wait("общие результаты") { range(33) && control("select-page") == nil }
  guard let hit = find({string($0,kAXIdentifierAttribute).hasPrefix("search-hit-00000000-0000-0000-0000-000000000002/")})
    else { fail("Нет писем второго профиля") }
  press(string(hit,kAXIdentifierAttribute))
  wait("открытие другого профиля") { control("close-reader") != nil && range(33) }
  scope("profile")
  wait("только выбранный профиль") { range(26) && control("select-page") != nil }
  set("folder-search", "")
  wait("возврат в папку") { range(26) && control("group-threads") != nil }
  print("PASS scope picker, narrow window, 7/33/26 results, cross-profile reader and clear")
  exit(0)
}
if CommandLine.arguments.contains("--sender") {
  func from(_ email: String) -> Bool {
    control("compose-from").map { string($0,kAXValueAttribute).contains(email) } == true
  }
  wait("первая страница") { row("Письмо 100") != nil }
  composeNew()
  wait("адрес открытого профиля") { from("fixture@example.test") }
  enterText("compose-to", "recipient@example.test")
  keyPress()
  wait("получатель добавлен до смены профиля") { buttonNamed("Убрать recipient@example.test") != nil }
  enterText("compose-subject", "Sender switch fixture")
  keyPress(48)
  func subjectEntered() -> Bool {
    control("compose-subject").map { string($0,kAXValueAttribute) == "Sender switch fixture" } == true
  }
  wait("тема введена до смены профиля") { subjectEntered() }
  press("compose-from")
  let choice = "choice-00000000-0000-0000-0000-000000000022"
  wait("меню отправителя") { control(choice) != nil }
  press(choice)
  wait("смена отправителя") { from("second@example.test") && control(choice) == nil }
  wait("список сохранён после смены профиля") { row("Письмо 100") != nil }
  wait("получатель сохранён после смены профиля") { buttonNamed("Убрать recipient@example.test") != nil }
  wait("тема сохранена после смены профиля") { subjectEntered() }
  press("compose-submit")
  wait("подтверждение отправки") { control("confirm-send") != nil }
  wait("адрес в подтверждении") { text("От: second@example.test") }
  press("confirm-send")
  wait("тестовый модуль подтвердил выбор профиля SMTP") { control("compose-submit") == nil }
  composeNew()
  wait("восстановлен отправитель открытого профиля") { from("fixture@example.test") }
  print("PASS sender menu, unchanged list, subject, recipients, signature, SMTP account, next-message default")
  exit(0)
}
if CommandLine.arguments.contains("--compose-extras") {
  func checkSuggestions(_ field: String, _ addresses: [String]) {
    let ids = addresses.map { field + "-suggest-" + $0 }
    wait("подсказки для " + field) { ids.allSatisfy { control($0) != nil } }
    guard let input = control(field),
          let top = ids.compactMap({ control($0).map(rect)?.minY }).min() else { fail(field) }
    let gap = top - rect(input).maxY
    print("\(field), \(ids.count) suggestions, gap to first row \(gap) pt")
    guard gap >= 6, gap <= 26 else { fail("Список должен открываться сразу под полем " + field) }
  }
  func grip() -> CGRect {
    guard let handle = control("compose-resize") else { fail("Нет регулятора высоты") }
    return rect(handle)
  }
  func resize(_ dy: CGFloat) {
    guard let handle = control("compose-resize") else { fail("Нет регулятора высоты") }
    let initial = (attr(handle,kAXValueAttribute) as? NSNumber)?.doubleValue
    AXUIElementPerformAction(handle, "AXScrollToVisible" as CFString)
    Thread.sleep(forTimeInterval: 0.25)
    let before = grip()
    let start = CGPoint(x: before.midX, y: before.midY)
    let end = CGPoint(x: start.x, y: start.y + dy)
    mouse(.mouseMoved, start)
    mouse(.leftMouseDown, start)
    Thread.sleep(forTimeInterval: 0.1)
    mouse(.leftMouseDragged, end)
    Thread.sleep(forTimeInterval: 0.2)
    mouse(.leftMouseUp, end)
    wait("изменение высоты на \(dy)") {
      if let initial, let value = control("compose-resize").flatMap({ attr($0,kAXValueAttribute) as? NSNumber }) {
        return abs(value.doubleValue - initial - dy) < 3
      }
      return abs(grip().midY - end.y) < 3
    }
  }
  wait("первая страница для адресатов") { row("Письмо 100") != nil }
  composeNew()
  wait("новое письмо") { control("compose-resize") != nil }
  Thread.sleep(forTimeInterval: 0.5)
  enterText("compose-to", "AmPlE.")
  checkSuggestions("compose-to", ["news@example.test", "pair@example.test"])
  let firstLine = rect(control("compose-to")!).minY
  let many = (1...8).map { "long-recipient-\($0)@example.test" }.joined(separator: ", ")
  enterText("compose-to", many + ", @")
  checkSuggestions("compose-to", ["news@example.test", "pair@example.test", "news@notion.so", "news@figma.com", "news@github.com"])
  guard rect(control("compose-to")!).minY > firstLine + 10 else { fail("Адресаты не перенеслись на новую строку") }
  enterText("compose-to", "")
  for index in 1...8 {
    guard let remove = buttonNamed("Убрать long-recipient-\(index)@example.test"),
          AXUIElementPerformAction(remove, kAXPressAction as CFString) == .success else { fail("Снять адресата \(index)") }
  }
  enterText("compose-cc", "ws@Fi")
  checkSuggestions("compose-cc", ["news@figma.com"])
  enterText("compose-cc", "")
  let base = grip().midY
  resize(43)
  press("compose-save")
  wait("письмо закрыто") { control("compose-resize") == nil }
  composeNew()
  wait("сохранённая высота") { control("compose-resize") != nil && abs(grip().midY - base - 43) < 3 }
  // As with a newly opened reply, let the sheet finish its animation
  // before sending a drag in screen coordinates.
  Thread.sleep(forTimeInterval: 0.6)
  resize(-43)
  print("PASS resize new message in both directions and restore on reopen")
  enterText("compose-to", "new")
  let suggested = "compose-to-suggest-news@github.com"
  checkSuggestions("compose-to", ["news@github.com", "news@figma.com", "news@notion.so", "news@example.test"])
  let target = rect(control(suggested)!)
  let at = CGPoint(x: target.midX, y: target.midY)
  mouse(.mouseMoved,at)
  mouse(.leftMouseDown,at)
  mouse(.leftMouseUp,at)
  wait("выбор мышью") { buttonNamed("Убрать news@github.com") != nil && control(suggested) == nil }
  enterText("compose-cc","ws@Fi")
  checkSuggestions("compose-cc", ["news@figma.com"])
  keyPress(125)
  keyPress()
  wait("выбор стрелкой и Enter") { buttonNamed("Убрать news@figma.com") != nil && control("confirm-send") == nil }
  enterText("compose-to","news")
  wait("фильтрация выбранных") {
    control("compose-to-suggest-news@example.test") != nil && control(suggested) == nil &&
      control("compose-to-suggest-news@figma.com") == nil
  }
  keyPress(53)
  wait("Esc скрывает список") { control("compose-to-suggest-news@example.test") == nil && control("compose-save") != nil }
  print("PASS click, arrows, Return, Escape and cross-field deduplication")
  press("compose-save")
  wait("переход к письму") { row("Письмо 100") != nil && control("compose-save") == nil }
  let id = string(row("Письмо 100")!, kAXIdentifierAttribute)
  press(id)
  let reply = "reply-" + String(id.dropFirst("letter-".count))
  wait("кнопка ответа") { control(reply) != nil }
  press(reply)
  wait("редактор ответа") { control("compose-resize") != nil }
  Thread.sleep(forTimeInterval: 0.6)
  resize(25)
  resize(-25)
  print("PASS resize reply")
  exit(0)
}
if CommandLine.arguments.contains("--mailing-layout") {
  wait("первая страница") { row("Письмо 100") != nil }
  composeNew("mailing")
  wait("адресаты рассылки") { control("mailing-addresses") != nil && control("mailing-apply") != nil }
  Thread.sleep(forTimeInterval: 0.4)
  func positions() -> [CGFloat] {
    guard let input = control("mailing-addresses"), let apply = control("mailing-apply") else { fail("Пропало поле адресатов") }
    return [rect(input).minY, rect(apply).minY]
  }
  let base = positions()
  let first = "first@example.test\nsecond@example.test\n"
  var movement: CGFloat = 0
  for (tail, status) in [("t", "Ошибок: 1"), ("third@", "Ошибок: 1"), ("third@example.", "Ошибок: 1"),
                         ("third@example.test", "Готово: 3"), ("third@example.", "Ошибок: 1"),
                         ("first@example.test", "Пропустим повторы: 1"), ("a\nb\nc\nd", "Ошибок: 4"),
                         ("third@example.test","Готово: 3")] {
    enterText("mailing-addresses", first + tail)
    wait(status) { text(status) }
    for (a, b) in zip(base, positions()) { movement = max(movement, abs(a - b)) }
    let enabled = (control("mailing-apply").flatMap { attr($0,kAXEnabledAttribute) } as? NSNumber)?.boolValue
    guard enabled == !status.hasPrefix("Ошибок") else { fail("Доступность перехода к письму") }
  }
  print("Mailing address field and button maximum vertical movement: \(movement) pt")
  guard movement <= 1 else { fail("Окно сдвинулось при проверке адресов") }
  print("PASS stable mailing dialog during edits, invalid addresses and duplicates")
  exit(0)
}
if CommandLine.arguments.contains("--mailing") {
  wait("кнопка написания") { control("compose-new") != nil }
  composeNew()
  wait("обычная форма") { control("compose-to") != nil && control("compose-cc") != nil }
  press("compose-save")
  wait("закрытие обычной формы") { control("compose-submit") == nil }
  composeNew("mailing")
  enterText("mailing-addresses","Анна <anna@example.test>\nanna@example.test\nbad")
  wait("ошибка и повтор") { text("Ошибок: 1") && text("Пропустим повторы: 1") }
  enterText("mailing-addresses","Анна <anna@example.test>\nanna@example.test\ntwo@example.test")
  wait("проверены оба адреса") { text("Готово: 2") && !text("Ошибок: 1") }
  press("mailing-apply")
  wait("форма рассылки") { control("mailing-greeting") != nil && control("compose-cc") == nil }
  enterText("mailing-title","Для команды")
  press("mailing-greeting")
  enterText("compose-subject","Проверка рассылки")
  // The greeting is added at delivery and does not count as the message body.
  func mailingBody() -> AXUIElement? {
    find { string($0,kAXRoleAttribute) == "AXTextArea" && string($0,kAXDescriptionAttribute) == "Текст письма" }
  }
  wait("редактор рассылки") { mailingBody() != nil }
  guard let body = mailingBody(),
        AXUIElementSetAttributeValue(body,kAXFocusedAttribute as CFString,kCFBooleanTrue) == .success
  else { fail("Фокус в редакторе рассылки") }
  keyPress(18)
  wait("текст рассылки") { string(body,kAXValueAttribute).contains("1") }
  press("compose-submit")
  wait("индивидуальный предпросмотр") { text("Кому: anna@example.test") && control("mailing-confirm") != nil }
  enterText("mailing-interval","2")
  press("mailing-confirm")
  wait("фоновая отправка") { control("open-mailings") != nil && control("compose-submit") == nil }
  press("open-mailings")
  wait("итог рассылки") { text("Принято сервером: 2 из 2") && text("Для команды") && text("Тема: Проверка рассылки") }
  press("mailing-remove")
  wait("подтверждение удаления") { control("mailing-confirm-remove") != nil }
  keyPress()
  guard control("mailing-confirm-remove") != nil else { fail("Отчёт удалён по Enter") }
  keyPress(36,command:true)
  wait("отчёт удалён") { control("mailing-confirm-remove") == nil && control("open-mailings") == nil }
  print("PASS compose menu, validation, individual preview, interval, title and report deletion via Cmd-Enter")
  exit(0)
}
func previewReady(_ name: String) -> Bool {
  control("preview-ready").map {
    string($0, kAXRoleAttribute) == "AXWindow" && string($0, kAXTitleAttribute) == name
  } == true
}
func exercisePreviewWindow() {
  guard let window = control("preview-ready") else { fail("Нет отдельного окна предпросмотра") }
  let initial = rect(window)
  guard initial.width > 650, initial.height > 490 else { fail("Маленькое окно предпросмотра") }
  var small = CGSize(width: initial.width - 130, height: initial.height - 110)
  var origin = CGPoint(x: initial.minX + 30, y: initial.minY + 25)
  var large = initial.size
  guard AXUIElementSetAttributeValue(window,kAXSizeAttribute as CFString,AXValueCreate(.cgSize, &small)!) == .success
  else { fail("Окно не уменьшается") }
  wait("уменьшение окна") { abs(rect(window).width - small.width) <= 1 && abs(rect(window).height - small.height) <= 1 }
  guard AXUIElementSetAttributeValue(window,kAXPositionAttribute as CFString,AXValueCreate(.cgPoint, &origin)!) == .success
  else { fail("Окно не перемещается") }
  wait("перемещение окна") { abs(rect(window).minX - origin.x) <= 1 && abs(rect(window).minY - origin.y) <= 1 }
  guard AXUIElementSetAttributeValue(window,kAXSizeAttribute as CFString,AXValueCreate(.cgSize, &large)!) == .success
  else { fail("Окно не увеличивается") }
  wait("увеличение окна") { abs(rect(window).width - large.width) <= 1 && abs(rect(window).height - large.height) <= 1 }
  print("PASS independent preview \(Int(initial.width))x\(Int(initial.height)), resize, move and enlarge")
}
if CommandLine.arguments.contains("--attachment-preview") {
  func preview(_ name: String, missing: Bool = false) {
    let id = "compose-preview-" + name
    wait("вложение " + name) { control(id) != nil }
    press(id)
    wait("предпросмотр " + name) {
      control("close-preview") != nil && (missing
        ? text("Не удалось открыть вложение. Проверьте доступ к файлу.")
        : previewReady(name))
    }
    if !missing { exercisePreviewWindow() }
    wait("фокус окна предпросмотра") {
      guard let window = control(missing ? "preview-title" : "preview-ready") else { return false }
      return attr(window, kAXMainAttribute) as? Bool == true
    }
    keyPress(missing ? 53 : 36)
    wait("возврат в редактор после " + name) { control("close-preview") == nil && control(id) != nil }
  }
  preview("пример.txt")
  preview("нет.pdf", missing: true)
  press("compose-remove-нет.pdf")
  wait("удалено только выбранное вложение") {
    control("compose-preview-нет.pdf") == nil && control("compose-preview-пример.txt") != nil
  }
  preview("пример.txt")
  press("compose-save")
  wait("переход к письму") { row("Письмо 100") != nil && control("compose-save") == nil }
  let id = string(row("Письмо 100")!, kAXIdentifierAttribute)
  press(id)
  let reply = "reply-" + String(id.dropFirst("letter-".count))
  wait("кнопка ответа") { control(reply) != nil }
  press(reply)
  preview("Снимок.png")
  print("PASS compose and reply previews, original filename, missing file, close and separate removal")
  exit(0)
}
if CommandLine.arguments.contains("--reader-fixture") {
  func previewPDF(_ id: String) {
    press(id)
    wait("предпросмотр документа с расширением PDF") {
      previewReady("Файл.pdf")
    }
    exercisePreviewWindow()
    press("close-preview")
    wait("закрытие предпросмотра") { control("close-preview") == nil }
  }
  func firstReference() -> AXUIElement? {
    find { string($0,kAXIdentifierAttribute).hasPrefix("original-") &&
      string($0,kAXDescriptionAttribute).contains("Ответ 119.") }
  }
  wait("переписка из 120 писем") { firstReference() != nil }
  let reference = string(firstReference()!, kAXIdentifierAttribute)
  let target = String(reference.dropFirst("original-".count))
  guard control("reply-" + target) == nil else { fail("Раннее раскрытие") }
  press(reference)
  wait("действия и вложение исходного письма") {
    control("reply-" + target) != nil && control("attachment-" + target + "-0") != nil
  }
  previewPDF("attachment-" + target + "-0")
  press("card-" + target)
  wait("сворачивание исходного сообщения") { control("reply-" + target) == nil }
  press("card-" + target)
  wait("повторная загрузка") { control("forward-" + target) != nil }
  press("forward-" + target)
  wait("пересылка") { control("forward-back") != nil }
  previewPDF("compose-preview-Файл.pdf")
  press("forward-back")
  wait("возврат к выбранному письму") { control("reply-" + target) != nil && control("compose-submit") == nil }
  print("PASS parent link, deferred card, collapse, reopen and forward back in 120-message thread")
  exit(0)
}
if CommandLine.arguments.contains("--saved-reply") {
  let reply = { find { string($0,kAXIdentifierAttribute).hasPrefix("draft-")
    && string($0,kAXDescriptionAttribute).contains("Re: Письмо 100") } }
  wait("черновик сохранённого ответа") { reply() != nil }
  press(string(reply()!,kAXIdentifierAttribute))
  wait("исходный текст под редактором") {
    guard let editorEnd = control("compose-submit"),
          let body = find({ string($0,kAXValueAttribute) == "Предпросмотр сообщения" }) else { return false }
    return text("Исходное письмо") && rect(body).midY > rect(editorEnd).maxY
  }
  print("PASS reopened reply shows the original message below the editor")
  exit(0)
}
func clickUnread(_ key: String) {
  guard let button = control("mark-read-" + key) else { fail("Нет индикатора") }
  let box = rect(button)
  guard box.width >= 22 && box.height >= 22 else { fail("Маленькая область нажатия") }
  let center = CGPoint(x: box.midX, y: box.midY)
  mouse(.mouseMoved, center)
  mouse(.leftMouseDown, center)
  mouse(.leftMouseUp, center)
  wait("отметка прочитанного в строке") {
    control("mark-read-" + key) == nil &&
      control("letter-" + key).map { string($0,kAXValueAttribute) == "Прочитано" } == true
  }
  guard control("close-reader") == nil else { fail("Клик открыл письмо") }
}
func badge(_ count: Int) -> Bool {
  control("test-unread-badge").map { string($0,kAXValueAttribute) == String(count) } == true
}
// Launch with --sidebar-fixture --inspect-pointer. Both profiles have a
// three-message thread with one unread message and a paused connection.
if CommandLine.arguments.contains("--profile-unread") {
  let prefix = "toggle-profile-"
  wait("два профиля") { badge(2) && row("Айдентика") != nil }
  guard let toggle = find({ string($0,kAXIdentifierAttribute).hasPrefix(prefix) }) else { fail("Нет стрелки") }
  let id = String(string(toggle,kAXIdentifierAttribute).dropFirst(prefix.count))
  let indicator = "profile-unread-" + id
  guard control(indicator) == nil else { fail("Счётчик развёрнутого профиля") }
  press(prefix + id)
  wait("счётчик свёрнутого профиля") { control(indicator).map { string($0,kAXValueAttribute) == "1" } == true }
  press(indicator)
  wait("одно непрочитанное без группировки") {
    text("Непрочитанные") && text("1–1 из 1") && control("group-threads") == nil && row("Айдентика") != nil
  }
  let key = String(string(row("Айдентика")!, kAXIdentifierAttribute).dropFirst("letter-".count))
  wait("имя папки в строке") {
    control("letter-folder-" + key).map { string($0,kAXValueAttribute).contains("Входящие") } == true
  }
  guard control(indicator) != nil && badge(2) else { fail("Открытие списка изменило счётчики") }
  press("select-" + key)
  wait("выбрано непрочитанное") { text("Выбрано: 1") }
  press("letter-" + key)
  wait("прочитано только выбранное письмо") {
    badge(1) && control(indicator) == nil && text("Нет непрочитанных писем") &&
      control("close-reader") != nil && !text("Выбрано: 1")
  }
  press(prefix + id)
  press("profile-" + id)
  wait("возврат к перепискам") { control("group-threads").map { string($0,kAXValueAttribute) == "Включено" } == true }
  print("PASS collapsed profile badge, unread row, folder caption, read, Dock and grouping")
  press("setup-folders-" + id)
  wait("список серверных папок") { control("map-local-INBOX") != nil }
  guard let sheet = find({ string($0,kAXRoleAttribute) == "AXSheet" }),
        let field = control("map-local-INBOX"), let button = control("popup-Выбрать локальную папку")
  else { fail("Нет окна настроек или элементов выбора папок") }
  let initial = rect(sheet).size
  let width = rect(field).width
  print("Settings", initial, "local field", width, "menu", rect(button).width)
  guard initial.width >= 780, width > 172, rect(button).width >= 100 else { fail("Узкая настройка папок") }
  func dragSheetEdge(step: CGFloat) {
    let bounds = rect(sheet)
    let start = CGPoint(x: bounds.maxX - 2, y: bounds.maxY - 2)
    let cursor = CGEvent(source: nil)?.location
    mouse(.mouseMoved, start)
    Thread.sleep(forTimeInterval: 0.2)
    mouse(.leftMouseDown, start)
    for i in 1...14 {
      Thread.sleep(forTimeInterval: 0.02)
      mouse(.leftMouseDragged, CGPoint(x: start.x + CGFloat(i) * step, y: start.y))
    }
    mouse(.leftMouseUp, CGPoint(x: start.x + 14 * step, y: start.y))
    if let cursor { mouse(.mouseMoved, cursor) }
    Thread.sleep(forTimeInterval: 0.4)
  }
  dragSheetEdge(step: 6)
  wait("поле стало шире") { rect(field).width > width + 20 }
  print("Resized", rect(sheet).size, "local field", rect(field).width)
  dragSheetEdge(step: -13)
  guard rect(sheet).width >= 780, rect(sheet).width <= initial.width, rect(field).width > 172 else {
    fail("При сужении потеряна минимальная ширина настроек")
  }
  press("cancel-profile")
  press("done-settings")
  print("PASS resizable settings, folder input grows and picker fits")
  exit(0)
}
if CommandLine.arguments.contains("--unread-thread") {
  wait("непрочитанное письмо") { badge(1) && row("Айдентика") != nil }
  press("group-threads")
  wait("непрочитанная переписка") { find { string($0,kAXIdentifierAttribute).hasPrefix("thread-count-") } != nil }
  let key = String(string(row("Айдентика")!, kAXIdentifierAttribute).dropFirst("letter-".count))
  clickUnread(key)
  wait("счётчик переписки") { badge(0) }
  press("group-threads")
  wait("несгруппированные прочитанные строки") {
    find { string($0,kAXIdentifierAttribute).hasPrefix("thread-count-") || string($0,kAXIdentifierAttribute).hasPrefix("mark-read-") } == nil
      && row("Айдентика") != nil
  }
  print("PASS grouped unread indicator marks conversation read without opening it")
  exit(0)
}
if CommandLine.arguments.contains("--button-sizes") {
  // Pass --scroll-fixture to the host. For minimum width use --narrow-fixture
  // on both processes. With -KotLetterLanguage en, pass --english to this test.
  let english = CommandLine.arguments.contains("--english")
  let narrow = CommandLine.arguments.contains("--narrow-fixture")
  wait("загрузка списка") { row("Письмо 100") != nil }
  guard let item = row("Письмо 100") else { fail("Первая строка") }
  let letter = string(item, kAXIdentifierAttribute)
  let checkbox = "select-" + letter.dropFirst("letter-".count)
  press(letter)
  wait("открытое письмо") { control("close-reader") != nil }
  press("select-page")
  let clear = english ? "action-Clear Selection" : "action-Снять выделение"
  wait("массовые действия") { control(clear) != nil }
  func bounds(_ id: String) -> CGRect {
    guard let e = control(id) else { fail(id) }
    return rect(e)
  }
  func verify(_ size: CGFloat, _ inline: CGFloat) {
    wait("размеры в списке и открытом письме") {
      abs(bounds("close-reader").width - size) <= 1 && abs(bounds(clear).width - size) <= 1
        && abs(bounds(checkbox).width - inline) <= 1
    }
    let left = bounds("sidebar-divider").maxX, right = bounds("list-divider").minX
    var frames: [CGRect] = []
    if narrow && right - left >= 220 { fail("Не достигнута минимальная ширина списка") }
    let actions = english
      ? ["popup-Select Messages", "action-Read", "action-Unread", "popup-Move to Folder",
         "action-Forward", "action-Mark as Spam", "action-Trash", "action-Next page", "action-Previous page"]
      : ["popup-Выбор писем", "action-Прочитано", "action-Непрочитано", "popup-Переместить в папку",
         "action-Переслать", "action-Это спам", "action-В корзину", "action-Следующая страница", "action-Предыдущая страница"]
    for id in ["group-threads", "important-only", "select-page"] + actions + [clear] {
      let frame = bounds(id)
      if frame.minX < left - 1 || frame.maxX > right + 1 ||
        frames.contains(where: { $0.intersects(frame.insetBy(dx: 1, dy: 1)) }) {
        fail("Кнопка перекрыта или вне списка: " + id + " " + String(describing: frame))
      }
      frames.append(frame)
    }
    print("PASS reader and batch controls", size, "row", inline, "list width", right-left)
  }
  func choose(_ key: String, _ current: String, save: Bool) {
    press("settings")
    wait("сохранённый размер " + current) {
      control("button-size").map { string($0, kAXValueAttribute) == current } == true
    }
    press("button-size")
    wait("меню размеров") { control("choice-" + key) != nil }
    press("choice-" + key)
    if save {
      press("save-general")
      wait("сохранение размера") { text(english ? "Settings saved." : "Настройки сохранены.") }
    }
    press("done-settings")
    wait("настройки закрыты") { control("done-settings") == nil }
  }
  verify(30, 25)
  choose("large", english ? "Regular" : "Обычный", save: false)
  verify(30, 25)
  choose("large", english ? "Regular" : "Обычный", save: true)
  verify(36, 30)
  choose("compact", english ? "Large" : "Крупный", save: true)
  verify(22, 20)
  choose("regular", english ? "Compact" : "Компактный", save: true)
  verify(30, 25)
  press(clear)
  press("close-reader")
  wait("возврат к списку") { control("close-reader") == nil && control(clear) == nil }
  exit(0)
}
wait("первая страница") { text("1–25 из 100") }
guard control("test-unread-badge").map({ string($0,kAXValueAttribute) == "0" }) == true,
      control("folder-Черновики").map({ string($0,kAXDescriptionAttribute).contains("3") }) == true else { fail("Счётчики черновиков и Dock") }
print("PASS two local drafts plus one IMAP draft, Dock zero")
guard let first = row("Письмо 100") else { fail("Первая строка") }
if CommandLine.arguments.contains("--label-keys") {
  let key = String(string(first,kAXIdentifierAttribute).dropFirst("letter-".count))
  let bounds = rect(first)
  mouse(.mouseMoved,CGPoint(x:bounds.midX,y:bounds.midY))
  wait("метки письма") { control("tag-" + key) != nil }
  press("tag-" + key)
  enterText("new-label-name","EnterTest")
  keyPress()
  wait("метка сохранена") {
    control("cancel-labels") == nil && find {
      string($0,kAXRoleAttribute) == "AXButton" && string($0,kAXDescriptionAttribute).hasPrefix("EnterTest, 1")
    } != nil
  }
  print("PASS Return saves a new message label")
  composeNew()
  enterText("compose-to","test@example.test")
  keyPress()
  wait("получатель добавлен") { buttonNamed("Убрать test@example.test") != nil && control("confirm-send") == nil }
  press("compose-save")
  print("PASS Return commits recipient without sending")
  exit(0)
}
if CommandLine.arguments.contains("--folder-keys") {
  sidebarCommand("folder-Входящие", "Добавить вложенную папку")
  enterText("new-folder-name", "   ")
  keyPress()
  guard let create = control("create-folder"), attr(create,kAXEnabledAttribute) as? Bool == false
  else { fail("Пустое название") }
  enterText("new-folder-name", "Моё")
  guard control("create-folder") != nil else { fail("Преждевременное создание") }
  keyPress()
  let id = "folder-Входящие/Моё"
  wait("создание папки клавишей Enter") { control("create-folder") == nil && control(id) != nil }
  print("PASS Return creates a nested folder only with a valid name")
  sidebarCommand(id, "Удалить")
  wait("окно удаления папки") { control("confirm-folder-removal") != nil }
  keyPress()
  guard control("confirm-folder-removal") != nil else { fail("Обычный Enter при удалении папки") }
  keyPress(command: true)
  wait("удаление папки с ⌘ Enter") { control("confirm-folder-removal") == nil && control(id) == nil }
  print("PASS only Command-Return confirms folder deletion")
  exit(0)
}
if CommandLine.arguments.contains("--rule-keys") {
  press("open-rules")
  wait("список правил") { control("new-rule") != nil }
  press("new-rule")
  enterText("rule-name","Проверка Enter")
  keyPress()
  guard control("save-rule") != nil else { fail("Сохранено неполное правило") }
  enterText("rule-value","sender@example.test")
  press("popup-Операция")
  wait("список условий") { control("choice-equals") != nil }
  keyPress(125)
  keyPress()
  guard control("choice-equals") == nil, control("save-rule") != nil else { fail("Enter в меню") }
  enterText("rule-value","test@example.test")
  keyPress()
  wait("сохранение правила") { control("save-rule") == nil && buttonNamed("Удалить правило") != nil }
  print("PASS Return chooses an option, then separately saves the validated rule")
  func deletePrompt() {
    guard let button = buttonNamed("Удалить правило") else { fail("Нет правила") }
    AXUIElementPerformAction(button,kAXPressAction as CFString)
    wait("подтверждение удаления правила") { buttonNamed("Удалить") != nil }
  }
  deletePrompt()
  keyPress()
  if buttonNamed("Удалить") == nil {
    guard buttonNamed("Удалить правило") != nil else { fail("Обычный Enter удалил правило") }
    deletePrompt()
  }
  keyPress(command: true)
  wait("удаление правила с ⌘ Enter") { text("В этом ящике пока нет обычных правил.") && buttonNamed("Удалить") == nil }
  guard let close = buttonNamed("Закрыть окно") else { fail("Закрытие правил") }
  AXUIElementPerformAction(close,kAXPressAction as CFString)
  wait("возврат из правил") { control("new-rule") == nil }
  print("PASS only Command-Return deletes the rule")
  exit(0)
}
if CommandLine.arguments.contains("--settings-keys") {
  press("settings")
  enterText("batch-size-related","0")
  keyPress()
  guard !text("Настройки сохранены.") else { fail("Сохранён неверный размер порции") }
  enterText("batch-size-related","15")
  keyPress()
  wait("сохранение общих настроек") { text("Настройки сохранены.") }
  press("settings-tab-1")
  wait("профили") { control("add-profile") != nil }
  press("add-profile")
  enterText("profile-address","anna@yandex.ru")
  enterText("profile-app-password","fixture")
  keyPress()
  wait("проверка тестового подключения") { text("Подключение подтверждено") && control("confirm-folders") != nil }
  print("PASS Return validates settings and checks connection before saving")
  press("signature-details")
  func signature() -> AXUIElement? {
    find { string($0,kAXRoleAttribute) == "AXTextArea" && string($0,kAXDescriptionAttribute) == "Подпись для писем" }
  }
  wait("появление подписи") { signature() != nil }
  guard let editor = signature() else { fail("Нет поля подписи") }
  AXUIElementPerformAction(editor,"AXScrollToVisible" as CFString)
  AXUIElementSetAttributeValue(editor,kAXFocusedAttribute as CFString,kCFBooleanTrue)
  Thread.sleep(forTimeInterval: 0.3)
  keyPress(18)
  wait("фокус в подписи") { signature().map { string($0,kAXValueAttribute).contains("1") } == true }
  keyPress()
  guard control("cancel-profile") != nil else { fail("Enter в подписи сохранил профиль") }
  keyPress(19)
  wait("перенос строки в подписи") { signature().map { string($0,kAXValueAttribute).contains("1\n2") } == true }
  enterText("profile-name","Тест")
  keyPress()
  wait("сохранение профиля") { control("cancel-profile") == nil && control("add-profile") != nil }
  keyPress()
  wait("готово") { control("done-settings") == nil }
  print("PASS Return adds a line in signature, saves profile after leaving it, then closes settings")
  exit(0)
}
if CommandLine.arguments.contains("--move-progress") {
  guard let item = row("Письмо 099") else { fail("Письмо для переноса") }
  press("select-" + String(string(item,kAXIdentifierAttribute).dropFirst("letter-".count)))
  wait("перенос в спам") { control("action-Это спам") != nil }
  press("action-Это спам")
  wait("новое правило") { control("move-with-rule") != nil }
  press("move-with-rule")
  wait("подтверждение применения") { control("apply-move-rules") != nil }
  press("apply-move-rules")
  wait("шкала переноса") { control("move-progress-bar") != nil }
  wait("промежуточный счётчик") {
    guard let count = control("move-count") else { return false }
    let value = string(count,kAXValueAttribute)
    return value.hasSuffix(" из 24") && !value.contains(" 0 из") && !value.contains(" 24 из")
  }
  wait("оценка времени") {
    guard let label = control("move-estimate") else { return false }
    return string(label,kAXValueAttribute).hasPrefix("Осталось")
  }
  wait("конец переноса") { text("Перемещено 24 из 24") }
  wait("возврат к письмам") { text("1–25 из 75") && control("move-count") == nil }
  print("PASS rule progress bar, precise scoped total, time estimate, completion and refreshed inbox")
  exit(0)
}
if CommandLine.arguments.contains("--move-rules") {
  // Start the host with --scroll-fixture --profile-fixture --inspect-pointer.
  func moveToWork(_ subject: String) {
    wait("строка после обновления списка " + subject) { row(subject) != nil }
    guard let item = row(subject) else { fail(subject) }
    press("select-" + String(string(item, kAXIdentifierAttribute).dropFirst("letter-".count)))
    wait("выделено письмо") { control("popup-Переместить в папку") != nil }
    press("popup-Переместить в папку")
    wait("локальная папка") { control("choice-Работа") != nil }
    press("choice-Работа")
    wait("перенос") { control("confirm-move") != nil }
  }
  moveToWork("Письмо 099")
  press("move-with-rule")
  wait("отдельное подтверждение для старых писем") { control("skip-move-rules") != nil }
  press("skip-move-rules")
  wait("перенесено только одно письмо") { text("1–25 из 99") && control("skip-move-rules") == nil }
  moveToWork("Письмо 095")
  guard control("move-with-rule") == nil else { fail("Повторное предложение того же правила") }
  keyPress()
  wait("перенос без второго вопроса") { text("1–25 из 98") && control("confirm-move") == nil }
  moveToWork("Письмо 098")
  keyPress()
  wait("применить правило") { control("apply-move-rules") != nil }
  keyPress()
  wait("результат локального переноса") { text("Перемещено 24 из 24") }
  wait("все письма второго отправителя из разных партий") {
    text("1–25 из 73") && row("Письмо 091") != nil && control("move-count") == nil
  }
  press("folder-Работа")
  wait("в папке назначения 27 писем") { text("1–25 из 27") }
  print("PASS rule confirmation, skip, no repeat, progress and scoped history across pages")
  exit(0)
}
if CommandLine.arguments.contains("--unread") {
  guard let second = row("Письмо 099") else { fail("Вторая строка") }
  let keys = [first, second].map { String(string($0,kAXIdentifierAttribute).dropFirst("letter-".count)) }
  for key in keys { press("select-" + key) }
  wait("выделены два письма") { text("Выбрано: 2") }
  press("action-Непрочитано")
  wait("два непрочитанных письма") { badge(2) && keys.allSatisfy { control("mark-read-" + $0) != nil } }
  clickUnread(keys[0])
  wait("прочитано только первое письмо, выделение сохранено") {
    badge(1) && text("Выбрано: 2") && control("mark-read-" + keys[1]) != nil
  }
  clickUnread(keys[1])
  wait("счётчик обнулился") { badge(0) && text("Выбрано: 2") }
  press("action-Снять выделение")
  press("letter-" + keys[0])
  wait("строка открывает письмо") { control("close-reader") != nil }
  print("PASS two unread dots, mouse clicks, selection, Dock 2/1/0 and regular row activation")
  exit(0)
}
if CommandLine.arguments.contains("--related-scroll") {
  func count(_ n: Int, of total: Int = 23) -> Bool {
    control("count-related").map { string($0,kAXValueAttribute) == "\(n) из \(total)" } == true
  }
  func scrollReader(to value: Double) {
    guard let divider = control("list-divider"), let area = find({
      string($0,kAXRoleAttribute) == "AXScrollArea" && rect($0).minX >= rect(divider).midX
    }), let bar = attr(area,kAXVerticalScrollBarAttribute) else { fail("Полоса прокрутки письма") }
    guard AXUIElementSetAttributeValue(bar as! AXUIElement,kAXValueAttribute as CFString,value as CFNumber) == .success
    else { fail("Прокрутка истории отправителя") }
  }
  wait("появление строки рассылки") { row("Письмо 096") != nil }
  guard let news = row("Письмо 096") else { fail("Письмо рассылки") }
  press(string(news,kAXIdentifierAttribute))
  wait("первая порция по умолчанию") { count(20) }
  Thread.sleep(forTimeInterval: 0.4)
  guard count(20) else { fail("Загрузка до прокрутки") }
  scrollReader(to: 1)
  wait("последние три письма") { count(23) }
  scrollReader(to: 0)
  press("settings")
  wait("настройка размера порции") { control("batch-size-related") != nil }
  for value in ["0","-1","1.5","текст"] {
    set("batch-size-related",value)
    wait("проверка размера порции") { control("save-general").map { attr($0,kAXEnabledAttribute) as? Bool == false } == true }
  }
  set("batch-size-related","9")
  wait("допустимое значение") { control("save-general").map { attr($0,kAXEnabledAttribute) as? Bool == true } == true }
  press("save-general")
  wait("сохранение настроек") { text("Настройки сохранены.") }
  press("done-settings")
  wait("новый размер порции в открытом письме") { count(9) }
  scrollReader(to: 1)
  wait("вторая порция") { count(18) }
  scrollReader(to: 1)
  wait("неполная последняя порция") { count(23) }
  press(string(row("Письмо 100")!,kAXIdentifierAttribute))
  wait("смена отправителя") { count(1,of: 1) }
  guard text("1–25 из 100") else { fail("Сбилась основная пагинация") }
  print("PASS automatic contact history 20/23, 23/23, settings validation, 9/18/23, independent main list, change of sender")
  exit(0)
}
if CommandLine.arguments.contains("--selection-menus") {
  func countSelected(_ n: Int) -> Bool { text("Выбрано: " + String(n)) }
  func selectFolder(_ n: Int, filtered: Bool = false) {
    press("popup-Выбор писем")
    let command = n == 0 ? "Снять выделение" : filtered ? "Выбрать письма без черновиков" : "Выбрать всю папку"
    wait("команда выбора") { control("choice-" + command) != nil }
    press("choice-" + command)
    wait("выбрано писем " + String(n)) {
      n == 0 ? control("popup-Переместить в папку") == nil : countSelected(n)
    }
  }
  guard let group = control("group-threads"), let important = control("important-only"),
        let page = control("select-page"), let arrow = control("popup-Выбор писем") else { fail("Шапка списка") }
  guard abs(rect(page).midY-rect(arrow).midY) < 3, rect(arrow).minX >= rect(page).maxX-1,
        abs(rect(group).midY-rect(important).midY) < 3, rect(important).maxY < rect(page).minY else { fail("Положение переключателей и выбора") }
  press("important-only")
  wait("фильтр важных") { text("Нет важных писем") }
  press("important-only")
  wait("отключение фильтра") { text("1–25 из 100") }
  press("select-page")
  wait("выбор страницы") { countSelected(25) }
  selectFolder(100)
  guard text("1–25 из 100") else { fail("Выбор всей папки изменил видимый диапазон") }
  press("select-page")
  wait("снятие выбора одной страницы") { countSelected(75) }
  selectFolder(100)
  selectFolder(0)
  press("group-threads")
  wait("группировка") { row("Письмо 100") != nil }
  selectFolder(100)
  selectFolder(0)
  set("folder-search","pair@example.test")
  wait("поиск") { text("1–2 из 2") }
  selectFolder(2, filtered: true)
  press("popup-Переместить в папку")
  wait("папки в меню переноса") { control("choice-Корзина") != nil && control("choice-Черновики") != nil }
  press("choice-Корзина")
  wait("из входящих можно создать правило") { control("move-with-rule") != nil }
  keyPress()
  guard control("move-with-rule") != nil else { fail("Enter создал правило удаления") }
  press("cancel-move")
  set("folder-search","")
  press("folder-Спам")
  wait("одно письмо в спаме") { row("Служебное письмо") != nil }
  selectFolder(1)
  press("action-В корзину")
  wait("подтверждение переноса из спама") { control("confirm-move") != nil }
  Thread.sleep(forTimeInterval: 0.4)
  guard control("move-with-rule") == nil else { fail("Предложено правило для спама") }
  keyPress()
  guard control("confirm-move") != nil else { fail("Enter переместил письмо в корзину") }
  keyPress(command: true)
  // The unconfigured test profile opens folder settings when a server move is queued.
  wait("подтверждение переноса с ⌘ Enter") { control("confirm-move") == nil && control("cancel-profile") != nil }
  press("cancel-profile")
  wait("список профилей") { control("add-profile") != nil }
  press("done-settings")
  wait("выход из настроек") { control("done-settings") == nil }
  press("folder-Черновики")
  wait("список черновиков") { find { string($0,kAXIdentifierAttribute).hasPrefix("draft-") } != nil }
  selectFolder(3)
  print("PASS page and folder selection, partial selection, grouping, filtered results, mixed drafts, move menu and both trash confirmations")
  exit(0)
}
if CommandLine.arguments.contains("--check-rows") {
  let key = String(string(first,kAXIdentifierAttribute).dropFirst("letter-".count))
  let r = rect(first), start = CGPoint(x:r.midX, y:r.midY)
  guard let folder = control("folder-Отправленные"), let check = control("select-"+key) else { fail("Цель перетаскивания") }
  let f = rect(folder), end = CGPoint(x:f.midX, y:f.midY)
  let c = rect(check), checkbox = CGPoint(x:c.midX, y:c.midY)
  mouse(.mouseMoved,checkbox); mouse(.leftMouseDown,checkbox); mouse(.leftMouseUp,checkbox)
  wait("выбор строки мышью") { text("Выбрано: 1") }
  mouse(.mouseMoved,end); mouse(.mouseMoved,start)
  wait("кнопка меток при наведении") { control("tag-"+key) != nil }
  mouse(.leftMouseDown,start); Thread.sleep(forTimeInterval:0.2)
  for step in 1...24 {
    let fraction = CGFloat(step)/24
    mouse(.leftMouseDragged,CGPoint(x:start.x+(end.x-start.x)*fraction, y:start.y+(end.y-start.y)*fraction))
    Thread.sleep(forTimeInterval:0.025)
  }
  Thread.sleep(forTimeInterval:0.25); mouse(.leftMouseUp,end)
  wait("перенос строки в папку") { control("confirm-move") != nil }
  if let close = find({ string($0,kAXRoleAttribute) == "AXButton" &&
      [string($0,kAXTitleAttribute),string($0,kAXDescriptionAttribute)].contains("Отмена") }) {
    AXUIElementPerformAction(close,kAXPressAction as CFString)
  }
  print("PASS mouse selects row, hover shows tag, drag opens move confirmation")
  exit(0)
}
let r = rect(first), point = CGPoint(x:r.midX,y:r.midY)
guard let area = find({ string($0,kAXRoleAttribute) == "AXScrollArea" && rect($0).contains(point) }),
      let scroller = attr(area,kAXVerticalScrollBarAttribute) else { fail("Полоса списка") }
let scrollbar = scroller as! AXUIElement
guard AXUIElementSetAttributeValue(scrollbar,kAXValueAttribute as CFString,1 as CFNumber) == .success else { fail("Прокрутка списка") }
wait("продолжение списка") { text("1–50 из 100") }
guard AXUIElementSetAttributeValue(scrollbar,kAXValueAttribute as CFString,0.93 as CFNumber) == .success else { fail("Подход к концу второй партии") }
wait("догрузка до достижения нижней границы") { text("1–75 из 100") }
guard AXUIElementSetAttributeValue(scrollbar,kAXValueAttribute as CFString,0.97 as CFNumber) == .success else { fail("Подход к концу третьей партии") }
wait("четвёртая партия") { text("1–100 из 100") }
print("PASS scrolling across three boundaries appends all four batches, including prefetch before the end")
do {
  composeNew()
  wait("открытие редактора") { control("compose-submit") != nil }
  RunLoop.current.run(until: Date().addingTimeInterval(0.7))
  set("compose-subject","preserve draft")
  wait("сохранение темы") { control("compose-subject").map { string($0,kAXValueAttribute) == "preserve draft" } == true }
  set("folder-search","pair@example.test")
  wait("поиск и открытый черновик") { text("1–2 из 2") && control("compose-subject").map { string($0,kAXValueAttribute) == "preserve draft" } == true }
  press("compose-save")
}
wait("результат поиска") { row("Письмо 100") != nil }
let id = string(row("Письмо 100")!,kAXIdentifierAttribute)
press(id)
let suffix = String(id.dropFirst("letter-".count))
wait("открыто письмо") { control("reply-"+suffix) != nil }
press("reply-"+suffix)
set("folder-search","no-matches")
wait("поиск с открытым ответом") { text("Ничего не найдено") && control("compose-submit") != nil }
press("compose-save")
wait("другое письмо контакта") { find { string($0,kAXIdentifierAttribute).hasPrefix("related-") } != nil }
let related = string(find { string($0,kAXIdentifierAttribute).hasPrefix("related-") }!,kAXIdentifierAttribute)
press(related)
let target = String(related.dropFirst("related-".count))
wait("старая строка контакта и правильная страница") { text("76–100 из 100") && control("letter-"+target) != nil && control("reply-"+target) != nil }
guard let window = (attr(root,kAXWindowsAttribute) as? [AXUIElement])?.first,
      let divider = control("list-divider"), let targetRow = control("letter-"+target) else { fail("Компоновка") }
let bounds = rect(window), handle = rect(divider), targetFrame = rect(targetRow)
guard bounds.contains(CGPoint(x:targetFrame.midX,y:targetFrame.midY)) else { fail("Выбранное письмо вне экрана") }
let start = CGPoint(x:handle.midX,y:handle.midY), end = CGPoint(x:start.x+65,y:start.y)
guard let reader = find({ string($0,kAXRoleAttribute) == "AXScrollArea" && rect($0).minX >= handle.maxX - 1 }) else { fail("Область чтения") }
guard abs(rect(reader).maxX-bounds.maxX) < 3 else { fail("Полоса прокрутки отступает от края") }
mouse(.mouseMoved,start); Thread.sleep(forTimeInterval:0.1)
mouse(.leftMouseDown,start); Thread.sleep(forTimeInterval:0.1)
mouse(.leftMouseDragged,end); Thread.sleep(forTimeInterval:0.1)
mouse(.leftMouseUp,end)
wait("ширина списка меняется") { control("list-divider").map { rect($0).midX > start.x+35 } == true }
let dragged = rect(control("list-divider")!).midX
var larger = CGSize(width: bounds.width + 140, height: bounds.height)
guard let newSize = AXValueCreate(.cgSize, &larger),
      AXUIElementSetAttributeValue(window,kAXSizeAttribute as CFString,newSize) == .success else { fail("Размер окна") }
wait("пропорция панелей после изменения окна") { control("list-divider").map { rect($0).midX > dragged + 25 } == true }
print("PASS compose and reply survive search, contact opens page 4 and scrolls to row, divider and window resize")
