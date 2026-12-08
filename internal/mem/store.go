package mem

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Memory is one stored fact. It is also the on-disk record.
type Memory struct {
	ID         string   `json:"id"`
	NS         string   `json:"ns,omitempty"`   // namespace (project); "" is global
	Kind       string   `json:"kind,omitempty"` // decision, lesson, pattern, fact, event, note...
	Text       string   `json:"text"`
	Tags       []string `json:"tags,omitempty"`
	Importance int      `json:"imp,omitempty"` // 1-5, 0 = unset
	Created    int64    `json:"ts"`
	Updated    int64    `json:"up,omitempty"`
	Source     string   `json:"src,omitempty"`
	Vec        string   `json:"vec,omitempty"`   // base64 float32, only for non-local embedders
	Model      string   `json:"model,omitempty"` // embedder that produced Vec
}

// record is one line of the append-only log: a put (Memory) or a delete.
type record struct {
	Del string `json:"del,omitempty"`
	*Memory
}

// Options are retrieval knobs. The defaults are what the eval set measured
// best; the switches exist so each technique can be ablated.
type Options struct {
	ExactVectors bool    // scan every int8 vector instead of ternary prefilter + rerank
	NoQueryIDF   bool    // embed queries without IDF weighting (hash embedder only)
	TagWeight    int     // times tag tokens are counted in BM25 (1 = like body text)
	RRF          bool    // reciprocal rank fusion instead of relative score fusion
	LexWeight    float64 // share of BM25 in the fused score (0..1)
	Diversity    float32 // drop a result whose cosine to a better one is >= this (0 = off)
	NoSnapshot   bool    // never read or write index.snap
}

func DefaultOptions() Options {
	return Options{TagWeight: 2, LexWeight: 0.5, Diversity: 0.92}
}

type doc struct {
	m     *Memory
	alive bool
	vi    int32 // row in the vector slabs, -1 = no vector
	dl    int32
	terms []uint32
	ents  []uint32
	hash  uint64
}

type posting struct {
	slot int32
	tf   uint16
}

type prepared struct {
	m    *Memory
	del  string
	toks []string
	ents []string
	vec  []float32
	hash uint64
}

// Store is an in-memory index (BM25 + quantized vectors + entity graph) over
// an append-only JSONL log. Several processes may share one directory: every
// operation first tails the log, so writes from a CLI show up in a running MCP
// server without a restart.
type Store struct {
	mu   sync.Mutex
	Dir  string
	path string
	emb  Embedder
	opt  Options

	docs  []*doc
	byID  map[string]int32
	byHsh map[uint64]int32

	termID map[string]uint32
	post   [][]posting
	df     []int32

	entID    map[string]uint32
	entName  []string
	entSlots [][]int32
	entDF    []int32

	// vector slabs, one row per vector (row vi belongs to doc slot vslot[vi])
	dim, words int
	q8         []int8
	scale      []float32
	invNorm    []float32
	tbits      []uint64 // per row: words of positive bits, then words of negative bits
	vslot      []int32

	live, sumDL, lines, stale, bad int
	scoreBuf, covBuf               []float64

	offset   int64
	crc      uint32 // CRC-32C of log[0:offset]
	fi       os.FileInfo
	LoadTime time.Duration
	Snapshot string // how the index was loaded: "snapshot", "log"
}

const logName = "memories.jsonl"

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func Open(dir string, emb Embedder) (*Store, error) { return OpenWith(dir, emb, DefaultOptions()) }

func OpenWith(dir string, emb Embedder, opt Options) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	opt.TagWeight = max(1, opt.TagWeight)
	s := &Store{Dir: dir, path: filepath.Join(dir, logName), emb: emb, opt: opt}
	s.reset()
	t := time.Now()
	s.mu.Lock()
	err := s.load()
	s.mu.Unlock()
	s.LoadTime = time.Since(t)
	return s, err
}

func (s *Store) Embedder() Embedder { return s.emb }

func (s *Store) reset() {
	s.docs = nil
	s.byID = map[string]int32{}
	s.byHsh = map[uint64]int32{}
	s.termID = map[string]uint32{}
	s.post, s.df = nil, nil
	s.entID = map[string]uint32{}
	s.entName, s.entSlots, s.entDF = nil, nil, nil
	s.dim, s.words = 0, 0
	s.q8, s.scale, s.invNorm, s.tbits, s.vslot = nil, nil, nil, nil, nil
	s.live, s.sumDL, s.lines, s.stale, s.bad = 0, 0, 0, 0, 0
	s.offset, s.crc, s.fi = 0, 0, nil
}

