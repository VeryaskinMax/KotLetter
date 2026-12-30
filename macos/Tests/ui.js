// Run with osascript -l JavaScript after opening the isolated UI test bundle.
const events = Application("System Events");
const proc = events.processes.byName("KotLetterUITests");
proc.frontmost = true;
function elements() {
    return proc.windows.byName("KotLetter UI Test").entireContents();
}
function attr(element, key) {
    try { return element.attributes.byName(key).value(); } catch (_) { return ""; }
}
function findID(id) { return elements().find(e => attr(e, "AXIdentifier") === id); }
function textWith(text) {
    return elements().find(e => e.role() === "AXStaticText" && String(e.value()).includes(text));
}
function waitFor(check, name) {
    const until = Date.now() + 18000;
    do { try { let value = check(); if (value) return value; } catch (_) {} delay(0.10); } while (Date.now() < until);
    throw new Error("Не выполнена проверка: " + name);
}
function click(id) {
    waitFor(() => findID(id), id).actions.byName("AXPress").perform();
    if (id === "compose-new") click("choice-regular");
}
function typeField(id,text) {
    proc.frontmost=true;
    const field=waitFor(()=>findID(id),id);
    field.attributes.byName("AXFocused").value=true;
    waitFor(()=>attr(findID(id),"AXFocused"),"фокус поля");
    events.keystroke("a",{using:"command down"});
    if (text) events.keystroke(text); else events.keyCode(51);
}
function assertText(text) { waitFor(() => textWith(text), text); }
// System Events resolves a reference again on each read. SwiftUI can replace a
// progress label between those reads. Fetch its identifier and value together.
ObjC.import("ApplicationServices");
ObjC.import("AppKit");
const testHost = $.NSRunningApplication.runningApplicationsWithBundleIdentifier("ru.kotletter.ui-tests").firstObject;
const testAX = $.AXUIElementCreateApplication(testHost.processIdentifier);
function liveValues(prefix) {
    const windows = Ref(), values = {};
    if ($.AXUIElementCopyAttributeValue(testAX, $("AXWindows"), windows) !== 0) throw new Error("AXWindows");
    const queue = [ObjC.castRefToObject(windows[0]).objectAtIndex(0)];
    const keys = $(["AXIdentifier", "AXValue", "AXChildren"]);
    for (let i = 0; i < queue.length; i++) {
        const result = Ref();
        if ($.AXUIElementCopyMultipleAttributeValues(queue[i], keys, 0, result) !== 0) continue;
        const attrs = ObjC.castRefToObject(result[0]);
        const id = attrs.objectAtIndex(0), value = attrs.objectAtIndex(1), children = attrs.objectAtIndex(2);
        if ($.CFGetTypeID(id) === $.CFStringGetTypeID() && ObjC.unwrap(id).startsWith(prefix)) {
            values[ObjC.unwrap(id)] = $.CFGetTypeID(value) === $.CFStringGetTypeID() ? ObjC.unwrap(value) : "";
        }
        if ($.CFGetTypeID(children) === $.CFArrayGetTypeID()) {
            for (let j = 0; j < children.count; j++) queue.push(children.objectAtIndex(j));
        }
    }
    return values;
}
function syncStatuses() {
    return Object.values(liveValues("sync-status-"));
}
ObjC.import("CoreGraphics");
function mouse(type, x, y) {
    const event = $.CGEventCreateMouseEvent(null, type, $.CGPointMake(x,y), 0);
    if (!proc.frontmost() && type === 5) { proc.frontmost = true; waitFor(() => proc.frontmost(), "фокус тестового окна"); }
    if (!proc.frontmost()) throw new Error("Тестовое окно потеряло фокус");
    $.CGEventPost(0, event);
}
function center(id) {
    const item = waitFor(() => findID(id), id);
    const [x,y] = item.position(), [w,h] = item.size();
    return [x+w/2, y+h/2];
}
function inspectReader() {
    waitFor(() => findID("test-dock-icon"), "изображение в активной плитке Dock");
    console.log("PASS running app supplies its icon to the Dock tile");
    const moveAll = "Переместить все письма в корзину";
    for (const [folder, action, canMove] of [
        ["Корзина", "Очистить корзину", false], ["Черновики", "Переименовать", false],
        ["Спам", moveAll, true], ["Отправленные", moveAll, true],
        ["Входящие", "Прочитать все письма в папке", true]
    ]) {
        const [x,y] = center("folder-"+folder);
        const point = $.CGPointMake(x,y);
        mouse(5,x,y);
        for (const type of [3,4]) {
            if (!proc.frontmost()) throw new Error("Тестовое окно потеряло фокус");
            $.CGEventPost(0,$.CGEventCreateMouseEvent(null,type,point,1));
        }
        waitFor(() => findID("sidebar-command-"+action), "Меню папки "+folder);
        if (!!findID("sidebar-command-"+moveAll) !== canMove) throw new Error("Перенос писем из папки "+folder);
        events.keyCode(53);
        waitFor(() => !findID("sidebar-command-"+action), "Закрытие меню "+folder);
    }
    console.log("PASS folder move commands in Inbox, Sent and Spam only among system folders");
    // threadFixture inserts three messages in Inbox. The reply is in Sent.
    assertText("1–3 из 3");
    const letter = waitFor(() => elements().find(e => /^letter--?\d+$/.test(attr(e,"AXIdentifier"))), "тестовое письмо");
    const id = attr(letter,"AXIdentifier"), suffix = id.slice("letter-".length);
    const pt = center(id), outside = center("folder-Отправленные");
    mouse(5,...outside); mouse(5,...pt);
    waitFor(() => {
        if (liveValues("test-pointer")["test-pointer"] === "Курсор-рука") return true;
        // After the last context menu closes AppKit can coalesce the first
        // move. Repeat the same hover, as for the Reply and Forward buttons.
        mouse(5,...outside); delay(0.10); mouse(5,...center(id));
        return false;
    }, "курсор на середине строки");
    console.log("PASS pointing hand over the message row");
    click("important-"+suffix);
    waitFor(() => attr(findID("important-"+suffix),"AXValue")==="Да", "отметка Важное");
    click("important-only"); assertText("1–1 из 1");
    waitFor(() => findID(id), "осталось отмеченное письмо");
    click("important-only"); assertText("1–3 из 3");
    mouse(5,...outside); mouse(5,...center(id));
    click("tag-"+suffix);
    assertText("Метки письма"); click("cancel-labels");
    click(id);
    for (const control of ["reply-", "forward-"]) {
        mouse(5,...outside); mouse(5,...center(control+suffix));
        waitFor(() => {
            if (liveValues("test-pointer")["test-pointer"]==="Курсор-рука") return true;
            mouse(5,...outside); mouse(5,...center(control+suffix));
            return false;
        }, "курсор на " + control);
    }
    console.log("PASS pointing hand over Reply and Forward");
    click("reply-"+suffix);
    function hasSignature() { return elements().some(e=>["AXTextArea","AXStaticText"].includes(e.role()) && String(e.value()).includes("Подпись профиля")); }
    function typeBeforeSignature() {
        events.keyCode(18);
        waitFor(() => elements().some(e => e.role()==="AXTextArea" && /^1\s*Подпись профиля/.test(String(e.value()))),
            "ввод с клавиатуры перед подписью без клика по тексту");
    }
    waitFor(hasSignature,"подпись в ответе");
    typeBeforeSignature();
    click("compose-save");
    click("forward-"+suffix);
    click("forward-back");
    waitFor(() => findID("forward-"+suffix) && !findID("compose-submit"), "возврат к исходной карточке");
    console.log("PASS important-only filter, signature in reply, labels and return from forward");
    click("compose-new"); waitFor(hasSignature,"подпись в новом письме");
    typeBeforeSignature();
    click("compose-save");
    waitFor(() => String(findID("test-unread-badge").value())==="1","один непрочитанный в Dock");
    const unread = waitFor(() => elements().find(e => String(attr(e,"AXIdentifier")).startsWith("letter-") && attr(e,"AXValue")==="Непрочитано"),"непрочитанное письмо");
    unread.actions.byName("AXPress").perform();
    waitFor(() => String(findID("test-unread-badge").value())==="0","снятие счётчика Dock");
    console.log("PASS signature in new message and Dock badge cleared after opening unread mail");
}
function axValue(el, key) {
    const v = Ref();
    if ($.AXUIElementCopyAttributeValue(el, $(key), v) !== 0) return null;
    return ObjC.castRefToObject(v[0]);
}
function dockIcon(url) {
    const dock = $.NSRunningApplication.runningApplicationsWithBundleIdentifier("com.apple.dock").firstObject;
    const root = $.AXUIElementCreateApplication(dock.processIdentifier);
    const lists = axValue(root, "AXChildren");
    for (let i = 0; lists && i < lists.count; i++) {
        const items = axValue(lists.objectAtIndex(i), "AXChildren");
        for (let j = 0; items && j < items.count; j++) {
            const item = items.objectAtIndex(j);
            const u = axValue(item, "AXURL");
            if (u && $.CFGetTypeID(u) === $.CFURLGetTypeID() && ObjC.unwrap(u.path) === ObjC.unwrap(url.path)) return item;
        }
    }
    return null;
}
function inspectDock() {
    const pid = testHost.processIdentifier;
    function instances() {
        return $.NSRunningApplication.runningApplicationsWithBundleIdentifier("ru.kotletter.ui-tests");
    }
    function sameProcess() {
        const apps = instances();
        if (Number(apps.count) !== 1 || apps.firstObject.processIdentifier !== pid)
            throw new Error("Процесс завершился или был запущен повторно");
    }
    function windows() { return axValue(testAX, "AXWindows"); }
    function press(element) {
        if (!element || $.AXUIElementPerformAction(element, $("AXPress")) !== 0) throw new Error("AXPress");
    }
    waitFor(() => findID("settings"), "главное окно");
    for (let i = 0; i < 2; i++) {
        press(axValue(windows().firstObject, "AXCloseButton"));
        waitFor(() => Number(windows().count) === 0, "окно закрылось");
        const icon = waitFor(() => dockIcon(testHost.bundleURL), "значок тестового приложения в Dock");
        sameProcess();
        press(icon);
        waitFor(() => Number(windows().count) === 1 && findID("settings"), "возврат одного окна из Dock");
        sameProcess();
    }
    console.log("PASS two red-button closes and Dock reopens in the same process");
    if (!proc.frontmost()) throw new Error("Тестовое окно потеряло фокус");
    events.keyCode(12, {using: "command down"});
    waitFor(() => Number(instances().count) === 0, "выход через Command-Q");
    console.log("PASS Command-Q quits the test application");
}
function run(argv) {
    if (argv.includes("dock")) { inspectDock(); return; }
    if (argv.includes("language")) {
        click("settings");
        for (const [code, language, prompt, saved, inbox] of [
            ["en", "English", "Language", "Settings saved.", "Inbox"],
            ["ru", "Русский", "Язык", "Настройки сохранены.", "Входящие"]
        ]) {
            click("app-language");
            click("choice-" + code);
            click("save-general");
            assertText(saved);
            assertText(prompt);
            if (findID("settings-tab-4")) throw new Error("Unexpected update settings");
            click("done-settings");
            assertText(inbox);
            click("settings");
            waitFor(() => String(findID("app-language").value()) === language, language);
        }
        click("done-settings");
        console.log("PASS English and Russian, live switching, reopening settings, no updates tab");
        return;
    }
    if (argv.includes("move-menu")) {
        const checkbox = waitFor(() => elements().find(e => /^select--?\d+$/.test(attr(e, "AXIdentifier"))), "письмо для выбора");
        checkbox.actions.byName("AXPress").perform();
        click("popup-Переместить в папку");
        waitFor(() => findID("choice-Корзина"), "папки назначения");
        const choices = elements().map(e => attr(e, "AXIdentifier")).filter(id => String(id).startsWith("choice-"));
        if (!choices.includes("choice-Работа") || choices[choices.length - 1] !== "choice-Корзина") {
            throw new Error("Корзина должна идти после пользовательских папок: " + choices.join(", "));
        }
        console.log("PASS move menu: " + choices.join(", "));
        return;
    }
    if (argv.includes("retention")) { inspectRetention(); return; }
    if (argv.includes("mapping")) { inspectMapping(); return; }
    if (argv.includes("profiles")) { inspectProfiles(); return; }
    if (argv.includes("pause")) { inspectPause(); return; }
    if (argv.includes("connection")) { inspectConnection(); return; }
    if (argv.includes("reader")) {inspectReader();return;}
click("settings");
const intervalID = "popup-Интервал проверки";
const interval = waitFor(() => findID(intervalID), "меню интервала");
if (String(interval.value()) !== "10 сек.") throw new Error("Неверный интервал по умолчанию");
click(intervalID);
const presets = ["10 сек.", "30 сек.", "1 мин.", "3 мин.", "5 мин.", "10 мин.", "15 мин.", "30 мин.", "1 ч."];
const choices = waitFor(() => {
    const keys = elements().map(e => attr(e, "AXIdentifier")).filter(id => String(id).startsWith("choice-"));
    return keys.length ? keys : null;
}, "варианты интервала");
if (choices.join("|") !== presets.map(s => "choice-" + s).join("|")) throw new Error("Неверные варианты интервала");
click("choice-30 сек."); click("save-general"); assertText("Настройки сохранены");
click("done-settings"); click("settings");
if (String(findID(intervalID).value()) !== "30 сек.") throw new Error("Интервал не сохранён");
click("done-settings");
console.log("PASS interval: nine presets, default ten seconds, 30 seconds saved and reopened");
if (argv.includes("interval")) return;
click("sync");
waitFor(() => findID("folder-mapping"), "Редактор папок"); assertText("Контейнер");
const all = findID("all-folders");
if (Number(all.value()) !== 1) throw new Error("Выбраны не все доступные папки");
click("all-folders");
if (Number(findID("all-folders").value()) !== 0) throw new Error("Общее снятие выбора");
click("all-folders"); click("confirm-folders");
console.log("PASS folder wizard: containers, default and bulk selection, confirm");
waitFor(() => syncStatuses().some(s => s.includes("По выбранным папкам")), "По выбранным папкам");
assertText("1–5 из 5");
waitFor(() => syncStatuses().length === 0, "первичная загрузка завершена, статус скрыт");
console.log("PASS first import progress disappears on completion");
click("sync");
waitFor(() => syncStatuses().some(s => /^Проверено в .+\nВсе письма загружены$/.test(s)), "две строки итогового статуса");
const row = waitFor(() => elements().find(e => e.role() === "AXButton" && String(attr(e,"AXIdentifier")).startsWith("letter-")), "строка письма");
const id = attr(row,"AXIdentifier");
if (attr(row,"AXValue") !== "Непрочитано") throw new Error("Missing unread status");
row.actions.byName("AXPress").perform();
function assertBody() {
    waitFor(() => elements().some(e => ["AXTextArea","AXStaticText"].includes(e.role()) && /^Body [0-9]+$/.test(String(e.value()))), "текст открытого письма");
}
assertBody();
waitFor(() => attr(findID(id),"AXValue") === "Прочитано", "отметка прочтения после клика");
console.log("PASS manual refresh and local reader");
click("close-reader");
click("select-" + id.slice("letter-".length));
assertText("Выбрано: 1");
if (findID("close-reader")) throw new Error("Выделение открыло письмо");
click("select-page"); assertText("Выбрано: 5");
click("action-Непрочитано"); waitFor(() => attr(findID(id),"AXValue") === "Непрочитано", "пакетная отметка");
click("action-Прочитано"); waitFor(() => attr(findID(id),"AXValue") === "Прочитано", "пакетное прочтение");
click("select-page"); if (findID("action-Непрочитано")) throw new Error("Выделение страницы не снято");
console.log("PASS independent row selection, page selection, batch read and unread");
click("folder-Черновики");
click("select-page"); assertText("Выбрано: 2");
click("select-draft-new"); assertText("Выбрано: 1");
if (attr(findID("select-page"),"AXValue") !== "Частично") throw new Error("Смешанное состояние черновиков");
click("select-page"); click("select-page");
if (attr(findID("select-draft-removable"),"AXValue") !== "Снято") throw new Error("Выбор черновиков не снят");
console.log("PASS local drafts participate in page selection and partial selection");
click("select-draft-removable");
click("action-Удалить черновики");
click("action-button-1");
waitFor(() => !findID("draft-removable") && findID("draft-new"),"удалён только выбранный черновик");
click("draft-new");
waitFor(() => findID("compose-subject").value()==="Тест исходящего черновика","старый черновик открыт");
click("compose-new"); click("compose-submit");
assertText("Укажите хотя бы одного получателя"); assertText("Укажите тему письма"); assertText("Введите текст, вставьте изображение");
typeField("compose-subject","independent");
click("compose-new");
waitFor(() => findID("compose-subject").value()==="", "следующее новое письмо пустое");
click("compose-save"); click("folder-Черновики"); click("draft-new");
waitFor(() => findID("compose-subject").value()==="Тест исходящего черновика", "старый черновик сохранён");
console.log("PASS new message starts empty with a legacy draft, second new message is independent");
const ccInput = waitFor(()=>findID("compose-cc"),"Копия");
typeField("compose-cc","invalid");
click("compose-submit");
assertText("Введите полный адрес");
const badChip = elements().find(e => e.role()==="AXButton" && (e.name()==="Убрать invalid" || attr(e,"AXDescription")==="Убрать invalid"));
if (badChip) badChip.actions.byName("AXPress").perform(); else typeField("compose-cc","");
click("compose-save"); click("folder-Входящие");
console.log("PASS draft details, confirmed deletion and invalid Cc");
click("select-" + id.slice("letter-".length));
proc.frontmost = true;
const start = center(id), target = center("folder-Filed");
const tagID = "tag-" + id.slice("letter-".length);
mouse(5,...target);
waitFor(() => !findID(tagID), "значок метки скрыт вне строки");
mouse(5,...start);
waitFor(() => {
    if (findID(tagID)) return true;
    mouse(5,...target); mouse(5,...center(id));
    return false;
}, "значок метки появился при наведении");
click(tagID);
assertText("Метки письма"); assertText("Доступные метки");
click("cancel-labels");
mouse(5,...target);
waitFor(() => !findID(tagID), "значок метки скрылся после ухода мыши");
console.log("PASS tag action appears on hover, opens the label editor and hides on exit");
mouse(5,...start); mouse(1,...start); delay(0.20);
for (let i=1;i<=24;i++) {
    mouse(6,start[0]+(target[0]-start[0])*i/24,start[1]+(target[1]-start[1])*i/24);
    delay(0.025);
}
delay(0.25); mouse(2,...target);
assertText("Переместить в папку «Filed»?");
console.log("PASS mouse drag from selected mail to folder opens move confirmation");
click("confirm-move");
assertText("1–4 из 4");
click("folder-Filed"); assertText("1–2 из 2");
console.log("PASS confirmed move updated source and destination on test IMAP");

const folderStart = center("folder-Filed"), inbox = center("folder-Входящие");
mouse(5,...folderStart); mouse(1,...folderStart); delay(0.20);
for (let i=1;i<=24;i++) {
    mouse(6,folderStart[0]+(inbox[0]-folderStart[0])*i/24,folderStart[1]+(inbox[1]-folderStart[1])*i/24);
    delay(0.025);
}
mouse(2,...inbox);
waitFor(() => {
    const rowY = center("folder-Filed")[1];
    return center("folder-Входящие")[1] < rowY && rowY < center("folder-Отправленные")[1];
}, "дочерняя папка расположена после Входящих и до следующей системной папки");
console.log("PASS folder drag into Inbox updates hierarchy");
click("folder-Черновики"); click("draft-new");
click("compose-submit"); click("confirm-send");
waitFor(()=>!findID("compose-submit"), "закрытие редактора после отправки");
click("folder-Отправленные"); assertText("1–1 из 1");
click("folder-Черновики");
if(findID("draft-new")) throw new Error("Черновик восстановился после отправки");
console.log("PASS local Sent copy and removal of submitted draft");

click("compose-new"); click("compose-submit");
assertText("Укажите хотя бы одного получателя"); assertText("Укажите тему письма"); assertText("Введите текст, вставьте изображение");
typeField("compose-to","invalid");
click("compose-submit"); assertText("Введите полный адрес");
const fileStart=center("test-drag-file");
const editor=waitFor(()=>elements().find(e=>e.role()==="AXTextArea" && attr(e,"AXDescription")==="Текст письма"),"поле редактора");
const pos=editor.position(), dim=editor.size(), fileEnd=[pos[0]+dim[0]/2,pos[1]+Math.min(20,dim[1]/2)];
mouse(5,...fileStart); mouse(1,...fileStart); delay(.20);
for(let i=1;i<=24;i++){mouse(6,fileStart[0]+(fileEnd[0]-fileStart[0])*i/24,fileStart[1]+(fileEnd[1]-fileStart[1])*i/24);delay(.025)}
mouse(2,...fileEnd);
waitFor(() => findID("compose-preview-пример.txt") && findID("compose-remove-пример.txt"), "вложение пример.txt");
console.log("PASS empty fields, invalid To, dragging a file into the editor");

}

