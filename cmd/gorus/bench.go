package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/chadixearth/gorus/internal/mem"
)

var benchWords = strings.Fields(`auth token session cookie jwt oauth refresh rotate expiry login logout
password hash bcrypt argon salt database postgres mysql sqlite redis cache invalidate ttl index query
migration schema column table foreign key constraint transaction deadlock retry backoff timeout queue
worker cron job scheduler webhook stripe payment invoice refund subscription billing tenant isolation
rbac permission role admin upload storage bucket s3 cdn image resize thumbnail video encode ffmpeg
deploy vercel docker kubernetes helm ingress nginx tls certificate dns domain rollback canary feature
flag config env secret vault logging tracing metrics alert latency p99 throughput memory leak profile
react nextjs router server component hydration suspense streaming tailwind css layout grid modal form
validation zod schema error boundary toast accessibility keyboard focus contrast test vitest playwright
mock fixture snapshot ci github action lint typecheck build bundle chunk lazy prefetch websocket sse
graphql rest pagination cursor offset rate limit throttle debounce search embedding vector rerank chunk
prompt agent tool mcp context window budget compaction summary recall decision lesson pattern incident`)

func bench(n, q int) error {
	dir, err := os.MkdirTemp("", "gorus-bench-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	r := rand.New(rand.NewPCG(42, 7))
	ms := make([]mem.Memory, n)
	for i := range ms {
		words := make([]string, 10+r.IntN(16))
		for j := range words {
			words[j] = benchWords[r.IntN(len(benchWords))]
		}
		words = append(words, fmt.Sprintf("svc_%d", i%997), fmt.Sprintf("ticket%d", i))
		ms[i] = mem.Memory{Text: strings.Join(words, " "), Kind: []string{"decision", "lesson", "pattern", "fact"}[i%4],
			Tags: []string{benchWords[r.IntN(len(benchWords))]}, NS: fmt.Sprintf("proj%d", i%5)}
	}

	st, err := mem.Open(dir, mem.NewHash(hashDim()))
	if err != nil {
		return err
	}
	t := time.Now()
	added, _, err := st.AddBatch(ms)
	if err != nil {
		return err
	}
	bulk := time.Since(t)

	noSnap := mem.DefaultOptions()
	noSnap.NoSnapshot = true
	t = time.Now()
	if _, err := mem.OpenWith(dir, mem.NewHash(hashDim()), noSnap); err != nil {
		return err
	}
	cold := time.Since(t)
	if _, err := mem.Open(dir, mem.NewHash(hashDim())); err != nil { // replays and writes index.snap
		return err
	}
	t = time.Now()
	st2, err := mem.Open(dir, mem.NewHash(hashDim()))
	if err != nil {
		return err
	}
	warm := time.Since(t)
	exactOpt := mem.DefaultOptions()
	exactOpt.ExactVectors = true
	exact, err := mem.OpenWith(dir, mem.NewHash(hashDim()), exactOpt)
	if err != nil {
		return err
	}
	stats, _ := st2.Stats()

	// queries: a few words from a random memory; did it come back in the top 5?
	// The same queries also run on an exact-scan store to check the two-stage
	// vector search returns the same top 5.
	lat := make([]time.Duration, q)
	latExact := make([]time.Duration, q)
	found, agree := 0, 0.0
	for i := 0; i < q; i++ {
		target := r.IntN(n)
		words := strings.Fields(ms[target].Text)
		pick := make([]string, 0, 5)
		for len(pick) < 4 {
			pick = append(pick, words[r.IntN(len(words)-2)])
		}
		pick = append(pick, words[len(words)-1]) // the unique ticket id
		query := mem.Query{Text: strings.Join(pick, " "), K: 5, Expand: 2}
		t = time.Now()
		hits, err := st2.Search(query)
		lat[i] = time.Since(t)
		if err != nil {
			return err
		}
		t = time.Now()
		ehits, err := exact.Search(query)
		latExact[i] = time.Since(t)
		if err != nil {
			return err
		}
		top := hits[:min(5, len(hits))]
		for _, h := range top {
			if h.M.Text == ms[target].Text {
				found++
				break
			}
		}
		same := 0
		for _, h := range top {
			for _, e := range ehits[:min(5, len(ehits))] {
				if e.M.ID == h.M.ID {
					same++
				}
			}
		}
		agree += float64(same) / float64(max(1, len(top)))
	}

	// single adds with dedup check (the MCP memory_store path)
	const singles = 200
	t = time.Now()
	for i := 0; i < singles; i++ {
		if _, err := st2.Add(mem.Memory{Text: fmt.Sprintf("single add %d about %s and %s", i, benchWords[i%len(benchWords)], benchWords[(i*7)%len(benchWords)])}, true); err != nil {
			return err
		}
	}
	single := time.Since(t) / singles

	pct := func(l []time.Duration, p float64) time.Duration {
		l = append([]time.Duration(nil), l...)
		sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
		return l[min(len(l)-1, int(p*float64(len(l))))].Round(time.Microsecond)
	}
	fmt.Printf("memories      %d (%s on disk, %d terms, %d entities, vectors %s in RAM)\n", added, human(stats.FileBytes), stats.Terms, stats.Entities, human(stats.VectorBytes))
	fmt.Printf("bulk insert   %s  (%.0f memories/s)\n", bulk.Round(time.Millisecond), float64(added)/bulk.Seconds())
	fmt.Printf("load (log)    %s  (replay + full index build)\n", cold.Round(time.Millisecond))
	fmt.Printf("load (snap)   %s  (index.snap + CRC check of the log)\n", warm.Round(time.Millisecond))
	fmt.Printf("single add    %s  (with dedup check)\n", single.Round(time.Microsecond))
	fmt.Printf("search        p50 %s  p95 %s  p99 %s  (two-stage vectors, k=5, expand=2)\n", pct(lat, .5), pct(lat, .95), pct(lat, .99))
	fmt.Printf("search exact  p50 %s  p95 %s  p99 %s  (every vector scanned)\n", pct(latExact, .5), pct(latExact, .95), pct(latExact, .99))
	fmt.Printf("agreement     %.1f%%  (top-5 overlap, two-stage vs exact)\n", 100*agree/float64(q))
	fmt.Printf("recall@5      %.1f%%  (query = 4 random words + id from one memory)\n", 100*float64(found)/float64(q))
	return nil
}