const (
	snapMinDocs  = 1000 // below this a log replay is already a few ms
	snapReplayed = 1000 // rewrite the snapshot once this many lines were replayed past it
)

func (s *Store) load() error {
	s.Snapshot = "log"
	if !s.opt.NoSnapshot && s.loadSnapshot() == nil {
		s.Snapshot = "snapshot"
	}
	before := s.lines
	if err := s.refresh(); err != nil {
		return err
	}
	replayed := s.lines - before
	if !s.opt.NoSnapshot && s.live >= snapMinDocs && (s.Snapshot == "log" || replayed >= snapReplayed) {
		_ = s.saveSnapshot() // a cache: failure only costs the next load time
	}
	return nil
}

// refresh tails the log from the last offset. A replaced or truncated file
// (compaction by another process) triggers a full reload.
func (s *Store) refresh() error {
	fi, err := os.Stat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		if s.offset > 0 {
			s.reset()
		}
		return nil
	}
	if err != nil {
		return err
	}
	if s.fi != nil && (!os.SameFile(s.fi, fi) || fi.Size() < s.offset) {
		s.reset()
	}
	s.fi = fi
	if fi.Size() == s.offset {
		return nil
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(s.offset, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		return nil // a writer is mid-line; pick it up next time
	}
	data = data[:end+1]
	s.crc = crc32.Update(s.crc, castagnoli, data)
	var recs []record
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		line := bytes.TrimSpace(data[:i])
		data = data[i+1:]
		if len(line) == 0 {
			continue
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil || (r.Memory == nil && r.Del == "") || (r.Memory != nil && r.Memory.ID == "") {
			s.bad++
			continue
		}
		recs = append(recs, r)
	}
	s.applyAll(recs)
	s.offset += int64(end + 1)
	return nil
}

func parallelFor(n int, work func(i int)) {
	if n < 256 {
		for i := 0; i < n; i++ {
			work(i)
		}
		return
	}
	var wg sync.WaitGroup
	var next atomic.Int64
	for w := 0; w < runtime.GOMAXPROCS(0); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(64) - 64)
				if i >= n {
					return
				}
				for j := i; j < min(i+64, n); j++ {
					work(j)
				}
			}
		}()
	}
	wg.Wait()
}

func (s *Store) applyAll(recs []record) {
	preps := make([]prepared, len(recs))
	parallelFor(len(recs), func(i int) {
		if m := recs[i].Memory; m != nil {
			preps[i] = s.prepare(m)
		} else {
			preps[i].del = recs[i].Del
		}
	})
	for i := range preps {
		s.lines++
		if preps[i].m == nil {
			if slot, ok := s.byID[preps[i].del]; ok {
				s.removeSlot(slot)
			}
		} else {
			s.insert(preps[i])
		}
	}
	if len(s.docs) > 1024 && s.live*2 < len(s.docs) {
		s.rebuild()
	}
}

// indexTokens are the BM25 tokens: the text plus the tags, tags counted
// TagWeight times (a tag is a deliberate label, so it outweighs a passing word).
func (s *Store) indexTokens(m *Memory, textToks []string) []string {
	if len(m.Tags) == 0 {
		return textToks
	}
	tagToks := Tokens(strings.Join(m.Tags, " "))
	out := make([]string, 0, len(textToks)+len(tagToks)*s.opt.TagWeight)
	out = append(out, textToks...)
	for range s.opt.TagWeight {
		out = append(out, tagToks...)
	}
	return out
}

func (s *Store) prepare(m *Memory) prepared {
	textToks := Tokens(m.Text)
	p := prepared{m: m, toks: s.indexTokens(m, textToks), ents: Entities(m.Text, m.Tags), hash: textHash(m.NS, m.Text)}
	switch {
	case m.Vec != "" && m.Model == s.emb.Name():
		p.vec = decodeVec(m.Vec)
		m.Vec = "" // kept quantized in the slabs; re-encoded on compaction
	case s.emb.Local():
		if h, ok := s.emb.(*HashEmbedder); ok {
			p.vec = h.VectorTokens(textToks, nil)
		} else if v, err := s.emb.Embed([]string{m.Text}); err == nil {
			p.vec = v[0]
		}
	}
	return p
}

