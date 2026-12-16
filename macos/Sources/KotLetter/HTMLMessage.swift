import AppKit
import SwiftUI
import WebKit

// The decision belongs to this copy of the message, even when two accounts
// have identical local row IDs. Only explicit sender exceptions are persisted.
struct ProtectedMessageBody: View {
  let message: Letter
  let profileID: UUID
  let files: URL
  let fontSize: Double
  let viewportHeight: CGFloat
  var selectedText: (String) -> Void = { _ in }
  @EnvironmentObject private var model: MailModel
  @ViewState private var revealed: String?

  var body: some View {
    let sender = message.Address.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    let key = profileID.uuidString + "/" + String(message.ID) + "/" + sender
    let allowed = model.prefs.allowsImages(from: sender, in: profileID, requested: revealed == key)
    if model.prefs.imageLoading == .ask, !allowed,
      message.ExternalImages == true || HTMLMessage.hasRemoteImages(message.HTML) {
      ViewThatFits(in: .horizontal) {
        HStack(spacing: 10) { imageActions(sender, key) }
        VStack(alignment: .leading, spacing: 6) { imageActions(sender, key) }
      }
      .font(.callout).padding(10).frame(maxWidth: .infinity, alignment: .leading)
      .background(MailStyle.sidebar, in: RoundedRectangle(cornerRadius: 8))
    }
    MessageBody(message: message, files: files, fontSize: fontSize, viewportHeight: viewportHeight,
                selectedText: selectedText, allowRemote: allowed)
      .id(key)
      .onChange(of: model.prefs.imageLoading) { revealed = nil }
  }

  @ViewBuilder private func imageActions(_ sender: String, _ key: String) -> some View {
    Label(L("remoteImagesAreHidden"), systemImage: "photo").foregroundStyle(MailStyle.muted)
    Button(L("showImages")) { revealed = key }
      .buttonStyle(MailButtonStyle()).foregroundStyle(Color.accentColor)
      .accessibilityIdentifier("images-once")
    if !sender.isEmpty {
      Button(L("alwaysAllowThisSender")) {
        guard var profile = model.prefs.profiles.first(where: { $0.id == profileID }) else { return }
        profile.imageSenders = Array(Set((profile.imageSenders ?? []) + [sender])).sorted()
        do { try model.replace(profile) } catch { model.alert = error.localizedDescription }
      }.buttonStyle(MailButtonStyle()).foregroundStyle(Color.accentColor)
        .help(L("allowRemoteImagesInMessagesFrom") + sender)
        .accessibilityIdentifier("images-sender")
    }
  }
}

extension Preferences {
  func allowsImages(from address: String, in id: UUID, requested: Bool = false) -> Bool {
    switch imageLoading {
    case .always: return true
    case .never: return false
    case .ask: if requested { return true }
    }
    guard !address.isEmpty else { return false }
    return profiles.first(where: { $0.id == id })?.imageSenders?.contains(address.lowercased()) == true
  }
}

struct MessageBody: View {
  let message: Letter
  let files: URL
  let fontSize: Double
  let viewportHeight: CGFloat
  var selectedText: (String) -> Void = { _ in }
  var allowRemote = false
  @ViewState private var height = 220.0

  var body: some View {
    if let html = message.HTML, !html.isEmpty {
      HTMLMessage(
        html: html, attachments: message.Files ?? [], directory: files, fontSize: fontSize,
        viewportHeight: viewportHeight, height: $height, selectedText: selectedText, allowRemote: allowRemote
      )
      .frame(maxWidth: .infinity).frame(height: min(viewportHeight, height))
    } else {
      SelectableBody(text: message.displayedBody, font: fontSize, selectedText: selectedText)
    }
  }
}

struct DraftOriginal: View {
  let profile: Profile
  let key: String
  let parent: String
  let height: CGFloat
  @EnvironmentObject private var model: MailModel
  @ViewState private var original: Letter?
  @ViewState private var notice: String?

