package mem

import (
	"strings"
	"testing"
)

// A memory a newer one supersedes is kept, marked, and skipped by search
// unless history is asked for; the marks survive a reload from the log and
// from a snapshot.
func TestSupersedeKeepsHistory(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	old := mustAdd(t, s, Memory{Text: "Production runs on AWS ECS in us-east-1", Kind: "fact", NS: "app"})
	res, err := s.Add(Memory{Text: "Production moved from AWS to GCP Cloud Run in March", Kind: "fact", NS: "app",
		Replaces: []string{old[:6]}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Superseded) != 1 || res.Superseded[0] != old {
		t.Fatalf("superseded %v, want [%s]", res.Superseded, old)
	}
	check := func(s *Store, how string) {
		t.Helper()
		hits, _ := s.Search(Query{Text: "production AWS", NS: "app", Expand: 2})
		for _, h := range hits {
			if h.M.ID == old {
				t.Errorf("%s: search returned the outdated memory", how)
			}
		}
		hits, _ = s.Search(Query{Text: "production AWS ECS", NS: "app", History: true})
		if len(hits) == 0 || hits[0].M.ID != old || !strings.Contains(Render(hits, 800, 300), "outdated, replaced by "+res.ID) {
			t.Errorf("%s: history search: %+v", how, hits)
		}
		m, err := s.Get(old)
		if err != nil || m.By != res.ID || m.Until == 0 {
			t.Errorf("%s: old memory %+v (%v)", how, m, err)
		}
		cur, _ := s.Get(res.ID)
		if len(cur.Replaces) != 1 || cur.Replaces[0] != old {
			t.Errorf("%s: new memory replaces %v", how, cur.Replaces)
		}
		if list, _ := s.List("app", "", 10); len(list) != 1 {
			t.Errorf("%s: list has %d memories, want only the current one", how, len(list))
		}
		if st, _ := s.Stats(); st.Memories != 2 || st.Outdated != 1 {
			t.Errorf("%s: stats %d memories, %d outdated", how, st.Memories, st.Outdated)
		}
	}
	check(s, "live")
	r, _ := OpenWith(dir, NewHash(256), Options{TagWeight: 2, LexWeight: 0.5, NoSnapshot: true})
	check(r, "from the log")
	if err := s.saveSnapshot(); err != nil {
		t.Fatal(err)
	}
	r2, _ := Open(dir, NewHash(256))
	if r2.Snapshot != "snapshot" {
		t.Fatalf("loaded from %q, want the snapshot", r2.Snapshot)
	}
	check(r2, "from the snapshot")
}

// Restating an outdated fact must not merge into the outdated memory, and a
// memory cannot be merged into one it replaces.
func TestDedupSkipsHistory(t *testing.T) {
	s, _ := Open(t.TempDir(), NewHash(256))
	old := mustAdd(t, s, Memory{Text: "The API is served by the Flask app in api/server.py"})
	res, err := s.Add(Memory{Text: "The API is served by the Flask app in api/server.py", Replaces: []string{old}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deduped || res.ID == old {
		t.Fatalf("merged into the memory it replaces: %+v", res)
	}
	again, _ := s.Add(Memory{Text: "The API is served by the Flask app in api/server.py"}, true)
	if again.ID == old {
		t.Fatal("restating merged into the outdated memory")
	}
}

// An update by id can supersede without restating the text, and a memory
// cannot supersede itself.
func TestUpdateSupersedes(t *testing.T) {
	s, _ := Open(t.TempDir(), NewHash(256))
	a := mustAdd(t, s, Memory{Text: "Cache TTL is 60 seconds", Tags: []string{"cache"}})
	b := mustAdd(t, s, Memory{Text: "Cache TTL raised to 300 seconds after the load test"})
	res, err := s.Add(Memory{ID: b, Replaces: []string{a}}, true)
	if err != nil || !res.Updated || len(res.Superseded) != 1 {
		t.Fatalf("update: %+v %v", res, err)
	}
	if m, _ := s.Get(b); m.Text != "Cache TTL raised to 300 seconds after the load test" {
		t.Errorf("text changed: %q", m.Text)
	}
	if _, err := s.Add(Memory{ID: b, Replaces: []string{b}}, true); err == nil {
		t.Error("a memory superseded itself")
	}
	if _, err := s.Add(Memory{ID: b}, true); err == nil {
		t.Error("an update with no text and nothing to supersede was accepted")
	}
}
