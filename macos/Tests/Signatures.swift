import AppKit
import SwiftUI

@main struct SignaturesTest {
  @MainActor static func main() throws {
    _ = NSApplication.shared
    let root = FileManager.default.temporaryDirectory.appendingPathComponent("KotLetter-signature-" + UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: root) }
    let paths = Locations(root: root, attachments: root.appendingPathComponent("attachments"))
    let m = MailModel(paths: paths, readCredentials: { account in Credentials().editing(account) })
    var a = Profile()
    a.address = "a@example.test"
    a.signature = MailSignature(text:"Тест подписи", html:"<b>Тест подписи</b>")
    let b = Profile()
    try m.replace(a); try m.replace(b)
    m.selected = a.id
    m.compose()
    guard m.draft.to.isEmpty && m.draft.subject.isEmpty && m.draft.html.contains("<b>Тест подписи</b>") else { throw Failure("new") }
    let key = m.draftKey
    m.draft.html = "<p>Текст</p>" + m.draft.html
    try m.persistDraft()
    m.compose(savedKey:key)
    guard m.draft.html.components(separatedBy:"Тест подписи").count == 2 && m.draft.html.contains("Текст") else { throw Failure("duplicate") }
    let saved = try paths.read()
    guard saved.profiles.first?.signature?.html == a.signature?.html else { throw Failure("restart") }
    m.selected = b.id
    m.compose()
    guard m.draft.html.isEmpty && m.draft.body.isEmpty else { throw Failure("wrong profile") }
    let bKey = m.draftKey
    let bURL = m.draftURL(b, bKey)
    var pending = m.draft
    pending.body = "Последний символ"
    m.composer.edit(pending, at: bURL) { fatalError("Запись тестового черновика") }
    m.selected = a.id
    let immediatelySaved = try JSONDecoder().decode(Draft.self, from: Data(contentsOf: bURL))
    guard immediatelySaved.body == pending.body,
      !FileManager.default.fileExists(atPath:m.draftURL(a,bKey).path) else { throw Failure("autosave profile isolation") }
    print("PASS pending keystrokes saved to the original profile on immediate profile switch")
    print("PASS rich signature, restored draft, independent profiles and persistent settings")
  }
}