  var body: some View {
    VStack(alignment: .leading, spacing: 8) {
      Text(L("originalMessage")).font(.headline)
      if let original {
        Text(original.displaySubject).bold()
        HStack {
          Text(original.Sender == original.Address ? original.Address : [original.Sender, original.Address].filter { !$0.isEmpty }.joined(separator: " · "))
          Spacer()
          Text(Date(timeIntervalSince1970: Double(original.Date)).mailDate(date: .abbreviated, time: .shortened))
        }.font(.caption).foregroundStyle(MailStyle.muted)
        Divider()
        ProtectedMessageBody(message: original, profileID: profile.id, files: model.paths.attachments.appendingPathComponent(profile.id.uuidString),
                    fontSize: model.prefs.message, viewportHeight: max(180, height - 220))
      } else if let notice { Text(notice).foregroundStyle(MailStyle.muted) }
      else { ProgressView().controlSize(.small) }
    }
    .padding(12).frame(maxWidth: .infinity, alignment: .leading)
    .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(MailStyle.line).allowsHitTesting(false))
    .accessibilityIdentifier("draft-original")
    .task {
      var request = model.request("draftOriginal", profile)
      request.id = Int64(key) ?? 0
      request.name = parent
      do {
        let items = try await model.call(request, [Letter].self)
        guard !Task.isCancelled else { return }
        original = items.first
        if original == nil { notice = L("theOriginalMessageIsNotAvailable") }
      } catch { if !Task.isCancelled { notice = L("couldNotOpenTheOriginalMessage") } }
    }
  }
}

private struct SelectableBody: NSViewRepresentable {
  let text: String
  let font: Double
  let selectedText: (String) -> Void
  final class Coordinator: NSObject, NSTextViewDelegate {
    var selected: (String) -> Void
    init(_ selected: @escaping (String) -> Void) { self.selected = selected }
    func textViewDidChangeSelection(_ info: Notification) {
      guard let view = info.object as? NSTextView else { return }
      selected((view.string as NSString).substring(with: view.selectedRange()))
    }
  }
  static let detector = try? NSDataDetector(types: NSTextCheckingResult.CheckingType.link.rawValue)
  func makeCoordinator() -> Coordinator { Coordinator(selectedText) }
  func makeNSView(context: Context) -> NSTextView {
    let v = NSTextView()
    v.isEditable = false
    v.isSelectable = true
    v.drawsBackground = false
    v.textContainerInset = .zero
    v.textContainer?.lineFragmentPadding = 0
    v.textContainer?.widthTracksTextView = true
    v.delegate = context.coordinator
    return v
  }
  func updateNSView(_ v: NSTextView, context: Context) {
    context.coordinator.selected = selectedText
    if v.string != text || v.font?.pointSize != CGFloat(font) {
      let content = NSMutableAttributedString(
        string: text,
        attributes: [.font: NSFont.systemFont(ofSize: font), .foregroundColor: NSColor.labelColor])
      let range = NSRange(location: 0, length: content.length)
      for match in Self.detector?.matches(in: text, range: range) ?? [] {
        if let url = match.url,
          ["http", "https", "mailto"].contains(url.scheme?.lowercased() ?? "")
        {
          content.addAttribute(.link, value: url, range: match.range)
        }
      }
      v.textStorage?.setAttributedString(content)
    }
  }
  func sizeThatFits(_ proposal: ProposedViewSize, nsView: NSTextView, context: Context) -> CGSize? {
    guard let width = proposal.width, let container = nsView.textContainer,
      let layout = nsView.layoutManager
    else { return nil }
    container.containerSize = CGSize(width: width, height: CGFloat.greatestFiniteMagnitude)
    layout.ensureLayout(for: container)
    return CGSize(
      width: width, height: max(font * 1.4, ceil(layout.usedRect(for: container).height)))
  }
}

final class MessageImages: NSObject, WKURLSchemeHandler {
  let files: [String: Attachment]
  let directory: URL
  init(_ attachments: [Attachment], _ directory: URL) {
    files = Dictionary(attachments.map { ($0.Key, $0) }, uniquingKeysWith: { first, _ in first })
    self.directory = directory
  }
  func webView(_ webView: WKWebView, start task: WKURLSchemeTask) {
    guard let url = task.request.url, url.host == "local", let f = files[url.lastPathComponent],
      f.Key.utf8.count == 64,
      f.Key.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }),
      let media = f.Media,
      ["image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/avif"].contains(
        media),
      let data = try? Data(
        contentsOf: directory.appendingPathComponent(f.Key), options: .mappedIfSafe)
    else {
      task.didFailWithError(URLError(.fileDoesNotExist))
      return
    }
    task.didReceive(
      URLResponse(
        url: url, mimeType: media, expectedContentLength: data.count, textEncodingName: nil))
    task.didReceive(data)
    task.didFinish()
  }
  func webView(_ webView: WKWebView, stop task: WKURLSchemeTask) {}
}
// Keep the browser's layout viewport independent of the height reported by the
// email. Only the enclosing clip shrinks for short messages.
final class MailViewport: NSView {
  let web: WKWebView
  var browserHeight: CGFloat { didSet { if browserHeight != oldValue { needsLayout = true } } }
  override var isFlipped: Bool { true }
  init(web: WKWebView, height: CGFloat) {
    self.web = web
    browserHeight = height
    super.init(frame: .zero)
    wantsLayer = true
    layer?.masksToBounds = true
    addSubview(web)
  }
  required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }
  override func layout() {
    super.layout()
    web.frame = NSRect(x: 0, y: 0, width: bounds.width, height: browserHeight)
  }
}
struct HTMLMessage: NSViewRepresentable {
  let html: String
  let attachments: [Attachment]
  let directory: URL
  let fontSize: Double
  let viewportHeight: CGFloat
  @Binding var height: Double
  var selectedText: (String) -> Void = { _ in }

