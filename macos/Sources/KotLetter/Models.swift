import Darwin
import Foundation
import Security
import SwiftUI

struct Failure: LocalizedError {
  let message: String
  let diagnostic: SyncDiagnostic?
  init(_ message: String, diagnostic: SyncDiagnostic? = nil) {
    self.message = message
    self.diagnostic = diagnostic
  }
  var errorDescription: String? { message }
}

// Only known codes can cross from the mail worker into the diagnostic log.
// Ignore unknown fields and malformed metadata without dropping the actual result.
struct SyncDiagnostic: Codable, Sendable {
  enum Stage: String, Codable { case sync, storage, connect, login, folders, snapshot, fetch, decode, idle, worker }
  enum Command: String, Codable {
    case CONNECT, STARTTLS, LOGIN, AUTHENTICATE, CAPABILITY, EXAMINE, UID_SEARCH_ALL
    case UID_SEARCH_UNSEEN, UID_SEARCH_FLAGGED, LIST, STATUS, UID_FETCH, IDLE
    case DNS, DIAL, TLS, GREETING, UID_FETCH_FLAGS, UID_FETCH_DATES, LOGOUT, RETRY_WAIT
    case FILE_SENT, DRAFTS, PREPARE, DOWNLOAD, FOLDER, FLUSH
  }
  enum Reason: String, Codable {
    case unknown, timeout, disconnected, unavailable, limit, session, denied, authentication, tls
    case connection, credentials, sqlite, disk_full, invalid_response, imap_no, imap_bad, worker_exit
  }
  enum Folder: String, Codable { case inbox, sent, trash, spam, drafts, custom }
  enum Status: String, Codable { case NO, BAD, BYE }
  enum State: String, Codable { case selected, authenticated, unauthenticated, logout }
  enum Transport: String, Codable { case eof, truncated, reset, broken_pipe, timeout, closed, other }
  enum Closure: String, Codable { case tcpEOF, tlsNotify }
  enum Phase: String, Codable { case before, command, handshake, listening, renewal }
  enum Code: String, Codable {
    case UNAVAILABLE, LIMIT, OVERQUOTA, NOPERM, AUTHORIZATIONFAILED, AUTHENTICATIONFAILED, EXPIRED, BADCHARSET
  }
  let stage: Stage
  let reason: Reason
  var command: Command?
  var folder: Folder?
  var status: Status?
  var code: Code?
  var attempt: Int?
  var state: State?
  var transport: Transport?
  var closure: Closure?
  var phase: Phase?
  var commandMs: Int?
  // Set by the desktop IDLE scheduler only, never populated by the worker.
  var retryDelaySeconds: Int?

  init(stage: Stage, reason: Reason) {
    self.stage = stage
    self.reason = reason
  }
  init(from decoder: Decoder) throws {
    let c = try? decoder.container(keyedBy: CodingKeys.self)
    stage = (try? c?.decode(Stage.self, forKey: .stage)) ?? .sync
    reason = (try? c?.decode(Reason.self, forKey: .reason)) ?? .unknown
    command = try? c?.decode(Command.self, forKey: .command)
    folder = try? c?.decode(Folder.self, forKey: .folder)
    status = try? c?.decode(Status.self, forKey: .status)
    code = try? c?.decode(Code.self, forKey: .code)
    state = try? c?.decode(State.self, forKey: .state)
    transport = try? c?.decode(Transport.self, forKey: .transport)
    closure = try? c?.decode(Closure.self, forKey: .closure)
    phase = try? c?.decode(Phase.self, forKey: .phase)
    if let n = try? c?.decode(Int.self, forKey: .commandMs), (0...86_400_000).contains(n) { commandMs = n }
    if let n = try? c?.decode(Int.self, forKey: .attempt), (1...100).contains(n) { attempt = n }
  }
}

struct Endpoint: Codable, Equatable {
  var host = ""
  var port: Int
  var security = "TLS"
  var valid: Bool {
    !host.isEmpty
      && host.rangeOfCharacter(
        from: CharacterSet(charactersIn: "/@?#\\").union(.whitespacesAndNewlines)) == nil
      && (1...65535).contains(port)
  }
}
struct Secret: Codable, Equatable {
  var bearer: Bool?
  var login = ""
  var password = ""
}
struct Credentials: Codable, Equatable {
  var grant: MailGrant?
  var imap = Secret()
  var smtp = Secret()
}
struct Rule: Codable, Identifiable {
  var id = UUID()
  var name = ""
  var field = "sender"
  var op = "contains"
  var value = ""
  var target = "Входящие"
  var enabled = true
}
struct FolderPlacement: Codable {
  let parent: String?
  let index: Int
}

