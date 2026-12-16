import Foundation

struct DraftEntry: Identifiable {
  let id: String
  let recipient, subject, preview: String
  let date: Date
  let hasFiles, cloud: Bool
  let remote: Letter?

  private init(key: String, to: String, subject: String, snippet: String, date: Date,
               hasFiles: Bool, cloud: Bool, remote: Letter?) {
    self.id = key
    self.recipient = to.isEmpty ? L("noRecipients") : to
    self.subject = subject.isEmpty ? L("noSubject") : subject
    self.preview = snippet.isEmpty ? L("noMessageText") : snippet
    self.date = date
    self.hasFiles = hasFiles
    self.cloud = cloud
    self.remote = remote
  }

  // Match the database's second precision and local-first tie break.
  static func merge(_ files: ArraySlice<LocalDraft>, _ messages: [Letter], mirrored: Set<String>) -> [DraftEntry] {
    var entries = [DraftEntry]()
    // The local index may publish the first edit before SQLite returns the refreshed page.
    let editing = Set(files.map(\.id))
    var local = files.makeIterator()
    var next = local.next()
    for row in messages {
      if editing.contains("server-\(row.id)") { continue }
      while let file = next, Int64(file.date.timeIntervalSince1970) >= row.Date {
        entries.append(DraftEntry(file, mirrored))
        next = local.next()
      }
      entries.append(DraftEntry(key: "server-\(row.id)", to: row.To.isEmpty ? row.CC : row.To,
        subject: row.Subject, snippet: row.snippet, date: Date(timeIntervalSince1970: Double(row.Date)),
        hasFiles: row.HasFiles == true, cloud: true, remote: row))
    }
    while let file = next {
      entries.append(DraftEntry(file, mirrored))
      next = local.next()
    }
    return entries
  }
  private init(_ file: LocalDraft, _ mirrored: Set<String>) {
    self.init(key: file.id, to: file.to, subject: file.displaySubject, snippet: file.snippet, date: file.date,
              hasFiles: file.hasFiles, cloud: mirrored.contains(file.id) && !file.mailing, remote: nil)
  }
}

// Only keep the headers of the last listed profile. Drafts are atomically
// replaced, so a new file identifier invalidates even a same-size edit.
actor DraftIndex {
  private struct Header: Decodable {
    let subject, to: String
    let body, cc: String?
    let paths: [String]?
    let mailing: MailingOptions?
  }
  private struct Entry {
    let fileID: NSObject
    let item: LocalDraft
  }
  private var cache: [URL: Entry] = [:]

  func list(in directory: URL, filter: String) -> [LocalDraft] {
    let keys: Set<URLResourceKey> = [.contentModificationDateKey, .fileResourceIdentifierKey]
    let files = (try? FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: Array(keys))) ?? []
    var next: [URL: Entry] = [:]
    let decoder = JSONDecoder()
    let items = files.compactMap { url -> LocalDraft? in
      let name = url.lastPathComponent
      guard name.hasPrefix("draft-"), name.hasSuffix(".json") else { return nil }
      let properties = try? url.resourceValues(forKeys: keys)
      let date = properties?.contentModificationDate ?? .distantPast
      let fileID = properties?.fileResourceIdentifier as? NSObject
      if let old = cache[url], old.fileID == fileID, old.item.date == date {
        next[url] = old
        return old.item
      }
      let header = autoreleasepool { () -> Header? in
        guard let data = try? Data(contentsOf: url, options: .mappedIfSafe) else { return nil }
        return try? decoder.decode(Header.self, from: data)
      }
      let raw = header?.mailing?.raw.replacingOccurrences(of: "\n", with: ", ")
      var subject = header?.subject ?? ""
      if let mailing = header?.mailing {
        let title = mailing.displayTitle
        let parts = [title, subject == title ? "" : subject].filter { !$0.isEmpty }
        subject = parts.joined(separator: " · ")
      }
      let recipient = header?.to ?? ""
      let item = LocalDraft(id: String(name.dropFirst(6).dropLast(5)),
                            subject: subject, to: raw ?? (recipient.isEmpty ? header?.cc ?? "" : recipient), date: date,
                            snippet: String((header?.body ?? "").prefix(200)).split(whereSeparator: \.isWhitespace).joined(separator: " "),
                            hasFiles: header?.paths?.isEmpty == false, mailing: header?.mailing != nil)
      if let fileID, header != nil { next[url] = Entry(fileID: fileID, item: item) }
      return item
    }
    cache = next
    return items.filter { filter.isEmpty || ($0.displaySubject + " " + $0.to + " " + $0.snippet).localizedCaseInsensitiveContains(filter) }
      .sorted { $0.date == $1.date ? $0.id < $1.id : $0.date > $1.date }
  }
}
