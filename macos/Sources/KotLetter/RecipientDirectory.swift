import SwiftUI

// Share a single async lookup between To and Cc for the lifetime of a draft.
// The worker returns unique correspondents, ordered by prior use and recency.
@MainActor final class RecipientDirectory: ObservableObject {
  private var source: UUID?
  private var lookup: Task<[MailingRecipient]?, Never>?

  func contacts(for p: Profile, in model: MailModel) async -> [MailingRecipient] {
    if source != p.id || lookup == nil {
      source = p.id
      lookup = Task {
        var request = model.request("correspondents", p)
        request.target = p.address
        return try? await model.call(request, [MailingRecipient].self)
      }
    }
    let entries = await lookup?.value
    if entries == nil, source == p.id { lookup = nil }
    return entries ?? []
  }

  nonisolated static func matches(
    _ query: String, among entries: [MailingRecipient], excluding addresses: Set<String>
  ) async -> [MailingRecipient] {
    let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    guard !q.isEmpty else { return [] }
    var buckets = [[MailingRecipient]](repeating: [], count: 3)
    for entry in entries {
      if Task.isCancelled { return [] }
      let address = entry.id
      guard !addresses.contains(address), address.contains(q) else { continue }
      let rank = address == q ? 0 : (address.hasPrefix(q) ? 1 : 2)
      if buckets[rank].count < 5 && RecipientField.error(entry.address, required: true) == nil {
        buckets[rank].append(entry)
      }
    }
    return Array(buckets.joined().prefix(5))
  }
}
