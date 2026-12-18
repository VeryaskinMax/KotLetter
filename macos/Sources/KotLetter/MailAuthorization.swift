import AppKit
import AuthenticationServices
import CryptoKit

// Only the registered public client IDs are included in the application bundle.
extension MailProvider {
  var clientID: String? {
    guard self == .gmail || self == .outlook else { return nil }
    let key = self == .gmail ? "KotLetterGoogleClientID" : "KotLetterMicrosoftClientID"
    return (Bundle.main.object(forInfoDictionaryKey: key) as? String).flatMap { $0.isEmpty ? nil : $0 }
  }
}

@MainActor final class MailAuthorization: NSObject, ASWebAuthenticationPresentationContextProviding {
  private var session: ASWebAuthenticationSession?
  func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
    NSApp.keyWindow ?? NSApp.mainWindow ?? ASPresentationAnchor()
  }
  private static func base64URL(_ data: Data) -> String {
    data.base64EncodedString().replacingOccurrences(of: "+", with: "-")
      .replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "")
  }
  private static func random() throws -> String {
    var bytes = [UInt8](repeating: 0, count: 32)
    guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else {
      throw Failure(L("couldNotStartSecureSignIn"))
    }
    return base64URL(Data(bytes))
  }
  func signIn(_ provider: MailProvider) async throws -> MailGrant {
    guard let id = provider.clientID else { throw Failure(L("providerSignInIsNotRegistered")) }
    let google = provider == .gmail
    let scheme = google ? id.split(separator: ".").reversed().joined(separator: ".") : "ru.kotletter.desktop"
    let redirect = scheme + ":/oauth2redirect"
    let verifier = try Self.random(), state = try Self.random()
    var fields = ["client_id": id, "redirect_uri": redirect, "response_type": "code", "state": state,
      "code_challenge": Self.base64URL(Data(SHA256.hash(data: Data(verifier.utf8)))),
      "code_challenge_method": "S256", "prompt": google ? "consent" : "select_account",
      "scope": google ? "https://mail.google.com/" : "offline_access https://outlook.office.com/IMAP.AccessAsUser.All https://outlook.office.com/SMTP.Send"]
    if google { fields["access_type"] = "offline" }
    var url = URLComponents(string: google ? "https://accounts.google.com/o/oauth2/v2/auth"
      : "https://login.microsoftonline.com/common/oauth2/v2.0/authorize")!
    url.queryItems = fields.map { URLQueryItem(name: $0.key, value: $0.value) }
    let callback: URL = try await withCheckedThrowingContinuation { continuation in
      let session = ASWebAuthenticationSession(url: url.url!, callbackURLScheme: scheme) { callback, _ in
        if let callback { continuation.resume(returning: callback) }
        else { continuation.resume(throwing: Failure(L("signInWasNotCompleted"))) }
      }
      self.session = session
      session.presentationContextProvider = self
      if !session.start() { continuation.resume(throwing: Failure(L("couldNotOpenTheSignIn"))) }
    }
    session = nil
    guard callback.scheme == scheme, callback.host == nil, callback.path == "/oauth2redirect",
      let items = URLComponents(url: callback, resolvingAgainstBaseURL: false)?.queryItems,
      items.first(where: { $0.name == "state" })?.value == state,
      let code = items.first(where: { $0.name == "code" })?.value else {
      throw Failure(L("theProviderDidNotConfirmSign"))
    }
    return try await Self.exchange(provider, fields: ["code": code, "grant_type": "authorization_code",
      "code_verifier": verifier, "redirect_uri": redirect], previous: nil)
  }
  private struct Tokens: Decodable {
    let access_token: String, expires_in: Int
    let refresh_token: String?
  }
  private static func exchange(_ provider: MailProvider, fields: [String: String], previous: String?) async throws -> MailGrant {
    guard let id = provider.clientID else { throw Failure(L("oauthHasNotBeenSetUp")) }
    let url = URL(string: provider == .gmail ? "https://oauth2.googleapis.com/token"
      : "https://login.microsoftonline.com/common/oauth2/v2.0/token")!
    var parts = URLComponents()
    parts.queryItems = (fields.merging(["client_id": id]) { _, b in b }).map { URLQueryItem(name: $0.key, value: $0.value) }
    var request = URLRequest(url: url, timeoutInterval: 30)
    request.httpMethod = "POST"
    request.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
    request.httpBody = Data((parts.percentEncodedQuery ?? "").replacingOccurrences(of: "+", with: "%2B").utf8)
    let session = URLSession(configuration: .ephemeral, delegate: NoTokenRedirect(), delegateQueue: nil)
    defer { session.finishTasksAndInvalidate() }
    guard let (data, response) = try? await session.data(for: request),
      (response as? HTTPURLResponse)?.statusCode == 200,
      let tokens = try? JSONDecoder().decode(Tokens.self, from: data), !tokens.access_token.isEmpty,
      let refresh = tokens.refresh_token ?? previous, !refresh.isEmpty else {
      throw Failure(L("couldNotGetPermissionToAccess"))
    }
    return MailGrant(provider: provider, access: tokens.access_token, refresh: refresh,
      expires: Date().addingTimeInterval(TimeInterval(tokens.expires_in)))
  }
  private static var pending = [UUID: Task<Credentials, Error>]()
  static func credentials(_ stored: Credentials, key: UUID) async throws -> Credentials {
    guard let grant = stored.grant, grant.expires.timeIntervalSinceNow < 120 else { return stored }
    if let task = pending[key] { return try await task.value }
    let task = Task {
      var updated = stored
      updated.grant = try await exchange(grant.provider, fields: ["grant_type":"refresh_token",
        "refresh_token":grant.refresh], previous: grant.refresh)
      try Vault.update(key, updated)
      return updated
    }
    pending[key] = task
    defer { pending.removeValue(forKey: key) }
    return try await task.value
  }
}
private final class NoTokenRedirect: NSObject, URLSessionTaskDelegate {
  func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) { completionHandler(nil) }
}

