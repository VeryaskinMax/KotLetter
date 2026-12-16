import AppKit

@main struct ProfileReorderTests {
  @MainActor static func main() async throws {
    let drag = ProfileReorderController()
    let viewport = NSView(frame: CGRect(x: 0, y: 0, width: 220, height: 600))
    drag.viewport = viewport
    let a = UUID(), b = UUID(), c = UUID()
    drag.frames = [
      a: CGRect(x: 0, y: 0, width: 205, height: 180),
      b: CGRect(x: 0, y: 196, width: 205, height: 60),
      c: CGRect(x: 0, y: 272, width: 205, height: 310),
    ]
    let start = CGPoint(x: 75, y: 288)
    let top = CGPoint(x: 90, y: 18)
    var moves: [UUID] = []
    func settle(_ point: CGPoint?) async throws {
      drag.finish(at: point) { source, target in
        precondition(source == c)
        moves.append(target)
      }
      for _ in 0..<120 where drag.flight != nil {
        try await Task.sleep(for: .milliseconds(16))
      }
      precondition(drag.flight == nil, "Landing did not complete")
    }
    drag.update(source: c, start: start, point: top)
    precondition(drag.flight?.origin == CGPoint(x: 15, y: 2), "Lost the mouse grab offset")
    precondition(drag.flight?.target == a && drag.displacement(of: a) == 326 && drag.displacement(of: b) == 326)
    precondition(moves.isEmpty, "A preview must not save the order")
    try await settle(top)
    precondition(moves == [a])
    print("PASS whole block follows pointer and shifts both unequal neighbours before committing once")

    drag.update(source: c, start: start, point: top)
    try await settle(CGPoint(x: 350, y: 18))
    precondition(moves == [a] && drag.displacement(of: a) == 0)
    print("PASS release outside cancels an already valid preview")

    drag.update(source: c, start: start, point: CGPoint(x: 75, y: 270))
    precondition(drag.flight?.target == c)
    try await settle(CGPoint(x: 75, y: 270))
    precondition(moves == [a])
    print("PASS early release returns to original slot")

    drag.update(source: c, start: start, point: top)
    try await settle(nil)
    precondition(moves == [a])
    print("PASS cancellation discards preview")
  }
}
