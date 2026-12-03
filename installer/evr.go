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
	// Empty files share their offset with the next file, so they go first.
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Off != out[b].Off {
			return out[a].Off < out[b].Off
		}
		return out[a].Size < out[b].Size
	})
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

// addFrame appends a frame to the frame table and returns its index.
func (m *evrManifest) addFrame(f evrFrame) int {
	m.raw = append(m.raw, make([]byte, evrFrameSz)...) // frames are the last section
	m.nF++
	m.setFrame(m.nF-1, f)
	n := uint64(m.nF)
	m.setSec(evrSecFrames, 5, n)
	if m.sec(evrSecFrames, 4) < n {
		m.setSec(evrSecFrames, 4, n)
	}
	return m.nF - 1
}

// evrFrameMax is the most the game's own packer puts in a frame that holds more than one file. The game
// unpacks such frames into fixed-size buffers, so a bigger one overwrites memory and crashes it.
const evrFrameMax = 512 << 10

// addPackage bumps the package count and appends the end-of-package entry for the new one
// (offset = its size, nothing in it), like the entries that close the game's own packages.
func (m *evrManifest) addPackage(size uint32) uint32 {
	idx := m.packages()
	binary.LittleEndian.PutUint32(m.raw, idx+1)
	oldCount, oldCap := m.sec(evrSecFrames, 5), m.sec(evrSecFrames, 4)
	m.raw = append(m.raw, make([]byte, evrFrameSz)...) // frames are the last section
	m.nF++
	m.setFrame(m.nF-1, evrFrame{idx, size, 0, 0})
	newCount := oldCount + 1
	m.setSec(evrSecFrames, 5, newCount)
	if oldCap < newCount {
		m.setSec(evrSecFrames, 4, newCount)
	}
	return idx
}

// file builds the manifest file: container header + a stored (uncompressed) zstd frame.
func (m *evrManifest) file() []byte {
	// section lengths as the game's own file lists have them (some tools write other numbers here)
	m.setSec(evrSecContent, 0, uint64(m.nC*evrContentSz))
	m.setSec(evrSecMeta, 0, uint64(m.nM*evrMetaSz))
	m.setSec(evrSecFrames, 0, uint64(m.nF*evrFrameSz))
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

// buildPackage writes every changed file into one new package (index pkgIdx) and points the file list
// (m) at it. Frames that hold a changed file are rebuilt; when that would make a frame of several files
// bigger than the game allows (evrFrameMax), the files that grew move to frames of their own instead,
// the way the game's own packer lays them out. The caller adds the package to the file list (addPackage).
func buildPackage(m *evrManifest, pkgIdx uint32, edits []*questEdit, readFrame func(uint32) ([]byte, error)) ([]byte, error) {
	byFrame := map[uint32][]*questEdit{}
	var order []uint32
	for _, ed := range edits {
		e, ok := m.findEntry(ed.typ, ed.name)
		if !ok {
			return nil, fmt.Errorf("%s: its texture info is missing", ed.label)
		}
		if byFrame[e.Frame] == nil {
			order = append(order, e.Frame)
		}
		byFrame[e.Frame] = append(byFrame[e.Frame], ed)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	type moved struct {
		e  evrEntry
		ed *questEdit
	}
	var pkg []byte
	var move []moved
	for _, fi := range order {
		fr := m.frame(int(fi))
		entries := m.entriesIn(fi)
		find := func(e evrEntry) *questEdit {
			for _, ed := range byFrame[fi] {
				if ed.typ == e.Type && ed.name == e.Name {
					return ed
				}
			}
			return nil
		}
		var orig []byte
		if !(len(entries) == 1 && entries[0].Off == 0 && entries[0].Size == fr.Len && find(entries[0]) != nil && find(entries[0]).data != nil) {
			var err error
			if orig, err = readFrame(fi); err != nil {
				return nil, err
			}
		}
		news := make([][]byte, len(entries))
		newLen := int(fr.Len)
		for i, e := range entries {
			ed := find(e)
			switch {
			case ed != nil && ed.data != nil:
				news[i] = ed.data
			case ed != nil:
				b, err := ed.patch(orig[e.Off : e.Off+e.Size])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", ed.label, err)
				}
				news[i] = b
			default:
				news[i] = orig[e.Off : e.Off+e.Size]
			}
			newLen += len(news[i]) - int(e.Size)
		}
		relocate := len(entries) > 1 && newLen > evrFrameMax
		var content []byte
		cursor, kept := uint32(0), 0
		for i, e := range entries {
			if e.Off < cursor {
				return nil, errors.New("Echo VR's data isn't laid out as expected (files overlap)")
			}
			if orig != nil {
				content = append(content, orig[cursor:e.Off]...)
			}
			b := news[i]
			if ed := find(e); ed != nil {
				ed.want = b
				if relocate && len(b) != int(e.Size) {
					move = append(move, moved{e, ed})
					b = orig[e.Off : e.Off+e.Size] // the old copy stays where it was, unused
				} else {
					kept++
				}
			}
			cursor = e.Off + e.Size
			e.Off, e.Size = uint32(len(content)), uint32(len(b))
			m.setPlace(e)
			content = append(content, b...)
		}
		if orig != nil && int(cursor) < len(orig) {
			content = append(content, orig[cursor:]...)
		}
		if kept == 0 {
			continue // everything that changed here moved out: the game's frame stays as it is
		}
		stored := zstdStored(content, len(content) <= 1<<19)
		m.setFrame(int(fi), evrFrame{pkgIdx, uint32(len(pkg)), uint32(len(stored)), uint32(len(content))})
		pkg = append(pkg, stored...)
	}
	// files that moved: a frame of their own when big, otherwise packed together within the limit
	var cur []byte
	type placed struct {
		e   evrEntry
		off int
	}
	var pend []placed
	flush := func() {
		if len(pend) == 0 {
			return
		}
		stored := zstdStored(cur, len(cur) <= 1<<19)
		fi := m.addFrame(evrFrame{pkgIdx, uint32(len(pkg)), uint32(len(stored)), uint32(len(cur))})
		for _, x := range pend {
			x.e.Frame, x.e.Off = uint32(fi), uint32(x.off)
			m.setPlace(x.e)
		}
		pkg = append(pkg, stored...)
		cur, pend = nil, nil
	}
	for _, mv := range move {
		b := mv.ed.want
		e := mv.e
		e.Size = uint32(len(b))
		if len(cur)+len(b) > evrFrameMax {
			flush()
		}
		pend = append(pend, placed{e, len(cur)})
		cur = append(cur, b...)
		if len(b) > evrFrameMax {
			flush()
		}
	}
	flush()
	return pkg, nil
}
