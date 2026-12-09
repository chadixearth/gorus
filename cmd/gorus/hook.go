package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/chadixearth/gorus/internal/mem"
)

// hookPayload is the part of a Claude Code hook's stdin that gorus reads.
type hookPayload struct {
	Event      string `json:"hook_event_name"`
	Prompt     string `json:"prompt"`
	Cwd        string `json:"cwd"`
	Transcript string `json:"transcript_path"`  // Stop
	StopActive bool   `json:"stop_hook_active"` // Stop: the agent is already going on because of a Stop hook
}

const hookUsage = `usage: gorus hook [-ns name|auto] [-k 3] [-budget 300] [-min 2] [-nudge 5] [-format claude|text]

Reads a Claude Code hook payload (JSON) on stdin. For UserPromptSubmit it adds
the memories that match the prompt, and nothing when none is relevant enough;
for SessionStart a one-line note on the memory store. For Stop, when the turn
brought the work since the last memory_store to -nudge file edits (a commit
counts as all of them), it asks the agent once to store one line or nothing;
-nudge 0 (or GORUS_NUDGE=0) turns that off. Plain text on stdin is treated as
a prompt and answered as plain text.

~/.claude/settings.json:
  {"hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "gorus hook"}]}],
    "SessionStart":     [{"hooks": [{"type": "command", "command": "gorus hook"}]}],
    "Stop":             [{"hooks": [{"type": "command", "command": "gorus hook"}]}]}}`

// hookCmd never fails: a memory hook must not block or break the user's
// prompt, so problems go to stderr and the exit status stays 0.
func hookCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	if err := runHook(args, stdin, stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gorus hook:", err)
	}
	return nil
}

func runHook(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	ns := fs.String("ns", os.Getenv("GORUS_NS"), "namespace, or auto")
	k := fs.Int("k", 3, "most memories added to a prompt")
	budget := fs.Int("budget", 300, "token cap")
	floor := fs.Float64("min", mem.RecallFloor, "relevance floor")
	format := fs.String("format", "", "claude or text")
	nudge := fs.Int("nudge", envInt("GORUS_NUDGE", defaultNudge), "file edits before a Stop asks for a memory (0 = off)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			fmt.Fprintln(os.Stderr, hookUsage)
			return nil
		}
		return fmt.Errorf("%w\n%s", err, hookUsage)
	}
	if f, ok := stdin.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprintln(os.Stderr, hookUsage)
			return nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil {
		return err
	}
	var p hookPayload
	isJSON := false
	if b := bytes.TrimSpace(raw); len(b) > 0 && b[0] == '{' && json.Unmarshal(b, &p) == nil {
		isJSON = true
	} else {
		p.Prompt = string(raw)
	}
	if p.Event == "" && strings.TrimSpace(p.Prompt) != "" {
		p.Event = "UserPromptSubmit"
	}
	if *format == "" {
		*format = "text"
		if isJSON {
			*format = "claude"
		}
	}
	if *format != "claude" && *format != "text" {
		return fmt.Errorf("unknown -format %q (claude or text)", *format)
	}
	// the project root comes first so the hook reads the namespace the MCP
	// server writes to, even after the session cd's into a subfolder
	dir := os.Getenv("CLAUDE_PROJECT_DIR")
	if dir == "" {
		dir = p.Cwd
	}
	namespace := resolveNS(*ns, dir)

	var text string
	switch p.Event {
	case "UserPromptSubmit":
		text, err = recallText(p.Prompt, namespace, *k, *budget, *floor)
	case "SessionStart":
		text, err = sessionText(namespace, *k, *budget)
	case "Stop":
		text, err = stopText(p, *nudge)
	}
	if err != nil || text == "" {
		return err
	}
	if *format == "text" {
		_, err = fmt.Fprintln(stdout, text)
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if p.Event == "Stop" {
		return enc.Encode(map[string]any{"decision": "block", "reason": text})
	}
	return enc.Encode(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":     p.Event,
		"additionalContext": text,
	}})
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil {
		return n
	}
	return def
}

// openForHook opens the store without exiting on a bad embedder setting, as
// the other commands do: a hook reports the problem and adds nothing.
func openForHook() (*mem.Store, error) {
	emb, err := embedderFor(embedderSpec())
	if err != nil {
		return nil, err
	}
	return mem.Open(home(), emb)
}

