import Foundation
import Security

private final class VaultService: NSObject, NSXPCListenerDelegate, VaultIPC {
  func listener(_ listener: NSXPCListener, shouldAcceptNewConnection connection: NSXPCConnection) -> Bool {
    guard connection.effectiveUserIdentifier == geteuid() else { return false }
    connection.setCodeSigningRequirement(VaultPolicy.requirement(VaultPolicy.clientID))
    connection.exportedInterface = NSXPCInterface(with: VaultIPC.self)
    connection.exportedObject = self
    connection.resume()
    return true
  }

  func handshake(reply: @escaping (Int) -> Void) { reply(VaultPolicy.version) }

  func request(_ operation: Int, key: NSUUID, payload: Data?, reply: @escaping (Int32, Data?) -> Void) {
    guard let action = VaultOperation(rawValue: operation) else { reply(errSecParam, nil); return }
    let (status, value) = VaultStore.access(action, key as UUID, payload)
    reply(status, value)
  }
}

@main struct KotLetterVault {
  static func main() {
    #if VAULT_TEST
    // Any need for user interaction must fail the isolated upgrade test.
    guard SecKeychainSetUserInteractionAllowed(false) == errSecSuccess else { exit(1) }
    #endif
    let listener = NSXPCListener.service()
    let service = VaultService()
    listener.delegate = service
    withExtendedLifetime(service) { listener.resume() }
  }
}
