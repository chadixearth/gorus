package mem

import (
	"strings"
	"unicode"
)

var stopwords = func() map[string]struct{} {
	m := map[string]struct{}{}
	for _, w := range strings.Fields(`a an and are as at be been but by can could did do does doing for from
		had has have he her his how i if in into is it its just me my no not of on or our she so than that the
		their them then there these they this those to too us was we were what when where which who why will
		with would you your yes also about after all any because before being both each few more most other
		over same some such only own very should now via use used using`) {
		m[w] = struct{}{}
	}
	return m
}()

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// Tokens turns text into lowercase, stemmed, stopword-free index terms.
// Identifiers are split (camelCase, snake_case) and their joined form is kept
// as well, so "memorySearch", "memory_search" and "memory search" all match.
// A plural acronym stays one word: "JWTs" is "jwt", not "jw" and "ts".
//
// Tokens returned for ASCII input may share memory with one lowered copy of s;
// clone them before keeping them long term.
func Tokens(s string) []string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return tokensUnicode(s)
		}
	}
	return tokensASCII(s)
}

func isWordByte(c byte) bool {
	return (c|0x20 >= 'a' && c|0x20 <= 'z') || (c >= '0' && c <= '9') || c == '_'
}
func isUpperB(c byte) bool { return c >= 'A' && c <= 'Z' }
func isLowerB(c byte) bool { return c >= 'a' && c <= 'z' }

// tokensASCII is the allocation-light fast path: one lowered copy of the text,
// tokens are substrings of it; no rune slices, no per-word splitting.
func tokensASCII(s string) []string {
	lower := s
	for i := 0; i < len(s); i++ {
		if isUpperB(s[i]) {
			lower = strings.ToLower(s)
			break
		}
	}
	out := make([]string, 0, len(s)/5+1)
	emit := func(x, y int) bool {
		if y <= x {
			return false
		}
		if acronymPlural(s[x:y]) {
			y--
		}
		if p := lower[x:y]; len(p) >= 2 {
			if _, stop := stopwords[p]; !stop {
				out = append(out, stem(p))
			}
		}
		return true
	}
	for i := 0; i < len(s); {
		for i < len(s) && !isWordByte(s[i]) {
			i++
		}
		a := i
		for i < len(s) && isWordByte(s[i]) {
			i++
		}
		b := i
		if a == b {
			break
		}
		parts, ps, under := 0, a, false
		for k := a; k < b; k++ {
			c := s[k]
			if c == '_' {
				under = true
				if emit(ps, k) {
					parts++
				}
				ps = k + 1
				continue
			}
			if k > ps {
				p := s[k-1]
				if (isLowerB(p) && isUpperB(c)) || (isUpperB(p) && isUpperB(c) && k+1 < b && isLowerB(s[k+1]) && !(s[k+1] == 's' && (k+2 == b || !isLowerB(s[k+2])))) {
					if emit(ps, k) {
						parts++
					}
					ps = k
				}
			}
		}
		if emit(ps, b) {
			parts++
		}
		if parts > 1 {
			j := lower[a:b]
			if under {
				j = strings.ReplaceAll(j, "_", "")
			}
			if len(j) >= 2 {
				out = append(out, j)
			}
		}
	}
	return out
}

