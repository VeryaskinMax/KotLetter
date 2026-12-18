import AppKit
import SwiftUI
import WebKit

private struct TestPane: View {
  let html: String
  let attachments: [Attachment]
  let directory: URL
  let locations: Locations
  var viewport = 200.0
  @ViewState var height = 200.0
  var body: some View {
    ScrollView {
      VStack(alignment: .leading, spacing: 0) {
        HTMLMessage(
          html: html, attachments: attachments, directory: directory, fontSize: 14,
          viewportHeight: viewport, height: $height, locations: locations
        )
        .frame(height: min(viewport, height))
        Text("После письма").frame(height: 700)
      }
    }
  }
}
@main struct HTMLViewTest {
  @MainActor static func wheel(over view: NSView, window: NSWindow, lines: Int32) {
    let clip = view.superview!
    let inWindow = clip.convert(
      NSPoint(x: clip.visibleRect.midX, y: clip.visibleRect.midY), to: nil)
    let screen = window.convertPoint(toScreen: inWindow)
    let event = CGEvent(
      scrollWheelEvent2Source: nil, units: .line, wheelCount: 1, wheel1: lines, wheel2: 0, wheel3: 0
    )!
    event.location = CGPoint(x: screen.x, y: NSScreen.screens[0].frame.maxY - screen.y)
    event.setIntegerValueField(
      .mouseEventWindowUnderMousePointer, value: Int64(window.windowNumber))
    event.setIntegerValueField(
      .mouseEventWindowUnderMousePointerThatCanHandleThisEvent, value: Int64(window.windowNumber))
    event.postToPid(getpid())
  }
  @MainActor static func pump() {
    while let e = NSApp.nextEvent(
      matching: .scrollWheel, until: Date(), inMode: .default, dequeue: true)
    { NSApp.sendEvent(e) }
  }
  @MainActor static func query(_ web: WKWebView, _ script: String) async -> Double {
    await withCheckedContinuation { c in
      web.evaluateJavaScript(script, in: nil, in: .defaultClient) { r in
        c.resume(returning: (try? r.get() as? Double) ?? 0)
      }
    }
  }
  @MainActor static func checkRecipientsAndLinks() async throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let model = MailModel(paths: Locations(root: dir, attachments: dir.appendingPathComponent("files")))
    var p = Profile()
    p.address = "me@example.test"
    model.prefs.profiles = [p]
    model.selected = p.id
    func message(_ sender: String, _ to: [String], _ cc: [String]) throws -> Letter {
      let fields: [String:Any] = ["ID":1,"Sender":"Sender","Address":sender,"Subject":"Test","To":to.joined(separator:", "),
        "CC":cc.joined(separator:", "),"Body":"URL https://example.test/receipt", "MessageID":"<1@test>","Date":1,
        "Count":1,"Seen":true,"Recipients":to,"Copies":cc]
      return try JSONDecoder().decode(Letter.self, from: JSONSerialization.data(withJSONObject:fields))
    }
    let original = try message(p.address,[p.address],[])
    model.compose(original)
    guard model.draft.to == p.address else { throw Failure("Ответ себе без адресата") }
    model.draft.to = ""
    try model.persistDraft()
    model.compose(original)
    guard model.draft.to == p.address else { throw Failure("Старый черновик без адресата") }
    let group = try message("sender@example.test", [p.address,"a@example.test"],["b@example.test","a@example.test"])
    let peers = model.replyRecipients(group)
    guard peers.to == ["sender@example.test","a@example.test"], peers.cc == ["b@example.test"] else {
      throw Failure("Адресаты группового ответа")
    }
    let body = NSHostingView(rootView: MessageBody(message:original,files:dir,fontSize:14,viewportHeight:200))
    let window = NSWindow(contentRect:NSRect(x:0,y:0,width:440,height:200),styleMask:[.titled],backing:.buffered,defer:false)
    window.contentView=body
    window.orderBack(nil)
    func findText(_ view:NSView)->NSTextView? {
      if let text=view as? NSTextView { return text }
      return view.subviews.compactMap(findText).first
    }
    for _ in 0..<30 {
      try await Task.sleep(nanoseconds:50_000_000)
      if let view=findText(body), let storage=view.textStorage, storage.length>5,
         let url=storage.attribute(.link,at:5,effectiveRange:nil) as? URL,
         url.absoluteString=="https://example.test/receipt" {
        print("PASS clickable URL in plain text, reply to self, old draft and group reply recipients")
        return
      }
    }
    throw Failure("Ссылка в текстовом письме без атрибута link")
  }
  @MainActor static func checkReply() async throws {
    let quote = "Строка <A> & B\nВторая строка"
    var saved = Draft(body: "До цитаты")
    saved.appendQuote(quote)
    let handle = EditorHandle()
    func editor() -> NSHostingView<RichEditor> {
      NSHostingView(
        rootView: RichEditor(
          draft: Binding(get: { saved }, set: { saved = $0 }),
          handle: handle, accent: "Зелёный", font: 14))
    }
    let window = NSWindow(
      contentRect: NSRect(x: 0, y: 0, width: 500, height: 180), styleMask: [.titled],
      backing: .buffered, defer: false)
    func ready() async throws -> WKWebView {
      window.contentView = editor()
      window.orderBack(nil)
      for _ in 0..<90 {
        try await Task.sleep(nanoseconds: 100_000_000)
        if let web = handle.web, !web.isLoading,
          await query(
            web,
            "Number(document.querySelector('blockquote')?.innerText.includes('Строка <A> & B') && getComputedStyle(document.querySelector('blockquote')).borderLeftWidth === '3px')"
          ) == 1
        {
          return web
        }
      }
      throw Failure("Не отобразилась оформленная цитата")
    }
    let web = try await ready()
    let inserted = await query(
      web,
      "Number(!document.getSelection().anchorNode.parentElement.closest('blockquote') && document.execCommand('insertText', false, 'Мой ответ'))"
    )
    guard inserted == 1 else { throw Failure("Каретка оказалась внутри цитаты") }
    for _ in 0..<40 where !saved.body.contains("Мой ответ") {
      try await Task.sleep(nanoseconds: 50_000_000)
    }
    guard saved.html.contains("<blockquote"), saved.body.contains("> Строка <A> & B"),
      saved.body.contains("> Вторая строка"), saved.body.contains("До цитаты"),
      saved.body.contains("Мой ответ")
    else { throw Failure("Ответ потерял разметку или текстовую версию") }
    saved = try JSONDecoder().decode(Draft.self, from: JSONEncoder().encode(saved))
    let reopened = try await ready()
    guard
      await query(
        reopened,
        "Number(document.body.innerText.includes('Мой ответ') && !document.querySelector('blockquote').textContent.includes('Мой ответ'))"
      ) == 1
    else { throw Failure("Ответ не восстановился из черновика") }
    let board = NSPasteboard.withUniqueName()
    defer { board.releaseGlobally() }
    let png = Data(
      base64Encoded:
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aLk0AAAAASUVORK5CYII="
    )!
    let images = [NSPasteboardItem(), NSPasteboardItem()]
    images.forEach { $0.setData(png, forType: .png) }
    board.writeObjects(images)
    guard handle.pasteImages(from: board) else { throw Failure("PNG не вставлены") }
    for _ in 0..<60 where saved.html.components(separatedBy: "data:image/png;base64,").count != 3 {
      try await Task.sleep(nanoseconds: 50_000_000)
    }
    guard saved.html.components(separatedBy: "data:image/png;base64,").count == 3,
      await query(
        reopened, "Number(Array.from(document.images).filter(i=>i.naturalWidth===1).length)") == 2
    else { throw Failure("Встроенные изображения не сохранились") }
    let restored = try await ready()
    guard await query(restored, "Number(document.images.length)") == 2 else {
      throw Failure("Потеря изображений черновика")
    }
    print("PASS paste two PNG images, render inline and restore from draft")
    print(
      "PASS multiline quote, escaped text, caret after quote, plain and HTML versions, reopened draft"
    )
  }
  @MainActor static func checkSignatureLayout() async throws {
    let handle = EditorHandle()
    var draft = Draft()
    draft.appendSignature(MailSignature(text: "С уважением,\nАвтор", html: "С уважением,<br><b>Автор</b>"))
    let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 500, height: 190),
      styleMask: [.titled], backing: .buffered, defer: false)
    defer { window.orderOut(nil) }
    func openEditor() async throws -> WKWebView {
      window.contentView = NSHostingView(rootView: RichEditor(
        draft: Binding(get: { draft }, set: { draft = $0 }), handle: handle, accent: "Синий", font: 14))
      window.orderBack(nil)
      for _ in 0..<90 {
        try await Task.sleep(nanoseconds: 50_000_000)
        if let web = handle.web, !web.isLoading,
           await query(web,"Number(!!document.querySelector('.kotletter-signature') && !!getSelection().rangeCount)") == 1 {
          return web
        }
      }
      throw Failure("Не загрузилась подпись в редакторе")
    }
    func checkBottom(_ web: WKWebView, height: Int) async throws {
      for _ in 0..<40 {
        if await query(web, """
          Number(innerHeight === \(height) &&
            Math.abs(document.querySelector('.kotletter-signature').getBoundingClientRect().bottom - innerHeight + 10) < 1 &&
            document.body.firstElementChild.getBoundingClientRect().top < 12)
          """) == 1 { return }
        try await Task.sleep(nanoseconds: 50_000_000)
      }
      throw Failure("Положение подписи при высоте \(height)")
    }
    let web = try await openEditor()
    try await checkBottom(web, height: 190)
    guard await query(web, "Number(document.execCommand('insertText', false, 'Привет'))") == 1 else {
      throw Failure("Ввод перед подписью")
    }
    window.setContentSize(NSSize(width: 500, height: 540))
    try await checkBottom(web, height: 540)
    guard draft.body == "Привет\nС уважением,\nАвтор", !draft.html.contains("margin-top"),
          !draft.html.contains("100vh"), draft.html.contains("<b>Автор</b>") else {
      throw Failure("В редакторе изменилось содержимое письма или подписи")
    }
    let reopened = try await openEditor()
    try await checkBottom(reopened, height: 540)
    guard await query(reopened, """
      document.execCommand('insertText',false, 'Длинное письмо '.repeat(200));
      const signature = document.querySelector('.kotletter-signature');
      Number(signature.getBoundingClientRect().top >= signature.previousElementSibling.getBoundingClientRect().bottom &&
        document.documentElement.scrollHeight > innerHeight && document.querySelectorAll('.kotletter-signature').length === 1)
      """) == 1 else { throw Failure("Длинное письмо перекрывает подпись") }
    print("PASS signature follows editor height, unchanged plain/HTML content, restored draft and long message")
  }
  @MainActor static func checkSignaturePaste() async throws {
    let board = NSPasteboard.withUniqueName()
    defer { board.releaseGlobally() }
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 2, pixelsHigh: 3,
      bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
      colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    board.setData(bitmap.tiffRepresentation!, forType: .tiff)
    let handle = EditorHandle(pasteboard: board)
    var signature = Draft()
    let editor = RichEditor(draft: Binding(get: { signature }, set: { signature = $0 }),
      handle: handle, accent: "Зелёный", font: 14, accessibilityTitle: "Подпись для писем", focusOnOpen: false)
    let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 460, height: 130),
      styleMask: [.titled], backing: .buffered, defer: false)
    window.contentView = NSHostingView(rootView: editor)
    NSApp.activate(ignoringOtherApps: true)
    window.makeKeyAndOrderFront(nil)
    defer { window.orderOut(nil) }
    for _ in 0..<90 {
      if let web = handle.web, !web.isLoading,
        await query(web, "Number(document.body?.isContentEditable)") == 1 { break }
      try await Task.sleep(nanoseconds: 50_000_000)
    }
    guard let web = handle.web, window.makeFirstResponder(web) else { throw Failure("Фокус подписи") }
    _ = await query(web, "document.body.focus(); 1")
    let paste = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: .command,
      timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
      context: nil, characters: "м", charactersIgnoringModifiers: "м", isARepeat: false, keyCode: 9)!
    NSApp.sendEvent(paste)
    for _ in 0..<60 {
      if signature.html.contains("data:image/png;base64,") { break }
      try await Task.sleep(nanoseconds: 50_000_000)
    }
    guard signature.html.contains("data:image/png;base64,"),
      await query(web, "Number(document.images[0]?.naturalWidth === 2)") == 1
      else { throw Failure("Cmd+V не вставил картинку в подпись") }
    var draft = Draft()
    draft.appendSignature(MailSignature(text: signature.body, html: signature.html))
    guard draft.html.contains(signature.html) else { throw Failure("Изображение пропало из подписи письма") }
    print("PASS Cmd+V in signature editor with Russian layout, TIFF rendered and persisted inline")
  }
  @MainActor static func checkEditingTools() async throws {
    let handle = EditorHandle()
    var saved = Draft(body: "Текст")
    var opened: URL?
    let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 680, height: 240),
      styleMask: [.titled], backing: .buffered, defer: false)
    window.contentView = NSHostingView(rootView: RichEditor(
      draft: Binding(get: { saved }, set: { saved = $0 }), handle: handle,
      accent: "Зелёный", font: 14, openLink: { opened = $0 }))
    NSApp.activate(ignoringOtherApps: true)
    window.setContentSize(NSSize(width:680,height:240))
    window.center()
    window.makeKeyAndOrderFront(nil)
    defer { window.orderOut(nil) }
    for _ in 0..<100 {
      if let web = handle.web, !web.isLoading,
        await query(web, "Number(document.body?.innerText === 'Текст')") == 1 { break }
      try await Task.sleep(nanoseconds: 50_000_000)
    }
    guard let web = handle.web else { throw Failure("Окно редактора") }
    func expect(_ predicate: String, _ description: String) async throws {
      for _ in 0..<50 {
        if await query(web, "Number(" + predicate + ")") == 1 { return }
        try await Task.sleep(nanoseconds: 40_000_000)
      }
      throw Failure(description)
    }
    func key(_ code: UInt16, _ characters: String, _ flags: NSEvent.ModifierFlags = []) {
      let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: flags,
        timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
        context: nil, characters: characters, charactersIgnoringModifiers: characters,
        isARepeat: false, keyCode: code)!
      NSApp.sendEvent(event)
    }
    _ = await query(web, "document.body.focus(); getSelection().selectAllChildren(document.body); 1")
    for (code, ch, cmd) in [(11,"и","bold"),(34,"ш","italic"),(32,"г","underline"),(7,"ч","strikeThrough")] {
      key(UInt16(code), ch, cmd == "strikeThrough" ? [.command,.shift] : .command)
      try await expect("document.queryCommandState('" + cmd + "')","Сочетание для " + cmd)
    }
    handle.format("formatBlock","h2")
    try await expect("document.querySelector('h2')?.textContent === 'Текст'", "Заголовок")
    handle.format("foreColor","#B3261E")
    try await expect("document.queryCommandValue('foreColor') === 'rgb(179, 38, 30)'","Цвет текста")
    handle.format("hiliteColor","#FFF19A")
    try await expect("document.body.innerHTML.includes('255, 241, 154') || document.body.innerHTML.toLowerCase().includes('#fff19a')","Маркер")
    handle.format("fontSize","5")
    try await expect("document.queryCommandValue('fontSize') === '5'", "Размер шрифта")
    guard saved.html.contains("<h2") else { throw Failure("Оформление не сохранилось") }
    _ = await query(web, "getSelection().selectAllChildren(document.querySelector('h2')); getSelection().collapseToEnd(); 1")
    key(0,"a")
    try await expect("document.body.textContent === 'Текстa'","Ввод перед отменой")
    handle.format("undo")
    try await expect("document.body.textContent === 'Текст'","Отмена")
    handle.format("redo")
    try await expect("document.body.textContent === 'Текстa'","Повтор")
    _ = await query(web, "getSelection().selectAllChildren(document.body); document.execCommand('insertText',false,'https://example.test/путь?q=1'); 1")
    key(49," ")
    try await expect("document.querySelector('a')?.pathname === '/%D0%BF%D1%83%D1%82%D1%8C' && document.querySelector('a').search === '?q=1'", "Автоссылка после пробела")
    key(0,"a")
    try await expect("document.body.textContent.endsWith('a') && !document.querySelector('a').innerText.endsWith('a')","Текст после ссылки")
    _ = await query(web, """
      getSelection().selectAllChildren(document.body);
      const data = new DataTransfer(); data.setData('text/plain', 'www.example.test/report.');
      document.body.dispatchEvent(new ClipboardEvent('paste',{cancelable:true,clipboardData:data})); 1
      """)
    key(49," ")
    try await expect("document.querySelector('a')?.href === 'https://www.example.test/report' && document.body.textContent.includes('report.')", "Ссылка после вставки")
    let x = await query(web, "document.querySelector('a').getBoundingClientRect().x + 5")
    let y = await query(web, "document.querySelector('a').getBoundingClientRect().y + 6")
    let point = web.convert(NSPoint(x:x, y:web.isFlipped ? y : web.bounds.height-y), to:nil)
    for type in [NSEvent.EventType.leftMouseDown,.leftMouseUp] {
      let event = NSEvent.mouseEvent(with:type,location:point,modifierFlags:[],timestamp:ProcessInfo.processInfo.systemUptime,
        windowNumber:window.windowNumber,context:nil,eventNumber:1,clickCount:1,pressure:1)!
      window.sendEvent(event)
      try await Task.sleep(nanoseconds: 50_000_000)
    }
    for _ in 0..<50 where opened == nil {
      try await Task.sleep(nanoseconds: 40_000_000)
    }
    guard opened?.absoluteString == "https://www.example.test/report" else {
      throw Failure("Обычный щелчок не открыл ссылку")
    }
    // Move the caret into and out of existing rich text, without using toolbar commands.
    _ = await query(web, """
      const styled = document.createElement('span');
      styled.style.cssText = 'font-weight:bold;font-style:italic;font-size:24px;color:#008080;background-color:#ffff00';
      styled.textContent = 'Жирный';
      document.body.append(styled, document.createTextNode(' обычный'));
      getSelection().collapse(styled.firstChild,2); 1
      """)
    for _ in 0..<50 where !handle.selection.commands.contains("bold") || handle.selection.size != 24 {
      try await Task.sleep(nanoseconds:40_000_000)
    }
    guard handle.selection.commands.isSuperset(of:["bold","italic"]), handle.selection.size == 24,
      handle.selection.ink == "#008080", handle.selection.highlight == "#FFFF00" else {
      throw Failure("Панель не распознала формат курсора: " + String(describing:handle.selection))
    }
    _ = await query(web,"getSelection().collapse(document.body.lastChild,3); 1")
    for _ in 0..<50 where handle.selection.commands.contains("bold") {
      try await Task.sleep(nanoseconds:40_000_000)
    }
    guard !handle.selection.commands.contains("bold"), handle.selection.size == 14 else { throw Failure("Формат застрял при смене позиции") }
    handle.format("fontSize","5")
    for _ in 0..<50 where handle.selection.size != handle.selection.sizes[4] {
      try await Task.sleep(nanoseconds:40_000_000)
    }
    guard handle.selection.size == handle.selection.sizes[4] else {
      throw Failure("Размер для следующего символа: " + String(describing:handle.selection))
    }
    print("PASS toolbar follows caret, current colors and numeric size including typing style")
    let file = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".png")
    defer { try? FileManager.default.removeItem(at:file) }
    try Data(base64Encoded:"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aLk0AAAAASUVORK5CYII=")!.write(to:file)
    handle.insertImageFiles([file])
    try await expect("document.images[0]?.naturalWidth === 1", "Вставка изображения из файла")
    guard saved.html.contains("data:image/png;base64,") && saved.html.contains("<a ") else { throw Failure("HTML черновика") }
    print("PASS four keyboard styles, heading, font size, ink and highlight, undo/redo, typed and pasted links, browser handoff on click, image from file")
  }
  @MainActor static func checkImageResize() async throws {
    let handle = EditorHandle()
    var draft = Draft(parent: "<parent@example.test>")
    var edits = 0
    let window = NSWindow(contentRect: NSRect(x:0,y:0,width:650,height:220), styleMask:[.titled],
      backing:.buffered, defer:false)
    defer { window.orderOut(nil) }
    func openEditor() async throws -> WKWebView {
      let editor = RichEditor(draft: Binding(get: { draft }, set: { draft = $0; edits += 1 }),
                              handle: handle, accent: "Синий", font: 14)
      let prior = handle.web
      window.contentView = NSHostingView(rootView: editor)
      window.center()
      window.makeKeyAndOrderFront(nil)
      for _ in 0..<90 {
        try await Task.sleep(for: .milliseconds(50))
        if let web = handle.web, web !== prior, !web.isLoading,
           await query(web,"Number(!!document.body?.isContentEditable)") == 1 { return web }
      }
      throw Failure("Окно редактора не готово")
    }
    NSApp.activate(ignoringOtherApps: true)
    let web = try await openEditor()
    let board = NSPasteboard.withUniqueName()
    defer { board.releaseGlobally() }
    let bitmap = NSBitmapImageRep(bitmapDataPlanes:nil, pixelsWide:200, pixelsHigh:100,
      bitsPerSample:8, samplesPerPixel:4, hasAlpha:true, isPlanar:false, colorSpaceName:.deviceRGB,
      bytesPerRow:0, bitsPerPixel:0)!
    let data = bitmap.representation(using:.png,properties:[:])!
    let items = [NSPasteboardItem(), NSPasteboardItem()]
    items.forEach { $0.setData(data, forType:.png) }
    board.writeObjects(items)
    guard handle.pasteImages(from: board) else { throw Failure("Вставка двух картинок") }
    func expect(_ predicate: String, _ description: String) async throws {
      for _ in 0..<50 {
        if await query(web,"Number(" + predicate + ")") == 1 { return }
        try await Task.sleep(for: .milliseconds(40))
      }
      throw Failure(description)
    }
    func center(_ selector: String) async -> NSPoint {
      let rect = selector + ".getBoundingClientRect()"
      let x = await query(web,rect + ".x+" + rect + ".width/2")
      let y = await query(web,rect + ".y+" + rect + ".height/2")
      return web.convert(NSPoint(x:x,y:web.isFlipped ? y : web.bounds.height-y),to:nil)
    }
    func mouse(_ type: NSEvent.EventType, _ at: NSPoint) async throws {
      let event = NSEvent.mouseEvent(with:type,location:at,modifierFlags:[],timestamp:ProcessInfo.processInfo.systemUptime,
        windowNumber:window.windowNumber,context:nil,eventNumber:1,clickCount:1,pressure:1)!
      window.sendEvent(event)
      try await Task.sleep(for: .milliseconds(65))
    }
    try await expect("document.images.length===2 && document.images[0].naturalWidth===200", "Исходное изображение")
    let img = await center("document.images[0]")
    try await mouse(.leftMouseDown,img)
    try await mouse(.leftMouseUp,img)
    let grip = "document.querySelector('[data-grip=se]')"
    try await expect("!!" + grip, "Угловой маркер после щелчка")
    let start = await center(grip)
    let before = edits
    try await mouse(.leftMouseDown,start)
    try await mouse(.leftMouseDragged,NSPoint(x:start.x-20,y:start.y+10))
    let end = NSPoint(x:start.x-60,y:start.y+30)
    try await mouse(.leftMouseDragged,end)
    try await expect("document.images[0].width===140 && document.images[0].height===70", "Размер во время перетаскивания")
    guard edits == before else { throw Failure("Черновик перезаписан во время перетаскивания") }
    try await mouse(.leftMouseUp,end)
    try await expect("document.images[0].getAttribute('width')==='140' && document.images[1].width===200", "Размер после отпускания мыши")
    guard edits == before+1, draft.html.contains("width=\"140\""), !draft.html.contains("data-grip"),
          !draft.body.contains("×") else { throw Failure("Сохранение размера без маркеров") }
    handle.format("undo")
    try await expect("document.images.length===2 && document.images[0].width===200", "Отмена изменения размера")
    handle.format("redo")
    try await expect("document.images[0].width===140 && document.images[1].width===200", "Повтор изменения размера")
    let resized = await center("document.images[0]")
    try await mouse(.leftMouseDown,resized)
    try await mouse(.leftMouseUp,resized)
    let side = "document.querySelector('[data-grip=e]')"
    try await expect("!!" + side, "Боковой маркер")
    let right = await center(side)
    let larger = NSPoint(x:right.x+100,y:right.y)
    try await mouse(.leftMouseDown,right)
    try await mouse(.leftMouseDragged,larger)
    try await expect("document.images[0].width===240 && document.images[0].height===120", "Увеличение за боковой маркер")
    let escape = NSEvent.keyEvent(with:.keyDown, location:.zero, modifierFlags:[],
      timestamp:ProcessInfo.processInfo.systemUptime, windowNumber:window.windowNumber, context:nil,
      characters:"\u{1b}", charactersIgnoringModifiers:"\u{1b}", isARepeat:false, keyCode:53)!
    NSApp.sendEvent(escape)
    try await expect("document.images[0].width===140 && !document.querySelector('[data-grip]')", "Отмена перетаскивания по Escape")
    try await mouse(.leftMouseUp,larger)
    draft = try JSONDecoder().decode(Draft.self,from:JSONEncoder().encode(draft))
    let again = try await openEditor()
    for _ in 0..<50 {
      if await query(again, "Number(document.images[0]?.width===140 && document.images[0].height===70 && document.images[1]?.width===200)") == 1 {
        print("PASS mouse resize in reply, aspect ratio, second image unchanged, single draft update, undo, redo, side grip, Escape and reopening")
        return
      }
      try await Task.sleep(for:.milliseconds(40))
    }
    throw Failure("Пропал размер при восстановлении черновика")
  }
  @MainActor static func checkTyping() async throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let model = MailModel(paths: Locations(root: dir, attachments: dir.appendingPathComponent("files")))
    let profile = Profile()
    model.prefs.profiles = [profile]
    model.selected = profile.id
    model.compose()
    model.draft.html = String(repeating: "<p>Длинное письмо для проверки скорости набора.</p>", count: 250)
    let window = NSWindow(contentRect: NSRect(x:0,y:0,width:860,height:440),styleMask:[.titled],backing:.buffered,defer:false)
    let host = NSHostingView(rootView: ComposePanel(session: model.composer).environmentObject(model))
    window.contentView = host
    window.makeKeyAndOrderFront(nil)
    defer { window.orderOut(nil) }
    func findWeb(_ view: NSView) -> WKWebView? {
      if let web = view as? WKWebView { return web }
      return view.subviews.lazy.compactMap(findWeb).first
    }
    for _ in 0..<100 {
      if let web = findWeb(host), await query(web,"Number(document.querySelectorAll('p').length === 250)") == 1 { break }
      try await Task.sleep(nanoseconds:40_000_000)
    }
    guard let web = findWeb(host) else { throw Failure("Нет редактора") }
    var globalUpdates = 0
    let subscription = model.objectWillChange.sink { globalUpdates += 1 }
    defer { subscription.cancel() }
    let start = Date()
    let milliseconds = await query(web, """
      document.body.focus();
      const r=document.createRange(); r.selectNodeContents(document.body.lastChild);r.collapse(false);
      getSelection().removeAllRanges();getSelection().addRange(r);
      const start=performance.now();
      for(let i=0;i<60;i++)document.execCommand('insertText',false,'я');
      performance.now()-start
      """)
    let suffix = String(repeating:"я", count:60)
    let url = model.draftURL(profile,model.draftKey)
    for _ in 0..<100 {
      if let bytes = try? Data(contentsOf:url), let disk = try? JSONDecoder().decode(Draft.self,from:bytes),
        disk.body.contains(suffix), model.draft.body.contains(suffix), model.composer.saved != nil {
        guard globalUpdates == 0 else { throw Failure("Набор обновил весь список почты") }
        guard model.sidebarCount(profile.id, "Черновики") == 1 else { throw Failure("Черновик не учтён в боковой панели") }
        print("PASS 60 insertText operations in a 250-paragraph composer: WebKit \(Int(milliseconds)) ms, saved \(Int(-start.timeIntervalSinceNow * 1000)) ms")
        return
      }
      try await Task.sleep(nanoseconds:50_000_000)
    }
    throw Failure("Потерян конец черновика. WebKit \(milliseconds) мс, введено \(model.draft.body.filter { $0 == "я" }.count), файл \(FileManager.default.fileExists(atPath:url.path))")
  }
  @MainActor static func runEditorEventLoop() -> Never {
    Task { @MainActor in
      do {
        if CommandLine.arguments.contains("--typing") { try await checkTyping() }
        else if CommandLine.arguments.contains("--resize") { try await checkImageResize() }
        else { try await checkEditingTools() }
        exit(0)
      }
      catch { FileHandle.standardError.write(Data((error.localizedDescription + "\n").utf8)); exit(1) }
    }
    NSApp.run()
    exit(2)
  }
  @MainActor static func main() async throws {
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    if CommandLine.arguments.contains(where: { ["--formatting","--typing","--resize"].contains($0) }) {
      runEditorEventLoop()
    }
    if CommandLine.arguments.contains("--signature-paste") {
      try await checkSignaturePaste()
      return
    }
    if CommandLine.arguments.contains("--signature-layout") {
      try await checkSignatureLayout()
      return
    }
    if CommandLine.arguments.contains("--reply") {
      try await checkRecipientsAndLinks()
      try await checkReply()
      try await checkSignatureLayout()
      try await checkSignaturePaste()
      return
    }
    let base = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: base) }
    let locations = Locations(root: base, attachments: base.appendingPathComponent("attachments"))
    try locations.prepare()
    try locations.rememberAttachmentStore(locations.currentAttachmentStoreID())
    let dir = locations.attachments.appendingPathComponent(UUID().uuidString)
    try PrivateFiles.directory(dir)
    let key = String(repeating: "a", count: 64)
    let image = NSBitmapImageRep(
      bitmapDataPlanes: nil, pixelsWide: 2, pixelsHigh: 3, bitsPerSample: 8, samplesPerPixel: 4,
      hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    try image.representation(using: .png, properties: [:])!.write(
      to: dir.appendingPathComponent(key))
    let long = CommandLine.arguments.contains("--long")
    let markup =
      "<html style='height:100%'><head></head><body style='height:100%'><table><tr><td>Layout https://example.test/receipt.</td></tr></table><img src='kotletter-image://local/"
      + key + "'>" + (long ? "<div style='height:1600px'>Long</div>" : "")
      + "<script>document.title='active'</script></body></html>"
    let view = TestPane(
      html: markup, attachments: [Attachment(Name: "receipt.png", Key: key, Media: "image/png")],
      directory: dir, locations: locations)
    let host = NSHostingView(rootView: view)
    let window = NSWindow(
      contentRect: NSRect(x: 0, y: 0, width: 480, height: 240), styleMask: [.titled],
      backing: .buffered, defer: false)
    window.contentView = host
    window.orderBack(nil)
    func find(_ v: NSView) -> WKWebView? {
      if let w = v as? WKWebView { return w }
      for child in v.subviews { if let w = find(child) { return w } }
      return nil
    }
    for _ in 0..<120 {
      try await Task.sleep(nanoseconds: 150_000_000)
      guard let w = find(host), !w.isLoading else { continue }
      let script =
        "document.querySelector('a')?.href==='https://example.test/receipt' && document.querySelector('table')?.offsetWidth>0 && document.images[0]?.naturalWidth===2 && document.images[0]?.naturalHeight===3 && document.title!=='active'"
      let ok: Bool = await withCheckedContinuation { continuation in
        w.evaluateJavaScript(script, in: nil, in: .defaultClient) { result in
          continuation.resume(returning: (try? result.get() as? Bool) == true)
        }
      }
      if ok {
        print("PASS clickable bare URL, WebKit table layout, local CID image dimensions, disabled mail scripts")
        guard let outer = w.enclosingScrollView, let clip = w.superview else {
          throw Failure("missing scroll container")
        }
        try await Task.sleep(nanoseconds: 500_000_000)
        if CommandLine.arguments.contains("--layout-only") {
          // Check document lifetime independently of the foreground window
          // and wheel routing, including when the display is locked.
          let mark = await query(w, "window.testMarker = 17")
          guard mark == 17, clip.bounds.height <= 201,
                (await query(w, "document.documentElement.scrollHeight") > 1000) == long
          else { throw Failure("Начальная высота письма") }
          var resized = view
          resized.viewport = 180
          host.rootView = resized
          try await Task.sleep(for: .milliseconds(500))
          guard find(host) === w, w.bounds.height == 180, !w.isLoading,
                await query(w, "window.testMarker") == 17
          else { throw Failure("Изменение размера перезагрузило письмо") }
          host.rootView = TestPane(html: "<p id='next'>Другое письмо</p>",
            attachments: view.attachments, directory: dir, locations: locations)
          for _ in 0..<50 {
            try await Task.sleep(for: .milliseconds(40))
            if !w.isLoading, await query(w, "Number(!!document.getElementById('next') && !window.testMarker)") == 1 {
              print("PASS resize preserves document, switching messages replaces it")
              return
            }
          }
          throw Failure("Новое письмо не отображается")
        }
        if long {
          NSApp.activate(ignoringOtherApps: true)
          window.makeKeyAndOrderFront(nil)
          guard await query(w, "document.documentElement.scrollHeight") > 1000 else {
            throw Failure("missing long test document")
          }
          wheel(over: w, window: window, lines: -6)
          for _ in 0..<25 {
            try await Task.sleep(nanoseconds: 60_000_000)
            pump()
            if await query(w, "scrollY") > 0 { break }
          }
          guard await query(w, "scrollY") > 0, clip.bounds.height <= 201 else {
            throw Failure(
              "long scroll: inner Y \(await query(w,"scrollY")), outer Y \(outer.contentView.bounds.origin.y), viewport \(await query(w,"innerHeight")), clip \(clip.bounds.height), key \(window.isKeyWindow)"
            )
          }
          print("PASS mouse wheel scrolls long HTML while right pane height stays bounded")
          return
        }
        let initialHeight = clip.bounds.height
        try await Task.sleep(nanoseconds: 500_000_000)
        guard abs(initialHeight - clip.bounds.height) < 1, clip.bounds.height < 150,
          w.bounds.height == 200
        else {
          throw Failure(
            "short mail heights: \(initialHeight) -> \(clip.bounds.height), browser \(w.bounds.height), body \(await query(w,"document.body.getBoundingClientRect().height"))"
          )
        }
        print("PASS stable short-message clip and independent WebKit viewport")
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        var wheelEvent = "none"
        let monitor = NSEvent.addLocalMonitorForEvents(matching: .scrollWheel) { e in
          wheelEvent =
            "window=\(e.windowNumber) delta=\(e.scrollingDeltaY) position=\(e.locationInWindow)"
          return e
        }
        defer { if let monitor { NSEvent.removeMonitor(monitor) } }
        let before = outer.contentView.bounds.origin.y
        wheel(over: w, window: window, lines: -4)
        for _ in 0..<20 {
          try await Task.sleep(nanoseconds: 50_000_000)
          pump()
          if abs(outer.contentView.bounds.origin.y - before) > 1 { break }
        }
        guard abs(outer.contentView.bounds.origin.y - before) > 1 else {
          throw Failure(
            "wheel did not reach enclosing pane: \(wheelEvent); expected window \(window.windowNumber); clip \(clip.visibleRect); web \(w.visibleRect); pos \(before) -> \(outer.contentView.bounds.origin.y)"
          )
        }
        print("PASS mouse wheel over a short HTML message scrolls the reading pane")
        return
      }
    }
    throw Failure("WebKit failed to display the test receipt.")
  }
}
