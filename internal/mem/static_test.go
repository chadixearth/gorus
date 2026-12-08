package mem

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestStaticMatchesReference compares the Go Model2Vec inference with vectors
// and token ids from the official Python package. It needs downloaded files:
//
//	GORUS_M2V_REF=<dir with <model>.jsonl>  GORUS_M2V_MODELS=<dir with <model>.gmodel>
func TestStaticMatchesReference(t *testing.T) {
	refDir, modelDir := os.Getenv("GORUS_M2V_REF"), os.Getenv("GORUS_M2V_MODELS")
	if refDir == "" || modelDir == "" {
		t.Skip("set GORUS_M2V_REF and GORUS_M2V_MODELS to compare against model2vec")
	}
	for _, name := range []string{"potion-base-8M", "potion-retrieval-32M"} {
		e, err := LoadStatic(filepath.Join(modelDir, name+".gmodel"))
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(filepath.Join(refDir, name+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var ref struct {
				Text string    `json:"text"`
				IDs  []int32   `json:"ids"`
				Vec  []float32 `json:"vec"`
			}
			json.Unmarshal(sc.Bytes(), &ref)
			// model2vec drops [UNK] before pooling
			var want []int32
			for _, id := range ref.IDs {
				if id != e.unk {
					want = append(want, id)
				}
			}
			got := e.TokenIDs(ref.Text)
			if len(got) != len(want) {
				t.Errorf("%s %q: ids %v, want %v", name, ref.Text, got, want)
				continue
			}
			for i := range got {
				if got[i] != want[i] {
					t.Errorf("%s %q: ids %v, want %v", name, ref.Text, got, want)
					break
				}
			}
			v := e.Vector(ref.Text)
			var nr float64
			for _, x := range ref.Vec {
				nr += float64(x * x)
			}
			if nr == 0 {
				continue // empty text: both zero
			}
			cos := float64(dot(v, ref.Vec)) / math.Sqrt(nr)
			if cos < 0.999 {
				t.Errorf("%s %q: cosine to reference %.5f", name, ref.Text, cos)
			} else {
				t.Logf("%s cos=%.5f %q", name, cos, ref.Text[:min(30, len(ref.Text))])
			}
		}
		f.Close()
	}
}

// writeTinyModel writes a Model2Vec folder (tokenizer.json + model.safetensors)
// small enough to build by hand, so the converter and the tokenizer are
// tested without a download.
func writeTinyModel(t *testing.T, dir string, vocab map[string]int32, rows [][]float32) {
	t.Helper()
	tok, _ := json.Marshal(map[string]any{
		"model":      map[string]any{"type": "WordPiece", "vocab": vocab, "unk_token": "[UNK]", "continuing_subword_prefix": "##"},
		"normalizer": map[string]any{"type": "BertNormalizer", "lowercase": true},
	})
	var body []byte
	for _, row := range rows {
		for _, x := range row {
			body = binary.LittleEndian.AppendUint32(body, math.Float32bits(x))
		}
	}
	header, _ := json.Marshal(map[string]any{"embeddings": map[string]any{
		"dtype": "F32", "shape": []int{len(rows), len(rows[0])}, "data_offsets": []int{0, len(body)}}})
	st := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	st = append(append(st, header...), body...)
	for name, data := range map[string][]byte{"tokenizer.json": tok, "model.safetensors": st} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

var (
	tinyVocab = map[string]int32{"[PAD]": 0, "[UNK]": 1, "cache": 2, "##d": 3, "redis": 4, "ttl": 5}
	tinyRows  = [][]float32{{0, 0, 0, 0}, {9, 9, 9, 9}, {1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0.5, 0, 0, -0.5}}
)

func TestStaticModelConvertAndEmbed(t *testing.T) {
	src, out := t.TempDir(), filepath.Join(t.TempDir(), "tiny.gmodel")
	writeTinyModel(t, src, tinyVocab, tinyRows)
	if err := ConvertModel2Vec(src, out); err != nil {
		t.Fatal(err)
	}
	e, err := LoadStatic(out)
	if err != nil {
		t.Fatal(err)
	}
	if e.Name() != "m2v:tiny" || e.Dim() != 4 {
		t.Errorf("loaded %s with %d dimensions", e.Name(), e.Dim())
	}
	// lowercased, accent folded, split into word pieces; punctuation and words
	// with no piece in the vocabulary are dropped
	ids := e.TokenIDs("Cached Rédis TTL, zzzunknown!")
	if want := []int32{2, 3, 4, 5}; !slices.Equal(ids, want) {
		t.Fatalf("token ids %v, want %v", ids, want)
	}
	want := []float32{1.5, 1, 1, -0.5} // the sum of rows 2..5; the mean points the same way
	normalize(want)
	if cos := dot(e.Vector("cached redis ttl"), want); cos < 0.999 {
		t.Errorf("cosine to the float32 model = %.4f", cos)
	}
	if v := e.Vector("zzzunknown"); dot(v, v) != 0 {
		t.Errorf("text with no known token should embed to zero, got %v", v)
	}
}

// Damaged model files are reported as errors, not as a panic or a huge allocation.
func TestStaticModelRejectsDamagedFiles(t *testing.T) {
	src, out := t.TempDir(), filepath.Join(t.TempDir(), "tiny.gmodel")
	writeTinyModel(t, src, tinyVocab, tinyRows)
	if err := ConvertModel2Vec(src, out); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(out)
	for name, data := range map[string][]byte{
		"cut in half":        good[:len(good)/2],
		"header only":        good[:len(modelMagic)+4],
		"absurd token count": append(append(append([]byte{}, good[:len(modelMagic)+4]...), 0xFF, 0xFF, 0xFF, 0x7F), good[len(modelMagic)+8:]...),
	} {
		if err := os.WriteFile(out, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if e, err := LoadStatic(out); err == nil {
			t.Errorf("%s: loaded %v without an error", name, e.Name())
		}
	}

	st := filepath.Join(src, "model.safetensors")
	raw, _ := os.ReadFile(st)
	binary.LittleEndian.PutUint64(raw[:8], 1<<40) // a header longer than the file
	os.WriteFile(st, raw, 0o600)
	if err := ConvertModel2Vec(src, out); err == nil {
		t.Error("safetensors with a bad header length converted without an error")
	}
	bad := map[string]int32{"[PAD]": 0, "[UNK]": 1, "cache": 2, "##d": 3, "redis": 4, "ttl": -5}
	writeTinyModel(t, src, bad, tinyRows)
	if err := ConvertModel2Vec(src, out); err == nil {
		t.Error("a negative vocabulary id converted without an error")
	}
}