struct MailSignature: Codable {
  var text: String
  var html: String
  var hasContent: Bool { !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || html.contains("<img ") }
  var block: String { "<div class='kotletter-signature'>" + html + "</div>" }
}

struct Profile: Codable, Identifiable {
  var provider: MailProvider?
  var localFolderIDs: [String]?
  var removedFolders: [String]?
  var pendingFolderRemoval: FolderRemoval?
  var mirrorFolderOperations: Bool?
  var syncPaused: Bool?
  var imageSenders: [String]?
  var signature: MailSignature?
  var folderNames: [String: String]?
  var folderLayout: [String: FolderPlacement]?
  var id = UUID()
  var name = ""
  var address = ""
  var key = UUID()
  var imap = Endpoint(port: 993)
  var smtp = Endpoint(port: 465)
  var configured = false
  var rules: [Rule] = []
  var blocked: [String] = []
}
extension Profile {
  var displayName: String {
    let title = name.trimmingCharacters(in: .whitespacesAndNewlines)
    return title.isEmpty ? address : title
  }
}
let systemFolders = ["Входящие", "Отправленные", "Черновики", "Спам", "Корзина"]
enum InterfaceTheme: String, Codable {
  case light, dark
}
enum MailCheckInterval: Int, CaseIterable, Codable {
  case tenSeconds = 10, thirtySeconds = 30, oneMinute = 60, threeMinutes = 180
  case fiveMinutes = 300, tenMinutes = 600, fifteenMinutes = 900, thirtyMinutes = 1800, oneHour = 3600

  var title: String {
    if self == .oneHour { return L("interval.hour") }
    return rawValue < 60 ? L("interval.seconds", rawValue) : L("interval.minutes", rawValue / 60)
  }

  static func fromLegacy(minutes: Int?) -> Self {
    guard let minutes, minutes > 0 else { return .tenSeconds }
    return allCases.first { $0.rawValue / 60 >= minutes } ?? .oneHour
  }
}
enum ImageLoading: String, Codable, CaseIterable {
  case always, ask, never

