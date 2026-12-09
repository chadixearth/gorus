package mem

import (
	"fmt"
	"math"
	"math/bits"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Query struct {
	Text   string
	NS     string   // "" or "*" = every namespace; otherwise that namespace plus global
	K      int      // results wanted (default 5)
	Kinds  []string // any of
	Tags   []string // all of
	Expand int      // extra graph neighbours to append
	// History includes memories a newer one replaced (see Memory.By), which
	// are skipped by default.
	History bool
}

type Hit struct {
	M     *Memory `json:"memory"`
	Score float64 `json:"score"`           // 0..1, fused relevance
	Via   string  `json:"via,omitempty"`   // why a graph/related hit was included
	Sim   float64 `json:"sim,omitempty"`   // raw cosine similarity to the query
	Cov   float64 `json:"cov,omitempty"`   // share of the query's IDF weight this memory contains
	Match float64 `json:"match,omitempty"` // query words it contains, weighted by rarity: 1 = one word that 1 in 200 memories has
}

const (
	bm25K1     = 1.2
	bm25B      = 0.75
	rrfK       = 60.0
	rrfNorm    = 2 / (rrfK + 1) // best possible RRF score (rank 1 in both lists)
	rerankMin  = 256            // candidates the prefilter hands to the exact rerank...
	rerankFrac = 100            // ...or 1% of the vectors, whichever is more (sign bits blur near-ties in big stores)
	maxResults = 1000           // cap on K and Expand: a caller-supplied size must not overflow or exhaust memory
)

type scored struct {
	slot int32
	s    float64
}

func sortScored(x []scored) {
	sort.Slice(x, func(i, j int) bool {
		if x[i].s != x[j].s {
			return x[i].s > x[j].s
		}
		return x[i].slot < x[j].slot
	})
}

// topk keeps the k best items seen so far in a min-heap (worst at the root),
// so selecting from n candidates costs O(n log k) instead of a full sort.
type topk struct {
	k int
	h []scored
}

func worse(a, b scored) bool {
	if a.s != b.s {
		return a.s < b.s
	}
	return a.slot > b.slot
}

func (t *topk) push(x scored) {
	h := t.h
	if len(h) < t.k {
		h = append(h, x)
		for i := len(h) - 1; i > 0; {
			p := (i - 1) / 2
			if !worse(h[i], h[p]) {
				break
			}
			h[i], h[p] = h[p], h[i]
			i = p
		}
		t.h = h
		return
	}
	if t.k == 0 || !worse(h[0], x) {
		return
	}
	h[0] = x
	for i := 0; ; {
		l, r, m := 2*i+1, 2*i+2, i
		if l < len(h) && worse(h[l], h[m]) {
			m = l
		}
		if r < len(h) && worse(h[r], h[m]) {
			m = r
		}
		if m == i {
			break
		}
		h[i], h[m] = h[m], h[i]
		i = m
	}
}

// sorted returns the kept items best first; the heap is consumed.
func (t *topk) sorted() []scored { sortScored(t.h); return t.h }

func topN(m map[int32]float64, n int) []scored {
	t := topk{k: n}
	for k, v := range m {
		t.push(scored{k, v})
	}
	return t.sorted()
}

// parallelTop runs fn over 0..n-1, split across cores for large n, and merges
// the per-worker top-k heaps.
func parallelTop(n, k int, fn func(i int, t *topk)) []scored {
	workers := 1
	if n >= 8192 {
		workers = max(1, min(runtime.GOMAXPROCS(0), n/4096))
	}
	parts := make([]topk, workers)
	chunk := (n + workers - 1) / workers
	var wg sync.WaitGroup
	for w := range workers {
		lo, hi := w*chunk, min((w+1)*chunk, n)
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := topk{k: k}
			for i := lo; i < hi; i++ {
				fn(i, &t)
			}
			parts[w] = t
		}()
	}
	wg.Wait()
	all := topk{k: k}
	for _, p := range parts {
		for _, x := range p.h {
			all.push(x)
		}
	}
	return all.sorted()
}

func (s *Store) matches(d *doc, q *Query) bool {
	if !d.alive || (d.m.Outdated() && !q.History) {
		return false
	}
	if q.NS != "" && q.NS != "*" && d.m.NS != "" && d.m.NS != q.NS {
		return false
	}
	if len(q.Kinds) > 0 && !slices.Contains(q.Kinds, d.m.Kind) {
		return false
	}
	for _, t := range q.Tags {
		if !slices.Contains(d.m.Tags, t) {
			return false
		}
	}
	return true
}

