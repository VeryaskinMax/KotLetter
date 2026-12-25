import AppKit
import CoreImage

// This type controls the wire format. Profile, Credentials and Preferences
// must never be encoded directly into a packet sent to another device.
struct AndroidTransfer: Encodable {
  struct Selection {
    var settings = true
    var omittedProfiles = Set<UUID>()
    var passwords = Set<UUID>()
    var omittedFolders = Set<UUID>()
    var omittedRules = Set<UUID>()
    var omittedSources: [UUID: Set<String>] = [:]
    var omittedConditions: [UUID: Set<UUID>] = [:]
    var omittedBlocked = Set<UUID>()
  }

  struct Settings: Encodable {
    let language, theme, accent, images: String
    let scale, intervalSeconds: Int
    let grouped, logos, notifications: Bool

    init(_ p: Preferences, language: AppLanguage) {
      self.language = language.rawValue
      theme = (p.theme ?? .light).rawValue
      accent = p.accent == "Зелёный" ? "green" : p.accent == "Оранжевый" ? "orange" : "blue"
      // Desktop uses separate font sizes. Use its 14 pt message default as 100%.
      scale = Int((min(22, max(11, p.message)) * 100 / 14).rounded())
      intervalSeconds = p.checkInterval.rawValue
      grouped = p.grouped
      images = p.imageLoading.rawValue
      logos = p.downloadSenderLogos == true
      notifications = p.instantMail
    }
  }

  struct Server: Encodable {
    let host, security, login: String
    let port: Int

    init(_ endpoint: Endpoint, login: String) {
      host = endpoint.host
      security = endpoint.security
      self.login = login
      port = endpoint.port
    }
  }

  struct Mapping: Encodable {
    let remote, local, delimiter: String
    let selected: Bool
  }

  struct Condition: Encodable {
    let name, field, op, value, target: String
    let enabled: Bool
  }

  struct Account: Encodable {
    let ref, name, address, provider, auth: String
    let imap, smtp: Server
    let samePassword, paused, mirrorFolders: Bool
    let folders: [Mapping]?
    let rules: [Condition]?
    let blocked: [String]?
    let signature: AndroidSignature?
  }

  let version = 1
  let settings: Settings?
  let profiles: [Account]
  // Only the short references leave this process. Local identifiers, Keychain
  // keys and the original binding never form part of the settings document.
  private enum CodingKeys: String, CodingKey { case version, settings, profiles, passwordRefs }
  let passwordRefs: [String]?
  private let bindings: [String: Binding]
  private struct Binding {
    let id, key: UUID
    let servers: MailServers
    let account: Account
  }

  init(preferences: Preferences, language: AppLanguage, selection: Selection,
       folders: [UUID: [Folder]], credentials: (Profile) throws -> Credentials) throws {
    settings = selection.settings ? Settings(preferences, language: language) : nil
    var result: [Account] = []
    var offers = [String: Binding]()
    for p in preferences.profiles where !selection.omittedProfiles.contains(p.id) {
      var sources: [Mapping]?
      if !selection.omittedFolders.contains(p.id) {
        guard let all = folders[p.id], all.contains(where: { $0.Remote == "INBOX" && $0.Selected }) else {
          throw Failure(L("transferMissingFolders"))
        }
        sources = all.filter {
          $0.Selectable && ($0.Remote == "INBOX" || selection.omittedSources[p.id]?.contains($0.Remote) != true)
        }.map { Mapping(remote: $0.Remote, local: $0.Local, delimiter: $0.Delimiter, selected: $0.Selected) }
      }
      var conditions: [Condition]?
      if !selection.omittedRules.contains(p.id) {
        conditions = p.rules.filter { selection.omittedConditions[p.id]?.contains($0.id) != true }.map {
          Condition(name: $0.name, field: $0.field, op: $0.op, value: $0.value, target: $0.target, enabled: $0.enabled)
        }
      }
      // No credential migration, authorisation grant refresh or password writes.
      // A locked vault or unmatched binding leaves login entry to the phone.
      let saved = try? credentials(p)
      let bound = saved?.servers == MailServers(p)
      let oauth = saved?.grant != nil || saved?.imap.bearer == true || saved?.smtp.bearer == true
      let shared = bound && !oauth && saved?.imap.password.isEmpty == false && saved.map { $0.imap.password.utf8.elementsEqual($0.smtp.password.utf8) } == true
      result.append(Account(
        ref: "p\(result.count + 1)", name: p.name, address: p.address, provider: (p.provider ?? .custom).rawValue,
        auth: oauth ? "oauth" : "password",
        imap: Server(p.imap, login: bound ? saved?.imap.login ?? "" : ""),
        smtp: Server(p.smtp, login: bound ? saved?.smtp.login ?? "" : ""),
        samePassword: shared, paused: p.syncPaused == true || p.awaitingRecoveryResume == true,
        mirrorFolders: p.mirrorFolderOperations == true, folders: sources, rules: conditions,
        blocked: selection.omittedBlocked.contains(p.id) ? nil : p.blocked,
        signature: p.signature.map(AndroidSignature.init)))
      if selection.passwords.contains(p.id), let account = result.last {
        guard let saved, Self.eligible(p, saved), result.count <= 64 else {
          throw Failure(L("transferPasswordUnavailable"))
        }
        offers[account.ref] = Binding(id: p.id, key: p.key, servers: MailServers(p), account: account)
      }
    }
    guard settings != nil || !result.isEmpty else { throw Failure(L("transferEmpty")) }
    profiles = result
    bindings = offers
    passwordRefs = offers.isEmpty ? nil : result.map(\.ref).filter { offers[$0] != nil }
  }

