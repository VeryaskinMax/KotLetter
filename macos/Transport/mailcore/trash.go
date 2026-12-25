package mailcore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/commands"
)

// Capture remote identities before showing a destructive confirmation. New arrivals
// and replacement mailboxes cannot become targets while the dialog is open.
type trashItem struct {
	ID         int64
	Remote     string
	Valid, UID uint32
}

// A queued move out of Trash takes precedence even before the next IMAP sync.
const trashSource = ` FROM messages m JOIN folders f ON m.remote=f.remote
	WHERE f.present=1 AND f.selected=1 AND f.local=? AND coalesce(m.local_override,f.local)=?
	AND m.pending='' AND m.valid>0 AND m.uid>0`

func (s *store) trashItems(r request) ([]trashItem, error) {
	rows, e := s.Query("SELECT m.id,m.remote,m.valid,m.uid"+trashSource, systemFolders[4], systemFolders[4])
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	selected := map[int64]bool{}
	for _, id := range r.IDs {
		selected[id] = true
	}
	items := []trashItem{}
	for rows.Next() {
		var item trashItem
		if err := rows.Scan(&item.ID, &item.Remote, &item.Valid, &item.UID); err != nil {
			return nil, err
		}
		if r.Group || selected[item.ID] {
			items = append(items, item)
		}
	}
	return items, rows.Err()
}

type purgeProgress struct {
	Stage                             string
	Attempt, RetrySeconds             int
	Total, Deleted, Skipped, InFlight int
}

// Retry only the initial connection. Never replay a STORE or EXPUNGE whose
// response may have been lost. An explicit authentication rejection is final.
func purgeLogin(r request, login func(request) (*mailbox, error), report func(progress), wait func(time.Duration)) (*mailbox, error) {
	for attempt := 1; ; attempt++ {
		r.loginAttempt = attempt
		report(progress{Purge: &purgeProgress{Stage: "connecting", Attempt: attempt, Total: len(r.Trash)}})
		c, err := login(r)
		if err == nil {
			return c, nil
		}
		d := detailFor(err)
		d.Attempt = attempt
		if attempt >= 2 || !errors.Is(err, interruptedLogin) {
			return nil, diagnosticError{err, d}
		}
		const seconds = 3
		report(progress{Diagnostic: &d, Purge: &purgeProgress{Stage: "retry", Attempt: attempt, RetrySeconds: seconds, Total: len(r.Trash)}})
		wait(seconds * time.Second)
	}
}

// Keep even sparse 10-digit UIDs below a 4 KiB command line.
const purgeBatchSize = 250

func (s *store) purge(r request, c *mailbox, report func(progress)) error {
	state := purgeProgress{Stage: "checking", Total: len(r.Trash)}
	publish := func(p purgeProgress) { report(progress{Purge: &p}) }
	publish(state)
	supported, err := c.Support("UIDPLUS")
	if err != nil {
		return atStage(err, "purge", "CAPABILITY", "", nil)
	}
	if !supported {
		return notice("Сервер не поддерживает выборочное удаление по UID.")
	}
	type box struct {
		remote string
		valid  uint32
	}
	groups := map[box][]uint32{}
	for _, item := range r.Trash {
		var present bool
		err := s.QueryRow("SELECT EXISTS(SELECT 1"+trashSource+" AND m.id=? AND m.remote=? AND m.valid=? AND m.uid=?)", systemFolders[4], systemFolders[4], item.ID, item.Remote, item.Valid, item.UID).Scan(&present)
		if err != nil {
			return err
		}
		if !present {
			state.Skipped++
			continue
		}
		key := box{item.Remote, item.Valid}
		groups[key] = append(groups[key], item.UID)
	}
	publish(state)
	for key, uids := range groups {
		box, err := c.Select(key.remote, false)
		if err != nil {
			return atStage(err, "purge", "SELECT", systemFolders[4], nil)
		}
		if box.UidValidity != key.valid {
			return notice("UIDVALIDITY изменился. Обновите почту перед удалением.")
		}
		if box.ReadOnly {
			return notice("Сервер открыл корзину только для чтения.")
		}
		slices.Sort(uids)
		unique := slices.Compact(uids)
		state.Skipped += len(uids) - len(unique)
		for batch := range slices.Chunk(unique, purgeBatchSize) {
			set := new(imap.SeqSet)
			set.AddNum(batch...)
			state.Stage, state.InFlight = "deleting", len(batch)
			publish(state)
			if command, status, err := c.expungeCommand(set); err != nil {
				return atStage(err, "purge", command, systemFolders[4], status)
			}
			if err := s.commitPurge(key.remote, key.valid, batch); err != nil {
				return atStage(err, "storage", "", "", nil)
			}
			state.Deleted += len(batch)
			state.InFlight = 0
			publish(state)
		}
	}
	return nil
}

// Commit only after UID EXPUNGE succeeds, including when polling is paused.
func (s *store) commitPurge(remote string, valid uint32, uids []uint32) error {
	encoded, err := json.Marshal(uids)
	if err != nil {
		return err
	}
	return transaction(s.DB, func(tx *sql.Tx) error {
		result, err := tx.Exec("DELETE FROM messages WHERE remote=? AND valid=? AND uid IN (SELECT value FROM json_each(?))", remote, valid, string(encoded))
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != int64(len(uids)) {
			return errors.New("trash selection changed during commit")
		}
		_, err = tx.Exec("UPDATE inventory SET history=max(0,history-?) WHERE remote=?", n, remote)
		return err
	})
}

// Caller verified UIDPLUS, the selected mailbox, write access and UIDVALIDITY.
func (c *mailbox) expungeUIDs(set *imap.SeqSet) error {
	_, _, err := c.expungeCommand(set)
	return err
}

func (c *mailbox) expungeCommand(set *imap.SeqSet) (string, *imap.StatusResp, error) {
	if err := c.UidStore(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil); err != nil {
		return "UID_STORE", nil, err
	}
	cmd := &commands.Uid{Cmd: &imap.Command{Name: "EXPUNGE", Arguments: []interface{}{set}}}
	status, err := c.Execute(cmd, nil)
	if err == nil {
		err = status.Err()
	}
	return "UID_EXPUNGE", status, err
}
