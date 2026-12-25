package transfer

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"
)

const (
	ready    = 1
	approve  = 2
	received = 3
)

func readSignal(c *tls.Conn, want byte) error {
	var data [1]byte
	if _, err := io.ReadFull(c, data[:]); err != nil {
		return errNetwork
	}
	if data[0] != want {
		return errInvalid
	}
	return nil
}

func earlier(t time.Time, limit time.Duration) time.Time {
	if deadline := time.Now().Add(limit); deadline.Before(t) {
		return deadline
	}
	return t
}

func reason(ctx context.Context, deadline time.Time, err error) error {
	switch {
	case ctx.Err() != nil:
		return errCancelled
	case !time.Now().Before(deadline):
		return errExpired
	case errors.Is(err, errUntrusted):
		return errUntrusted
	default:
		return errNetwork
	}
}

// Serve accepts at most one connection, then closes the listening socket.
// The parent sends the payload through approved only after the Mac user
// confirms the independently displayed code.
func Serve(ctx context.Context, fixture bool, announce func(string, string) error, approved <-chan []byte) error {
	prefix := netip.PrefixFrom(loopback, 32)
	if !fixture {
		var err error
		prefix, err = lan()
		if err != nil {
			return err
		}
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: prefix.Addr().AsSlice()})
	if err != nil {
		return errNetwork
	}
	defer listener.Close()
	stopListen := context.AfterFunc(ctx, func() { listener.Close() })
	defer stopListen()
	t, config, err := issue(listener.Addr().(*net.TCPAddr).AddrPort())
	if err != nil {
		return err
	}
	if listener.SetDeadline(t.expires) != nil || announce("qr", t.String()) != nil {
		return errNetwork
	}
	raw, err := listener.AcceptTCP()
	stopListen()
	listener.Close()
	if err != nil {
		return reason(ctx, t.expires, err)
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	if !allowedPeer(prefix, raw.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap(), fixture) {
		return errUntrusted
	}
	c := tls.Server(raw, config)
	if c.SetDeadline(earlier(t.expires, handshakeTimeout)) != nil {
		return errNetwork
	}
	if err := c.HandshakeContext(ctx); err != nil {
		return reason(ctx, t.expires, err)
	}
	code, err := displayCode(c)
	if err != nil {
		return err
	}
	var session [16]byte
	if _, err := io.ReadFull(c, session[:]); err != nil || subtle.ConstantTimeCompare(session[:], t.session[:]) != 1 {
		return errUntrusted
	}
	if c.SetDeadline(t.expires) != nil {
		return errNetwork
	}
	if _, err := c.Write([]byte{ready}); err != nil || announce("code", code) != nil {
		return errNetwork
	}
	if err := readSignal(c, approve); err != nil {
		return reason(ctx, t.expires, err)
	}
	// Keep observing a phone disconnect while waiting for Mac approval.
	ack := make(chan error, 1)
	go func() { ack <- readSignal(c, received) }()
	var data []byte
	select {
	case <-ctx.Done():
		return errCancelled
	case <-ack:
		return reason(ctx, t.expires, nil)
	case data = <-approved:
		if !validPayload(data) {
			return errPayload
		}
	}
	if ctx.Err() != nil || time.Now().After(t.expires) {
		return reason(ctx, t.expires, nil)
	}
	if c.SetDeadline(time.Now().Add(downloadTimeout)) != nil {
		return errNetwork
	}
	if binary.Write(c, binary.BigEndian, uint32(len(data))) != nil {
		return errNetwork
	}
	if _, err := c.Write(data); err != nil {
		return errNetwork
	}
	if err := <-ack; err != nil {
		return err
	}
	refs, err := offered(data)
	if err != nil || len(refs) == 0 {
		return err
	}
	return sendPasswords(ctx, c, refs, announce, approved)
}

type Client struct {
	Code    string
	ctx     context.Context
	conn    *tls.Conn
	expires time.Time
	idle    *time.Timer
	refs    []string
	read    bool
}

// Dial binds to the phone's active Wi-Fi/Ethernet address, supplied by
// Android LinkProperties. The QR must point to another host on that link.
func Dial(ctx context.Context, raw, network string, fixture bool) (*Client, error) {
	t, err := parseTicket(raw)
	if err != nil {
		return nil, err
	}
	prefix, err := netip.ParsePrefix(network)
	if fixture && t.endpoint.Addr() == loopback {
		prefix = netip.PrefixFrom(loopback, 32)
	} else {
		fixture = false
		if err != nil {
			return nil, errNetwork
		}
	}
	if !allowedPeer(prefix, t.endpoint.Addr(), fixture) {
		return nil, errInvalid
	}
	deadline := earlier(t.expires, handshakeTimeout)
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: prefix.Addr().AsSlice()}, Deadline: deadline}
	socket, err := dialer.DialContext(ctx, "tcp4", t.endpoint.String())
	if err != nil {
		return nil, reason(ctx, t.expires, err)
	}
	// A socket deadline alone won't close a connection while the phone
	// is still showing its confirmation screen and doing no network I/O.
	idle := time.AfterFunc(time.Until(t.expires), func() { socket.Close() })
	context.AfterFunc(ctx, func() {
		idle.Stop()
		socket.Close()
	})
	fail := func(err error) (*Client, error) {
		idle.Stop()
		socket.Close()
		return nil, reason(ctx, t.expires, err)
	}
	conn := tls.Client(socket, t.clientConfig())
	if err := conn.SetDeadline(deadline); err != nil {
		return fail(err)
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return fail(err)
	}
	if _, err := conn.Write(t.session[:]); err != nil || readSignal(conn, ready) != nil {
		return fail(err)
	}
	code, err := displayCode(conn)
	if err != nil || conn.SetDeadline(t.expires) != nil {
		return fail(err)
	}
	return &Client{Code: code, ctx: ctx, conn: conn, expires: t.expires, idle: idle}, nil
}

// Receive is called once, after the Android user confirms the code.
func (client *Client) Receive() ([]byte, error) {
	if client.read {
		return nil, errInvalid
	}
	client.read = true
	c := client.conn
	defer func() {
		if !client.HasOffer() {
			if client.idle != nil {
				client.idle.Stop()
			}
			c.NetConn().Close()
		}
	}()
	if _, err := c.Write([]byte{approve}); err != nil {
		return nil, reason(client.ctx, client.expires, err)
	}
	var size uint32
	if err := binary.Read(c, binary.BigEndian, &size); err != nil {
		return nil, reason(client.ctx, client.expires, err)
	}
	if size == 0 || size > MaxPayload {
		return nil, errPayload
	}
	client.expires = time.Now().Add(downloadTimeout)
	client.idle.Reset(downloadTimeout)
	if c.SetDeadline(client.expires) != nil {
		return nil, errNetwork
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c, data); err != nil {
		return nil, errNetwork
	}
	if !validPayload(data) {
		return nil, errPayload
	}
	refs, err := offered(data)
	if err != nil {
		return nil, err
	}
	if _, err := c.Write([]byte{received}); err != nil {
		return nil, errNetwork
	}
	client.refs = refs
	return data, nil
}