  var title: String {
    switch self {
    case .always: return L("alwaysLoadImages")
    case .ask: return L("loadOnRequest")
    case .never: return L("neverLoadImages")
    }
  }
}
struct Preferences: Codable {
  // Read the legacy shared flag once for profiles that predate individual settings.
  var mirrorFolderOperations: Bool?
  var listWidthFraction: Double?
  var sidebarWidth: Double?
  var theme: InterfaceTheme?
  var profiles: [Profile] = []
  private var minutes: Int?  // Earlier versions stored whole minutes.
  private var checkIntervalSeconds: MailCheckInterval?
  private var inboxNotifications: Bool?
  private var externalImageMode: ImageLoading?
  var imageLoading: ImageLoading {
    get { externalImageMode ?? .ask }
    set { externalImageMode = newValue }
  }
  var instantMail: Bool {
    get { inboxNotifications ?? true }
    set { inboxNotifications = newValue }
  }
  var checkInterval: MailCheckInterval {
    get { checkIntervalSeconds ?? .fromLegacy(minutes: minutes) }
    set { checkIntervalSeconds = newValue; minutes = nil }
  }
  var size = 100
  private var relatedBatchSize: Int?
  var relatedSize: Int {
    get { if let n = relatedBatchSize, n > 0 { return n }; return 20 }
    set { relatedBatchSize = newValue }
  }
  var grouped = false
  var accent = "Синий"
  var sidebar = 13.0
  var list = 13.0
  var message = 14.0
}
struct FolderRemoval: Codable, Identifiable {
  var id = UUID()
  let path: String
  let paths: [String]
  let boxes: [Folder]
  let target: String
  let mirror: Bool
}
struct Folder: Codable, Identifiable, Equatable {
  var Remote, Local, Delimiter: String
  var Selectable, Selected: Bool
  var id: String { Remote }
}
struct Attachment: Codable, Hashable {
  var Name, Key: String
  var Media: String?
}
struct Letter: Decodable, Identifiable, Equatable {
  let ID: Int64
  let Sender, Address, Subject, To, CC, MessageID: String
  var Body: String
  var BodyDeferred: Bool?
  var Flagged: Bool?
  var FromSent: Bool?
  var LocalFolder: String?
  var ParentID: String?
  var replyParent: String? {
    if let parent = ParentID, !parent.isEmpty { return parent }
    return Refs?.last
  }
  var topic: String {
    let title = Subject.replacingOccurrences(
      of: #"^(?:re:\s*)+"#, with: "", options: [.regularExpression, .caseInsensitive]
    ).trimmingCharacters(in: .whitespacesAndNewlines)
    return title.isEmpty ? L("noSubject") : title
  }
  var displaySubject: String {
    if replyParent != nil || Subject.range(of: #"^re:\s*"#, options: [.regularExpression, .caseInsensitive]) != nil {
      return "Re: " + topic
    }
    return Subject.isEmpty ? L("noSubjectLabel") : Subject
  }
  var displayedBody: String {
    guard let warning = Warning, Body == warning + WorkerText.sourceAttached else { return Body }
    return WorkerText.localized(warning) + WorkerText.localized(WorkerText.sourceAttached)
  }
  var snippet: String {
    // Collapsed replies can contain the entire quoted conversation.
    var text = ""
    var space = false
    var remaining = 150
    for character in displayedBody {
      if character.isWhitespace { space = !text.isEmpty; continue }
      if space {
        text.append(" ")
        space = false
        remaining -= 1
        if remaining == 0 { break }
      }
      text.append(character)
      remaining -= 1
      if remaining == 0 { break }
    }
    return text.isEmpty ? L("noMessageText") : text
  }
  let Refs: [String]?
  var Files: [Attachment]?, Tags: [String]?
  let Date: Int64, Count: Int
  var Seen: Bool
  var HTML: String?
  let Warning: String?
  let Version: Int?
  let ExternalImages: Bool?
  var Members: [Int64]? = nil
  var ThreadMembers: [Int64]? = nil
  var selectionIDs: [Int64] { ThreadMembers ?? memberIDs }
  var Recipients: [String]? = nil
  var Copies: [String]? = nil
  var HasFiles: Bool? = nil
  var memberIDs: [Int64] { Members ?? [self.ID] }
  var id: Int64 { self.ID }
}
struct MailPage: Decodable {
  var localStart, localCount: Int?
  var removedSelection: [Int64]?
  var remaining: Int?
  var mailCount: Int?
  var items: [Letter]
  var total: Int
}
struct MailboxCheckpoint: Codable {
  let Valid, Next, Count: UInt32
  let Digest: String
}
struct InboxCursor: Codable {
  let Valid, Next, Count: UInt32
}
struct RuleMoveBatch: Codable {
  let Target: String
  let Total: Int
  let Pending: [Int64]
}
struct RuleMoveProgress: Codable, Equatable {
  let Moved, Total: Int
  var Updated = 0, UpdateTotal = 0
}
enum RuleMoveStatus: Equatable {
  case waiting, counting, connecting(RuleMoveProgress), retrying, running(RuleMoveProgress), finished(Int)
}
// Ignore malformed timing data without losing the sync result. Only typed
// categories and bounded numbers can reach the diagnostic log.
struct SyncTimings: Codable, Sendable {
  struct Row: Codable, Sendable {
    let command: SyncDiagnostic.Command
    let folder: SyncDiagnostic.Folder?
    let index, count, totalMs, maxMs: Int
  }
  let rows: [Row]

  init(from decoder: Decoder) throws {
    guard let values = try? decoder.unkeyedContainer(), let count = values.count, count <= 512,
          let decoded = try? [Row](from: decoder),
          decoded.allSatisfy({ (0...512).contains($0.index) && (1...1_000_000).contains($0.count)
            && (0...86_400_000).contains($0.totalMs) && (0...$0.totalMs).contains($0.maxMs) })
    else { rows = []; return }
    rows = decoded
  }
  func encode(to encoder: Encoder) throws { try rows.encode(to: encoder) }
}