function inspectProfiles() {
    if (findID("cancel-profile")) click("cancel-profile");
    if (findID("done-settings")) click("done-settings");
    click("settings");
    click("settings-tab-0");
    const toggle = "mirror-folders";
    if (findID(toggle)) throw new Error("Серверные операции остались в общих настройках");
    click("settings-tab-1"); click("add-profile");
    if (Number(findID(toggle).value()) !== 0) throw new Error("Серверные операции включены для нового профиля");
    const address = waitFor(() => findID("profile-address"), "Адрес почты");
    address.attributes.byName("AXFocused").value = true;
    address.value = "anna@yandex.ru";
    events.keyCode(48);
    waitFor(() => attr(findID("popup-Почтовый сервис"), "AXValue").includes("Яндекс"), "Яндекс определён по адресу");
    if (!findID("profile-name")) throw new Error("Название профиля отсутствует");
    click("popup-Почтовый сервис");
    click("choice-custom");
    assertManualProvider();
    inspectTestFolder();
}
function assertManualProvider() {
    waitFor(() => attr(findID("popup-Почтовый сервис"), "AXValue") === "Свой IMAP/SMTP", "свой сервер");
}
function inspectTestFolder() {
    click("cancel-profile"); click("done-settings");
    console.log("PASS address detection, optional name and manual servers");
    const [x,y] = center("folder-Проекты");
    mouse(5,x,y);
    for (const type of [3,4]) {
        if (!proc.frontmost()) throw new Error("Тестовое окно потеряло фокус");
        $.CGEventPost(0,$.CGEventCreateMouseEvent(null,type,$.CGPointMake(x,y),1));
    }
    click("sidebar-command-Удалить"); assertText("Удалить папку «Проекты»?");
    assertText("Дизайн"); assertText("только в KotLetter");
    click("popup-Куда переместить письма из папки и её подпапок?");
    click("choice-Работа"); click("confirm-folder-removal");
    waitFor(() => findID("folder-Работа") && !findID("folder-Проекты"), "удалено только поддерево");
    console.log("PASS local subtree warning, custom destination menu and deletion");
}

