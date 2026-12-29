import SwiftUI

struct FolderRemovalPrompt: Identifiable {
  let id = UUID()
  let profileID: UUID
  let path: String
  let paths: [String]
}
struct FolderRemovalPanel: View {
  let prompt: FolderRemovalPrompt
  @EnvironmentObject var m: MailModel
  @Environment(\.dismiss) private var dismiss
  @ViewState private var target = "Входящие"
  @ViewState private var working = false
  @ViewState private var issue = ""
  var body: some View {
    if let p = m.prefs.profiles.first(where: { $0.id == prompt.profileID }) {
      let excluded = Set(prompt.paths)
      let mirrored = p.pendingFolderRemoval?.mirror ?? p.mirrorFolderOperations ?? false
      let boxes = m.remote[p.id] ?? []
      let needsMailbox = mirrored && boxes.contains { excluded.contains($0.Local) }
      let choices = (["Входящие"] + m.localFolders(p.id).filter { !systemFolders.contains($0) && !excluded.contains($0) } + ["Корзина"]).filter { name in
        !needsMailbox || boxes.filter { $0.Local == name && $0.Selected && $0.Selectable }.count == 1
      }
      VStack(alignment: .leading, spacing: 0) {
        HStack {
          Text(L("deleteFolder", p.displayFolder(prompt.path))).font(.title3.bold())
          Spacer()
          Button { dismiss() } label: { Image(systemName: "xmark").mailIcon() }.buttonStyle(MailButtonStyle()).accessibilityLabel(L("close"))
        }.padding(18)
        Divider()
        VStack(alignment: .leading, spacing: 12) {
          Text(needsMailbox ? L("thisFolderWillBeDeletedFrom") : L("thisFolderWillBeDeletedOnly"))
          if prompt.paths.count > 1 {
            Text(L("theseSubfoldersWillAlsoBeDeleted") + prompt.paths.filter { $0 != prompt.path }.map { p.displayFolder($0) }.joined(separator: ", "))
          }
          if p.rules.contains(where: { $0.enabled && excluded.contains($0.target) }) {
            Text(L("rulesThatRouteMessagesToThese")).foregroundStyle(MailStyle.muted)
          }
          ProfileMenuField(title: prompt.paths.count > 1 ? L("whereShouldMessagesFromThisFolder") : L("whereShouldMessagesFromThisFolderLabel"),
            choices: choices, selected: p.pendingFolderRemoval?.target ?? target, label: { path in
              let title = p.displayFolder(path)
              return path.contains("/") && title != path ? path + " · " + title : title
            }, symbol: MailStyle.folderIcon,
            separateLast: choices.last == "Корзина", destructive: { $0 == "Корзина" }, choose: { target = $0 }).disabled(p.pendingFolderRemoval != nil)
          if choices.isEmpty { Text(L("selectADestinationOnTheServer")).font(.caption) }
          if working {
            FolderEditProgress(syncing: m.syncWorkers[p.id] != nil)
          } else if !issue.isEmpty { Text(issue).foregroundStyle(.red) }
        }.padding(18)
        Divider()
        HStack {
          Spacer()
          Button(L("cancel")) { dismiss() }.buttonStyle(MailButtonStyle(action: true)).keyboardShortcut(.cancelAction)
          Button {
            guard !working else { return }
            working = true
            Task {
              defer { working = false }
              do {
                try await m.removeFolder(p, prompt: prompt, target: target)
                dismiss()
              } catch { issue = error.localizedDescription }
            }
          } label: {
            Text(L("deleteFolderLabel")).bold().foregroundStyle(.white).padding(.horizontal, 12).mailActionLabel().frame(minHeight: 34)
              .background(Color(red: 0.70, green: 0.19, blue: 0.25), in: RoundedRectangle(cornerRadius: 7))
          }.accessibilityIdentifier("confirm-folder-removal").buttonStyle(.plain).modifier(HandCursor()).disabled(!choices.contains(p.pendingFolderRemoval?.target ?? target))
            .dialogKey(.delete)
        }.padding(14)
      }.onAppear { if !choices.contains(target), let first = choices.first { target = first } }.frame(width: 520).background(MailStyle.paper).disabled(working).interactiveDismissDisabled(working)
    }
  }
}

struct FolderEditProgress: View {
  let syncing: Bool
  var body: some View {
    HStack(spacing: 8) {
      ProgressView().controlSize(.small)
      Text(syncing ? L("waitingForSyncToFinish") : L("updatingFolders"))
        .font(.callout).foregroundStyle(MailStyle.muted)
    }
  }
}

