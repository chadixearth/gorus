package mem

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// StaticEmbedder runs a Model2Vec static embedding model (for example
// minishlab/potion-base-8M): BERT WordPiece tokenization, then the mean of the
// tokens' rows in a lookup table. The table was distilled from a sentence
// transformer, so it captures synonyms and paraphrases, but inference is only
// lookups and additions: microseconds per memory, no GPU, no runtime.
//
// Rows are stored as int8 with a per-row scale (4x smaller than the float32
// original; cosine error is far below anything that changes a ranking).
type StaticEmbedder struct {
	name   string
	dim    int
	vocab  map[string]int32
	unk    int32
	q      []int8
	scale  []float32
	maxLen int
}

const modelMagic = "GORUSM1\n"

func (e *StaticEmbedder) Name() string      { return "m2v:" + e.name }
func (e *StaticEmbedder) Local() bool       { return true }
func (e *StaticEmbedder) MinSim() float32   { return 0.10 } // probe: related pairs ~0.19+, unrelated <= 0.06
func (e *StaticEmbedder) DedupSim() float32 { return 0.97 }
func (e *StaticEmbedder) Dim() int          { return e.dim }

func (e *StaticEmbedder) Embed(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = e.Vector(t)
	}
	return out, nil
}

// Vector embeds one text: mean of its token rows, L2-normalized (as
// model2vec's StaticModel.encode with normalize=true; unknown tokens dropped,
// at most 512 tokens).
func (e *StaticEmbedder) Vector(text string) []float32 {
	v := make([]float32, e.dim)
	ids := e.TokenIDs(text)
	for _, id := range ids {
		row := e.q[int(id)*e.dim : int(id+1)*e.dim]
		sc := e.scale[id]
		for i, x := range row {
			v[i] += float32(x) * sc
		}
	}
	normalize(v)
	return v
}

// TokenIDs is BERT-uncased WordPiece: clean, lowercase, strip accents of
// common Latin letters, split on whitespace and punctuation, greedy
// longest-match subwords with the "##" continuation prefix.
func (e *StaticEmbedder) TokenIDs(text string) []int32 {
	var ids []int32
	var word strings.Builder
	flush := func() {
		if word.Len() == 0 {
			return
		}
		ids = e.wordPiece(word.String(), ids)
		word.Reset()
	}
	for _, r := range text {
		if len(ids) >= e.maxLen {
			break
		}
		switch {
		case r == 0 || r == 0xFFFD || (unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r') || unicode.Is(unicode.Cf, r):
			continue
		case unicode.IsSpace(r):
			flush()
		case isBertPunct(r) || isCJK(r):
			flush()
			word.WriteRune(r)
			flush()
		default:
			word.WriteString(foldAccent(unicode.ToLower(r)))
		}
	}
	flush()
	if len(ids) > e.maxLen {
		ids = ids[:e.maxLen]
	}
	return ids
}

func (e *StaticEmbedder) wordPiece(w string, ids []int32) []int32 {
	if len([]rune(w)) > 100 {
		return ids // [UNK], which model2vec drops
	}
	start := len(ids)
	for s := 0; s < len(w); {
		end := len(w)
		found := int32(-1)
		for end > s {
			sub := w[s:end]
			if s > 0 {
				sub = "##" + sub
			}
			if id, ok := e.vocab[sub]; ok {
				found = id
				break
			}
			end--
			for end > s && !utf8RuneStartByte(w[end]) {
				end--
			}
		}
		if found < 0 {
			return ids[:start] // whole word is [UNK]: dropped
		}
		ids = append(ids, found)
		s = end
	}
	return ids
}

func utf8RuneStartByte(b byte) bool { return b&0xC0 != 0x80 }

func isBertPunct(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) || (r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.IsPunct(r)
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x2A700 && r <= 0x2B73F) || (r >= 0x2B740 && r <= 0x2B81F) || (r >= 0x2B820 && r <= 0x2CEAF) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0x2F800 && r <= 0x2FA1F)
}

// foldAccent strips diacritics from Latin-1 / Latin Extended-A letters, the
// part of BERT's NFD accent stripping that matters for English-centric text.
func foldAccent(r rune) string {
	if b, ok := accentFold[r]; ok {
		return string(b)
	}
	return string(r)
}

var accentFold = func() map[rune]byte {
	m := map[rune]byte{}
	for _, g := range []struct {
		from string
		to   byte
	}{
		{"àáâãäåāăą", 'a'}, {"çćĉċč", 'c'}, {"ď", 'd'}, {"èéêëēĕėęě", 'e'}, {"ĝğġģ", 'g'}, {"ĥ", 'h'},
		{"ìíîïĩīĭį", 'i'}, {"ĵ", 'j'}, {"ķ", 'k'}, {"ĺļľ", 'l'}, {"ñńņň", 'n'}, {"òóôõöōŏő", 'o'},
		{"ŕŗř", 'r'}, {"śŝşš", 's'}, {"ţť", 't'}, {"ùúûüũūŭůűų", 'u'}, {"ŵ", 'w'}, {"ýÿŷ", 'y'}, {"źżž", 'z'},
	} {
		for _, r := range g.from {
			m[r] = g.to
		}
	}
	return m
}()

