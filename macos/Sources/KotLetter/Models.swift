import CryptoKit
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
  enum Stage: String, Codable { case sync, storage, connect, login, folders, snapshot, fetch, decode, idle, worker, purge }
  enum Command: String, Codable {
    case CONNECT, STARTTLS, LOGIN, AUTHENTICATE, CAPABILITY, EXAMINE, UID_SEARCH_ALL
    case UID_SEARCH_UNSEEN, UID_SEARCH_FLAGGED, LIST, LIST_STATUS, STATUS, UID_FETCH, IDLE
    case DNS, DIAL, TLS, GREETING, UID_FETCH_FLAGS, UID_FETCH_DATES, LOGOUT, RETRY_WAIT
    case FILE_SENT, DRAFTS, PREPARE, DOWNLOAD, FOLDER, FLUSH, SELECT, UID_STORE, UID_EXPUNGE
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
        from: CharacterSet(charactersIn: "/@?#\\").union(.whitespacesAndNewlines).union(.controlCharacters)) == nil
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
  // Stored only in the Keychain JSON. Never send this binding to the worker.
  var servers: MailServers?
  var recoveryAddress: String?
  var recoveryProvider: MailProvider?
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
  // A normal pause still permits background requests triggered by reading.
  var awaitingRecoveryResume: Bool?
  var imageSenders: [String]?
  var signature: MailSignature?
  var folderNames: [String: String]?
  var folderLayout: [String: FolderPlacement]?
  var id = UUID()
  var name = ""
  var address = ""
  var key = UUID()
  var mailboxDigest: Data?
  var needsSignIn: Bool?
  var imap = Endpoint(port: 993)
  var smtp = Endpoint(port: 465)
  var configured = false
  var rules: [Rule] = []
  var blocked: [String] = []
}
extension Profile {
  // Bind a custom IMAP login to one local store. An address can be an alias.
  func digest(for login: String) -> Data {
    Data(SHA256.hash(data: Data((id.uuidString + "\0" + imap.host.lowercased() + "\0" + login).utf8)))
  }

  func acceptsReplacement(login: String) -> Bool {
    guard !login.isEmpty else { return false }
    if let mailboxDigest { return digest(for: login) == mailboxDigest }
    // Older built-in providers derive the login from the fixed address.
    guard let provider, provider != .custom else { return false }
    var copy = self, expected = Credentials()
    provider.apply(to: &copy, credentials: &expected)
    return copy.imap == imap && expected.imap.login == login
  }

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
struct ProfileRemoval: Codable, Equatable {
  let id, key: UUID
  // A job recovered from the live index requires a separate confirmation.
  var requiresConfirmation: Bool?
  // Old jobs can carry an automatically learned ID. A folder confirmation
  // must never authorize other, still unconfirmed removals.
  var attachmentStoreID: Data?
  var storeVerified: Bool?
  var verifiedStoreID: Data? { storeVerified == true ? attachmentStoreID : nil }
  var needsApproval: Bool { requiresConfirmation == true || verifiedStoreID == nil }
}

struct RetainedCredential: Codable, Identifiable {
  let id, key: UUID
  let mailboxDigest: Data?
}

struct CleanupPolicy: Codable {
  var trashDays = 0
  var spamDays = 0
  var trashSince: Int64 = 0
  var spamSince: Int64 = 0
}

enum MailButtonSize: String, CaseIterable {
  case compact, regular, large

