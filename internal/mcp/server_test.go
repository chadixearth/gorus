package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/chadixearth/gorus/internal/mem"
)

func TestServeProtocol(t *testing.T) {
	st, err := mem.Open(t.TempDir(), mem.NewHash(256))
	if err != nil {
		t.Fatal(err)
	}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_store","arguments":{"text":"Deploys go through vercel inspect --wait, never a sleep loop","kind":"lesson","tags":["deploy"]}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"deploy wait"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"memory_search","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"nope"}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`not json`,
	}, "\n") + "\n"
	var out bytes.Buffer
	srv := &Server{Store: st, NS: "proj", Version: "test"}
	if err := srv.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var resps []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad response line %q: %v", line, err)
		}
		resps = append(resps, r)
	}
	if len(resps) != 8 { // the notification gets no reply
		t.Fatalf("got %d responses, want 8:\n%s", len(resps), out.String())
	}
	if v := resps[0]["result"].(map[string]any)["protocolVersion"]; v != "2025-06-18" {
		t.Errorf("protocolVersion = %v", v)
	}
	if n := len(resps[1]["result"].(map[string]any)["tools"].([]any)); n != 6 {
		t.Errorf("tools/list returned %d tools", n)
	}
	text := func(i int) string {
		c := resps[i]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)
		return c["text"].(string)
	}
	if !strings.HasPrefix(text(2), "stored ") {
		t.Errorf("store: %q", text(2))
	}
	if !strings.Contains(text(3), "vercel inspect --wait") || !strings.Contains(text(3), "@proj") {
		t.Errorf("search: %q", text(3))
	}
	if resps[4]["result"].(map[string]any)["isError"] != true {
		t.Errorf("missing query should be a tool error: %v", resps[4])
	}
	if code := resps[5]["error"].(map[string]any)["code"].(float64); code != -32601 {
		t.Errorf("unknown method code = %v", code)
	}
	if code := resps[6]["error"].(map[string]any)["code"].(float64); code != -32602 {
		t.Errorf("unknown tool code = %v", code)
	}
	if code := resps[7]["error"].(map[string]any)["code"].(float64); code != -32700 {
		t.Errorf("parse error code = %v", code)
	}
}