// LoadStatic reads a model converted by ConvertModel2Vec.
func LoadStatic(path string) (se *StaticEmbedder, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < len(modelMagic) || string(data[:len(modelMagic)]) != modelMagic {
		return nil, fmt.Errorf("%s is not a gorus model file", path)
	}
	r := &br{b: data, p: len(modelMagic)}
	e := &StaticEmbedder{name: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), maxLen: 512}
	if len(data) < len(modelMagic)+12 {
		return nil, fmt.Errorf("%s is cut short", path)
	}
	e.dim = int(r.u32())
	n := int(r.u32())
	e.unk = int32(r.u32())
	// the int8 table alone is n*dim bytes, so a header that promises more
	// than the file holds is damaged: say so instead of running out of bounds
	if e.dim <= 0 || n <= 0 || n > len(data)/e.dim {
		return nil, fmt.Errorf("%s is damaged (%d tokens x %d dimensions in %d bytes)", path, n, e.dim, len(data))
	}
	defer func() {
		if recover() != nil {
			se, err = nil, fmt.Errorf("%s is cut short", path)
		}
	}()
	e.vocab = make(map[string]int32, n)
	for i := range n {
		e.vocab[r.str()] = int32(i)
	}
	e.scale = make([]float32, n)
	for i := range e.scale {
		e.scale[i] = r.f32()
	}
	raw := r.raw(n * e.dim)
	e.q = make([]int8, len(raw))
	for i, b := range raw {
		e.q[i] = int8(b)
	}
	return e, nil
}

// ConvertModel2Vec turns a Hugging Face model2vec folder (tokenizer.json +
// model.safetensors) into one compact int8 file.
func ConvertModel2Vec(dir, out string) error {
	tj, err := os.ReadFile(filepath.Join(dir, "tokenizer.json"))
	if err != nil {
		return err
	}
	var tok struct {
		Model struct {
			Type   string           `json:"type"`
			Vocab  map[string]int32 `json:"vocab"`
			Unk    string           `json:"unk_token"`
			Prefix string           `json:"continuing_subword_prefix"`
		} `json:"model"`
		Normalizer struct {
			Type      string `json:"type"`
			Lowercase bool   `json:"lowercase"`
		} `json:"normalizer"`
	}
	if err := json.Unmarshal(tj, &tok); err != nil {
		return err
	}
	if tok.Model.Type != "WordPiece" || tok.Model.Prefix != "##" || tok.Normalizer.Type != "BertNormalizer" || !tok.Normalizer.Lowercase {
		return fmt.Errorf("unsupported tokenizer (%s/%s): only uncased BERT WordPiece model2vec models are supported", tok.Model.Type, tok.Normalizer.Type)
	}
	st, err := os.ReadFile(filepath.Join(dir, "model.safetensors"))
	if err != nil {
		return err
	}
	if len(st) < 8 {
		return errors.New("model.safetensors is truncated")
	}
	hl := binary.LittleEndian.Uint64(st[:8])
	if hl > uint64(len(st)-8) {
		return errors.New("model.safetensors is truncated")
	}
	tensors := st[8+hl:]
	var header map[string]json.RawMessage
	if err := json.Unmarshal(st[8:8+hl], &header); err != nil {
		return err
	}
	var emb struct {
		Dtype   string  `json:"dtype"`
		Shape   []int   `json:"shape"`
		Offsets []int64 `json:"data_offsets"`
	}
	raw, ok := header["embeddings"]
	if !ok {
		return errors.New("model.safetensors has no 'embeddings' tensor")
	}
	if err := json.Unmarshal(raw, &emb); err != nil {
		return err
	}
	if emb.Dtype != "F32" || len(emb.Shape) != 2 || len(emb.Offsets) != 2 {
		return fmt.Errorf("unsupported embeddings tensor %s %v", emb.Dtype, emb.Shape)
	}
	rows, dim := emb.Shape[0], emb.Shape[1]
	lo, hi := emb.Offsets[0], emb.Offsets[1]
	// rows is checked against the real vocabulary first, so rows*dim*4 cannot overflow
	if len(tok.Model.Vocab) != rows || dim <= 0 || dim > 1<<16 || lo < 0 || hi < lo || hi > int64(len(tensors)) || hi-lo != int64(rows)*int64(dim)*4 {
		return fmt.Errorf("vocab %d / tensor %v mismatch", len(tok.Model.Vocab), emb.Shape)
	}
	body := tensors[lo:hi]
	words := make([]string, rows)
	seen := make([]bool, rows)
	for w, id := range tok.Model.Vocab {
		if id < 0 || int(id) >= rows || seen[id] {
			return fmt.Errorf("bad vocab id %d", id)
		}
		words[id], seen[id] = w, true
	}
	f, err := os.Create(out + ".tmp")
	if err != nil {
		return err
	}
	w := &bw{w: bufio.NewWriterSize(f, 1<<20)}
	w.w.WriteString(modelMagic)
	w.u32(uint32(dim))
	w.u32(uint32(rows))
	w.u32(uint32(tok.Model.Vocab[tok.Model.Unk]))
	for _, s := range words {
		w.str(s)
	}
	q := make([]byte, rows*dim)
	for i := range rows {
		var m float32
		for j := range dim {
			x := math.Float32frombits(binary.LittleEndian.Uint32(body[4*(i*dim+j):]))
			m = max(m, float32(math.Abs(float64(x))))
		}
		sc := m / 127
		w.f32(sc)
		for j := range dim {
			x := math.Float32frombits(binary.LittleEndian.Uint32(body[4*(i*dim+j):]))
			if sc > 0 {
				q[i*dim+j] = byte(int8(math.Round(float64(x / sc))))
			}
		}
	}
	w.w.Write(q)
	if err := w.w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(out+".tmp", out)
}
