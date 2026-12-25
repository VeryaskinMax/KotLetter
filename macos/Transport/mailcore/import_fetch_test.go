package mailcore

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestBatchLimits(t *testing.T) {
	var ids []uint32
	sizes := map[uint32]uint32{}
	for i := uint32(1); i <= 40; i++ {
		ids = append(ids, i)
		sizes[i] = 32
	}
	if batchLength(ids, sizes) != importBatchLimit {
		t.Fatal("message limit")
	}
	sizes[1] = importBatchBytes - 32
	if batchLength(ids, sizes) != 2 {
		t.Fatal("byte limit")
	}
	sizes[1] = importBatchBytes + 1
	if batchLength(ids, sizes) != 0 {
		t.Fatal("large message batched")
	}
	delete(sizes, 1)
	if batchLength(ids, sizes) != 0 {
		t.Fatal("unknown size batched")
	}
}

type partialImport struct {
	*interruptedFetch
	mode    string
	batches int
}

func (c *partialImport) messageSizes(ids []uint32) (map[uint32]uint32, error) {
	if c.mode == "no-sizes" {
		return nil, errors.New("unsupported")
	}
	sizes := map[uint32]uint32{}
	for _, id := range ids {
		sizes[id] = uint32(len(c.boxes[c.selected].data[id]))
	}
	return sizes, nil
}
func (c *partialImport) fetchBodies(ids []uint32) (map[uint32]fetchedMessage, error) {
	c.batches++
	replies := map[uint32]fetchedMessage{}
	for _, id := range ids {
		if id != 3 {
			replies[id] = fetchedMessage{strings.NewReader(c.boxes[c.selected].data[id]), int64(id)}
		}
	}
	switch c.mode {
	case "drop-once":
		c.mode = "missing"
		c.selected = ""
		return replies, io.ErrUnexpectedEOF
	case "refused":
		return replies, errors.New("server refuses grouped FETCH")
	case "interrupted", "replaced":
		if c.mode == "replaced" {
			c.boxes[c.selected].valid++
		}
		c.selected = ""
		return replies, io.ErrUnexpectedEOF
	}
	return replies, nil
}

func TestImportBatchRecovery(t *testing.T) {
	for _, mode := range []string{"missing", "no-sizes", "refused", "interrupted", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			r, s, f := setup(t)
			r.Size = 5
			c := &partialImport{interruptedFetch: &interruptedFetch{fixture: f}, mode: mode}
			var last progress
			err := s.synchronize(r, c, func(p progress) { last = p })
			if mode == "replaced" {
				if err == nil || count(t, s, "SELECT count(*) FROM messages") != 1 || count(t, s, "SELECT count(*) FROM initial_import") != 1 {
					t.Fatal("stale batch committed", err)
				}
				c.mode = "missing"
				err = s.synchronize(r, c, func(p progress) { last = p })
				if count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND valid=1") != 0 {
					t.Fatal("old generation survived")
				}
			}
			if err != nil || last.Loaded != 6 || last.Total != 6 || count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND json_extract(content,'$.Body')='Body '||uid") != 5 {
				t.Fatal("wrong message, missing or duplicate after fallback", last, err)
			}
			if mode == "missing" && (!slices.Equal(f.fetches, []string{"INBOX:5", "INBOX:3", "Filed:1"}) || c.batches != 1) {
				t.Fatal("should only retry omitted UID", f.fetches)
			}
			if mode == "interrupted" && c.resumes != 1 {
				t.Fatal("expected one verified reconnect", c.resumes)
			}
			if mode == "no-sizes" && c.batches != 0 {
				t.Fatal("unbounded fetch")
			}
			f.fetches = nil
			if err = s.synchronize(r, c, func(progress) {}); err != nil || len(f.fetches) != 0 {
				t.Fatal("redownloaded existing messages", err)
			}
		})
	}
}

func TestResumeBatchesAfterVerifiedReconnect(t *testing.T) {
	r, s, f := setup(t)
	for id := uint32(6); id <= 40; id++ {
		f.boxes["INBOX"].data[id] = raw(int(id))
	}
	r.Size = 40
	r.Action = "sync"
	r.Endpoint = endpoint{"imap.gmail.com", "TLS", 993}
	c := &partialImport{interruptedFetch: &interruptedFetch{fixture: f}, mode: "drop-once"}
	if err := s.synchronize(r, c, func(progress) {}); err != nil {
		t.Fatal(err)
	}
	if c.resumes != 1 || c.batches < 3 || count(t, s, "SELECT count(*) FROM messages WHERE remote='INBOX' AND json_extract(content,'$.Body')='Body '||uid") != 40 {
		t.Fatalf("resumes=%d batch attempts=%d", c.resumes, c.batches)
	}
}
