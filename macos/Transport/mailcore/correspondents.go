package mailcore

import (
	"encoding/json"
	"net/mail"
	"sort"
	"strings"
)

// Build a draft-local address book. The sender column already contains the
// display name and address. Only outgoing mail needs JSON header extraction.
func (s *store) correspondents(own string) ([]mailingRecipient, error) {
	rows, err := s.Query(`
 SELECT m.sender, m.stamp,
    CASE WHEN f.local=?1 OR substr(m.sender,-(length(?2)+1))=' '||?2 COLLATE NOCASE
         THEN json_extract(m.content,'$.To','$.CC') END
 FROM messages m JOIN folders f ON m.remote=f.remote
 WHERE coalesce(m.local_override,f.local) NOT IN (?3,?4,?5)`,
		systemFolders[1], own, systemFolders[2], systemFolders[3], systemFolders[4])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type contact struct {
		mailingRecipient
		sent, received int
		latest, named  int64
	}
	contacts := map[string]*contact{}
	add := func(name, address string, stamp int64, outgoing bool) {
		address = strings.TrimSpace(address)
		if !strings.Contains(address, "@") || strings.EqualFold(address, own) || strings.ContainsAny(address, " \t\r\n<>,;\"") {
			return
		}
		key := strings.ToLower(address)
		c := contacts[key]
		if c == nil {
			parsed, e := mail.ParseAddress(address)
			if e != nil || parsed.Address != address {
				return
			}
			c = &contact{mailingRecipient: mailingRecipient{Address: address}}
			contacts[key] = c
		}
		if outgoing {
			c.sent++
		} else {
			c.received++
		}
		if stamp > c.latest {
			c.latest = stamp
		}
		name = strings.TrimSpace(name)
		if name != "" && !strings.ContainsAny(name, "@<>\r\n") && stamp >= c.named {
			c.Name = name
			c.named = stamp
		}
	}
	for rows.Next() {
		var sender string
		var stamp int64
		var raw []byte
		if err := rows.Scan(&sender, &stamp, &raw); err != nil {
			return nil, err
		}
		if raw == nil {
			if i := strings.LastIndexByte(sender, ' '); i >= 0 {
				add(sender[:i], sender[i+1:], stamp, false)
			}
			continue
		}
		var headers [2]string
		if err := json.Unmarshal(raw, &headers); err != nil {
			continue
		}
		for _, header := range headers {
			list, _ := mail.ParseAddressList(header)
			for _, a := range list {
				add(a.Name, a.Address, stamp, true)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sorted := make([]*contact, 0, len(contacts))
	for _, c := range contacts {
		sorted = append(sorted, c)
	}
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.sent != b.sent {
			return a.sent > b.sent
		}
		if a.latest != b.latest {
			return a.latest > b.latest
		}
		if a.received != b.received {
			return a.received > b.received
		}
		return a.Address < b.Address
	})
	list := make([]mailingRecipient, len(sorted))
	for i, c := range sorted {
		list[i] = c.mailingRecipient
	}
	return list, nil
}
