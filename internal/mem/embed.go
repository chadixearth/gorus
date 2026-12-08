package mem

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"
)

// Embedder turns text into unit-length vectors.
type Embedder interface {
	Name() string
	Embed(texts []string) ([][]float32, error)
	// Local embedders are cheap and deterministic: their vectors are recomputed
	// on load instead of being stored in the log.
	Local() bool
	MinSim() float32   // below this cosine a vector match is noise
	DedupSim() float32 // at or above this cosine two memories are the same
}

// HashEmbedder is a model-free embedder: signed feature hashing of stemmed
// words, word bigrams and character trigrams. It needs no download, no GPU and
// no network, embeds in microseconds, and tolerates typos and word forms
// ("caching" ~ "cached" ~ "cache"). It is lexical-semantic, not conceptual:
// for synonym-level recall plug in an HTTPEmbedder.
type HashEmbedder struct{ D int }

func NewHash(dim int) *HashEmbedder { return &HashEmbedder{D: dim} }

func (h *HashEmbedder) Name() string      { return fmt.Sprintf("hash-%d", h.D) }
func (h *HashEmbedder) Local() bool       { return true }
func (h *HashEmbedder) MinSim() float32   { return 0.10 }
func (h *HashEmbedder) DedupSim() float32 { return 0.92 }

func (h *HashEmbedder) Embed(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = h.Vector(t)
	}
	return out, nil
}

const (
	fnvOff   uint64 = 14695981039346656037
	fnvPrime uint64 = 1099511628211
)

func fnvStr(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}
	return h
}

func fnvByte(h uint64, b byte) uint64 { h ^= uint64(b); return h * fnvPrime }

func (h *HashEmbedder) Vector(s string) []float32 { return h.VectorTokens(Tokens(s), nil) }

// VectorTokens embeds already-tokenized text. weight, when non-nil, scales
// each token's features (used for IDF-weighted queries).
func (h *HashEmbedder) VectorTokens(toks []string, weight []float32) []float32 {
	v := make([]float32, h.D)
	put := func(x uint64, w float32) {
		x ^= x >> 33
		x *= 0xff51afd7ed558ccd
		x ^= x >> 33
		i := x % uint64(h.D)
		if x&(1<<63) != 0 {
			v[i] -= w
		} else {
			v[i] += w
		}
	}
	wt := func(i int) float32 {
		if weight == nil {
			return 1
		}
		return weight[i]
	}
	for i, t := range toks {
		w := wt(i)
		put(fnvStr(fnvByte(fnvOff, 'w'), t), w)
		if i > 0 {
			put(fnvStr(fnvByte(fnvStr(fnvByte(fnvOff, 'b'), toks[i-1]), ' '), t), 0.25*(wt(i-1)+w))
		}
		// character trigrams over "<t>"
		n := len(t)
		if n >= 3 {
			tw := w * float32(0.8/math.Sqrt(float64(n)))
			at := func(k int) byte {
				switch k {
				case 0:
					return '<'
				case n + 1:
					return '>'
				}
				return t[k-1]
			}
			for k := 0; k+2 <= n+1; k++ {
				x := fnvByte(fnvByte(fnvByte(fnvByte(fnvOff, 'c'), at(k)), at(k+1)), at(k+2))
				put(x, tw)
			}
		}
	}
	normalize(v)
	return v
}

func normalize(v []float32) {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	if s == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(s))
	for i := range v {
		v[i] *= inv
	}
}

func dot(a, b []float32) float32 {
	if len(a) != len(b) {
		return 0
	}
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+4 <= len(a); i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	for ; i < len(a); i++ {
		s0 += a[i] * b[i]
	}
	return s0 + s1 + s2 + s3
}

// HTTPEmbedder calls any OpenAI-compatible /v1/embeddings endpoint
// (Ollama, LM Studio, llama.cpp server, OpenAI, Voyage via proxy, ...).
type HTTPEmbedder struct {
	URL, Model, Key string
	Client          *http.Client
}

