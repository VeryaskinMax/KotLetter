import SwiftUI
import UniformTypeIdentifiers
import WebKit
import ImageIO

struct EditorSelection: Equatable {
  var commands = Set<String>()
  var size = 14
  var sizes = [10, 13, 16, 18, 24, 32, 48]
  var block = "p"
  var ink = "#000000"
  var highlight = "transparent"
}

@MainActor final class EditorHandle: ObservableObject {
  weak var web: WKWebView?
  @Published var imageError: String?
  @Published private(set) var selection = EditorSelection()
  func updateSelection(_ value: EditorSelection) {
    if selection != value { selection = value }
  }
  let pasteboard: NSPasteboard
  init(pasteboard: NSPasteboard = .general) { self.pasteboard = pasteboard }
  func pasteImages(from pasteboard: NSPasteboard) -> Bool {
    guard let web else { return false }
    var pictures = [[String: String]]()
    for item in pasteboard.pasteboardItems ?? [] {
      var data = item.data(forType: .png)
      var media = "image/png"
      var name = L("imagePng")
      if data == nil, let jpeg = item.data(forType: NSPasteboard.PasteboardType(UTType.jpeg.identifier)) {
        data = jpeg
        media = "image/jpeg"
        name = L("imageJpg")
      }
      if data == nil, let raw = item.string(forType: .fileURL), let url = URL(string: raw),
        url.isFileURL,
        let type = try? url.resourceValues(forKeys: [.contentTypeKey]).contentType,
        let mime = type.preferredMIMEType,
        ["image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp"].contains(mime)
      {
        data = try? Data(contentsOf: url)
        media = mime
        name = url.lastPathComponent
      }
      if data == nil, let tiff = item.data(forType: .tiff),
        let bitmap = NSBitmapImageRep(data: tiff)
      {
        data = bitmap.representation(using: .png, properties: [:])
      }
      if let data {
        pictures.append([
          "src": "data:" + media + ";base64," + data.base64EncodedString(), "name": name,
        ])
      }
    }
    guard !pictures.isEmpty else { return false }
    insert(pictures, in: web)
    return true
  }
  private func insert(_ pictures: [[String: String]], in web: WKWebView) {
    web.window?.makeFirstResponder(web)
    web.callAsyncJavaScript(
      """
      restoreEditorSelection();
      const html=pictures.map(p=>{const img=document.createElement('img');img.src=p.src;img.alt=p.name;return img.outerHTML;}).join('');
      document.execCommand('insertHTML',false,html+'<br>');
      """, arguments: ["pictures": pictures], in: nil, in: .defaultClient
    ) { _ in }
  }
  func chooseImages() {
    guard let window = web?.window else { return }
    let panel = NSOpenPanel()
    panel.allowedContentTypes = [.image]
    panel.allowsMultipleSelection = true
    panel.prompt = L("paste")
    panel.beginSheetModal(for: window) { response in
      if response == .OK { self.insertImageFiles(panel.urls) }
    }
  }
  func insertImageFiles(_ urls: [URL]) {
    guard let target = web, !urls.isEmpty else { return }
    Task {
      do {
        let pictures = try await Task.detached {
          try urls.map { url -> [String: String] in
            let data = try Data(contentsOf: url)
            guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let identifier = CGImageSourceGetType(source),
              let type = UTType(identifier as String) else { throw Failure(L("unsupportedImage")) }
            let media = type.preferredMIMEType ?? ""
            if ["image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp"].contains(media) {
              return ["src": "data:" + media + ";base64," + data.base64EncodedString(), "name": url.lastPathComponent]
            }
            guard let cg = CGImageSourceCreateImageAtIndex(source, 0, nil),
              let png = NSBitmapImageRep(cgImage: cg).representation(using: .png, properties: [:])
            else { throw Failure(L("couldNotReadTheImage")) }
            return ["src": "data:image/png;base64," + png.base64EncodedString(), "name": url.deletingPathExtension().lastPathComponent + ".png"]
          }
        }.value
        if web === target && target.window != nil { insert(pictures, in: target) }
      } catch { imageError = L("couldNotInsertTheImageCheck") }
    }
  }
  func format(_ command: String, _ value: String = "") {
    guard let web else { return }
    web.window?.makeFirstResponder(web)
    web.callAsyncJavaScript(
      "applyEditorFormat(command, value);",
      arguments: ["command": command, "value": value], in: nil, in: .defaultClient
    ) { _ in }
  }
}

