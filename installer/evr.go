package main

// Echo VR's data index ("manifest") and packages - just enough to swap a few files.
//
// Layout (little-endian), as documented by EchoTools/evrFileTools:
//   manifest file = "ZSTD" + u32 16 + u64 unpacked size + u64 packed size, then one zstd frame
//   unpacked      = 192-byte header, then contents[32 B], metadata[40 B], frames[16 B]
//   contents      = type i64, name i64, frame u32, offset in frame u32, size u32, u32
//   frames        = package u32, offset u32, packed size u32, unpacked size u32
//   packages      = packages/<manifest>_<n>, back-to-back zstd frames
//
// Swapping a file never touches the game's own packages: the frames holding our files are
// written to one new package (<manifest>_<count>) and only those frame entries are re-pointed
// at it, the same way community texture tools do it. Putting the old manifest back undoes it.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"

	"echochristmaslobby/internal/zstd"
)

const (
	evrHeaderSize = 192
	evrSecContent = 0x10
	evrSecMeta    = 0x50
	evrSecFrames  = 0x90
	evrContentSz  = 32
	evrMetaSz     = 40
	evrFrameSz    = 16
)

type evrManifest struct {
	raw   []byte // unpacked
	hsize uint32 // container header field (16 in every known file)
	nC    int
	nM    int
	nF    int
}

type evrFrame struct{ Pkg, Off, CSize, Len uint32 }

type evrFile struct {
	Frame, Off, Size uint32
}

func zstdDecode(b []byte, want int) ([]byte, error) {
	out, err := io.ReadAll(io.LimitReader(zstd.NewReader(bytes.NewReader(b)), int64(want)+1))
	if err != nil {
		return nil, err
	}
	if len(out) != want {
		return nil, fmt.Errorf("unpacked %d bytes, expected %d", len(out), want)
	}
	return out, nil
}

func parseEvrManifest(blob []byte) (*evrManifest, error) {
	if len(blob) < 24 || string(blob[:4]) != "ZSTD" {
		return nil, errors.New("not an Echo VR manifest")
	}
	hsize := binary.LittleEndian.Uint32(blob[4:])
	usize := binary.LittleEndian.Uint64(blob[8:])
	csize := binary.LittleEndian.Uint64(blob[16:])
	if usize > 256<<20 || 24+csize > uint64(len(blob)) {
		return nil, errors.New("manifest sizes look wrong")
	}
	raw, err := zstdDecode(blob[24:24+csize], int(usize))
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	m := &evrManifest{raw: raw, hsize: hsize}
	if len(raw) < evrHeaderSize {
		return nil, errors.New("manifest too small")
	}
	m.nC = int(m.sec(evrSecContent, 5))
	m.nM = int(m.sec(evrSecMeta, 5))
	m.nF = int(m.sec(evrSecFrames, 5))
	need := evrHeaderSize + m.nC*evrContentSz + m.nM*evrMetaSz + m.nF*evrFrameSz
	if need != len(raw) { // (the per-entry size fields say 32 everywhere, so only the total is checked)
		return nil, errors.New("manifest layout is not the one this app knows - refusing to change it")
	}
	return m, nil
}

// sec reads field i (0 length, 1, 2, 3 entry size, 4 capacity, 5 count) of a section header.
func (m *evrManifest) sec(off, i int) uint64 {
	return binary.LittleEndian.Uint64(m.raw[off+8*i:])
}

func (m *evrManifest) setSec(off, i int, v uint64) {
	binary.LittleEndian.PutUint64(m.raw[off+8*i:], v)
}

func (m *evrManifest) packages() uint32 { return binary.LittleEndian.Uint32(m.raw) }

func (m *evrManifest) framesAt() int {
	return evrHeaderSize + m.nC*evrContentSz + m.nM*evrMetaSz
}

func (m *evrManifest) frame(i int) evrFrame {
	o := m.framesAt() + i*evrFrameSz
	le := binary.LittleEndian
	return evrFrame{le.Uint32(m.raw[o:]), le.Uint32(m.raw[o+4:]), le.Uint32(m.raw[o+8:]), le.Uint32(m.raw[o+12:])}
}

func (m *evrManifest) setFrame(i int, f evrFrame) {
	o := m.framesAt() + i*evrFrameSz
	le := binary.LittleEndian
	le.PutUint32(m.raw[o:], f.Pkg)
	le.PutUint32(m.raw[o+4:], f.Off)
	le.PutUint32(m.raw[o+8:], f.CSize)
	le.PutUint32(m.raw[o+12:], f.Len)
}

// find returns where a file lives. typ and name are the 64-bit hashes the game uses.
func (m *evrManifest) find(typ, name uint64) (evrFile, bool) {
	le := binary.LittleEndian
	for i := 0; i < m.nC; i++ {
		o := evrHeaderSize + i*evrContentSz
		if le.Uint64(m.raw[o:]) == typ && le.Uint64(m.raw[o+8:]) == name {
			return evrFile{le.Uint32(m.raw[o+16:]), le.Uint32(m.raw[o+20:]), le.Uint32(m.raw[o+24:])}, true
		}
	}
	return evrFile{}, false
}