func (s *Store) term(t string) uint32 {
	if id, ok := s.termID[t]; ok {
		return id
	}
	id := uint32(len(s.post))
	s.termID[strings.Clone(t)] = id
	s.post = append(s.post, nil)
	s.df = append(s.df, 0)
	return id
}

func (s *Store) ent(e string) uint32 {
	if id, ok := s.entID[e]; ok {
		return id
	}
	id := uint32(len(s.entName))
	s.entID[e] = id
	s.entName = append(s.entName, e)
	s.entSlots = append(s.entSlots, nil)
	s.entDF = append(s.entDF, 0)
	return id
}

// addVector appends v to the slabs and returns its row, or -1.
func (s *Store) addVector(v []float32, slot int32) int32 {
	if len(v) == 0 {
		return -1
	}
	if s.dim == 0 {
		s.dim, s.words = len(v), (len(v)+63)/64
	}
	if len(v) != s.dim {
		return -1
	}
	row := int32(len(s.vslot))
	n := len(s.q8)
	s.q8 = slices.Grow(s.q8, s.dim)[:n+s.dim]
	b := len(s.tbits)
	s.tbits = slices.Grow(s.tbits, 2*s.words)[:b+2*s.words]
	sc, inv := quantize(v, s.q8[n:], s.tbits[b:b+s.words], s.tbits[b+s.words:])
	s.scale = append(s.scale, sc)
	s.invNorm = append(s.invNorm, inv)
	s.vslot = append(s.vslot, slot)
	return row
}

func (s *Store) rowVec(vi int32) []int8 { return s.q8[int(vi)*s.dim : int(vi+1)*s.dim] }

// docVector returns a document's (dequantized) vector, or nil.
func (s *Store) docVector(d *doc) []float32 {
	if d.vi < 0 {
		return nil
	}
	return dequantize(s.rowVec(d.vi), s.scale[d.vi])
}

func (s *Store) insert(p prepared) {
	if old, ok := s.byID[p.m.ID]; ok {
		s.removeSlot(old)
	}
	slot := int32(len(s.docs))
	d := &doc{m: p.m, alive: true, dl: int32(len(p.toks)), hash: p.hash}
	ids := make([]uint32, len(p.toks))
	for i, t := range p.toks {
		ids[i] = s.term(t)
	}
	slices.Sort(ids)
	for i := 0; i < len(ids); {
		j := i
		for j < len(ids) && ids[j] == ids[i] {
			j++
		}
		t := ids[i]
		s.post[t] = append(s.post[t], posting{slot, uint16(min(j-i, 65535))})
		s.df[t]++
		d.terms = append(d.terms, t)
		i = j
	}
	for _, e := range p.ents {
		id := s.ent(e)
		s.entSlots[id] = append(s.entSlots[id], slot)
		s.entDF[id]++
		d.ents = append(d.ents, id)
	}
	d.vi = s.addVector(p.vec, slot)
	s.docs = append(s.docs, d)
	s.byID[p.m.ID] = slot
	s.byHsh[p.hash] = slot
	s.live++
	s.sumDL += int(d.dl)
	if d.vi < 0 {
		s.stale++
	}
}

func (s *Store) removeSlot(slot int32) {
	d := s.docs[slot]
	if !d.alive {
		return
	}
	d.alive = false
	s.live--
	s.sumDL -= int(d.dl)
	for _, t := range d.terms {
		s.df[t]--
	}
	for _, e := range d.ents {
		s.entDF[e]--
	}
	if s.byID[d.m.ID] == slot {
		delete(s.byID, d.m.ID)
	}
	if h, ok := s.byHsh[d.hash]; ok && h == slot {
		delete(s.byHsh, d.hash)
	}
	if d.vi < 0 {
		s.stale--
	}
	d.terms = nil
}

// rebuild drops tombstoned slots (and their vectors) from the in-memory index.
func (s *Store) rebuild() {
	var keep []prepared
	for _, d := range s.docs {
		if d.alive {
			keep = append(keep, prepared{m: d.m, toks: s.indexTokens(d.m, Tokens(d.m.Text)),
				ents: Entities(d.m.Text, d.m.Tags), vec: s.docVector(d), hash: d.hash})
		}
	}
	off, crc, fi, lines, bad := s.offset, s.crc, s.fi, s.lines, s.bad
	s.reset()
	s.offset, s.crc, s.fi, s.lines, s.bad = off, crc, fi, lines, bad
	for _, p := range keep {
		s.insert(p)
	}
}

