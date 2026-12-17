import Foundation

@main struct SparkleSignatureTests {
  static func main() throws {
    let root = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
    let helper = root.appendingPathComponent("Contents/Helpers/KotLetterUpdater.app")
    let rule = VaultPolicy.requirement("ru.kotletter.desktop.updater")
    precondition(UpdaterSignature.valid(helper, requirement: rule))
    precondition(!UpdaterSignature.valid(helper, requirement: VaultPolicy.requirement("ru.kotletter.desktop")))
    let scratch = URL(fileURLWithPath: CommandLine.arguments[2], isDirectory: true)
    let copy = scratch.appendingPathComponent("KotLetterUpdater.app")
    try FileManager.default.copyItem(at: helper, to: copy)
    precondition(UpdaterSignature.valid(copy, requirement: rule))
    let binary = copy.appendingPathComponent("Contents/Frameworks/Sparkle.framework/Versions/B/Sparkle")
    let handle = try FileHandle(forWritingTo: binary)
    try handle.truncate(atOffset: 1024)
    try handle.close()
    precondition(!UpdaterSignature.valid(copy, requirement: rule))
    print("PASS signed updater, unexpected identity and tampered nested framework")
  }
}
