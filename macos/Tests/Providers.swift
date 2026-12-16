import Foundation

@main struct ProviderTests {
  static func main() throws {
    let cases: [(String, MailProvider, String, String, String, Int, String, String)] = [
      ("lena@yandex.ru", .yandex, "imap.yandex.ru", "smtp.yandex.ru", "TLS", 465, "lena", "lena"),
      ("worker@example.org", .yandex, "imap.yandex.ru", "smtp.yandex.ru", "TLS", 465, "worker@example.org","worker@example.org"),
      ("anna@gmail.com", .gmail, "imap.gmail.com", "smtp.gmail.com", "TLS", 465, "anna@gmail.com","anna@gmail.com"),
      ("anna@live.com", .outlook, "outlook.office365.com", "smtp-mail.outlook.com", "STARTTLS",587,"anna@live.com","anna@live.com"),
      ("anna@bk.ru", .mail, "imap.mail.ru","smtp.mail.ru","TLS",465,"anna@bk.ru","anna@bk.ru"),
      ("anna@icloud.com",.icloud,"imap.mail.me.com","smtp.mail.me.com","STARTTLS",587,"anna","anna@icloud.com")]
    for (address,provider,imap,smtp,mode,port,imapLogin,smtpLogin) in cases {
      var p=Profile(), c=Credentials()
      p.address=address
      if !address.hasSuffix("@example.org") { precondition(MailProvider.detect(address.uppercased()) == provider) }
      provider.apply(to: &p,credentials: &c)
      precondition(p.imap == Endpoint(host:imap,port:993) && p.smtp == Endpoint(host:smtp,port:port,security:mode))
      precondition(c.imap.login==imapLogin && c.smtp.login==smtpLogin && c.imap.password.isEmpty && c.smtp.password.isEmpty)
      precondition(provider.instruction != nil && p.displayName==address)
      p.name = "Работа";precondition(p.displayName=="Работа")
    }
    precondition(MailProvider.allCases.last == .custom && MailProvider.detect("u@gmail.com.example.net") == .custom)
    let old = Profile();let data=try JSONEncoder().encode(old)
    let decoded=try JSONDecoder().decode(Profile.self,from:data)
    precondition(decoded.provider == nil && decoded.pendingFolderRemoval == nil && Preferences().mirrorFolderOperations != true)
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let store = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    try store.prepare()
    var legacy = Preferences()
    legacy.profiles = [Profile(), Profile()]
    legacy.mirrorFolderOperations = true
    try store.save(legacy)
    var migrated = try store.read()
    precondition(migrated.profiles.allSatisfy { $0.mirrorFolderOperations == true } && migrated.mirrorFolderOperations == nil)
    migrated.profiles[0].mirrorFolderOperations = false
    migrated.profiles.append(Profile())
    try store.save(migrated)
    let reopened = try store.read()
    precondition(reopened.profiles.map { $0.mirrorFolderOperations == true } == [false, true, false])
    print("PASS legacy mirror flag, independent profile changes, new profile default and restart")
    print("PASS five presets, aliases, corporate domain, optional name, separate logins, custom last, default local operations")
  }
}