  var title: String {
    switch self {
    case .compact: return L("buttonSize.compact")
    case .regular: return L("buttonSize.regular")
    case .large: return L("buttonSize.large")
    }
  }
}

struct Preferences: Codable {
  var cleanup: CleanupPolicy?
  // Active Keychain references for profiles newer than the recovered settings.
  var retainedCredentials: [RetainedCredential]?
  var pendingRemovals: [ProfileRemoval]?
  // A backup can still refer to an intentionally removed database.
  var removedProfileIDs: Set<UUID>?
  // A password change must never schedule deletion of the profile's local mail.
  var pendingCredentialRemovals: Set<UUID>?
  var hasPendingCleanup: Bool {
    pendingRemovals?.isEmpty == false || pendingCredentialRemovals?.isEmpty == false
  }
  var hasRetryableCleanup: Bool {
    pendingCredentialRemovals?.isEmpty == false || pendingRemovals?.contains { !$0.needsApproval } == true
  }
  mutating func retireCredential(_ key: UUID) {
    pendingCredentialRemovals = (pendingCredentialRemovals ?? []).union([key])
  }
  mutating func forgetRetiredCredential(_ key: UUID) {
    pendingCredentialRemovals?.remove(key)
    if pendingCredentialRemovals?.isEmpty == true { pendingCredentialRemovals = nil }
  }
  var cleanupConflictsWithProfiles: Bool {
    profiles.contains { profile in
      pendingCredentialRemovals?.contains(profile.key) == true ||
      pendingRemovals?.contains { $0.id == profile.id || $0.key == profile.key } == true
    } || retainedCredentials?.contains { ref in
      pendingCredentialRemovals?.contains(ref.key) == true ||
      pendingRemovals?.contains { $0.id == ref.id || $0.key == ref.key } == true
    } == true
  }
  // Read the legacy shared flag once for profiles that predate individual settings.
  var mirrorFolderOperations: Bool?
  var listWidthFraction: Double?
  var sidebarWidth: Double?
  var theme: InterfaceTheme?
  var profiles: [Profile] = []
  private var minutes: Int?  // Earlier versions stored whole minutes.
  private var checkIntervalSeconds: MailCheckInterval?
  private var inboxNotifications: Bool?
  var downloadSenderLogos: Bool?
  var allowLogoRequests: Bool { downloadSenderLogos == true && imageLoading != .never }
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
  // Older settings omit this key. Ignore unfamiliar values from newer versions.
  private var buttonSizeName: String?
  var buttonSize: MailButtonSize {
    get { buttonSizeName.flatMap(MailButtonSize.init(rawValue:)) ?? .regular }
    set { buttonSizeName = newValue.rawValue }
  }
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
  let NeedsDownload: Bool?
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

struct PurgeProgress: Codable, Sendable {
  enum Phase: String, Codable { case waiting, preparing, connecting, retry, checking, deleting, done }
  var Stage: Phase
  var Attempt = 0, RetrySeconds = 0
  var Total: Int
  var Deleted = 0, Skipped = 0, InFlight = 0

  var remaining: Int { max(0, Total - Deleted - Skipped) }
  var counts: String {
    let summary = L("purgeCounts", Deleted, Total, remaining)
    return Skipped == 0 ? summary : L("purgeWithSkipped", summary, Skipped)
  }
  var title: String {
    switch Stage {
    case .waiting: return L("purgeWaiting")
    case .preparing: return L("purgePreparing")
    case .connecting: return L("purgeConnecting", Attempt)
    case .retry: return L("purgeRetry", RetrySeconds)
    case .checking: return L("purgeChecking")
    case .deleting: return L("deletingTrash")
    case .done: return L("purgeDone")
    }
  }

  func failure(_ error: Error, detail: SyncDiagnostic, endpoint: Endpoint) -> String {
    if detail.stage == .connect && detail.command == .DIAL && detail.reason == .timeout {
      return L("purgeDialTimeout", endpoint.host, endpoint.port, detail.attempt ?? 1)
    }
    if detail.stage == .connect || detail.stage == .login {
      return L("purgeNotStarted", error.localizedDescription)
    }
    if InFlight > 0 {
      if detail.stage == .storage {
        return L("purgeStorageFailed", Deleted + InFlight, Total)
      }
      return L("purgeUncertain", Deleted, Total, InFlight, error.localizedDescription)
    }
    if Deleted > 0 { return L("purgePartial", Deleted, Total, error.localizedDescription) }
    return error.localizedDescription
  }
}

struct ProgressEvent: Codable {
  var Purge: PurgeProgress?
  var Timings: SyncTimings?
  var Skipped: Int?
  var DraftIssue: String?
  var Move: RuleMoveProgress?
  var Inbox: InboxCursor?
  var InboxReady: Bool?
  var InboxChanged: Bool?
  var InboxActivity: Bool?
  var VisibleFlags: Bool?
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
  // Mail attachments belong to the source profile even when another profile
  // sends the draft. Local files selected by the user keep absolute paths.
  static func attachmentReference(profile: UUID, key: String) -> String {
    profile.uuidString + "/" + key
  }

