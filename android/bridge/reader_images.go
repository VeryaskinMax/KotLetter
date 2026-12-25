package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

const (
	maxExternalImages = 32
	maxExternalBytes  = 4 << 20
	maxMessageBytes   = 16 << 20
)

var (
	smallDimension = regexp.MustCompile("^(?:0|1)(?:[.]0+)?(?:px)?(?:!important)?$")
	whitespace     = strings.NewReplacer(" ", "", "\t", "", "\n", "", "\r", "")
)

// Suppress obvious tracking pixels, even after opt-in. An ordinary image can
// still report the open, so this is not a substitute for user consent.
func tinyImage(attributes []html.Attribute) bool {
	for _, a := range attributes {
		switch a.Key {
		case "width", "height":
			if smallDimension.MatchString(strings.ToLower(strings.TrimSpace(a.Val))) {
				return true
			}
		case "style":
			for decl := range strings.SplitSeq(whitespace.Replace(strings.ToLower(a.Val)), ";") {
				key, value, _ := strings.Cut(decl, ":")
				switch key {
				case "width", "height", "max-height", "max-width":
					if smallDimension.MatchString(value) {
						return true
					}
				case "display", "visibility", "opacity":
					switch strings.TrimSuffix(value, "!important") {
					case "none", "hidden", "0":
						return true
					}
				}
			}
		}
	}
	return false
}

// A registrable domain excludes intranet search names, IP literals and
// non-public suffixes before DNS. Normalize again after IDNA conversion.
func siteDomain(host string) string {
	if len(host) > 1024 || strings.ContainsAny(host, "/\\:@%?#") {
		return ""
	}
	name, err := idna.Lookup.ToASCII(strings.ToLower(host))
	if err != nil || len(name) > 253 || strings.HasSuffix(name, ".") || strings.Contains(name, "..") ||
		strings.HasPrefix(name, ".") || net.ParseIP(name) != nil {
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

// SenderLogo uses the same public-address checks and icon discovery as Mac.
// Only the domain reaches the mailcore command, never a user's email address.
func SenderLogo(domain string) []byte {
	site := siteDomain(domain)
	if site == "" {
		return nil
	}
	raw, err := execute("", map[string]any{"action": "senderIcon", "name": site})
	var data []byte
	if err != nil || json.Unmarshal(raw, &data) != nil || len(data) > 512<<10 {
		return nil
	}
	return data
}

func imageURL(src string) bool {
	if len(src) > 8192 || !webLink(src) {
		return false
	}
	u, err := url.Parse(src)
	return err == nil && u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") &&
		!strings.HasSuffix(u.Host, ":") && siteDomain(u.Hostname()) != ""
}

// netip.IsGlobalUnicast includes documentation and other special networks.
var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicImageAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" ||
		(ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip)) {
		return false
	}
	for _, network := range specialNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

func imageDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || siteDomain(host) == "" {
		return nil, errors.New("invalid image host")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	// Dial a vetted IP, not the name. TLS still authenticates the original host.
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range ips {
		if !publicImageAddress(ip) {
			continue
		}
		if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port)); err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no public image address")
}

var imageClient = &http.Client{
	Transport: &http.Transport{
		DialContext: imageDial, DisableCompression: true, DisableKeepAlives: true,
		MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 4 * time.Second,
	},
	Timeout:       10 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
}

// One short-lived set per explicitly permitted WebView. There is no API that
// lets untrusted markup or the renderer choose an arbitrary network URL.
type ImageSession struct {
	ctx       context.Context
	cancel    context.CancelFunc
	mailbox   *Mailbox
	id        int64
	init      sync.Once
	mu        sync.Mutex
	sources   map[string]string
	remaining int64
	requests  chan struct{}
	client    *http.Client
}

func (m *Mailbox) OpenImages(id int64) *ImageSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &ImageSession{
		ctx: ctx, cancel: cancel, mailbox: m, id: id,
		remaining: maxMessageBytes, requests: make(chan struct{}, 3), client: imageClient,
	}
}

func (s *ImageSession) Close() { s.cancel() }

func (s *ImageSession) load() {
	if s.ctx.Err() != nil || s.mailbox.demo() {
		return
	}
	raw, err := execute(s.mailbox.root, map[string]any{"action": "readMessage", "id": s.id})
	if err != nil {
		return
	}
	if card, err := s.mailbox.readCard(s.id, raw); err == nil && card != nil {
		s.sources = card.external
	}
}

// LoadedImage only exposes verified image bytes and their sniffed MIME type.
type LoadedImage struct {
	media string
	data  []byte
}

func (im *LoadedImage) Media() string { return im.media }
func (im *LoadedImage) Bytes() []byte { return im.data }

func (s *ImageSession) Fetch(token string) *LoadedImage {
	if len(token) != 64 || s.ctx.Err() != nil {
		return nil
	}
	s.init.Do(s.load)
	select {
	case s.requests <- struct{}{}:
		defer func() { <-s.requests }()
	case <-s.ctx.Done():
		return nil
	}
	s.mu.Lock()
	source := s.sources[token]
	delete(s.sources, token) // never retry tracking links, even on decoding errors
	limit := min(s.remaining, int64(maxExternalBytes))
	s.remaining -= limit
	s.mu.Unlock()
	var consumed int64
	defer func() {
		s.mu.Lock()
		s.remaining += limit - consumed
		s.mu.Unlock()
	}()
	if limit <= 0 || !imageURL(source) || s.ctx.Err() != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "")
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/gif,image/bmp")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit || resp.Header.Get("Content-Encoding") != "" {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	consumed = min(limit, int64(len(data)))
	if err != nil || int64(len(data)) > limit || s.ctx.Err() != nil {
		return nil
	}
	media := http.DetectContentType(data)
	if !rasterMedia(media) {
		return nil
	}
	return &LoadedImage{media, data}
}
