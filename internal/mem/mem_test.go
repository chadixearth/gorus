package mem

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir(), NewHash(512))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustAdd(t *testing.T, s *Store, m Memory) string {
	t.Helper()
	r, err := s.Add(m, true)
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestTokens(t *testing.T) {
	got := Tokens("memorySearch HTTPServer snake_case the caching")
	for _, want := range []string{"memory", "search", "memorysearch", "http", "server", "httpserver", "snak", "snakecase", "cach"} {
		if !slices.Contains(got, want) {
			t.Errorf("Tokens missing %q in %v", want, got)
		}
	}
	for in, want := range map[string]string{"JWTs": "jwt", "APIs": "api", "URLs": "url", "the IDs": "id", "PDFs": "pdf", "HTTPServer": "server"} {
		if got := Tokens(in); !slices.Contains(got, want) {
			t.Errorf("Tokens(%q) = %v, want it to contain %q", in, got, want)
		}
	}
	if slices.Contains(got, "the") {
		t.Errorf("stopword kept: %v", got)
	}
	if stem("cached") != stem("caching") {
		t.Errorf("stem mismatch: %q vs %q", stem("cached"), stem("caching"))
	}
}

func TestEntities(t *testing.T) {
	got := Entities("Use RS256 in AuthService. The token lives in lib/auth.ts and we call refresh_token.", []string{"Auth"})
	for _, want := range []string{"#auth", "rs256", "authservice", "lib/auth.ts", "refresh_token"} {
		if !slices.Contains(got, want) {
			t.Errorf("Entities missing %q in %v", want, got)
		}
	}
	if slices.Contains(got, "use") || slices.Contains(got, "the") {
		t.Errorf("sentence-start word taken as entity: %v", got)
	}
}

func TestSearchRanksRelevantFirst(t *testing.T) {
	s := newStore(t)
	mustAdd(t, s, Memory{Text: "Postgres connection pool exhausted under load; raised max to 50 and added pgbouncer", Kind: "lesson"})
	want := mustAdd(t, s, Memory{Text: "JWT refresh tokens rotate on every use; reuse of an old token revokes the whole session family", Kind: "decision", Tags: []string{"auth"}})
	mustAdd(t, s, Memory{Text: "Tailwind container queries replace the old breakpoint hacks in the dashboard grid", Kind: "pattern"})
	mustAdd(t, s, Memory{Text: "Stripe webhooks must be verified with the signing secret before parsing the body", Kind: "lesson"})

	for _, q := range []string{"refresh token rotation", "jwt session revoke", "tokens rotated"} {
		hits, err := s.Search(Query{Text: q, K: 3})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 || hits[0].M.ID != want {
			t.Errorf("query %q: top hit = %+v, want %s", q, hits, want)
		}
	}
	hits, _ := s.Search(Query{Text: "token", Kinds: []string{"pattern"}})
	for _, h := range hits {
		if h.M.Kind != "pattern" {
			t.Errorf("kind filter leaked %q", h.M.Kind)
		}
	}
}

// The examples in the README and the guide must work as written.
func TestReadmeExample(t *testing.T) {
	s := newStore(t)
	want := mustAdd(t, s, Memory{Text: "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret", Kind: "decision", Tags: []string{"auth"}})
	mustAdd(t, s, Memory{Text: "Postgres deadlocks on orders were fixed by locking rows in id order", Kind: "lesson", Tags: []string{"db"}})
	mustAdd(t, s, Memory{Text: "Run integration tests with GORUS_HOME pointed at a temp dir", Kind: "pattern"})
	if hits, _ := s.Search(Query{Text: "jwt signing", K: 3}); len(hits) == 0 || hits[0].M.ID != want {
		t.Errorf(`"jwt signing" did not find the RS256 memory first: %+v`, hits)
	}
}

func TestPersistDeleteReload(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, NewHash(512))
	a := mustAdd(t, s, Memory{Text: "first memory about redis cache ttl"})
	b := mustAdd(t, s, Memory{Text: "second memory about kubernetes ingress"})
	if _, err := s.Delete(a[:6]); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir, NewHash(512))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Get(a); err == nil {
		t.Error("deleted memory came back after reload")
	}
	m, err := s2.Get(b)
	if err != nil || m.Text != "second memory about kubernetes ingress" {
		t.Errorf("Get(b) = %v, %v", m, err)
	}
}

