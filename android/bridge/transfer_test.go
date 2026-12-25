//go:build integration

package bridge

import (
	"context"
	"testing"
	"time"

	"kotletter/transfer"
)

// No fixture address may be reached by a production build, even if
// a caller incorrectly passes testLoopback=true to the mobile binding.
func TestPairingGuards(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	announcements := make(chan string, 2)
	payload := make(chan []byte, 1)
	server := make(chan error, 1)
	go func() {
		server <- transfer.Serve(ctx, true, func(kind, value string) error {
			announcements <- value
			return nil
		}, payload)
	}()
	var qr string
	select {
	case qr = <-announcements:
	case err := <-server:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal("no QR")
	}
	for _, flags := range []struct{ fixture, loopback bool }{{false, false}, {false, true}, {true, false}} {
		p := NewPairing()
		p.SetNetwork("127.0.0.1/8")
		allowTransferFixture = flags.fixture
		_, err := p.Connect(qr, flags.loopback)
		allowTransferFixture = false
		if err == nil || err.Error() != "invalid" {
			t.Fatal(flags, err)
		}
		p.Cancel()
		p.Cancel()
	}
	p := NewPairing()
	defer p.Cancel()
	allowTransferFixture = true
	code, err := p.Connect(qr, true)
	allowTransferFixture = false
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-announcements:
		if got != code {
			t.Fatal("different verification codes")
		}
	case <-ctx.Done():
		t.Fatal("server approval timeout")
	}
	if _, err := p.Connect(qr, true); err == nil {
		t.Fatal("duplicate pairing")
	}
	payload <- []byte("{\"version\":1}")
	if data, err := p.Receive(); err != nil || string(data) != "{\"version\":1}" {
		t.Fatal(err)
	}
	if _, err := p.Receive(); err == nil {
		t.Fatal("duplicate receive")
	}
	select {
	case err := <-server:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("server did not complete")
	}
}