  var allowRemote = false
  // Cached messages may predate ExternalImages. Include CSS backgrounds and
  // quoted image-set candidates, without prompting for data: or CID images.
  static func hasRemoteImages(_ html: String?) -> Bool {
    guard let html, html.contains("//") else { return false }
    return html.range(
      of: #"(?i)(?:\b(?:src|background)\s*=|url\s*\(|image-set\s*\(|,)\s*(?:["']|&quot;|&#3[49];)?\s*(?:https:)?//"#,
      options: .regularExpression) != nil
  }

  static func document(_ html: String, font: Double, allowRemote: Bool = false) -> String {
    let remote = allowRemote ? " https:" : ""
    let policy =
      "default-src 'none'; script-src 'none'; style-src 'unsafe-inline'; img-src data: kotletter-image:\(remote); form-action 'none'; base-uri 'none'; frame-src 'none'; connect-src 'none'"
    let header = """
      <meta http-equiv="Content-Security-Policy" content="\(policy)"><meta name="referrer" content="no-referrer">
      <style>html{background:white;color:#222}body{margin:8px;font: \(font)px -apple-system,sans-serif;overflow-wrap:anywhere}img{max-width:100%}table{max-width:100%}html,body{height:auto!important;min-height:0!important}body{display:flow-root}</style>
      """
    // Never search untrusted HTML for the head tag. A leading comment could
    // otherwise swallow the policy. WebKit merges the incoming document tags.
    return "<!doctype html><html><head>" + header + html + "</html>"
  }
  class Coordinator: NSObject, WKNavigationDelegate, WKScriptMessageHandler {
    var owner: HTMLMessage
    var loaded = false
    var wheelMonitor: Any?
    var canScrollUp = false, canScrollDown = false
    func forwardWheel(over web: WKWebView) {
      wheelMonitor = NSEvent.addLocalMonitorForEvents(matching: .scrollWheel) {
        [weak self, weak web] event in
        guard let self, let web, let window = web.window,
          abs(event.scrollingDeltaY) > abs(event.scrollingDeltaX),
          let pane = web.enclosingScrollView
        else { return event }
        let point: NSPoint
        if let source = event.window {
          guard source === window else { return event }
          point = event.locationInWindow
        } else {
          let target = event.cgEvent?.getIntegerValueField(.mouseEventWindowUnderMousePointer) ?? 0
          let hit =
            target > 0
            ? Int(target)
            : NSWindow.windowNumber(at: event.locationInWindow, belowWindowWithWindowNumber: 0)
          guard hit == window.windowNumber else { return event }
          point = window.convertPoint(fromScreen: event.locationInWindow)
        }
        guard let clip = web.superview, clip.visibleRect.contains(clip.convert(point, from: nil))
        else { return event }
        if event.scrollingDeltaY < 0 ? self.canScrollDown : self.canScrollUp {
          let pixels =
            -event.scrollingDeltaY
            * (event.hasPreciseScrollingDeltas ? 1 : max(1, pane.verticalLineScroll))
          web.callAsyncJavaScript(
            "window.scrollBy(0,dy)", arguments: ["dy": pixels], in: nil, in: .defaultClient,
            completionHandler: nil)
        } else {
          pane.scrollWheel(with: event)
        }
        return nil
      }
    }
    init(_ value: HTMLMessage) { owner = value }
    func userContentController(
      _ controller: WKUserContentController, didReceive message: WKScriptMessage
    ) {
      if message.name == "selection", let text = message.body as? String {
        owner.selectedText(text)
        return
      }
      if let metrics = message.body as? [Double], metrics.count == 3,
        metrics.allSatisfy({ $0.isFinite })
      {
        let next = max(50, metrics[0])
        canScrollUp = metrics[1] > 1
        canScrollDown = metrics[2] > 1
        if abs(owner.height - next) > 1 { owner.height = next }
      }
    }
    func webView(
      _ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
      decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
      if action.navigationType == .linkActivated, let url = action.request.url,
        ["http", "https", "mailto"].contains(url.scheme?.lowercased() ?? "")
      {
        NSWorkspace.shared.open(url)
      }
      decisionHandler(
        action.navigationType == .other && action.targetFrame?.isMainFrame == true
          && action.request.url?.absoluteString == "about:blank" ? .allow : .cancel)
    }
  }
  func makeCoordinator() -> Coordinator { Coordinator(self) }
  func makeNSView(context: Context) -> MailViewport {
    let cfg = WKWebViewConfiguration()
    cfg.websiteDataStore = .nonPersistent()
    cfg.defaultWebpagePreferences.allowsContentJavaScript = false
    cfg.setURLSchemeHandler(MessageImages(attachments, directory), forURLScheme: "kotletter-image")
    let content = cfg.userContentController
    content.add(context.coordinator, contentWorld: .defaultClient, name: "layout")
    content.add(context.coordinator, contentWorld: .defaultClient, name: "selection")
    let linkify = #"""
      const walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);
      const nodes=[];
      while(walker.nextNode()){const n=walker.currentNode;if(!n.parentElement.closest('a,style,script,textarea') && /https?:\/\//i.test(n.data)) nodes.push(n);}
      for(const node of nodes){
        const fragment=document.createDocumentFragment();let end=0;
        for(const m of node.data.matchAll(/https?:\/\/[^\s<>"']+/gi)){
          const href=m[0].replace(/[.,;:!?]+$/,'');fragment.append(node.data.slice(end,m.index));
          const link=document.createElement('a');link.href=href;link.textContent=href;fragment.append(link);end=m.index+href.length;
        }
        fragment.append(node.data.slice(end));node.replaceWith(fragment);
      }
      """#
    let script =
      linkify + "\n" + """
        document.addEventListener("selectionchange", () => window.webkit.messageHandlers.selection.postMessage(String(getSelection())));
        let height = 0, lastHeight = -1, up = false, down = false, pending = false;
        const edges=()=>{
          const y=window.scrollY;
          const bottom=Math.max(document.documentElement.scrollHeight,document.body.scrollHeight)-innerHeight-y;
          // Native wheel routing only needs to know when an edge changes.
          if (lastHeight===height && up===(y>1) && down===(bottom>1)) return;
          lastHeight=height; up=y>1; down=bottom>1;
          window.webkit.messageHandlers.layout.postMessage([height,y,bottom]);
        };
        const measure=()=>{
          const body=document.body;
          if(!body)return;
          const range=document.createRange();range.selectNodeContents(body);
          height=Math.ceil(range.getBoundingClientRect().bottom+window.scrollY+(parseFloat(getComputedStyle(body).marginBottom)||0));
          edges();
        };
        const invalidate=()=>{
          if (pending) return;
          pending=true;
          requestAnimationFrame(()=>{pending=false;measure()});
        };
        new ResizeObserver(invalidate).observe(document.body);
        addEventListener('scroll',edges,{passive:true});
        addEventListener('resize',invalidate);addEventListener('load',invalidate,true);measure();
        """
    content.addUserScript(
      WKUserScript(
        source: script, injectionTime: .atDocumentEnd, forMainFrameOnly: true, in: .defaultClient))
    let web = WKWebView(frame: .zero, configuration: cfg)
    web.navigationDelegate = context.coordinator
    web.allowsMagnification = true
    context.coordinator.forwardWheel(over: web)
    return MailViewport(web: web, height: viewportHeight)
  }
  func updateNSView(_ pane: MailViewport, context: Context) {
    pane.browserHeight = viewportHeight
    let web = pane.web
    let coordinator = context.coordinator
    let changed = !coordinator.loaded || coordinator.owner.fontSize != fontSize || coordinator.owner.html != html
      || coordinator.owner.allowRemote != allowRemote
    coordinator.owner = self
    if changed {
      coordinator.loaded = true
      web.loadHTMLString(Self.document(html, font: fontSize, allowRemote: allowRemote), baseURL: nil)
    }
  }
  static func dismantleNSView(_ pane: MailViewport, coordinator: Coordinator) {
    let web = pane.web
    if let monitor = coordinator.wheelMonitor {
      NSEvent.removeMonitor(monitor)
      coordinator.wheelMonitor = nil
    }
    web.stopLoading()
    web.configuration.userContentController.removeScriptMessageHandler(
      forName: "selection", contentWorld: .defaultClient)
    web.configuration.userContentController.removeScriptMessageHandler(
      forName: "layout", contentWorld: .defaultClient)
  }
}
