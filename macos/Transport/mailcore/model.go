package mailcore

import (
	"context"
	"errors"
	"strings"
)

type endpoint struct {
	Host, Security string
	Port           int
}
type credential struct {
	Login, Password string
	Bearer          bool
}
type rule struct {
	Name, Field, Op, Value, Target string
	Enabled                        bool
}
type request struct {
	Cleanup    CleanupPolicy
	WatchFlags bool
	// Per-execution state. Never decoded from the caller's JSON.
	wake                                                                         chan struct{}
	ctx                                                                          context.Context
	AttachmentRoot                                                               *attachmentIdentity
	AllFolders                                                                   bool
	RetrySkipped                                                                 bool
	BackgroundPoll                                                               bool
	MeasureSync                                                                  bool
	timings                                                                      *syncTimings
	loginAttempt                                                                 int
	DraftOwner                                                                   string
	DraftTimes                                                                   []int64
	hiddenDrafts                                                                 string
	mirrored                                                                     []string
	Recipients                                                                   []mailingRecipient
	Move                                                                         *ruleMoveBatch
	DraftKey, DraftDigest                                                        string
	Inbox                                                                        *inboxCursor
	InboxOnly                                                                    bool
	UnreadOnly                                                                   bool
	Before                                                                       *relatedCursor
	Checkpoints                                                                  map[string]checkpoint
	CompactThread                                                                bool
	Mirror                                                                       bool
	KeepFolders, DiscardFolders                                                  []string
	Paths, LocalOnly                                                             []string
	ImportantOnly, Flagged, Initial                                              bool
	Trash                                                                        []trashItem
	Labels                                                                       []string
	Addresses                                                                    []string
	Action, Root, Attachments, Profile, Remote, Folder, Query, Tag, Name, Target string
	Endpoint                                                                     endpoint
	Secret                                                                       credential
	Rules                                                                        []rule
	Blocked                                                                      []string
	Folders                                                                      []folder
	PageCount, LocalDraftCount, Window, Page, Size                               int
	IDs                                                                          []int64
	Seen                                                                         bool
	ID                                                                           int64
	Group                                                                        bool
	Draft                                                                        draft
}
type folder struct {
	Remote, Local, Delimiter string
	Selectable, Selected     bool
}
type file struct{ Name, Key, CID, Location, Media string }
type letter struct {
	NeedsDownload                                     bool   `json:",omitempty"`
	LocalFolder                                       string `json:",omitempty"`
	BodyDeferred                                      bool   `json:",omitempty"`
	Flagged, FromSent                                 bool
	ParentID                                          string
	Recipients, Copies                                []string
	Members, ThreadMembers                            []int64
	HasFiles                                          bool
	ExternalImages                                    bool
	ID                                                int64
	Version                                           int
	ContentBase                                       string `json:"-"`
	HTML, Warning                                     string
	Sender, Address, Subject, To, CC, Body, MessageID string
	Refs                                              []string
	Files                                             []file
	Date                                              int64
	Seen                                              bool
	Count                                             int
	Tags                                              []string
}
type draft struct {
	Mailing                                   *mailingOptions
	Filenames                                 map[string]string
	From, To, CC, Subject, Body, HTML, Parent string
	Refs, Paths                               []string
}

var systemFolders = []string{"Входящие", "Отправленные", "Черновики", "Спам", "Корзина"}

type notice string

func (e notice) Error() string { return string(e) }
func safe(err error) string {
	var op operationError
	if errors.As(err, &op) {
		return op.Error()
	}
	var n notice
	if errors.As(err, &n) {
		return string(n)
	}
	return "Операция не завершена. Проверьте подключение и доступ к каталогу почты."
}
func suggest(name, delim string, attrs []string) string {
	if strings.EqualFold(name, "INBOX") {
		return systemFolders[0]
	}
	types := map[string]int{"\\sent": 1, "\\drafts": 2, "\\junk": 3, "\\trash": 4}
	for _, a := range attrs {
		if i, ok := types[strings.ToLower(a)]; ok {
			return systemFolders[i]
		}
	}
	path := name
	if delim != "" {
		path = strings.ReplaceAll(name, delim, "/")
	}
	parts := strings.Split(path, "/")
	if strings.EqualFold(parts[0], "INBOX") {
		parts[0] = systemFolders[0]
	}
	conventional := map[string]int{"sent": 1, "sent items": 1, "sent mail": 1, "drafts": 2, "junk": 3, "spam": 3, "trash": 4, "deleted items": 4}
	if i, ok := conventional[strings.ToLower(parts[len(parts)-1])]; ok {
		return systemFolders[i]
	}
	return strings.Join(parts, "/")
}
func route(r request, m letter) string {
	for _, b := range r.Blocked {
		if strings.EqualFold(strings.TrimSpace(b), m.Address) {
			return systemFolders[3]
		}
	}
	for _, rule := range r.Rules {
		value := m.Address
		want := strings.ToLower(strings.TrimSpace(rule.Value))
		switch rule.Field {
		case "subject":
			value = m.Subject
		case "domain":
			_, value, _ = strings.Cut(value, "@")
			want = strings.TrimPrefix(want, "@")
		}
		value = strings.ToLower(value)
		if rule.Enabled && want != "" && ((rule.Op == "equals" && value == want) || (rule.Op == "contains" && strings.Contains(value, want))) {
			return rule.Target
		}
	}
	return ""
}
