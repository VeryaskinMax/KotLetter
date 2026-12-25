package mailcore

import (
	"io"

	"github.com/emersion/go-imap"
)

// Use bounded look-ahead for history only. Unknown or oversized messages
// always use the original single-UID path.
const (
	importSizeWindow = 128
	importBatchLimit = 12
	importBatchBytes = 4 << 20
)

type fetchedMessage struct {
	body  io.Reader
	stamp int64
}

type batchSource interface {
	messageSizes([]uint32) (map[uint32]uint32, error)
	fetchBodies([]uint32) (map[uint32]fetchedMessage, error)
}

func (c *mailbox) messageSizes(ids []uint32) (map[uint32]uint32, error) {
	set := new(imap.SeqSet)
	set.AddNum(ids...)
	ch := make(chan *imap.Message, 16)
	done := make(chan error, 1)
	go func() { done <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchRFC822Size}, ch) }()
	sizes := make(map[uint32]uint32, len(ids))
	for msg := range ch {
		if msg.Size > 0 && set.Contains(msg.Uid) {
			sizes[msg.Uid] = msg.Size
		}
	}
	return sizes, <-done
}

func batchLength(ids []uint32, sizes map[uint32]uint32) int {
	remaining := uint32(importBatchBytes)
	n := 0
	for _, id := range ids[:min(len(ids), importBatchLimit)] {
		bytes := sizes[id]
		if bytes == 0 || bytes > remaining {
			break
		}
		remaining -= bytes
		n++
	}
	return n
}

// The server can return messages in any order. Keep one small group in
// memory and commit in the same newest-first order as the page planner.
type importFetch struct {
	source           batchSource
	sizes            map[uint32]uint32
	bodies           map[uint32]fetchedMessage
	sizeEnd, bodyEnd int
}

func (b *importFetch) next(ids []uint32, i int) (fetchedMessage, error) {
	if b.source == nil {
		return fetchedMessage{}, nil
	}
	if i >= b.sizeEnd {
		if len(ids)-i < 3 {
			return fetchedMessage{}, nil
		}
		b.sizeEnd = min(len(ids), i+importSizeWindow)
		sizes, err := b.source.messageSizes(ids[i:b.sizeEnd])
		if err != nil {
			b.source = nil
			return fetchedMessage{}, err
		}
		b.sizes = sizes
	}
	if i >= b.bodyEnd {
		n := batchLength(ids[i:b.sizeEnd], b.sizes)
		if n < 2 {
			return fetchedMessage{}, nil
		}
		b.bodyEnd = i + n
		group, err := b.source.fetchBodies(ids[i:b.bodyEnd])
		if err != nil {
			b.source = nil
			return fetchedMessage{}, err
		}
		b.bodies = group
	}
	message := b.bodies[ids[i]]
	delete(b.bodies, ids[i])
	return message, nil
}
