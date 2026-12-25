package mailcore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

const iconLimit = 512 << 10

func senderSite(domain string) string {
	name, err := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSpace(domain)))
	if err != nil || strings.ContainsAny(name, "/:@") || net.ParseIP(name) != nil {
		return ""
	}
	suffix, registered := publicsuffix.PublicSuffix(name)
	if !registered && !strings.Contains(suffix, ".") {
		return ""
	}
	root, err := publicsuffix.EffectiveTLDPlusOne(name)
	if err != nil {
		return ""
	}
	return root
}

// Pin the connection to the public address we checked, including after redirects.
func iconDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, errors.New("invalid icon host")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range ips {
		ip = ip.Unmap()
		// Exclude non-public destinations, including shared IPv4 and IPv6 transition ranges.
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) ||
			(ip.Is6() && (!netip.MustParsePrefix("2000::/3").Contains(ip) || netip.MustParsePrefix("2002::/16").Contains(ip))) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no public icon host")
}

var iconTransport = &http.Transport{DialContext: iconDial, TLSHandshakeTimeout: 4 * time.Second, DisableKeepAlives: true}
var siteIconClient = &http.Client{Transport: iconTransport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || !iconURL(req.URL) {
		return http.ErrUseLastResponse
	}
	req.Header.Del("Referer")
	return nil
}}

func iconURL(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && senderSite(u.Hostname()) != ""
}
func fetchIconResource(ctx context.Context, client *http.Client, u *url.URL) ([]byte, *url.URL) {
	if !iconURL(u) {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, iconLimit+1))
	if err != nil {
		return nil, nil
	}
	return b, resp.Request.URL
}
func rasterIcon(b []byte) bool {
	if len(b) < 8 || len(b) > iconLimit {
		return false
	}
	switch http.DetectContentType(b) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon", "image/vnd.microsoft.icon":
		return true
	}
	return false
}
func senderIcon(domain string, client *http.Client) []byte {
	site := senderSite(domain)
	if site == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	root := &url.URL{Scheme: "https", Host: site, Path: "/"}
	icon := root.ResolveReference(&url.URL{Path: "/favicon.ico"})
	if b, _ := fetchIconResource(ctx, client, icon); rasterIcon(b) {
		return b
	}
	page, base := fetchIconResource(ctx, client, root)
	if base == nil {
		return nil
	}
	parser := html.NewTokenizer(bytes.NewReader(page))
	attempts := 0
	for attempts < 4 {
		switch parser.Next() {
		case html.ErrorToken:
			return nil
		case html.StartTagToken, html.SelfClosingTagToken:
			t := parser.Token()
			if t.Data == "body" {
				return nil
			}
			if t.Data != "link" {
				continue
			}
			var rel, href string
			for _, a := range t.Attr {
				switch a.Key {
				case "rel":
					rel = strings.ToLower(a.Val)
				case "href":
					href = a.Val
				}
			}
			if !strings.Contains(" "+strings.Join(strings.Fields(rel), " ")+" ", " icon ") && rel != "apple-touch-icon" {
				continue
			}
			u, err := base.Parse(href)
			if err != nil || href == "" || !iconURL(u) || u.String() == icon.String() {
				continue
			}
			attempts++
			if b, _ := fetchIconResource(ctx, client, u); rasterIcon(b) {
				return b
			}
		}
	}
	return nil
}