func textHash(ns, text string) uint64 {
	h := fnvStr(fnvOff, ns)
	h = fnvByte(h, 0)
	return fnvStr(h, strings.ToLower(strings.Join(strings.Fields(text), " ")))
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// lock serialises writers across processes with an OS file lock
// (LockFileEx / flock) on a lock file that is never deleted.
func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.Dir, "store.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("locking store: %w", err)
	}
	return func() { unlockFile(f); f.Close() }, nil
}

func (s *Store) appendRecords(recs []record) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, r := range recs {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	if err := s.writeLocked(recs, buf.Bytes()); err != nil {
		return err
	}
	if s.lines > 2*s.live+2000 { // mostly superseded lines: compact in place
		return s.compactLocked()
	}
	return nil
}

// writeLocked appends under the store lock. Holding the lock means nobody
// else can append between our catch-up and our write, so our own records are
// applied in memory instead of re-reading the file (on Windows every reopen of
// a just-modified file costs an antivirus scan, ~10 ms).
func (s *Store) writeLocked(recs []record, data []byte) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.refresh(); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	fi, err := os.Stat(s.path)
	if err == nil && fi.Size() == s.offset+int64(len(data)) && (s.fi == nil || os.SameFile(s.fi, fi)) {
		s.applyAll(recs)
		s.offset, s.fi = fi.Size(), fi
		s.crc = crc32.Update(s.crc, castagnoli, data)
		return nil
	}
	return s.refresh() // unexpected layout: fall back to reading the log
}

func normalizeMemory(m *Memory) error {
	m.Text = strings.TrimSpace(m.Text)
	if m.Text == "" {
		return errors.New("memory text is empty")
	}
	m.Kind = strings.ToLower(strings.TrimSpace(m.Kind))
	m.NS = strings.TrimSpace(m.NS)
	m.Tags = normTags(m.Tags)
	m.Importance = max(0, min(5, m.Importance))
	return nil
}

