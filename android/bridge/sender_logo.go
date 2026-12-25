package bridge

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// LogoSession is shared by the rows of one privacy settings generation.
// A revoked session cannot be reopened by a delayed coroutine.
type LogoSession struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func NewLogoSession() *LogoSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &LogoSession{ctx, cancel}
}

func (s *LogoSession) Close() { s.cancel() }

// Use the Android reader's vetted public-IP dialer. Only icon discovery
// follows redirects, with no cookies, referrer, credentials or HTTP fallback.
var logoClient = &http.Client{
	Transport: imageClient.Transport,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || req.Context().Err() != nil || !imageURL(req.URL.String()) {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	},
}

func (s *LogoSession) Fetch(domain string) []byte { return s.fetch(domain, logoClient) }

func (s *LogoSession) fetch(domain string, client *http.Client) []byte {
	site := siteDomain(domain)
	if site == "" || s.ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.ctx, 9*time.Second)
	defer cancel()
	root := &url.URL{Scheme: "https", Host: site, Path: "/"}
	icon := root.JoinPath("favicon.ico")
	if data, _ := logoResource(ctx, client, icon); isLogo(data) {
		return data
	}
	page, base := logoResource(ctx, client, root)
	if base == nil {
		return nil
	}
	z := html.NewTokenizer(bytes.NewReader(page))
	for attempts := 0; attempts < 4 && ctx.Err() == nil; {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		tag := z.Token()
		if tag.Data == "body" {
			break
		}
		if tag.Data != "link" {
			continue
		}
		var rel, href string
		for _, attr := range tag.Attr {
			switch attr.Key {
			case "rel":
				rel = strings.ToLower(attr.Val)
			case "href":
				href = attr.Val
			}
		}
		if href == "" || !(strings.Contains(" "+strings.Join(strings.Fields(rel), " ")+" ", " icon ") || strings.HasPrefix(rel, "apple-touch-icon")) {
			continue
		}
		u, err := base.Parse(href)
		if err != nil || !imageURL(u.String()) || u.String() == icon.String() {
			continue
		}
		attempts++
		if data, _ := logoResource(ctx, client, u); isLogo(data) {
			return data
		}
	}
	return nil
}

func logoResource(ctx context.Context, client *http.Client, source *url.URL) ([]byte, *url.URL) {
	if ctx.Err() != nil || !imageURL(source.String()) {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return nil, nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil
	}
	defer resp.Body.Close()
	const limit = 512 << 10
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit || ctx.Err() != nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || ctx.Err() != nil {
		return nil, nil
	}
	return data, resp.Request.URL
}

func isLogo(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/x-icon", "image/vnd.microsoft.icon":
		return true
	}
	return false
}
