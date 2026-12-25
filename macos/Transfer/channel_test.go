package transfer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"
)

var sample = []byte(`{"version":1,"profiles":[{"ref":"p1","address":"user@example.test","samePassword":true,"rules":[{"name":"Счета"}]}]}`)

type fixture struct {
	qr      string
	code    chan string
	request chan string
	approve chan []byte
	done    chan error
	cancel  context.CancelFunc
}

func wait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(4 * time.Second):
		t.Fatal("timeout")
		panic("unreachable")
	}
}

func begin(t *testing.T) *fixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	f := &fixture{code: make(chan string, 1), approve: make(chan []byte, 1), done: make(chan error, 1), cancel: cancel}
	start := make(chan string, 1)
	f.request = make(chan string, 1)
	go func() {
		f.done <- Serve(ctx, true, func(kind, v string) error {
			switch kind {
			case "qr":
				start <- v
			case "code":
				f.code <- v
			case "request":
				f.request <- v
			default:
				return errInvalid
			}
			return nil
		}, f.approve)
	}()
	select {
	case f.qr = <-start:
		if !strings.HasPrefix(f.qr, "KotLetterTransfer:1:127.0.0.1:") {
			t.Fatal("unexpected fixture address")
		}
	case err := <-f.done:
		t.Fatalf("server: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("no QR")
	}
	return f
}

func (f *fixture) connect(t *testing.T) (*Client, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	c, err := Dial(ctx, f.qr, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if code := wait(t, f.code); !regexp.MustCompile("^[0-9A-F]{4} [0-9A-F]{4}$").MatchString(code) || code != c.Code {
		t.Fatal("connection codes differ")
	}
	if state := c.conn.ConnectionState(); state.Version != tls.VersionTLS13 || state.DidResume {
		t.Fatal("not a fresh TLS 1.3 connection")
	}
	return c, cancel
}

func TestOneShot(t *testing.T) {
	f := begin(t)
	c, _ := f.connect(t)
	if _, err := Dial(t.Context(), f.qr, "", true); err == nil {
		t.Fatal("second recipient")
	}
	f.approve <- sample
	got, err := c.Receive()
	if err != nil || !bytes.Equal(got, sample) {
		t.Fatal("receive", err)
	}
	if err := wait(t, f.done); err != nil {
		t.Fatal(err)
	}
	if _, err := Dial(t.Context(), f.qr, "", true); err == nil {
		t.Fatal("replayed after success")
	}
}

func TestWaitForAndroid(t *testing.T) {
	f := begin(t)
	c, cancel := f.connect(t)
	f.approve <- sample
	// Read before Android has approved. A payload byte would be a leak.
	c.conn.SetReadDeadline(time.Now().Add(60 * time.Millisecond))
	var b [1]byte
	if n, err := c.conn.Read(b[:]); n != 0 || err == nil {
		t.Fatal("payload before Android approval")
	}
	cancel()
	if err := wait(t, f.done); err == nil {
		t.Fatal("completed without Android approval")
	}
}

func TestWaitForMac(t *testing.T) {
	f := begin(t)
	c, _ := f.connect(t)
	done := make(chan error, 1)
	go func() { _, err := c.Receive(); done <- err }()
	select {
	case <-done:
		t.Fatal("payload before Mac approval")
	case <-time.After(60 * time.Millisecond):
	}
	f.approve <- sample
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, f.done); err != nil {
		t.Fatal(err)
	}
}

func TestRejectWrongTicket(t *testing.T) {
	for name, change := range map[string]func(*ticket){
		"pin":     func(v *ticket) { v.pin[0] ^= 1 },
		"session": func(v *ticket) { v.session[0] ^= 1 },
		"expiry":  func(v *ticket) { v.expires = v.expires.Add(-time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			f := begin(t)
			v, err := parseTicket(f.qr)
			if err != nil {
				t.Fatal(err)
			}
			change(&v)
			if _, err = Dial(t.Context(), v.String(), "", true); err != errUntrusted {
				t.Fatalf("incorrect pin or identity accepted: %v", err)
			}
			if err := wait(t, f.done); err == nil || len(f.code) > 0 {
				t.Fatal("invalid scan proceeded to confirmation")
			}
		})
	}
}