func tokensUnicode(s string) []string {
	out := make([]string, 0, len(s)/5+1)
	start := -1
	for i, r := range s {
		if isWordRune(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = appendWord(out, s[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = appendWord(out, s[start:])
	}
	return out
}

func appendWord(out []string, w string) []string {
	parts := splitIdent(w)
	for _, p := range parts {
		plural := acronymPlural(p)
		p = strings.ToLower(p)
		if plural {
			p = p[:len(p)-1]
		}
		if len(p) < 2 {
			continue
		}
		if _, ok := stopwords[p]; ok {
			continue
		}
		out = append(out, stem(p))
	}
	if len(parts) > 1 {
		if j := strings.ToLower(strings.ReplaceAll(w, "_", "")); len(j) >= 2 {
			out = append(out, j)
		}
	}
	return out
}

// acronymPlural reports a word of capitals (and digits) ending in a plural
// "s", like "APIs" or "PDFs": the "s" is dropped before stemming, which keeps
// words ending in "is" ("analysis") as they are.
func acronymPlural(w string) bool {
	if len(w) < 3 || w[len(w)-1] != 's' {
		return false
	}
	upper := 0
	for _, r := range w[:len(w)-1] {
		switch {
		case unicode.IsUpper(r):
			upper++
		case !unicode.IsDigit(r):
			return false
		}
	}
	return upper >= 2
}

// pluralAcronym reports a lone "s" after capitals ("JWTs", "APIs", "URLs"): a
// plural, not the start of a new word as in "HTTPServer".
func pluralAcronym(rs []rune, i int) bool {
	return rs[i] == 's' && (i+1 == len(rs) || !unicode.IsLower(rs[i+1]))
}

func splitIdent(w string) []string {
	var parts []string
	for _, seg := range strings.Split(w, "_") {
		if seg == "" {
			continue
		}
		rs := []rune(seg)
		st := 0
		for i := 1; i < len(rs); i++ {
			p, c := rs[i-1], rs[i]
			if (unicode.IsLower(p) && unicode.IsUpper(c)) ||
				(unicode.IsUpper(p) && unicode.IsUpper(c) && i+1 < len(rs) && unicode.IsLower(rs[i+1]) && !pluralAcronym(rs, i+1)) {
				parts = append(parts, string(rs[st:i]))
				st = i
			}
		}
		parts = append(parts, string(rs[st:]))
	}
	return parts
}

// stem is a deliberately small suffix stripper. Query and documents go through
// the same function, so consistency matters more than linguistic accuracy.
func stem(w string) string {
	n := len(w)
	switch { // plurals first, so "embeddings" and "embedding" meet
	case n > 4 && strings.HasSuffix(w, "ies"):
		w = w[:n-3] + "y"
	case n > 4 && (strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes") || strings.HasSuffix(w, "sses") || strings.HasSuffix(w, "xes")):
		w = w[:n-2]
	case n > 3 && w[n-1] == 's' && w[n-2] != 's' && w[n-2] != 'u' && w[n-2] != 'i':
		w = w[:n-1]
	}
	n = len(w)
	switch {
	case n > 5 && strings.HasSuffix(w, "ing"):
		w = w[:n-3]
	case n > 4 && strings.HasSuffix(w, "ed"):
		w = w[:n-2]
	}
	if len(w) > 4 && w[len(w)-1] == 'e' {
		w = w[:len(w)-1]
	}
	return w
}

// Entities extracts graph keys from a memory: its tags plus anything that looks
// like a named thing (identifiers, paths, acronyms, mid-sentence proper nouns).
// No LLM is involved, which is what keeps ingestion in microseconds.
func Entities(text string, tags []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(e string) {
		e = strings.ToLower(e)
		if len(e) < 2 {
			return
		}
		if _, ok := seen[e]; ok {
			return
		}
		seen[e] = struct{}{}
		out = append(out, e)
	}
	for _, t := range tags {
		add("#" + strings.TrimPrefix(t, "#"))
	}
	sentenceStart := true
	for _, f := range strings.Fields(text) {
		w := strings.Trim(f, ".,;:!?()[]{}\"'<>*`")
		if w != "" && isEntity(w, sentenceStart) {
			add(w)
		}
		sentenceStart = strings.HasSuffix(f, ".") || strings.HasSuffix(f, "!") || strings.HasSuffix(f, "?") || strings.HasSuffix(f, ":")
	}
	return out
}

func isEntity(w string, sentenceStart bool) bool {
	var upper, lower, digit int
	special := false
	for _, r := range w {
		switch {
		case unicode.IsUpper(r):
			upper++
		case unicode.IsLower(r):
			lower++
		case unicode.IsDigit(r):
			digit++
		case r == '_' || r == '.' || r == '/' || r == '\\' || r == '-' || r == ':':
			special = true
		}
	}
	if upper+lower == 0 || len(w) < 2 {
		return false
	}
	if _, stop := stopwords[strings.ToLower(w)]; stop {
		return false
	}
	switch {
	case special && len(w) >= 3: // snake_case, paths, dotted.names, kebab-case
		return true
	case upper >= 2 && lower == 0: // ACRONYM
		return true
	case upper >= 1 && lower >= 1:
		if first := []rune(w)[0]; !unicode.IsUpper(first) || upper >= 2 { // camelCase, PascalCase
			return true
		}
		return !sentenceStart && len(w) >= 3 // Proper noun mid-sentence
	case digit > 0: // v2, s3
		return true
	}
	return false
}
