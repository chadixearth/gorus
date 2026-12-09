package mem

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// RecallFloor is the default Recall floor on Hit.Match. On the bundled eval,
// prompts built around its 150 queries kept a relevant memory in 65% of cases
// at 76-94% precision, while 50 unrelated prompts ("yes", "center this div",
// the eval's no-answer queries) got nothing at all.
const RecallFloor = 2.0

// maxPrompt caps how much of a prompt Recall reads: enough for a question and
// a pasted error, not a whole pasted file.
const maxPrompt = 4000

// requestWords are words of the request itself ("please fix the tests", "can
// you check...") rather than its topic. They are common in prompts and match
// memories by accident, so Recall leaves them out of the query.
var requestWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`fix fixed fixing change changes changed make made add added update updated
		check checked run runs running read look looking help want need needs please try let get got work works
		working thing things done sure start started task left pick picking relevant code file files test tests okay
		ok thanks thank right wrong know think can could would should will just still again also really maybe
		something anything everything`) {
		m[w] = true
	}
	return m
}()

// PromptQuery turns free text such as a user's prompt into a search query:
// it keeps the first maxPrompt bytes and drops request words.
func PromptQuery(text string) string {
	if len(text) > maxPrompt {
		cut := maxPrompt
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	words := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",.;:!?()[]{}\"'`", r)
	})
	kept := words[:0]
	for _, w := range words {
		if !requestWords[strings.ToLower(w)] {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}

// Recall finds memories worth showing an agent unasked, for text that was not
// written as a query: a user's prompt, an error message. It searches
// PromptQuery(text) and keeps only hits whose matched words are specific
// enough: Hit.Match >= floor and at least half the best hit's match. A prompt
// about nothing the store knows returns no hits. Graph expansion is off; q.K
// caps the hits, q.NS, q.Kinds and q.Tags filter as in Search.
func (s *Store) Recall(text string, q Query, floor float64) ([]Hit, error) {
	q.Text = PromptQuery(text)
	if strings.TrimSpace(q.Text) == "" {
		return nil, nil
	}
	q.Expand = 0
	hits, err := s.Search(q)
	if err != nil {
		return nil, err
	}
	best := 0.0
	for _, h := range hits {
		best = max(best, h.Match)
	}
	kept := hits[:0]
	for _, h := range hits {
		if h.Match >= floor && h.Match >= best/2 {
			kept = append(kept, h)
		}
	}
	return kept, nil
}
