// Package mcp serves the memory store over the Model Context Protocol
// (JSON-RPC 2.0, newline-delimited, stdio transport).
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/chadixearth/gorus/internal/mem"
)

type Server struct {
	Store   *mem.Store
	NS      string // default namespace for this server (e.g. the project)
	Version string
}

var supportedVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

const instructions = `Long-term memory shared across sessions. Before non-trivial work call memory_search with 2-5 keywords and use what it returns. After finishing, call memory_store with ONE dense line (kind: decision, lesson, pattern, fact or event) that keeps the why; store nothing for routine work. Near-duplicates are merged automatically. When a fact changed (moved from X to Y), pass supersedes with the old memory's id: the old one is kept as history and no longer returned. Results are compact; pass an id to memory_related to follow links, or memory_forget to drop a stale memory.`

type request struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *Server) Serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<16)
	w := bufio.NewWriter(out)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if resp := s.handle(line); resp != nil {
				if e := enc.Encode(resp); e != nil {
					return e
				}
				if e := w.Flush(); e != nil {
					return e
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *Server) handle(line []byte) (resp *response) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return &response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}}
	}
	notification := len(req.ID) == 0 || string(req.ID) == "null"
	// One bad call must not take the server, and with it the agent's memory,
	// down for the rest of the session. The index may be half-updated after a
	// panic, so it is rebuilt from the log before the next call.
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		msg := fmt.Sprintf("internal error: %v", r)
		if s.Store != nil {
			if err := s.Store.Reload(); err != nil {
				msg += "; reloading the store: " + err.Error()
			}
		}
		resp = nil
		if !notification {
			resp = &response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{-32603, msg}}
		}
	}()
	result, rerr := s.dispatch(req.Method, req.Params)
	if notification {
		return nil
	}
	resp = &response{JSONRPC: "2.0", ID: req.ID}
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Result = result
	}
	return resp
}

var errUnknownTool = errors.New("unknown tool")

func (s *Server) dispatch(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		v := supportedVersions[len(supportedVersions)-1] // for a version we do not know, offer our latest
		for _, x := range supportedVersions {
			if x == p.ProtocolVersion {
				v = x
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "gorus", "version": s.Version},
			"instructions":    instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params: " + err.Error()}
		}
		text, err := s.call(p.Name, p.Arguments)
		if errors.Is(err, errUnknownTool) {
			return nil, &rpcError{-32602, "unknown tool: " + p.Name}
		}
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	}
	return nil, &rpcError{-32601, "method not found: " + method}
}

func toolResult(text string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}
}

func obj(props map[string]any, required ...string) map[string]any {
	o := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

var (
	pStr  = func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	pInt  = func(d string) map[string]any { return map[string]any{"type": "integer", "description": d} }
	pTags = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "tags"}
	pIDs  = func(d string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": d}
	}
	pNS = pStr("namespace (project); defaults to the server's namespace; '*' searches all")
)

