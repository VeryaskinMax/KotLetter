import Foundation
import Observation

// Public releases use vMAJOR.MINOR.PATCH. Never open URLs supplied in a release body.
struct StableVersion: Comparable {
  private let parts: [Int]

  init?(_ version: String) {
    let fields = version.split(separator: ".", omittingEmptySubsequences: false)
    let numbers = fields.compactMap { Int($0) }
    guard numbers.count == 3, numbers.allSatisfy({ $0 >= 0 }),
          numbers.map(String.init).joined(separator: ".") == version else { return nil }
    parts = numbers
  }

  var name: String { parts.map(String.init).joined(separator: ".") }
  var page: URL { URL(string: "https://github.com/VeryaskinMax/KotLetter/releases/tag/v" + name)! }

  static func < (lhs: Self, rhs: Self) -> Bool {
    lhs.parts.lexicographicallyPrecedes(rhs.parts)
  }
}

enum GitHubReleases {
  static let endpoint = URL(string: "https://api.github.com/repos/VeryaskinMax/KotLetter/releases/latest")!

  private struct Release: Decodable {
    let tag_name: String
    let draft: Bool
    let prerelease: Bool
  }

  private final class NoRedirect: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
                    completionHandler: @escaping (URLRequest?) -> Void) {
      completionHandler(nil)
    }
  }

  static func latest() async throws -> StableVersion {
    let config = URLSessionConfiguration.ephemeral
    config.httpCookieStorage = nil
    config.urlCredentialStorage = nil
    config.urlCache = nil
    config.timeoutIntervalForResource = 20
    let session = URLSession(configuration: config)
    defer { session.invalidateAndCancel() }
    var request = URLRequest(url: endpoint, timeoutInterval: 12)
    request.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
    request.setValue("KotLetter", forHTTPHeaderField: "User-Agent")
    let (data, response) = try await session.data(for: request, delegate: NoRedirect())
    return try parse(data, response: response)
  }

  static func parse(_ data: Data, response: URLResponse) throws -> StableVersion {
    guard let http = response as? HTTPURLResponse, http.statusCode == 200, http.url == endpoint else {
      throw URLError(.badServerResponse)
    }
    let release = try JSONDecoder().decode(Release.self, from: data)
    guard !release.draft, !release.prerelease, release.tag_name.hasPrefix("v"),
          let version = StableVersion(String(release.tag_name.dropFirst())) else {
      throw URLError(.cannotParseResponse)
    }
    return version
  }
}

@MainActor @Observable final class ReleaseChecker {
  enum Status: Equatable {
    case idle, checking, current, available(StableVersion), failed
  }

  private static let enabledKey = "KotLetterAutomaticReleaseChecks"
  private static let attemptKey = "KotLetterLastReleaseCheck"
  private let defaults: UserDefaults
  private let installed: StableVersion?
  private let load: () async throws -> StableVersion
  private(set) var automatic: Bool
  private(set) var status = Status.idle

  init(version: String = ReleaseInfo.version, defaults: UserDefaults = .standard,
       load: @escaping () async throws -> StableVersion = GitHubReleases.latest) {
    self.defaults = defaults
    installed = StableVersion(version)
    self.load = load
    automatic = defaults.object(forKey: Self.enabledKey) as? Bool ?? true
  }

  func setAutomatic(_ enabled: Bool) {
    automatic = enabled
    defaults.set(enabled, forKey: Self.enabledKey)
  }

  func check(manual: Bool, now: Date = Date()) async {
    guard status != .checking, let installed else { return }
    if !manual {
      guard automatic else { return }
      if let previous = defaults.object(forKey: Self.attemptKey) as? Date,
         (0..<86400).contains(now.timeIntervalSince(previous)) { return }
    }
    defaults.set(now, forKey: Self.attemptKey)
    let prior = status
    status = .checking
    do {
      let latest = try await load()
      guard !Task.isCancelled, manual || automatic else { status = prior; return }
      status = latest > installed ? .available(latest) : .current
    } catch {
      status = manual && !Task.isCancelled ? .failed : prior
    }
  }
}
