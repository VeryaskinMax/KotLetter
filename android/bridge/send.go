package bridge

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kotletter/transport/mailcore"
)

// CheckSMTP authenticates over implicit TLS. No envelope is submitted.
func CheckSMTP(host string, port int, login, password string) error {
	return CheckSMTPWithSecurity(host, port, login, password, "TLS")
}

func outgoingConnection(host string, port int, login, password, security string) map[string]any {
	fields := connection(host, port, login, password)
	fields["endpoint"].(map[string]any)["security"] = security
	return fields
}

// CheckSMTPWithSecurity accepts encrypted transports only.
func CheckSMTPWithSecurity(host string, port int, login, password, security string) error {
	if !validConnection(host, port, login, password) || (security != "TLS" && security != "STARTTLS") {
		return errors.New("invalid")
	}
	fields := outgoingConnection(host, port, login, password, security)
	fields["action"] = "smtp"
	_, err := execute("", fields)
	return err
}

// Match mailcore's sentDestination before SMTP so a missing mapping can be
// fixed before the message leaves the device. Outbox is never a Sent folder.
func (m *Mailbox) checkSentFolder() error {
	list, err := savedFolders(m.root)
	if err != nil {
		return err
	}
	if sentBox(list) == "" {
		return errors.New("sent_folder")
	}
	return nil
}

func sentBox(list []folder) string {
	var box string
	for _, f := range list {
		if !f.Selected || !f.Selectable || strings.TrimSpace(f.Local) != "Отправленные" {
			continue
		}
		leaf := f.Remote
		if i := strings.LastIndex(leaf, f.Delimiter); f.Delimiter != "" && i >= 0 {
			leaf = leaf[i+len(f.Delimiter):]
		}
		if strings.EqualFold(leaf, "Исходящие") || strings.EqualFold(leaf, "Outbox") {
			continue
		}
		if box != "" {
			return ""
		}
		box = f.Remote
	}
	return box
}

// The Sent queue persists messages, not an IMAP destination. Do not
// redirect an accepted or uncertain send during a later folder remap.
func hasQueuedSent(db *sql.DB) (bool, error) {
	var exists bool
	if db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='sent_queue')").Scan(&exists) != nil {
		return false, errors.New("storage")
	}
	if exists && db.QueryRow("SELECT EXISTS(SELECT 1 FROM sent_queue)").Scan(&exists) != nil {
		return false, errors.New("storage")
	}
	return exists, nil
}

func (m *Mailbox) checkPendingSentFolder(db *sql.DB, list []folder) error {
	if exists, err := hasQueuedSent(db); err != nil || !exists {
		return err
	}
	old, err := savedFolders(m.root)
	if err != nil {
		return err
	}
	target, previous := sentBox(list), sentBox(old)
	if target == "" || (previous != "" && previous != target) {
		return errors.New("sent_folder")
	}
	return nil
}

// SendDraft sends only the revision explicitly approved in the editor. The
// core reserves a durable submission before SMTP, then files a local Sent
// copy and queues its IMAP append. Sync never repeats the SMTP transaction.
func (m *Mailbox) SendDraft(key, revision, host string, port int, login, password, imapHost string, imapPort int) error {
	return m.SendWithSettings(key, revision, host, port, login, password, "TLS", imapHost, imapPort, login, password)
}

// SendWithSettings keeps the IMAP preflight credentials separate from SMTP.
func (m *Mailbox) SendWithSettings(key, revision, host string, port int, login, password, security, imapHost string, imapPort int, imapLogin, imapPassword string) error {
	defer m.cleanParts()
	if (security != "TLS" && security != "STARTTLS") || !validConnection(host, port, login, password) || !validConnection(imapHost, imapPort, imapLogin, imapPassword) || !accountID.MatchString(filepath.Base(m.root)) {
		return errors.New("invalid")
	}
	locks := m.draftLocks()
	locks.operation.RLock()
	defer locks.operation.RUnlock()
	path, err := m.draftPathForKey(key)
	if err != nil {
		return err
	}
	// An unrelated APPEND may take minutes. Only wait if this very draft's
	// server UID is being replaced, then verify its new identity as usual.
	release := mailcore.LockDraftRevision(path)
	defer release()
	locks.files.Lock()
	defer locks.files.Unlock()
	ref, err := m.submissionSource(key)
	if err != nil {
		return err
	}
	d, err := m.loadDraft(key)
	if os.IsNotExist(err) {
		return errors.New("stale")
	}
	if err != nil {
		return err
	}
	if revision == "" || revision != d.Revision {
		return errors.New("stale")
	}
	if !bareAddress(d.From) {
		return errors.New("invalid")
	}
	if strings.TrimSpace(d.To) == "" || strings.ContainsAny(d.To+d.CC, "\r\n\x00") {
		return errors.New("recipients")
	}
	if strings.TrimSpace(d.Subject) == "" || strings.ContainsAny(d.Subject, "\r\n\x00") {
		return errors.New("subject")
	}
	if err := m.checkSentFolder(); err != nil {
		return err
	}
	wire, err := m.wireDraft(d)
	if err != nil {
		return err
	}
	if wire.revision() != revision {
		return errors.New("stale")
	}
	if err := m.verifyDraftParts(d.Files); err != nil {
		return err
	}
	if err := checkSourceUID(ref, imapHost, imapPort, imapLogin, imapPassword); err != nil {
		return err
	}
	if err := m.queueParts(d.Files); err != nil {
		return err
	}
	fields := outgoingConnection(host, port, login, password, security)
	fields["action"], fields["draft"] = "send", wire
	fields["draftKey"], fields["draftDigest"] = key, revision
	if _, err := m.executeDraft(fields); err != nil {
		if err.Error() == "storage" {
			// The core withholds arbitrary SMTP replies. Never translate a
			// failed local commit or ambiguous delivery into a safe retry.
			pending, e := m.pendingSubmissions()
			if e != nil {
				return errors.New("uncertain")
			}
			for _, p := range pending {
				if p.DraftKey == key {
					return errors.New("uncertain")
				}
			}
			return errors.New("smtp")
		}
		return err
	}
	// reserveSubmission binds the source, and recordSent retires it in the
	// same transaction as SMTP success. Repeating retireDrafts here would
	// contend with an unrelated IMAP download for the profile's sync lock.
	// locks.files still protects the exact revision validated above.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.New("sent_cleanup")
	}
	return nil
}

