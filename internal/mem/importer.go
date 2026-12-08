package mem

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// LoadPath reads memories from a file or directory tree:
//   - .md / .markdown: YAML-ish frontmatter (name, description, type) is used
//     when present (Claude Code memory files); bodies are chunked by heading
//   - .txt: chunked by paragraph
//   - .jsonl: one object per line, either what "gorus export" writes (ids,
//     timestamps and all) or text|content|memory|fact, tags, kind|type, ns,
//     importance from another tool
//
// MEMORY.md index files are skipped (they only point at other files).
func LoadPath(root string, maxChunk int) ([]Memory, int, error) {
	if maxChunk <= 0 {
		maxChunk = 1200
	}
	var out []Memory
	files := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(name, "MEMORY.md") {
			return nil
		}
		var ms []Memory
		switch strings.ToLower(filepath.Ext(name)) {
		case ".md", ".markdown":
			ms, err = loadMarkdown(p, maxChunk)
		case ".txt":
			ms, err = loadText(p, maxChunk)
		case ".jsonl":
			ms, err = loadJSONL(p)
		default:
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		files++
		out = append(out, ms...)
		return nil
	})
	return out, files, err
}

// readText reads a text file as UTF-8 with "\n" line ends. Windows tools
// often write a byte order mark, and Windows PowerShell 5.1 writes
// "gorus export > file" as UTF-16; both are decoded here, so an import does
// not silently lose lines.
func readText(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	var s string
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		order := binary.ByteOrder(binary.LittleEndian)
		if b[0] == 0xFE {
			order = binary.BigEndian
		}
		u := make([]uint16, (len(b)-2)/2)
		for i := range u {
			u[i] = order.Uint16(b[2+2*i:])
		}
		s = string(utf16.Decode(u))
	default:
		s = string(bytes.TrimPrefix(b, utf8BOM))
	}
	return strings.ReplaceAll(s, "\r\n", "\n"), nil
}

func stemName(p string) string {
	b := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	return strings.ToLower(strings.ReplaceAll(b, " ", "-"))
}

func splitFrontmatter(s string) (map[string]string, string) {
	fm := map[string]string{}
	if !strings.HasPrefix(s, "---") {
		return fm, s
	}
	rest := s[3:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fm, s
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && strings.TrimSpace(v) != "" {
			fm[strings.ToLower(strings.TrimSpace(k))] = yamlScalar(strings.TrimSpace(v))
		}
	}
	body := rest[end+4:]
	if i := strings.IndexByte(body, '\n'); i >= 0 {
		body = body[i+1:]
	} else {
		body = ""
	}
	return fm, body
}

func loadMarkdown(p string, maxChunk int) ([]Memory, error) {
	raw, err := readText(p)
	if err != nil {
		return nil, err
	}
	fm, body := splitFrontmatter(raw)
	tag := stemName(p)
	if n := fm["name"]; n != "" {
		tag = strings.ToLower(n)
	}
	kind := fm["type"]
	chunks := chunkMarkdown(body, maxChunk)
	if desc := fm["description"]; desc != "" {
		if len(chunks) == 0 {
			chunks = []string{desc}
		} else {
			chunks[0] = desc + "\n" + chunks[0]
		}
	}
	out := make([]Memory, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, Memory{Text: c, Tags: []string{tag}, Kind: kind, Source: p})
	}
	return out, nil
}

// isHeading reports a Markdown heading: one to six "#", then a space or the
// end of the line. "#tag" and "#!/bin/sh" are not headings.
func isHeading(line string) bool {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	return n >= 1 && n <= 6 && (n == len(line) || line[n] == ' ' || line[n] == '\t')
}

// chunkMarkdown splits on headings, then splits long sections at blank lines.
// Inside a fenced code block a "#" line is a comment, so it stays put.
func chunkMarkdown(body string, maxChunk int) []string {
	var sections []string
	var cur strings.Builder
	flush := func() {
		if t := strings.TrimSpace(cur.String()); len(t) >= 20 {
			sections = append(sections, t)
		}
		cur.Reset()
	}
	fence := "" // the marker that opened the code block we are in
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimLeft(line, " ")
		switch {
		case fence != "":
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
		case strings.HasPrefix(t, "```"):
			fence = "```"
		case strings.HasPrefix(t, "~~~"):
			fence = "~~~"
		case isHeading(line):
			flush()
		}
		cur.WriteString(line + "\n")
	}
	flush()
	var out []string
	for _, s := range sections {
		out = append(out, splitLong(s, maxChunk)...)
	}
	return out
}

