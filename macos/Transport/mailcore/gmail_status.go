package mailcore

import (
	"errors"
	"strconv"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
)

// GmailFolder describes one entry in an authenticated Gmail LIST-STATUS response.
type GmailFolder struct {
	Delimiter                  string
	Selectable                 bool
	Valid, Next, Count, Unseen uint32
	ModSeq                     uint64
}

var ErrGmailStatus = errors.New("gmail_status")

// GmailStatus is also used by the Android whole-profile check.
func GmailStatus(c *client.Client) (map[string]GmailFolder, error) {
	return readGmailStatus(c, nil)
}

// LIST-STATUS may omit STATUS for a mailbox. Keep the complete catalog but
// leave ModSeq zero unless every counter for that mailbox is available.
func readGmailStatus(c *client.Client, add func(folder)) (map[string]GmailFolder, error) {
	for _, capability := range []string{"LIST-STATUS", "CONDSTORE"} {
		if ok, err := c.Support(capability); err != nil {
			return nil, err
		} else if !ok {
			return nil, ErrGmailStatus
		}
	}
	cmd := &imap.Command{Name: "LIST", Arguments: []any{"", "*",
		imap.RawString("RETURN (STATUS " + gmailStatusItems + ")")}}
	return executeGmailStatus(c, cmd, make(map[string]GmailFolder), add)
}

const gmailStatusItems = "(MESSAGES UIDNEXT UIDVALIDITY UNSEEN HIGHESTMODSEQ)"

// An INBOX probe uses the delimiter from the last catalog. Only a full LIST
// may change folder mappings. Both commands must validate the complete reply.
func executeGmailStatus(c *client.Client, cmd *imap.Command, folders map[string]GmailFolder, add func(folder)) (map[string]GmailFolder, error) {
	statuses := make(map[string]GmailFolder)
	parse := func(resp imap.Resp) error {
		kind, fields, _ := imap.ParseNamedResp(resp)
		switch kind {
		case "LIST":
			if cmd.Name != "LIST" {
				return ErrGmailStatus
			}
			var info imap.MailboxInfo
			if info.Parse(fields) != nil || strings.TrimSpace(info.Name) == "" ||
				len(info.Delimiter) > 1 || strings.ContainsAny(info.Name+info.Delimiter, "\x00\r\n") {
				return ErrGmailStatus
			}
			if _, duplicate := folders[info.Name]; duplicate {
				return ErrGmailStatus
			}
			f := GmailFolder{Delimiter: info.Delimiter, Selectable: true}
			for _, attr := range info.Attributes {
				if strings.EqualFold(attr, imap.NoSelectAttr) || strings.EqualFold(attr, "\\NonExistent") {
					f.Selectable = false
				}
			}
			folders[info.Name] = f
			if add != nil {
				add(folder{info.Name, suggest(info.Name, info.Delimiter, info.Attributes), info.Delimiter, f.Selectable, f.Selectable})
			}
		case "STATUS":
			// Use the same modified UTF-7 decoder and INBOX normalization as LIST.
			var status responses.Status
			if len(fields) != 2 || status.Handle(resp) != nil {
				return ErrGmailStatus
			}
			box := status.Mailbox
			items, ok := fields[1].([]any)
			// MailboxStatus.Parse silently overwrites repeated keys and ignores
			// an unmatched final key. Neither is safe for a change detector.
			if _, duplicate := statuses[box.Name]; !ok || duplicate || len(items) != 2*len(box.Items) {
				return ErrGmailStatus
			}
			f, err := gmailCounters(box)
			if err != nil {
				return err
			}
			statuses[box.Name] = f
		default:
			return responses.ErrUnhandled
		}
		return nil
	}
	// A handler error would return before the tagged completion. Drain the
	// entire reply so its tail cannot contaminate a fallback command.
	invalid := false
	result, err := c.Execute(cmd, responses.HandlerFunc(func(resp imap.Resp) error {
		if err := parse(resp); err == responses.ErrUnhandled {
			return err
		} else if err != nil {
			invalid = true
		}
		return nil
	}))
	if err != nil {
		return nil, err // No tagged completion. This connection is not safe for another LIST.
	}
	if invalid || result == nil || result.Type != imap.StatusRespOk || len(folders) == 0 {
		return nil, ErrGmailStatus
	}
	// Match by name, never by response order.
	for name, status := range statuses {
		f, listed := folders[name]
		if !listed {
			return nil, ErrGmailStatus
		}
		status.Delimiter, status.Selectable = f.Delimiter, f.Selectable
		folders[name] = status
	}
	return folders, nil
}

func gmailCounters(box *imap.MailboxStatus) (GmailFolder, error) {
	for _, key := range []imap.StatusItem{imap.StatusMessages, imap.StatusUidNext, imap.StatusUidValidity, imap.StatusUnseen, "HIGHESTMODSEQ"} {
		if _, ok := box.Items[key]; !ok {
			return GmailFolder{}, nil
		}
	}
	// go-imap v1 leaves extension fields as atoms. Its ParseNumber only
	// accepts 32-bit values, too small for Gmail modification IDs.
	raw, _ := box.Items["HIGHESTMODSEQ"].(string)
	seq, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || box.UidValidity == 0 || box.UidNext <= box.Messages || box.Unseen > box.Messages {
		return GmailFolder{}, ErrGmailStatus
	}
	return GmailFolder{Valid: box.UidValidity, Next: box.UidNext, Count: box.Messages, Unseen: box.Unseen, ModSeq: seq}, nil
}
