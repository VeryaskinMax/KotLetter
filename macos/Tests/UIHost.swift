import AppKit
import SwiftUI

@main struct UIHost: App {
  @NSApplicationDelegateAdaptor(MailAppDelegate.self) private var appDelegate
  @StateObject private var model: MailModel
  private let fixtureRoot: URL
  init() {
    // Existing accessibility scenarios use Russian labels. Pass -KotLetterLanguage en for English.
    UserDefaults.standard.register(defaults: ["KotLetterLanguage": "ru"])
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(
      "KotLetter-UI-" + UUID().uuidString)
    fixtureRoot = root
    var secrets: [UUID: Credentials] = [:]
    let model = MailModel(
      paths: Locations(root: root, attachments: root.appendingPathComponent("attachments")),
      readCredentials: { (secrets[$0.key] ?? Credentials(imap: Secret(login: "anna", password: "fixture"), smtp: Secret(login: "anna", password: "fixture"))).editing($0) },
      insertCredentials: { secrets[$0] = $1 }, updateCredentials: { secrets[$0] = $1 }, removeCredentials: { secrets[$0] = nil })
    var p = Profile()
    p.imap.host = "imap.example.test"
    p.smtp.host = "smtp.example.test"
    p.name = "Тест UI"
    p.address = "fixture@example.test"
    let sidebar = CommandLine.arguments.contains("--sidebar-fixture")
    let compare = sidebar || CommandLine.arguments.contains("--compare-thread")
    if CommandLine.arguments.contains("--profile-fixture") {
      p.localFolderIDs = ["Проекты", "Проекты/Дизайн", "Работа"]
    }
    if CommandLine.arguments.contains("--move-progress") {
      p.configured = true
      p.imap.host = "moves.example.test"
    }
    if compare {
      p.configured = true
      p.imap.host = "ready.example.test"
      model.prefs.accent = "Зелёный"
      p.signature = MailSignature(text: "Подпись профиля", html: "<b>Подпись профиля</b>")
      p.name = "Студия Север"
      p.address = "max@sever.example"
    }
    do {
      if CommandLine.arguments.contains("--sender-fixture") {
        p.configured = true
        p.syncPaused = true
        p.signature = MailSignature(text: "Первый", html: "<b>Первый</b>")
        var other = p
        other.id = UUID(uuidString: "00000000-0000-0000-0000-000000000022")!
        other.key = UUID()
        other.address = "second@example.test"
        other.name = "Второй"
        other.provider = .yandex
        other.smtp.host = "second-smtp.example.test"
        other.signature = MailSignature(text: "Второй", html: "<b>Второй</b>")
        secrets[other.key] = Credentials(smtp: Secret(login: "second", password: "fixture"))
        try model.replace(other)
      }
      if CommandLine.arguments.contains("--narrow-fixture") { model.prefs.sidebarWidth = 420 }
      if CommandLine.arguments.contains("--scroll-fixture") { model.prefs.size = CommandLine.arguments.contains("--measure-scroll") ? 100 : 25 }
      if CommandLine.arguments.contains("--three-profiles") {
        for (index, service) in [MailProvider.custom, .yandex, .gmail].enumerated() {
          var account = Profile()
          account.configured = true
          account.id = UUID(uuidString: "00000000-0000-0000-0000-00000000000" + String(index + 1))!
          account.provider = service
          account.name = service.title
          account.imap.host = "counter.example.test"
          if index == 0 { p = account } else { try model.replace(account) }
        }
      }
      if CommandLine.arguments.contains("--mapping-fixture") {
        model.prefs.size = 25
        p.configured = true
        p.syncPaused = true
        p.id = UUID(uuidString: "00000000-0000-0000-0000-000000000001")!
        var other = p
        other.key = UUID()
        other.id = UUID(uuidString: "00000000-0000-0000-0000-000000000002")!
        other.name = "Второй профиль"
        other.provider = .yandex
        try model.replace(other)
      }
      if CommandLine.arguments.contains("--pause-fixture") {
        p.configured = true
        p.imap.host = "pause.example.test"
        p.id = UUID(uuidString: "00000000-0000-0000-0000-000000000001")!
        var ready = Profile()
        ready.id = UUID(uuidString: "00000000-0000-0000-0000-000000000002")!
        ready.configured = true
        ready.name = "Второй профиль"
        ready.imap.host = "ready.example.test"
        try model.replace(ready)
      }
      if CommandLine.arguments.contains("--connection-fixture") {
        p.configured = true
        p.imap.host = "offline.example.test"
        var second = Profile()
        second.configured = true
        second.imap.host = "ready.example.test"
        second.name = "Второй профиль"
        second.address = "second@example.test"
        try model.replace(second)
      }
      try model.replace(p)
      if sidebar {
        var second = Profile()
        second.name = "Второй профиль"
        second.address = "second@example.test"
        second.syncPaused = true
        p.syncPaused = true
        try model.replace(p)
        try model.replace(second)
        model.prefs.grouped = true
      }
      model.choose(p, "Входящие")
      if !compare {
        model.draftKey = "removable"
        model.draft = Draft(from: p.address, subject: "Черновик для удаления")
        try model.persistDraft()
        model.draftKey = "new"
        try Data("fixture".utf8).write(to: root.appendingPathComponent("пример.txt"))
        model.draft = Draft(
          from: p.address, to: "self@example.test", subject: "Тест исходящего черновика",
          body: "Test copy")
        try model.persistDraft()
      }
    } catch { fatalError("Не удалось подготовить изолированный тест") }
    _model = StateObject(wrappedValue: model)
  }
  var body: some Scene {
    Window("KotLetter UI Test", id: "test") {
      VStack {
        Workspace().environmentObject(model).environment(\.locale, AppLanguage.current.locale)
        if CommandLine.arguments.contains("--inspect-pointer") {
          if let view = NSApp.dockTile.contentView as? NSImageView,
            let image = view.image, image.isValid, image.size.width >= 128 {
            Text("Значок Dock загружен").accessibilityIdentifier("test-dock-icon")
          }
          Text(NSApp.dockTile.badgeLabel ?? "0").accessibilityIdentifier("test-unread-badge")
          TimelineView(.periodic(from: .now, by: 0.2)) { _ in
            Text(NSCursor.current == .pointingHand ? "Курсор-рука" : "Обычный курсор")
              .accessibilityIdentifier("test-pointer")
          }
        }
        if model.composing {
          Text("Файл для проверки перетаскивания")
            .padding(6).onDrag { NSItemProvider(object: model.paths.root.appendingPathComponent("пример.txt") as NSURL) }
            .accessibilityIdentifier("test-drag-file")
        }
      }.frame(minWidth: CommandLine.arguments.contains("--narrow-fixture") ? 900 : 950, minHeight: 620)
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in
          try? FileManager.default.removeItem(at: fixtureRoot)
        }
        .task {
          if CommandLine.arguments.contains("--narrow-fixture") {
            NSApp.windows.first { $0.title == "KotLetter UI Test" }?.setContentSize(NSSize(width: 900, height: 680))
          }
          if CommandLine.arguments.contains("--sidebar-fixture") {
            do {
              for p in model.prefs.profiles {
                let _: Bool = try await model.call(model.request("threadFixture", p), Bool.self)
                var page = model.request("list", p)
                page.folder = "Входящие"
                let items = try await model.call(page, MailPage.self)
                guard let id = items.items.first?.id else { throw Failure("Нет тестовых писем") }
                var tag = model.request("replaceTags", p)
                tag.id = id
                tag.labels = ["Общая", p.displayName]
                let _: Bool = try await model.call(tag, Bool.self)
              }
              await model.start()
            } catch { model.alert = error.localizedDescription }
            return
          }
          if CommandLine.arguments.contains("--three-profiles") { await model.start(); return }
          if CommandLine.arguments.contains("--mapping-fixture") {
            do {
              for p in model.prefs.profiles {
                var r = model.request("mappingFixture", p)
                r.size = p.id.uuidString.hasSuffix("1") ? 7 : 26
                let _: Bool = try await model.call(r, Bool.self)
                await model.loadFolders(p)
              }
              await model.refresh()
            } catch { model.alert = error.localizedDescription }
            return
          }
          if CommandLine.arguments.contains("--reader-fixture"), let p = model.profile {
            do {
              let _: Bool = try await model.call(model.request("readerFixture", p), Bool.self)
              let directory = model.paths.attachments.appendingPathComponent(p.id.uuidString)
              try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
              let page = NSTextField(labelWithString: "Тест предпросмотра PDF")
              page.sizeToFit()
              try page.dataWithPDF(inside: page.bounds).write(to: directory.appendingPathComponent("k"))
              await model.loadFolders(p)
              model.folder = "Отправленные"
              await model.refresh()
              if let latest = model.rows.first { await model.read(latest) }
            } catch { model.alert = error.localizedDescription }
            return
          }
          let scroll = CommandLine.arguments.contains("--scroll-fixture")
          guard scroll || CommandLine.arguments.contains("--compare-thread"), let p = model.profile else {
            return
          }
          do {
            let _: Bool = try await model.call(model.request(scroll ? "scrollFixture" : "threadFixture", p), Bool.self)
            await model.loadFolders(p)
            await model.refresh()
            if CommandLine.arguments.contains("--attachment-preview"), let row = model.rows.first {
              let sample = model.paths.root.appendingPathComponent("пример.txt")
              let image = Bundle.main.url(forResource: "kotletter", withExtension: "png")!
              model.compose(row)
              model.draft.paths = [image.path]
              model.draft.filenames = [image.path: "Снимок.png"]
              try model.persistDraft()
              model.composing = false
              model.compose()
              model.draft.paths = [sample.path, model.paths.root.appendingPathComponent("нет.pdf").path]
            }
            if CommandLine.arguments.contains("--saved-reply"), let row = model.rows.first {
              model.draftKey = String(row.id)
              model.draft = Draft(from: p.address, to: row.Address, subject: "Re: " + row.Subject,
                                  body: "Сохранённый ответ", parent: "<scroll-100@test>")
              try model.persistDraft()
              model.choose(p, "Черновики")
            }
            if CommandLine.arguments.contains("--measure-scroll") {
              if let row = model.rows.first { await model.read(row) }
              try await Task.sleep(for: .milliseconds(500))
              try await measureMailScrolling()
            }
          } catch {
            if CommandLine.arguments.contains("--measure-scroll") {
              FileHandle.standardError.write(Data(("Scroll fixture: " + error.localizedDescription + "\n").utf8))
            }
            model.alert = error.localizedDescription
          }
        }
    }.defaultSize(width: 1120, height: 720)
  }
}

