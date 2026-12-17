import Foundation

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

  var feed: URL { URL(string: "https://github.com/VeryaskinMax/KotLetter/releases/download/v" + name + "/appcast.xml")! }

  func matchesUpdate(displayVersion: String, file: URL?) -> Bool {
    #if arch(arm64)
    let arch = "arm64"
    #else
    let arch = "x86_64"
    #endif
    let archive = "KotLetter-\(name)-\(arch).zip"
    return displayVersion == name && file == feed.deletingLastPathComponent().appendingPathComponent(archive)
  }

  static func < (lhs: Self, rhs: Self) -> Bool {
    lhs.parts.lexicographicallyPrecedes(rhs.parts)
  }
}