func TestCancel(t *testing.T) {
	t.Run("listener", func(t *testing.T) {
		f := begin(t)
		f.cancel()
		if err := wait(t, f.done); err != errCancelled {
			t.Fatal(err)
		}
		if _, err := Dial(t.Context(), f.qr, "", true); err == nil {
			t.Fatal("still listening")
		}
	})
	t.Run("paired", func(t *testing.T) {
		f := begin(t)
		c, _ := f.connect(t)
		f.cancel()
		if err := wait(t, f.done); err == nil {
			t.Fatal("ignored cancel")
		}
		if _, err := c.Receive(); err == nil {
			t.Fatal("released cancelled export")
		}
	})
	t.Run("phone", func(t *testing.T) {
		f := begin(t)
		c, cancel := f.connect(t)
		done := make(chan error, 1)
		go func() { _, err := c.Receive(); done <- err }()
		cancel()
		if err := wait(t, done); err == nil {
			t.Fatal("phone cancel")
		}
		if err := wait(t, f.done); err == nil {
			t.Fatal("server completed on disconnect")
		}
	})
}

func TestTicketFormat(t *testing.T) {
	v, _, err := issue(netip.MustParseAddrPort("192.168.4.12:43210"))
	if err != nil {
		t.Fatal(err)
	}
	raw := v.String()
	ok, err := parseTicket(raw)
	if err != nil || ok.String() != raw {
		t.Fatal("round trip", err)
	}
	for _, bad := range []string{"https://example.test", raw + ":", raw + " ", strings.Repeat("a", 181),
		strings.Replace(raw, ":1:", ":2:", 1), strings.Replace(raw, "43210", "22", 1), strings.Replace(raw, "192.168.4.12", "example.test", 1),
		strings.Replace(raw, ":43210:", ":043210:", 1), raw[:len(raw)-3]} {
		if _, err := parseTicket(bad); err != errInvalid {
			t.Fatal("invalid ticket", err)
		}
	}
	for _, offset := range []time.Duration{-time.Second, 24 * time.Hour} {
		v.expires = time.Now().Add(offset)
		if _, err := parseTicket(v.String()); err != errExpired {
			t.Fatal("invalid lifetime", err)
		}
	}
}

func TestPrivateLAN(t *testing.T) {
	p := netip.MustParsePrefix("192.168.25.3/24")
	if !allowedPeer(p, netip.MustParseAddr("192.168.25.4"), false) {
		t.Fatal("neighbor blocked")
	}
	for _, raw := range []string{"192.168.25.0", "192.168.25.255", "192.168.25.3", "192.168.26.4", "127.0.0.1", "169.254.0.1", "172.20.0.3", "8.8.8.8", "::1"} {
		if allowedPeer(p, netip.MustParseAddr(raw), false) {
			t.Fatal("allowed", raw)
		}
	}
	for _, raw := range []string{"127.0.0.1/8", "1.1.1.1/24", "192.168.25.3/0", "192.168.25.3/31", "192.168.25.3/32"} {
		if allowedPeer(netip.MustParsePrefix(raw), netip.MustParseAddr("192.168.25.4"), false) {
			t.Fatal("invalid network", raw)
		}
	}
}

func TestPayloadLimits(t *testing.T) {
	for _, bad := range []string{"", "null", "[]", "{", "{}{}", "{\"password\":\"redacted\"}",
		"{\"p\":[{\"smtpPassword\":\"redacted\"}]}", "{\"v\":1,\"v\":2}", "{\"p\":1,\"\\u0070\":2}",
		"{\"k\":" + strings.Repeat("[", 13) + strings.Repeat("]", 13) + "}",
		"{\"k\":\"" + strings.Repeat("x", MaxPayload) + "\"}"} {
		if validPayload([]byte(bad)) {
			t.Fatal("invalid payload")
		}
	}
	f := begin(t)
	c, _ := f.connect(t)
	f.approve <- []byte("[]")
	if _, err := c.Receive(); err == nil {
		t.Fatal("received invalid data")
	}
	if err := wait(t, f.done); err != errPayload {
		t.Fatal(err)
	}
}

func newPipe(t *testing.T) (*tls.Conn, *tls.Conn) {
	v, cfg, err := issue(netip.MustParseAddrPort("192.168.2.2:49153"))
	if err != nil {
		t.Fatal(err)
	}
	l, r := net.Pipe()
	l.SetDeadline(time.Now().Add(3 * time.Second))
	r.SetDeadline(time.Now().Add(3 * time.Second))
	return tls.Server(l, cfg), tls.Client(r, v.clientConfig())
}

func TestOversizeHeader(t *testing.T) {
	left, right := newPipe(t)
	go func() {
		defer left.Close()
		if readSignal(left, approve) == nil {
			binary.Write(left, binary.BigEndian, uint32(MaxPayload+1))
		}
	}()
	c := &Client{conn: right, ctx: t.Context(), expires: time.Now().Add(time.Second)}
	if _, err := c.Receive(); err != errPayload {
		t.Fatal("oversize", err)
	}
}
