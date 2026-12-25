package bridge

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLogoRevokeInFlight(t *testing.T) {
	session := NewLogoSession()
	defer session.Close()
	var calls atomic.Int32
	started := make(chan struct{})
	client := &http.Client{Transport: imageRoundTrip(func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}
	result := make(chan []byte, 1)
	go func() { result <- session.fetch("news.example.org", client) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missing request")
	}
	session.Close()
	select {
	case data := <-result:
		if data != nil {
			t.Fatal("revoked result")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no immediate cancellation")
	}
	if session.fetch("news.example.org", client) != nil || calls.Load() != 1 {
		t.Fatal("lookup continued after opt-out")
	}
}

func TestLogoPrivateDiscovery(t *testing.T) {
	s := NewLogoSession()
	defer s.Close()
	var paths []string
	client := &http.Client{Transport: imageRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != "example.org" || req.Header.Get("Referer") != "" {
			t.Fatal("unexpected request")
		}
		paths = append(paths, req.URL.Path)
		data := `<link rel="icon" href="http://example.org/http"><link rel="icon" href="/mail.png">`
		if req.URL.Path == "/mail.png" {
			data = "\x89PNG\r\n\x1a\n"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data)), Request: req}, nil
	})}
	if s.fetch("127.0.0.1", client) != nil || s.fetch("mail.news.example.org", client) == nil || strings.Join(paths, ",") != "/favicon.ico,/,/mail.png" {
		t.Fatal(paths)
	}
}