function inspectConnection() {
    click("sync");
    waitFor(() => {
        const states = syncStatuses();
        return states.length === 2 && states.some(s => s.includes("соединение")) && states.some(s => s.includes("Проверено в"));
    }, "независимые результаты двух профилей");
    console.log("PASS independent sync after a profile failure");
    click("settings"); click("settings-tab-1"); click("add-profile");
    const address = waitFor(() => findID("profile-address"), "адрес");
    address.attributes.byName("AXFocused").value = true;
    address.value = "anna@yandex.ru"; events.keyCode(48);
    waitFor(() => attr(findID("popup-Почтовый сервис"), "AXValue").includes("Яндекс"), "Яндекс");
    inspectDisclosureAndCheck();
}
function inspectDisclosureAndCheck() {
    for (const id of ["server-details", "signature-details"]) {
        const [x,y] = center(id); mouse(5,x,y); mouse(1,x,y); mouse(2,x,y);
        waitFor(() => attr(findID(id),"AXValue")==="Развёрнуто", "клик в середине строки "+id);
        click(id);
    }
    function checkPassword(input) {
        const field = findID("profile-app-password");
        field.attributes.byName("AXFocused").value = true;
        field.value = input; events.keyCode(48);
        click("profile-check");
    }
    checkPassword("invalid"); assertText("Проверка подключения не пройдена");
    checkPassword("fixture"); assertText("Подключение подтверждено");
    waitFor(() => attr(findID("folder-mapping"),"AXValue")==="Развёрнуто" && findID("map-select-INBOX"),"дерево до сохранения");
    click("all-folders"); click("map-select-INBOX");
    if (Number(findID("all-folders").value()) !== 0 || Number(findID("map-select-INBOX").value()) !== 1) throw new Error("Выбраны лишние папки");
    console.log("PASS inline folder selection before saving new profile");
    console.log("PASS both disclosure rows and fixed connection result after failure and success");
    click("confirm-folders"); waitFor(() => !findID("cancel-profile"), "сохранение нового профиля"); click("done-settings");
    assertText("1–5 из 5");
    if (findID("folder-Filed")) throw new Error("Снятая папка появилась в дереве");
    console.log("PASS first import includes only the selected inbox after saving new profile");
}