var tools = []map[string]any{
	{
		"name":        "memory_search",
		"description": "Hybrid keyword + vector search over stored memories, widened with linked memories from the entity graph. Returns compact results within a token budget.",
		"inputSchema": obj(map[string]any{
			"query":  pStr("2-5 keywords or a short question"),
			"k":      pInt("results wanted (default 5)"),
			"kind":   pStr("only this kind (decision, lesson, pattern, fact, event, ...)"),
			"tags":   pTags,
			"ns":     pNS,
			"budget": pInt("approximate token cap for the answer (default 800)"),
			"expand": pInt("linked memories to add from the entity graph (default 2, 0 = off)"),
			"history": map[string]any{"type": "boolean",
				"description": "also return outdated memories that a newer one replaced (default false)"},
		}, "query"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name":        "memory_store",
		"description": "Store one dense memory. Identical or near-identical memories in the same namespace are merged instead of duplicated. Pass supersedes when this memory makes older ones outdated (a decision changed, a fact moved): they are kept as history but no longer returned by search. Pass id to update an existing memory: its text is replaced and the fields you leave out are kept (with id and supersedes, text may be left out).",
		"inputSchema": obj(map[string]any{
			"text":       pStr("the memory: one dense line that keeps the why (required unless id and supersedes are given)"),
			"supersedes": pIDs("ids of older memories this one makes outdated; they stay as history"),
			"kind":       pStr("decision, lesson, pattern, fact, event or note"),
			"tags":       pTags,
			"importance": pInt("1-5 (default unset)"),
			"ns":         pNS,
			"id":         pStr("update this memory instead of adding a new one"),
			"source":     pStr("where it came from (commit, PR, file)"),
		}),
	},
	{
		"name":        "memory_forget",
		"description": "Delete memories by id (a unique 4+ character prefix works).",
		"inputSchema": obj(map[string]any{"id": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "ids to delete"}}, "id"),
		"annotations": map[string]any{"destructiveHint": true},
	},
	{
		"name":        "memory_related",
		"description": "Memories linked to one memory through shared entities (identifiers, names, tags) or similar text.",
		"inputSchema": obj(map[string]any{"id": pStr("memory id"), "k": pInt("results wanted (default 5)"), "ns": pNS}, "id"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name":        "memory_get",
		"description": "Full text and metadata of one memory.",
		"inputSchema": obj(map[string]any{"id": pStr("memory id")}, "id"),
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name":        "memory_stats",
		"description": "Counts per namespace and kind, index size, embedder.",
		"inputSchema": obj(map[string]any{}),
		"annotations": map[string]any{"readOnlyHint": true},
	},
}

func str(a map[string]any, k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func num(a map[string]any, k string, def int) int {
	switch v := a[k].(type) {
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func flag(a map[string]any, k string) bool {
	switch v := a[k].(type) {
	case bool:
		return v
	case string:
		b, _ := strconv.ParseBool(strings.TrimSpace(v))
		return b
	}
	return false
}

func list(a map[string]any, k string) []string {
	var out []string
	switch v := a[k].(type) {
	case string:
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

func (s *Server) ns(a map[string]any) string {
	if v := str(a, "ns"); v != "" {
		return v
	}
	return s.NS
}

// similarNote lists up to two current memories on the same subject as a new
// one, so the agent can mark them outdated if the new memory replaces them.
// It asks for the rare-word overlap the prompt hook uses (Hit.Match) and a
// fair share of the new memory's words (Hit.Cov), so most stores get no note.
func (s *Server) similarNote(id, text, ns string) string {
	hits, err := s.Store.Search(mem.Query{Text: text, NS: ns, K: 4})
	if err != nil {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, h := range hits {
		if h.M.ID == id || n == 2 || h.Match < mem.RecallFloor || h.Cov < sameSubjectCov {
			continue
		}
		if n == 0 {
			b.WriteString("\nOn the same subject (if the new memory makes one outdated, call memory_store with id " + id + " and supersedes [old id]; otherwise ignore):")
		}
		t := []rune(h.M.Text)
		if len(t) > 160 {
			t = append(t[:157], '.', '.', '.')
		}
		fmt.Fprintf(&b, "\n[%s] %s", h.M.ID, string(t))
		n++
	}
	return b.String()
}

// sameSubjectCov is the share of a new memory's word weight an old one must
// contain to be named as on the same subject: on the eval corpus 0.3 names
// one for 18 of 240 memories, 0.2 for 84.
const sameSubjectCov = 0.3

func (s *Server) call(name string, a map[string]any) (string, error) {
	if a == nil {
		a = map[string]any{}
	}
	switch name {
	case "memory_search":
		q := mem.Query{Text: str(a, "query"), NS: s.ns(a), K: num(a, "k", 5), Kinds: list(a, "kind"),
			Tags: list(a, "tags"), Expand: num(a, "expand", 2), History: flag(a, "history")}
		if q.Text == "" {
			return "", errors.New("query is required")
		}
		hits, err := s.Store.Search(q)
		if err != nil {
			return "", err
		}
		if len(hits) == 0 {
			return "no memories matched", nil
		}
		return mem.RenderQuery(hits, q.Text, num(a, "budget", 800), 700), nil
	case "memory_store":
		id, ns := str(a, "id"), s.ns(a)
		if id != "" {
			ns = str(a, "ns") // an update stays in the memory's namespace unless one is given
		}
		if ns == "*" {
			ns = ""
		}
		m := mem.Memory{Text: str(a, "text"), Kind: str(a, "kind"), Tags: list(a, "tags"),
			Importance: num(a, "importance", 0), NS: ns, ID: id, Source: str(a, "source"),
			Replaces: list(a, "supersedes")}
		res, err := s.Store.Add(m, true)
		if err != nil {
			return "", err
		}
		out := "stored " + res.ID
		switch {
		case res.Updated:
			out = "updated " + res.ID
		case res.Deduped:
			out = "merged into existing " + res.ID
		}
		if len(res.Superseded) > 0 {
			return out + "; now outdated, kept as history: " + strings.Join(res.Superseded, ", "), nil
		}
		if res.Updated || res.Deduped || len(m.Replaces) > 0 {
			return out, nil
		}
		return out + s.similarNote(res.ID, m.Text, ns), nil
	case "memory_forget":
		ids := list(a, "id")
		if len(ids) == 0 {
			return "", errors.New("id is required")
		}
		done, err := s.Store.Delete(ids...)
		if err != nil {
			return "", err
		}
		return "forgot " + strings.Join(done, ", "), nil
	case "memory_related":
		hits, err := s.Store.Related(str(a, "id"), s.ns(a), num(a, "k", 5))
		if err != nil {
			return "", err
		}
		if len(hits) == 0 {
			return "no related memories", nil
		}
		return mem.Render(hits, 800, 500), nil
	case "memory_get":
		m, err := s.Store.Get(str(a, "id"))
		if err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(m, "", "  ")
		return string(b), nil
	case "memory_stats":
		st, err := s.Store.Stats()
		if err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(st, "", "  ")
		return string(b), nil
	}
	return "", fmt.Errorf("%w %q", errUnknownTool, name)
}
