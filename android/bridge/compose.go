package bridge

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"path/filepath"
	"strings"
	"time"
)

func newDraftKey() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type sourceLetter struct {
	ID, Date                                      int64
	Address, Sender, To, Subject, Body, MessageID string
	Refs, Recipients, Copies                      []string
	Files                                         []storedPart
	NeedsDownload                                 bool
}

// The SMTP envelope uses this exact string as MAIL FROM. A display name
// would be interpreted differently by the envelope and MIME parsers.
func bareAddress(address string) bool {
	if strings.ContainsAny(address, "\r\n\x00<>;,") {
		return false
	}
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address
}

// Use only the selected message's visible participants. Other messages in
// this conversation may contain private recipients or a different audience.
func replyAddresses(src sourceLetter, from string, all bool) (string, string) {
	var to, cc []string
	used := map[string]bool{strings.ToLower(from): true}
	add := func(group *[]string, addresses ...string) {
		for _, address := range addresses {
			key := strings.ToLower(address)
			if used[key] || !bareAddress(address) {
				continue
			}
			used[key] = true
			*group = append(*group, address)
		}
	}
	add(&to, src.Address)
	if all || strings.EqualFold(src.Address, from) {
		add(&to, src.Recipients...)
		if all {
			add(&cc, src.Copies...)
		}
	}
	if len(to) == 0 && len(cc) > 0 {
		to, cc = cc[:1], cc[1:]
	}
	if len(to) == 0 && strings.EqualFold(src.Address, from) {
		to = []string{from}
	}
	return strings.Join(to, ", "), strings.Join(cc, ", ")
}

func prefixedSubject(prefix, subject string) string {
	subject = strings.TrimSpace(strings.Join(strings.Fields(subject), " "))
	if len(subject) >= len(prefix) && strings.EqualFold(subject[:len(prefix)], prefix) {
		return subject
	}
	return prefix + " " + subject
}

// ComposeMessage builds an unsaved editor snapshot. No flags or mailboxes
// change until the caller explicitly saves a draft or sends it.
func (m *Mailbox) ComposeMessage(mode string, id int64, from string) ([]byte, error) {
	return m.ComposeLocalizedMessage(mode, id, from, "ru")
}

// Only newly generated quote headers depend on the UI language. Opening
// an existing draft must never rewrite its text after a language change.
func (m *Mailbox) ComposeLocalizedMessage(mode string, id int64, from, language string) ([]byte, error) {
	if !accountID.MatchString(filepath.Base(m.root)) || !bareAddress(from) {
		return nil, errors.New("invalid")
	}
	d := mobileDraft{Key: newDraftKey(), From: from, Refs: []string{}, Files: []draftPart{}}
	switch mode {
	case "new":
		return json.Marshal(d)
	case "reply", "replyAll", "forward":
	default:
		return nil, errors.New("invalid")
	}
	if _, err := m.currentFlags(id); err != nil {
		return nil, err
	}
	data, err := execute(m.root, map[string]any{"action": "readMessage", "id": id})
	if err != nil {
		return nil, err
	}
	var source []sourceLetter
	if json.Unmarshal(data, &source) != nil || len(source) != 1 || source[0].ID != id {
		return nil, errors.New("stale")
	}
	src := source[0]
	if src.NeedsDownload {
		return nil, errors.New("headers_only")
	}
	if mode == "forward" {
		d.Subject = prefixedSubject("Fwd:", src.Subject)
		layout := "Jan 2, 2006 15:04 MST"
		header := "\n\n---------- Forwarded message ----------\nFrom: %s <%s>\nTo: %s\nDate: %s\nSubject: %s\n\n%s"
		if language == "ru" {
			layout = "02.01.2006 15:04 MST"
			header = "\n\n---------- Пересланное письмо ----------\nОт: %s <%s>\nКому: %s\nДата: %s\nТема: %s\n\n%s"
		}
		d.Body = fmt.Sprintf(header, src.Sender, src.Address, src.To, time.Unix(src.Date, 0).Format(layout), src.Subject, src.Body)
		d.Files, err = m.copyDraftParts(id, src.Files)
		if err != nil {
			return nil, err
		}
	} else {
		d.Subject = prefixedSubject("Re:", src.Subject)
		d.Parent = src.MessageID
		d.Refs = append(d.Refs, src.Refs...)
		d.To, d.CC = replyAddresses(src, from, mode == "replyAll")
		if src.Body != "" {
			attribution := " wrote:"
			if language == "ru" {
				attribution = " писал(а):"
			}
			d.Body = "\n\n" + src.Address + attribution + "\n> " + strings.ReplaceAll(strings.TrimSpace(src.Body), "\n", "\n> ")
		}
	}
	return json.Marshal(d)
}
