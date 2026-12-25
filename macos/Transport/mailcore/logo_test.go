package mailcore

import (
	"bytes"
	"io"
	"net/http"
	"testing"
)

type iconRoundTrip func(*http.Request) (*http.Response, error)

func (f iconRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSenderIconWebsite(t *testing.T) {
	if got := senderSite("sender.ozon.ru"); got != "ozon.ru" {
		t.Fatalf("sender site = %q", got)
	}
	var paths []string
	png := []byte("\x89PNG\r\n\x1a\n")
	client := &http.Client{Transport: iconRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "example.co.uk" || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.RawQuery != "" {
			t.Fatal(req.URL)
		}
		paths = append(paths, req.URL.Path)
		data := []byte("<html><head><link rel='apple-touch-icon' href='/logo.png'></head></html>")
		if req.URL.Path == "/logo.png" {
			data = png
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), Header: make(http.Header), Request: req}, nil
	})}
	if got := senderIcon("mail.example.co.uk", client); !bytes.Equal(got, png) || len(paths) != 3 {
		t.Fatalf("discovery %v", paths)
	}
	for _, domain := range []string{"localhost", "127.0.0.1", "example.test", "nobody@example.org", "example.org/path", "com", "user@localhost"} {
		if len(senderIcon(domain, client)) != 0 {
			t.Fatal(domain)
		}
	}
	if rasterIcon([]byte("<html>wrong format</html>")) {
		t.Fatal("not an icon")
	}
}
