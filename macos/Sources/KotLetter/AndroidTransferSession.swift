import Foundation
import Combine
import CoreGraphics
import LocalAuthentication

// One short-lived process per QR. No listener exists at app startup.
@MainActor final class AndroidTransferSession: ObservableObject {
  enum Stage {
    case idle, starting, waiting(CGImage), confirm(String), sending, sent, failed(String)
    case offered, requested([AndroidTransfer.Account]), authenticating
  }
  @Published private(set) var stage = Stage.idle
  private var process: Process?
  private var writer: FileHandle?
  private var offer: AndroidTransfer?
  private var authentication: LAContext?
  private let writes = DispatchQueue(label: "ru.kotletter.transfer.write")

  private struct Event: Decodable {
    let event: String
    let value: String?
  }

  func start() {
    guard let url = Bundle.main.url(forAuxiliaryExecutable: "kotletter-transfer") else {
      fail(L("transferComponentMissing"))
      return
    }
    start(executable: url)
  }

  func start(executable url: URL) {
    cancel()
    let worker = Process()
    let input = Pipe(), output = Pipe()
    worker.executableURL = url
    worker.standardInput = input
    worker.standardOutput = output
    worker.standardError = FileHandle.nullDevice
    let descriptor = input.fileHandleForWriting
    guard fcntl(descriptor.fileDescriptor, F_SETNOSIGPIPE, 1) == 0 else {
      fail(L("transferFailed"))
      return
    }
    do { try worker.run() } catch {
      fail(L("transferFailed"))
      return
    }
    process = worker
    writer = descriptor
    stage = .starting
    write(Data("start\n".utf8))
    // Blocking pipe I/O stays off the SwiftUI thread. All updates are ordered
    // and tied to the exact process, including EOF after cancel and retry.
    DispatchQueue.global(qos: .userInitiated).async { [weak self] in
      var line = Data()
      let handle = output.fileHandleForReading
      while true {
        let bytes = handle.availableData
        if bytes.isEmpty { break }
        for byte in bytes {
          if byte == 10 {
            let event = try? JSONDecoder().decode(Event.self, from: line)
            DispatchQueue.main.async { [weak self] in self?.accept(event, from: worker) }
            line.removeAll(keepingCapacity: true)
          } else if line.count < 4096 { line.append(byte) }
          else {
            DispatchQueue.main.async { [weak self] in self?.accept(nil, from: worker) }
            return
          }
        }
      }
      DispatchQueue.main.async { [weak self] in self?.accept(nil, from: worker) }
    }
  }

  private func accept(_ event: Event?, from worker: Process) {
    guard worker === process else { return }
    let value = event?.value ?? ""
    switch (stage, event?.event) {
    case (.starting, "qr"):
      if let image = AndroidTransfer.qr(value) { stage = .waiting(image) }
      else { fail(L("transferFailed")) }
    case (.waiting, "code"):
      guard value.range(of: #"^[A-Fa-f0-9]{4} [A-Fa-f0-9]{4}$"#, options: .regularExpression) != nil else {
        fail(L("transferFailed"))
        return
      }
      stage = .confirm(value)
    case (.offered, "request"):
      let refs = value.components(separatedBy: ",")
      guard let offer, let accounts = try? offer.requested(refs) else {
        fail(L("transferFailed"))
        return
      }
      stage = .requested(accounts)
    case (.sending, "done"), (.offered, "done"):
      cancel()
      stage = .sent
    case (_, "error"):
      switch value {
      case "expired": fail(L("transferExpired"))
      case "network": fail(L("transferNetwork"))
      default: fail(L("transferFailed"))
      }
    default:
      fail(L("transferFailed"))
    }
  }

  func approve(_ payload: Data, offer: AndroidTransfer? = nil) {
    guard case .confirm = stage else { return }
    self.offer = offer?.passwordRefs == nil ? nil : offer
    stage = self.offer == nil ? .sending : .offered
    write(payload + Data([10]))
  }

  func authorize(passwords: @escaping @MainActor (AndroidTransfer, [String]) throws -> Data) {
    guard case .requested(let accounts) = stage, let offer, let worker = process else { return }
    let auth = LAContext()
    authentication = auth
    stage = .authenticating
    let reason = L("transferAuthReason", accounts.count)
    auth.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) { [weak self] success, _ in
      DispatchQueue.main.async { [weak self] in
        guard let self, self.process === worker, let current = self.authentication,
              worker.isRunning, case .authenticating = self.stage else { return }
        self.authentication = nil
        current.invalidate()
        guard success else { self.fail(L("transferAuthDenied")); return }
        do {
          let frame = try passwords(offer, accounts.map(\.ref))
          guard self.process === worker, case .authenticating = self.stage else { return }
          self.offer = nil
          self.stage = .sending
          self.write(frame)
        } catch { self.fail(L("transferChanged")) }
      }
    }
  }

  private func write(_ data: Data) {
    guard let writer, let worker = process else { return }
    writes.async { [weak self] in
      var buffer = data
      defer { buffer.resetBytes(in: 0..<buffer.count) }
      do { try writer.write(contentsOf: buffer) }
      catch { DispatchQueue.main.async { [weak self] in self?.accept(nil, from: worker) } }
    }
  }

  func fail(_ issue: String) {
    cancel()
    stage = .failed(issue)
  }

  func cancel() {
    authentication?.invalidate()
    authentication = nil
    offer = nil
    if let writer { writes.async { try? writer.close() } }
    if let process, process.isRunning { process.terminate() }
    writer = nil
    process = nil
    stage = .idle
  }
}