// bm25 scores into a dense per-slot buffer (reused across queries; the store
// mutex is held) instead of a map: no hashing or allocation per posting.
//
// It also returns, per candidate, its coverage (the share of the query's total
// IDF weight, unknown words counting at maximum IDF, that the document
// contains) and its match (the IDF it contains in units of a word that 1 in
// 200 memories has). Both are absolute, unlike BM25: coverage tells a
// paraphrase from a keyword hit, and match stays meaningful for a long query
// such as a whole prompt, where every memory covers only a small share.
func (s *Store) bm25(qt []string, q *Query, limit int) ([]scored, map[int32]lexMatch) {
	if s.live == 0 {
		return nil, nil
	}
	if len(s.scoreBuf) < len(s.docs) {
		s.scoreBuf = make([]float64, len(s.docs)+len(s.docs)/4)
		s.covBuf = make([]float64, len(s.scoreBuf))
	}
	buf, cov := s.scoreBuf, s.covBuf
	totalIDF := 0.0
	var touched []int32
	n := float64(s.live)
	avg := float64(s.sumDL) / n
	if avg == 0 {
		avg = 1
	}
	seen := map[string]bool{}
	for _, t := range qt {
		if seen[t] {
			continue
		}
		seen[t] = true
		id, ok := s.termID[t]
		if !ok || s.df[id] <= 0 {
			totalIDF += math.Log(1 + (n+0.5)/0.5)
			continue
		}
		df := float64(s.df[id])
		idf := math.Log(1 + (n-df+0.5)/(df+0.5))
		totalIDF += idf
		for _, p := range s.post[id] {
			v := buf[p.slot]
			if v < 0 { // already rejected by the filter
				continue
			}
			d := s.docs[p.slot]
			if v == 0 {
				touched = append(touched, p.slot)
				if !s.matches(d, q) {
					buf[p.slot] = -1
					continue
				}
			}
			tf := float64(p.tf)
			buf[p.slot] += idf * tf * (bm25K1 + 1) / (tf + bm25K1*(1-bm25B+bm25B*float64(d.dl)/avg))
			cov[p.slot] += idf
		}
	}
	top := topk{k: limit}
	for _, slot := range touched {
		if buf[slot] > 0 {
			top.push(scored{slot, buf[slot]})
		}
	}
	res := top.sorted()
	// The unit of match is the IDF of a word that 1 in 200 memories has (one
	// memory, in a store of up to 200): a fixed share rather than "one memory"
	// so a big store does not make every word look common.
	d := max(1, n/200)
	rare := math.Log(1 + (n-d+0.5)/(d+0.5))
	lm := make(map[int32]lexMatch, len(res))
	for _, x := range res {
		lm[x.slot] = lexMatch{cov: cov[x.slot] / totalIDF, match: cov[x.slot] / rare}
	}
	for _, slot := range touched {
		buf[slot], cov[slot] = 0, 0
	}
	return res, lm
}

type lexMatch struct{ cov, match float64 }

// queryVector embeds the query. With the hashing embedder each query token's
// features are scaled by its IDF in this store, so a rare word ("pgbouncer")
// steers the vector more than a common one ("config"). Documents stay
// unweighted; only the query side changes, so nothing needs re-indexing.
func (s *Store) queryVector(text string) ([]float32, error) {
	h, ok := s.emb.(*HashEmbedder)
	if !ok {
		return s.embedOne(text)
	}
	toks := Tokens(text)
	if s.opt.NoQueryIDF || s.live == 0 {
		return h.VectorTokens(toks, nil), nil
	}
	n := float64(s.live)
	w := make([]float32, len(toks))
	for i, t := range toks {
		df := 0.0
		if id, ok := s.termID[t]; ok {
			df = float64(max(0, s.df[id]))
		}
		w[i] = float32(math.Log(1 + n/(df+1)))
	}
	return h.VectorTokens(toks, w), nil
}

