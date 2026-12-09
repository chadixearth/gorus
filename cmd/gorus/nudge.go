package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// The Stop hook closes the gap of a memory that is only written when the
// agent remembers to: when a turn ends after real work (file edits or a
// commit) and no memory was stored since, it asks the agent once to store
// one line, or nothing. gorus has no model of its own, so it does not read
// the conversation for facts; the agent that did the work decides what is
// worth keeping, which keeps the store small.

// defaultNudge is the threshold: file edits since the last memory_store,
// where one commit counts as the whole threshold.
const defaultNudge = 5

// work tallies a transcript: the work done since the last memory_store, and
// how much of it was already there when the current turn's prompt arrived.
type work struct {
	sinceStore  int // edits since the last memory_store (or the start)
	beforeTurn  int // the same count when the last user prompt arrived
	commits     int // commits since the last memory_store
	commitsPrev int // the same when the last user prompt arrived
}

type transcriptLine struct {
	Type      string `json:"type"`
	Sidechain bool   `json:"isSidechain"`
	Message   struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type contentBlock struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input struct {
		Command string `json:"command"`
	} `json:"input"`
}

var editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

// gitCommit matches a command that runs git commit, not one that only
// mentions it (a heredoc, a grep pattern).
var (
	gitCommit = regexp.MustCompile(`(?m)(^|&&|\|\||[;|(])\s*git\s+(-C\s+\S+\s+)?commit\b`)
	heredoc   = regexp.MustCompile(`<<-?\s*['"]?(\w+)['"]?`)
)

// runsCommit reports whether a shell command runs git commit, leaving out
// the bodies of heredocs, which are file contents and not commands.
func runsCommit(cmd string) bool {
	var b strings.Builder
	end := ""
	for _, line := range strings.Split(cmd, "\n") {
		if end != "" {
			if strings.TrimSpace(line) == end {
				end = ""
			}
			continue
		}
		b.WriteString(line + "\n")
		if m := heredoc.FindStringSubmatch(line); m != nil {
			end = m[1]
		}
	}
	return gitCommit.MatchString(b.String())
}

// scanTranscript reads a Claude Code transcript (JSONL). Lines are not
// unique (a streamed message can be written more than once), so tool calls
// are counted once per id.
func scanTranscript(r io.Reader) (work, error) {
	var w work
	seen := map[string]bool{}
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && (bytes.Contains(line, []byte(`"tool_use"`)) || bytes.Contains(line, []byte(`"user"`))) {
			countLine(line, &w, seen)
		}
		if err == io.EOF {
			return w, nil
		}
		if err != nil {
			return w, err
		}
	}
}

func countLine(line []byte, w *work, seen map[string]bool) {
	var l transcriptLine
	if json.Unmarshal(line, &l) != nil || l.Sidechain {
		return
	}
	switch l.Type {
	case "user":
		if isPrompt(l.Message.Content) {
			w.beforeTurn, w.commitsPrev = w.sinceStore, w.commits
		}
	case "assistant":
		var blocks []contentBlock
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if b.Type != "tool_use" || seen[b.ID] {
				continue
			}
			seen[b.ID] = true
			switch {
			case strings.HasSuffix(b.Name, "memory_store"):
				*w = work{}
			case editTools[b.Name]:
				w.sinceStore++
			case b.Name == "Bash" || b.Name == "PowerShell":
				if runsCommit(b.Input.Command) {
					w.commits++
				}
			}
		}
	}
}

// isPrompt tells a prompt the user typed from a tool result, which the
// transcript also records as a user message.
func isPrompt(content json.RawMessage) bool {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return strings.TrimSpace(text) != ""
	}
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return false
		}
	}
	return len(blocks) > 0
}

// due says whether this turn crossed the threshold. A turn that starts above
// it has been nudged already (or the user went on without storing), so the
// agent is asked at most once per stretch of work.
func (w work) due(threshold int) bool {
	if threshold <= 0 {
		return false
	}
	now := w.sinceStore + w.commits*threshold
	before := w.beforeTurn + w.commitsPrev*threshold
	return now >= threshold && before < threshold
}

func (w work) String() string {
	var parts []string
	if w.sinceStore > 0 {
		parts = append(parts, plural(w.sinceStore, "file edit"))
	}
	if w.commits > 0 {
		parts = append(parts, plural(w.commits, "commit"))
	}
	return strings.Join(parts, " and ")
}

// stopText is the reason given to the agent when it is asked to go on, or ""
// to let it stop.
func stopText(p hookPayload, threshold int) (string, error) {
	if p.StopActive || p.Transcript == "" || threshold <= 0 {
		return "", nil
	}
	f, err := os.Open(p.Transcript)
	if err != nil {
		return "", err
	}
	defer f.Close()
	w, err := scanTranscript(f)
	if err != nil || !w.due(threshold) {
		return "", err
	}
	return fmt.Sprintf("gorus: this session made %s and stored no memory. If it settled something a later "+
		"session needs (a decision and its reason, a lesson, a fact about this project), call memory_store "+
		"with ONE dense line; if it replaces an older memory, pass supersedes with that memory's id. "+
		"If nothing is worth keeping, store nothing and finish.", w), nil
}
