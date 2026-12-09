package mem

import (
	"strings"
	"testing"
)

func TestPromptQuery(t *testing.T) {
	got := PromptQuery("Can you please fix the failing tests in AuthService, then check the JWT signing?")
	for _, drop := range []string{"please", "fix", "tests", "check"} {
		for _, w := range strings.Fields(got) {
			if strings.EqualFold(w, drop) {
				t.Errorf("PromptQuery kept request word %q: %q", drop, got)
			}
		}
	}
	for _, keep := range []string{"failing", "AuthService", "JWT", "signing"} {
		if !strings.Contains(got, keep) {
			t.Errorf("PromptQuery dropped %q: %q", keep, got)
		}
	}
	long := strings.Repeat("é", maxPrompt) // 2 bytes each: the cut lands mid-rune
	if q := PromptQuery(long); len(q) > maxPrompt || !strings.HasSuffix(q, "é") {
		t.Errorf("PromptQuery cut a long prompt badly: %d bytes, ends %q", len(q), q[max(0, len(q)-4):])
	}
}

func TestRecallAddsOnlyRelevantMemories(t *testing.T) {
	s := newStore(t)
	auth := mustAdd(t, s, Memory{Text: "Use RS256 JWTs in AuthService; HS256 leaked via a shared CI secret", Kind: "decision", Tags: []string{"auth"}})
	mustAdd(t, s, Memory{Text: "Docker builds in CI use buildx with the GitHub Actions cache backend", Kind: "pattern", Tags: []string{"ci"}})
	mustAdd(t, s, Memory{Text: "The nightly export job writes CSV files to the reports bucket at 02:00 UTC", Kind: "fact"})
	mustAdd(t, s, Memory{Text: "Integration tests start Postgres 16 with testcontainers-go", Kind: "fact", Tags: []string{"testing"}})
	mustAdd(t, s, Memory{Text: "Billing webhooks are deduplicated by event id in the processed_events table", Kind: "pattern", NS: "billing"})

	hits, err := s.Recall("why did we move AuthService to RS256 JWTs? I want to rotate the keys", Query{K: 3}, RecallFloor)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].M.ID != auth {
		t.Fatalf("Recall missed the AuthService decision: %+v", hits)
	}
	for _, h := range hits {
		if h.Match < RecallFloor {
			t.Errorf("hit below the floor: %.2f %q", h.Match, h.M.Text)
		}
	}

	for _, p := range []string{"yes", "run the tests again", "center this div horizontally",
		"explain what this function does", "can you check the CI?", ""} {
		if hits, err := s.Recall(p, Query{K: 3}, RecallFloor); err != nil || len(hits) > 0 {
			t.Errorf("Recall(%q) = %d hits (%v), want none", p, len(hits), err)
		}
	}

	// a namespaced prompt still sees global memories but not other projects
	if hits, _ := s.Recall("processed_events dedup for billing webhooks", Query{K: 3, NS: "shop"}, RecallFloor); len(hits) > 0 {
		t.Errorf("Recall crossed into another namespace: %q", hits[0].M.Text)
	}
	if hits, _ := s.Recall("processed_events dedup for billing webhooks", Query{K: 3, NS: "billing"}, RecallFloor); len(hits) == 0 {
		t.Error("Recall missed a memory in its own namespace")
	}
}
