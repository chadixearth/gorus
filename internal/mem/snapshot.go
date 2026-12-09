package mem

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"
	"unsafe"
)

// The snapshot is a cache of the built index, so a load does not re-tokenize
// and re-embed every memory. It records the log offset it covers and the
// CRC-32C of log[0:offset]; it is used only if the log still starts with
// exactly those bytes, and the log tail after it is replayed as usual. The
// file ends with the CRC-32C of everything before it, so a damaged snapshot
// is detected too. A stale, foreign or corrupt snapshot is ignored, never
// trusted.

const (
	snapName     = "index.snap"
	snapMagic    = "GORUSIX1"
	snapTrailer  = "END!"
	snapTail     = 4 + len(snapTrailer) // CRC-32C of the body, then the trailer
	indexVersion = 6                    // bump when tokenization or index layout changes
)

func (s *Store) snapSig() string {
	return fmt.Sprintf("v%d|%s|tw=%d", indexVersion, s.emb.Name(), s.opt.TagWeight)
}

type bw struct {
	w   *bufio.Writer
	buf [8]byte
}

func (w *bw) u16(x uint16)  { binary.LittleEndian.PutUint16(w.buf[:2], x); w.w.Write(w.buf[:2]) }
func (w *bw) u32(x uint32)  { binary.LittleEndian.PutUint32(w.buf[:4], x); w.w.Write(w.buf[:4]) }
func (w *bw) u64(x uint64)  { binary.LittleEndian.PutUint64(w.buf[:8], x); w.w.Write(w.buf[:8]) }
func (w *bw) f32(x float32) { w.u32(math.Float32bits(x)) }
func (w *bw) str(x string)  { w.u32(uint32(len(x))); w.w.WriteString(x) }

type br struct {
	b []byte
	p int
}

// raw panics when the data ends early; callers recover and report a damaged
// file. The check is against len, not cap: os.ReadFile returns spare capacity,
// and a plain slice expression would read zeros out of it without complaint.
func (r *br) raw(n int) []byte {
	if n < 0 || n > len(r.b)-r.p {
		panic("read past the end of the data")
	}
	x := r.b[r.p : r.p+n]
	r.p += n
	return x
}

func (r *br) u16() uint16  { return binary.LittleEndian.Uint16(r.raw(2)) }
func (r *br) u32() uint32  { return binary.LittleEndian.Uint32(r.raw(4)) }
func (r *br) u64() uint64  { return binary.LittleEndian.Uint64(r.raw(8)) }
func (r *br) f32() float32 { return math.Float32frombits(r.u32()) }
func (r *br) str() string  { return string(r.raw(int(r.u32()))) }

func (s *Store) saveSnapshot() error {
	final := filepath.Join(s.Dir, snapName)
	tmp := final + "." + newID() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // it holds every memory, like the log
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	sum := crc32.New(castagnoli)
	w := &bw{w: bufio.NewWriterSize(io.MultiWriter(f, sum), 1<<20)}

	newSlot := make([]int32, len(s.docs))
	var live []*doc
	for i, d := range s.docs {
		newSlot[i] = -1
		if d.alive {
			newSlot[i] = int32(len(live))
			live = append(live, d)
		}
	}
	w.w.WriteString(snapMagic)
	w.str(s.snapSig())
	w.u64(uint64(s.offset))
	w.u32(s.crc)
	w.u32(uint32(s.lines))
	w.u32(uint32(s.bad))
	w.u32(uint32(len(live)))
	w.u32(uint32(s.dim))
	for _, d := range live {
		m := d.m
		w.str(m.ID)
		w.str(m.NS)
		w.str(m.Kind)
		w.str(m.Text)
		w.u32(uint32(len(m.Tags)))
		for _, t := range m.Tags {
			w.str(t)
		}
		w.u32(uint32(m.Importance))
		w.u64(uint64(m.Created))
		w.u64(uint64(m.Updated))
		w.str(m.Source)
		w.str(m.Vec)
		w.str(m.Model)
		w.u32(uint32(len(m.Replaces)))
		for _, id := range m.Replaces {
			w.str(id)
		}
		w.str(m.By)
		w.u64(uint64(m.Until))
		w.u32(uint32(d.dl))
		w.u64(d.hash)
		w.u32(uint32(len(d.terms)))
		w.u32(uint32(len(d.ents)))
		if d.vi >= 0 {
			w.w.WriteByte(1)
		} else {
			w.w.WriteByte(0)
		}
	}
	for _, d := range live {
		if d.vi < 0 {
			continue
		}
		row := s.rowVec(d.vi)
		w.w.Write(unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(row))), len(row)))
		w.f32(s.scale[d.vi])
		w.f32(s.invNorm[d.vi])
		for _, x := range s.tbits[int(d.vi)*2*s.words : int(d.vi+1)*2*s.words] {
			w.u64(x)
		}
	}
	nt := 0
	for _, df := range s.df {
		if df > 0 {
			nt++
		}
	}
	w.u32(uint32(nt))
	for name, id := range s.termID {
		if s.df[id] <= 0 {
			continue
		}
		w.str(name)
		w.u32(uint32(s.df[id]))
		for _, p := range s.post[id] {
			if ns := newSlot[p.slot]; ns >= 0 {
				w.u32(uint32(ns))
				w.u16(p.tf)
			}
		}
	}
	ne := 0
	for _, df := range s.entDF {
		if df > 0 {
			ne++
		}
	}
	w.u32(uint32(ne))
	for id, name := range s.entName {
		if s.entDF[id] <= 0 {
			continue
		}
		w.str(name)
		w.u32(uint32(s.entDF[id]))
		for _, slot := range s.entSlots[id] {
			if ns := newSlot[slot]; ns >= 0 {
				w.u32(uint32(ns))
			}
		}
	}
	if err := w.w.Flush(); err != nil { // the whole body has now passed through sum
		return err
	}
	w.u32(sum.Sum32())
	w.w.WriteString(snapTrailer)
	if err := w.w.Flush(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := rename(tmp, final, 20, 5*time.Millisecond); err != nil {
		return err
	}
	ok = true
	return nil
}

