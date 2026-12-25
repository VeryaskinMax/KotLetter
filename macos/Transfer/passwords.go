package transfer

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxRefs   = 64
	maxSecret = 4096
	maxFrame  = maxRefs * (3 + 6 + 2*maxSecret)
)

// An optional second exchange on this exact connection. No host, login or
// credential can appear in a request, only an ordered subset of local refs.
func offered(data []byte) ([]string, error) {
	var doc struct {
		Refs []string `json:"passwordRefs"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil, errPayload
	}
	if doc.Refs != nil && !validRefs(doc.Refs, doc.Refs) {
		return nil, errPayload
	}
	return doc.Refs, nil
}

func validRefs(refs, allowed []string) bool {
	if len(refs) == 0 || len(refs) > maxRefs {
		return false
	}
	seen := make(map[string]bool, len(allowed))
	for _, r := range allowed {
		seen[r] = true
	}
	for _, r := range refs {
		if !seen[r] || len(r) < 2 || len(r) > 3 || r[0] != 'p' {
			return false
		}
		n, err := strconv.Atoi(r[1:])
		if err != nil || n < 1 || n > maxRefs || strconv.Itoa(n) != r[1:] {
			return false
		}
		delete(seen, r)
	}
	return true
}

// Frame body repeats three UTF-8 values per requested profile. Each value
// starts with a big-endian uint16 length. The body never enters JSON.
func validPasswords(data []byte, refs []string) bool {
	for _, ref := range refs {
		for i := 0; i < 3; i++ {
			if len(data) < 2 {
				return false
			}
			n := int(binary.BigEndian.Uint16(data))
			data = data[2:]
			if n == 0 || n > maxSecret || n > len(data) || !utf8.Valid(data[:n]) {
				return false
			}
			if i == 0 && string(data[:n]) != ref {
				return false
			}
			data = data[n:]
		}
	}
	return len(data) == 0
}

func ReadPasswordFrame(r io.Reader) ([]byte, error) {
	var n uint32
	if binary.Read(r, binary.BigEndian, &n) != nil {
		return nil, errNetwork
	}
	if n == 0 || n > maxFrame {
		return nil, errPayload
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		clear(data)
		return nil, errNetwork
	}
	return data, nil
}

func sendPasswords(ctx context.Context, c *tls.Conn, allowed []string, announce func(string, string) error, approved <-chan []byte) error {
	var n uint16
	if binary.Read(c, binary.BigEndian, &n) != nil {
		return errNetwork
	}
	if n == 0 {
		return nil
	} // user chose settings only
	if n > 4*maxRefs {
		return errInvalid
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(c, raw); err != nil {
		return errNetwork
	}
	refs := strings.Split(string(raw), ",")
	if !validRefs(refs, allowed) {
		return errInvalid
	}
	ack := make(chan error, 1)
	go func() { ack <- readSignal(c, received) }()
	if announce("request", string(raw)) != nil {
		return errNetwork
	}
	select {
	case <-ctx.Done():
		return errCancelled
	case <-ack:
		return errNetwork
	case packet := <-approved:
		defer clear(packet)
		if !validPasswords(packet, refs) {
			return errPayload
		}
		if ctx.Err() != nil {
			return errCancelled
		}
		if binary.Write(c, binary.BigEndian, uint32(len(packet))) != nil {
			return errNetwork
		}
		if _, err := c.Write(packet); err != nil {
			return errNetwork
		}
		return <-ack
	}
}

func (client *Client) HasOffer() bool { return len(client.refs) > 0 }

// RequestPasswords consumes the offer, including on refusal and failure.
func (client *Client) RequestPasswords(request string) ([]byte, error) {
	if !client.HasOffer() {
		return nil, errInvalid
	}
	allowed := client.refs
	client.refs = nil
	defer client.idle.Stop()
	defer client.conn.NetConn().Close()
	if client.ctx.Err() != nil || !time.Now().Before(client.expires) {
		return nil, reason(client.ctx, client.expires, nil)
	}
	if len(request) > 4*maxRefs {
		return nil, errInvalid
	}
	refs := strings.Split(request, ",")
	if request != "" && !validRefs(refs, allowed) {
		return nil, errInvalid
	}
	if binary.Write(client.conn, binary.BigEndian, uint16(len(request))) != nil {
		return nil, errNetwork
	}
	if request == "" {
		return nil, nil
	}
	if _, err := io.WriteString(client.conn, request); err != nil {
		return nil, errNetwork
	}
	packet, err := ReadPasswordFrame(client.conn)
	if err != nil {
		return nil, err
	}
	if !validPasswords(packet, refs) {
		clear(packet)
		return nil, errPayload
	}
	if _, err := client.conn.Write([]byte{received}); err != nil || client.ctx.Err() != nil {
		clear(packet)
		return nil, errNetwork
	}
	return packet, nil
}
