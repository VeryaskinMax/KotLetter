package bridge

import (
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"path"
	"strings"
	"unicode"
)

// Only expose fields the Android reader needs. In particular, attachment
// storage keys, content IDs and the original content location stay in Go.
type readerMessage struct {
	ID, Date                                int64
	Sender, Address, Subject, Body, Warning string
	Seen, Flagged, NeedsDownload            bool
	To, LocalFolder, Pending                string
	FromSent                                bool
	HTML                                    string `json:",omitempty"`
	ExternalImages                          bool   `json:",omitempty"`
}

type readerPart struct {
	Token, Name, Media string
	Size               int64
	Inline             bool
}

type readerCard struct {
	readerMessage
	Files    []readerPart `json:",omitempty"`
	mailbox  *Mailbox
	external map[string]string
}

func (m *Mailbox) readerResult(id int64, raw []byte) ([]byte, error) {
	card, err := m.readCard(id, raw)
	if err != nil {
		return nil, err
	}
	if card == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]*readerCard{card})
}

type readerSource struct {
	readerMessage
	Files []storedPart
}

// OpenSingle returns a single sanitized card. Reading the current IMAP
// mapping, flags and body in one snapshot also protects a previously expanded
// thread from UIDVALIDITY changes. The caller still explicitly sets Seen.
func (m *Mailbox) OpenSingle(id int64) ([]byte, error) {
	if m.demo() {
		raw, err := m.OpenMessage(id)
		if err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || len(items) != 1 {
			return nil, errors.New("stale")
		}
		return items[0], nil
	}
	db, err := m.readOnlyDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var raw []byte
	var stamp int64
	var folder, subject, pending string
	var seen, important bool
	err = db.QueryRow(`SELECT m.content,m.stamp,m.subject,coalesce(m.local_override,f.local),m.pending,m.seen,`+searchFlag+`
		FROM messages m JOIN folders f ON f.remote=m.remote WHERE m.id=? AND `+currentMessage("m", "f"), id).
		Scan(&raw, &stamp, &subject, &folder, &pending, &seen, &important)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("stale")
	}
	var msg readerSource
	if err != nil || json.Unmarshal(raw, &msg) != nil {
		return nil, errors.New("storage")
	}
	msg.ID, msg.Date, msg.Subject, msg.Seen, msg.Flagged = id, stamp, subject, seen, important
	msg.Pending, msg.LocalFolder, msg.FromSent = pending, folder, folder == "Отправленные"
	return json.Marshal(m.card(msg))
}

func (m *Mailbox) readCard(id int64, raw []byte) (*readerCard, error) {
	var source []readerSource
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, errors.New("storage")
	}
	for _, msg := range source {
		if msg.ID == id {
			return m.card(msg), nil
		}
	}
	return nil, nil
}

func (m *Mailbox) card(msg readerSource) *readerCard {
	id := msg.ID
	card := readerCard{readerMessage: msg.readerMessage, mailbox: m}
	images := map[string]int{}
	if len(msg.Files) > 0 {
		// Missing files must not prevent offline reading of the message.
		dir, _ := m.partDirectory()
		if dir != nil {
			defer dir.Close()
		}
		for i, f := range msg.Files {
			media, _, err := mime.ParseMediaType(f.Media)
			if err != nil || !strings.Contains(media, "/") || strings.Contains(media, "*") {
				media = "application/octet-stream"
			}
			p := readerPart{Token: m.partToken(id, i, f.Key), Name: displayFilename(f.Name), Media: media, Size: partSize(dir, f.Key)}
			card.Files = append(card.Files, p)
			if p.Size > 0 && p.Size <= 8<<20 && rasterMedia(media) {
				images["kotletter-image://local/"+f.Key] = i
			}
		}
	}
	if card.HTML != "" {
		card.composeHTML(images)
	}
	return &card
}

// A MIME filename is a suggested display name for the document picker only.
// Remove path components, invisible direction overrides and control characters.
func displayFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '/' {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(strings.TrimSpace(name), ". ")
	if name == "" {
		return "Вложение"
	}
	if len(name) > 200 {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = strings.ToValidUTF8(name[:180], "") + ext
	}
	return name
}
