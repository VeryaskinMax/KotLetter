package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"time"

	"kotletter/transport/mailcore"
)

// Use the server's UIDNEXT from the last successful sync. MAX(uid)+1
// would cause an immediate wakeup loop after deleting the newest message.
type watchCursor struct {
	Valid, Next, Count uint32
}

// InboxWatch is a single cancellable, read-only IMAP IDLE watch. It owns
// neither the sync worker's socket nor any local database handles.
type InboxWatch struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	cursor *watchCursor
	signal chan struct{}
	used   atomic.Bool
}

// NewWatch captures the last sync on this specific Mailbox. A new handle,
// a running sync or a failed import cannot supply a reliable baseline.
func (m *Mailbox) NewWatch() *InboxWatch {
	ctx, cancel := context.WithCancelCause(context.Background())
	w := &InboxWatch{ctx: ctx, cancel: cancel}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stats.Success && !m.stats.Running && accountID.MatchString(filepath.Base(m.root)) {
		w.cursor = m.stats.inbox
		w.signal = m.signalLocked()
	}
	return w
}

// Cancel can precede AwaitChange or interrupt a blocking call.
func (w *InboxWatch) Cancel() {
	if w.cancel != nil {
		w.cancel(context.Canceled)
	}
}

// AwaitChange returns true on a delivery or a changed snapshot at login.
// False without an error requests normal polling (no cursor or IDLE).
func (w *InboxWatch) AwaitChange(host string, port int, login, password string) (bool, error) {
	return w.awaitChange(host, port, login, password, mailcore.IsYandexIMAP(host))
}

// Only reconnect a dropped, established Yandex listener. Failed logins,
// immediate disconnects and explicit server refusals keep the normal backoff.
type idleFailure struct {
	Stage, Phase, Reason, Status, Transport string
}

func (d idleFailure) retryDelay(attempt int, listening time.Duration) time.Duration {
	if attempt >= 2 || listening < 5*time.Second || d.Stage != "idle" ||
		d.Phase != "listening" || d.Status != "" || d.Reason != "disconnected" {
		return 0
	}
	switch d.Transport {
	case "eof", "reset", "truncated":
		if listening >= 30*time.Second {
			return time.Second
		}
		return 2 * time.Second
	}
	return 0
}

func (w *InboxWatch) awaitChange(host string, port int, login, password string, yandex bool) (bool, error) {
	if w.ctx == nil || w.used.Swap(true) {
		return false, errors.New("invalid")
	}
	defer w.Cancel()
	if w.ctx.Err() != nil {
		return false, errors.New("cancelled")
	}
	if !validConnection(host, port, login, password) {
		return false, errors.New("invalid")
	}
	if w.cursor == nil || w.cursor.Valid == 0 {
		return false, nil
	}
	fields := connection(host, port, login, password)
	fields["action"], fields["inbox"] = "watchInbox", w.cursor
	fields["watchFlags"] = true
	changed := errors.New("inbox changed")
	// Stay inside the original Kotlin timeout (60/300 s) and reuse the
	// cursor. EXAMINE on reconnect catches mail delivered during the gap.
	for attempt := 0; ; attempt++ {
		var ready time.Time
		var failure idleFailure
		_, err := executeContext(w.ctx, "", fields, func(line []byte) {
			var event struct {
				Progress   struct{ InboxReady, InboxChanged, InboxActivity bool }
				Diagnostic idleFailure
			}
			if json.Unmarshal(line, &event) != nil {
				return
			}
			failure = event.Diagnostic
			if event.Progress.InboxReady && ready.IsZero() {
				ready = time.Now()
			}
			if event.Progress.InboxActivity {
				select {
				case w.signal <- struct{}{}:
				default:
				}
			}
			if event.Progress.InboxChanged {
				w.cancel(changed)
			}
		})
		switch context.Cause(w.ctx) {
		case changed:
			return true, nil
		case context.Canceled:
			return false, errors.New("cancelled")
		}
		if !yandex || err == nil || ready.IsZero() {
			return false, err
		}
		delay := failure.retryDelay(attempt, time.Since(ready))
		if delay == 0 {
			return false, err
		}
		select {
		case <-w.ctx.Done():
			return false, errors.New("cancelled")
		case <-time.After(delay):
		}
	}
}
