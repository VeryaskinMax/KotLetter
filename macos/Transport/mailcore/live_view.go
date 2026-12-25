package mailcore

import (
	"context"
	"errors"
	"time"
)

// LiveView is a foreground reader shared by desktop and Android. Only read-only
// operations are exposed; no mail body, credentials or SQL ever leave it.
type LiveView struct{ conn *mailbox }

func OpenLiveView(ctx context.Context, host string, port int, login, password string) (*LiveView, error) {
	r := request{ctx: ctx, Action: "liveView", Endpoint: endpoint{Host: host, Port: port, Security: "TLS"}, Secret: credential{Login: login, Password: password}}
	return openLiveView(r)
}

func openLiveView(r request) (*LiveView, error) {
	c, err := imapLogin(r)
	if err != nil {
		return nil, err
	}
	return newLiveView(c), nil
}

func newLiveView(c *mailbox) *LiveView {
	c.compactFlags = true
	c.Timeout = 12 * time.Second
	return &LiveView{c}
}
func (v *LiveView) Close() { v.conn.Terminate() }

// Prefer a single LIST-STATUS for the whole tree. Plain LIST remains
// useful on servers without extension support.
func (v *LiveView) Catalog() (map[string]GmailFolder, error) {
	status, err := GmailStatus(v.conn.Client)
	if !errors.Is(err, ErrGmailStatus) {
		return status, err
	}
	list, err := v.conn.folders()
	if err != nil {
		return nil, err
	}
	out := make(map[string]GmailFolder, len(list))
	for _, f := range list {
		out[f.Remote] = GmailFolder{Delimiter: f.Delimiter, Selectable: f.Selectable}
	}
	return out, nil
}

type LiveFlags struct{ Seen, Important bool }

// EXAMINE binds UIDVALIDITY to this exact FETCH and catches moves even
// when the server emits no unsolicited EXPUNGE. Never trust sequence IDs.
func (v *LiveView) Flags(name string, valid uint32, count int, uids []uint32) (map[uint32]LiveFlags, error) {
	if valid == 0 || len(uids) > 128 {
		return nil, errors.New("invalid view")
	}
	box, err := v.conn.Select(name, true)
	if err != nil {
		return nil, err
	}
	if box.UidValidity != valid || int(box.Messages) != count {
		return nil, nil
	}
	out := make(map[uint32]LiveFlags, len(uids))
	if len(uids) == 0 {
		return out, nil
	}
	s := snapshot{ids: uids}
	complete, err := v.conn.snapshotFlags(name, &s)
	if !complete && !v.conn.compactFlags {
		return nil, errors.New("unsupported FETCH")
	}
	if err != nil || !complete {
		return nil, err
	}
	for _, id := range uids {
		out[id] = LiveFlags{!s.unread[id], s.flagged[id]}
	}
	return out, nil
}