  func attachmentURL(_ reference: String, in locations: Locations) -> URL? {
    guard filenames?[reference] != nil else {
      return reference.hasPrefix("/") ? URL(fileURLWithPath: reference) : nil
    }
    // Legacy drafts recorded the entire path. Never open that old location.
    let parts = reference.split(separator: "/", omittingEmptySubsequences: false)
    guard parts.count == 2 || (reference.hasPrefix("/") && parts.count >= 3),
          let profile = UUID(uuidString: String(parts[parts.count - 2])),
          let key = parts.last, AttachmentStore.validKey(String(key)) else { return nil }
    return locations.attachments.appendingPathComponent(profile.uuidString).appendingPathComponent(String(key))
  }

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
  var cleanup: CleanupPolicy?
  var attachmentRoot: AttachmentStore.Identity?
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
  var watchFlags: Bool?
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
  struct MissingItem: LocalizedError {
    var errorDescription: String? { L("missingAccountCredentials") }
  }
  static func load(_ id: UUID) throws -> Credentials {
    let (status, data) = try VaultStore.perform(.load, id, nil)
    if status == errSecItemNotFound { throw MissingItem() }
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
// Publish only an owner-readable file, after writing and any required metadata.
// rename keeps the previous file untouched on errors, including quarantine failure.
enum PrivateFiles {
  static func directory(_ url: URL) throws {
    let fm = FileManager.default
    if !fm.fileExists(atPath: url.path) {
      try fm.createDirectory(at: url, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
    }
    try protect(url, directory: true)
  }

  static func protect(_ url: URL, directory: Bool = false) throws {
    var info = stat()
    let mode: mode_t = directory ? 0o700 : 0o600
    let fd = open(url.path, O_RDONLY | O_NONBLOCK | O_NOFOLLOW | (directory ? O_DIRECTORY : 0))
    guard fd >= 0 else { throw Failure(L("cannotAccessTheSelectedFolder")) }
    defer { close(fd) }
    guard fstat(fd, &info) == 0, info.st_uid == geteuid(),
          info.st_mode & S_IFMT == (directory ? S_IFDIR : S_IFREG),
          directory || info.st_nlink == 1,
          info.st_mode & 0o7777 == mode || fchmod(fd, mode) == 0
    else { throw Failure(L("cannotAccessTheSelectedFolder")) }
  }

  static func write(_ data: Data, to url: URL, prepare: (URL) throws -> Void = { _ in }) throws {
    let staging = url.deletingLastPathComponent().appendingPathComponent(".kotletter-" + UUID().uuidString)
    let fd = open(staging.path, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW, 0o600)
    guard fd >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
    let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
    defer { try? file.close(); unlink(staging.path) }
    try file.write(contentsOf: data)
    try file.synchronize()
    try prepare(staging)
    guard rename(staging.path, url.path) == 0 else {
      throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
    }
  }
}

// Keep full profile removals separate from password rotation. An absent
// credential alone says nothing about whether a local database was deleted.
struct CredentialIndex: Codable, Equatable {
  let active: [UUID: UUID]
  let retired: Set<UUID>
  let mailboxDigests: [UUID: Data]?
  let pendingRemovals: [ProfileRemoval]?
  let removedProfileIDs: Set<UUID>?

  init(_ prefs: Preferences) throws {
    var keys: [UUID: UUID] = [:]
    var digests: [UUID: Data] = [:]
    let profiles = prefs.profiles.map { RetainedCredential(id: $0.id, key: $0.key, mailboxDigest: $0.mailboxDigest) }
    for profile in profiles + (prefs.retainedCredentials ?? []) {
      // Include offline profiles in the conflict check before dropping their keys.
      guard prefs.removedProfileIDs?.contains(profile.id) != true,
            keys.updateValue(profile.key, forKey: profile.id) == nil else {
        throw Failure(L("duplicateProfileIDsInTheSettings"))
      }
      digests[profile.id] = profile.mailboxDigest
    }
    pendingRemovals = prefs.pendingRemovals
    removedProfileIDs = prefs.removedProfileIDs
    retired = prefs.pendingCredentialRemovals ?? []
    // An offline placeholder has no Keychain item. Keep it out of future
    // recoveries, even if settings are lost again before sign-in.
    for profile in prefs.profiles where profile.needsSignIn == true {
      keys[profile.id] = nil
      digests[profile.id] = nil
    }
    active = keys
    mailboxDigests = digests.isEmpty ? nil : digests
    try validate()
  }

  func validate() throws {
    var ids = removedProfileIDs ?? []
    var keys = retired
    guard ids.isDisjoint(with: active.keys), Set(active.values).count == active.count,
          retired.isDisjoint(with: active.values),
          mailboxDigests?.allSatisfy({ active[$0.key] != nil && $0.value.count == SHA256.Digest.byteCount }) != false
    else { throw Failure(L("duplicateProfileIDsInTheSettings")) }
    for job in pendingRemovals ?? [] {
      guard job.attachmentStoreID.map({ $0.count == SHA256.Digest.byteCount }) != false,
            active[job.id] == nil, !active.values.contains(job.key),
            ids.insert(job.id).inserted, keys.insert(job.key).inserted
      else { throw Failure(L("duplicateProfileIDsInTheSettings")) }
    }
  }
}

struct AttachmentStoreUnavailable: LocalizedError {
  var errorDescription: String? { L("connectOriginalAttachmentStore") }
}

// A mount path can be reused and the device number can change on remount.
// Bind file operations to the volume UUID and directory. Keep the verified
// directory open while using it, including across worker requests.
final class AttachmentStore {
  struct Identity: Encodable {
    let device: Int64
    let inode: UInt64
  }

  let identity: Identity
  let id: Data
  private let fd: Int32
  private let device: dev_t

  init(_ location: URL) throws {
    let url = URL(fileURLWithPath: location.path, isDirectory: true)
    let handle = open(url.path, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    guard handle >= 0 else { throw AttachmentStoreUnavailable() }
    var info = stat(), current = stat()
    guard fstat(handle, &info) == 0, info.st_uid == geteuid(),
          let volume = try? url.resourceValues(forKeys: [.volumeUUIDStringKey]).volumeUUIDString,
          !volume.isEmpty, lstat(url.path, &current) == 0,
          current.st_dev == info.st_dev, current.st_ino == info.st_ino else {
      close(handle)
      throw AttachmentStoreUnavailable()
    }
    fd = handle
    device = info.st_dev
    self.identity = Identity(device: Int64(info.st_dev), inode: UInt64(info.st_ino))
    let birth = info.st_birthtimespec
    let identity = "\(volume.lowercased())/\(info.st_ino)/\(birth.tv_sec)/\(birth.tv_nsec)"
    id = Data(SHA256.hash(data: Data(identity.utf8)))
  }

  deinit { close(fd) }

  func protect(profile: UUID? = nil) throws {
    let dir: Int32
    if let profile {
      dir = openat(fd, profile.uuidString, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
      if dir == -1 && errno == ENOENT { return }
    } else { dir = fd }
    defer { if dir >= 0 && dir != fd { close(dir) } }
    var info = stat()
    guard dir >= 0, fstat(dir, &info) == 0, info.st_dev == device, info.st_uid == geteuid(),
          info.st_mode & 0o7777 == 0o700 || fchmod(dir, 0o700) == 0
    else { throw Failure(L("cannotAccessTheSelectedFolder")) }
  }

  static func validKey(_ key: String) -> Bool {
    key.utf8.count == 64 && key.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
  }

  // Count each stored object once. As for previews, stay on the verified
  // volume and never follow a replacement directory or an object symlink.
  func allocatedBytes(profile: UUID) throws -> Int64 {
    let dir = openat(fd, profile.uuidString, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    if dir == -1 && errno == ENOENT { return 0 }
    guard dir >= 0 else { throw AttachmentStoreUnavailable() }
    var info = stat()
    guard fstat(dir, &info) == 0, info.st_dev == device, let stream = fdopendir(dir) else {
      close(dir)
      throw AttachmentStoreUnavailable()
    }
    defer { closedir(stream) }
    var bytes: Int64 = 0
    while true {
      errno = 0
      guard let item = readdir(stream) else {
        guard errno == 0 else { throw AttachmentStoreUnavailable() }
        return bytes
      }
      let key = withUnsafeBytes(of: &item.pointee.d_name) { String(cString: $0.baseAddress!.assumingMemoryBound(to: CChar.self)) }
      guard Self.validKey(key) else { continue }
      guard fstatat(dir, key, &info, AT_SYMLINK_NOFOLLOW) == 0, info.st_dev == device,
            info.st_mode & S_IFMT == S_IFREG, info.st_nlink == 1 else { throw AttachmentStoreUnavailable() }
      bytes += info.st_blocks * 512
    }
  }

  // Open each component relative to the checked directory. A replacement
  // at the same pathname cannot redirect a preview, export or inline image.
  func read(profile: UUID, key: String) throws -> Data {
    guard Self.validKey(key) else { throw Failure(L("attachmentUnavailable")) }
    let dir = openat(fd, profile.uuidString, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC)
    guard dir >= 0 else { throw Failure(L("attachmentUnavailable")) }
    defer { close(dir) }
    var info = stat()
    guard fstat(dir, &info) == 0, info.st_dev == device else { throw AttachmentStoreUnavailable() }
    let file = openat(dir, key, O_RDONLY | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC)
    guard file >= 0 else { throw Failure(L("attachmentUnavailable")) }
    let handle = FileHandle(fileDescriptor: file, closeOnDealloc: true)
    defer { try? handle.close() }
    guard fstat(file, &info) == 0, info.st_dev == device, info.st_mode & S_IFMT == S_IFREG
    else { throw Failure(L("attachmentUnavailable")) }
    return try handle.readToEnd() ?? Data()
  }

  func remove(_ profile: UUID, expected: Data) throws {
    guard id == expected else { throw AttachmentStoreUnavailable() }
    let name = profile.uuidString
    var child = stat()
    if fstatat(fd, name, &child, AT_SYMLINK_NOFOLLOW) == 0 {
      guard child.st_mode & S_IFMT == S_IFDIR, child.st_dev == device,
            removefileat(fd, name, nil, removefile_flags_t(REMOVEFILE_RECURSIVE)) == 0
      else { throw Failure(L("cleanupIncomplete")) }
    } else if errno != ENOENT { throw Failure(L("cleanupIncomplete")) }
    // ENOENT only means success inside a verified, still accessible store.
    guard fstatat(fd, name, &child, AT_SYMLINK_NOFOLLOW) == -1, errno == ENOENT else {
      throw Failure(L("cleanupIncomplete"))
    }
  }
}

struct AttachmentApproval: Identifiable {
  let id: Data
  let path: String
}

struct Locations {
  let root, attachments: URL
  var settings: URL { root.appendingPathComponent("settings") }
  var config: URL { settings.appendingPathComponent("preferences.json") }
  var credentialIndexURL: URL { settings.appendingPathComponent("credential-index.json") }
  private var attachmentBinding: URL { settings.appendingPathComponent("attachment-store.id") }

  func currentAttachmentStoreID() throws -> Data { try AttachmentStore(attachments).id }

  // Only a local child of the mail tree may be enrolled implicitly. An
  // existing separate store cannot be identified by its old path alone.
  var localAttachments: Bool {
    attachments.deletingLastPathComponent().standardizedFileURL.path == root.standardizedFileURL.path
  }

  func managedAttachmentStore(bound: Data?) -> AttachmentStore? {
    guard bound != nil || localAttachments, let store = try? AttachmentStore(attachments) else { return nil }
    if let bound { return store.id == bound ? store : nil }
    var base = stat()
    guard lstat(root.path, &base) == 0, Int64(base.st_dev) == store.identity.device else { return nil }
    return store
  }

  func verifiedAttachments() throws -> AttachmentStore {
    guard let expected = try boundAttachmentStoreID() else { throw AttachmentStoreUnavailable() }
    let store = try AttachmentStore(attachments)
    guard store.id == expected else { throw AttachmentStoreUnavailable() }
    return store
  }

  func readAttachment(_ source: URL) throws -> Data {
    let parent = source.deletingLastPathComponent()
    guard parent.deletingLastPathComponent().standardizedFileURL.path == attachments.standardizedFileURL.path,
          let profile = UUID(uuidString: parent.lastPathComponent)
    else { throw AttachmentStoreUnavailable() }
    return try verifiedAttachments().read(profile: profile, key: source.lastPathComponent)
  }

  // Builds 39 and 40 stored just a digest, including for automatically
  // adopted drives. Record the approval and its digest in one atomic write.
  private static let bindingHeader = Data("KLA1".utf8)

  private func writeAttachmentBinding(_ id: Data) throws {
    try PrivateFiles.write(Self.bindingHeader + id, to: attachmentBinding)
  }

  func boundAttachmentStoreID(readOnly: Bool = false) throws -> Data? {
    var info = stat()
    if lstat(attachmentBinding.path, &info) != 0 {
      if errno == ENOENT { return nil }
      throw AttachmentStoreUnavailable()
    }
    if readOnly {
      guard info.st_mode & S_IFMT == S_IFREG, info.st_uid == geteuid(), info.st_nlink == 1,
            info.st_mode & 0o7777 == 0o600 else { throw AttachmentStoreUnavailable() }
    } else {
      try PrivateFiles.protect(attachmentBinding)
    }
    let data = try Data(contentsOf: attachmentBinding)
    if data.count == SHA256.Digest.byteCount {
      // Only the local mail tree is eligible for implicit enrollment.
      return localAttachments ? data : nil
    }
    guard data.count == Self.bindingHeader.count + SHA256.Digest.byteCount,
          data.starts(with: Self.bindingHeader) else { throw AttachmentStoreUnavailable() }
    return Data(data.dropFirst(Self.bindingHeader.count))
  }

  func rememberAttachmentStore(_ id: Data) throws {
    if let bound = try boundAttachmentStoreID() {
      guard bound == id else { throw AttachmentStoreUnavailable() }
    } else {
      let store = try AttachmentStore(attachments)
      guard store.id == id else { throw AttachmentStoreUnavailable() }
      try store.protect()
      try writeAttachmentBinding(id)
    }
  }

  func removeAttachments(_ profile: UUID, expected: Data) throws {
    let store = try AttachmentStore(attachments)
    try store.remove(profile, expected: expected)
    guard try currentAttachmentStoreID() == expected else { throw AttachmentStoreUnavailable() }
  }

  func credentialIndex(liveSettingsVerified: Bool = false) throws -> CredentialIndex? {
    var info = stat()
    if lstat(credentialIndexURL.path, &info) != 0 {
      if errno == ENOENT { return nil }
      throw Failure(L("cannotAccessTheSelectedFolder"))
    }
    try PrivateFiles.protect(credentialIndexURL)
    let data = try Data(contentsOf: credentialIndexURL)
    do {
      let index = try JSONDecoder().decode(CredentialIndex.self, from: data)
      try index.validate()
      return index
    } catch {
      // Only a healthy live file can repair invalid references. Never rebuild
      // the index from a historical copy when both files are damaged.
      if liveSettingsVerified { return nil }
      throw error
    }
  }

  func writeCredentialIndex(_ index: CredentialIndex) throws {
    try PrivateFiles.write(JSONEncoder().encode(index), to: credentialIndexURL)
  }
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
    for dir in [settings, root.appendingPathComponent("mail")] {
      try PrivateFiles.directory(dir)
      guard FileManager.default.isWritableFile(atPath: dir.path) else {
        throw Failure(L("cannotAccessTheSelectedFolder"))
      }
    }
    // Never create a replacement for a temporarily disconnected store.
    let fm = FileManager.default
    let bound = try boundAttachmentStoreID()
    let firstLaunch = !fm.fileExists(atPath: config.path) && !fm.fileExists(atPath: credentialIndexURL.path)
    if bound == nil && firstLaunch && localAttachments && !fm.fileExists(atPath: attachments.path) {
      try PrivateFiles.directory(attachments)
    } else if let store = managedAttachmentStore(bound: bound) {
      try store.protect()
      guard fm.isWritableFile(atPath: attachments.path) else { throw Failure(L("cannotAccessTheSelectedFolder")) }
    }
    if FileManager.default.fileExists(atPath: config.path) { try PrivateFiles.protect(config) }
  }
  func read() throws -> Preferences {
    try prepare()
    if !FileManager.default.fileExists(atPath: config.path) { return Preferences() }
    return try Self.decodePreferences(Data(contentsOf: config))
  }
  static func decodePreferences(_ data: Data) throws -> Preferences {
    var prefs = try JSONDecoder().decode(Preferences.self, from: data)
    _ = try CredentialIndex(prefs)
    guard !prefs.cleanupConflictsWithProfiles else { throw Failure(L("duplicateProfileIDsInTheSettings")) }
    if let legacy = prefs.mirrorFolderOperations {
      for index in prefs.profiles.indices where prefs.profiles[index].mirrorFolderOperations == nil {
        prefs.profiles[index].mirrorFolderOperations = legacy
      }
      prefs.mirrorFolderOperations = nil
    }
    return prefs
  }
  func save(_ value: Preferences, previous: Preferences? = nil) throws {
    guard !value.cleanupConflictsWithProfiles else { throw Failure(L("profileSettingsHaveChangedReopenThem")) }
    do {
      let next = try CredentialIndex(value)
      let prior = try previous.map(CredentialIndex.init) ?? credentialIndex()
      var indexed = false
      do {
        try PrivateFiles.write(JSONEncoder().encode(value), to: config) { _ in
          // The settings file is already staged and synced. Commit its index
          // before an insert or removal is allowed to reach the Keychain.
          if prior != next {
            try writeCredentialIndex(next)
            indexed = true
          }
        }
      } catch {
        if indexed, let prior { try writeCredentialIndex(prior) }
        throw error
      }
    }
    catch let error as POSIXError where error.code == .ENOSPC { throw Failure(L("thereIsNotEnoughDiskSpace")) }
    catch let error as CocoaError where error.code == .fileWriteOutOfSpace {
      throw Failure(L("thereIsNotEnoughDiskSpace"))
    }
  }
  // A copy must finish before the single pointer to the active tree changes.
  func relocated(to parent: URL, filesOnly: Bool, defaults: UserDefaults = .standard) throws -> Self
  {
    guard !(try read()).hasPendingCleanup else { throw Failure(L("cleanupIncomplete")) }
    let original = try verifiedAttachments().id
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
      // The copy is complete and no profile removal is pending. Only this
      // explicit change of location may replace an existing binding.
      guard try currentAttachmentStoreID() == original else { throw AttachmentStoreUnavailable() }
      try next.writeAttachmentBinding(next.currentAttachmentStoreID())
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