struct ProgressEvent: Codable {
  var Timings: SyncTimings?
  var Skipped: Int?
  var DraftIssue: String?
  var Move: RuleMoveProgress?
  var Inbox: InboxCursor?
  var InboxReady: Bool?
  var InboxChanged: Bool?
  var Unchanged: Bool?
  var Checkpoints: [String: MailboxCheckpoint]?
  var Status: String?
  var Loaded, Total, Processed: Int
  var Counted: Bool
  var Folder: String
  var loadedDescription: String {
    if Counted && Loaded == Total && (Skipped ?? 0) == 0 { return L("allMessagesDownloaded") }
    return Counted ? L("downloadedOf", Loaded, Total) : L("downloaded", Loaded)
  }
}
struct Draft: Codable, Equatable {
  // Keep the entire audience out of To, even when an older build reopens a draft.
  var mailing: MailingOptions?
  var forwardSource: Int64?
  var filenames: [String: String]?
  var from = ""
  var to = ""
  var cc = ""
  var subject = ""
  var body = ""
  var html = ""
  var parent = ""
  var refs: [String] = []
  var paths: [String] = []
}
extension Draft {
  mutating func appendSignature(_ signature: MailSignature?) {
    guard let signature, signature.hasContent else { return }
    // Always leave an editable line between the quoted passage and the signature.
    html += "<div><br></div>" + signature.block
    body += "\n\n" + signature.text
  }
  mutating func replaceAutomaticSignature(_ old: MailSignature?, with new: MailSignature?) {
    if let old, old.hasContent {
      // WebKit normalizes quotes around the class attribute on the first edit.
      let rendered = "<div class=\"kotletter-signature\">" + old.html + "</div>"
      guard let suffix = [old.block, rendered].first(where: { html.hasSuffix($0) }),
            body.hasSuffix(old.text) else { return } // A manually edited or removed signature belongs to the user.
      html.removeLast(suffix.count)
      body.removeLast(old.text.count)
      if let new, new.hasContent {
        html += new.block
        body += new.text
      } else {
        if body.hasSuffix("\n") { body.removeLast() }
        if html == "<div><br></div>" && (body.isEmpty || body == "\n") { html = ""; body = "" }
      }
    } else if let new, new.hasContent, !html.contains("kotletter-signature") {
      if html.isEmpty && body.isEmpty { appendSignature(new); return }
      if html.isEmpty {
        html = "<div>" + body.replacingOccurrences(of: "&", with: "&amp;")
          .replacingOccurrences(of: "<", with: "&lt;").replacingOccurrences(of: "\n", with: "<br>") + "</div>"
      }
      html += new.block
      body += "\n" + new.text
    }
  }
  mutating func appendQuote(_ quote: String) {
    func escaped(_ value: String) -> String {
      value.replacingOccurrences(of: "&", with: "&amp;")
        .replacingOccurrences(of: "<", with: "&lt;")
        .replacingOccurrences(of: ">", with: "&gt;")
        .replacingOccurrences(of: "\n", with: "<br>")
    }
    if html.isEmpty && !body.isEmpty { html = "<div>" + escaped(body) + "</div>" }
    let block = "<blockquote>" + escaped(quote) + "</blockquote><div><br></div>"
    if let end = html.range(of: "</body>", options: [.caseInsensitive, .backwards]) {
      html.insert(contentsOf: block, at: end.lowerBound)
    } else {
      html += block
    }
    let lines = quote.components(separatedBy: .newlines).map { "> " + $0 }
    body += (body.isEmpty ? "" : "\n\n") + lines.joined(separator: "\n") + "\n\n"
  }
}
struct TrashItem: Codable {
  let ID: Int64
  let Remote: String
  let Valid, UID: UInt32
}
struct Request: Encodable {
  var draftOwner: String?
  var draftTimes: [Int64]?
  var recipients: [MailingRecipient]?
  var move: RuleMoveBatch?
  struct RelatedCursor: Encodable {
    let date, id: Int64
  }
  var before: RelatedCursor?
  var checkpoints: [String: MailboxCheckpoint]?
  var inbox: InboxCursor?
  var inboxOnly = false
  var measureSync: Bool?
  var backgroundPoll = false
  var retrySkipped = false
  var compactThread = false
  var importantOnly = false
  var unreadOnly = false
  var allFolders = false
  var flagged = false
  var mirror = false
  var keepFolders: [String] = []
  var discardFolders: [String] = []
  var localOnly: [String] = []
  var paths: [String] = []
  var initial = false
  var trash: [TrashItem] = []
  var labels: [String] = []
  var action: String
  var addresses: [String] = []
  var ids: [Int64] = []
  var seen = true
  var root = ""
  var attachments = ""
  var profile = ""
  var endpoint: Endpoint?
  var secret: Secret?
  var rules: [Rule] = []
  var blocked: [String] = []
  var folders: [Folder] = []
  var folder = ""
  var query = ""
  var tag = ""
  var name = ""
  var target = ""
  var id: Int64 = 0
  var size = 100
  var pageCount = 1
  var localDraftCount = 0
  var window = 0
  var page = 1
  var group = false
  var draft: Draft?
  var draftKey: String?
  var draftDigest: String?
}
enum Vault {
  static func load(_ id: UUID) throws -> Credentials {
    let (status, data) = try VaultStore.perform(.load, id, nil)
    guard status == errSecSuccess, let data,
      let value = try? JSONDecoder().decode(Credentials.self, from: data)
    else { throw Failure(L("couldNotReadAccountCredentialsFrom")) }
    return value
  }
  static func insert(_ id: UUID, _ value: Credentials) throws {
    guard try VaultStore.perform(.insert, id, JSONEncoder().encode(value)).0 == errSecSuccess else {
      throw Failure(L("couldNotSaveCredentialsInKeychain"))
    }
  }
  static func update(_ id: UUID, _ value: Credentials) throws {
    guard try VaultStore.perform(.update, id, JSONEncoder().encode(value)).0 == errSecSuccess else {
      throw Failure(L("couldNotUpdateAuthorizationInKeychain"))
    }
  }
  static func remove(_ id: UUID) throws {
    let status = try VaultStore.perform(.remove, id, nil).0
    guard status == errSecSuccess || status == errSecItemNotFound else {
      throw Failure(L("couldNotDeleteTheKeychainEntry"))
    }
  }
}
struct Locations {
  let root, attachments: URL
  var settings: URL { root.appendingPathComponent("settings") }
  var config: URL { settings.appendingPathComponent("preferences.json") }
  static var current: Self {
    let saved = UserDefaults.standard.dictionary(forKey: "StorageLocations") as? [String: String]
    let base = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(
      ".config/kotletter")
    let root = saved?["root"].map { URL(fileURLWithPath: $0) } ?? base
    return Self(
      root: root,
      attachments: saved?["attachments"].map { URL(fileURLWithPath: $0) }
        ?? root.appendingPathComponent("attachments"))
  }
  func prepare() throws {
    for dir in [settings, root.appendingPathComponent("mail"), attachments] {
      try FileManager.default.createDirectory(
        at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
      guard FileManager.default.isWritableFile(atPath: dir.path) else {
        throw Failure(L("cannotAccessTheSelectedFolder"))
      }
    }
  }
  func read() throws -> Preferences {
    try prepare()
    if !FileManager.default.fileExists(atPath: config.path) { return Preferences() }
    return try Self.decodePreferences(Data(contentsOf: config))
  }
  static func decodePreferences(_ data: Data) throws -> Preferences {
    var prefs = try JSONDecoder().decode(Preferences.self, from: data)
    guard Set(prefs.profiles.map(\.id)).count == prefs.profiles.count else {
      throw Failure(L("duplicateProfileIDsInTheSettings"))
    }
    if let legacy = prefs.mirrorFolderOperations {
      for index in prefs.profiles.indices where prefs.profiles[index].mirrorFolderOperations == nil {
        prefs.profiles[index].mirrorFolderOperations = legacy
      }
      prefs.mirrorFolderOperations = nil
    }
    return prefs
  }
  func save(_ value: Preferences) throws {
    do { try JSONEncoder().encode(value).write(to: config, options: .atomic) }
    catch let error as CocoaError where error.code == .fileWriteOutOfSpace {
      throw Failure(L("thereIsNotEnoughDiskSpace"))
    }
  }
  // A copy must finish before the single pointer to the active tree changes.
  func relocated(to parent: URL, filesOnly: Bool, defaults: UserDefaults = .standard) throws -> Self
  {
    let fm = FileManager.default
    let dest = parent.resolvingSymlinksInPath().appendingPathComponent(
      filesOnly ? "KotLetter Attachments" : "KotLetter")
    let source = filesOnly ? attachments : root
    for managed in [root, attachments] {
      let path = managed.resolvingSymlinksInPath().standardizedFileURL.path
      guard dest.path != path && !dest.path.hasPrefix(path + "/") else {
        throw Failure(L("chooseAFolderOutsideTheCurrent"))
      }
    }
    guard mkdir(dest.path, 0o700) == 0 else {
      throw Failure(
        L("chooseAWritableLocationWithoutAn") + dest.lastPathComponent + ".")
    }
    let oldDefault =
      root.appendingPathComponent("attachments").standardizedFileURL.path
      == attachments.standardizedFileURL.path
    let next = Locations(
      root: filesOnly ? root : dest,
      attachments: filesOnly
        ? dest : (oldDefault ? dest.appendingPathComponent("attachments") : attachments))
    do {
      let names =
        filesOnly
        ? try fm.contentsOfDirectory(atPath: source.path)
        : ["settings", "mail"] + (oldDefault ? ["attachments"] : [])
      for name in names {
        try fm.copyItem(
          at: source.appendingPathComponent(name), to: dest.appendingPathComponent(name))
      }
      try next.prepare()
      _ = try next.read()
    } catch {
      try? fm.removeItem(at: dest)
      throw error
    }
    defaults.set(
      ["root": next.root.path, "attachments": next.attachments.path], forKey: "StorageLocations")
    return next
  }
}

// The Command Line Tools include the State property wrapper but do not ship
// Xcode's SwiftUIMacros plug-in. Select the property-wrapper overload explicitly.
typealias ViewState<Value> = SwiftUI.State<Value>

enum MailProvider: String, Codable, CaseIterable {
  case yandex, gmail, outlook, mail, icloud, custom

