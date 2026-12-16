import Foundation

@main struct StorageTests {
  static func main() throws {
    let fm = FileManager.default
    let tmp = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? fm.removeItem(at: tmp) }
    let root = tmp.appendingPathComponent("original")
    let locations = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    var config = try locations.read()
    guard config.profiles.isEmpty, config.checkInterval == .tenSeconds, config.size == 100, !config.grouped else {
      throw Failure("defaults")
    }
    print("PASS first launch and settings defaults")
    let secret = Credentials(
      imap: Secret(login: "imap-test-login", password: "imap-test-password"),
      smtp: Secret(login: "smtp-test-login", password: "smtp-test-password"))
    let p = Profile()
    try Vault.insert(p.key, secret)
    defer { try? Vault.remove(p.key) }
    let copy = try Vault.load(p.key)
    guard copy.imap.login == secret.imap.login, copy.smtp.password == secret.smtp.password else {
      throw Failure("Keychain round trip")
    }
    config.profiles.append(p)
    try locations.save(config)
    let json = try String(contentsOf: locations.config, encoding: .utf8)
    guard
      ![secret.imap.login, secret.imap.password, secret.smtp.login, secret.smtp.password].contains(
        where: json.contains),
      json.contains(p.key.uuidString)
    else { throw Failure("serialized credential") }
    print("PASS Keychain read/write, JSON contains only the credential reference")
    let suite = "ru.kotletter.tests." + UUID().uuidString
    let defaults = UserDefaults(suiteName: suite)!
    defer { defaults.removePersistentDomain(forName: suite) }
    let content = Data("offline fixture".utf8)
    try content.write(to: locations.attachments.appendingPathComponent("object"))
    try content.write(to: locations.root.appendingPathComponent("mail/fixture"))
    let next = try locations.relocated(to: tmp, filesOnly: false, defaults: defaults)
    let nextFiles = try next.relocated(to: tmp, filesOnly: true, defaults: defaults)
    guard try nextFiles.read().profiles.first?.id == p.id,
      try Data(contentsOf: nextFiles.root.appendingPathComponent("mail/fixture")) == content,
      try Data(contentsOf: nextFiles.attachments.appendingPathComponent("object")) == content,
      fm.fileExists(atPath: locations.config.path)
    else { throw Failure("relocation") }
    do {
      _ = try nextFiles.relocated(to: tmp, filesOnly: true, defaults: defaults)
      throw Failure("existing target overwritten")
    } catch let err as Failure where err.message == "existing target overwritten" {
      throw err
    } catch {}
    print("PASS storage relocation, independent attachments path, existing target protected")
    try Vault.remove(p.key)
    do {
      _ = try Vault.load(p.key)
      throw Failure("record still present")
    } catch let err as Failure where err.message == "record still present" { throw err } catch {}
    print("PASS Keychain deletion")
  }
}
