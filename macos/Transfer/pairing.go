// Package transfer connects two explicitly paired devices for a single export.
// It has no access to the mail database, mailbox credentials or system trust store.
package transfer

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const (
	protocol         = "kotletter-transfer/1"
	lifetime         = 2 * time.Minute
	handshakeTimeout = 12 * time.Second
	downloadTimeout  = 5 * time.Minute
	MaxPayload       = 2 << 20
)

var (
	errInvalid   = errors.New("invalid")
	errExpired   = errors.New("expired")
	errUntrusted = errors.New("untrusted")
	errNetwork   = errors.New("network")
	errPayload   = errors.New("payload")
	errCancelled = errors.New("cancelled")
)

type ticket struct {
	endpoint netip.AddrPort
	expires  time.Time
	session  [16]byte
	pin      [sha256.Size]byte
}

func (t ticket) String() string {
	b64 := base64.RawURLEncoding
	return fmt.Sprintf("KotLetterTransfer:1:%s:%d:%s:%s", t.endpoint, t.expires.Unix(),
		b64.EncodeToString(t.session[:]), b64.EncodeToString(t.pin[:]))
}

func parseTicket(raw string) (ticket, error) {
	var t ticket
	if len(raw) > 180 {
		return t, errInvalid
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 7 {
		return t, errInvalid
	}
	var err error
	t.endpoint, err = netip.ParseAddrPort(parts[2] + ":" + parts[3])
	if err != nil || !t.endpoint.Addr().Is4() || t.endpoint.Port() < 1024 {
		return t, errInvalid
	}
	exp, err := strconv.ParseInt(parts[4], 10, 64)
	if err != nil {
		return t, errInvalid
	}
	t.expires = time.Unix(exp, 0)
	// A canonical round trip also rejects trailing data and alternate encodings.
	for i, out := range [][]byte{t.session[:], t.pin[:]} {
		b, err := base64.RawURLEncoding.DecodeString(parts[5+i])
		if err != nil || len(b) != len(out) {
			return t, errInvalid
		}
		copy(out, b)
	}
	if t.String() != raw {
		return t, errInvalid
	}
	if remaining := time.Until(t.expires); remaining <= 0 || remaining > lifetime+30*time.Second {
		return t, errExpired
	}
	return t, nil
}

var loopback = netip.MustParseAddr("127.0.0.1")

// prefix retains its host bits. Never let an untrusted QR select a public,
// routed, network, broadcast or local service address.
func usable(prefix netip.Prefix, addr netip.Addr) bool {
	if !addr.Is4() || !addr.IsPrivate() || !prefix.Contains(addr) || prefix.Bits() > 30 {
		return false
	}
	if !prefix.Masked().Addr().IsPrivate() {
		return false
	}
	return addr != prefix.Masked().Addr() && prefix.Contains(addr.Next())
}

func allowedPeer(prefix netip.Prefix, addr netip.Addr, fixture bool) bool {
	if fixture {
		return prefix.Addr() == loopback && addr == loopback
	}
	return addr != prefix.Addr() && usable(prefix, prefix.Addr()) && usable(prefix, addr)
}

// The Mac helper binds to a single active physical LAN address. Do not
// listen on wildcard, VPN, bridge or peer-to-peer discovery interfaces.
func lan() (netip.Prefix, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Prefix{}, errNetwork
	}
	for _, iface := range interfaces {
		if !strings.HasPrefix(iface.Name, "en") || iface.Flags&net.FlagUp == 0 ||
			iface.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addrs {
			if p, err := netip.ParsePrefix(address.String()); err == nil && usable(p, p.Addr()) {
				return p, nil
			}
		}
	}
	return netip.Prefix{}, errNetwork
}

// A client without the QR can still read the certificate in its own
// handshake. Do not put the one-time session value itself in that certificate.
func (t ticket) serial() *big.Int {
	digest := sha256.Sum256(t.session[:])
	return new(big.Int).SetBytes(digest[:16])
}

func issue(endpoint netip.AddrPort) (ticket, *tls.Config, error) {
	t := ticket{endpoint: endpoint, expires: time.Now().Add(lifetime).Truncate(time.Second)}
	rand.Read(t.session[:])
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return t, nil, errNetwork
	}
	cert := &x509.Certificate{
		SerialNumber: t.serial(),
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     t.expires,
		IPAddresses:  []net.IP{endpoint.Addr().AsSlice()},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		return t, nil, errNetwork
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return t, nil, errNetwork
	}
	t.pin = sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return t, &tls.Config{
		MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true, NextProtos: []string{protocol},
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}},
	}, nil
}

func (t ticket) clientConfig() *tls.Config {
	host := t.endpoint.Addr().String()
	return &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: host, SessionTicketsDisabled: true, NextProtos: []string{protocol},
		// Replace public CA verification only for this one connection.
		// Trust only the self-signed leaf whose key was scanned on the Mac.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 || cs.DidResume || cs.NegotiatedProtocol != protocol {
				return errUntrusted
			}
			cert := cs.PeerCertificates[0]
			if sha256.Sum256(cert.RawSubjectPublicKeyInfo) != t.pin || !cert.NotAfter.Equal(t.expires) ||
				cert.SerialNumber.Cmp(t.serial()) != 0 ||
				cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
				return errUntrusted
			}
			roots := x509.NewCertPool()
			roots.AddCert(cert)
			if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: host}); err != nil {
				return errUntrusted
			}
			return nil
		},
	}
}

// RFC 9266 tls-exporter. Never send or accept the display code over the wire.
func displayCode(conn *tls.Conn) (string, error) {
	state := conn.ConnectionState()
	if state.NegotiatedProtocol != protocol || state.DidResume {
		return "", errUntrusted
	}
	binding, err := state.ExportKeyingMaterial("EXPORTER-Channel-Binding", []byte{}, 32)
	if err != nil {
		return "", errUntrusted
	}
	return fmt.Sprintf("%X %X", binding[:2], binding[2:4]), nil
}