type submission struct {
	ID                                          int64
	MID, Subject, To, CC, DraftKey, DraftDigest string
}

type submissionPreview struct {
	Token, Key, To, Subject string
}

func (m *Mailbox) pendingSubmissions() ([]submission, error) {
	if !accountID.MatchString(filepath.Base(m.root)) {
		return nil, errors.New("invalid")
	}
	raw, err := execute(m.root, map[string]any{"action": "pendingSent"})
	if err != nil {
		return nil, err
	}
	var pending []submission
	if json.Unmarshal(raw, &pending) != nil {
		return nil, errors.New("storage")
	}
	return pending, nil
}

func (m *Mailbox) submissionToken(p submission) string {
	key := fmt.Sprintf("%s:%d:%s", filepath.Base(m.root), p.ID, p.MID)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func (m *Mailbox) findSubmission(token string) (submission, error) {
	rows, err := m.pendingSubmissions()
	if err != nil {
		return submission{}, err
	}
	for _, p := range rows {
		if m.submissionToken(p) == token {
			return p, nil
		}
	}
	return submission{}, errors.New("stale")
}

// PendingSubmissions exposes only unresolved attempts, without message
// content, wire data or identifiers that could be reused across accounts.
func (m *Mailbox) PendingSubmissions() ([]byte, error) {
	locks := m.draftLocks()
	// Refreshing the list must not queue a writer behind an unrelated
	// APPEND. The file lock already covers live SMTP and resolution.
	locks.files.Lock()
	defer locks.files.Unlock()
	rows, err := m.pendingSubmissions()
	if err != nil {
		return nil, err
	}
	out := make([]submissionPreview, 0, len(rows))
	for _, p := range rows {
		out = append(out, submissionPreview{Token: m.submissionToken(p), Key: p.DraftKey, To: p.To, Subject: p.Subject})
	}
	return json.Marshal(out)
}

// CheckSubmission looks up the exact Message-ID via IMAP. An absent copy
// alone cannot establish whether the server accepted the SMTP submission.
func (m *Mailbox) CheckSubmission(token, host string, port int, login, password string) (bool, error) {
	if !validConnection(host, port, login, password) {
		return false, errors.New("invalid")
	}
	p, err := m.findSubmission(token)
	if err != nil {
		return false, err
	}
	fields := connection(host, port, login, password)
	fields["action"], fields["id"], fields["name"] = "checkPendingSent", p.ID, p.MID
	raw, err := execute(m.root, fields)
	if err != nil {
		return false, err
	}
	var found bool
	if json.Unmarshal(raw, &found) != nil {
		return false, errors.New("storage")
	}
	return found, nil
}

// ResolveSubmission applies an explicit decision, never a retry. Keeping
// the draft on rejection allows a later, separately approved send.
func (m *Mailbox) ResolveSubmission(token string, sent bool) error {
	defer m.cleanParts()
	locks := m.draftLocks()
	locks.lockBoth()
	defer locks.unlockBoth()
	p, err := m.findSubmission(token)
	if err != nil {
		return err
	}
	target := "notSent"
	if sent {
		target = "sent"
	}
	_, err = m.executeDraft(map[string]any{"action": "resolvePendingSent", "id": p.ID, "name": p.MID, "target": target})
	if err != nil {
		return err
	}
	if sent && p.DraftKey != "" {
		d, err := m.loadDraft(p.DraftKey)
		if err != nil || d.Revision != p.DraftDigest || m.deleteDraft(p.DraftKey) != nil {
			return errors.New("sent_cleanup")
		}
	}
	return nil
}