  private static func eligible(_ p: Profile, _ saved: Credentials) -> Bool {
    p.configured && p.needsSignIn != true && p.provider != .outlook &&
      saved.servers == MailServers(p) && saved.grant == nil &&
      p.imap.valid && p.smtp.valid && p.imap.security == "TLS" &&
      ["TLS", "STARTTLS"].contains(p.smtp.security) &&
      (p.mailboxDigest == nil || p.acceptsReplacement(login: saved.imap.login)) &&
      [saved.imap, saved.smtp].allSatisfy {
        $0.bearer != true && !$0.login.isEmpty && (1...4096).contains($0.password.utf8.count)
      }
  }

  func requested(_ refs: [String]) throws -> [Account] {
    guard !refs.isEmpty, refs.count <= bindings.count, Set(refs).count == refs.count else {
      throw Failure(L("transferFailed"))
    }
    return try refs.map {
      guard let binding = bindings[$0] else { throw Failure(L("transferFailed")) }
      return binding.account
    }
  }

  // Called only after local authentication. Look up each item again so an
  // edit, sign-out or changed server invalidates the pending approval.
  func passwordFrame(_ refs: [String], profiles current: [Profile],
                     credentials: (Profile) throws -> Credentials) throws -> Data {
    var frame = Data(count: 4)
    do {
      for account in try requested(refs) {
        guard let binding = bindings[account.ref],
              let p = current.first(where: { $0.id == binding.id }), p.key == binding.key,
              p.address == account.address, MailServers(p) == binding.servers,
              (p.provider ?? .custom).rawValue == account.provider,
              let saved = try? credentials(p), Self.eligible(p, saved),
              saved.imap.login.utf8.elementsEqual(account.imap.login.utf8),
              saved.smtp.login.utf8.elementsEqual(account.smtp.login.utf8),
              saved.imap.password.utf8.elementsEqual(saved.smtp.password.utf8) == account.samePassword
        else { throw Failure(L("transferChanged")) }
        for value in [account.ref, saved.imap.password, saved.smtp.password] {
          var size = UInt16(value.utf8.count).bigEndian
          withUnsafeBytes(of: &size) { frame.append(contentsOf: $0) }
          frame.append(contentsOf: value.utf8)
        }
      }
      var length = UInt32(frame.count - 4).bigEndian
      withUnsafeBytes(of: &length) { frame.replaceSubrange(0..<4, with: $0) }
      return frame
    } catch {
      frame.resetBytes(in: 0..<frame.count)
      throw error
    }
  }

  func encoded() throws -> Data {
    let encoder = JSONEncoder()
    encoder.outputFormatting = .sortedKeys
    let data = try encoder.encode(self)
    guard data.count <= 2 * 1024 * 1024 else { throw Failure(L("transferTooLarge")) }
    return data
  }

