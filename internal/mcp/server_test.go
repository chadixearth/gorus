package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// rpc sends the lines to a server and returns its responses in order.
func rpc(t *testing.T, srv *Server, lines ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := srv.Serve(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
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
	return resps
}

func call(id int, tool, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, tool, args)
}

// toolText returns a tool call's text and whether it was flagged as an error.
func toolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", resp)
	}
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"] == true
}

// Sizes an agent makes up (huge, negative) must not crash the server.
func TestAbsurdSizesDoNotCrash(t *testing.T) {
	st, _ := mem.Open(t.TempDir(), mem.NewHash(256))
	srv := &Server{Store: st, Version: "test"}
	resps := rpc(t, srv,
		call(1, "memory_search", `{"query":"nothing stored yet","expand":-1}`),
		call(2, "memory_store", `{"text":"Deploys go through vercel inspect --wait, never a sleep loop","tags":["deploy"]}`),
		call(3, "memory_search", `{"query":"deploy wait","k":4e18,"expand":1e18,"budget":-5}`),
		call(4, "memory_search", `{"query":"deploy wait","k":-3,"expand":-3}`),
	)
	if len(resps) != 4 {
		t.Fatalf("got %d responses, want 4", len(resps))
	}
	if text, isErr := toolText(t, resps[0]); isErr || text != "no memories matched" {
		t.Errorf("empty store: %q (error %v)", text, isErr)
	}
	stored, _ := toolText(t, resps[1])
	id := strings.TrimPrefix(stored, "stored ")
	for _, r := range resps[2:] {
		if text, isErr := toolText(t, r); isErr || !strings.Contains(text, "vercel inspect --wait") {
			t.Errorf("search: %q (error %v)", text, isErr)
		}
	}
	if text, isErr := toolText(t, rpc(t, srv, call(5, "memory_related", `{"id":"`+id+`","k":9e18}`))[0]); isErr {
		t.Errorf("related: %q", text)
	}
}

func TestStoreWithIDUpdatesInPlace(t *testing.T) {
	st, _ := mem.Open(t.TempDir(), mem.NewHash(256))
	srv := &Server{Store: st, NS: "proj", Version: "test"}
	stored, _ := toolText(t, rpc(t, srv, call(1, "memory_store", `{"text":"Use RS256 JWTs in AuthService","ns":"shared-lib","source":"PR 12"}`))[0])
	id := strings.TrimPrefix(stored, "stored ")
	resps := rpc(t, srv,
		call(2, "memory_store", `{"id":"`+id+`","text":"Use EdDSA JWTs in AuthService"}`),
		call(3, "memory_get", `{"id":"`+id+`"}`),
		call(4, "memory_store", `{"id":"feedfacecafe","text":"an id the agent made up"}`),
		call(5, "memory_stats", `{}`),
	)
	if text, _ := toolText(t, resps[0]); text != "updated "+id {
		t.Errorf("update: %q", text)
	}
	// the server's default namespace must not pull the memory out of its own
	if text, _ := toolText(t, resps[1]); !strings.Contains(text, `"ns": "shared-lib"`) || !strings.Contains(text, `"src": "PR 12"`) || !strings.Contains(text, "EdDSA") {
		t.Errorf("after the update: %s", text)
	}
	if text, isErr := toolText(t, resps[2]); !isErr || !strings.Contains(text, "no memory with id") {
		t.Errorf("unknown id: %q (error %v), want a tool error", text, isErr)
	}
	if text, _ := toolText(t, resps[3]); !strings.Contains(text, `"memories": 1`) {
		t.Errorf("the unknown id created a memory: %s", text)
	}
}