struct MailServers: Codable, Equatable {
  let profile: UUID
  let imap, smtp: Endpoint

  init(_ p: Profile) {
    profile = p.id
    imap = p.imap
    smtp = p.smtp
  }

  @MainActor static func confirm(_ p: Profile) -> Bool {
    let box = NSAlert()
    box.messageText = L("verifyMailServers")
    box.informativeText = L("verifyServerPrompt", p.address, p.imap.host, String(p.imap.port), p.imap.security,
                            p.smtp.host, String(p.smtp.port), p.smtp.security)
    box.addButton(withTitle: L("keepOffline"))
    box.addButton(withTitle: L("confirmServers"))
    return box.runModal() == .alertSecondButtonReturn
  }
}

extension Credentials {
  // A changed destination invalidates only its own password. A different profile
  // must never inherit either password, even if both servers are identical.
  func editing(_ p: Profile) -> Credentials {
    var value = self
    if grant == nil, let servers {
      if servers.profile != p.id || servers.imap != p.imap { value.imap.password = "" }
      if servers.profile != p.id || servers.smtp != p.smtp { value.smtp.password = "" }
    }
    value.servers = MailServers(p)
    value.recoveryAddress = p.address
    value.recoveryProvider = p.provider
    return value
  }

  func forSave(_ p: Profile) throws -> Credentials {
    guard grant != nil || servers == MailServers(p) else { throw Failure(L("verifyServerOffline")) }
    return self
  }

  func secret(smtp outgoing: Bool, for profile: Profile) throws -> Secret {
    var secret = outgoing ? smtp : imap
    if let grant {
      var expected = profile, empty = Credentials()
      grant.provider.apply(to: &expected, credentials: &empty)
      guard grant.provider == profile.provider, [.gmail, .outlook].contains(grant.provider),
        (outgoing ? expected.smtp : expected.imap) == (outgoing ? profile.smtp : profile.imap)
      else { throw Failure(L("theServerSettingsDoNotMatch")) }
      secret.bearer = true; secret.password = grant.access
    } else {
      guard let servers, servers.profile == profile.id,
            (outgoing ? servers.smtp : servers.imap) == (outgoing ? profile.smtp : profile.imap),
            secret.bearer != true else { throw Failure(L("verifyServerOffline")) }
    }
    return secret
  }
}