  static func qr(_ value: String) -> CGImage? {
    guard value.hasPrefix("KotLetterTransfer:1:"), value.utf8.count < 1024,
          let code = CIFilter(name: "CIQRCodeGenerator", parameters: [
            "inputMessage": Data(value.utf8), "inputCorrectionLevel": "M"
          ])?.outputImage else { return nil }
    let bounds = code.extent.insetBy(dx: -4, dy: -4)
    let white = CIImage(color: .white).cropped(to: bounds)
    let image = code.composited(over: white).transformed(by: CGAffineTransform(scaleX: 8, y: 8))
    return CIContext().createCGImage(image, from: image.extent)
  }
}

// Only text and one formatting byte per UTF-16 unit cross the wire. A local
// parser never renders the desktop HTML or retrieves an embedded resource.
struct AndroidSignature: Encodable {
  let text, styles: String
  let simplified: Bool

  init(_ source: MailSignature) {
    text = source.text
    guard !source.html.isEmpty else { styles = ""; simplified = false; return }
    let reader = SignatureReader()
    if text.utf16.count <= 4096, source.html.utf8.count <= 128 * 1024,
       reader.read(source.html), reader.plain.utf16.elementsEqual(text.utf16) {
      styles = reader.codes.allSatisfy { $0 == 0x100 } ? "" : String(decoding: reader.codes, as: UTF16.self)
      simplified = reader.simplified
    } else {
      styles = ""
      simplified = true
    }
  }
}

private final class SignatureReader: NSObject, XMLParserDelegate {
  var plain = ""
  var codes: [UInt16] = []
  var simplified = false
  private var stack = [UInt16(0x100)]

  func read(_ html: String) -> Bool {
    guard !html.contains("<!"), !html.contains("<?") else { return false }
    let body = html.replacingOccurrences(of: "<br>", with: "<br/>")
      .replacingOccurrences(of: "&nbsp;", with: "&#160;")
    let parser = XMLParser(data: Data(("<root>" + body + "</root>").utf8))
    parser.shouldResolveExternalEntities = false
    parser.externalEntityResolvingPolicy = .never
    parser.delegate = self
    return parser.parse()
  }

  func parser(_ parser: XMLParser, foundCharacters string: String) {
    plain.append(string)
    codes.append(contentsOf: repeatElement(stack.last!, count: string.utf16.count))
  }

  func parser(_ parser: XMLParser, didStartElement elementName: String, namespaceURI: String?,
              qualifiedName: String?, attributes: [String: String]) {
    var mask = stack.last!
    switch elementName.lowercased() {
    case "b", "strong": mask |= 1
    case "i", "em": mask |= 2
    case "u": mask |= 4
    case "s", "strike", "del": mask |= 8
    case "br": self.parser(parser, foundCharacters: "\n")
    case "div", "p":
      if !plain.isEmpty && !plain.hasSuffix("\n") { self.parser(parser, foundCharacters: "\n") }
    case "root", "span": break
    default: simplified = true
    }
    if attributes.keys.contains(where: { $0 != "style" }) { simplified = true }
    for style in (attributes["style"] ?? "").lowercased().split(separator: ";") {
      switch style.filter({ !$0.isWhitespace }) {
      case "font-weight:bold", "font-weight:700": mask |= 1
      case "font-style:italic": mask |= 2
      case "text-decoration:underline", "text-decoration-line:underline": mask |= 4
      case "text-decoration:line-through", "text-decoration-line:line-through": mask |= 8
      case "font-size:12px": mask = (mask & ~0x30) | 0x10
      case "font-size:18px": mask = (mask & ~0x30) | 0x20
      case "font-size:22px": mask = (mask & ~0x30) | 0x30
      case "color:#315fe8", "color:rgb(49,95,232)": mask = (mask & ~0xc0) | 0x40
      case "color:#16845d", "color:rgb(22,132,93)": mask = (mask & ~0xc0) | 0x80
      case "color:#ce3541", "color:rgb(206,53,65)": mask = (mask & ~0xc0) | 0xc0
      default: simplified = true
      }
    }
    stack.append(mask)
  }

  func parser(_ parser: XMLParser, didEndElement elementName: String, namespaceURI: String?, qualifiedName: String?) {
    stack.removeLast()
  }
}