func TestRelatedUsesTheServerNamespace(t *testing.T) {
	st, _ := mem.Open(t.TempDir(), mem.NewHash(256))
	add := func(text, ns string) string {
		r, err := st.Add(mem.Memory{Text: text, NS: ns}, true)
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	a := add("Login latency spiked because BillingGateway was called synchronously", "proj")
	add("Moved BillingGateway calls onto the outbox worker queue", "proj")
	add("BillingGateway sandbox credentials rotate every quarter", "another-project")
	srv := &Server{Store: st, NS: "proj", Version: "test"}
	resps := rpc(t, srv, call(1, "memory_related", `{"id":"`+a+`"}`), call(2, "memory_related", `{"id":"`+a+`","ns":"*"}`))
	if text, _ := toolText(t, resps[0]); !strings.Contains(text, "outbox worker") || strings.Contains(text, "sandbox credentials") {
		t.Errorf("related leaked another project's memory:\n%s", text)
	}
	if text, _ := toolText(t, resps[1]); !strings.Contains(text, "sandbox credentials") {
		t.Errorf("ns \"*\" should reach every namespace:\n%s", text)
	}
}

func TestInitializeOffersLatestVersion(t *testing.T) {
	st, _ := mem.Open(t.TempDir(), mem.NewHash(256))
	resp := rpc(t, &Server{Store: st, Version: "test"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01","capabilities":{}}}`)[0]
	want := supportedVersions[len(supportedVersions)-1]
	if v := resp["result"].(map[string]any)["protocolVersion"]; v != want {
		t.Errorf("unknown client version answered with %v, want our latest %s", v, want)
	}
}

// A panic inside a tool call is answered as an internal error, and the server
// keeps serving.
func TestPanicBecomesInternalError(t *testing.T) {
	srv := &Server{Version: "test"} // no store: every tool call panics
	resps := rpc(t, srv,
		call(1, "memory_stats", `{}`),
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_stats","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
	)
	if len(resps) != 2 { // the notification gets no reply, even when it panics
		t.Fatalf("got %d responses, want 2: %v", len(resps), resps)
	}
	if code := resps[0]["error"].(map[string]any)["code"].(float64); code != -32603 {
		t.Errorf("panic answered with code %v, want -32603", code)
	}
	if _, ok := resps[1]["result"]; !ok {
		t.Errorf("server did not answer the ping after a panic: %v", resps[1])
	}
}

func TestStoreSupersedes(t *testing.T) {
	st, _ := mem.Open(t.TempDir(), mem.NewHash(256))
	srv := &Server{Store: st, NS: "proj", Version: "test"}
	first, _ := toolText(t, rpc(t, srv, call(1, "memory_store", `{"text":"Deploy target is AWS ECS in us-east-1 for the billing service","kind":"fact"}`))[0])
	old := strings.TrimPrefix(first, "stored ")
	resps := rpc(t, srv,
		call(2, "memory_store", `{"text":"Billing service deploy target moved to GCP Cloud Run","kind":"fact","supersedes":["`+old+`"]}`),
		call(3, "memory_search", `{"query":"billing deploy target"}`),
		call(4, "memory_search", `{"query":"billing deploy target ECS","history":true}`),
	)
	if text, _ := toolText(t, resps[0]); !strings.Contains(text, "now outdated, kept as history: "+old) {
		t.Errorf("store: %q", text)
	}
	if text, _ := toolText(t, resps[1]); strings.Contains(text, "AWS ECS") || !strings.Contains(text, "Cloud Run") {
		t.Errorf("search shows the outdated memory or misses the new one: %s", text)
	}
	if text, _ := toolText(t, resps[2]); !strings.Contains(text, "outdated, replaced by") {
		t.Errorf("history search: %s", text)
	}
}

// A new memory on the subject of an existing one comes back with that one's
// id, so the agent can supersede it; an unrelated one comes back bare.
func TestStoreNotesSameSubject(t *testing.T) {
	st, _ := mem.Open(t.TempDir(), mem.NewHash(256))
	// word rarity needs a store of some size
	for _, x := range []string{"frontend", "billing", "search", "auth", "mobile", "infra", "docs", "analytics"} {
		for i := range 4 {
			if _, err := st.Add(mem.Memory{Text: fmt.Sprintf("The %s team runbook step %d lives in the %s wiki", x, i, x)}, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	srv := &Server{Store: st, NS: "proj", Version: "test"}
	first, _ := toolText(t, rpc(t, srv, call(1, "memory_store", `{"text":"The orders service database is Postgres 14 on AWS RDS"}`))[0])
	old := strings.TrimPrefix(first, "stored ")
	resps := rpc(t, srv,
		call(2, "memory_store", `{"text":"The orders service database moved to Postgres 16 on Neon"}`),
		call(3, "memory_store", `{"text":"The marketing site uses Astro with Tailwind typography"}`),
	)
	if text, _ := toolText(t, resps[0]); !strings.Contains(text, "["+old+"]") || !strings.Contains(text, "supersedes") {
		t.Errorf("no same-subject note: %q", text)
	}
	if text, _ := toolText(t, resps[1]); strings.Contains(text, "\n") {
		t.Errorf("unrelated memory got a note: %q", text)
	}
}
