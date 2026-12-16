#if VAULT_TEST && KOTLETTER_VAULT && UI_TEST_HOST
import Foundation
import Security

@main struct VaultUpgrade {
  static func main() {
    do { try run() }
    catch {
      print("FAIL \(error.localizedDescription)")
      exit(1)
    }
  }
  static func run() throws {
    guard CommandLine.arguments.count == 3, let id = UUID(uuidString: CommandLine.arguments[2])
    else { throw Failure("Expected test phase and random fixture ID") }
    let initial = Credentials(imap: Secret(login: "fixture@example.invalid", password: "dummy-imap"),
      smtp: Secret(login: "example.invalid", password: "dummy-smtp"))
    var updated = initial
    updated.grant = MailGrant(provider: .gmail, access: "fixture-access", refresh: "fixture-refresh",
      expires: Date(timeIntervalSince1970: 2_000_000_000))
    switch CommandLine.arguments[1] {
    case "create":
      try Vault.insert(id, initial)
      guard try Vault.load(id) == initial,
        try VaultStore.perform(.insert, id, JSONEncoder().encode(initial)).0 == errSecDuplicateItem,
        try VaultStore.perform(.load, UUID(), nil).0 == errSecItemNotFound,
        try VaultStore.perform(.remove, id, Data([1])).0 == errSecParam
      else { throw Failure("Initial read or key/payload isolation failed") }
      try Vault.update(id, updated)
      print("PASS A: create, read, reject duplicate, unknown UUID, malformed remove, update")
    case "reject":
      do {
        _ = try VaultStore.perform(.load, id, nil)
      } catch let failure as Failure where failure.message.contains("KotLetterVault") {
        print("PASS rejected unauthenticated connection")
        return
      }
      throw Failure("Unexpected reply from an untrusted connection")
    case "verify":
      guard try Vault.load(id) == updated else { throw Failure("Updated data unavailable after upgrade") }
      try Vault.update(id, initial)
      DispatchQueue.concurrentPerform(iterations: 3) { _ in
        precondition((try? Vault.load(id)) == initial)
      }
      try Vault.remove(id)
      guard try VaultStore.perform(.load, id, nil).0 == errSecItemNotFound else {
        throw Failure("Expected removal of test entry")
      }
      print("PASS B: read previous credentials, rotate, 3 concurrent reads, remove, verify absence")
    case "cleanup":
      try Vault.remove(id)
    default: throw Failure("Unexpected phase")
    }
  }
}
#endif
