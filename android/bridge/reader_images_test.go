package bridge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// Never resolve a name or open a socket in these tests.
type imageRoundTrip func(*http.Request) (*http.Response, error)

func (rt imageRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func TestReaderImageDomainPolicy(t *testing.T) {
	if siteDomain("news.Example.co.uk") != "example.co.uk" || !imageURL("https://static.example.org/image.png") {
		t.Fatal("valid registrable site was lost")
	}
	for _, host := range []string{"intranet", "a.local", "x.invalid", "co.uk", "domain.test",
		"192.168.1.10", "127.0.0.1", "::1", "user@site.org", "host.org:80", "bad..example.org"} {
		if got := siteDomain(host); got != "" {
			t.Errorf("unexpected domain %q from %q", got, host)
		}
	}
	for _, src := range []string{"http://example.com/", "https://login:secret@example.com/", "https://example.com:999/",
		"https://[::1]/", "https://169.254.169.254/", "https://user@example.com/", "file:///foo",
		"https://example.org/" + strings.Repeat("a", 9000)} {
		if imageURL(src) {
			t.Errorf("unsafe URL accepted (size %d)", len(src))
		}
	}
	for _, addr := range []string{"0.0.0.0", "0.1.2.3", "127.0.0.1", "169.254.169.254", "100.64.0.1",
		"192.168.0.2", "10.1.2.3", "172.24.3.4", "192.0.2.1", "198.18.0.1", "255.255.255.255",
		"::1", "fe80::1", "fc00::42", "::ffff:192.168.1.1", "2002:a00::2", "2001:db8::1", "64:ff9b::7f00:1"} {
		if publicImageAddress(netip.MustParseAddr(addr)) {
			t.Errorf("not a public destination %s", addr)
		}
	}
	for _, addr := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !publicImageAddress(netip.MustParseAddr(addr)) {
			t.Errorf("valid public address %s rejected", addr)
		}
	}
}

func TestReaderImageGrant(t *testing.T) {
	const src = "https://images.example.org/mail/photo?user=42"
	m, _ := storedCard(t, fmt.Sprintf(
		"<img src=%q><img width=1 src=\"https://example.com/track\"><img src=\"https://example.com/pixel\" style=\"height: 1PX !important\">"+
			"<img src=\"https://example.com/hide\" style=\"display: none\"><img src=\"https://localhost/private\">", src))
	card := getCard(t, m)
	token := m.partToken(readerID, -1, src)
	if !card.ExternalImages || strings.Count(card.HTML, inlineBase+"remote/") != 1 ||
		!strings.Contains(card.HTML, inlineBase+"remote/"+token) || strings.Contains(card.HTML, "example.") {
		t.Fatalf("unsafe document %s", card.HTML)
	}
	session := m.OpenImages(readerID)
	defer session.Close()
	requests := 0
	want := []byte("\x89PNG\r\n\x1a\nfixture")
	session.client = &http.Client{Transport: imageRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != src || r.Method != "GET" || r.Body != nil ||
			r.Header.Get("Cookie")+r.Header.Get("Authorization")+r.Header.Get("Referer")+r.UserAgent() != "" {
			t.Fatal("wrong target, leaked credentials or referrer")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(want))}, nil
	})}
	if session.Fetch(m.partToken(-7, -1, src)) != nil || session.Fetch("https://example.org/") != nil || requests != 0 {
		t.Fatal("a foreign token initiated a request")
	}
	picture := session.Fetch(token)
	if picture == nil || picture.Media() != "image/png" || !bytes.Equal(want, picture.Bytes()) || requests != 1 {
		t.Fatal("permitted picture missing")
	}
	if session.Fetch(token) != nil || requests != 1 {
		t.Fatal("retried same tracking URL")
	}
}

func TestReaderImageLimits(t *testing.T) {
	var markup strings.Builder
	for i := 0; i < maxExternalImages+5; i++ {
		fmt.Fprintf(&markup, "<img src=\"https://example.org/%d\">", i)
	}
	m, _ := storedCard(t, markup.String())
	if got := strings.Count(getCard(t, m).HTML, inlineBase+"remote/"); got != maxExternalImages {
		t.Fatalf("got %d links", got)
	}
	session := m.OpenImages(readerID)
	defer session.Close()
	session.client = &http.Client{Transport: imageRoundTrip(func(r *http.Request) (*http.Response, error) {
		var raw string
		switch r.URL.Path {
		case "/0":
			raw = "<svg onload='alert(1)'></svg>"
		case "/1":
			raw = "\x89PNG\r\n\x1a\n" + strings.Repeat("a", maxExternalBytes)
		default:
			t.Fatal("unexpected network request after cancellation")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, ContentLength: -1,
			Body: io.NopCloser(strings.NewReader(raw))}, nil
	})}
	for _, n := range []string{"0", "1", "2"} {
		if n == "2" {
			session.Close()
		}
		if session.Fetch(m.partToken(readerID, -1, "https://example.org/"+n)) != nil {
			t.Fatal("loaded unsafe, oversized, or cancelled image")
		}
	}
}

func TestReaderImageCloseCancelsDownloads(t *testing.T) {
	const src = "https://images.example.org/photo"
	m, _ := storedCard(t, "<img src=\""+src+"\">")
	session := m.OpenImages(readerID)
	defer session.Close()
	started := make(chan struct{})
	done := make(chan struct{})
	session.client = &http.Client{Transport: imageRoundTrip(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, errors.New("cancelled")
	})}
	go func() {
		defer close(done)
		session.Fetch(m.partToken(readerID, -1, src))
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download never started")
	}
	session.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("download not cancelled on closing message")
	}
}
