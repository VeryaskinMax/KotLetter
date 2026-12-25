package mailcore

import (
	"bytes"
	"strings"
	"testing"
)

// Use large message bodies so the benchmark detects accidental reads of MIME content
// when only local flags, UIDs or folder counters are needed.
func BenchmarkLocalMailbox(b *testing.B) {
	r := request{Root: b.TempDir(), Attachments: b.TempDir(), Profile: "benchmark", Folder: systemFolders[0], Size: 100}
	s, err := openStore(r)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	f := folder{"INBOX", systemFolders[0], "/", true, true}
	if err = s.catalog([]folder{f}, true); err != nil {
		b.Fatal(err)
	}
	_, err = s.Exec("UPDATE folders SET valid=1,baseline=10000")
	if err != nil {
		b.Fatal(err)
	}
	_, err = s.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000)
 INSERT INTO messages(remote,valid,uid,thread,stamp,sender,subject,seen,content)
 SELECT 'INBOX',1,i,CAST(i AS TEXT),i,'sender sender@example.test','subject',i%50!=0,
 json_object('Version',2,'Sender','sender','Address','sender@example.test','Body','Text '||i,'HTML',?) FROM n`, strings.Repeat("x", 8192))
	if err != nil {
		b.Fatal(err)
	}
	snap := snapshot{valid: 1, unread: map[uint32]bool{}}
	for i := uint32(1); i <= 10000; i++ {
		snap.ids = append(snap.ids, i)
		if i%50 == 0 {
			snap.unread[i] = true
		}
	}
	b.Run("Reconcile", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.prepare(f, snap); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ReconcileCached", func(b *testing.B) {
		cached := snap
		cached.next = 10001
		cached.reused = true
		hint := cached.checkpoint()
		for b.Loop() {
			cached.ids = s.cachedIDs(f.Remote, hint)
			if len(cached.ids) != len(snap.ids) {
				b.Fatal("failed to verify cached UID list")
			}
			if _, err := s.prepare(f, cached); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Unread", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.unreadCounts(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Page", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.page(r); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, spec := range []struct {
		name, query string
		group       bool
	}{
		{"Grouped", "", true},
		{"SearchBody", "text", false},
		{"SearchSubject", "subject", true},
		{"SearchMiss", "missing", false},
	} {
		b.Run(spec.name, func(b *testing.B) {
			q := r
			q.Group, q.Query = spec.group, spec.query
			for b.Loop() {
				if _, err := s.page(q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("ApplyRules", func(b *testing.B) {
		q := r
		q.Rules = []rule{{Field: "domain", Op: "equals", Value: "example.test", Target: "Filed", Enabled: true}}
		for b.Loop() {
			if err := s.applyRules(q); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ForwardList", func(b *testing.B) {
		q := r
		q.Action = "forwardLetters"
		for i := 1; i <= 100; i++ {
			q.IDs = append(q.IDs, int64(i))
		}
		for b.Loop() {
			list, err := run(q, nil)
			if err != nil || len(list.([]letter)) != len(q.IDs) {
				b.Fatal(err)
			}
		}
	})
	b.Run("BatchSeen", func(b *testing.B) {
		q := r
		q.Action = "batchSeen"
		for i := 1; i <= 1000; i++ {
			q.IDs = append(q.IDs, int64(i))
		}
		for b.Loop() {
			if err := s.mutateSelection(q); err != nil {
				b.Fatal(err)
			}
			q.Seen = !q.Seen
		}
	})
}

func BenchmarkSentCopy(b *testing.B) {
	dir := testRoot(b, b.TempDir())
	wire := []byte("From: a@example.test\r\nTo: b@example.test\r\nSubject: test\r\n" +
		"Content-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=data.bin\r\n\r\n" +
		strings.Repeat("x", 4<<20))
	for b.Loop() {
		m, err := parse(bytes.NewReader(wire), 0, dir)
		if err != nil || len(m.Files) != 1 {
			b.Fatal(err, len(m.Files))
		}
	}
}
