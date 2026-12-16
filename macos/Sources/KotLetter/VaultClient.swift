#if KOTLETTER_VAULT
import Foundation

enum VaultStore {
  static func perform(_ operation: VaultOperation, _ id: UUID, _ data: Data?) throws -> (Int32, Data?) {
    let unavailable = Failure(L("couldNotEstablishASecureConnection"))
    let connection = NSXPCConnection(serviceName: VaultPolicy.serviceID)
    connection.remoteObjectInterface = NSXPCInterface(with: VaultIPC.self)
    connection.setCodeSigningRequirement(VaultPolicy.requirement(VaultPolicy.serviceID))
    connection.resume()
    defer { connection.invalidate() }

    // One connection per operation. Authenticate the reply before sending even the UUID.
    // Never replay a write or fall back to the app's Keychain access on a lost reply.
    let proxy = connection.synchronousRemoteObjectProxyWithErrorHandler { _ in }
    guard let service = proxy as? VaultIPC else { throw unavailable }
    var version = 0
    service.handshake { version = $0 }
    guard version == VaultPolicy.version else { throw unavailable }
    var result: (Int32, Data?)?
    service.request(operation.rawValue, key: id as NSUUID, payload: data) { result = ($0, $1) }
    guard let result else { throw unavailable }
    return result
  }
}
#endif