extension MailModel {
  func folderTree(_ p: Profile) -> FolderTree {
    let paths = treePaths(localFolders(p.id)).filter { !(p.removedFolders ?? []).contains($0) }
    return FolderTree(paths: paths, layout: p.folderLayout ?? [:])
  }
  private func treePaths(_ names: [String]) -> [String] {
    var set = Set(names)
    for name in names {
      var parts = name.split(separator: "/")
      while parts.count > 1 {
        parts.removeLast()
        set.insert(parts.joined(separator: "/"))
      }
    }
    return set.sorted { a, b in
      let ai = systemFolders.firstIndex(of: String(a.split(separator: "/").first ?? "")) ?? 5
      let bi = systemFolders.firstIndex(of: String(b.split(separator: "/").first ?? "")) ?? 5
      return ai == bi ? a < b : ai < bi
    }
  }
  private func folderName(_ value: String) throws -> String {
    let name = value.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !name.isEmpty, !name.contains("/"), name.rangeOfCharacter(from: .controlCharacters) == nil else {
      throw Failure(L("enterAFolderNameWithoutSeparators"))
    }
    return name
  }
  private func currentFolderProfile(_ input: Profile, removing path: String? = nil) throws -> Profile {
    try Task.checkCancellation()
    guard let p = prefs.profiles.first(where: { $0.id == input.id }),
          (p.mirrorFolderOperations == true) == (input.mirrorFolderOperations == true) else {
      throw Failure(L("profileSettingsHaveChangedCheckThe"))
    }
    if let pending = p.pendingFolderRemoval, pending.path != path {
      throw Failure(L("waitForMessagesToFinishMoving"))
    }
    return p
  }
  // Only synchronous changes to preferences can share a profile with a sync
  // worker. A local edit must never release the worker's reservation.
  private func needsFolderQueue(_ input: Profile, server: (Profile) throws -> Bool) throws -> Bool {
    guard syncWorkers[input.id] != nil else { return true }
    return try server(currentFolderProfile(input))
  }
  func addFolder(_ input: Profile, name value: String, parent: String?) async throws {
    let name = try folderName(value)
    let queued = try needsFolderQueue(input) { $0.mirrorFolderOperations == true }
    if queued { await acquireFolderEdit(input.id) }
    defer { if queued { finishProfileOperation(input.id) } }
    let p = try currentFolderProfile(input)
    if let parent, !folderTree(p).paths.contains(parent) { throw Failure(L("theParentFolderIsNoLonger")) }
    var path = parent.map { $0 + "/" + name } ?? name
    guard !localFolders(p.id).contains(path) else { throw Failure(L("aFolderWithThisNameAlready")) }
    var next = p
    if p.mirrorFolderOperations == true {
      var r = try await network("newFolder", p)
      r.folder = path; r.target = parent ?? ""; r.name = name
      let _: Bool = try await call(r, Bool.self)
    } else {
      if (p.removedFolders ?? []).contains(path) {
        path += "-" + UUID().uuidString
        var names = next.folderNames ?? [:]; names[path] = name; next.folderNames = names
      }
      next.localFolderIDs = (next.localFolderIDs ?? []) + [path]
    }
    next.removedFolders?.removeAll { $0 == path }
    try replace(next)
    if p.mirrorFolderOperations == true { await loadFolders(next) }
  }
  func renameFolder(_ input: Profile, path: String, to value: String) async throws {
    let name = try folderName(value)
    func needsServer(_ p: Profile) -> Bool {
      p.mirrorFolderOperations == true && !systemFolders.contains(path) && !(p.localFolderIDs ?? []).contains(path)
    }
    let queued = try needsFolderQueue(input, server: needsServer)
    if queued { await acquireFolderEdit(input.id) }
    defer { if queued { finishProfileOperation(input.id) } }
    let p = try currentFolderProfile(input)
    guard folderTree(p).paths.contains(path) else { throw Failure(L("thisFolderIsNoLongerAvailable")) }
    if needsServer(p) {
      var r = try await network("renameFolder", p); r.folder = path; r.name = name
      let _: Bool = try await call(r, Bool.self)
      await loadFolders(p)
    }
    var next = prefs.profiles.first(where: { $0.id == p.id }) ?? p
    var names = next.folderNames ?? [:]; names[path] = name; next.folderNames = names
    try replace(next)
  }
  func placeFolder(_ input: Profile, path: String, relativeTo target: String, inside: Bool, after: Bool) async throws {
    func placement(_ p: Profile) throws -> (layout: [String: FolderPlacement], needsServer: Bool) {
      let tree = folderTree(p)
      guard let layout = tree.placing(path, relativeTo: target, inside: inside, after: after, layout: p.folderLayout ?? [:])
      else { throw Failure(L("theFolderStructureHasChangedChoose")) }
      let changedParent = tree.parents[path] != layout[path]?.parent
      return (layout, changedParent && p.mirrorFolderOperations == true && !(p.localFolderIDs ?? []).contains(path))
    }
    let queued = try needsFolderQueue(input) { try placement($0).needsServer }
    if queued { await acquireFolderEdit(input.id) }
    defer { if queued { finishProfileOperation(input.id) } }
    // A local reorder may have changed the destination while we waited.
    let p = try currentFolderProfile(input)
    let edit = try placement(p)
    if edit.needsServer {
      var r = try await network("reparentFolder", p); r.folder = path; r.target = edit.layout[path]?.parent ?? ""
      let _: Bool = try await call(r, Bool.self)
      await loadFolders(p)
    }
    var next = prefs.profiles.first(where: { $0.id == p.id }) ?? p
    next.folderLayout = edit.layout
    try replace(next)
  }
  func removeFolder(_ input: Profile, prompt: FolderRemovalPrompt, target: String) async throws {
    await acquireFolderEdit(input.id)
    defer { finishProfileOperation(input.id) }
    let p = try currentFolderProfile(input, removing: prompt.path)
    guard prompt.profileID == p.id else { throw Failure(L("theFolderSProfileHasChanged")) }
    if let pending = p.pendingFolderRemoval {
      try await finishFolderRemoval(p, pending); return
    }
    guard !prompt.paths.contains(target), !prompt.paths.contains(where: systemFolders.contains),
      localFolders(p.id).contains(target) else { throw Failure(L("chooseADestinationOutsideTheFolders")) }
    if p.mirrorFolderOperations == true && remote[p.id] == nil {
      remote[p.id] = try await call(request("folders", p), [Folder].self)
    }
    let tree = folderTree(p)
    let branch = tree.paths.filter { $0 == prompt.path || tree.ancestors($0).contains(prompt.path) }
    guard !branch.isEmpty, Set(branch) == Set(prompt.paths) else {
      throw Failure(L("theFolderContentsHaveChangedReopen"))
    }
    let job = FolderRemoval(path: prompt.path, paths: prompt.paths,
      boxes: (remote[p.id] ?? []).filter { prompt.paths.contains($0.Local) },
      target: target, mirror: p.mirrorFolderOperations == true)
    var next = p
    next.pendingFolderRemoval = job
    try replace(next)
    try await finishFolderRemoval(next, job)
  }
  func finishFolderRemoval(_ p: Profile, _ job: FolderRemoval) async throws {
    do {
      var r = job.mirror && !job.boxes.isEmpty ? try await network("removeFolders", p) : request("removeLocalFolders", p)
      r.name = job.id.uuidString; r.folder = job.path; r.paths = job.paths; r.folders = job.boxes; r.target = job.target
      let _: Bool = try await call(r, Bool.self)
    } catch {
      var inspect = request("folderEditStarted", p); inspect.name = job.id.uuidString
      if let started = try? await call(inspect, Bool.self), !started {
        var next = prefs.profiles.first(where: { $0.id == p.id }) ?? p
        next.pendingFolderRemoval = nil
        try replace(next)
      }
      throw error
    }
    var next = prefs.profiles.first(where: { $0.id == p.id }) ?? p
    let paths = Set(job.paths)
    if !job.mirror {
      next.removedFolders = Array(Set(next.removedFolders ?? []).union(paths))
    }
    next.localFolderIDs?.removeAll(where: paths.contains)
    next.folderLayout = next.folderLayout?.filter { !paths.contains($0.key) }
    next.folderNames = next.folderNames?.filter { !paths.contains($0.key) }
    for i in next.rules.indices where paths.contains(next.rules[i].target) {
      next.rules[i].enabled = false
      next.rules[i].target = job.target
    }
    next.pendingFolderRemoval = nil
    try replace(next)
    await loadFolders(next)
    if selected == next.id && paths.contains(folder) { choose(next, job.target) }
    if selected == next.id { await refresh() }
    statuses[next.id] = L("messagesMovedFolderDeleted")
  }
}
