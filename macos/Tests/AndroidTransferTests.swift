import AppKit

@main struct AndroidTransferTests {
  static func sample() -> (Preferences, [UUID: [Folder]]) {
    var preferences = Preferences()
    preferences.theme = .dark
    preferences.grouped = true
    preferences.checkInterval = .fifteenMinutes
    preferences.imageLoading = .never
    var mappings = [UUID: [Folder]]()
    for user in ["reader", "second", "third"] {
      var p = Profile()
      p.provider = .custom
      p.address = user + "@example.test"
      p.name = "Тест " + user
      p.imap = Endpoint(host: "127.0.0.1", port: 1993)
      p.smtp = Endpoint(host: "127.0.0.1", port: 1465)
      p.configured = true
      p.rules = [
        Rule(name: "Счета", field: "subject", op: "contains", value: "Invoice", target: "Archive"),
        Rule(name: "Позже", field: "sender", op: "equals", value: "later@example.test", target: "Archive", enabled: false)
      ]
      p.signature = MailSignature(text: "С уважением,\n\(user)", html: "С уважением,<br><b>\(user)</b>")
      preferences.profiles.append(p)
      mappings[p.id] = [
        ("INBOX", "Входящие"), ("Drafts", "Черновики"), ("Sent", "Отправленные"),
        ("Archive", "Archive"), ("Trash", "Корзина")
      ].map { Folder(Remote: $0.0, Local: $0.1, Delimiter: "/", Selectable: true, Selected: true) }
    }
    return (preferences, mappings)
  }

  static func credentials(_ p: Profile) -> Credentials {
    let secret = Secret(login: p.address, password: "mock-password-never-export")
    return Credentials(imap: secret, smtp: secret, servers: MailServers(p))
  }

  static func passwordTests(_ prefs: Preferences, _ folders: [UUID: [Folder]]) throws {
    var selection = AndroidTransfer.Selection()
    selection.passwords = Set(prefs.profiles.prefix(2).map(\.id))
    func make(_ load: (Profile) -> Credentials) throws -> AndroidTransfer {
      try AndroidTransfer(preferences: prefs, language: .ru, selection: selection, folders: folders, credentials: load)
    }
    let item = try make(credentials)
    precondition(item.passwordRefs == ["p1", "p2"])
    let settings = try item.encoded()
    precondition(!String(decoding: settings, as: UTF8.self).contains("mock-password-never-export"))
    for refs in [[], ["p3"], ["p1", "p1"], ["p2", "example.test"]] {
      precondition((try? item.requested(refs)) == nil)
    }
    let valid = try item.passwordFrame(["p2"], profiles: prefs.profiles, credentials: credentials)
    precondition(valid.count > 12 && valid[6] == 112 && valid[7] == 50)
    for edit in 0..<8 {
      var changed = prefs.profiles
      switch edit {
      case 0: changed[0].imap.host = "other.example.test"
      case 1: changed[0].smtp.port = 587
      case 2: changed[0].smtp.security = "STARTTLS"
      case 3: changed[0].key = UUID()
      case 4: changed[0].id = UUID()
      case 5: changed[0].address = "other@example.test"
      case 6: changed[0].needsSignIn = true
      default: changed[0].mailboxDigest = Data(count: 32)
      }
      precondition((try? item.passwordFrame(["p1"], profiles: changed, credentials: credentials)) == nil)
    }
    for edit in 0..<7 {
      let invalid: (Profile) -> Credentials = { p in
        var value = credentials(p)
        switch edit {
        case 0: value.imap.bearer = true
        case 1: value.smtp.bearer = true
        case 2: value.servers = nil
        case 3: value.imap.password = ""
        case 4: value.smtp.password = String(repeating: "x", count: 4097)
        case 6: value.grant = MailGrant(provider: .gmail, access: "fake", refresh: "fake", expires: Date())
        default: value.smtp.login = "other"
        }
        return value
      }
      if edit != 5 { precondition((try? make(invalid)) == nil) }
      precondition((try? item.passwordFrame(["p1"], profiles: prefs.profiles, credentials: invalid)) == nil)
    }
    print("PASS per-profile password approval, binding, changed endpoints, missing and bearer credentials")
  }

