// Command gorus is a fast local memory store for AI agents: hybrid
// BM25 + vector search, an entity graph, dedup, and an MCP stdio server.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chadixearth/gorus/internal/mcp"
	"github.com/chadixearth/gorus/internal/mem"
)

// version is set by the release build (-ldflags "-X main.version=..."). A
// "go install" or local build takes it from the module's build info instead,
// so it cannot fall behind the tag.
var version = "dev"

func init() {
	if version != "dev" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = strings.TrimPrefix(bi.Main.Version, "v")
	}
}

const usage = `gorus - fast memory for AI agents

usage: gorus <command> [args] [flags]

  add <text|->        store a memory (-kind -tags a,b -imp 1-5 -ns -id <update> -src -no-dedup
                      -supersedes id,id: mark older memories outdated, kept as history)
  search <query>      hybrid search (-k 5 -ns -kind -tags -budget 800 -max 700 -expand 2 -history -json)
  get <id>            show one memory (a 4+ char id prefix works)
  related <id>        memories linked by shared entities or similar text (-k 5 -ns)
  forget <id>...      delete memories
  list                newest first (-n 20 -ns -kind)
  import <path>...    import .md/.txt/.jsonl files or folders (-ns -kind -chunk 1200)
  export              all memories as JSONL, to stdout or -o <file>
  stats               counts, index size, embedder
  compact             rewrite the log without superseded/deleted lines
  reembed             compute missing vectors (needed after switching to an HTTP embedder)
  mcp                 run the MCP stdio server (-ns default namespace, or auto: the git repository's name)
  hook                Claude Code hook: add matching memories to each prompt (-ns -k 3 -budget 300 -min 2)
  bench               synthetic benchmark (-n 10000 -q 500)
  eval                retrieval quality on a labelled set (-data testdata/eval -emb a,b -ablate -v)
  model pull <repo>   download + convert a model2vec model, e.g. minishlab/potion-base-8M
  model use <spec>    hash | model:<name> | http
  model list          installed models and the active embedder
  version

storage   GORUS_HOME (default ~/.gorus)
embedder  hashing by default; "gorus model pull minishlab/potion-base-8M" for a
          semantic model; or GORUS_EMBED_URL (OpenAI-compatible /v1/embeddings),
          GORUS_EMBED_MODEL, GORUS_EMBED_KEY for an HTTP model. GORUS_EMBEDDER
          overrides (hash | http | model:<name>); GORUS_DIM sets hash dimensions
guide     GUIDE.md
namespace GORUS_NS sets the default namespace for mcp and hook ("auto" = the git repository's name)`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "gorus:", err)
		os.Exit(1)
	}
}

func home() string {
	if h := os.Getenv("GORUS_HOME"); h != "" {
		return h
	}
	uh, err := os.UserHomeDir()
	if err != nil {
		return ".gorus"
	}
	return filepath.Join(uh, ".gorus")
}

// embedderSpec says which embedder to use: GORUS_EMBEDDER, else "http" when
// GORUS_EMBED_URL is set, else the choice saved by "gorus model use", else hash.
func embedderSpec() string {
	if v := os.Getenv("GORUS_EMBEDDER"); v != "" {
		return v
	}
	if os.Getenv("GORUS_EMBED_URL") != "" {
		return "http"
	}
	if b, err := os.ReadFile(filepath.Join(home(), "embedder")); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b))
	}
	return "hash"
}

func embedder() mem.Embedder {
	e, err := embedderFor(embedderSpec())
	if err != nil {
		fmt.Fprintln(os.Stderr, "gorus:", err)
		os.Exit(1)
	}
	return e
}

var loadedModels = map[string]*mem.StaticEmbedder{}

