import AppKit
import SwiftUI

enum MailListLayout: Equatable {
  case columns, stacked, outline, narrow

  init(width: CGFloat, font: Double) {
    // At larger text sizes leave room for both the sender and a readable subject.
    let scale = max(1, font / 15)
    if width >= 760 * scale { self = .columns }
    else if width >= 480 * scale { self = .stacked }
    else if width >= 310 { self = .outline }
    else { self = .narrow }
  }

  func height(font: Double, group: Bool, buttons: MailButtonSize = .regular) -> CGFloat {
    let line = ceil(font * 1.3)
    // In narrow rows the hover actions and the thread count can occupy two lines.
    let actionLine = max(line, buttons.inline)
    switch self {
    case .columns: return max(58, (group ? actionLine : line) + line + 12)
    case .stacked: return max(78, actionLine + (group ? actionLine : line) + line + 14)
    case .outline: return group ? max(48, actionLine + 18) : max(58, actionLine + line + 12)
    case .narrow: return max(58, actionLine + (group ? actionLine : line) + 12)
    }
  }

  static func memberHeight(_ font: Double) -> CGFloat { max(52, ceil(font * 1.3) * 2 + 10) }
}

// A legacy scroller takes space from the rows; an overlay scroller does not.
private final class MailScrollView: NSScrollView {
  var scrollbarChanged: ((CGFloat) -> Void)?
  private var lastWidth: CGFloat?
  override func tile() {
    super.tile()
    guard scrollbarChanged != nil, bounds.width > 0 else { return }
    let width = max(0, bounds.width - contentView.frame.width)
    guard width != lastWidth else { return }
    lastWidth = width
    DispatchQueue.main.async { [weak self] in
      guard let self, self.lastWidth == width else { return }
      self.scrollbarChanged?(width)
    }
  }
}

// AppKit keeps a bounded number of hosting views as more pages are appended.
// Each host uses the same SwiftUI row and actions as the drafts list.
struct MailRowsTable<Row: View>: NSViewRepresentable {
  struct Appearance: Equatable {
    let layout: MailListLayout
    let listFont: Double
    let buttons: MailButtonSize
    let grouped: Bool
    let accent: String
    let scheme: ColorScheme
    let folder, tag: String
  }

  let rows: [Letter]
  let expanded: [Int64: [Letter]]
  let appearance: Appearance
  let opened: Int64?
  let checked: Set<Int64>
  let target: Int64?
  let extend: () -> Void
  let scrollbarChanged: (CGFloat) -> Void
  let visibleStart: (Int) -> Void
  @ViewBuilder let content: (Letter, Bool, Letter?) -> Row

  func makeCoordinator() -> Coordinator { Coordinator(self) }

  func makeNSView(context: Context) -> NSScrollView {
    let scroll = MailScrollView()
    scroll.scrollbarChanged = scrollbarChanged
    scroll.drawsBackground = false
    scroll.hasVerticalScroller = true
    scroll.autohidesScrollers = true
    let table = NSTableView()
    table.style = .plain
    table.headerView = nil
    table.backgroundColor = .clear
    table.intercellSpacing = .zero
    table.selectionHighlightStyle = .none
    table.columnAutoresizingStyle = .uniformColumnAutoresizingStyle
    let column = NSTableColumn(identifier: NSUserInterfaceItemIdentifier("message"))
    column.minWidth = 0
    column.resizingMask = .autoresizingMask
    table.addTableColumn(column)
    table.delegate = context.coordinator
    table.dataSource = context.coordinator
    scroll.documentView = table
    scroll.contentView.postsBoundsChangedNotifications = true
    NotificationCenter.default.addObserver(context.coordinator, selector: #selector(Coordinator.didScroll(_:)),
        name: NSView.boundsDidChangeNotification, object: scroll.contentView)
    return scroll
  }

  func updateNSView(_ scroll: NSScrollView, context: Context) {
    guard let table = scroll.documentView as? NSTableView else { return }
    context.coordinator.update(self, table)
  }

  final class Coordinator: NSObject, NSTableViewDataSource, NSTableViewDelegate {
    private var list: MailRowsTable
    private struct Position {
      let parent: Int
      let child: Int?
      let day: Bool
    }
    private var positions: [Position] = []
    private var shownTarget: Int64?
    private var lastRequestedCount = 0
    private var priorOffset: CGFloat = 0
    init(_ list: MailRowsTable) { self.list = list }
    deinit { NotificationCenter.default.removeObserver(self) }

