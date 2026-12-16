import Foundation

@main struct CheckIntervalTests {
  static func main() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let store = Locations(root: dir, attachments: dir.appendingPathComponent("attachments"))
    var prefs = try store.read()
    precondition(prefs.relatedSize == 20)
    precondition(prefs.checkInterval == .tenSeconds)
    precondition(prefs.instantMail)
    prefs.instantMail = false
    let seconds = [10, 30, 60, 180, 300, 600, 900, 1800, 3600]
    precondition(MailCheckInterval.allCases.map(\.rawValue) == seconds)
    for choice in MailCheckInterval.allCases {
      prefs.checkInterval = choice
      try store.save(prefs)
      let loaded = try store.read()
      precondition(loaded.checkInterval == choice)
      precondition(!loaded.instantMail)
    }
    print("PASS default and all nine intervals persist in seconds")

    var legacy = try JSONSerialization.jsonObject(with: Data(contentsOf: store.config)) as! [String: Any]
    legacy.removeValue(forKey: "checkIntervalSeconds")
    legacy.removeValue(forKey: "inboxNotifications")
    for (old, expected) in [(0, 10), (1, 60), (3, 180), (7, 600), (15, 900), (61, 3600), (Int.max, 3600)] {
      legacy["minutes"] = old
      try JSONSerialization.data(withJSONObject: legacy).write(to: store.config)
      var loaded = try store.read()
      precondition(loaded.relatedSize == 20)
      precondition(loaded.checkInterval.rawValue == expected)
      precondition(loaded.instantMail)
      loaded.checkInterval = .tenSeconds
      try store.save(loaded)
      let saved = try JSONSerialization.jsonObject(with: Data(contentsOf: store.config)) as! [String: Any]
      precondition(saved["minutes"] == nil && saved["checkIntervalSeconds"] as? Int == 10)
    }
    print("PASS legacy settings convert safely and can be replaced by a sub-minute interval")
  }
}
