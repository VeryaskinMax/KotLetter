import Foundation
import Security

enum VaultOperation: Int {
  case load = 1, insert, update, remove
}

// Personal builds compile these calls only into the separately signed XPC service.
// Local ad hoc builds and standalone storage tests have no stable signing identity.
#if !KOTLETTER_VAULT
enum VaultStore {
  #if VAULT_TEST
  private static let service = "ru.kotletter.vault-test.credentials"
  #else
  private static let service = "ru.kotletter.mail.credentials"
  #endif

  #if !VAULT_SERVICE
  static func perform(_ operation: VaultOperation, _ id: UUID, _ data: Data?) throws -> (OSStatus, Data?) {
    access(operation, id, data)
  }
  #endif

  static func access(_ operation: VaultOperation, _ id: UUID, _ data: Data?) -> (OSStatus, Data?) {
    var query: [String: Any] = [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: service,
      kSecAttrAccount as String: id.uuidString,
      kSecAttrSynchronizable as String: false,
    ]
    switch operation {
    case .load:
      guard data == nil else { return (errSecParam, nil) }
      query[kSecReturnData as String] = true
      var result: CFTypeRef?
      let status = SecItemCopyMatching(query as CFDictionary, &result)
      return (status, status == errSecSuccess ? result as? Data : nil)
    case .insert, .update:
      guard let data, !data.isEmpty, data.count <= 1_048_576 else { return (errSecParam, nil) }
      if operation == .insert {
        query[kSecValueData as String] = data
        query[kSecAttrAccessible as String] = kSecAttrAccessibleWhenUnlockedThisDeviceOnly
        return (SecItemAdd(query as CFDictionary, nil), nil)
      }
      let changes = [kSecValueData as String: data]
      return (SecItemUpdate(query as CFDictionary, changes as CFDictionary), nil)
    case .remove:
      guard data == nil else { return (errSecParam, nil) }
      return (SecItemDelete(query as CFDictionary), nil)
    }
  }
}
#endif