// vectorTop returns the best documents by cosine similarity, as doc slots.
//
// Small stores are scanned exactly over int8 vectors. Larger ones use two
// stages: a ternary-quantized prefilter (signs of the significant dimensions,
// compared 64 at a time with AND + popcount, 16x less memory traffic than
// float32) keeps the best few hundred candidates, then those are rescored
// exactly. Exact rescoring makes the final order the same as a full scan
// whenever the true top results survive the prefilter.
func (s *Store) vectorTop(qv []float32, limit int, minSim float32, keep func(*doc) bool) []scored {
	nv := len(s.vslot)
	if nv == 0 || len(qv) != s.dim || limit <= 0 {
		return nil
	}
	accept := func(vi int) bool {
		d := s.docs[s.vslot[vi]]
		return d.alive && d.vi == int32(vi) && keep(d)
	}
	r := max(limit*8, rerankMin, nv/rerankFrac)
	if s.opt.ExactVectors || nv <= 2*r {
		return parallelTop(nv, limit, func(vi int, t *topk) {
			if !accept(vi) {
				return
			}
			if sim := dotQ(qv, s.rowVec(int32(vi)), s.scale[vi]); sim >= minSim {
				t.push(scored{s.vslot[vi], float64(sim)})
			}
		})
	}
	w := s.words
	planes := queryPlanes(qv, w)
	cands := parallelTop(nv, r, func(vi int, t *topk) {
		row := s.tbits[vi*2*w : (vi+1)*2*w]
		acc := 0
		for j := 0; j < w; j++ {
			dp, dn := row[j], row[w+j]
			for b := 0; b < queryBits; b++ {
				qp, qn := planes[(2*b)*w+j], planes[(2*b+1)*w+j]
				acc += (bits.OnesCount64(qp&dp|qn&dn) - bits.OnesCount64(qp&dn|qn&dp)) << b
			}
		}
		if acc <= 0 || !accept(vi) {
			return
		}
		t.push(scored{int32(vi), float64(acc) * float64(s.invNorm[vi])})
	})
	top := topk{k: limit}
	for _, c := range cands {
		if sim := dotQ(qv, s.rowVec(c.slot), s.scale[c.slot]); sim >= minSim {
			top.push(scored{s.vslot[c.slot], float64(sim)})
		}
	}
	return top.sorted()
}

// queryBits is the query precision in the prefilter. Documents are stored as
// sign bits only; the query keeps 4-bit magnitudes split into bit-planes, so
// the prefilter computes sum(q_i * sign(d_i)) exactly up to 4-bit rounding
// with 2 popcounts per plane per 64 dimensions (asymmetric quantization: the
// query is computed once, so it can afford precision the corpus cannot).
const queryBits = 4

// queryPlanes returns, per bit b: positive-plane words then negative-plane words.
func queryPlanes(qv []float32, w int) []uint64 {
	var maxAbs float32
	for _, x := range qv {
		maxAbs = max(maxAbs, float32(math.Abs(float64(x))))
	}
	planes := make([]uint64, queryBits*2*w)
	if maxAbs == 0 {
		return planes
	}
	top := float64(int(1)<<queryBits - 1)
	for i, x := range qv {
		m := int(math.Round(math.Abs(float64(x)) / float64(maxAbs) * top))
		sign := 0
		if x < 0 {
			sign = 1
		}
		for b := 0; b < queryBits; b++ {
			if m>>b&1 == 1 {
				planes[(2*b+sign)*w+i>>6] |= 1 << (i & 63)
			}
		}
	}
	return planes
}

// boost gently favours recent and important memories; relevance still dominates.
func boost(m *Memory, now int64) float64 {
	age := float64(now-lastTouch(m)) / 86400
	if age < 0 {
		age = 0
	}
	f := 1 + 0.2*math.Exp(-age/45)
	if m.Importance > 0 {
		f *= 1 + 0.08*float64(m.Importance-3)
	}
	return f
}

// fuse combines the lexical and vector rankings into one 0..1 score.
//
// Default is relative score fusion: each list is scaled by its best score and
// the two are mixed by LexWeight. Unlike rank-only fusion (RRF) it keeps how
// decisive a match is, so a rare exact term (an id, an error code) is not
// outvoted by documents that are merely decent on both signals.
func (s *Store) fuse(lex, vec []scored) map[int32]float64 {
	fused := map[int32]float64{}
	if s.opt.RRF {
		for _, list := range [][]scored{lex, vec} {
			for r, x := range list {
				fused[x.slot] += 1 / (rrfK + float64(r+1)) / rrfNorm
			}
		}
		return fused
	}
	lw := s.opt.LexWeight
	if len(lex) > 0 && lw > 0 {
		top := lex[0].s
		for _, x := range lex {
			fused[x.slot] += lw * x.s / top
		}
	}
	if len(vec) > 0 && lw < 1 {
		top := vec[0].s
		for _, x := range vec {
			fused[x.slot] += (1 - lw) * x.s / top
		}
	}
	return fused
}

