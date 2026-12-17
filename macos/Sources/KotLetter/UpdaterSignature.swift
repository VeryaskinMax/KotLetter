import Foundation
import Security

enum UpdaterSignature {
  // Validate the nested code as well as the helper before macOS loads its framework.
  static func valid(_ url: URL, requirement: String) -> Bool {
    var code: SecStaticCode?
    var rule: SecRequirement?
    let checks = SecCSFlags(rawValue: kSecCSStrictValidate | kSecCSCheckNestedCode | kSecCSCheckAllArchitectures)
    guard url.standardizedFileURL == url.resolvingSymlinksInPath(),
          SecStaticCodeCreateWithPath(url as CFURL, [], &code) == errSecSuccess, let code,
          SecRequirementCreateWithString(requirement as CFString, [], &rule) == errSecSuccess, let rule else {
      return false
    }
    return SecStaticCodeCheckValidity(code, checks, rule) == errSecSuccess
  }
}
