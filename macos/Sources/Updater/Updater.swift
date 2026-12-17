import AppKit
import Sparkle

// Only this helper loads Sparkle. It targets its containing application, never a caller-supplied path.
@main @MainActor final class Updater: NSObject, SPUUpdaterDelegate {
  let version: StableVersion
  init(version: StableVersion) { self.version = version }

  static func main() {
    let url = Bundle.main.bundleURL.deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    guard let host = Bundle(url: url), host.bundleIdentifier == "ru.kotletter.desktop",
          let current = (host.infoDictionary?["CFBundleShortVersionString"] as? String).flatMap(StableVersion.init),
          let version = CommandLine.arguments.last.flatMap(StableVersion.init), current < version else { exit(1) }
    let app = NSApplication.shared
    let delegate = Updater(version: version)
    let driver = SPUStandardUserDriver(hostBundle: host, delegate: nil)
    let updater = SPUUpdater(hostBundle: host, applicationBundle: host, userDriver: driver, delegate: delegate)
    do { try updater.start() } catch { exit(1) }
    app.activate()
    updater.checkForUpdates()
    withExtendedLifetime((delegate, updater)) { app.run() }
  }

  func feedURLString(for updater: SPUUpdater) -> String? { version.feed.absoluteString }

  func updater(_ updater: SPUUpdater, shouldProceedWithUpdate item: SUAppcastItem,
               updateCheck: SPUUpdateCheck) throws {
    guard version.matchesUpdate(displayVersion: item.displayVersionString, file: item.fileURL) else {
      throw URLError(.badServerResponse)
    }
  }

  func updater(_ updater: SPUUpdater, didFinishUpdateCycleFor updateCheck: SPUUpdateCheck, error: Error?) {
    NSApp.terminate(nil)
  }
}
