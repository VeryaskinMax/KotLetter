package transfer

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func testFrame(values ...string) []byte {
	var out []byte
	for _, v := range values {
		out = binary.BigEndian.AppendUint16(out, uint16(len(v)))
		out = append(out, v...)
	}
	return out
}

func TestPasswordChoice(t *testing.T) {
	for _, request := range []string{"p2,p1", "p1", "", "p3", "p2,p2", "p1,other", "p1,", "p1:host", "p01"} {
		t.Run(request, func(t *testing.T) {
			f := begin(t)
			c, _ := f.connect(t)
			f.approve <- []byte(`{"version":1,"passwordRefs":["p1","p2"]}`)
			if _, err := c.Receive(); err != nil || !c.HasOffer() {
				t.Fatal("missing offer", err)
			}
			var expected []byte
			switch request {
			case "p2,p1":
				expected = testFrame("p2", "пример", "example", "p1", "test", "test")
			case "p1":
				expected = testFrame("p1", "test", "test")
			}
			done := make(chan error, 1)
			go func() {
				got, err := c.RequestPasswords(request)
				if err == nil && !bytes.Equal(got, expected) {
					err = errPayload
				}
				done <- err
			}()
			if expected != nil {
				if wait(t, f.request) != request {
					t.Fatal("request")
				}
				f.approve <- bytes.Clone(expected)
			}
			ok := request == "" || expected != nil
			if (wait(t, done) == nil) != ok || (wait(t, f.done) == nil) != ok {
				t.Fatal("incorrect outcome")
			}
			if len(f.request) > 0 {
				t.Fatal("unsolicited request forwarded")
			}
			if _, err := c.RequestPasswords("p1"); err == nil {
				t.Fatal("duplicate request")
			}
		})
	}
}

func TestPasswordFrameBinding(t *testing.T) {
	for _, frame := range [][]byte{nil, {0, 2, 1}, testFrame("p2", "a", "b"), testFrame("p1", "x", ""), testFrame("p1", "x", "y", "more"), testFrame("p1", "x", "\xff")} {
		if validPasswords(frame, []string{"p1"}) {
			t.Fatal("invalid frame accepted")
		}
	}
	for _, payload := range []string{`{"passwordRefs":["p1","p1"]}`, `{"passwordRefs":["p65"]}`, `{"passwordRefs":["a"]}`} {
		if _, err := offered([]byte(payload)); err == nil {
			t.Fatal("invalid offer")
		}
	}
	if _, err := ReadPasswordFrame(bytes.NewReader([]byte{255, 255, 255, 255})); err == nil {
		t.Fatal("oversized frame")
	}
}
func TestCancelPasswordApproval(t *testing.T) {
	f := begin(t)
	c, cancel := f.connect(t)
	f.approve <- []byte(`{"passwordRefs":["p1"]}`)
	if _, err := c.Receive(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.RequestPasswords("p1"); done <- err }()
	wait(t, f.request)
	cancel()
	if wait(t, f.done) == nil || wait(t, done) == nil {
		t.Fatal("cancelled transfer succeeded")
	}
}
