package mem

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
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
