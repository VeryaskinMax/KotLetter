package mailcore

import (
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
)

// Re-entering IDLE itself can lose the session on Yandex. Keep the same
// two-minute renewal as other hosts, with TCP probes for silent outages.
const idleRenewal = 2 * time.Minute

func probeIdleSocket(r request) bool {
	return r.Action == "watchInbox" && IsYandexIMAP(r.Endpoint.Host)
}

// IsYandexIMAP identifies the Yandex hosts supported by both clients.
func IsYandexIMAP(host string) bool {
	switch strings.TrimSuffix(strings.ToLower(host), ".") {
	case "imap.yandex.ru", "imap.yandex.com", "imap.ya.ru":
		return true
	default:
		return false
	}
}

// Compare the end of a sync with the first EXAMINE, including an empty inbox.
// A delivery during login must not wait for a second delivery to wake us up.
type inboxCursor struct {
	Valid, Next, Count uint32
}

// Use the library's IDLE handshake, but only report readiness after the server
// has actually accepted IDLE. Capability alone isn't enough to suspend polling.
type inboxIdle struct {
	watchFlags bool
	*responses.Idle
	box        *imap.MailboxStatus
	previous   *inboxCursor
	report     func(progress)
	ready      atomic.Bool
	bye        atomic.Pointer[syncDiagnostic]
	count      uint32
	lastExists uint32
}

func (h *inboxIdle) Handle(resp imap.Resp) error {
	switch v := resp.(type) {
	case *imap.StatusResp:
		if v.Type == imap.StatusRespBye {
			// Preserve only recognized protocol tokens and the coarse reason.
			// Let go-imap process BYE normally and close its connection.
			d := detailFor(atStage(errors.New(v.Info), "idle", "IDLE", "INBOX", v))
			d.Status = "BYE"
			if d.Reason == "unknown" {
				d.Reason = "disconnected"
			}
			h.bye.Store(&d)
		}
	case *imap.ContinuationReq:
		if !h.ready.Swap(true) {
			changed := false
			if h.previous != nil {
				current := inboxCursor{h.box.UidValidity, h.box.UidNext, h.box.Messages}
				changed = current != *h.previous
				h.count = current.Count
				h.lastExists = current.Count
				h.previous = nil
			} else if h.box.Messages != h.lastExists {
				// go-imap handles unsolicited EXISTS itself between DONE and
				// the next IDLE command. Compare inside its reader goroutine.
				changed = h.box.Messages > h.count
				h.count, h.lastExists = h.box.Messages, h.box.Messages
			}
			h.report(progress{InboxReady: true, InboxChanged: changed})
		}
	case *imap.DataResp:
		name, fields, ok := imap.ParseNamedResp(v)
		if ok && len(fields) > 0 {
			// A FLAGS update is only a wake-up hint. Never translate its
			// sequence number to a local UID or infer delivery from it.
			if h.watchFlags && h.ready.Load() && (name == "FETCH" || name == "EXPUNGE") {
				h.report(progress{InboxActivity: true})
			}
			switch name {
			case "EXISTS":
				if count, err := imap.ParseNumber(fields[0]); err == nil {
					if h.previous == nil && count > h.count {
						h.report(progress{InboxChanged: true})
					}
					h.count, h.lastExists = count, count
				}
			case "EXPUNGE":
				// A removal and a delivery can leave the same total count.
				if h.count > 0 {
					h.count--
				}
			}
		}
	}
	return h.Idle.Handle(resp)
}

// Dedicated read-only connection. No store, profile lock or network mutations.
// The caller terminates this worker on pause, sleep or a profile change.
func (c *mailbox) watchInbox(previous inboxCursor, report func(progress), renew time.Duration) (bool, error) {
	started := time.Now()
	supported, err := c.Support("IDLE")
	if err != nil || !supported {
		return false, c.sessionError(atStage(err, "idle", "CAPABILITY", "INBOX", nil), "command", started)
	}
	started = time.Now()
	box, err := c.Select("INBOX", true)
	if err != nil {
		return false, c.sessionError(atStage(err, "idle", "EXAMINE", "INBOX", nil), "command", started)
	}
	if box.UidValidity == 0 {
		return false, diagnosticError{errors.New("missing inbox UIDVALIDITY"), syncDiagnostic{Stage: "idle", Command: "EXAMINE", Reason: "invalid_response", Folder: "inbox", Attempt: 1}}
	}
	h := inboxIdle{watchFlags: c.watchFlags, box: box, previous: &previous, report: report}
	// The usual 35 s command deadline is too short for IDLE. Renew regularly
	// to bound the lifetime of a half-open connection, including a stalled DONE.
	c.Timeout = renew + timeout
	for {
		stop := make(chan struct{})
		h.Idle = &responses.Idle{Stop: stop, RepliesCh: make(chan []byte, 1)}
		h.ready.Store(false)
		started = time.Now()
		timer := time.AfterFunc(renew, func() { close(stop) })
		status, err := c.Execute(&commands.Idle{}, &h)
		early := timer.Stop()
		if early {
			close(stop)
		}
		if err == nil {
			err = status.Err()
		}
		if err == nil && !early && h.ready.Load() {
			continue
		}
		phase := "listening"
		if !h.ready.Load() {
			phase = "handshake"
		} else if !early {
			phase = "renewal"
		}
		if bye := h.bye.Load(); bye != nil && err != nil {
			err = diagnosticError{err, *bye}
		} else if err != nil {
			err = atStage(err, "idle", "IDLE", "INBOX", status)
		} else {
			err = diagnosticError{errors.New("IDLE ended unexpectedly"), syncDiagnostic{Stage: "idle", Command: "IDLE", Reason: "session", Folder: "inbox", Attempt: 1}}
		}
		return false, c.sessionError(err, phase, started)
	}
}
