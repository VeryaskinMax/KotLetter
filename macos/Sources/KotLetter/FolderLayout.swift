import SwiftUI

struct FolderTree {
  let paths: [String]
  let parents: [String: String]
  let depths: [String: Int]
  let hasChildren: Set<String>
  init(paths: [String], layout: [String: FolderPlacement]) {
    let names = Set(paths)
    var parents: [String: String] = [:]
    for path in paths where !systemFolders.contains(path) {
      let parent: String?
      if let saved = layout[path] {
        parent = saved.parent
      } else {
        parent = path.lastIndex(of: "/").map { String(path[..<$0]) }
      }
      if let parent, names.contains(parent), parent != path { parents[path] = parent }
    }
    let ordered = paths.enumerated().sorted {
      let a = layout[$0.element]?.index ?? $0.offset
      let b = layout[$1.element]?.index ?? $1.offset
      return a == b ? $0.offset < $1.offset : a < b
    }.map(\.element)
    var children = [String: [String]]()
    for path in ordered { if let parent = parents[path] { children[parent, default: []].append(path) } }
    var result: [String] = []
    var depths: [String: Int] = [:]
    func visit(_ path: String, _ depth: Int) {
      guard depths[path] == nil else { return }
      depths[path] = depth
      result.append(path)
      for child in children[path] ?? [] { visit(child, depth + 1) }
    }
    for path in ordered where parents[path] == nil { visit(path, 0) }
    for path in ordered where depths[path] == nil {
      parents[path] = nil
      visit(path, 0)
    }
    self.paths = result
    self.parents = parents
    self.hasChildren = Set(parents.values)
    self.depths = depths
  }

  func ancestors(_ path: String) -> [String] {
    var ancestors: [String] = []
    var current = path
    while let parent = parents[current], !ancestors.contains(parent) {
      ancestors.append(parent)
      current = parent
    }
    return ancestors
  }
  func placing(
    _ path: String, relativeTo target: String, inside: Bool, after: Bool,
    layout: [String: FolderPlacement]
  ) -> [String: FolderPlacement]? {
    guard path != target, paths.contains(path), paths.contains(target) else { return nil }
    let parent = inside ? target : parents[target]
    if let parent {
      guard !systemFolders.contains(path), parent != path, !ancestors(parent).contains(path),
        parent == "Входящие" || !systemFolders.contains(parent)
      else { return nil }
    }
    var siblings = paths.filter { parents[$0] == parent && $0 != path }
    let index =
      inside ? siblings.endIndex : (siblings.firstIndex(of: target) ?? 0) + (after ? 1 : 0)
    siblings.insert(path, at: index)
    var next = layout
    for (i, id) in siblings.enumerated() { next[id] = FolderPlacement(parent: parent, index: i) }
    return next
  }
}

extension Profile {
  func displayFolder(_ path: String) -> String {
    if let name = folderNames?[path] { return name }
    if systemFolders.contains(path) { return folderTitle(path) }
    return path.split(separator: "/").last.map(String.init) ?? path
  }
}