// diversify keeps the ranking but skips a result that is nearly the same text
// as one already kept: the reader gets k different facts for the same tokens.
func (s *Store) diversify(ranked []scored, k int) []scored {
	if s.opt.Diversity <= 0 {
		return ranked[:min(k, len(ranked))]
	}
	var out []scored
	var kept [][]float32
	for _, x := range ranked {
		if v := s.docVector(s.docs[x.slot]); v != nil {
			dup := false
			for _, kv := range kept {
				if dot(kv, v) >= s.opt.Diversity {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			kept = append(kept, v)
		}
		out = append(out, x)
		if len(out) == k {
			break
		}
	}
	return out
}

// Search runs hybrid retrieval: BM25 and vector similarity are fused,
// re-weighted by recency/importance, de-duplicated, then optionally widened
// with entity-graph neighbours of the top hits.
func (s *Store) Search(q Query) ([]Hit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return nil, err
	}
	if q.K <= 0 {
		q.K = 5
	}
	q.K, q.Expand = min(q.K, maxResults), max(0, min(q.Expand, maxResults))
	for i := range q.Kinds {
		q.Kinds[i] = strings.ToLower(q.Kinds[i])
	}
	q.Tags = normTags(q.Tags)
	pool := max(q.K*4, 40)

	lexRank, lex := s.bm25(Tokens(q.Text), &q, pool)
	qv, err := s.queryVector(q.Text)
	if err != nil {
		return nil, fmt.Errorf("embedding the query: %w", err)
	}
	vecRank := s.vectorTop(qv, pool, s.emb.MinSim(), func(d *doc) bool { return s.matches(d, &q) })

	sim := make(map[int32]float64, len(vecRank))
	for _, x := range vecRank {
		sim[x.slot] = x.s
	}
	fused := s.fuse(lexRank, vecRank)
	now := time.Now().Unix()
	for slot := range fused {
		fused[slot] *= boost(s.docs[slot].m, now)
	}
	res := s.diversify(topN(fused, q.K*3), q.K)
	hits := make([]Hit, 0, len(res)+q.Expand)
	for _, x := range res {
		lm := lex[x.slot]
		hits = append(hits, Hit{M: public(s.docs[x.slot].m), Score: math.Min(1, x.s), Sim: sim[x.slot], Cov: lm.cov, Match: lm.match})
	}
	if q.Expand > 0 && len(res) > 0 {
		hits = append(hits, s.expand(res, &q)...)
	}
	return hits, nil
}

// expand adds memories that share rare entities (identifiers, tags, names)
// with the top hits: one hop of spreading activation over the entity graph.
func (s *Store) expand(res []scored, q *Query) []Hit {
	in := map[int32]bool{}
	for _, r := range res {
		in[r.slot] = true
	}
	maxDF := max(3, s.live/20)
	type nb struct {
		s, best float64
		via     uint32
	}
	nbs := map[int32]*nb{}
	for _, r := range res {
		for _, e := range s.docs[r.slot].ents {
			df := int(s.entDF[e])
			if df < 2 || df > maxDF {
				continue
			}
			w := math.Log(1+float64(s.live)/float64(df)) * r.s
			for _, slot := range s.entSlots[e] {
				if in[slot] || !s.matches(s.docs[slot], q) {
					continue
				}
				x := nbs[slot]
				if x == nil {
					x = &nb{}
					nbs[slot] = x
				}
				x.s += w
				if w > x.best {
					x.best, x.via = w, e
				}
			}
		}
	}
	flat := map[int32]float64{}
	for k, v := range nbs {
		flat[k] = v.s
	}
	floor := math.Min(1, res[len(res)-1].s) * 0.5
	var out []Hit
	for _, x := range topN(flat, q.Expand) {
		out = append(out, Hit{M: public(s.docs[x.slot].m), Score: floor, Via: "linked by " + s.entName[nbs[x.slot].via]})
	}
	return out
}

// Related finds memories connected to one memory by shared entities and by
// vector similarity. ns limits the answer like Query.NS does: that namespace
// plus global memories, or every namespace for "" and "*".
func (s *Store) Related(id, ns string, k int) ([]Hit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refresh(); err != nil {
		return nil, err
	}
	slot, err := s.resolve(id)
	if err != nil {
		return nil, err
	}
	if k <= 0 {
		k = 5
	}
	k = min(k, maxResults)
	d := s.docs[slot]
	q := Query{NS: ns}
	pool := max(k*4, 40)
	var vecRank []scored
	if v := s.docVector(d); v != nil {
		vecRank = s.vectorTop(v, pool, s.emb.MinSim(), func(o *doc) bool { return o != d && s.matches(o, &q) })
	}
	ent := map[int32]float64{}
	via := map[int32]uint32{}
	best := map[int32]float64{}
	for _, e := range d.ents {
		df := int(s.entDF[e])
		if df < 2 {
			continue
		}
		w := math.Log(1 + float64(s.live)/float64(df))
		for _, o := range s.entSlots[e] {
			if o == slot || !s.matches(s.docs[o], &q) {
				continue
			}
			ent[o] += w
			if w > best[o] {
				best[o], via[o] = w, e
			}
		}
	}
	fused := map[int32]float64{}
	for r, x := range topN(ent, pool) {
		fused[x.slot] += 1 / (rrfK + float64(r+1))
	}
	for r, x := range vecRank {
		fused[x.slot] += 1 / (rrfK + float64(r+1))
	}
	var hits []Hit
	for _, x := range topN(fused, k) {
		v := "similar text"
		if e, ok := via[x.slot]; ok {
			v = "linked by " + s.entName[e]
		}
		hits = append(hits, Hit{M: public(s.docs[x.slot].m), Score: math.Min(1, x.s/rrfNorm), Via: v})
	}
	return hits, nil
}

// Render formats hits compactly for an LLM context window. budget is an
// approximate token cap (4 chars per token); maxChars caps each memory.
func Render(hits []Hit, budget, maxChars int) string { return RenderQuery(hits, "", budget, maxChars) }

// RenderQuery is Render that, for memories longer than maxChars, keeps the
// sentences that contain query terms instead of just the beginning.
func RenderQuery(hits []Hit, query string, budget, maxChars int) string {
	qset := map[string]bool{}
	for _, t := range Tokens(query) {
		qset[t] = true
	}
	var b strings.Builder
	limit := budget * 4
	for i, h := range hits {
		m := h.M
		var e strings.Builder
		fmt.Fprintf(&e, "[%s]", m.ID)
		if m.Kind != "" {
			e.WriteString(" " + m.Kind)
		}
		if m.NS != "" {
			e.WriteString(" @" + m.NS)
		}
		for _, t := range m.Tags {
			e.WriteString(" #" + t)
		}
		fmt.Fprintf(&e, " · %s · %.2f", time.Unix(lastTouch(m), 0).Format("2006-01-02"), h.Score)
		if m.Outdated() {
			e.WriteString(" · outdated, replaced by " + m.By)
		}
		if h.Via != "" {
			e.WriteString(" · " + h.Via)
		}
		e.WriteString("\n" + focus(m.Text, qset, maxChars) + "\n")
		entry := e.String()
		if limit > 0 && b.Len()+len(entry) > limit {
			if i == 0 {
				b.WriteString(clip(entry, limit) + "\n")
			} else {
				fmt.Fprintf(&b, "… %d more (raise budget)\n", len(hits)-i)
			}
			break
		}
		b.WriteString(entry)
	}
	return strings.TrimRight(b.String(), "\n")
}

// splitSentences splits text into sentences and semicolon clauses: memories are
// often one dense line of facts joined by "; ", and focus picks among these.
func splitSentences(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		c := text[i]
		end := c == '\n' || ((c == '.' || c == '!' || c == '?' || c == ';') && (i+1 == len(text) || text[i+1] == ' ' || text[i+1] == '\n'))
		if end {
			if s := strings.TrimSpace(text[start : i+1]); s != "" {
				out = append(out, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(text[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// focus shortens text to about n chars by keeping the sentences and clauses
// with the most query terms, in their original order, with "…" marking what
// was cut.
func focus(text string, qset map[string]bool, n int) string {
	if n <= 0 || len(text) <= n {
		return text
	}
	if len(qset) == 0 {
		return clip(text, n)
	}
	sents := splitSentences(text)
	type sc struct{ i, hits int }
	var ranked []sc
	for i, st := range sents {
		h := 0
		for _, t := range Tokens(st) {
			if qset[t] {
				h++
			}
		}
		if h > 0 {
			ranked = append(ranked, sc{i, h})
		}
	}
	if len(ranked) == 0 {
		return clip(text, n)
	}
	sort.SliceStable(ranked, func(a, b int) bool { return ranked[a].hits > ranked[b].hits })
	pick := map[int]bool{}
	total := 0
	for _, x := range ranked {
		l := len(sents[x.i]) + 3
		if total+l > n && total > 0 {
			continue
		}
		pick[x.i] = true
		total += l
	}
	var b strings.Builder
	prev := -1
	for i, st := range sents {
		if !pick[i] {
			continue
		}
		if i != prev+1 {
			b.WriteString("… ")
		} else if prev >= 0 {
			b.WriteString(" ")
		}
		b.WriteString(st)
		prev = i
	}
	if prev != len(sents)-1 {
		b.WriteString(" …")
	}
	return clip(b.String(), n+8)
}

func clip(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}