func recallText(prompt, ns string, k, budget int, floor float64) (string, error) {
	if strings.TrimSpace(prompt) == "" {
		return "", nil
	}
	st, err := openForHook()
	if err != nil {
		return "", err
	}
	hits, err := st.Recall(prompt, mem.Query{NS: ns, K: k}, floor)
	if err != nil || len(hits) == 0 {
		return "", err
	}
	return "gorus: memories from earlier sessions that match this prompt\n" +
		mem.RenderQuery(hits, mem.PromptQuery(prompt), budget, 400), nil
}

func sessionText(ns string, k, budget int) (string, error) {
	st, err := openForHook()
	if err != nil {
		return "", err
	}
	s, err := st.Stats()
	if err != nil {
		return "", err
	}
	if s.Memories == 0 {
		return "gorus long-term memory is empty; memory_store saves decisions, lessons and facts for later sessions.", nil
	}
	var b strings.Builder
	if s.Memories == 1 {
		b.WriteString("gorus long-term memory holds 1 memory")
	} else {
		fmt.Fprintf(&b, "gorus long-term memory holds %d memories", s.Memories)
	}
	if ns != "" {
		fmt.Fprintf(&b, " (%d in namespace %s)", s.Namespaces[ns], ns)
	}
	b.WriteString("; memory_search finds them and memory_store saves new ones.")
	if ns == "" || k <= 0 {
		return b.String(), nil
	}
	recent, err := st.List(ns, "", k)
	if err != nil || len(recent) == 0 {
		return b.String(), err
	}
	hits := make([]mem.Hit, len(recent))
	for i, m := range recent {
		hits[i] = mem.Hit{M: m, Score: 1}
	}
	fmt.Fprintf(&b, "\nMost recent for %s:\n%s", ns, mem.Render(hits, budget, 240))
	return b.String(), nil
}

// resolveNS turns "auto" into the namespace of the project in dir: the name
// of its git repository, or of the folder outside one. With no directory it
// uses CLAUDE_PROJECT_DIR, which Claude Code sets for MCP servers and hooks
// (a plugin or user-scope server does not start in the project), and then
// the working directory.
func resolveNS(ns, dir string) string {
	if ns != "auto" {
		return ns
	}
	if dir == "" {
		dir = os.Getenv("CLAUDE_PROJECT_DIR")
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	name := filepath.Base(dir)
	for d := dir; ; {
		if fi, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			name = repoName(d, fi.IsDir())
			break
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	name = strings.ToLower(name)
	if name == "." || strings.ContainsAny(name, `/\:`) { // a filesystem root
		return ""
	}
	return name
}

// repoName names the git repository whose work tree is root: the last part of
// the origin remote's URL, so every clone and worktree of a repository shares
// a namespace, else the folder of the main work tree.
func repoName(root string, gitIsDir bool) string {
	gitDir := filepath.Join(root, ".git")
	if !gitIsDir { // a worktree or submodule: ".git" is a file "gitdir: <path>"
		b, err := os.ReadFile(gitDir)
		p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if err != nil || !ok {
			return filepath.Base(root)
		}
		gitDir = strings.TrimSpace(p)
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(root, gitDir)
		}
	}
	common := gitDir // a worktree keeps the config in the main repository
	if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		common = strings.TrimSpace(string(b))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitDir, common)
		}
	}
	if u := strings.TrimSuffix(strings.TrimRight(originURL(filepath.Join(common, "config")), "/"), ".git"); u != "" {
		if i := strings.LastIndexAny(u, "/:"); i >= 0 {
			u = u[i+1:]
		}
		if u != "" {
			return u
		}
	}
	switch base := filepath.Base(filepath.Clean(common)); {
	case base == ".git":
		return filepath.Base(filepath.Dir(filepath.Clean(common)))
	case strings.HasSuffix(base, ".git"): // a bare repository
		return strings.TrimSuffix(base, ".git")
	}
	return filepath.Base(root)
}

// originURL reads the url of [remote "origin"] from a git config file.
func originURL(config string) string {
	b, err := os.ReadFile(config)
	if err != nil {
		return ""
	}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			in = strings.ReplaceAll(line, " ", "") == `[remote"origin"]`
			continue
		}
		if k, v, ok := strings.Cut(line, "="); in && ok && strings.TrimSpace(k) == "url" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
