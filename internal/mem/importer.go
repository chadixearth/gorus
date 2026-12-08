package mem

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// LoadPath reads memories from a file or directory tree:
//   - .md / .markdown: YAML-ish frontmatter (name, description, type) is used
//     when present (Claude Code memory files); bodies are chunked by heading
//   - .txt: chunked by paragraph
//   - .jsonl: one object per line with text|content|memory, tags, kind|type, ns, importance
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
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	fm, body := splitFrontmatter(strings.ReplaceAll(string(raw), "\r\n", "\n"))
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

// chunkMarkdown splits on headings, then splits long sections at blank lines.
func chunkMarkdown(body string, maxChunk int) []string {
	var sections []string
	var cur strings.Builder
	flush := func() {
		if t := strings.TrimSpace(cur.String()); len(t) >= 20 {
			sections = append(sections, t)
		}
		cur.Reset()
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "#") {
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
			cut := strings.LastIndexAny(para[:maxChunk], ".\n ")
			if cut < maxChunk/2 {
				cut = maxChunk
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
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var out []Memory
	for _, c := range splitLong(strings.ReplaceAll(string(raw), "\r\n", "\n"), maxChunk) {
		if len(c) >= 20 {
			out = append(out, Memory{Text: c, Tags: []string{stemName(p)}, Source: p})
		}
	}
	return out, nil
}

func loadJSONL(p string) ([]Memory, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Memory
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 16<<20)
	for sc.Scan() {
		var o map[string]any
		if json.Unmarshal(sc.Bytes(), &o) != nil {
			continue
		}
		m := Memory{Source: p}
		for _, k := range []string{"text", "content", "memory", "fact"} {
			if v, ok := o[k].(string); ok && v != "" {
				m.Text = v
				break
			}
		}
		for _, k := range []string{"kind", "type"} {
			if v, ok := o[k].(string); ok && v != "" {
				m.Kind = v
				break
			}
		}
		m.NS, _ = o["ns"].(string)
		if v, ok := o["importance"].(float64); ok {
			m.Importance = int(v)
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
		if m.Text != "" {
			out = append(out, m)
		}
	}
	return out, sc.Err()
}

// yamlScalar decodes a frontmatter value: "double quoted" with escapes,
// 'single quoted' with ” for a quote, or plain.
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