// Drive the actual list viewport from the main run loop at 60 requested steps/s.
// Gaps measure UI responsiveness during scrolling, not compositor frames.
@MainActor private func measureMailScrolling() async throws {
  func descendants(_ view: NSView) -> [NSView] { [view] + view.subviews.flatMap(descendants) }
  // This drives the test view directly and needs no keyboard focus.
  let window = NSApp.windows.first { $0.title == "KotLetter UI Test" } ?? NSApp.keyWindow
  guard let content = window?.contentView,
        let scroll = descendants(content).compactMap({ $0 as? NSScrollView }).max(by: {
          ($0.documentView?.bounds.height ?? 0) < ($1.documentView?.bounds.height ?? 0)
        }), let doc = scroll.documentView else { throw Failure("Нет списка") }
  var previous = ProcessInfo.processInfo.systemUptime
  var gaps = [Double]()
  let cpu = clock()
  var travel: CGFloat = 0
  for i in 1...150 {
    try await Task.sleep(for: .milliseconds(16))
    let now = ProcessInfo.processInfo.systemUptime
    if i > 10 { gaps.append((now-previous)*1000) }
    previous = now
    let offset = CGFloat(i <= 75 ? i : 150-i) / 75 * max(0,doc.bounds.height-scroll.contentView.bounds.height)
    scroll.contentView.scroll(to: NSPoint(x:0,y:offset))
    scroll.reflectScrolledClipView(scroll.contentView)
    travel = max(travel, scroll.contentView.bounds.origin.y)
  }
  let sorted = gaps.sorted()
  guard travel > 1000 else { throw Failure("Тест не прокрутил список") }
  let values = ["travel":travel, "cpuMs": Double(clock()-cpu)*1000/Double(CLOCKS_PER_SEC), "p95ms": sorted[Int(Double(sorted.count)*0.95)], "maxMs": sorted.last!,
                "over33ms": Double(sorted.filter { $0 > 33 }.count), "samples": Double(gaps.count)]
  try JSONSerialization.data(withJSONObject:values).write(to: FileManager.default.temporaryDirectory.appendingPathComponent("KotLetter-scroll-sample.json"),options:.atomic)
}
