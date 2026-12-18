#if UI_TEST_HOST
import Foundation

@MainActor @main struct GitHubReleaseTests {
  static func main() async throws {
    let latest = StableVersion("1.10.0")!
    precondition(latest > StableVersion("1.9.99")!)
    precondition(latest < StableVersion("2.0.0")!)
    precondition(latest.page.absoluteString == "https://github.com/VeryaskinMax/KotLetter/releases/tag/v1.10.0")
    precondition(latest.feed.absoluteString == "https://github.com/VeryaskinMax/KotLetter/releases/download/v1.10.0/appcast.xml")
    #if arch(arm64)
    let arch = "arm64"
    #else
    let arch = "x86_64"
    #endif
    let file = URL(string: "https://github.com/VeryaskinMax/KotLetter/releases/download/v1.10.0/KotLetter-1.10.0-\(arch).zip")!
    precondition(latest.matchesUpdate(displayVersion: "1.10.0", file: file))
    precondition(!latest.matchesUpdate(displayVersion: "1.10.1", file: file))
    precondition(!latest.matchesUpdate(displayVersion: "1.10.0", file: nil))
    precondition(!latest.matchesUpdate(displayVersion: "1.10.0", file: URL(string: "https://example.org/update.zip")))
    precondition(!latest.matchesUpdate(displayVersion: "1.10.0", file: latest.feed))
    for bad in ["", "v1.1.1", "1.1", "1.2.3.4", "1.02.3", "1.2.3-rc1", "1.-1.0", "1.2.3?url=x",
                "1..2.3", "1.2.3/..", "1.2.9999999999999999999999999"] {
      precondition(StableVersion(bad) == nil)
    }
    func parse(_ json: String, code: Int = 200, url: URL = GitHubReleases.endpoint) -> StableVersion? {
      let response = HTTPURLResponse(url: url, statusCode: code, httpVersion: nil, headerFields: nil)!
      return try? GitHubReleases.parse(Data(json.utf8), response: response)
    }
    let json = #"{"tag_name":"v1.10.0","draft":false,"prerelease":false,"html_url":"https://example.org"}"#
    precondition(parse(json) == latest)
    for code in [301, 403, 404, 429, 500] { precondition(parse(json, code: code) == nil) }
    precondition(parse(json, url: latest.page) == nil)
    precondition(parse(json.replacingOccurrences(of: "v1.10.0", with: "1.10.0")) == nil)
    precondition(parse(json.replacingOccurrences(of: "v1.10.0", with: "v1.10.0-rc.1")) == nil)
    for field in ["draft", "prerelease"] {
      precondition(parse(json.replacingOccurrences(of: "\"\(field)\":false", with: "\"\(field)\":true")) == nil)
    }
    precondition(parse("{}") == nil && parse("bad data") == nil)

    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let model = MailModel(paths: Locations(root: root, attachments: root.appendingPathComponent("attachments")))
    let pending = root.appendingPathComponent("pending.json")
    var launches = 0
    let launch = { @MainActor in
      precondition(model.sheet == nil)
      launches += 1
    }
    model.sheet = .settings
    model.requestUpdate(fromSettings: true, launch: launch)
    precondition(model.sheet == nil && launches == 0)
    model.requestUpdate(fromSettings: false, launch: launch)
    precondition(launches == 0)
    model.sheetDidDismiss()
    model.sheetDidDismiss()
    precondition(launches == 1)
    model.requestUpdate(fromSettings: false, launch: launch)
    precondition(launches == 2)

    model.sheet = .settings
    model.requestUpdate(fromSettings: true, launch: launch)
    model.sheet = .compose
    model.sheetDidDismiss()
    model.requestUpdate(fromSettings: true, launch: launch)
    model.requestUpdate(fromSettings: false, launch: launch)
    precondition(model.sheet == .compose && launches == 2)
    model.sheet = nil
    model.sheetDidDismiss()
    precondition(launches == 2)
    print("PASS update waits for Settings dismissal once, toolbar starts directly, other sheets stay open")

    model.sheet = .settings
    model.sendingDrafts.insert(pending)
    precondition(!model.prepareForUpdate())
    model.requestUpdate(fromSettings: true, launch: launch)
    precondition(model.sheet == .settings && launches == 2)
    model.sendingDrafts.remove(pending)
    model.requestUpdate(fromSettings: true, launch: launch)
    precondition(model.sheet == nil)
    model.sendingDrafts.insert(pending)
    model.sheetDidDismiss()
    model.sendingDrafts.remove(pending)
    model.sheetDidDismiss()
    precondition(launches == 2)
    model.composer.edit(Draft(), at: pending) {}
    precondition(model.prepareForUpdate() && FileManager.default.fileExists(atPath: pending.path))
    model.composer.edit(Draft(), at: pending.appendingPathComponent("impossible")) {}
    model.sheet = .settings
    model.requestUpdate(fromSettings: true, launch: launch)
    precondition(model.sheet == .settings && launches == 2)
    precondition(!model.prepareForUpdate())
    print("PASS update guards for sending, pending draft and failed save")

    let suite = "KotLetterReleaseTests." + UUID().uuidString
    let defaults = UserDefaults(suiteName: suite)!
    defer { defaults.removePersistentDomain(forName: suite) }
    let now = Date(timeIntervalSince1970: 1750000000)
    var requests = 0
    func client(_ installed: String) -> ReleaseChecker {
      ReleaseChecker(version: installed, defaults: defaults) { requests += 1; return latest }
    }
    let checker = client("1.1.1")
    precondition(checker.automatic && checker.status == .idle)
    await checker.check(manual: false, now: now)
    precondition(checker.status == .available(latest) && requests == 1)
    let reopened = client("1.10.0")
    await reopened.check(manual: false, now: now.addingTimeInterval(86399))
    precondition(requests == 1)
    await reopened.check(manual: false, now: now.addingTimeInterval(86400))
    precondition(requests == 2 && reopened.status == .current)
    reopened.setAutomatic(false)
    let disabled = client("2.0.0")
    await disabled.check(manual: false, now: now.addingTimeInterval(200000))
    precondition(!disabled.automatic && requests == 2)
    await disabled.check(manual: true, now: now)
    precondition(disabled.status == .current && requests == 3 && !disabled.automatic)
    disabled.setAutomatic(true)
    let offline = ReleaseChecker(version: "1.0.0", defaults: defaults) {
      requests += 1
      throw URLError(.notConnectedToInternet)
    }
    await offline.check(manual: false, now: now.addingTimeInterval(90000))
    precondition(offline.status == .idle && requests == 4)
    await offline.check(manual: true, now: now)
    precondition(offline.status == .failed && requests == 5)

    var resume: CheckedContinuation<StableVersion, Never>?
    let slow = ReleaseChecker(version: "1.0.0", defaults: defaults) {
      requests += 1
      return await withCheckedContinuation { resume = $0 }
    }
    let task = Task { await slow.check(manual: false, now: now.addingTimeInterval(120000)) }
    while resume == nil { await Task.yield() }
    await slow.check(manual: true, now: now)
    precondition(requests == 6 && slow.status == .checking)
    slow.setAutomatic(false)
    resume!.resume(returning: latest)
    await task.value
    precondition(slow.status == .idle)
    print("PASS GitHub release validation, safe links, versions, daily checks, opt-out, errors and overlapping requests")
  }
}
#endif