struct RichEditor: NSViewRepresentable {
  @Binding var draft: Draft
  let handle: EditorHandle
  let accent: String
  let font: Double
  var placeholder = L("writeYourMessage")
  var accessibilityTitle = L("messageBody")
  var focusOnOpen = true
  var openLink: (URL) -> Void = { NSWorkspace.shared.open($0) }
  var attach: ([URL]) -> Void = { _ in }

  final class Coordinator: NSObject, WKScriptMessageHandler, WKNavigationDelegate {
    var owner: RichEditor
    init(_ owner: RichEditor) { self.owner = owner }
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
      guard owner.focusOnOpen, let web = webView as? DropEditorWebView else { return }
      web.needsInitialFocus = true
      web.focusIfReady()
    }
    func userContentController(
      _ controller: WKUserContentController, didReceive message: WKScriptMessage
    ) {
      guard message.frameInfo.isMainFrame else { return }
      if message.name == "editorSelection" {
        guard let fields = message.body as? [String: Any], let commands = fields["commands"] as? [String],
          let size = fields["size"] as? Int, let sizes = fields["sizes"] as? [Int], sizes.count == 7,
          let block = fields["block"] as? String, let ink = fields["ink"] as? String,
          let highlight = fields["highlight"] as? String else { return }
        owner.handle.updateSelection(EditorSelection(commands: Set(commands), size: size, sizes: sizes,
          block: block, ink: ink, highlight: highlight))
        return
      }
      if message.name == "editorLink" {
        if let string = message.body as? String, let url = URL(string: string),
          ["https", "http"].contains(url.scheme?.lowercased() ?? ""), url.host?.isEmpty == false {
          owner.openLink(url)
        }
        return
      }
      guard let body = message.body as? [String: String],
        let html = body["html"], let plain = body["plain"]
      else { return }
      var draft = owner.draft
      draft.html = html
      draft.body = plain
      owner.draft = draft
    }
    func webView(
      _ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
      decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
      decisionHandler(
        action.navigationType == .other && action.request.url?.absoluteString == "about:blank"
          ? .allow : .cancel)
    }
  }
  fileprivate static let editingScript = #"""
    let editorRange = null;
    // Use this WebKit instance's actual CSS pixel sizes for its seven HTML font sizes.
    const sizes = Array.from({length:7}, (_,i) => {
      const probe = document.createElement('font'); probe.size = String(i+1);
      document.body.appendChild(probe);
      const size = Math.round(parseFloat(getComputedStyle(probe).fontSize)); probe.remove(); return size;
    });
    let lastState = '', scheduled = false, typingSize = null;
    function applyEditorFormat(command, value) {
      restoreEditorSelection();
      if (document.execCommand(command, false, value) && command === 'fontSize') {
        const sel = getSelection();
        typingSize = sel.isCollapsed ? {node:sel.anchorNode, offset:sel.anchorOffset, size:sizes[Number(value)-1]} : null;
      }
      reportSelection();
    }
    function reportSelection() {
      const sel = getSelection();
      if (!sel.rangeCount || !document.body.contains(sel.anchorNode)) return;
      const range = sel.getRangeAt(0);
      let node = range.startContainer;
      if (node.nodeType === 1 && node.childNodes.length)
        node = node.childNodes[Math.min(range.startOffset,node.childNodes.length-1)];
      const el = node.nodeType === 1 ? node : node.parentElement;
      const style = getComputedStyle(el);
      const commands = ['bold','italic','underline','strikeThrough','insertOrderedList','insertUnorderedList']
        .filter(c => document.queryCommandState(c));
      const color = (css) => {
        if (!css || css === 'transparent') return 'transparent';
        const rgb = css.match(/[0-9.]+/g);
        if (!rgb || (rgb.length === 4 && +rgb[3] === 0)) return 'transparent';
        return '#' + rgb.slice(0,3).map(n=>(+n).toString(16).padStart(2,'0')).join('').toUpperCase();
      };
      if (!sel.isCollapsed || sel.anchorNode !== typingSize?.node || sel.anchorOffset !== typingSize?.offset)
        typingSize = null;
      const size = typingSize?.size || Math.round(parseFloat(style.fontSize));
      const state = {commands, sizes, size, block:el.closest('h1,h2,h3')?.localName || 'p',
        ink:color(document.queryCommandValue('foreColor') || style.color),
        highlight:color(document.queryCommandValue('hiliteColor') || document.queryCommandValue('backColor'))};
      const next = JSON.stringify(state);
      if (next !== lastState) { lastState = next; window.webkit.messageHandlers.editorSelection.postMessage(state); }
    }
    function scheduleSelection() {
      if (!scheduled) {
        scheduled = true; requestAnimationFrame(() => { scheduled = false; reportSelection(); });
      }
    }
    document.addEventListener('selectionchange', () => {
      const selection = getSelection();
      if (selection.rangeCount && document.body.contains(selection.getRangeAt(0).commonAncestorContainer)) {
        editorRange = selection.getRangeAt(0).cloneRange();
        scheduleSelection();
      }
    });
    function restoreEditorSelection() {
      const selection = getSelection();
      if (document.activeElement === document.body && selection.rangeCount &&
          document.body.contains(selection.getRangeAt(0).commonAncestorContainer)) return;
      const range = editorRange;
      document.body.focus();
      if (range && document.body.contains(range.commonAncestorContainer)) {
        selection.removeAllRanges();
        selection.addRange(range);
      }
    }
    function linkBeforeSpace() {
      const selection = getSelection();
      if (!selection.isCollapsed || !selection.rangeCount) return false;
      const caret = selection.getRangeAt(0);
      let node = caret.startContainer, end = caret.startOffset;
      if (node.nodeType === Node.ELEMENT_NODE && end > 0) {
        node = node.childNodes[end - 1];
        while (node.lastChild) node = node.lastChild;
        end = node.length;
      }
      if (node.nodeType !== Node.TEXT_NODE || node.parentElement.closest('a')) return false;
      const match = node.data.slice(0, end).match(/(?:^|[\s(«“])((?:https?:\/\/|www\.)[^\s<>"«»“”]+|(?:[\p{L}\d-]+\.)+[\p{L}]{2,}(?:[/?#][^\s<>"«»“”]*)?)([»”]?)$/iu);
      if (!match) return false;
      let text = match[1].replace(/[.,;:!?]+$/, '');
      while (text.endsWith(')') && (text.match(/\)/g)||[]).length > (text.match(/\(/g)||[]).length) text = text.slice(0,-1);
      let url;
      try { url = new URL(/^https?:/i.test(text) ? text : 'https://' + text); } catch { return false; }
      if (!url.hostname || url.username || url.password) return false;
      const link = document.createElement('a');
      link.href = url.href;
      link.textContent = text;
      const tail = document.createElement('span');
      tail.textContent = match[1].slice(text.length) + match[2] + '\u00a0';
      const range = document.createRange();
      range.setStart(node,end-match[1].length-match[2].length);
      range.setEnd(node,end);
      selection.removeAllRanges();
      selection.addRange(range);
      return document.execCommand('insertHTML', false, link.outerHTML + tail.innerHTML);
    }
    document.body.addEventListener('beforeinput', event => {
      if (event.inputType === 'insertText' && event.data === ' ' && !event.isComposing && event.cancelable && linkBeforeSpace()) {
        event.preventDefault();
      }
    });
    document.body.addEventListener('click', event => {
      const link = event.target.closest('a[href]');
      if (link && event.isTrusted && event.button === 0 && getSelection().isCollapsed) {
        event.preventDefault();
        window.webkit.messageHandlers.editorLink.postMessage(link.href);
      }
    });
    """#
  func makeCoordinator() -> Coordinator { Coordinator(self) }
  func makeNSView(context: Context) -> WKWebView {
    let config = WKWebViewConfiguration()
    config.websiteDataStore = .nonPersistent()
    config.defaultWebpagePreferences.allowsContentJavaScript = false
    let bridge = config.userContentController
    bridge.add(context.coordinator, contentWorld: .defaultClient, name: "draft")
    bridge.add(context.coordinator, contentWorld: .defaultClient, name: "editorLink")
    bridge.add(context.coordinator, contentWorld: .defaultClient, name: "editorSelection")
    let script = Self.editingScript + "\n" + Self.imageResizeScript + "\n" + """
      const body = document.body;
      body.addEventListener('input', () => {
        scheduleSelection();
        if (!body.querySelector('blockquote')) {
          window.webkit.messageHandlers.draft.postMessage({html:body.innerHTML,plain:body.innerText});
          return;
        }
        // Only quoted messages need a rendered copy for the plain-text quote prefixes.
        const copy = body.cloneNode(true);
        copy.removeAttribute('contenteditable');
        copy.querySelectorAll('blockquote').forEach(q => {
          q.setAttribute('style','margin:6px 0;padding:5px 10px;border-left:3px solid #147852;background:#f3f5f9;color:#52617a;white-space:pre-wrap');
        });
        const html = copy.innerHTML;
        copy.style.position='absolute';copy.style.left='-100000px';
        document.documentElement.appendChild(copy);
        copy.querySelectorAll('blockquote').forEach(q => q.innerText = q.innerText.split('\\n').map(l => '> ' + l).join('\\n'));
        const plain = copy.innerText;
        copy.remove();
        window.webkit.messageHandlers.draft.postMessage({html,plain});
      });
      body.addEventListener('paste', e => {
        e.preventDefault();
        const files=Array.from(e.clipboardData.files).filter(f=>/^image\\/(png|jpeg|gif|webp|bmp)$/i.test(f.type));
        if(!files.length){ document.execCommand('insertText',false,e.clipboardData.getData('text/plain'));return; }
        const range=getSelection().rangeCount ? getSelection().getRangeAt(0).cloneRange() : null;
        Promise.all(files.map(file=>new Promise((resolve,reject)=>{
          const reader=new FileReader();reader.onerror=reject;reader.onload=()=>{
            const img=document.createElement('img');img.src=reader.result;img.alt=file.name || \(Catalog.javascript("image"));
            resolve(img.outerHTML);
          };reader.readAsDataURL(file);
        }))).then(images=>{
          body.focus();
          if(range && body.contains(range.commonAncestorContainer)){getSelection().removeAllRanges();getSelection().addRange(range);}
          document.execCommand('insertHTML',false,images.join('')+'<br>');
        }).catch(()=>window.webkit.messageHandlers.draft.postMessage({pasteError:true}));

      });
      body.addEventListener('drop', e => e.preventDefault());
      """
    bridge.addUserScript(
      WKUserScript(
        source: script, injectionTime: .atDocumentEnd, forMainFrameOnly: true, in: .defaultClient))
    let web = DropEditorWebView(frame: .zero, configuration: config)
    web.attach = attach
    web.editor = handle
    web.navigationDelegate = context.coordinator
    handle.web = web
    let color = accent == "Зелёный" ? "#147852" : accent == "Оранжевый" ? "#b94d14" : "#315de5"
    let style = """
      :root{color-scheme:light dark;--editor-accent:\(color)}html,body{margin:0;min-height:100%;box-sizing:border-box}
      body{padding:10px 13px;font:\(font)px/1.55 -apple-system,sans-serif;overflow-wrap:anywhere;outline:none}
      /* Keep the extra space in the editor stylesheet, outside the saved message. */
      body:has(> .kotletter-signature:last-child){display:flex;flex-direction:column;min-height:100vh}
      body>.kotletter-signature:last-child{margin-top:auto}
      a[href]{cursor:pointer;text-decoration:underline}img{max-width:100%;height:auto;cursor:pointer;-webkit-user-drag:none}body:empty:before{content:attr(data-placeholder);color:#718096;pointer-events:none}
      blockquote{margin:6px 0!important;padding:5px 10px!important;border-left:3px solid \(color)!important;background:#f3f5f9!important;color:#52617a!important;white-space:pre-wrap}
      @media(prefers-color-scheme:dark){blockquote{background:#2d3240!important;color:#b5bfd2!important}}
      """
    let plain = draft.body.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(
      of: "<", with: "&lt;"
    ).replacingOccurrences(of: "\n", with: "<br>")
    // Cocoa can export an entire HTML document. Preserve its typography when reopening older drafts.
    let content = draft.html.isEmpty ? plain : draft.html
    let policy =
      "default-src 'none'; img-src data:; style-src 'unsafe-inline'; frame-src 'none'; form-action 'none'; base-uri 'none'"
    let document =
      "<!doctype html><meta http-equiv=\"Content-Security-Policy\" content=\"" + policy
      + "\"><style>" + style
      + "</style><body data-placeholder=\"\(placeholder)\" contenteditable=\"true\" role=\"textbox\" aria-label=\"\(accessibilityTitle)\">"
      + content + "</body>"
    web.loadHTMLString(document, baseURL: nil)
    return web
  }
  func updateNSView(_ web: WKWebView, context: Context) {
    context.coordinator.owner = self
    (web as? DropEditorWebView)?.attach = attach
  }
  static func dismantleNSView(_ web: WKWebView, coordinator: Coordinator) {
    web.configuration.userContentController.removeScriptMessageHandler(forName: "editorSelection", contentWorld: .defaultClient)
    web.configuration.userContentController.removeScriptMessageHandler(forName: "editorLink", contentWorld: .defaultClient)
    web.configuration.userContentController.removeScriptMessageHandler(
      forName: "draft", contentWorld: .defaultClient)
  }
}

private final class DropEditorWebView: WKWebView {
  weak var editor: EditorHandle?
  var attach: ([URL]) -> Void = { _ in }
  var needsInitialFocus = false
  private var keyMonitor: Any?
  func focusIfReady() {
    guard needsInitialFocus, let window, window.makeFirstResponder(self) else { return }
    needsInitialFocus = false
    evaluateJavaScript("""
      (() => {
      const body = document.body;
      body.focus();
      const signature = body.querySelector('.kotletter-signature');
      const target = signature?.previousElementSibling || body.lastChild || body;
      const range = document.createRange();
      range.selectNodeContents(target);
      range.collapse(!!signature);
      const selection = getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      })()
      """, in: nil, in: .defaultClient) { _ in }
  }
  override func viewDidMoveToWindow() {
    super.viewDidMoveToWindow()
    if let keyMonitor { NSEvent.removeMonitor(keyMonitor); self.keyMonitor = nil }
    guard window != nil else { return }
    focusIfReady()
    keyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
      guard let self, event.window === self.window,
        let responder = self.window?.firstResponder as? NSView,
        responder === self || responder.isDescendant(of: self), let editor = self.editor
      else { return event }
      let modifiers = event.modifierFlags.intersection([.command, .control, .option, .shift])
      guard modifiers == .command || modifiers == [.command, .shift] else { return event }
      let character = event.charactersIgnoringModifiers?.lowercased() ?? ""
      let key = character.utf8.count == 1 && character.first?.isLetter == true ? character
        : [11: "b", 34: "i", 32: "u", 6: "z", 7: "x", 9: "v"][event.keyCode]
      switch (key, modifiers.contains(.shift)) {
      case ("b", false): editor.format("bold")
      case ("i", false): editor.format("italic")
      case ("u", false): editor.format("underline")
      case ("x", true): editor.format("strikeThrough")
      case ("z", false): editor.format("undo")
      case ("z", true): editor.format("redo")
      case ("v", false) where editor.pasteImages(from: editor.pasteboard): break
      default: return event
      }
      return nil
    }
  }
  private func urls(_ sender: NSDraggingInfo) -> [URL] {
    sender.draggingPasteboard.readObjects(
      forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL] ?? []
  }
  override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
    urls(sender).isEmpty ? super.draggingEntered(sender) : .copy
  }
  override func draggingUpdated(_ sender: NSDraggingInfo) -> NSDragOperation {
    urls(sender).isEmpty ? super.draggingUpdated(sender) : .copy
  }
  override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
    let files = urls(sender)
    if files.isEmpty { return super.performDragOperation(sender) }
    attach(files)
    return true
  }
}