func loadModel(name string) (*mem.StaticEmbedder, error) {
	if e, ok := loadedModels[name]; ok {
		return e, nil
	}
	path := name
	if !strings.ContainsAny(name, `/\`) {
		path = filepath.Join(home(), "models", name+".gmodel")
	}
	e, err := mem.LoadStatic(path)
	if err != nil {
		return nil, fmt.Errorf("loading model %q: %w (try: gorus model pull minishlab/%s)", name, err, name)
	}
	loadedModels[name] = e
	return e, nil
}

// embedderFor parses: hash | http | model:<name>
func embedderFor(spec string) (mem.Embedder, error) {
	parts := strings.SplitN(spec, ":", 2) // a model path may contain a drive colon
	switch parts[0] {
	case "hash":
		return mem.NewHash(hashDim()), nil
	case "http":
		model := os.Getenv("GORUS_EMBED_MODEL")
		if model == "" {
			model = "nomic-embed-text"
		}
		u := os.Getenv("GORUS_EMBED_URL")
		if u == "" {
			return nil, fmt.Errorf("embedder http needs GORUS_EMBED_URL")
		}
		return mem.NewHTTPEmbedder(u, model, os.Getenv("GORUS_EMBED_KEY")), nil
	case "model":
		if len(parts) < 2 || parts[1] == "" {
			return nil, fmt.Errorf("embedder %q needs a model name", spec)
		}
		return loadModel(parts[1])
	}
	return nil, fmt.Errorf("unknown embedder %q (hash, http, model:<name>)", spec)
}

func hashDim() int {
	if d, err := strconv.Atoi(os.Getenv("GORUS_DIM")); err == nil && d >= 64 {
		return d
	}
	return 512
}

func open() (*mem.Store, error) { return mem.Open(home(), embedder()) }

// parse lets flags appear before or after positional arguments.
func parse(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		_ = fs.Parse(args)
		rest := fs.Args()
		if len(rest) == 0 {
			return pos
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func run(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	switch cmd {
	case "version", "-v", "--version":
		fmt.Println("gorus", version)
		return nil
	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil

	case "add":
		kind := fs.String("kind", "", "kind")
		tags := fs.String("tags", "", "comma-separated tags")
		imp := fs.Int("imp", 0, "importance 1-5")
		ns := fs.String("ns", "", "namespace")
		id := fs.String("id", "", "update this id")
		src := fs.String("src", "", "source")
		noDedup := fs.Bool("no-dedup", false, "always add a new memory")
		supersedes := fs.String("supersedes", "", "comma-separated ids this memory makes outdated")
		text := strings.Join(parse(fs, args), " ")
		if text == "-" {
			b, err := io.ReadAll(bufio.NewReader(os.Stdin))
			if err != nil {
				return err
			}
			text = string(b)
		}
		st, err := open()
		if err != nil {
			return err
		}
		res, err := st.Add(mem.Memory{Text: text, Kind: *kind, Tags: splitList(*tags), Importance: *imp,
			NS: *ns, ID: *id, Source: *src, Replaces: splitList(*supersedes)}, !*noDedup)
		if err != nil {
			return err
		}
		switch {
		case res.Updated:
			fmt.Println("updated", res.ID)
		case res.Deduped:
			fmt.Println("merged into existing", res.ID)
		default:
			fmt.Println("stored", res.ID)
		}
		if len(res.Superseded) > 0 {
			fmt.Println("now outdated, kept as history:", strings.Join(res.Superseded, ", "))
		}
		return nil

	case "search", "s":
		k := fs.Int("k", 5, "results")
		ns := fs.String("ns", "", "namespace ('' = all)")
		kind := fs.String("kind", "", "kinds, comma-separated")
		tags := fs.String("tags", "", "required tags")
		budget := fs.Int("budget", 800, "token budget (0 = unlimited)")
		expand := fs.Int("expand", 2, "graph neighbours to add")
		maxChars := fs.Int("max", 700, "max characters per memory; long ones keep the sentences that match (0 = full)")
		asJSON := fs.Bool("json", false, "JSON output")
		history := fs.Bool("history", false, "also return outdated memories")
		query := strings.Join(parse(fs, args), " ")
		if query == "" {
			return fmt.Errorf("search needs a query")
		}
		st, err := open()
		if err != nil {
			return err
		}
		t := time.Now()
		hits, err := st.Search(mem.Query{Text: query, NS: *ns, K: *k, Kinds: splitList(*kind), Tags: splitList(*tags), Expand: *expand, History: *history})
		if err != nil {
			return err
		}
		took := time.Since(t)
		if *asJSON {
			return printJSON(hits)
		}
		if len(hits) == 0 {
			fmt.Println("no memories matched")
		} else {
			fmt.Println(mem.RenderQuery(hits, query, *budget, *maxChars))
		}
		fmt.Fprintf(os.Stderr, "(%s, load %s, search %s)\n", plural(len(hits), "hit"), dur(st.LoadTime), dur(took))
		return nil

	case "get":
		pos := parse(fs, args)
		if len(pos) != 1 {
			return fmt.Errorf("get needs one id")
		}
		st, err := open()
		if err != nil {
			return err
		}
		m, err := st.Get(pos[0])
		if err != nil {
			return err
		}
		return printJSON(m)

	case "related":
		k := fs.Int("k", 5, "results")
		ns := fs.String("ns", "", "namespace ('' = all)")
		pos := parse(fs, args)
		if len(pos) != 1 {
			return fmt.Errorf("related needs one id")
		}
		st, err := open()
		if err != nil {
			return err
		}
		hits, err := st.Related(pos[0], *ns, *k)
		if err != nil {
			return err
		}
		if len(hits) == 0 {
			fmt.Println("no related memories")
			return nil
		}
		fmt.Println(mem.Render(hits, 0, 0))
		return nil

	case "forget", "rm":
		pos := parse(fs, args)
		if len(pos) == 0 {
			return fmt.Errorf("forget needs at least one id")
		}
		st, err := open()
		if err != nil {
			return err
		}
		done, err := st.Delete(pos...)
		if err != nil {
			return err
		}
		fmt.Println("forgot", strings.Join(done, ", "))
		return nil

	case "list", "ls":
		n := fs.Int("n", 20, "how many")
		ns := fs.String("ns", "", "namespace")
		kind := fs.String("kind", "", "kind")
		parse(fs, args)
		st, err := open()
		if err != nil {
			return err
		}
		ms, err := st.List(*ns, *kind, *n)
		if err != nil {
			return err
		}
		hits := make([]mem.Hit, len(ms))
		for i, m := range ms {
			hits[i] = mem.Hit{M: m, Score: 1}
		}
		fmt.Println(mem.Render(hits, 0, 240))
		return nil

	case "import":
		ns := fs.String("ns", "", "namespace for imported memories")
		kind := fs.String("kind", "", "kind when the file gives none")
		chunk := fs.Int("chunk", 1200, "max characters per memory")
		pos := parse(fs, args)
		if len(pos) == 0 {
			return fmt.Errorf("import needs a path")
		}
		st, err := open()
		if err != nil {
			return err
		}
		var all []mem.Memory
		files := 0
		for _, p := range pos {
			ms, n, err := mem.LoadPath(p, *chunk)
			if err != nil {
				return err
			}
			files += n
			all = append(all, ms...)
		}
		for i := range all {
			if *ns != "" && all[i].NS == "" {
				all[i].NS = *ns
			}
			if *kind != "" && all[i].Kind == "" {
				all[i].Kind = *kind
			}
		}
		t := time.Now()
		added, skipped, err := st.AddBatch(all)
		if err != nil {
			return err
		}
		fmt.Printf("imported %d memories from %d files (%d duplicates skipped) in %s\n", added, files, skipped, time.Since(t).Round(time.Millisecond))
		return nil

	case "export":
		// -o exists because a shell redirect is not always byte-exact: Windows
		// PowerShell 5.1 writes "gorus export > file" as UTF-16, re-encoded
		// through the console code page.
		out := fs.String("o", "", "write to this file instead of stdout")
		parse(fs, args)
		st, err := open()
		if err != nil {
			return err
		}
		ms, err := st.All()
		if err != nil {
			return err
		}
		dst := os.Stdout
		if *out != "" {
			if dst, err = os.OpenFile(*out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err != nil {
				return err
			}
		}
		w := bufio.NewWriter(dst)
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		for _, m := range ms {
			if err = enc.Encode(m); err != nil {
				break
			}
		}
		if err == nil {
			err = w.Flush()
		}
		if *out == "" {
			return err
		}
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			fmt.Fprintf(os.Stderr, "exported %d memories to %s\n", len(ms), *out)
		}
		return err

	case "stats":
		parse(fs, args)
		st, err := open()
		if err != nil {
			return err
		}
		s, err := st.Stats()
		if err != nil {
			return err
		}
		fmt.Printf("memories   %d (%d log lines, %s on disk)\n", s.Memories, s.LogLines, human(s.FileBytes))
		if s.Outdated > 0 {
			fmt.Printf("outdated   %d, replaced by newer memories and kept as history\n", s.Outdated)
		}
		fmt.Printf("index      %d terms, %d entities\n", s.Terms, s.Entities)
		fmt.Printf("embedder   %s", s.Embedder)
		if s.StaleVectors > 0 {
			fmt.Printf("  (%d memories without vectors: run gorus reembed)", s.StaleVectors)
		}
		fmt.Printf("\nload       %s from %s (vectors %s in RAM)\npath       %s\n", dur(st.LoadTime), s.LoadedFrom, human(s.VectorBytes), s.Path)
		printCounts("namespaces", s.Namespaces)
		printCounts("kinds", s.Kinds)
		if s.BadLines > 0 {
			fmt.Printf("warning    %d unreadable log lines were skipped (gorus compact moves them to %s)\n", s.BadLines, mem.UnreadableFile)
		}
		return nil

	case "compact":
		parse(fs, args)
		st, err := open()
		if err != nil {
			return err
		}
		stats, err := st.Stats()
		if err != nil {
			return err
		}
		before, after, err := st.Compact()
		if err != nil {
			return err
		}
		fmt.Printf("compacted %s -> %s\n", human(before), human(after))
		if stats.BadLines > 0 {
			fmt.Printf("kept %d unreadable lines in %s\n", stats.BadLines, filepath.Join(home(), mem.UnreadableFile))
		}
		return nil

	case "reembed":
		parse(fs, args)
		st, err := open()
		if err != nil {
			return err
		}
		n, err := st.Reembed()
		if err != nil {
			return err
		}
		if n == 0 {
			fmt.Printf("nothing to do: every memory has a vector for %s (built-in and model embedders compute them on load)\n", st.Embedder().Name())
			return nil
		}
		fmt.Printf("embedded %d memories with %s\n", n, st.Embedder().Name())
		return nil

	case "mcp", "serve":
		ns := fs.String("ns", os.Getenv("GORUS_NS"), "default namespace, or auto")
		parse(fs, args)
		st, err := open()
		if err != nil {
			return err
		}
		namespace := resolveNS(*ns, "")
		fmt.Fprintf(os.Stderr, "gorus %s mcp: %s, ns=%q, loaded in %s\n", version, home(), namespace, dur(st.LoadTime))
		return (&mcp.Server{Store: st, NS: namespace, Version: version}).Serve(os.Stdin, os.Stdout)

	case "hook":
		return hookCmd(args, os.Stdin, os.Stdout)

	case "eval":
		data := fs.String("data", filepath.Join("testdata", "eval"), "folder with corpus.jsonl and queries.jsonl")
		ablate := fs.Bool("ablate", false, "also run every technique switched off / tuned")
		verbose := fs.Bool("v", false, "list the queries the default config misses")
		embs := fs.String("emb", "", "comma-separated embedder specs to compare (default: the active one)")
		parse(fs, args)
		specs := splitList(*embs)
		if len(specs) == 0 {
			specs = []string{embedderSpec()}
		}
		return runEval(*data, specs, *ablate, *verbose)

	case "model":
		return modelCmd(fs, args)

	case "bench":
		n := fs.Int("n", 10000, "memories")
		q := fs.Int("q", 500, "queries")
		parse(fs, args)
		return bench(*n, *q)
	}
	return fmt.Errorf("unknown command %q (try gorus help)", cmd)
}

func printCounts(label string, m map[string]int) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] })
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	fmt.Printf("%-10s %s\n", label, strings.Join(parts, " "))
}

// dur formats a measured time. Windows clocks tick about every 0.5 ms, so a
// faster step measures as zero there: say so instead of printing "0s".
func dur(d time.Duration) string {
	if d <= 0 {
		return "<1ms"
	}
	return d.Round(time.Microsecond).String()
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func human(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