func normTags(tags []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range tags {
		t = strings.ToLower(strings.Trim(strings.TrimSpace(t), "#"))
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func (s *Store) embedOne(text string) ([]float32, error) {
	if h, ok := s.emb.(*HashEmbedder); ok {
		return h.Vector(text), nil
	}
	v, err := s.emb.Embed([]string{text})
	if err != nil {
		return nil, err
	}
	return v[0], nil
}

type AddResult struct {
	ID      string
	Deduped bool // merged into an existing near-identical memory
	Updated bool // explicit update of an existing id
}

func merge(m *Memory, old *Memory, now int64) {
	m.ID, m.Created, m.Updated = old.ID, old.Created, now
	m.Tags = normTags(append(append([]string{}, old.Tags...), m.Tags...))
	m.Importance = max(m.Importance, old.Importance)
	if m.Kind == "" {
		m.Kind = old.Kind
	}
	if m.Source == "" {
		m.Source = old.Source
	}
}

// Add stores one memory. With dedup, a memory that is identical or nearly
// identical to an existing one in the same namespace updates that memory
// (newest wording wins, tags are merged) instead of adding a duplicate.
func (s *Store) Add(in Memory, dedup bool) (AddResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return AddResult{}, err
	}
	m := in
	m.Vec, m.Model = "", ""
	if err := normalizeMemory(&m); err != nil {
		return AddResult{}, err
	}
	now := time.Now().Unix()
	var res AddResult
	var vec []float32
	if m.ID != "" {
		if slot, err := s.resolve(m.ID); err == nil {
			old := s.docs[slot].m
			m.ID, m.Created, m.Updated = old.ID, old.Created, now
			if m.Kind == "" {
				m.Kind = old.Kind
			}
			if len(m.Tags) == 0 {
				m.Tags = old.Tags
			}
			if m.Importance == 0 {
				m.Importance = old.Importance
			}
			res.Updated = true
		} else {
			m.Created = now
		}
	} else {
		m.Created = now
		if dedup {
			if slot, ok := s.byHsh[textHash(m.NS, m.Text)]; ok && s.docs[slot].alive {
				merge(&m, s.docs[slot].m, now)
				res.Deduped = true
			} else {
				v, err := s.embedOne(m.Text)
				if err != nil {
					return res, err
				}
				vec = v
				ns := m.NS
				if near := s.vectorTop(v, 1, s.emb.DedupSim(), func(d *doc) bool { return d.m.NS == ns }); len(near) > 0 {
					merge(&m, s.docs[near[0].slot].m, now)
					res.Deduped = true
				}
			}
		}
		if m.ID == "" {
			m.ID = newID()
		}
	}
	if !s.emb.Local() {
		if vec == nil {
			v, err := s.emb.Embed([]string{m.Text})
			if err != nil {
				return res, err
			}
			vec = v[0]
		}
		m.Vec, m.Model = encodeVec(vec), s.emb.Name()
	}
	res.ID = m.ID
	return res, s.appendRecords([]record{{Memory: &m}})
}

// AddBatch stores many memories with one write. Exact duplicates (against the
// store and within the batch) are skipped.
func (s *Store) AddBatch(ms []Memory) (added, skipped int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return 0, 0, err
	}
	now := time.Now().Unix()
	seen := map[uint64]bool{}
	var out []*Memory
	for _, in := range ms {
		m := in
		m.Vec, m.Model = "", ""
		if normalizeMemory(&m) != nil {
			skipped++
			continue
		}
		h := textHash(m.NS, m.Text)
		if slot, ok := s.byHsh[h]; seen[h] || (ok && s.docs[slot].alive) {
			skipped++
			continue
		}
		seen[h] = true
		if m.ID == "" {
			m.ID = newID()
		}
		if m.Created == 0 {
			m.Created = now
		}
		out = append(out, &m)
	}
	if len(out) == 0 {
		return 0, skipped, nil
	}
	if !s.emb.Local() {
		texts := make([]string, len(out))
		for i, m := range out {
			texts[i] = m.Text
		}
		vecs, err := s.emb.Embed(texts)
		if err != nil {
			return 0, skipped, err
		}
		for i, m := range out {
			m.Vec, m.Model = encodeVec(vecs[i]), s.emb.Name()
		}
	}
	recs := make([]record, len(out))
	for i, m := range out {
		recs[i] = record{Memory: m}
	}
	return len(out), skipped, s.appendRecords(recs)
}

// resolve accepts a full id or a unique prefix of at least 4 characters.
func (s *Store) resolve(id string) (int32, error) {
	if slot, ok := s.byID[id]; ok {
		return slot, nil
	}
	if len(id) >= 4 {
		found := int32(-1)
		for k, slot := range s.byID {
			if strings.HasPrefix(k, id) {
				if found >= 0 {
					return -1, fmt.Errorf("id prefix %q is ambiguous", id)
				}
				found = slot
			}
		}
		if found >= 0 {
			return found, nil
		}
	}
	return -1, fmt.Errorf("no memory with id %q", id)
}

func public(m *Memory) *Memory {
	c := *m
	c.Vec = ""
	c.Tags = append([]string(nil), m.Tags...)
	return &c
}

func (s *Store) Get(id string) (*Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return nil, err
	}
	slot, err := s.resolve(id)
	if err != nil {
		return nil, err
	}
	return public(s.docs[slot].m), nil
}

// Delete removes memories by id or unique id prefix and returns the full ids removed.
func (s *Store) Delete(ids ...string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return nil, err
	}
	var recs []record
	var done []string
	for _, id := range ids {
		slot, err := s.resolve(id)
		if err != nil {
			return nil, err
		}
		full := s.docs[slot].m.ID
		recs = append(recs, record{Del: full})
		done = append(done, full)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	return done, s.appendRecords(recs)
}

func (s *Store) liveSorted() []*doc {
	var out []*doc
	for _, d := range s.docs {
		if d.alive {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].m.Created < out[j].m.Created })
	return out
}

// List returns the newest memories first, optionally filtered.
func (s *Store) List(ns, kind string, n int) ([]*Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return nil, err
	}
	q := Query{NS: ns}
	if kind != "" {
		q.Kinds = []string{strings.ToLower(kind)}
	}
	var out []*Memory
	for _, d := range s.docs {
		if s.matches(d, &q) {
			out = append(out, public(d.m))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return lastTouch(out[i]) > lastTouch(out[j]) })
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out, nil
}

