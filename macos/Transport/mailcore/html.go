package mailcore

import (
	"bytes"
	"golang.org/x/net/html"
	"net/url"
	"strings"
)

// Keep presentation markup. Resource requests are further limited by the viewer's CSP.
func displayHTML(src string, files []file, base string) (string, bool) {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return "", false
	}
	resources := map[string]string{}
	for _, f := range files {
		switch strings.ToLower(f.Media) {
		case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/bmp":
		default:
			continue
		}
		uri := "kotletter-image://local/" + f.Key
		if f.CID != "" {
			resources["cid:"+f.CID] = uri
		}
		if f.Name != "" {
			resources[f.Name] = uri
		}
		if f.Location != "" {
			resources[f.Location] = uri
		}
	}
	baseURL, _ := url.Parse(strings.TrimSpace(base))
	// Email HTML may declare its own origin for relative assets.
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "base" {
			continue
		}
		for _, a := range n.Attr {
			if a.Key != "href" {
				continue
			}
			u, e := url.Parse(strings.TrimSpace(a.Val))
			if e != nil {
				continue
			}
			if baseURL != nil {
				u = baseURL.ResolveReference(u)
			}
			if (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
				baseURL = u
			}
		}
		break
	}
	var external bool
	var clean func(*html.Node)
	clean = func(parent *html.Node) {
		for n := parent.FirstChild; n != nil; {
			next := n.NextSibling
			if n.Type == html.ElementNode {
				switch n.Data {
				case "script", "iframe", "frame", "frameset", "object", "embed", "svg", "math", "link", "meta", "base", "video", "audio", "source", "input", "button", "textarea", "select", "portal", "template", "noscript":
					parent.RemoveChild(n)
					n = next
					continue
				}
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
						v := strings.TrimSpace(a.Val)
						if strings.HasPrefix(strings.ToLower(v), "cid:") {
							id, _ := url.PathUnescape(v[4:])
							v = "cid:" + strings.Trim(id, "<>")
						}
						if local, ok := resources[v]; ok {
							a.Val = local
						} else if !strings.HasPrefix(strings.ToLower(v), "data:image/") {
							u, err := url.Parse(v)
							if err != nil || v == "" {
								continue
							}
							if baseURL != nil {
								u = baseURL.ResolveReference(u)
							}
							if u.Scheme == "" && u.Host != "" || u.Scheme == "http" {
								u.Scheme = "https"
							}
							if u.Scheme != "https" || u.Host == "" || u.User != nil {
								continue
							}
							a.Val = u.String()
						}
					case "href":
						u, e := url.Parse(strings.TrimSpace(a.Val))
						if n.Data != "a" || e != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto") {
							continue
						}
					case "style", "class", "id", "align", "valign", "bgcolor", "color", "face", "size", "width", "height", "border", "cellspacing", "cellpadding", "rowspan", "colspan", "alt", "title", "dir", "lang", "nowrap", "role":
					default:
						continue
					}
					if (a.Key == "src" || a.Key == "background") && strings.HasPrefix(strings.ToLower(a.Val), "https://") {
						external = true
					}
					attrs = append(attrs, a)
				}
				n.Attr = attrs
			}
			clean(n)
			n = next
		}
	}
	clean(doc)
	var out bytes.Buffer
	if html.Render(&out, doc) != nil {
		return "", false
	}
	return out.String(), external
}
