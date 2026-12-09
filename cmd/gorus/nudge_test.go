package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func prompt(text string) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":%q}}`, text)
}

func toolUse(id, name, command string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":%q,"input":{"command":%q}}]}}`, id, name, command)
}

func toolResult(id string) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q}]}}`, id)
}

func edits(from, n int) []string {
	var out []string
	for i := range n {
		id := fmt.Sprintf("e%d", from+i)
		out = append(out, toolUse(id, "Edit", ""), toolResult(id))
	}
	return out
}

func lines(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func scan(t *testing.T, ls []string) work {
	t.Helper()
	w, err := scanTranscript(strings.NewReader(strings.Join(ls, "\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestNudgeDue(t *testing.T) {
	cases := []struct {
		name string
		ls   []string
		want bool
	}{
		{"a few edits", lines([]string{prompt("fix the typo")}, edits(0, 2)), false},
		{"enough edits this turn", lines([]string{prompt("add the feature")}, edits(0, 5)), true},
		{"a commit", lines([]string{prompt("ship it"), toolUse("c1", "Bash", "git commit -m 'x'")}), true},
		{"already over before this turn", lines([]string{prompt("a")}, edits(0, 6), []string{prompt("b")}, edits(6, 1)), false},
		{"crossed this turn", lines([]string{prompt("a")}, edits(0, 3), []string{prompt("b")}, edits(3, 3)), true},
		{"stored after the work", lines([]string{prompt("a")}, edits(0, 6), []string{toolUse("m1", "mcp__gorus__memory_store", "")}), false},
		{"plugin-prefixed store", lines([]string{prompt("a")}, edits(0, 6), []string{toolUse("m1", "mcp__plugin_gorus_gorus__memory_store", "")}), false},
		{"work after a store", lines([]string{prompt("a")}, edits(0, 6), []string{toolUse("m1", "mcp__gorus__memory_store", ""), prompt("b")}, edits(6, 5)), true},
		{"duplicated lines count once", lines([]string{prompt("a")}, edits(0, 2), edits(0, 2), edits(0, 2)), false},
		{"chained commit", lines([]string{prompt("ship"), toolUse("c1", "Bash", "go test ./... && git -C repo commit -am x")}), true},
		{"commit only mentioned", lines([]string{prompt("a"), toolUse("c1", "Bash", "grep -n 'git commit' notes.md"), toolUse("c2", "Bash", "cat > t.go <<'EOF'\n\tx := \"git commit -m y\"\nEOF")}), false},
		{"commit after a heredoc", lines([]string{prompt("a"), toolUse("c1", "Bash", "cat > f <<'EOF'\nx\nEOF\ngit commit -m f")}), true},
		{"reads only", lines([]string{prompt("a"), toolUse("r1", "Read", ""), toolUse("r2", "Grep", ""), toolUse("b1", "Bash", "go test ./...")}), false},
	}
	for _, c := range cases {
		if got := scan(t, c.ls).due(defaultNudge); got != c.want {
			t.Errorf("%s: due = %v, want %v", c.name, got, c.want)
		}
	}
	if scan(t, lines([]string{prompt("a")}, edits(0, 9))).due(0) {
		t.Error("nudge 0 still nudged")
	}
}

func TestHookStop(t *testing.T) {
	hookHome(t)
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines([]string{prompt("build it")}, edits(0, 5)), "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := func(active bool) string {
		b, _ := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": "s", "transcript_path": path, "stop_hook_active": active})
		return string(b)
	}
	var got struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(runHookOut(t, payload(false))), &got); err != nil {
		t.Fatalf("not hook JSON: %v", err)
	}
	if got.Decision != "block" || !strings.Contains(got.Reason, "5 file edits") || !strings.Contains(got.Reason, "store nothing") {
		t.Errorf("stop output: %+v", got)
	}
	if out := runHookOut(t, payload(true)); out != "" {
		t.Errorf("nudged again while already continuing: %q", out)
	}
	if out := runHookOut(t, payload(false), "-nudge", "0"); out != "" {
		t.Errorf("-nudge 0 still nudged: %q", out)
	}
	t.Setenv("GORUS_NUDGE", "0")
	if out := runHookOut(t, payload(false)); out != "" {
		t.Errorf("GORUS_NUDGE=0 still nudged: %q", out)
	}
}
