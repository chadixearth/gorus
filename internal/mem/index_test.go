package mem

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTokensFastPathMatchesUnicodePath(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	alphabet := "abcXYZ_09 .-/HTTPServer camelCase snake_case __x A1 ing ies ed s"
	for i := 0; i < 20000; i++ {
		b := make([]byte, r.IntN(40))
		for j := range b {
			b[j] = alphabet[r.IntN(len(alphabet))]
		}
		s := string(b)
		if a, u := tokensASCII(s), tokensUnicode(s); !slices.Equal(a, u) {
			t.Fatalf("%q: ascii %v != unicode %v", s, a, u)
		}
	}
}

func synthCorpus(n int) []Memory {
	r := rand.New(rand.NewPCG(3, 4))
	words := strings.Fields(`auth token session cookie jwt oauth refresh rotate expiry login password hash
		database postgres redis cache index query migration schema transaction deadlock retry backoff timeout
		queue worker cron webhook stripe payment invoice tenant upload storage bucket image deploy docker
		kubernetes rollback config secret logging tracing latency memory react router form validation test`)
	out := make([]Memory, n)
	for i := range out {
		w := make([]string, 8+r.IntN(12))
		for j := range w {
			w[j] = words[r.IntN(len(words))]
		}
		w = append(w, fmt.Sprintf("Service%d", i%300), fmt.Sprintf("case%d", i))
		out[i] = Memory{Text: strings.Join(w, " "), Tags: []string{words[r.IntN(len(words))]}}
	}
	return out
}

func topIDs(t *testing.T, s *Store, q string) []string {
	t.Helper()
	hits, err := s.Search(Query{Text: q, K: 5})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, h := range hits {
		ids = append(ids, h.M.ID)
	}
	return ids
}

func TestSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	if _, _, err := s.AddBatch(synthCorpus(1500)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, NewHash(256)); err != nil { // replays, writes index.snap
		t.Fatal(err)
	}
	snap, err := Open(dir, NewHash(256))
	if err != nil || snap.Snapshot != "snapshot" {
		t.Fatalf("second open loaded from %q, err %v", snap.Snapshot, err)
	}
	noSnap := DefaultOptions()
	noSnap.NoSnapshot = true
	logged, _ := OpenWith(dir, NewHash(256), noSnap)
	queries := []string{"postgres deadlock retry", "jwt refresh rotate Service17", "case42", "stripe webhook invoice", "kubernetes rollback"}
	for _, q := range queries {
		if a, b := topIDs(t, snap, q), topIDs(t, logged, q); !slices.Equal(a, b) {
			t.Errorf("%q: snapshot %v != log %v", q, a, b)
		}
	}
	// writes after the snapshot are replayed from the log tail
	id := mustAdd(t, logged, Memory{Text: "zebra migration happened after the snapshot"})
	again, _ := Open(dir, NewHash(256))
	if again.Snapshot != "snapshot" {
		t.Errorf("tail write invalidated the snapshot (%s)", again.Snapshot)
	}
	if ids := topIDs(t, again, "zebra migration"); len(ids) == 0 || ids[0] != id {
		t.Errorf("tail record missing after snapshot load: %v", ids)
	}
	// deletes after the snapshot too
	if _, err := again.Delete(id); err != nil {
		t.Fatal(err)
	}
	if got, _ := Open(dir, NewHash(256)); func() bool { _, err := got.Get(id); return err == nil }() {
		t.Errorf("deleted memory came back via snapshot")
	}
	// another embedder or tag weight must not trust this snapshot
	if other, _ := Open(dir, NewHash(512)); other.Snapshot != "log" {
		t.Errorf("snapshot reused across embedders")
	}
	// a corrupt snapshot falls back to the log
	p := filepath.Join(dir, snapName)
	raw, _ := os.ReadFile(p)
	os.WriteFile(p, raw[:len(raw)/2], 0o600)
	broken, err := Open(dir, NewHash(256))
	if err != nil || broken.Snapshot != "log" {
		t.Fatalf("corrupt snapshot: loaded from %q, err %v", broken.Snapshot, err)
	}
	if st, _ := broken.Stats(); st.Memories != 1500 {
		t.Errorf("after corrupt snapshot: %d memories, want 1500", st.Memories)
	}
	// a log rewritten by compaction makes the old snapshot stale, and compaction writes a new one
	os.WriteFile(p, raw, 0o600)
	if _, _, err := broken.Compact(); err != nil {
		t.Fatal(err)
	}
	fresh, _ := Open(dir, NewHash(256))
	if fresh.Snapshot != "snapshot" {
		t.Errorf("compaction did not leave a usable snapshot")
	}
	for _, q := range queries {
		if a, b := topIDs(t, fresh, q), topIDs(t, logged, q); !slices.Equal(a, b) {
			t.Errorf("after compact %q: %v != %v", q, a, b)
		}
	}
}

