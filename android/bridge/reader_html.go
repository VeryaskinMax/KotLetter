package bridge

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const inlineBase = "https://kotletter.invalid/image/"

// Put policy before any message markup. WebView also denies network loads,
// file/content access, scripts and every URL outside the current inline map.
const readerHead = `<head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src https://kotletter.invalid/image/ data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<meta http-equiv="x-dns-prefetch-control" content="off">
<meta name="referrer" content="no-referrer">
<meta name="viewport" content="width=device-width, user-scalable=yes, minimum-scale=0.1, maximum-scale=6">
<style>html,body{width:100%!important;max-width:100%!important;min-width:0!important;box-sizing:border-box;margin:0!important;overflow-wrap:anywhere;-webkit-text-size-adjust:100%}
html{padding:0!important}
body{font:16px/1.45 sans-serif;color:#20232a;background:#fff}
body,body[style]{padding:16px 18px!important}
img,table,td,th,div,section,figure,pre{max-width:100%!important;min-width:0!important;box-sizing:border-box}
img{height:auto!important}pre{white-space:pre-wrap!important}
td,th,p,a,div,span{overflow-wrap:anywhere}
@media(max-width:600px){td,th,[nowrap]{white-space:normal!important}blockquote{margin-inline:12px!important}}
a{color:#255bd7}</style>`

func rasterMedia(media string) bool {
	switch media {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp":
		return true
	}
	return false
}

func webLink(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") &&
		u.User == nil && u.Hostname() != "" && !strings.ContainsAny(value, "\\ \t\r\n")
}

// mailcore has already stripped active markup and mapped CID and Content-Location
// to content keys. Never include external image addresses in the document.
func (c *readerCard) imageSource(images map[string]int, src string) (string, string) {
	if i, ok := images[src]; ok {
		f := &c.Files[i]
		f.Inline = true
		return inlineBase + f.Token, f.Name
	}
	if prefix, _, ok := strings.Cut(src, ","); ok {
		media := strings.ToLower(prefix)
		if strings.HasPrefix(media, "data:") && strings.HasSuffix(media, ";base64") &&
			rasterMedia(strings.TrimSuffix(media[5:], ";base64")) {
			return src, ""
		}
	}
	if webLink(src) {
		c.ExternalImages = true
		if c.mailbox != nil && !c.mailbox.demo() && len(c.external) < maxExternalImages && imageURL(src) {
			if c.external == nil {
				c.external = make(map[string]string)
			}
			token := c.mailbox.partToken(c.ID, -1, src)
			c.external[token] = src
			return inlineBase + "remote/" + token, ""
		}
	}
	return "", ""
}

// Reject escapes, comments and at-rules that can import external resources.
// Only presentation functions are accepted (no url, image-set or CSS paint).
var cssFunction = regexp.MustCompile(`(?i)([a-z0-9_-]*)\(`)
var mediaRule = regexp.MustCompile(`(?i)@media\b`)

func (c *readerCard) localCSS(css string) bool {
	if strings.ContainsAny(css, "\\<\x00") || strings.Contains(css, "/*") ||
		strings.Contains(css, "@") && strings.Contains(mediaRule.ReplaceAllString(css, ""), "@") {
		return false
	}
	for {
		fn := cssFunction.FindStringSubmatchIndex(css)
		if fn == nil {
			return true
		}
		switch strings.ToLower(css[fn[2]:fn[3]]) {
		case "", "rgb", "rgba", "hsl", "hsla", "calc", "var", "min", "max", "clamp", "linear-gradient", "radial-gradient", "nth-child", "not":
			css = css[fn[1]:]
		case "url", "image", "image-set", "-webkit-image-set":
			c.ExternalImages = true
			return false
		default:
			return false
		}
	}
}

func (c *readerCard) composeHTML(images map[string]int) {
	src := c.HTML
	c.HTML = ""
	// mailcore bounds the decoded text, but a dense tree or repeated very
	// short attributes can still allocate far more heap than the input.
	// Fall back to the existing plain-text version in that case.
	if len(src) > 8<<20 || strings.Count(src, "<") > 100_000 || strings.Count(src, "=") > 200_000 {
		return
	}
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return
	}
	var clean func(*html.Node)
	clean = func(parent *html.Node) {
		for n := parent.FirstChild; n != nil; {
			next := n.NextSibling
			switch n.Type {
			case html.TextNode:
			case html.ElementNode:
				if n.Namespace != "" {
					parent.RemoveChild(n)
					n = next
					continue
				}
				switch n.Data {
				case "script", "iframe", "frame", "frameset", "object", "embed", "svg", "math", "link", "base", "meta", "video", "audio", "source", "input", "button", "textarea", "select", "portal", "template", "noscript", "title":
					parent.RemoveChild(n)
					n = next
					continue
				case "style":
					if n.FirstChild == nil || !c.localCSS(n.FirstChild.Data) {
						parent.RemoveChild(n)
						n = next
						continue
					}
				case "head":
					n.Attr = nil // The fixed policy is inserted at this exact tag.
				case "html", "body", "div", "span", "p", "em", "strong", "i", "b", "u", "s", "a", "img", "font", "small", "big", "br", "wbr", "hr", "pre", "code", "blockquote",
					"table", "tbody", "thead", "tfoot", "tr", "td", "th", "caption", "col", "colgroup", "ul", "ol", "li", "dl", "dd", "dt", "h1", "h2", "h3", "h4", "h5", "h6", "sub", "sup",
					"strike", "ins", "del", "center", "section", "main", "article", "header", "footer", "address", "figure", "figcaption", "bdi", "bdo", "abbr", "time":
				default:
					n.Data, n.DataAtom = "span", atom.Span
				}
				c.cleanAttributes(n, images)
				clean(n)
			default:
				parent.RemoveChild(n)
			}
			n = next
		}
	}
	clean(doc)
	var out bytes.Buffer
	if html.Render(&out, doc) == nil && bytes.Contains(out.Bytes(), []byte("<head>")) {
		c.HTML = strings.Replace(out.String(), "<head>", readerHead, 1)
	}
}

func (c *readerCard) cleanAttributes(n *html.Node, images map[string]int) {
	var alt string
	hasAlt := false
	hidePixel := n.Data == "img" && tinyImage(n.Attr)
	attrs := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		switch a.Key {
		case "src", "background":
			if a.Key == "src" && n.Data != "img" {
				continue
			}
			if hidePixel && webLink(a.Val) {
				continue
			}
			src, name := c.imageSource(images, a.Val)
			if src == "" {
				continue
			}
			a.Val = src
			if a.Key == "src" {
				alt = name
			}
		case "href":
			if n.Data != "a" || !webLink(a.Val) {
				continue
			}
		case "style":
			var local strings.Builder
			for declaration := range strings.SplitSeq(a.Val, ";") {
				if declaration != "" && c.localCSS(declaration) {
					if local.Len() > 0 {
						local.WriteByte(';')
					}
					local.WriteString(declaration)
				}
			}
			a.Val = local.String()
		case "alt":
			hasAlt = true
		case "class", "id", "align", "valign", "bgcolor", "color", "face", "size", "width", "height", "border", "cellspacing", "cellpadding", "rowspan", "colspan", "title", "dir", "lang", "nowrap", "role":
		default:
			continue
		}
		attrs = append(attrs, a)
	}
	if alt != "" && !hasAlt {
		attrs = append(attrs, html.Attribute{Key: "alt", Val: alt})
	}
	n.Attr = attrs
}