func TestDedup(t *testing.T) {
	s := newStore(t)
	a := mustAdd(t, s, Memory{Text: "Always run migrations with a dry run first", Tags: []string{"db"}})
	r, _ := s.Add(Memory{Text: "always run migrations with a dry run first ", Tags: []string{"safety"}}, true)
	if !r.Deduped || r.ID != a {
		t.Fatalf("exact duplicate not merged: %+v", r)
	}
	r, _ = s.Add(Memory{Text: "Always run the migrations with a dry run first"}, true)
	if !r.Deduped || r.ID != a {
		t.Fatalf("near duplicate not merged: %+v", r)
	}
	m, _ := s.Get(a)
	if !slices.Contains(m.Tags, "db") || !slices.Contains(m.Tags, "safety") {
		t.Errorf("tags not merged: %v", m.Tags)
	}
	r, _ = s.Add(Memory{Text: "Always run migrations with a dry run first"}, false)
	if r.Deduped || r.ID == a {
		t.Errorf("no-dedup still merged")
	}
	st, _ := s.Stats()
	if st.Memories != 2 {
		t.Errorf("memories = %d, want 2", st.Memories)
	}
}

func TestNamespaces(t *testing.T) {
	s := newStore(t)
	mustAdd(t, s, Memory{Text: "alpha project uses sqlite for local cache", NS: "alpha"})
	mustAdd(t, s, Memory{Text: "beta project uses sqlite for analytics", NS: "beta"})
	mustAdd(t, s, Memory{Text: "global rule: sqlite needs WAL mode for concurrent readers"})
	hits, _ := s.Search(Query{Text: "sqlite", NS: "alpha", K: 10})
	for _, h := range hits {
		if h.M.NS == "beta" {
			t.Errorf("namespace alpha search returned beta memory")
		}
	}
	if len(hits) != 2 {
		t.Errorf("alpha search: %d hits, want 2 (alpha + global)", len(hits))
	}
	all, _ := s.Search(Query{Text: "sqlite", K: 10})
	if len(all) != 3 {
		t.Errorf("all-namespace search: %d hits, want 3", len(all))
	}
}

func TestGraphExpandAndRelated(t *testing.T) {
	s := newStore(t)
	a := mustAdd(t, s, Memory{Text: "Login latency spiked because BillingGateway was called synchronously"})
	b := mustAdd(t, s, Memory{Text: "Moved BillingGateway calls onto the outbox worker queue"})
	mustAdd(t, s, Memory{Text: "Dark mode tokens live in the design system package"})
	mustAdd(t, s, Memory{Text: "Image thumbnails are generated at upload time with libvips"})
	mustAdd(t, s, Memory{Text: "BillingGateway retries are idempotent via request keys"})

	hits, err := s.Search(Query{Text: "login latency spike", K: 1, Expand: 2})
	if err != nil {
		t.Fatal(err)
	}
	if hits[0].M.ID != a {
		t.Fatalf("top hit = %s, want %s", hits[0].M.ID, a)
	}
	var linked bool
	for _, h := range hits[1:] {
		if h.M.ID == b && strings.Contains(h.Via, "billinggateway") {
			linked = true
		}
	}
	if !linked {
		t.Errorf("graph expansion missed the BillingGateway neighbour: %+v", hits)
	}
	rel, _ := s.Related(a, "", 3)
	if len(rel) == 0 || !strings.Contains(rel[0].Via, "billinggateway") {
		t.Errorf("Related(a) = %+v", rel)
	}
}