    func update(_ next: MailRowsTable, _ table: NSTableView) {
      let old = list
      list = next
      let layoutChanged = old.appearance.layout != next.appearance.layout || old.appearance.listFont != next.appearance.listFont
        || old.appearance.buttons != next.appearance.buttons
      let expansionChanged = old.expanded != next.expanded
      let rowsChanged = old.rows != next.rows
      let appended = !positions.isEmpty && !expansionChanged && next.rows.count > old.rows.count
          && next.rows.prefix(old.rows.count).elementsEqual(old.rows)
      // Reading a message, editing its labels or flagging it does not change
      // row positions. Keep the existing hosts and the exact scroll offset.
      let updateInPlace = rowsChanged && !expansionChanged && !positions.isEmpty
        && old.rows.elementsEqual(next.rows, by: { $0.id == $1.id && $0.Date == $1.Date && $0.Count == $1.Count })
      if appended {
        appendPositions(old.rows.count..<next.rows.count)
        table.noteNumberOfRowsChanged()
      } else if positions.isEmpty || expansionChanged || (rowsChanged && !updateInPlace) {
        positions.removeAll(keepingCapacity: true)
        appendPositions(next.rows.indices)
        table.reloadData()
        lastRequestedCount = 0
      }
      if layoutChanged {
        table.noteHeightOfRows(withIndexesChanged: IndexSet(integersIn: positions.indices))
      }
      let refreshVisible = old.appearance != next.appearance || old.opened != next.opened || old.checked != next.checked
      if refreshVisible || updateInPlace {
        let visible = table.rows(in: table.visibleRect)
        for index in visible.location..<NSMaxRange(visible) where positions.indices.contains(index) {
          let parent = positions[index].parent
          if !refreshVisible && old.rows[parent] == next.rows[parent] { continue }
          if let host = table.view(atColumn: 0, row: index, makeIfNecessary: false) as? NSHostingView<Row> {
            host.rootView = content(at: index)
          }
        }
      }
      if next.target != shownTarget {
        shownTarget = next.target
        if let target = next.target, let index = positions.firstIndex(where: { $0.child == nil && next.rows[$0.parent].id == target }) {
          DispatchQueue.main.async { [weak table, weak self] in
            guard self?.shownTarget == target, let table, index < table.numberOfRows else { return }
            table.scrollRowToVisible(index)
          }
        }
      }
    }

    private func appendPositions(_ indices: Range<Int>) {
      for parent in indices {
        positions.append(Position(parent: parent, child: nil, day: startsDay(parent)))
        if let children = list.expanded[list.rows[parent].id] {
          for child in children.indices { positions.append(Position(parent: parent, child: child, day: false)) }
        }
      }
    }

    private func content(at index: Int) -> Row {
      let position = positions[index]
      let parent = list.rows[position.parent]
      let child = position.child.flatMap { list.expanded[parent.id]?[$0] }
      return list.content(parent, position.day, child)
    }

    private func startsDay(_ i: Int) -> Bool {
      i == 0 || !Calendar.current.isDate(Date(timeIntervalSince1970: Double(list.rows[i].Date)),
        inSameDayAs: Date(timeIntervalSince1970: Double(list.rows[i-1].Date)))
    }

    @objc func didScroll(_ note: Notification) {
      guard let clip = note.object as? NSClipView, let table = clip.documentView as? NSTableView else { return }
      let viewport = clip.documentVisibleRect
      let index = table.rows(in: viewport).location
      if positions.indices.contains(index) { list.visibleStart(positions[index].parent) }
      let forward = viewport.minY > priorOffset
      priorOffset = viewport.minY
      guard table.bounds.maxY - viewport.maxY <= min(600, viewport.height * 0.75) else {
        lastRequestedCount = 0
        return
      }
      guard forward, viewport.minY > 0, list.rows.count != lastRequestedCount else { return }
      lastRequestedCount = list.rows.count
      DispatchQueue.main.async { [weak self] in self?.list.extend() }
    }

    func numberOfRows(in tableView: NSTableView) -> Int { positions.count }

    func tableView(_ tableView: NSTableView, heightOfRow row: Int) -> CGFloat {
      let font = list.appearance.listFont
      let p = positions[row]
      let height = p.child == nil
        ? list.appearance.layout.height(font: font, group: list.rows[p.parent].Count > 1, buttons: list.appearance.buttons)
        : MailListLayout.memberHeight(font)
      return height + 1 + (p.day ? 29 : 0)
    }

    func tableView(_ tableView: NSTableView, shouldSelectRow row: Int) -> Bool { false }

    func tableView(_ tableView: NSTableView, viewFor tableColumn: NSTableColumn?, row: Int) -> NSView? {
      let identifier = NSUserInterfaceItemIdentifier("letter")
      let view = content(at: row)
      if let host = tableView.makeView(withIdentifier: identifier, owner: self) as? NSHostingView<Row> {
        host.rootView = view
        return host
      }
      let host = NSHostingView(rootView: view)
      host.sizingOptions = []
      host.identifier = identifier
      return host
    }
  }
}
