import Foundation

private struct Envelope<T: Decodable & Sendable>: Decodable {
  var result: T?
  var error: String?
  var diagnostic: SyncDiagnostic?
  var progress: ProgressEvent?
}
// Owns one sync or a disposable read-only request. Cancellation before launch and
// cancellation while waiting for the worker use the same lock.
final class SyncWorker: @unchecked Sendable {
  private let lock = NSLock()
  private var process: Process?
  private var cancelled = false
  private var wakePipe: FileHandle?

  // Only the visible-folder reader accepts wake hints after the request.
  // A full pipe already contains a hint. Never block the main thread or
  // allow an exiting child to send SIGPIPE to the application.
  func allowWake(_ handle: FileHandle?) {
    lock.lock()
    defer { lock.unlock() }
    wakePipe = nil
    guard let handle, !cancelled else { return }
    let fd = handle.fileDescriptor
    let flags = fcntl(fd, F_GETFL)
    if flags >= 0, fcntl(fd, F_SETNOSIGPIPE, 1) == 0, fcntl(fd, F_SETFL, flags | O_NONBLOCK) == 0 {
      wakePipe = handle
    }
  }
  func wake() {
    lock.lock()
    defer { lock.unlock() }
    guard let wakePipe, !cancelled else { return }
    var newline: UInt8 = 10
    _ = Darwin.write(wakePipe.fileDescriptor, &newline, 1)
  }
  func launch(_ child: Process) throws {
    lock.lock()
    defer { lock.unlock() }
    guard !cancelled else { throw CancellationError() }
    try child.run()
    process = child
  }
  func stop() {
    lock.lock()
    defer { lock.unlock() }
    cancelled = true
    wakePipe = nil
    if let process, process.isRunning { process.terminate() }
  }
}

enum Bridge {
  static func call<T: Decodable & Sendable>(
    _ request: Request, as: T.Type, worker: SyncWorker? = nil,
    retry: @escaping @MainActor (SyncDiagnostic) -> Void = { _ in },
    progress: @escaping @MainActor (ProgressEvent) -> Void = { _ in }
  ) async throws -> T {
    // Process and pipe I/O are blocking. Leave Swift's cooperative threads
    // available for the UI, even with multiple slow IMAP sessions.
    try await withCheckedThrowingContinuation { continuation in
      DispatchQueue.global(qos: .userInitiated).async {
        let result = Result { try run(request, as: T.self, worker: worker, retry: retry, progress: progress) }
        // Deliver completion after all progress notifications on the same queue.
        DispatchQueue.main.async { continuation.resume(with: result) }
      }
    }
  }

  private static func run<T: Decodable & Sendable>(
    _ request: Request, as: T.Type, worker: SyncWorker?,
    retry: @escaping @MainActor (SyncDiagnostic) -> Void,
    progress: @escaping @MainActor (ProgressEvent) -> Void
  ) throws -> T {
    guard let url = Bundle.main.url(forAuxiliaryExecutable: "kotletter-mail") else {
      throw Failure(L("theMailComponentIsMissingFrom"))
    }
    let process = Process()
    let input = Pipe()
    let output = Pipe()
    process.executableURL = url
    process.standardInput = input
    process.standardOutput = output
    process.standardError = FileHandle.nullDevice
    // Keep the verified descriptor alive until this worker has finished.
    // Go checks this live device/inode pair after opening its own directory.
    var request = request
    let store: AttachmentStore?
    switch request.action {
    case "sync", "syncDrafts", "removeFolders", "restore", "send", "sendMailing", "resolvePendingSent", "cleanDiscardedFiles",
         "editDraft", "createMailing":
      let paths = Locations(root: URL(fileURLWithPath: request.root, isDirectory: true),
                            attachments: URL(fileURLWithPath: request.attachments, isDirectory: true))
      if request.action == "editDraft" || request.action == "createMailing" {
        // Text-only drafts can still be edited without access to attachments.
        store = try? paths.verifiedAttachments()
      } else {
        store = try paths.verifiedAttachments()
      }
    default: store = nil
    }
    defer { withExtendedLifetime(store) {} }
    request.attachmentRoot = store?.identity
    var data = try JSONEncoder().encode(request)
    data.append(10)
    if let worker { try worker.launch(process) } else { try process.run() }
    // The worker publishes its final envelope after committing the operation.
    // Foundation reaps it asynchronously. waitUntilExit can stall on a
    // cooperative executor thread even after the subprocess has exited.
    var receivedFinal = false
    defer {
      if request.action == "watchVisible" { worker?.allowWake(nil) }
      try? input.fileHandleForWriting.close()
      if !receivedFinal && process.isRunning { process.terminate() }
    }
    try input.fileHandleForWriting.write(contentsOf: data)
    if request.action == "watchVisible" { worker?.allowWake(input.fileHandleForWriting) }
    // The sync worker watches stdin for EOF to detect the app quitting.
    var pending = Data()
    while true {
      let chunk = output.fileHandleForReading.availableData
      if chunk.isEmpty { break }
      // Scan only the new bytes. A single thread can span thousands of pipe reads.
      var start = chunk.startIndex
      while let end = chunk[start...].firstIndex(of: 10) {
        pending.append(contentsOf: chunk[start..<end])
        let event = try JSONDecoder().decode(Envelope<T>.self, from: pending)
        pending.removeAll(keepingCapacity: true)
        start = chunk.index(after: end)
        if let message = event.error {
          receivedFinal = true
          throw Failure(WorkerText.localized(message), diagnostic: event.diagnostic)
        }
        if let detail = event.diagnostic { DispatchQueue.main.async { retry(detail) } }
        if let update = event.progress { DispatchQueue.main.async { progress(update) } }
        if let value = event.result { receivedFinal = true; return value }
      }
      pending.append(contentsOf: chunk[start...])
    }
    throw Failure(L("theMailComponentExitedBeforeConfirming"),
      diagnostic: SyncDiagnostic(stage: .worker, reason: .worker_exit))
  }
}