func TestCrossProcessVisibilityAndCompact(t *testing.T) {
	dir := t.TempDir()
	server, _ := Open(dir, NewHash(512))
	cli, _ := Open(dir, NewHash(512))
	id := mustAdd(t, cli, Memory{Text: "written by the CLI while the server runs"})
	if _, err := server.Get(id); err != nil {
		t.Fatalf("server did not see CLI write: %v", err)
	}
	for i := 0; i < 5; i++ { // supersede the same memory several times
		if _, err := cli.Add(Memory{ID: id, Text: "written by the CLI, revision " + string(rune('a'+i))}, true); err != nil {
			t.Fatal(err)
		}
	}
	before, after, err := server.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if after >= before {
		t.Errorf("compact did not shrink the log: %d -> %d", before, after)
	}
	m, err := cli.Get(id) // cli must notice the file was replaced
	if err != nil || !strings.HasSuffix(m.Text, "revision e") {
		t.Errorf("after compact cli Get = %v, %v", m, err)
	}
	cli.Add(Memory{Text: "another memory after compaction"}, true)
	if st, _ := server.Stats(); st.Memories != 2 {
		t.Errorf("server sees %d memories, want 2", st.Memories)
	}
}

func TestHTTPEmbedder(t *testing.T) {
	hash := NewHash(64)
	var calls atomic.Int32 // the handler runs on the server's goroutine
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "no auth", 401)
			return
		}
		var req struct{ Input []string }
		json.NewDecoder(r.Body).Decode(&req)
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		var out struct {
			Data []item `json:"data"`
		}
		for i, in := range req.Input {
			out.Data = append(out.Data, item{i, hash.Vector(in)})
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	dir := t.TempDir()
	emb := NewHTTPEmbedder(srv.URL, "fake", "k")
	s, _ := Open(dir, emb)
	id := mustAdd(t, s, Memory{Text: "vector stored for http embedders"})
	raw, _ := os.ReadFile(filepath.Join(dir, logName))
	if !strings.Contains(string(raw), `"model":"http:fake"`) {
		t.Fatalf("vector not persisted: %s", raw)
	}
	before := calls.Load()
	s2, _ := Open(dir, emb)
	if calls.Load() != before {
		t.Errorf("reload re-embedded stored vectors (%d calls)", calls.Load()-before)
	}
	hits, err := s2.Search(Query{Text: "http embedder vectors"})
	if err != nil || len(hits) == 0 || hits[0].M.ID != id {
		t.Errorf("search with http embedder = %+v, %v", hits, err)
	}
	// switching to the hash embedder must not lose the stored http vector on compaction
	s3, _ := Open(dir, NewHash(512))
	s3.Compact()
	raw, _ = os.ReadFile(filepath.Join(dir, logName))
	if !strings.Contains(string(raw), `"model":"http:fake"`) {
		t.Errorf("compaction under another embedder dropped the stored vector")
	}
}

func TestRenderBudget(t *testing.T) {
	var hits []Hit
	for i := 0; i < 20; i++ {
		hits = append(hits, Hit{M: &Memory{ID: "abc", Text: strings.Repeat("word ", 40)}, Score: 0.5})
	}
	out := Render(hits, 100, 0)
	if len(out) > 100*4+40 {
		t.Errorf("render exceeded budget: %d chars", len(out))
	}
	if !strings.Contains(out, "more (raise budget)") {
		t.Errorf("render did not report truncation")
	}
}

func TestImportMarkdown(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("- [x](x.md) index only"), 0o600)
	os.WriteFile(filepath.Join(dir, "prefers-go.md"), []byte("---\nname: prefers-go\ndescription: User prefers Go over Rust for CLI tools\nmetadata:\n  type: user\n---\n\nGo toolchain is installed; Rust is not.\n"), 0o600)
	ms, files, err := LoadPath(dir, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if files != 1 || len(ms) != 1 {
		t.Fatalf("files=%d memories=%d, want 1/1", files, len(ms))
	}
	if ms[0].Kind != "user" || !strings.HasPrefix(ms[0].Text, "User prefers Go") || ms[0].Tags[0] != "prefers-go" {
		t.Errorf("parsed %+v", ms[0])
	}
	s := newStore(t)
	added, skipped, _ := s.AddBatch(append(ms, ms...))
	if added != 1 || skipped != 1 {
		t.Errorf("added=%d skipped=%d, want 1/1", added, skipped)
	}
}
