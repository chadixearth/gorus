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
	return evalRecall(corpus, queries, emb)
}

// evalStore loads the corpus into a store in a temporary folder; the caller
// runs cleanup when done.
func evalStore(corpus []evalDoc, emb mem.Embedder, opt mem.Options) (st *mem.Store, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "gorus-eval-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	if st, err = mem.OpenWith(dir, emb, opt); err != nil {
		cleanup()
		return nil, nil, err
	}
	ts := time.Now().Unix() // one timestamp for all: recency must not decide
	ms := make([]mem.Memory, len(corpus))
	for i, c := range corpus {
		ms[i] = mem.Memory{ID: c.ID, Text: c.Text, Kind: c.Kind, Tags: c.Tags, Created: ts}
	}
	if _, skipped, err := st.AddBatch(ms); err != nil {
		cleanup()
		return nil, nil, err
	} else if skipped > 0 {
		fmt.Fprintf(os.Stderr, "warning: %d corpus entries skipped as duplicates\n", skipped)
	}
	return st, cleanup, nil
}

// recallStyles wrap each eval query the way people write prompts, from a bare
// query to a chatty request, to measure what gorus hook adds to a prompt.
var recallStyles = []struct{ name, tpl string }{
	{"bare query", "%s"},
	{"sentence", "can you check: %s? I want to be sure before I change anything."},
	{"chatty request", "I'm picking up the task where we left off. %s. Read the relevant code, make the fix, and run the tests when you're done."},
}

// offTopicPrompts have no answer in the eval corpus. With the eval's
// no-answer queries they make the "unrelated" column: the share of prompts
// that would get a memory they should not.
var offTopicPrompts = []string{
	"yes", "continue", "ok do it", "thanks, that works", "run the tests again", "commit this",
	"explain what this function does", "rename this variable to something clearer",
	"make the header sticky and add a shadow", "convert this list to a table", "write a haiku about autumn",
	"what's the difference between a list and a tuple in python", "center this div horizontally",
	"add type hints to these functions", "the font looks too small on narrow screens, bump it to 16px",
	"translate the README intro to Spanish", "sort the imports", "why does my regex not match the second line",
	"replace the for loop with a list comprehension", "draw an ascii diagram of the components",
	"summarize the last three commits", "add a dark mode toggle to the settings page", "fix the typo in the footer",
	"how do I undo the last git commit", "make the chart legend smaller", "generate 10 fake user names for the demo",
	"split this long function into smaller ones", "add a loading spinner while the image loads",
	"what does O(n log n) mean", "write a bash one-liner to count lines in all .py files",
	"the modal closes when I click inside it, fix that", "bump the version to 1.2.0 in package.json",
	"add alt text to the images", "use flexbox instead of floats here", "explain this stack trace",
	"format this JSON", "add a unit test for the date formatter", "make the error message friendlier",
	"remove the unused imports", "rewrite this paragraph to be shorter",
}

// evalRecall measures Store.Recall as gorus hook runs it (top 3, default
// floor): kept = prompts that get at least one relevant memory, prec = share
// of added memories that are relevant, unrelated = off-topic and no-answer
// prompts that get anything at all.
func evalRecall(corpus []evalDoc, queries []evalQuery, emb mem.Embedder) error {
	st, cleanup, err := evalStore(corpus, emb, mem.DefaultOptions())
	if err != nil {
		return err
	}
	defer cleanup()
	fmt.Printf("\nauto-recall (gorus hook, top 3, floor %.1f):\n", mem.RecallFloor)
	fmt.Printf("%-16s %6s  %6s  %10s\n", "prompt style", "kept", "prec", "unrelated")
	for _, style := range recallStyles {
		var answerable, kept, added, relevant, unrelated, noisy int
		recall := func(p string) ([]mem.Hit, error) { return st.Recall(p, mem.Query{K: 3}, mem.RecallFloor) }
		for _, q := range queries {
			hits, err := recall(fmt.Sprintf(style.tpl, q.Q))
			if err != nil {
				return err
			}
			if len(q.Relevant) == 0 {
				unrelated++
				if len(hits) > 0 {
					noisy++
				}
				continue
			}
			answerable++
			got := false
			for _, h := range hits {
				added++
				if slices.Contains(q.Relevant, h.M.ID) {
					relevant++
					got = true
				}
			}
			if got {
				kept++
			}
		}
		for _, p := range offTopicPrompts {
			hits, err := recall(p)
			if err != nil {
				return err
			}
			unrelated++
			if len(hits) > 0 {
				noisy++
			}
		}
		fmt.Printf("%-16s %5.1f%%  %5.1f%%  %4d / %d\n", style.name, 100*float64(kept)/float64(max(1, answerable)),
			100*float64(relevant)/float64(max(1, added)), noisy, unrelated)
	}
	return nil
}

func evalOne(corpus []evalDoc, queries []evalQuery, emb mem.Embedder, opt mem.Options) (*metrics, []string, error) {
	st, cleanup, err := evalStore(corpus, emb, opt)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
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
