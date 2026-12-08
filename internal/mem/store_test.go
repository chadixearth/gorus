package mem

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func appendToLog(t *testing.T, dir, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, logName), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// A store that has looked at the log only once must still notice that another
// process compacted it. On Windows os.Stat leaves the file identity to the
// first os.SameFile call, which looks the path up again, so the replaced log
// used to be compared with itself and then read from the old offset.
func TestNoticesLogReplacedAfterOneLook(t *testing.T) {
	dir := t.TempDir()
	a, _ := Open(dir, NewHash(256))
	b, _ := Open(dir, NewHash(256))
	gone := mustAdd(t, b, Memory{Text: "first memory, deleted by the other process in a moment"})
	mustAdd(t, b, Memory{Text: "second memory that stays"})
	if _, err := a.Get(gone); err != nil { // a's one and only look at the file
		t.Fatal(err)
	}
	if _, err := b.Delete(gone); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ { // grow the log so compaction does not shrink it below a's offset
		if _, err := b.Add(Memory{Text: fmt.Sprintf("filler memory number %d written after the delete", i)}, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := b.Compact(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Get(gone); err == nil {
		t.Error("deleted memory is still visible: the replaced log was read from the old offset")
	}
	sa, _ := a.Stats()
	fresh, _ := Open(dir, NewHash(256))
	sf, _ := fresh.Stats()
	if sa.Memories != sf.Memories || sa.BadLines != sf.BadLines {
		t.Errorf("long-running store sees %d memories / %d bad lines, a fresh load %d / %d", sa.Memories, sa.BadLines, sf.Memories, sf.BadLines)
	}
}

// A writer that died mid-line leaves bytes without a newline at the end of
// the log. The next write must not be glued to them.
func TestTornTailDoesNotSwallowNextWrite(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	before := mustAdd(t, s, Memory{Text: "memory written before the crash"})
	appendToLog(t, dir, `{"id":"deadbeef0000","text":"half a rec`)
	after := mustAdd(t, s, Memory{Text: "a different fact stored once the process came back"})

	reopened, err := Open(dir, NewHash(256))
	if err != nil {
		t.Fatal(err)
	}
	for name, st := range map[string]*Store{"writer": s, "reopened": reopened} {
		for _, id := range []string{before, after} {
			if _, err := st.Get(id); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if stats, _ := st.Stats(); stats.Memories != 2 || stats.BadLines != 1 {
			t.Errorf("%s: %d memories, %d bad lines; want 2 and 1", name, stats.Memories, stats.BadLines)
		}
	}
}

// Compaction rewrites the log from the index, so a line the index could not
// read would vanish. It is kept in a side file instead.
func TestCompactKeepsUnreadableLines(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	mustAdd(t, s, Memory{Text: "a memory before the hand edit"})
	const edited = `{"id":"abc123abc123","text":"edited by hand, with a missing quote}`
	appendToLog(t, dir, edited+"\n")
	mustAdd(t, s, Memory{Text: "another fact after the hand edit"})
	if st, _ := s.Stats(); st.BadLines != 1 {
		t.Fatalf("bad lines = %d, want 1", st.BadLines)
	}
	if _, _, err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(filepath.Join(dir, UnreadableFile))
	if err != nil || !strings.Contains(string(kept), edited) {
		t.Errorf("unreadable line was not kept: %q, %v", kept, err)
	}
	if log, _ := os.ReadFile(filepath.Join(dir, logName)); bytes.Contains(log, []byte("edited by hand")) {
		t.Errorf("compacted log still holds the unreadable line")
	}
	for name, st := range map[string]*Store{"compactor": s, "reopened": func() *Store { r, _ := Open(dir, NewHash(256)); return r }()} {
		if stats, _ := st.Stats(); stats.Memories != 2 || stats.BadLines != 0 {
			t.Errorf("%s after compaction: %d memories, %d bad lines; want 2 and 0", name, stats.Memories, stats.BadLines)
		}
	}
}

// The index is only written back over the log if it still matches the log.
func TestCompactReloadsWhenLogChangedUnderneath(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	stay := mustAdd(t, s, Memory{Text: "a memory that is in both versions of the log"})
	lost := mustAdd(t, s, Memory{Text: "the wording before somebody edited the file in place"})
	p := filepath.Join(dir, logName)
	raw, _ := os.ReadFile(p)
	// an in-place rewrite of the same length: same file, same size, other content
	edited := bytes.Replace(raw, []byte("the wording before somebody"), []byte("THE WORDING BEFORE SOMEBODY"), 1)
	if bytes.Equal(raw, edited) {
		t.Fatal("test setup: nothing was edited")
	}
	f, _ := os.OpenFile(p, os.O_WRONLY, 0o600)
	f.Write(edited)
	f.Close()
	if _, _, err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if !bytes.Contains(got, []byte("THE WORDING BEFORE SOMEBODY")) {
		t.Errorf("compaction wrote a stale index over the edited log:\n%s", got)
	}
	for _, id := range []string{stay, lost} {
		if _, err := s.Get(id); err != nil {
			t.Error(err)
		}
	}
}

func TestUpdateByID(t *testing.T) {
	s := newStore(t)
	id := mustAdd(t, s, Memory{Text: "Use RS256 JWTs in AuthService", NS: "payments", Kind: "decision",
		Tags: []string{"auth"}, Importance: 4, Source: "PR 12"})
	r, err := s.Add(Memory{ID: id[:6], Text: "Use EdDSA JWTs in AuthService"}, true)
	if err != nil || !r.Updated || r.ID != id {
		t.Fatalf("update = %+v, %v", r, err)
	}
	m, _ := s.Get(id)
	if m.Text != "Use EdDSA JWTs in AuthService" || m.NS != "payments" || m.Source != "PR 12" ||
		m.Kind != "decision" || m.Importance != 4 || len(m.Tags) != 1 || m.Updated == 0 {
		t.Errorf("update lost fields it was not given: %+v", m)
	}
	if r, _ := s.Add(Memory{ID: id, Text: "Use EdDSA JWTs in AuthService", NS: "identity", Source: "PR 40"}, true); !r.Updated {
		t.Errorf("update with a namespace = %+v", r)
	}
	if m, _ := s.Get(id); m.NS != "identity" || m.Source != "PR 40" {
		t.Errorf("an explicit namespace and source must win: %+v", m)
	}

	// an id that matches nothing, or more than one memory, is an error: it
	// used to become the id of a new memory
	if _, _, err := s.AddBatch([]Memory{{ID: "abcd1111aaaa", Text: "first of two with a shared id prefix"},
		{ID: "abcd2222bbbb", Text: "second one, about something else entirely"}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"nope1234", "abcd"} {
		if r, err := s.Add(Memory{ID: bad, Text: "text for an id that does not name one memory"}, true); err == nil {
			t.Errorf("Add with id %q = %+v, want an error", bad, r)
		}
	}
	if st, _ := s.Stats(); st.Memories != 3 {
		t.Errorf("memories = %d, want 3", st.Memories)
	}
}

func TestSearchSurvivesAbsurdLimits(t *testing.T) {
	s := newStore(t)
	mustAdd(t, s, Memory{Text: "retry budget for the inference gateway is three attempts"})
	for _, q := range []Query{
		{Text: "retry budget", K: math.MaxInt},
		{Text: "retry budget", K: math.MaxInt / 2},
		{Text: "retry budget", K: math.MaxInt / 3},
		{Text: "retry budget", K: 5, Expand: math.MaxInt},
		{Text: "retry budget", K: -7, Expand: -7},
	} {
		hits, err := s.Search(q)
		if err != nil || len(hits) != 1 {
			t.Errorf("Search(K=%d, Expand=%d) = %d hits, %v", q.K, q.Expand, len(hits), err)
		}
	}
}

// The compacted log and the snapshot hold every memory, like the log itself.
func TestRewrittenFilesStayPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are not meaningful on Windows")
	}
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(256))
	if _, _, err := s.AddBatch(synthCorpus(snapMinDocs + 10)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{logName, snapName} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s is %o after compaction, want no access for group or others", name, perm)
		}
	}
}

// An editor may put a byte order mark at the start of the log. It must not
// cost the first memory.
func TestLogWithByteOrderMark(t *testing.T) {
	dir := t.TempDir()
	log := "\xEF\xBB\xBF" + `{"id":"aaaa00000001","text":"first line, right after the mark","ts":1700000000}` + "\r\n" +
		`{"id":"aaaa00000002","text":"second line of the restored log","ts":1700000001}` + "\r\n"
	if err := os.WriteFile(filepath.Join(dir, logName), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, NewHash(256))
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Stats(); st.Memories != 2 || st.BadLines != 0 {
		t.Errorf("%d memories, %d bad lines; want 2 and 0", st.Memories, st.BadLines)
	}
}

// Importing an export back must not undo edits made since it was taken.
func TestAddBatchKeepsTheNewerVersion(t *testing.T) {
	s := newStore(t)
	if _, _, err := s.AddBatch([]Memory{{ID: "aaaa00000001", Text: "timeout is 30 seconds", Created: 1700000000}}); err != nil {
		t.Fatal(err)
	}
	backup, _ := s.All()
	if _, err := s.Add(Memory{ID: "aaaa00000001", Text: "timeout is 60 seconds"}, true); err != nil {
		t.Fatal(err)
	}
	added, skipped, err := s.AddBatch([]Memory{*backup[0]})
	if err != nil || added != 0 || skipped != 1 {
		t.Errorf("old backup: added %d, skipped %d, %v; want 0 and 1", added, skipped, err)
	}
	if m, _ := s.Get("aaaa00000001"); m.Text != "timeout is 60 seconds" {
		t.Errorf("the backup overwrote a newer edit: %q", m.Text)
	}
	// a version newer than the stored one does replace it
	newer := Memory{ID: "aaaa00000001", Text: "timeout is 90 seconds", Created: 1700000000, Updated: time.Now().Unix() + 60}
	if added, _, _ := s.AddBatch([]Memory{newer}); added != 1 {
		t.Errorf("newer version was not taken")
	}
	if m, _ := s.Get("aaaa00000001"); m.Text != "timeout is 90 seconds" {
		t.Errorf("after the newer import: %q", m.Text)
	}
	if st, _ := s.Stats(); st.Memories != 1 {
		t.Errorf("memories = %d, want 1", st.Memories)
	}
}

func TestRelatedStaysInNamespace(t *testing.T) {
	s := newStore(t)
	a := mustAdd(t, s, Memory{Text: "Login latency spiked because BillingGateway was called synchronously", NS: "alpha"})
	same := mustAdd(t, s, Memory{Text: "Moved BillingGateway calls onto the outbox worker queue", NS: "alpha"})
	global := mustAdd(t, s, Memory{Text: "BillingGateway retries are idempotent via request keys"})
	other := mustAdd(t, s, Memory{Text: "BillingGateway sandbox credentials rotate every quarter", NS: "beta"})
	ids := func(ns string) map[string]bool {
		hits, err := s.Related(a, ns, 10)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, h := range hits {
			got[h.M.ID] = true
		}
		return got
	}
	if got := ids("alpha"); !got[same] || !got[global] || got[other] {
		t.Errorf("Related in alpha = %v; want its own namespace and global memories only", got)
	}
	if got := ids(""); !got[same] || !got[global] || !got[other] {
		t.Errorf("Related with no namespace = %v; want all three", got)
	}
}
