import Darwin
import Foundation

struct DiagnosticServiceUsage: Codable {
  var count = 0
  var residentBytes: UInt64 = 0
  var cpuSeconds = 0.0
}

// XPC services are launched by launchd. They are outside RUSAGE_CHILDREN.
// Only aggregate counts, RSS and observed CPU time leave this sampler.
struct DiagnosticServices {
  enum Role { case vault, webKit }
  struct Instance: Hashable {
    let pid: pid_t
    let seconds: UInt64
    let microseconds: UInt64
  }
  struct Reading {
    let instance: Instance
    let role: Role
    let bytes: UInt64
    let cpu: Double
  }
  struct Totals {
    var vault = DiagnosticServiceUsage()
    var webKit = DiagnosticServiceUsage()
  }
  private var previous: [Instance: Double] = [:]
  private var totals = Totals()

  // Retain CPU already observed for exited processes. A reused PID has a
  // different start time. Never accumulate the same lifetime twice.
  mutating func accumulate(_ readings: [Reading]) -> Totals {
    var next: [Instance: Double] = [:]
    var snapshot = Totals()
    snapshot.vault.cpuSeconds = totals.vault.cpuSeconds
    snapshot.webKit.cpuSeconds = totals.webKit.cpuSeconds
    for value in readings where next[value.instance] == nil {
      let last = previous[value.instance] ?? 0
      let delta = max(0, value.cpu - last)
      next[value.instance] = max(last, value.cpu)
      switch value.role {
      case .vault:
        snapshot.vault.count += 1
        snapshot.vault.residentBytes += value.bytes
        snapshot.vault.cpuSeconds += delta
      case .webKit:
        snapshot.webKit.count += 1
        snapshot.webKit.residentBytes += value.bytes
        snapshot.webKit.cpuSeconds += delta
      }
    }
    previous = next
    totals = snapshot
    return snapshot
  }

  private static let vaultPath = Bundle.main.bundleURL
    .appendingPathComponent("Contents/XPCServices/KotLetterVault.xpc/Contents/MacOS/KotLetterVault").path
  private static let webPaths = Set(["WebContent", "Networking", "GPU"].flatMap { name in
    let path = "/System/Library/Frameworks/WebKit.framework/Versions/A/XPCServices/com.apple.WebKit.\(name).xpc/Contents/MacOS/com.apple.WebKit.\(name)"
    // proc_pidpath can report the underlying OS cryptex mount.
    return [path, "/System/Volumes/Preboot/Cryptexes/OS" + path]
  })
  static func role(path: String) -> Role? {
    if path == vaultPath { return .vault }
    return webPaths.contains(path) ? .webKit : nil
  }

  // Private Darwin PROC_PIDCOALITIONINFO. For this personal diagnostic build
  // require the known layout and both resource & jetsam groups. No name-only
  // fallback on systems without this facility or for terminal-launched tools.
  private static func groups(_ pid: pid_t) -> (UInt64, UInt64)? {
    var ids: (UInt64, UInt64, UInt64, UInt64, UInt64) = (0, 0, 0, 0, 0)
    let size = Int32(MemoryLayout.size(ofValue: ids))
    guard proc_pidinfo(pid, 20, 0, &ids, size) == size, ids.0 > 1, ids.1 > 1 else { return nil }
    return (ids.0, ids.1)
  }

  private static func candidates() -> [pid_t]? {
    var capacity = 1024
    while capacity <= 32768 {
      var pids = [pid_t](repeating: 0, count: capacity)
      let n = pids.withUnsafeMutableBytes {
        proc_listpids(UInt32(PROC_UID_ONLY), geteuid(), $0.baseAddress, Int32($0.count))
      }
      let stride = MemoryLayout<pid_t>.stride
      guard n > 0, Int(n) % stride == 0 else { return nil }
      if Int(n) < capacity * stride { return Array(pids.prefix(Int(n) / stride)) }
      capacity *= 2
    }
    return nil
  }

  mutating func sample() -> Totals? {
    guard getppid() == 1, Bundle.main.bundleURL.pathExtension == "app",
      let own = Self.groups(getpid()), let pids = Self.candidates(), pids.contains(getpid()) else { return nil }
    var base = mach_timebase_info_data_t()
    guard mach_timebase_info(&base) == KERN_SUCCESS, base.denom > 0 else { return nil }
    var readings: [Reading] = []
    for pid in pids where pid > 1 && pid != getpid() {
      guard let groups = Self.groups(pid), groups == own else { continue }
      var info = proc_taskallinfo()
      let size = Int32(MemoryLayout<proc_taskallinfo>.stride)
      guard proc_pidinfo(pid, PROC_PIDTASKALLINFO, 0, &info, size) == size else { return nil }
      guard info.pbsd.pbi_ppid == 1, info.pbsd.pbi_uid == geteuid() else { continue }
      var path = [CChar](repeating: 0, count: 4096)
      guard proc_pidpath(pid, &path, 4096) > 0, let current = Self.groups(pid), current == own else { return nil }
      guard let role = Self.role(path: String(cString: path)) else { continue }
      let identity = Instance(pid: pid, seconds: info.pbsd.pbi_start_tvsec, microseconds: info.pbsd.pbi_start_tvusec)
      let ticks = info.ptinfo.pti_total_user + info.ptinfo.pti_total_system
      let cpu = Double(ticks) * Double(base.numer) / Double(base.denom) / 1_000_000_000
      readings.append(Reading(instance: identity, role: role, bytes: info.ptinfo.pti_resident_size, cpu: cpu))
    }
    return accumulate(readings)
  }
}