function inspectPause() {
    const id = "00000000-0000-0000-0000-000000000001";
    const second = "00000000-0000-0000-0000-000000000002";
    const [x,y] = center("sidebar-divider");
    mouse(5,x,y); delay(0.15); mouse(1,x,y); delay(0.15);
    for (let dx=5; dx<=55; dx+=5) { mouse(6,x+dx,y); delay(0.05); }
    mouse(2,x+55,y);
    waitFor(() => center("sidebar-divider")[0] > x+40, "ширина панели изменилась");
    click("sync");
    // The manual result is visible for three seconds. Check it while the first
    // profile is still busy, before interacting with its pause controls.
    waitFor(() => {
        const states = liveValues("sync-status-");
        return String(states["sync-status-"+second]).includes("Проверено в") &&
            String(states["sync-status-"+id]).includes("4 из 20");
    }, "второй профиль завершил проверку, пока первый загружает 4 из 20");
    click("settings"); click("settings-tab-1");
    waitFor(() => findID("settings-activity-"+id) && !findID("settings-activity-"+second) &&
        findID("settings-folders-"+id).enabled(), "активность только первого профиля и доступ к папкам");
    click("settings-folders-"+id);
    waitFor(() => findID("profile-name").enabled() && findID("profile-check").enabled() &&
        !findID("confirm-folders").enabled(), "редактор и проверка доступны, сохранение отключено");
    click("cancel-profile"); click("done-settings");
    click("pause-sync-"+id);
    waitFor(() => findID("resume-sync-"+id).enabled() && !findID("sync-status-"+id),"процесс остановлен");
    click("settings"); click("settings-tab-1");
    waitFor(() => !findID("settings-activity-"+id) && findID("settings-folders-"+id).enabled(),
        "индикатор исчез после завершения синхронизации");
    click("settings-folders-"+id);
    waitFor(() => findID("confirm-folders").enabled(),"сохранение снова доступно");
    click("cancel-profile"); click("done-settings");
    click("sync");
    if (findID("pause-sync-"+id)) throw new Error("Пауза сброшена общей синхронизацией");
    click("resume-sync-"+id);waitFor(() => String(attr(findID("pause-sync-"+id),"AXValue")).includes("4 из 20") && !findID("sync-status-"+id),"пауза снята");
    click("pause-sync-"+id);waitFor(() => findID("resume-sync-"+id).enabled(),"остановлено повторно");
    console.log("PASS sidebar resize, profile stop, settings access, isolated sync and explicit resume");
}