  // Optional graphics test with the same pipe reader, QR renderer, approval
  // and cancellation logic used by the real settings panel.
  @MainActor static func testSession(_ payload: Data) async throws {
    guard let path = ProcessInfo.processInfo.environment["KOTLETTER_WORK"] else {
      throw Failure("Use Packaging/with-build-work.sh")
    }
    let helper = URL(fileURLWithPath: path, isDirectory: true).appendingPathComponent("transfer-fixture")
    let script = #"""
    #!/bin/sh
    set -eu
    IFS= read -r cmd
    test "$cmd" = start
    echo '{"event":"qr","value":"KotLetterTransfer:1:127.0.0.1:1234:example"}'
    echo '{"event":"code","value":"F251 0284"}'
    IFS= read -r packet
    case "$packet" in
      *passwordRefs*)
        echo '{"event":"request","value":"p2"}'
        # The parent must stop for a second, separate approval.
        IFS= read -r unexpected || exit 0
        exit 2 ;;
      *reader@example.test*) echo '{"event":"done"}' ;;
      *) echo '{"event":"error","value":"payload"}' ;;
    esac
    """#
    try Data(script.utf8).write(to: helper, options: .withoutOverwriting)
    try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: helper.path)
    let session = AndroidTransferSession()
    defer { session.cancel() }
    func wait(_ expected: (AndroidTransferSession.Stage) -> Bool) async throws {
      for _ in 0..<160 {
        if expected(session.stage) { return }
        if case .failed(let message) = session.stage { throw Failure(message) }
        try await Task.sleep(nanoseconds: 50_000_000)
      }
      throw Failure("Transfer stage timeout")
    }
    session.start(executable: helper)
    try await wait { if case .confirm("F251 0284") = $0 { return true }; return false }
    session.cancel()
    guard case .idle = session.stage else { throw Failure("Cancel") }
    session.start(executable: helper)
    try await wait { if case .confirm("F251 0284") = $0 { return true }; return false }
    session.approve(payload)
    try await wait { if case .sent = $0 { return true }; return false }
    print("PASS QR display, cancel, retry, approval, completion")
    let (prefs, folders) = sample()
    var selection = AndroidTransfer.Selection()
    selection.passwords = [prefs.profiles[1].id]
    let offer = try AndroidTransfer(preferences: prefs, language: .ru, selection: selection,
                                    folders: folders, credentials: credentials)
    session.start(executable: helper)
    try await wait { if case .confirm = $0 { return true }; return false }
    session.approve(try offer.encoded(), offer: offer)
    try await wait {
      if case .requested(let rows) = $0 { return rows.map(\.address) == [prefs.profiles[1].address] }
      return false
    }
    session.cancel()
    guard case .idle = session.stage else { throw Failure("Pending approval did not cancel") }
    print("PASS password request bound to selected address, pending owner approval cancelled")
  }

  @MainActor static func main() async throws {
    if CommandLine.arguments.dropFirst().first == "qr" {
      guard let line = readLine(), let image = AndroidTransfer.qr(line),
            let png = NSBitmapImageRep(cgImage: image).representation(using: .png, properties: [:])
      else { throw Failure("Invalid test QR") }
      FileHandle.standardOutput.write(png)
      return
    }
    var (prefs, folders) = sample()
    var selection = AndroidTransfer.Selection()
    if let mode = CommandLine.arguments.dropFirst().first, ["offer", "passwords"].contains(mode) {
      selection.passwords = Set(prefs.profiles.map(\.id))
      let testCredentials: (Profile) -> Credentials = { profile in
        var value = credentials(profile)
        value.imap.password = "Fixture123"
        value.smtp.password = "Fixture123"
        return value
      }
      let transfer = try AndroidTransfer(preferences: prefs, language: .ru, selection: selection,
                                         folders: folders, credentials: testCredentials)
      if mode == "offer" { FileHandle.standardOutput.write(try transfer.encoded() + Data([10])) }
      else {
        let refs = (readLine() ?? "").components(separatedBy: ",")
        FileHandle.standardOutput.write(try transfer.passwordFrame(refs, profiles: prefs.profiles, credentials: testCredentials))
      }
      return
    }
    let original = try AndroidTransfer(preferences: prefs, language: .ru, selection: selection,
                                       folders: folders, credentials: credentials)
    let payload = try original.encoded()
    if CommandLine.arguments.dropFirst().first == "session" {
      try await testSession(payload)
      return
    }
    if CommandLine.arguments.dropFirst().first == "payload" {
      FileHandle.standardOutput.write(payload + Data([10]))
      return
    }
    let first = prefs.profiles[0], id = first.id
    try passwordTests(prefs, folders)
    let text = String(decoding: payload, as: UTF8.self)
    precondition(!text.contains("mock-password-never-export") && !text.contains(first.key.uuidString))
    precondition(!text.contains(id.uuidString) && !text.contains(first.rules[0].id.uuidString))
    precondition(original.profiles.map(\.address) == prefs.profiles.map(\.address))
    precondition(original.settings?.scale == 100 && original.settings?.intervalSeconds == 900)
    precondition(original.profiles[0].imap.login == first.address && original.profiles[0].samePassword)
    precondition(original.profiles[0].rules?.map(\.enabled) == [true, false])
    precondition(original.profiles[0].signature?.simplified == false)
    precondition(original.profiles[0].signature?.styles.utf16.last == 0x101)

    selection.omittedProfiles = Set(prefs.profiles.map(\.id))
    let global = try AndroidTransfer(preferences: prefs, language: .en, selection: selection, folders: [:]) { _ in
      fatalError("global settings must never read credentials")
    }
    precondition(global.profiles.isEmpty && global.settings?.language == "en")
    selection.settings = false
    selection.omittedProfiles.remove(id)
    selection.omittedConditions[id] = [first.rules[0].id]
    selection.omittedSources[id] = ["Trash"]
    selection.omittedBlocked.insert(id)
    folders[id]?.append(Folder(Remote: "Sent.alt", Local: "Отправленные", Delimiter: "/", Selectable: true, Selected: true))
    let subset = try AndroidTransfer(preferences: prefs, language: .ru, selection: selection, folders: folders) { p in
      var c = credentials(p)
      c.grant = MailGrant(provider: .gmail, access: "test-access-token", refresh: "test-refresh-token", expires: Date())
      return c
    }
    let selected = subset.profiles[0]
    let data = try subset.encoded()
    precondition(!String(decoding: data, as: UTF8.self).contains("-token"))
    precondition(subset.settings == nil && subset.profiles.count == 1)
    precondition(selected.auth == "oauth" && selected.blocked == nil)
    precondition(selected.rules?.map(\.enabled) == [false])
    precondition(selected.folders?.filter { $0.local == "Отправленные" }.count == 2)
    precondition(selected.folders?.contains { $0.remote == "Trash" } == false)

    selection.omittedRules.insert(id)
    selection.omittedFolders.insert(id)
    let blank = try AndroidTransfer(preferences: prefs, language: .en, selection: selection, folders: [:]) { _ in
      throw Vault.MissingItem()
    }
    precondition(blank.profiles[0].imap.login.isEmpty && blank.profiles[0].folders == nil && blank.profiles[0].rules == nil)
    prefs.profiles[0].smtp.port = 587
    let mismatch = try AndroidTransfer(preferences: prefs, language: .en, selection: selection, folders: [:]) { _ in
      credentials(first)
    }
    precondition(mismatch.profiles[0].smtp.login.isEmpty && !mismatch.profiles[0].samePassword)
    let rich = AndroidSignature(MailSignature(text: "🖋", html: "<i>🖋</i>"))
    precondition(Array(rich.styles.utf16) == [0x102, 0x102])
    let html = AndroidSignature(MailSignature(text: "Sig", html: "<img src='https://example.test'>Sig"))
    precondition(html.text == "Sig" && html.simplified && html.styles.isEmpty)
    precondition(AndroidTransfer.qr("invalid") == nil)
    print("PASS Android export settings, account bindings, omissions, merged folders, ordered rules, secrets and signatures")
  }
}
