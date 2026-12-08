package mem

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// What "gorus export" writes must come back unchanged from "gorus import".
func TestExportImportRoundTrip(t *testing.T) {
	src := newStore(t)
	want := []Memory{
		{ID: "aaaa00000001", NS: "payments", Kind: "decision", Text: "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret",
			Tags: []string{"auth", "jwt"}, Importance: 5, Created: 1700000000, Updated: 1700000500, Source: "commit abc123"},
		{ID: "aaaa00000002", Kind: "lesson", Text: "Postgres deadlocks on orders were fixed by locking rows in id order", Created: 1700000100},
	}
	if _, _, err := src.AddBatch(want); err != nil {
		t.Fatal(err)
	}
	all, _ := src.All()
	var export strings.Builder
	enc := json.NewEncoder(&export)
	enc.SetEscapeHTML(false)
	for _, m := range all {
		if err := enc.Encode(m); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "backup.jsonl")
	if err := os.WriteFile(file, []byte(export.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := LoadPath(file, 0)
	if err != nil {
		t.Fatal(err)
	}
	dst := newStore(t)
	if added, _, err := dst.AddBatch(loaded); err != nil || added != len(want) {
		t.Fatalf("restored %d memories, %v", added, err)
	}
	for _, w := range want {
		got, err := dst.Get(w.ID)
		if err != nil {
			t.Errorf("id %s was not restored: %v", w.ID, err)
			continue
		}
		if !reflect.DeepEqual(*got, w) {
			t.Errorf("restored %+v\n     want %+v", *got, w)
		}
	}
}

// Windows PowerShell 5.1 writes "gorus export > file" as UTF-16 with a byte
// order mark, and other tools add a UTF-8 one. Neither may cost a memory.
func TestImportReadsWindowsEncodings(t *testing.T) {
	const line = `{"id":"aaaa00000001","text":"café memory with a naïve accent","ts":1700000000}` + "\r\n" +
		`{"id":"aaaa00000002","text":"second line of the export","ts":1700000001}` + "\r\n"
	utf16le := []byte{0xFF, 0xFE}
	for _, r := range line {
		if r > 0xFFFF {
			t.Fatal("test text must stay in the basic plane")
		}
		utf16le = append(utf16le, byte(r), byte(r>>8))
	}
	for name, data := range map[string][]byte{
		"utf8-bom": append([]byte{0xEF, 0xBB, 0xBF}, line...),
		"utf16-le": utf16le,
	} {
		file := filepath.Join(t.TempDir(), name+".jsonl")
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		ms, _, err := LoadPath(file, 0)
		if err != nil || len(ms) != 2 {
			t.Errorf("%s: %d memories, %v; want 2", name, len(ms), err)
			continue
		}
		if ms[0].ID != "aaaa00000001" || ms[0].Text != "café memory with a naïve accent" {
			t.Errorf("%s: first memory = %+v", name, ms[0])
		}
	}
}

func TestSplitLongKeepsRunesWhole(t *testing.T) {
	text := strings.Repeat("記憶", 400) // 2400 bytes with no space or full stop to cut at
	chunks := splitLong(text, 100)
	for i, c := range chunks {
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d was cut inside a character: %q", i, c)
		}
		if len(c) > 100 {
			t.Errorf("chunk %d is %d bytes, over the limit", i, len(c))
		}
	}
	if got := strings.Join(chunks, ""); got != text {
		t.Errorf("text changed while chunking: %d bytes in, %d out", len(text), len(got))
	}
	// a limit smaller than one character must still make progress
	if got := strings.Join(splitLong(text, 1), ""); got != text {
		t.Errorf("tiny limit lost text")
	}
	// a cut at a full stop keeps the full stop with its sentence
	sentence := strings.Repeat("x", 99) + "."
	for i, c := range splitLong(strings.Repeat(sentence, 3), 100) {
		if c != sentence {
			t.Errorf("chunk %d was cut before its full stop: %q", i, c)
		}
	}
}

// A copy of the log itself is a valid backup: updates and deletes in it must
// be applied, not imported as extra memories.
func TestImportLogCopyAppliesUpdatesAndDeletes(t *testing.T) {
	src := t.TempDir()
	s, _ := Open(src, NewHash(256))
	keep := mustAdd(t, s, Memory{Text: "retry budget is three attempts"})
	gone := mustAdd(t, s, Memory{Text: "a fact that was wrong and got deleted"})
	if _, err := s.Add(Memory{ID: keep, Text: "retry budget is five attempts"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(gone); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(src, logName))
	file := filepath.Join(t.TempDir(), "copy-of-the-log.jsonl")
	os.WriteFile(file, raw, 0o600)
	ms, _, err := LoadPath(file, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].ID != keep || ms[0].Text != "retry budget is five attempts" {
		t.Errorf("imported %+v; want only the updated memory", ms)
	}
}

func TestImportJSONLFromOtherTools(t *testing.T) {
	dir := t.TempDir()
	// rows numbered by another tool: the ids must not be taken over, or two
	// such files would overwrite each other
	os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(`{"id":"1","content":"first note from tool A","importance":4,"tags":"x, y"}`+"\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "b.jsonl"), []byte(`{"id":"1","memory":"first note from tool B","type":"fact"}`+"\n\n"), 0o600)
	ms, files, err := LoadPath(dir, 0)
	if err != nil || files != 2 || len(ms) != 2 {
		t.Fatalf("files=%d memories=%d err=%v", files, len(ms), err)
	}
	for _, m := range ms {
		if m.ID != "" {
			t.Errorf("foreign id %q was kept for %q", m.ID, m.Text)
		}
	}
	if ms[0].Importance != 4 || len(ms[0].Tags) != 2 || ms[1].Kind != "fact" {
		t.Errorf("fields not read: %+v", ms)
	}
	s := newStore(t)
	if added, _, _ := s.AddBatch(ms); added != 2 {
		t.Errorf("added %d, want both notes", added)
	}
	// a line that is not JSON is reported with its number, not skipped
	bad := filepath.Join(t.TempDir(), "damaged.jsonl")
	os.WriteFile(bad, []byte(`{"text":"a good line"}`+"\n"+`{"text":"cut off`+"\n"), 0o600)
	if _, _, err := LoadPath(bad, 0); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("damaged file: err = %v, want one naming line 2", err)
	}
}

func TestChunkMarkdownLeavesCodeFencesWhole(t *testing.T) {
	body := "# Deploy\n\nRun the script below to deploy the service.\n\n```bash\n# build the binary first\ngo build ./...\n# then ship it\n./deploy.sh\n```\n\n" +
		"## Rollback\n\nUse the previous release tag to roll back.\n\n#ops owns this page, not a heading.\n"
	chunks := chunkMarkdown(body, 1200)
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks, want 2 (Deploy with its code block, Rollback):\n%q", len(chunks), chunks)
	}
	if !strings.Contains(chunks[0], "./deploy.sh") || !strings.Contains(chunks[0], "# then ship it") {
		t.Errorf("code block was split out of its section: %q", chunks[0])
	}
	if !strings.HasPrefix(chunks[1], "## Rollback") || !strings.Contains(chunks[1], "#ops owns") {
		t.Errorf("second chunk = %q", chunks[1])
	}
}