function inspectMapping() {
    const first = "00000000-0000-0000-0000-000000000001";
    const second = "00000000-0000-0000-0000-000000000002";
    assertText("1–7 из 7"); assertText("1 / 1");
    click("profile-"+second); assertText("1–25 из 26"); assertText("1 / 2");
    click("action-Следующая страница"); assertText("26–26 из 26");
    click("setup-folders-"+second);
    waitFor(() => findID("map-select-Filed"), "сохранённые сопоставления");
    click("map-select-Filed");
    const target = findID("map-local-Filed");
    target.attributes.byName("AXFocused").value = true;
    target.value = "События"; events.keyCode(48);
    click("mirror-folders");
    click("confirm-folders");
    waitFor(() => findID("folder-События") && findID("resume-sync-"+second), "применён выбор, пауза сохранена");
    click("setup-folders-"+second);
    waitFor(() => String(findID("map-local-Filed").value())==="События" && Number(findID("mirror-folders").value())===1,"настройки второго профиля сохранены");
    click("cancel-profile"); click("done-settings");
    click("profile-"+first); assertText("1–7 из 7"); assertText("1 / 1");
    click("setup-folders-"+first);
    waitFor(() => Number(findID("map-select-Filed").value())===0 && Number(findID("mirror-folders").value())===0,"независимые настройки первого профиля");
    click("cancel-profile"); click("done-settings");
    console.log("PASS local page totals with large server backlog, profile switch, saved offline mapping and independent mirror flag");
}

