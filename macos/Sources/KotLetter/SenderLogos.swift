import AppKit
import CryptoKit
import ImageIO

actor SenderLogos {
  static let shared = SenderLogos()
  private let memory = NSCache<NSString, NSData>()
  private let directory = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
    .appendingPathComponent(Bundle.main.bundleIdentifier ?? "ru.kotletter.desktop")
    .appendingPathComponent("SenderIcons", isDirectory: true)
  private var pending: [String: Task<Data?, Never>] = [:]
  private var active = 0
  private var waiting: [CheckedContinuation<Void, Never>] = []

  init() { memory.totalCostLimit = 4 * 1024 * 1024 }

  func image(for domain: String) async -> Data? {
    guard !domain.isEmpty else { return nil }
    if let hit = memory.object(forKey: domain as NSString) { return Data(referencing: hit) }
    if let task = pending[domain] { return await task.value }
    let task = Task { await load(domain) }
    pending[domain] = task
    let value = await task.value
    pending.removeValue(forKey: domain)
    return value
  }

  private func load(_ domain: String) async -> Data? {
    let name = SHA256.hash(data: Data(domain.utf8)).map { String(format: "%02x", $0) }.joined()
    let file = directory.appendingPathComponent(name + ".png")
    let miss = directory.appendingPathComponent(name + ".miss")
    func recent(_ url: URL, seconds: TimeInterval) -> Bool {
      guard let date = try? url.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate else { return false }
      return Date().timeIntervalSince(date) < seconds
    }
    let cached = try? Data(contentsOf: file)
    var icon = cached
    if !recent(file, seconds: 7 * 86400) && !recent(miss, seconds: 3600) {
      if active >= 3 { await withCheckedContinuation { waiting.append($0) } }
      else { active += 1 }
      defer {
        if waiting.isEmpty { active -= 1 } else { waiting.removeFirst().resume() }
      }
      var request = Request(action: "senderIcon")
      request.name = domain
      let downloaded = try? await Bridge.call(request, as: Data.self)
      try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
      if let downloaded, let png = Self.thumbnail(downloaded) {
        try? png.write(to: file, options: .atomic)
        icon = png
      } else {
        try? Data().write(to: miss, options: .atomic)
      }
    }
    if let icon { memory.setObject(icon as NSData, forKey: domain as NSString, cost: icon.count) }
    return icon
  }

  private static func thumbnail(_ data: Data) -> Data? {
    guard !data.isEmpty, data.count <= 512 * 1024,
      let source = CGImageSourceCreateWithData(data as CFData, nil),
      let image = CGImageSourceCreateThumbnailAtIndex(source, 0, [
        kCGImageSourceCreateThumbnailFromImageAlways: true,
        kCGImageSourceThumbnailMaxPixelSize: 64,
        kCGImageSourceCreateThumbnailWithTransform: true,
      ] as CFDictionary) else { return nil }
    return NSBitmapImageRep(cgImage: image).representation(using: .png, properties: [:])
  }
}