func NewHTTPEmbedder(url, model, key string) *HTTPEmbedder {
	return &HTTPEmbedder{URL: url, Model: model, Key: key, Client: &http.Client{Timeout: 60 * time.Second}}
}

func (e *HTTPEmbedder) Name() string      { return "http:" + e.Model }
func (e *HTTPEmbedder) Local() bool       { return false }
func (e *HTTPEmbedder) MinSim() float32   { return 0.30 }
func (e *HTTPEmbedder) DedupSim() float32 { return 0.95 }

func (e *HTTPEmbedder) Embed(texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for i := 0; i < len(texts); i += 64 {
		part, err := e.embedChunk(texts[i:min(i+64, len(texts))])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func (e *HTTPEmbedder) embedChunk(texts []string) ([][]float32, error) {
	body, _ := json.Marshal(map[string]any{"model": e.Model, "input": texts})
	req, err := http.NewRequest(http.MethodPost, e.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.Key != "" {
		req.Header.Set("Authorization", "Bearer "+e.Key)
	}
	resp, err := e.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("embed endpoint returned %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	var r struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("embed response: %w", err)
	}
	vecs := make([][]float32, len(texts))
	for _, d := range r.Data {
		if d.Index >= 0 && d.Index < len(vecs) {
			normalize(d.Embedding)
			vecs[d.Index] = d.Embedding
		}
	}
	for i, v := range vecs {
		if v == nil {
			return nil, fmt.Errorf("embed response missing vector %d of %d", i, len(texts))
		}
	}
	return vecs, nil
}

// quantize writes v as int8 (per-vector scale) into q and as ternary sign
// bits into pos/neg, and returns the int8 scale and 1/sqrt(non-zero count).
// int8 keeps dot products to within ~0.5% at a quarter of the memory; the
// ternary bits let the first search stage compare 64 dimensions per
// instruction (AND + popcount).
func quantize(v []float32, q []int8, pos, neg []uint64) (scale, invNorm float32) {
	var maxAbs, sumAbs float32
	nz := 0
	for _, x := range v {
		a := float32(math.Abs(float64(x)))
		maxAbs = max(maxAbs, a)
		if a > 0 {
			sumAbs += a
			nz++
		}
	}
	for i := range pos {
		pos[i], neg[i] = 0, 0
	}
	if maxAbs == 0 {
		for i := range q {
			q[i] = 0
		}
		return 0, 0
	}
	scale = maxAbs / 127
	thr := ternaryTau * sumAbs / float32(nz)
	cnt := 0
	for i, x := range v {
		q[i] = int8(math.Round(float64(x / scale)))
		switch {
		case x > thr:
			pos[i>>6] |= 1 << (i & 63)
			cnt++
		case x < -thr:
			neg[i>>6] |= 1 << (i & 63)
			cnt++
		}
	}
	if cnt > 0 {
		invNorm = float32(1 / math.Sqrt(float64(cnt)))
	}
	return scale, invNorm
}

func dequantize(q []int8, scale float32) []float32 {
	v := make([]float32, len(q))
	for i, x := range q {
		v[i] = float32(x) * scale
	}
	return v
}

// dotQ is the dot product of a float query with an int8 vector.
func dotQ(a []float32, q []int8, scale float32) float32 {
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+4 <= len(q); i += 4 {
		s0 += a[i] * float32(q[i])
		s1 += a[i+1] * float32(q[i+1])
		s2 += a[i+2] * float32(q[i+2])
		s3 += a[i+3] * float32(q[i+3])
	}
	for ; i < len(q); i++ {
		s0 += a[i] * float32(q[i])
	}
	return (s0 + s1 + s2 + s3) * scale
}

func encodeVec(v []float32) string {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func decodeVec(s string) []float32 {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b)%4 != 0 {
		return nil
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

// ternaryTau sets which dimensions a document keeps as sign bits: those above
// tau times its mean non-zero magnitude. Swept on 20k memories against an
// exact scan: tau=1.0 keeps the true top 10 in 99.5% of cases with 256
// rerank candidates (0.25: 90%, 0.75: 98.7%, 1.5: 97.6%).
const ternaryTau = 1.0