function inspectRetention() {
    const first="00000000-0000-0000-0000-000000000001";
    const second="00000000-0000-0000-0000-000000000002";
    function decide(title) {
        const button=waitFor(()=>proc.windows[0].sheets[0].sheets[0].buttons().find(e=>e.description()===title || e.name()===title),title);
        button.actions.byName("AXPress").perform();
    }
    const value=(remote)=>Number(findID("map-select-"+remote).value());
    assertText("1–7 из 7");
    if (attr(findID("profile-"+first),"AXValue")!=="Свой IMAP/SMTP" ||
        !String(attr(findID("profile-"+second),"AXValue")).includes("Яндекс")) throw new Error("Сервисы профилей");
    click("setup-folders-"+first);
    click("map-select-INBOX"); decide("Отмена");
    waitFor(()=>value("INBOX")===1,"отмена снятия флажка");
    click("all-folders"); click("all-folders"); decide("Оставить на компьютере");
    waitFor(()=>value("INBOX")===0 && value("Filed")===0,"одно решение для группы");
    click("confirm-folders"); assertText("1–7 из 7");
    click("setup-folders-"+first); click("map-select-INBOX"); click("map-select-INBOX"); decide("Удалить локально");
    click("cancel-profile"); click("done-settings"); assertText("1–7 из 7");
    click("setup-folders-"+first); click("map-select-INBOX"); click("map-select-INBOX"); decide("Удалить локально");
    click("confirm-folders"); assertText("0–0 из 0");
    click("profile-"+second); assertText("1–25 из 26");
    console.log("PASS sidebar service identities, cancel prompt, bulk keep, discard cancelled before save, explicit local discard, second profile intact");
}
