package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chadixearth/gorus/internal/mem"
)

// hookHome points gorus at a fresh store with the hashing embedder and fills it.
func hookHome(t *testing.T, ms ...mem.Memory) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GORUS_HOME", dir)
	t.Setenv("GORUS_EMBEDDER", "hash")
	t.Setenv("GORUS_NS", "")
	st, err := mem.Open(dir, mem.NewHash(512))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if _, err := st.Add(m, true); err != nil {
			t.Fatal(err)
		}
	}
}

func runHookOut(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := runHook(args, strings.NewReader(stdin), &out); err != nil {
		t.Fatalf("runHook: %v", err)
	}
	return out.String()
}

type hookOut struct {
	Specific struct {
		Event   string `json:"hookEventName"`
		Context string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

func TestHookUserPromptSubmit(t *testing.T) {
	hookHome(t,
		mem.Memory{Text: "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret", Kind: "decision", Tags: []string{"auth"}},
		mem.Memory{Text: "The nightly export job writes CSV files to the reports bucket", Kind: "fact"},
	)
	payload := `{"session_id":"s1","cwd":"/tmp","hook_event_name":"UserPromptSubmit","prompt":"why did AuthService switch to RS256 JWTs?"}`
	var got hookOut
	if err := json.Unmarshal([]byte(runHookOut(t, payload)), &got); err != nil {
		t.Fatalf("output is not hook JSON: %v", err)
	}
	if got.Specific.Event != "UserPromptSubmit" || !strings.Contains(got.Specific.Context, "HS256 leaked") {
		t.Fatalf("unexpected hook output: %+v", got)
	}
	if strings.Contains(got.Specific.Context, "nightly export") {
		t.Errorf("an unrelated memory was added: %q", got.Specific.Context)
	}

	// nothing relevant: no output at all, so the prompt costs no tokens
	if out := runHookOut(t, `{"hook_event_name":"UserPromptSubmit","prompt":"yes, run the tests again"}`); out != "" {
		t.Errorf("unrelated prompt produced output: %q", out)
	}
}

func TestHookSessionStartAndPlainText(t *testing.T) {
	hookHome(t,
		mem.Memory{Text: "Use RS256 JWTs in AuthService", Kind: "decision", NS: "shop"},
		mem.Memory{Text: "Deploys freeze from December 20 to January 3", Kind: "decision"},
	)
	var got hookOut
	if err := json.Unmarshal([]byte(runHookOut(t, `{"hook_event_name":"SessionStart","source":"startup"}`)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Specific.Event != "SessionStart" || !strings.Contains(got.Specific.Context, "holds 2 memories") {
		t.Fatalf("unexpected SessionStart output: %+v", got)
	}
	ctx := runHookOut(t, `{"hook_event_name":"SessionStart"}`, "-ns", "shop", "-format", "text")
	if !strings.Contains(ctx, "1 in namespace shop") || !strings.Contains(ctx, "RS256") {
		t.Errorf("namespaced SessionStart lacks the recent memory: %q", ctx)
	}

	// plain text in, plain text out
	out := runHookOut(t, "RS256 JWTs in AuthService")
	if strings.HasPrefix(out, "{") || !strings.Contains(out, "RS256") {
		t.Errorf("plain-text prompt: got %q", out)
	}
}

func TestHookNeverFails(t *testing.T) {
	hookHome(t, mem.Memory{Text: "Use RS256 JWTs in AuthService"})
	t.Setenv("GORUS_EMBEDDER", "model:does-not-exist")
	var out bytes.Buffer
	if err := hookCmd([]string{"-bogus"}, strings.NewReader(`{"hook_event_name":"UserPromptSubmit","prompt":"RS256 AuthService"}`), &out); err != nil {
		t.Fatalf("hookCmd returned %v; a hook must never fail", err)
	}
	if err := hookCmd(nil, strings.NewReader(`{"hook_event_name":"UserPromptSubmit","prompt":"RS256 AuthService"}`), &out); err != nil {
		t.Fatalf("hookCmd returned %v with a missing model", err)
	}
	if out.Len() != 0 {
		t.Errorf("a failing hook wrote to stdout: %q", out.String())
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveNS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "My-Repo")
	nested := filepath.Join(root, "internal", "pkg")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveNS("auto", nested); got != "my-repo" {
		t.Errorf("resolveNS(auto, nested) = %q, want my-repo", got)
	}
	plain := filepath.Join(t.TempDir(), "Scratch")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveNS("auto", plain); got != "scratch" {
		t.Errorf("resolveNS(auto, folder outside git) = %q, want scratch", got)
	}
	if got := resolveNS("billing", nested); got != "billing" {
		t.Errorf("an explicit namespace changed: %q", got)
	}

	// with an origin remote the repository name wins over the folder name,
	// and a worktree in another folder shares it
	checkout := filepath.Join(t.TempDir(), "shop-checkout")
	writeFile(t, filepath.Join(checkout, ".git", "config"),
		"[core]\n\tbare = false\n[remote \"upstream\"]\n\turl = https://github.com/other/fork.git\n[remote \"origin\"]\n\turl = git@github.com:acme/Shop.git\n")
	writeFile(t, filepath.Join(checkout, ".git", "worktrees", "feat", "commondir"), "../..\n")
	if got := resolveNS("auto", checkout); got != "shop" {
		t.Errorf("resolveNS(auto, clone) = %q, want shop (from origin)", got)
	}
	wt := filepath.Join(t.TempDir(), "agent-1234")
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(checkout, ".git", "worktrees", "feat")+"\n")
	if got := resolveNS("auto", wt); got != "shop" {
		t.Errorf("resolveNS(auto, worktree) = %q, want shop", got)
	}
	// a worktree of a repository without remotes takes the main folder's name
	if err := os.Remove(filepath.Join(checkout, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	if got := resolveNS("auto", wt); got != "shop-checkout" {
		t.Errorf("resolveNS(auto, worktree without origin) = %q, want shop-checkout", got)
	}
	// an MCP server started outside the project finds it through Claude Code's variable
	t.Setenv("CLAUDE_PROJECT_DIR", nested)
	if got := resolveNS("auto", ""); got != "my-repo" {
		t.Errorf("resolveNS(auto) with CLAUDE_PROJECT_DIR = %q, want my-repo", got)
	}
}