func splitLong(s string, maxChunk int) []string {
	if len(s) <= maxChunk {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	for _, para := range strings.Split(s, "\n\n") {
		if cur.Len() > 0 && cur.Len()+len(para) > maxChunk {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		}
		for len(para) > maxChunk { // one huge paragraph
			cut := strings.LastIndexAny(para[:maxChunk], ".\n ") + 1 // after the full stop: it belongs to its sentence
			if cut <= maxChunk/2 {
				cut = maxChunk
				for cut > 0 && !utf8.RuneStart(para[cut]) { // never inside a character
					cut--
				}
				if cut == 0 { // the limit is smaller than one character
					_, cut = utf8.DecodeRuneInString(para)
				}
			}
			out = append(out, strings.TrimSpace(para[:cut]))
			para = para[cut:]
		}
		cur.WriteString(para + "\n\n")
	}
	if t := strings.TrimSpace(cur.String()); t != "" {
		out = append(out, t)
	}
	return out
}

func loadText(p string, maxChunk int) ([]Memory, error) {
	raw, err := readText(p)
	if err != nil {
		return nil, err
	}
	var out []Memory
	for _, c := range splitLong(raw, maxChunk) {
		if len(c) >= 20 {
			out = append(out, Memory{Text: c, Tags: []string{stemName(p)}, Source: p})
		}
	}
	return out, nil
}

// loadJSONL reads one memory per line. A file from "gorus export", or a copy
// of the log itself, comes back as it was: ids, timestamps, importance and
// source are kept, a later line with the same id replaces the earlier one, and
// a delete line removes it. A line that is not JSON is an error, with its
// number, so a damaged backup does not restore as a smaller one.
func loadJSONL(p string) ([]Memory, error) {
	text, err := readText(p)
	if err != nil {
		return nil, err
	}
	var out []Memory
	at := map[string]int{} // id -> index in out
	for n, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var o map[string]any
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		str := func(keys ...string) string {
			for _, k := range keys {
				if v, ok := o[k].(string); ok && v != "" {
					return v
				}
			}
			return ""
		}
		num := func(keys ...string) int64 {
			for _, k := range keys {
				if v, ok := o[k].(float64); ok {
					return int64(v)
				}
			}
			return 0
		}
		if id := str("del"); id != "" {
			if i, ok := at[id]; ok {
				out[i].Text = ""
				delete(at, id)
			}
			continue
		}
		m := Memory{Text: str("text", "content", "memory", "fact"), Kind: str("kind", "type"), NS: str("ns"),
			Importance: int(num("imp", "importance")), Source: str("src", "source")}
		if m.Text == "" {
			continue
		}
		// An id is trusted only on a gorus record, which always has "ts": other
		// tools number their rows 1, 2, 3, and two such files would overwrite
		// each other's memories.
		if _, ok := o["ts"].(float64); ok {
			m.ID, m.Created, m.Updated = strings.TrimSpace(str("id")), num("ts"), num("up")
		} else if m.Source == "" {
			m.Source = p
		}
		switch t := o["tags"].(type) {
		case string:
			m.Tags = strings.Split(t, ",")
		case []any:
			for _, x := range t {
				if s, ok := x.(string); ok {
					m.Tags = append(m.Tags, s)
				}
			}
		}
		if i, ok := at[m.ID]; ok {
			out[i] = m
			continue
		}
		if m.ID != "" {
			at[m.ID] = len(out)
		}
		out = append(out, m)
	}
	live := out[:0]
	for _, m := range out {
		if m.Text != "" {
			live = append(live, m)
		}
	}
	return live, nil
}

// yamlScalar decodes a frontmatter value: "double quoted" with escapes,
// 'single quoted' where a doubled quote stands for one, or plain.
func yamlScalar(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}
