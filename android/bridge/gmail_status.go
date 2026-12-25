package bridge

import (
	"github.com/emersion/go-imap/client"
	"kotletter/transport/mailcore"
)

type gmailFolder = mailcore.GmailFolder

var errGmailStatus = mailcore.ErrGmailStatus

func gmailStatus(c *client.Client) (map[string]gmailFolder, error) {
	// The Android probe always closes its dedicated session. Preserve
	// a single unavailable result for both invalid and interrupted replies.
	folders, err := mailcore.GmailStatus(c)
	if err != nil {
		return nil, errGmailStatus
	}
	return folders, nil
}
