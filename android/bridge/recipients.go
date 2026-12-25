package bridge

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

type contact struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	key     string
}

// RecipientDirectory is an immutable snapshot for just one open draft. Only
// the five matching rows cross the mobile bridge, not the full address book.
type RecipientDirectory struct {
	entries []contact
}

// The same core action as on Mac selects senders and outgoing To/Cc, skips
// drafts, spam and trash and orders contacts by prior use and recency.
func (m *Mailbox) NewRecipientDirectory(own string) (*RecipientDirectory, error) {
	if !accountID.MatchString(filepath.Base(m.root)) || !bareAddress(own) {
		return nil, errors.New("invalid")
	}
	raw, err := execute(m.root, map[string]any{"action": "correspondents", "target": own})
	if err != nil {
		return nil, err
	}
	var directory RecipientDirectory
	if json.Unmarshal(raw, &directory.entries) != nil {
		return nil, errors.New("storage")
	}
	for i := range directory.entries {
		c := &directory.entries[i]
		c.key = strings.ToLower(c.Address)
		// Names come from untrusted mail headers. Do not allow hidden
		// direction overrides to change the presentation of an address.
		c.Name = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
				return -1
			}
			return r
		}, c.Name)
	}
	return &directory, nil
}

// As on Mac, an address must be complete to be proposed. This filter does
// not alter the validation or handling of manually entered recipients.
var contactDomain = regexp.MustCompile(`^[^@]+@(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

func (d *RecipientDirectory) Matches(query string, excluded []byte) ([]byte, error) {
	var omit []string
	if err := json.Unmarshal(excluded, &omit); err != nil {
		return nil, errors.New("invalid")
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []byte("[]"), nil
	}
	used := make(map[string]bool, len(omit))
	for _, address := range omit {
		used[strings.ToLower(strings.TrimSpace(address))] = true
	}
	// Exact address, prefix, then substring; preserve the core's order
	// within each bucket. Names are shown but never used as search terms.
	const limit = 5
	var buckets [3][]contact
	for _, c := range d.entries {
		if used[c.key] || !strings.Contains(c.key, q) {
			continue
		}
		rank := 2
		if c.key == q {
			rank = 0
		} else if strings.HasPrefix(c.key, q) {
			rank = 1
		}
		if len(buckets[rank]) < limit && contactDomain.MatchString(c.key) &&
			!strings.ContainsFunc(c.Address, func(r rune) bool {
				return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
			}) {
			buckets[rank] = append(buckets[rank], c)
		}
	}
	out := make([]contact, 0, limit)
	for _, bucket := range buckets {
		out = append(out, bucket[:min(len(bucket), limit-len(out))]...)
	}
	return json.Marshal(out)
}
