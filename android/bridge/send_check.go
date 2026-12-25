package bridge

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"io"
	"log"
	"math"
	"net"
	"strconv"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-sasl"
)

// Resolve the current UID, not necessarily the one originally used to open
// the editor. Every successful IMAP replacement changes this identity.
func (m *Mailbox) submissionSource(key string) (draftLink, error) {
	var ref draftLink
	err := m.withDraftIndex(func(tx *sql.Tx, index draftIndex) error {
		if err := index.check(tx, key, true); err != nil {
			return err
		}
		ref = index.links[key]
		if ref.mid != "" || ref.pendingUID != 0 {
			// An interrupted APPEND must be reconciled before either
			// version can be treated as the authoritative server draft.
			return errors.New("draft_sync")
		}
		if ref.uid == 0 {
			id := serverID(key)
			if id == 0 {
				if ref.digest != "" {
					return errDraftChanged
				}
				return nil // local only, including a refused initial APPEND
			}
			err := tx.QueryRow("SELECT m.remote,m.valid,m.uid"+draftMessages+" AND m.id=?", id).Scan(&ref.remote, &ref.valid, &ref.uid)
			if errors.Is(err, sql.ErrNoRows) {
				return errDraftChanged
			}
			if err != nil {
				return errDraftStorage
			}
		}
		if ref.remote == "" || ref.remote != index.box || ref.valid != index.sources[ref.remote].valid || ref.valid <= 0 || ref.valid > math.MaxUint32 || ref.uid <= 0 || ref.uid > math.MaxUint32 {
			return errDraftChanged
		}
		return nil
	})
	return ref, err
}

// The local snapshot may predate a send on another device. Use EXAMINE and
// a single UID SEARCH, without fetching any body, changing flags or updating
// the local cache. An unavailable server cannot establish freshness.
func checkSourceUID(ref draftLink, host string, port int, login, password string) error {
	if ref.uid == 0 {
		return nil
	}
	return withReadSession(context.Background(), host, port, login, password, 15*time.Second, func(c *client.Client) error {
		defer c.Logout()
		return verifySourceUID(c, ref)
	})
}

func withReadSession(ctx context.Context, host string, port int, login, password string, timeout time.Duration, read func(*client.Client) error) error {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: timeout}, Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		var verify *tls.CertificateVerificationError
		if errors.As(err, &verify) {
			return errors.New("tls")
		}
		return lookupError(err, "network")
	}
	defer conn.Close()
	// Also bound the initial greeting and capability exchange, before the
	// library exposes a per-command timeout.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	c, err := client.New(conn)
	if err != nil {
		return lookupError(err, "network")
	}
	if logger, ok := c.ErrorLog.(*log.Logger); ok {
		logger.SetOutput(io.Discard)
	}
	c.Timeout = timeout
	plain, err := c.SupportAuth("PLAIN")
	if err != nil {
		return lookupError(err, "network")
	}
	if plain {
		err = c.Authenticate(sasl.NewPlainClient("", login, password))
	} else {
		err = c.Login(login, password)
	}
	if err != nil {
		return lookupError(err, "authentication")
	}
	return read(c)
}

func verifySourceUID(c *client.Client, ref draftLink) error {
	status, err := c.Select(ref.remote, true)
	if err != nil {
		return lookupError(err, "draft_sync")
	}
	if status.UidValidity != uint32(ref.valid) {
		return errDraftChanged
	}
	criteria := imap.NewSearchCriteria()
	criteria.Uid = new(imap.SeqSet)
	criteria.Uid.AddNum(uint32(ref.uid))
	criteria.WithoutFlags = []string{imap.DeletedFlag}
	ids, err := c.UidSearch(criteria)
	if err != nil {
		return lookupError(err, "draft_sync")
	}
	if len(ids) != 1 || ids[0] != uint32(ref.uid) {
		return errDraftChanged
	}
	return nil
}

func lookupError(err error, fallback string) error {
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return errors.New("timeout")
	}
	if network != nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("network")
	}
	return errors.New(fallback)
}