  var title: String {
    switch self {
    case .yandex: return L("yandexMail")
    case .gmail: return "Gmail"
    case .outlook: return "Outlook.com"
    case .mail: return L("mailRu")
    case .icloud: return "iCloud Mail"
    case .custom: return L("customIMAPSMTP")
    }
  }
  var domains: [String] {
    switch self {
    case .yandex: return ["yandex.ru", "ya.ru", "yandex.com", "yandex.kz", "yandex.by"]
    case .gmail: return ["gmail.com", "googlemail.com"]
    case .outlook: return ["outlook.com", "hotmail.com", "live.com", "msn.com"]
    case .mail: return ["mail.ru", "inbox.ru", "list.ru", "bk.ru", "internet.ru"]
    case .icloud: return ["icloud.com", "me.com", "mac.com"]
    case .custom: return []
    }
  }
  static func detect(_ address: String) -> Self {
    let parts = address.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
      .split(separator: "@", omittingEmptySubsequences: false)
    guard parts.count == 2, !parts[0].isEmpty else { return .custom }
    return allCases.first { $0.domains.contains(String(parts[1])) } ?? .custom
  }
  var instruction: String? {
    switch self {
    case .yandex: return "https://yandex.ru/support/yandex-360/customers/mail/ru/mail-clients/others"
    case .gmail: return "https://support.google.com/accounts/answer/185833?hl=ru"
    case .outlook: return "https://support.microsoft.com/en-us/outlook/pop-imap-and-smtp-settings-for-outlook-com"
    case .mail: return "https://help.mail.ru/mail/login/mailer/"
    case .icloud: return "https://support.apple.com/ru-ru/102654"
    case .custom: return nil
    }
  }
  func apply(to profile: inout Profile, credentials: inout Credentials) {
    profile.provider = self
    guard self != .custom else { return }
    let hosts: (String, String)
    switch self {
    case .yandex: hosts = ("imap.yandex.ru", "smtp.yandex.ru")
    case .gmail: hosts = ("imap.gmail.com", "smtp.gmail.com")
    case .outlook: hosts = ("outlook.office365.com", "smtp-mail.outlook.com")
    case .mail: hosts = ("imap.mail.ru", "smtp.mail.ru")
    case .icloud: hosts = ("imap.mail.me.com", "smtp.mail.me.com")
    case .custom: return
    }
    let startTLS = self == .outlook || self == .icloud
    profile.imap = Endpoint(host: hosts.0, port: 993)
    profile.smtp = Endpoint(host: hosts.1, port: startTLS ? 587 : 465, security: startTLS ? "STARTTLS" : "TLS")
    let address = profile.address.trimmingCharacters(in: .whitespacesAndNewlines)
    let local = String(address.prefix { $0 != "@" })
    let personalYandex = self == .yandex && Self.detect(address) == .yandex
    credentials.imap.login = personalYandex || self == .icloud ? local : address
    credentials.smtp.login = personalYandex ? local : address
  }
}


struct MailGrant: Codable, Equatable {
  let provider: MailProvider
  let access: String
  let refresh: String
  let expires: Date
}
