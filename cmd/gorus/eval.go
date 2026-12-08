package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/chadixearth/gorus/internal/mem"
)

type evalDoc struct {
	ID   string   `json:"id"`
	Text string   `json:"text"`
	Kind string   `json:"kind"`
	Tags []string `json:"tags"`
}

type evalQuery struct {
	Q        string   `json:"q"`
	Relevant []string `json:"relevant"`
	Type     string   `json:"type"`
}

func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 16<<20)
	for n := 1; sc.Scan(); n++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

type metrics struct {
	n, none, noneEmpty   int
	r1, r5, mrr, noneTop float64
	tokens               int
	lat                  time.Duration
	byType               map[string]*metrics
}

func (m *metrics) row(name string) string {
	a := float64(max(1, m.n))
	none := "-"
	if m.none > 0 {
		none = fmt.Sprintf("%.2f %d/%d", m.noneTop/float64(m.none), m.noneEmpty, m.none)
	}
	return fmt.Sprintf("%-16s %4d  %5.1f%%  %5.1f%%  %6.3f  %10s  %8.0f  %8s", name, m.n, 100*m.r1/a, 100*m.r5/a, m.mrr/a, none,
		float64(m.tokens)/float64(max(1, m.n+m.none)), (m.lat / time.Duration(max(1, m.n+m.none))).Round(time.Microsecond))
}

type namedOpts struct {
	name string
	opt  mem.Options
}

func evalConfigs(ablate bool) []namedOpts {
	d := mem.DefaultOptions()
	out := []namedOpts{{"default", d}}
	if !ablate {
		return out
	}
	v := func(name string, f func(o *mem.Options)) {
		o := d
		f(&o)
		out = append(out, namedOpts{name, o})
	}
	v("no-query-idf", func(o *mem.Options) { o.NoQueryIDF = true })
	v("tag-weight-1", func(o *mem.Options) { o.TagWeight = 1 })
	v("tag-weight-3", func(o *mem.Options) { o.TagWeight = 3 })
	v("rrf-fusion", func(o *mem.Options) { o.RRF = true })
	v("lex-0.3", func(o *mem.Options) { o.LexWeight = 0.3 })
	v("lex-0.4", func(o *mem.Options) { o.LexWeight = 0.4 })
	v("lex-0.6", func(o *mem.Options) { o.LexWeight = 0.6 })
	v("lex-0.7", func(o *mem.Options) { o.LexWeight = 0.7 })
	v("bm25-only", func(o *mem.Options) { o.LexWeight = 1 })
	v("vector-only", func(o *mem.Options) { o.LexWeight = 0 })
	v("no-diversity", func(o *mem.Options) { o.Diversity = 0 })
	return out
}

// runEval measures retrieval quality on a labelled corpus: recall@1, recall@5
// (share of the relevant memories found in the top 5), MRR@10, and for
// queries with no answer the mean top score (lower is better).
func runEval(dataDir string, specs []string, ablate, verbose bool) error {
	corpus, err := readJSONL[evalDoc](filepath.Join(dataDir, "corpus.jsonl"))
	if err != nil {
		return err
	}
	queries, err := readJSONL[evalQuery](filepath.Join(dataDir, "queries.jsonl"))
	if err != nil {
		return err
	}
	fmt.Printf("corpus %d memories, %d queries\n", len(corpus), len(queries))
	for _, spec := range specs {
		emb, err := embedderFor(spec)
		if err != nil {
			return err
		}
		fmt.Printf("\n== embedder %s (%s)\n", spec, emb.Name())
		if err := evalEmbedder(corpus, queries, emb, ablate, verbose); err != nil {
			return err
		}
	}
	return nil
}

func evalEmbedder(corpus []evalDoc, queries []evalQuery, emb mem.Embedder, ablate, verbose bool) error {
	fmt.Printf("%-16s %4s  %6s  %6s  %6s  %10s  %8s  %8s\n", "config", "n", "R@1", "R@5", "MRR@10", "none-top", "tokens/q", "time/q")
	var first *metrics
	for _, c := range evalConfigs(ablate) {
		m, misses, err := evalOne(corpus, queries, emb, c.opt)
		if err != nil {
			return err
		}
		fmt.Println(m.row(c.name))
		if first == nil {
			first = m
			if verbose {
				defer func() {
					fmt.Println("\nmisses of the default config (relevant not in top 5):")
					for _, s := range misses {
						fmt.Println("  " + s)
					}
				}()
			}
		}
	}
	types := make([]string, 0, len(first.byType))
	for t := range first.byType {
		types = append(types, t)
	}
	sort.Strings(types)
	fmt.Println("\ndefault config by query type:")
	for _, t := range types {
		fmt.Println(first.byType[t].row(t))
	}
	return nil
}

func evalOne(corpus []evalDoc, queries []evalQuery, emb mem.Embedder, opt mem.Options) (*metrics, []string, error) {
	dir, err := os.MkdirTemp("", "gorus-eval-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	st, err := mem.OpenWith(dir, emb, opt)
	if err != nil {
		return nil, nil, err
	}
	ts := time.Now().Unix() // one timestamp for all: recency must not decide
	ms := make([]mem.Memory, len(corpus))
	for i, c := range corpus {
		ms[i] = mem.Memory{ID: c.ID, Text: c.Text, Kind: c.Kind, Tags: c.Tags, Created: ts}
	}
	if _, skipped, err := st.AddBatch(ms); err != nil {
		return nil, nil, err
	} else if skipped > 0 {
		fmt.Fprintf(os.Stderr, "warning: %d corpus entries skipped as duplicates\n", skipped)
	}
	total := &metrics{byType: map[string]*metrics{}}
	var misses []string
	for _, q := range queries {
		t := time.Now()
		hits, err := st.Search(mem.Query{Text: q.Q, K: 10})
		lat := time.Since(t)
		if err != nil {
			return nil, nil, err
		}
		bt := total.byType[q.Type]
		if bt == nil {
			bt = &metrics{}
			total.byType[q.Type] = bt
		}
		top5 := hits[:min(5, len(hits))]
		tok := len(mem.RenderQuery(top5, q.Q, 0, 700)) / 4
		for _, m := range []*metrics{total, bt} {
			m.lat += lat
			m.tokens += tok
		}
		if len(q.Relevant) == 0 {
			top := 0.0
			if len(hits) > 0 {
				top = hits[0].Score
			}
			for _, m := range []*metrics{total, bt} {
				m.none++
				m.noneTop += top
				if len(hits) == 0 {
					m.noneEmpty++
				}
			}
			continue
		}
		var r1, r5, rr float64
		found := 0
		for i, h := range hits {
			if !slices.Contains(q.Relevant, h.M.ID) {
				continue
			}
			if i == 0 {
				r1 = 1
			}
			if i < 5 {
				found++
			}
			if rr == 0 {
				rr = 1 / float64(i+1)
			}
		}
		r5 = float64(found) / float64(len(q.Relevant))
		if r5 < 1 {
			var got []string
			for _, h := range top5 {
				got = append(got, h.M.ID)
			}
			misses = append(misses, fmt.Sprintf("[%s] %q want %v got %v", q.Type, q.Q, q.Relevant, got))
		}
		for _, m := range []*metrics{total, bt} {
			m.n++
			m.r1 += r1
			m.r5 += r5
			m.mrr += rr
		}
	}
	return total, misses, nil
}