func TestTwoStageMatchesExact(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(512))
	corpus := synthCorpus(6000)
	s.AddBatch(corpus)
	exactOpt := DefaultOptions()
	exactOpt.ExactVectors = true
	exact, _ := OpenWith(dir, NewHash(512), exactOpt)
	r := rand.New(rand.NewPCG(5, 6))
	overlap, n := 0.0, 200
	for i := 0; i < n; i++ {
		w := strings.Fields(corpus[r.IntN(len(corpus))].Text)
		q := strings.Join(w[:4], " ")
		qv, _ := s.queryVector(q)
		a := s.vectorTop(qv, 10, 0.1, func(*doc) bool { return true })
		b := exact.vectorTop(qv, 10, 0.1, func(*doc) bool { return true })
		same := 0
		for _, x := range a {
			for _, y := range b {
				if s.docs[x.slot].m.ID == exact.docs[y.slot].m.ID {
					same++
				}
			}
		}
		overlap += float64(same) / float64(max(1, len(b)))
	}
	if avg := overlap / float64(n); avg < 0.98 {
		t.Errorf("two-stage top-10 overlap with exact = %.3f, want >= 0.98", avg)
	} else {
		t.Logf("two-stage top-10 overlap with exact: %.3f", avg)
	}
}

func TestStemPluralsMeetSingulars(t *testing.T) {
	for _, p := range [][2]string{{"embeddings", "embedding"}, {"locks", "locking"}, {"queries", "query"}, {"caches", "cache"}} {
		if a, b := stem(p[0]), stem(p[1]); a != b {
			t.Errorf("stem(%q)=%q, stem(%q)=%q", p[0], a, p[1], b)
		}
	}
}

func TestYAMLScalar(t *testing.T) {
	for in, want := range map[string]string{`"a \"b\" c"`: `a "b" c`, `'it''s'`: `it's`, `plain: text`: `plain: text`} {
		if got := yamlScalar(in); got != want {
			t.Errorf("yamlScalar(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestFocusKeepsMatchingSentence(t *testing.T) {
	text := strings.Repeat("Unrelated preamble about the team offsite and lunch options. ", 10) +
		"The ledger writer uses SERIALIZABLE isolation to stop double spends. " +
		strings.Repeat("More unrelated text about office plants. ", 10)
	got := RenderQuery([]Hit{{M: &Memory{ID: "x", Text: text}}}, "ledger isolation", 0, 200)
	if !strings.Contains(got, "SERIALIZABLE isolation") {
		t.Errorf("focus dropped the matching sentence:\n%s", got)
	}
	if len(got) > 320 {
		t.Errorf("focus output too long: %d chars", len(got))
	}
}

// Agents store memories as one dense line of clauses joined by semicolons, so
// focus must keep the matching clause, not only the start of the line.
func TestFocusKeepsMatchingClause(t *testing.T) {
	text := strings.Repeat("release notes and install steps were updated for every client; ", 8) +
		"Go Report Card is shut down, so there is no badge to add."
	got := RenderQuery([]Hit{{M: &Memory{ID: "x", Text: text}}}, "Go Report Card badge", 0, 200)
	if !strings.Contains(got, "Go Report Card is shut down") {
		t.Errorf("focus dropped the matching clause:\n%s", got)
	}
	if len(got) > 320 {
		t.Errorf("focus output too long: %d chars", len(got))
	}
}

// The snapshot carries the memory texts, so damage inside it must send the
// load back to the log instead of serving a changed memory.
func TestDamagedSnapshotIsNotTrusted(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	if _, _, err := s.AddBatch(synthCorpus(snapMinDocs + 200)); err != nil {
		t.Fatal(err)
	}
	if again, _ := Open(dir, NewHash(256)); again.Snapshot != "log" { // replays and writes index.snap
		t.Fatalf("first reopen loaded from %q", again.Snapshot)
	}
	p := filepath.Join(dir, snapName)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(raw, []byte("case42"))
	if i < 0 {
		t.Fatal("test setup: marker text not found in the snapshot")
	}
	raw[i] ^= 0x20 // one flipped bit: "case42" becomes "Case42", same length, still parses
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Open(dir, NewHash(256))
	if err != nil || got.Snapshot != "log" {
		t.Fatalf("damaged snapshot: loaded from %q, err %v", got.Snapshot, err)
	}
	all, _ := got.All()
	for _, m := range all {
		if strings.Contains(m.Text, "Case42") {
			t.Errorf("damaged text was served: %q", m.Text)
		}
	}
	if len(all) != snapMinDocs+200 {
		t.Errorf("%d memories after the fallback, want %d", len(all), snapMinDocs+200)
	}
}