var errSnapStale = errors.New("snapshot does not match the log")

func (s *Store) loadSnapshot() (err error) {
	data, err := os.ReadFile(filepath.Join(s.Dir, snapName))
	if err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("corrupt snapshot: %v", r)
		}
		if err != nil {
			s.reset()
		}
	}()
	r := &br{b: data}
	if string(r.raw(len(snapMagic))) != snapMagic || r.str() != s.snapSig() {
		return errSnapStale
	}
	if string(data[len(data)-len(snapTrailer):]) != snapTrailer {
		return errors.New("truncated snapshot")
	}
	r.b = data[:len(data)-snapTail]
	if crc32.Checksum(r.b, castagnoli) != binary.LittleEndian.Uint32(data[len(r.b):]) {
		return errors.New("damaged snapshot")
	}
	off, crc := int64(r.u64()), r.u32()
	lines, bad, n, dim := int(r.u32()), int(r.u32()), int(r.u32()), int(r.u32())

	fi, err := statFile(s.path)
	if err != nil || fi.Size() < off {
		return errSnapStale
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	h := crc32.New(castagnoli)
	_, err = io.CopyN(h, f, off)
	f.Close()
	if err != nil || h.Sum32() != crc {
		return errSnapStale
	}

	s.docs = make([]*doc, n)
	var withVec []int
	for i := range n {
		m := &Memory{ID: r.str(), NS: r.str(), Kind: r.str(), Text: r.str()}
		if nt := int(r.u32()); nt > 0 {
			m.Tags = make([]string, nt)
			for j := range m.Tags {
				m.Tags[j] = r.str()
			}
		}
		m.Importance = int(r.u32())
		m.Created, m.Updated = int64(r.u64()), int64(r.u64())
		m.Source, m.Vec, m.Model = r.str(), r.str(), r.str()
		if nr := int(r.u32()); nr > 0 {
			m.Replaces = make([]string, nr)
			for j := range m.Replaces {
				m.Replaces[j] = r.str()
			}
		}
		m.By, m.Until = r.str(), int64(r.u64())
		d := &doc{m: m, alive: true, vi: -1, dl: int32(r.u32()), hash: r.u64()}
		d.terms = make([]uint32, 0, r.u32())
		d.ents = make([]uint32, 0, r.u32())
		if r.raw(1)[0] == 1 {
			withVec = append(withVec, i)
		}
		s.docs[i] = d
		s.byID[m.ID] = int32(i)
		s.byHsh[d.hash] = int32(i)
		s.live++
		s.sumDL += int(d.dl)
	}
	if dim > 0 && len(withVec) > 0 {
		s.dim, s.words = dim, (dim+63)/64
		nv := len(withVec)
		s.q8 = make([]int8, nv*dim)
		s.scale, s.invNorm = make([]float32, nv), make([]float32, nv)
		s.tbits = make([]uint64, nv*2*s.words)
		s.vslot = make([]int32, nv)
		for vi, slot := range withVec {
			copy(s.q8[vi*dim:], unsafe.Slice((*int8)(unsafe.Pointer(unsafe.SliceData(r.raw(dim)))), dim))
			s.scale[vi], s.invNorm[vi] = r.f32(), r.f32()
			for j := range 2 * s.words {
				s.tbits[vi*2*s.words+j] = r.u64()
			}
			s.vslot[vi] = int32(slot)
			s.docs[slot].vi = int32(vi)
		}
	}
	s.stale = n - len(withVec)

	nt := int(r.u32())
	s.post, s.df = make([][]posting, nt), make([]int32, nt)
	for id := range nt {
		name := r.str()
		s.termID[name] = uint32(id)
		np := int(r.u32())
		ps := make([]posting, np)
		for j := range ps {
			slot := int32(r.u32())
			ps[j] = posting{slot, r.u16()}
			d := s.docs[slot]
			d.terms = append(d.terms, uint32(id))
		}
		s.post[id], s.df[id] = ps, int32(np)
	}
	ne := int(r.u32())
	s.entName, s.entSlots, s.entDF = make([]string, ne), make([][]int32, ne), make([]int32, ne)
	for id := range ne {
		name := r.str()
		s.entID[name] = uint32(id)
		s.entName[id] = name
		np := int(r.u32())
		slots := make([]int32, np)
		for j := range slots {
			slots[j] = int32(r.u32())
			d := s.docs[slots[j]]
			d.ents = append(d.ents, uint32(id))
		}
		s.entSlots[id], s.entDF[id] = slots, int32(np)
	}
	if r.p != len(r.b) {
		return errors.New("snapshot layout mismatch")
	}
	s.offset, s.crc, s.lines, s.bad, s.fi = off, crc, lines, bad, fi
	return nil
}
