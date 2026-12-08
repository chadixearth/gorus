package mem

import (
	"fmt"
	"testing"
)

func BenchmarkAdd(b *testing.B) {
	s, _ := Open(b.TempDir(), NewHash(512))
	var batch []Memory
	for i := 0; i < 10000; i++ {
		batch = append(batch, Memory{Text: fmt.Sprintf("seed memory %d about cache %d and auth %d", i, i%97, i%31)})
	}
	s.AddBatch(batch)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Add(Memory{Text: fmt.Sprintf("bench add %d jwt rotation note", i)}, true); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkColdLoad(b *testing.B) {
	dir := b.TempDir()
	s, _ := Open(dir, NewHash(512))
	var batch []Memory
	for i := 0; i < 50000; i++ {
		batch = append(batch, Memory{Text: fmt.Sprintf("seed memory %d about cache%d and auth %d with SomeService%d in lib/x%d.go", i, i%97, i%31, i%500, i%50), Tags: []string{fmt.Sprintf("t%d", i%20)}})
	}
	s.AddBatch(batch)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Open(dir, NewHash(512)); err != nil {
			b.Fatal(err)
		}
	}
}
