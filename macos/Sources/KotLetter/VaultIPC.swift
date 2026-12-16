#if KOTLETTER_VAULT || VAULT_SERVICE
import Foundation

// Only UUIDs can select a record. The service and account format live in the service binary.
@objc(KotLetterVaultProtocol) protocol VaultIPC {
  func handshake(reply: @escaping (Int) -> Void)
  func request(_ operation: Int, key: NSUUID, payload: Data?, reply: @escaping (Int32, Data?) -> Void)
}

enum VaultPolicy {
  #if VAULT_TEST
  static let clientID = "ru.kotletter.vault-test"
  #else
  static let clientID = "ru.kotletter.desktop"
  #endif
  static let serviceID = clientID + ".KotLetterVault"
  static let version = 1

  // The validated fingerprint is compiled into both peers, never read from a runtime preference.
  static func requirement(_ identifier: String) -> String {
    "identifier \"\(identifier)\" and certificate leaf = H\"\(vaultSigningLeaf)\""
  }
}
#endif