// evrEntry is one row of the contents table.
type evrEntry struct {
	idx              int
	Type, Name       uint64
	Frame, Off, Size uint32
}

func (m *evrManifest) entry(i int) evrEntry {
	le := binary.LittleEndian
	o := evrHeaderSize + i*evrContentSz
	return evrEntry{i, le.Uint64(m.raw[o:]), le.Uint64(m.raw[o+8:]), le.Uint32(m.raw[o+16:]), le.Uint32(m.raw[o+20:]), le.Uint32(m.raw[o+24:])}
}

func (m *evrManifest) findEntry(typ, name uint64) (evrEntry, bool) {
	for i := 0; i < m.nC; i++ {
		if e := m.entry(i); e.Type == typ && e.Name == name {
			return e, true
		}
	}
	return evrEntry{}, false
}

// entriesIn lists the files stored in frame fi, by position in the frame.
func (m *evrManifest) entriesIn(fi uint32) []evrEntry {
	var out []evrEntry
	for i := 0; i < m.nC; i++ {
		if e := m.entry(i); e.Frame == fi {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Off < out[b].Off })
	return out
}

// setPlace moves a file within its frame (new offset and size).
func (m *evrManifest) setPlace(e evrEntry) {
	le := binary.LittleEndian
	o := evrHeaderSize + e.idx*evrContentSz
	le.PutUint32(m.raw[o+16:], e.Frame)
	le.PutUint32(m.raw[o+20:], e.Off)
	le.PutUint32(m.raw[o+24:], e.Size)
}

// filesIn lists every file stored in frame fi.
func (m *evrManifest) filesIn(fi uint32) []evrFile {
	le := binary.LittleEndian
	var out []evrFile
	for i := 0; i < m.nC; i++ {
		o := evrHeaderSize + i*evrContentSz
		if le.Uint32(m.raw[o+16:]) == fi {
			out = append(out, evrFile{fi, le.Uint32(m.raw[o+20:]), le.Uint32(m.raw[o+24:])})
		}
	}
	return out
}

// addPackage bumps the package count and appends the end-of-package entry for the new one
// (offset = its size, nothing in it), like the entries that close the game's own packages.
func (m *evrManifest) addPackage(size uint32) uint32 {
	idx := m.packages()
	binary.LittleEndian.PutUint32(m.raw, idx+1)
	oldCount, oldCap, oldLen := m.sec(evrSecFrames, 5), m.sec(evrSecFrames, 4), m.sec(evrSecFrames, 0)
	m.raw = append(m.raw, make([]byte, evrFrameSz)...) // frames are the last section
	m.nF++
	m.setFrame(m.nF-1, evrFrame{idx, size, 0, 0})
	newCount := oldCount + 1
	m.setSec(evrSecFrames, 5, newCount)
	if oldCap < newCount {
		per := uint64(evrFrameSz)
		if oldCap > 0 && oldLen%oldCap == 0 {
			per = oldLen / oldCap // keep whatever length rule this file uses
		}
		m.setSec(evrSecFrames, 4, newCount)
		m.setSec(evrSecFrames, 0, newCount*per)
	}
	return idx
}

// file builds the manifest file: container header + a stored (uncompressed) zstd frame.
func (m *evrManifest) file() []byte {
	fr := zstdStored(m.raw, true)
	out := make([]byte, 24, 24+len(fr))
	copy(out, "ZSTD")
	binary.LittleEndian.PutUint32(out[4:], m.hsize)
	binary.LittleEndian.PutUint64(out[8:], uint64(len(m.raw)))
	binary.LittleEndian.PutUint64(out[16:], uint64(len(fr)))
	return append(out, fr...)
}

// zstdStored wraps data in a valid zstd frame made of raw (stored) blocks. The game's own
// packages contain such frames for data that doesn't compress. Header style follows the
// game's: single-segment frames up to 512 KB, otherwise a 512 KB window.
func zstdStored(data []byte, singleSegment bool) []byte {
	out := []byte{0x28, 0xB5, 0x2F, 0xFD}
	if singleSegment {
		out = append(out, 0xA0) // 4-byte content size, single segment
	} else {
		out = append(out, 0x80, 0x48) // 4-byte content size, window 2^19
	}
	out = binary.LittleEndian.AppendUint32(out, uint32(len(data)))
	for off := 0; ; {
		n := min(128<<10, len(data)-off)
		last := off+n == len(data)
		h := uint32(n) << 3 // block type 0 = raw
		if last {
			h |= 1
		}
		out = append(out, byte(h), byte(h>>8), byte(h>>16))
		out = append(out, data[off:off+n]...)
		off += n
		if last {
			return out
		}
	}
}
