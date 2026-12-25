package mailcore

// Android can display several remote draft folders together. Unlike APPEND,
// retiring an existing draft does not need a unique upload destination. Only
// replay explicitly retired links in their original, still mapped mailbox.
func (s *store) syncDraftRetirements(keys []string, c draftMailbox) error {
	links, err := s.draftLinks()
	if err != nil {
		return err
	}
	groups := map[string][]draftLink{}
	for _, key := range keys {
		d := links[key]
		if !d.retire || d.valid == 0 || d.box == "" {
			return draftChanged
		}
		delete(links, key)
		groups[d.box] = append(groups[d.box], d)
	}
	for box, group := range groups {
		var mapped bool
		err := s.QueryRow(`SELECT EXISTS(SELECT 1 FROM folders WHERE remote=? AND lower(remote)!='inbox'
		    AND local=? AND present AND selectable AND selected AND valid=?)`, box, systemFolders[2], group[0].valid).Scan(&mapped)
		if err != nil {
			return err
		}
		if !mapped {
			return draftMapping
		}
		valid, present, err := c.draftInventory(box)
		if err != nil {
			return err
		}
		for _, d := range group {
			if d.valid != valid || d.valid != group[0].valid {
				return draftChanged
			}
			if err := s.syncOneDraft(c, d, draft{}, "", present); err != nil {
				return err
			}
		}
	}
	return nil
}