func lastTouch(m *Memory) int64 { return max(m.Created, m.Updated) }

// Compact rewrites the log with only live memories.
func (s *Store) Compact() (before, after int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return 0, 0, err
	}
	before = s.offset
	err = s.compactLocked()
	return before, s.offset, err
}

// compactLocked rewrites the log from the in-memory index. The index already
// matches the new file exactly, so it is kept (no replay) and re-snapshotted.
func (s *Store) compactLocked() error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.refresh(); err != nil { // pick up anything written before we took the lock
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	crc := crc32.New(castagnoli)
	w := bufio.NewWriterSize(io.MultiWriter(f, crc), 1<<16)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	lines := 0
	for _, d := range s.liveSorted() {
		m := *d.m
		if !s.emb.Local() && d.vi >= 0 {
			m.Vec, m.Model = encodeVec(s.docVector(d)), s.emb.Name()
		}
		if err := enc.Encode(record{Memory: &m}); err != nil {
			f.Close()
			return err
		}
		lines++
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	for i := 0; ; i++ { // Windows: a reader may hold the file for a moment
		if err = os.Rename(tmp, s.path); err == nil || i == 50 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.offset, s.fi, s.crc, s.lines = fi.Size(), fi, crc.Sum32(), lines
	if len(s.docs) > s.live {
		s.rebuild()
	}
	if !s.opt.NoSnapshot && s.live >= snapMinDocs {
		_ = s.saveSnapshot()
	} else {
		os.Remove(filepath.Join(s.Dir, snapName))
	}
	return nil
}

// Reembed computes vectors for memories that have none for the current
// embedder (after switching models), then compacts so they are persisted.
func (s *Store) Reembed() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return 0, err
	}
	var todo []*doc
	for _, d := range s.docs {
		if d.alive && d.vi < 0 {
			todo = append(todo, d)
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	texts := make([]string, len(todo))
	for i, d := range todo {
		texts[i] = d.m.Text
	}
	vecs, err := s.emb.Embed(texts)
	if err != nil {
		return 0, err
	}
	for i, d := range todo {
		slot := s.byID[d.m.ID]
		if d.vi = s.addVector(vecs[i], slot); d.vi >= 0 {
			s.stale--
		}
		d.m.Vec, d.m.Model = "", s.emb.Name()
	}
	return len(todo), s.compactLocked()
}

type Stats struct {
	Memories     int            `json:"memories"`
	Namespaces   map[string]int `json:"namespaces"`
	Kinds        map[string]int `json:"kinds"`
	Terms        int            `json:"terms"`
	Entities     int            `json:"entities"`
	LogLines     int            `json:"log_lines"`
	FileBytes    int64          `json:"file_bytes"`
	Embedder     string         `json:"embedder"`
	StaleVectors int            `json:"stale_vectors"`
	BadLines     int            `json:"bad_lines"`
	Path         string         `json:"path"`
	LoadedFrom   string         `json:"loaded_from"`
	VectorBytes  int64          `json:"vector_bytes"`
}

func (s *Store) Stats() (Stats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return Stats{}, err
	}
	st := Stats{Memories: s.live, Namespaces: map[string]int{}, Kinds: map[string]int{},
		LogLines: s.lines, FileBytes: s.offset, Embedder: s.emb.Name(), StaleVectors: s.stale,
		BadLines: s.bad, Path: s.path, LoadedFrom: s.Snapshot,
		VectorBytes: int64(len(s.q8)) + 8*int64(len(s.tbits)) + 12*int64(len(s.scale))}
	for _, df := range s.df {
		if df > 0 {
			st.Terms++
		}
	}
	for _, df := range s.entDF {
		if df > 0 {
			st.Entities++
		}
	}
	for _, d := range s.docs {
		if d.alive {
			ns := d.m.NS
			if ns == "" {
				ns = "(global)"
			}
			st.Namespaces[ns]++
			k := d.m.Kind
			if k == "" {
				k = "(none)"
			}
			st.Kinds[k]++
		}
	}
	return st, nil
}

// All returns every live memory, oldest first (for export).
func (s *Store) All() ([]*Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return nil, err
	}
	var out []*Memory
	for _, d := range s.liveSorted() {
		out = append(out, public(d.m))
	}
	return out, nil
}
