// Exercise the desktop startup path against temporary local mailboxes.
#if UI_TEST_HOST
import Combine
import Foundation

@main @MainActor struct StartupTests {
  static func main() async throws {
    guard let bridge = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail"),
      try String(contentsOf: bridge, encoding: .utf8).contains("TestUIBridge")
    else { throw Failure("Use the test bridge only.") }
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))

    func launch(profiles: [Profile], expectedRows: Int, readError: Bool = false) async throws -> MailModel {
      var prefs = Preferences()
      prefs.profiles = profiles
      prefs.size = 25
      prefs.grouped = false
      if !profiles.isEmpty { try paths.save(prefs) }
      let model = MailModel(paths: paths, deferStorage: true, readCredentials: { _ in
        preconditionFailure("Startup must not need credentials for paused profiles")
      })
      // Check the transitions synchronously, even if the worker returns immediately.
      var started = false, finished = false
      let loading = model.$loadingInitialList.dropFirst().sink { active in
        if active {
          precondition(!model.storageReady && !started)
          started = true
        } else if started {
          precondition(model.rows.count == expectedRows && model.pageStatus.isEmpty != readError)
          finished = true
        }
      }
      let ready = model.$storageReady.sink { ready in
        if ready { precondition(model.loadingInitialList == !profiles.isEmpty) }
      }
      await model.start()
      withExtendedLifetime((loading, ready)) {}
      precondition(model.storageReady && model.startupIssue == nil && !model.loadingInitialList)
      precondition(started == !profiles.isEmpty && finished == started)
      return model
    }

    _ = try await launch(profiles: [], expectedRows: 0)
    print("PASS first launch skips the mail loader")
    var first = Profile()
    first.address = "first@example.test"
    first.syncPaused = true
    let empty = try await launch(profiles: [first], expectedRows: 0)
    print("PASS a genuinely empty folder appears only after the local read")
    let created = try await empty.call(empty.request("scrollFixture", first), Bool.self)
    precondition(created)
    first.configured = true
    var second = Profile()
    second.address = "second@example.test"
    second.syncPaused = true
    let populated = try await launch(profiles: [first, second], expectedRows: 25)
    precondition(populated.selected == first.id && populated.total == 100)
    print("PASS first local page is ready before the loader disappears with two profiles")

    // A file in place of a profile's attachment directory makes the worker fail
    // after the storage check, without modifying an existing database.
    var broken = Profile()
    broken.address = "broken@example.test"
    try Data().write(to: paths.attachments.appendingPathComponent(broken.id.uuidString))
    _ = try await launch(profiles: [broken], expectedRows: 0, readError: true)
    print("PASS a failed first read ends the loader with an error")
  }
}
#endif
