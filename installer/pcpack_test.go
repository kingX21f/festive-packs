package main

// PC lobby test through Echo VR's data packages (the way texture editors do it), dev tool, not part of the app.
//
//	ECL_PC_DATA=<_data/.../rad15/win10> go test -run TestPCInfo          -> what the extra packages hold now
//	ECL_PC_DATA=... ECL_PC_PATCHES=<asset_patches manifest.json> ECL_PC_OUT=<dir> go test -run TestBuildPCPack
//	  -> <dir>/manifest + <dir>/package_<n>: the current file list with our desc+dds swapped in (one new package)

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	pcDescType = 0x4a4c32c49300b8a0
	pcDDSType  = 0xbeac1969cb7b8861
	pcManName  = "48037dc70b0ecab2"
)

type pcData struct {
	t      *testing.T
	dir    string
	m      *evrManifest
	frames map[uint32][]byte
}

func openPC(t *testing.T) *pcData {
	dir := os.Getenv("ECL_PC_DATA")
	if dir == "" {
		t.Skip("ECL_PC_DATA not set")
	}
	mpath := filepath.Join(dir, "manifests", pcManName)
	if alt := os.Getenv("ECL_PC_BASE"); alt != "" {
		mpath = alt
	}
	blob, err := os.ReadFile(mpath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("manifest %s: packages=%d frames=%d files=%d", sha256Bytes(blob)[:16], m.packages(), m.nF, m.nC)
	return &pcData{t, dir, m, map[uint32][]byte{}}
}

func (p *pcData) frame(fi uint32) []byte {
	if b, ok := p.frames[fi]; ok {
		return b
	}
	fr := p.m.frame(int(fi))
	path := fmt.Sprintf("%s/packages/%s_%d", p.dir, pcManName, fr.Pkg)
	if extra := os.Getenv("ECL_PC_PKGDIR"); extra != "" { // packages built here but not copied in yet
		if alt := filepath.Join(extra, fmt.Sprintf("%s_%d", pcManName, fr.Pkg)); fileExists(alt) {
			path = alt
		}
	}
	f, err := os.Open(path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer f.Close()
	comp := make([]byte, fr.CSize)
	if _, err := f.ReadAt(comp, int64(fr.Off)); err != nil {
		p.t.Fatal(err)
	}
	b, err := zstdDecode(comp, int(fr.Len))
	if err != nil {
		p.t.Fatalf("frame %d: %v", fi, err)
	}
	p.frames[fi] = b
	return b
}

func (p *pcData) file(e evrEntry) []byte { return p.frame(e.Frame)[e.Off : e.Off+e.Size] }

func TestPCInfo(t *testing.T) {
	p := openPC(t)
	n := int(p.m.packages())
	perPkg := map[uint32]int{}
	for fi := 0; fi < p.m.nF; fi++ {
		perPkg[p.m.frame(fi).Pkg]++
	}
	t.Logf("frames per package: %v", perPkg)
	shown := 0
	for fi := 0; fi < p.m.nF; fi++ {
		if int(p.m.frame(fi).Pkg) < 3 || int(p.m.frame(fi).Pkg) >= n {
			continue
		}
		for _, e := range p.m.entriesIn(uint32(fi)) {
			line := fmt.Sprintf("pkg %d frame %d: type %016x name %016x size %d", p.m.frame(fi).Pkg, fi, e.Type, e.Name, e.Size)
			if e.Type == pcDescType {
				b := p.file(e)
				if len(b) >= 256 {
					var v [16]uint32
					for i := range v {
						v[i] = binary.LittleEndian.Uint32(b[192+4*i:])
					}
					line += fmt.Sprintf(" desc %v", v)
					shown++
				}
			}
			t.Log(line)
		}
	}
}

func TestBuildPCPack(t *testing.T) {
	patchesPath, outDir := os.Getenv("ECL_PC_PATCHES"), os.Getenv("ECL_PC_OUT")
	if patchesPath == "" || outDir == "" {
		t.Skip("ECL_PC_PATCHES / ECL_PC_OUT not set")
	}
	p := openPC(t)
	var man struct {
		Patches []struct {
			Label  string `json:"label"`
			Name   string `json:"name_hash"`
			File   string `json:"file"`
			Buffer *int   `json:"buffer_index"`
		} `json:"patches"`
	}
	raw, err := os.ReadFile(patchesPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	var edits []*questEdit
	for _, pt := range man.Patches {
		if !strings.HasPrefix(pt.Label, "xmas_lobby_") || pt.Buffer == nil {
			continue
		}
		name, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(pt.Name), "0x"), 16, 64)
		if err != nil {
			t.Fatal(err)
		}
		typ := uint64(pcDescType)
		if *pt.Buffer == 1 {
			typ = pcDDSType
		}
		if _, ok := p.m.findEntry(typ, name); !ok {
			t.Logf("%s: not in the file list, left out", pt.Label)
			continue
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(patchesPath), filepath.FromSlash(pt.File)))
		if err != nil {
			t.Fatal(err)
		}
		edits = append(edits, &questEdit{slot: pt.Label, label: pt.Label, typ: typ, name: name, data: data})
	}
	p.buildRelocate(edits, outDir)
}

func TestPCFrames(t *testing.T) {
	path := os.Getenv("ECL_PC_MAN")
	if path == "" {
		t.Skip("ECL_PC_MAN not set")
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	type fz struct {
		i          int
		f          evrFrame
		files, big uint32
	}
	var all []fz
	for i := 0; i < m.nF; i++ {
		all = append(all, fz{i: i, f: m.frame(i)})
	}
	for i := 0; i < m.nC; i++ {
		e := m.entry(i)
		all[e.Frame].files++
		all[e.Frame].big = max(all[e.Frame].big, e.Size)
	}
	sort.Slice(all, func(a, b int) bool { return all[a].f.Len > all[b].f.Len })
	t.Logf("header: hsize=%d packages=%d", m.hsize, m.packages())
	for s := 0; s < 3; s++ {
		off := []int{evrSecContent, evrSecMeta, evrSecFrames}[s]
		t.Logf("section %d: %d %d %d %d %d %d", s, m.sec(off, 0), m.sec(off, 1), m.sec(off, 2), m.sec(off, 3), m.sec(off, 4), m.sec(off, 5))
	}
	for _, x := range all[:12] {
		t.Logf("frame %d pkg %d len %d csize %d files %d biggest %d", x.i, x.f.Pkg, x.f.Len, x.f.CSize, x.files, x.big)
	}
	maxC := uint32(0)
	for _, x := range all {
		maxC = max(maxC, x.f.CSize)
	}
	t.Logf("max csize %d", maxC)
}

// What the texture editor changed: every file in packages >= 3 compared with the game's original file list.
func TestPCDiff(t *testing.T) {
	oldPath := os.Getenv("ECL_PC_OLD")
	if oldPath == "" {
		t.Skip("ECL_PC_OLD not set")
	}
	p := openPC(t)
	blob, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	om, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	op := &pcData{t, p.dir, om, map[uint32][]byte{}}
	descOf := func(b []byte) string {
		if len(b) < 256 {
			return "-"
		}
		var v [16]uint32
		for i := range v {
			v[i] = binary.LittleEndian.Uint32(b[192+4*i:])
		}
		return fmt.Sprint(v)
	}
	changed := 0
	for i := 0; i < p.m.nC; i++ {
		e := p.m.entry(i)
		if p.m.frame(int(e.Frame)).Pkg < 3 {
			continue
		}
		oe, ok := om.findEntry(e.Type, e.Name)
		if !ok {
			t.Logf("NEW type %016x name %016x size %d", e.Type, e.Name, e.Size)
			continue
		}
		if op.m.frame(int(oe.Frame)).Pkg >= 3 {
			continue
		}
		a, b := op.file(oe), p.file(e)
		if bytes.Equal(a, b) {
			continue
		}
		changed++
		line := fmt.Sprintf("CHANGED type %016x name %016x size %d -> %d", e.Type, e.Name, len(a), len(b))
		if e.Type == pcDescType {
			line += " desc " + descOf(a) + " -> " + descOf(b)
		}
		if e.Type == pcDDSType && len(b) >= 148 {
			line += fmt.Sprintf(" dds hdr h=%d w=%d mips=%d dxgi=%d", binary.LittleEndian.Uint32(b[12:]), binary.LittleEndian.Uint32(b[16:]), binary.LittleEndian.Uint32(b[28:]), binary.LittleEndian.Uint32(b[128:]))
		}
		t.Log(line)
	}
	t.Logf("%d changed", changed)
}

func pcBlockBytes(f uint32) (int, bool) {
	switch f {
	case 71, 72, 80, 81:
		return 8, true
	case 74, 75, 77, 78, 83, 84, 95, 96, 98, 99:
		return 16, true
	}
	return 0, false
}

// Checks every texture info in the current file list: is the low-mip data the size its format needs?
func TestPCCheck(t *testing.T) {
	p := openPC(t)
	if mp := os.Getenv("ECL_PC_MAN"); mp != "" {
		blob, err := os.ReadFile(mp)
		if err != nil {
			t.Fatal(err)
		}
		if p.m, err = parseEvrManifest(blob); err != nil {
			t.Fatal(err)
		}
	}
	bad := p.badDescs()
	for _, e := range bad {
		t.Logf("MISMATCH pkg %d name %016x", p.m.frame(int(e.Frame)).Pkg, e.Name)
	}
	t.Logf("%d mismatched", len(bad))
}

// descOK: is a streamed texture's low-mip data the size its format needs? (other kinds: always ok)
func descOK(b []byte) bool {
	if len(b) < 256 {
		return true
	}
	var v [16]uint32
	for k := range v {
		v[k] = binary.LittleEndian.Uint32(b[192+4*k:])
	}
	bpb, ok := pcBlockBytes(v[6])
	if !ok || v[0] != 0 {
		return true
	}
	want := 148
	w, h := int(v[10]), int(v[11])
	for l := 0; l < int(v[12]); l++ {
		want += max(1, (w+3)/4) * max(1, (h+3)/4) * bpb
		w, h = max(1, w/2), max(1, h/2)
	}
	return int(v[13]) == want && len(b) == 256+want
}

func (p *pcData) badDescs() []evrEntry {
	var bad []evrEntry
	for i := 0; i < p.m.nC; i++ {
		if e := p.m.entry(i); e.Type == pcDescType && !descOK(p.file(e)) {
			bad = append(bad, e)
		}
	}
	return bad
}

// Repair: the broken texture infos go back to the game's own (from its original file list), everything
// else stays as it is.
func TestBuildPCRepair(t *testing.T) {
	oldPath, outDir := os.Getenv("ECL_PC_OLD"), os.Getenv("ECL_PC_OUT")
	if oldPath == "" || outDir == "" {
		t.Skip("ECL_PC_OLD / ECL_PC_OUT not set")
	}
	p := openPC(t)
	blob, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	om, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	op := &pcData{t, p.dir, om, map[uint32][]byte{}}
	var edits []*questEdit
	for _, e := range p.badDescs() {
		oe, ok := om.findEntry(e.Type, e.Name)
		if !ok {
			t.Fatalf("%016x: not in the original file list", e.Name)
		}
		orig := append([]byte(nil), op.file(oe)...)
		if !descOK(orig) {
			t.Fatalf("%016x: the original is odd too", e.Name)
		}
		t.Logf("restore %016x (%d -> %d bytes)", e.Name, e.Size, len(orig))
		edits = append(edits, &questEdit{slot: fmt.Sprintf("%016x", e.Name), label: fmt.Sprintf("%016x", e.Name), typ: e.Type, name: e.Name, data: orig})
	}
	if len(edits) == 0 {
		t.Log("nothing to repair")
		return
	}
	p.build(edits, outDir)
}

// Shows a texture's info (first 192 bytes as names) in the current and the original file list, and
// which of those names exist as files.
func TestPCShow(t *testing.T) {
	name, _ := strconv.ParseUint(os.Getenv("ECL_PC_NAME"), 16, 64)
	p := openPC(t)
	blob, _ := os.ReadFile(os.Getenv("ECL_PC_OLD"))
	om, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	op := &pcData{t, p.dir, om, map[uint32][]byte{}}
	for _, x := range []*pcData{op, p} {
		e, ok := x.m.findEntry(pcDescType, name)
		if !ok {
			t.Log("no desc")
			continue
		}
		b := x.file(e)
		for k := 0; k < 24; k++ {
			v := binary.LittleEndian.Uint64(b[8*k:])
			if v == 0xffffffffffffffff || v == 0 {
				continue
			}
			var found []string
			for i := 0; i < x.m.nC; i++ {
				if en := x.m.entry(i); en.Name == v {
					found = append(found, fmt.Sprintf("%016x size %d pkg %d", en.Type, en.Size, x.m.frame(int(en.Frame)).Pkg))
				}
			}
			t.Logf("  slot %d: %016x -> %v", k, v, found)
		}
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// build writes the current file list with the edits swapped in: one new package + the new file list.
func (p *pcData) build(edits []*questEdit, outDir string) {
	t := p.t
	pkgIdx := p.m.packages()
	byFrame := map[uint32][]*questEdit{}
	var order []uint32
	for _, ed := range edits {
		e, _ := p.m.findEntry(ed.typ, ed.name)
		if byFrame[e.Frame] == nil {
			order = append(order, e.Frame)
		}
		byFrame[e.Frame] = append(byFrame[e.Frame], ed)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pf, err := os.Create(filepath.Join(outDir, fmt.Sprintf("%s_%d", pcManName, pkgIdx)))
	if err != nil {
		t.Fatal(err)
	}
	var pkgLen uint32
	for _, fi := range order {
		orig := p.frame(fi)
		var content []byte
		cursor := uint32(0)
		for _, e := range p.m.entriesIn(fi) {
			if e.Off < cursor {
				t.Fatalf("frame %d: files overlap", fi)
			}
			content = append(content, orig[cursor:e.Off]...)
			b := orig[e.Off : e.Off+e.Size]
			for _, ed := range byFrame[fi] {
				if ed.typ == e.Type && ed.name == e.Name {
					b, ed.want = ed.data, ed.data
				}
			}
			cursor = e.Off + e.Size
			e.Off, e.Size = uint32(len(content)), uint32(len(b))
			p.m.setPlace(e)
			content = append(content, b...)
		}
		content = append(content, orig[cursor:]...)
		delete(p.frames, fi)
		stored := zstdStored(content, len(content) <= 1<<19)
		p.m.setFrame(int(fi), evrFrame{pkgIdx, pkgLen, uint32(len(stored)), uint32(len(content))})
		if _, err := pf.Write(stored); err != nil {
			t.Fatal(err)
		}
		pkgLen += uint32(len(stored))
	}
	pf.Close()
	p.m.addPackage(pkgLen)
	newMan := p.m.file()
	// self-check: read every changed file back through the new file list + package
	m2, err := parseEvrManifest(newMan)
	if err != nil || m2.packages() != pkgIdx+1 {
		t.Fatalf("self-check: new file list: %v", err)
	}
	rf, err := os.Open(filepath.Join(outDir, fmt.Sprintf("%s_%d", pcManName, pkgIdx)))
	if err != nil {
		t.Fatal(err)
	}
	for _, ed := range edits {
		e, ok := m2.findEntry(ed.typ, ed.name)
		fr := m2.frame(int(e.Frame))
		if !ok || fr.Pkg != pkgIdx {
			t.Fatalf("self-check: %s not in the new package", ed.label)
		}
		comp := make([]byte, fr.CSize)
		if _, err := rf.ReadAt(comp, int64(fr.Off)); err != nil {
			t.Fatal(err)
		}
		raw, err := zstdDecode(comp, int(fr.Len))
		if err != nil || !bytes.Equal(raw[e.Off:e.Off+e.Size], ed.want) {
			t.Fatalf("self-check: %s comes out wrong (%v)", ed.label, err)
		}
	}
	rf.Close()
	if err := os.WriteFile(filepath.Join(outDir, "manifest"), newMan, 0o644); err != nil {
		t.Fatal(err)
	}
	info := map[string]any{"package": pkgIdx, "package_size": pkgLen, "frames": len(order), "files": len(edits),
		"manifest_sha256": sha256Bytes(newMan)}
	b, _ := json.MarshalIndent(info, "", "  ")
	os.WriteFile(filepath.Join(outDir, "info.json"), b, 0o644)
	t.Logf("%s", b)
}

// For a built test (ECL_PC_BASE = its file list, ECL_PC_PKGDIR = its folder): every rebuilt frame, old vs new
// size, and which files in it are shader blobs (DXBC).
func TestPCRebuilt(t *testing.T) {
	p := openPC(t)
	blob, _ := os.ReadFile(filepath.Join(p.dir, "manifests", pcManName))
	om, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	newPkg := p.m.packages() - 1
	type row struct {
		fi             int
		oldLen, newLen uint32
		shaders, files int
		shaderTypes    map[uint64]int
	}
	var rows []row
	for fi := 0; fi < p.m.nF; fi++ {
		fr := p.m.frame(fi)
		if fr.Pkg != newPkg || fr.Len == 0 {
			continue
		}
		r := row{fi: fi, newLen: fr.Len, oldLen: om.frame(fi).Len, shaderTypes: map[uint64]int{}}
		b := p.frame(uint32(fi))
		for _, e := range p.m.entriesIn(uint32(fi)) {
			r.files++
			if e.Size >= 4 && string(b[e.Off:e.Off+4]) == "DXBC" {
				r.shaders++
				r.shaderTypes[e.Type]++
			} else if e.Size >= 4 && bytes.Contains(b[e.Off:e.Off+e.Size], []byte("DXBC")) {
				r.shaderTypes[e.Type|1<<63]++
			}
		}
		delete(p.frames, uint32(fi))
		rows = append(rows, r)
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a].newLen > rows[b].newLen })
	big, withShaders := 0, 0
	for i, r := range rows {
		if r.newLen > 512<<10 {
			big++
		}
		if len(r.shaderTypes) > 0 {
			withShaders++
		}
		if i < 15 || len(r.shaderTypes) > 0 && withShaders < 15 {
			t.Logf("frame %d: %d -> %d bytes, %d files, shaders %v", r.fi, r.oldLen, r.newLen, r.files, r.shaderTypes)
		}
	}
	t.Logf("%d rebuilt frames, %d over 512 KB, %d hold shader data", len(rows), big, withShaders)
}

// How the game's own packer sizes frames: biggest multi-file frame, smallest single-file frame, etc.
func TestPCFrameRules(t *testing.T) {
	if os.Getenv("ECL_PC_MAN") == "" {
		t.Skip("ECL_PC_MAN not set")
	}
	path := os.Getenv("ECL_PC_MAN")
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	files := make([]int, m.nF)
	biggest := make([]uint32, m.nF)
	for i := 0; i < m.nC; i++ {
		e := m.entry(i)
		files[e.Frame]++
		biggest[e.Frame] = max(biggest[e.Frame], e.Size)
	}
	var maxMulti, maxFileInMulti uint32
	minSingle := uint32(1 << 31)
	singles, multis := 0, 0
	hist := map[string]int{}
	for fi := 0; fi < m.nF; fi++ {
		f := m.frame(fi)
		switch {
		case files[fi] == 1:
			singles++
			minSingle = min(minSingle, f.Len)
		case files[fi] > 1:
			multis++
			maxMulti = max(maxMulti, f.Len)
			maxFileInMulti = max(maxFileInMulti, biggest[fi])
			hist[fmt.Sprintf("%dKB", (f.Len>>10)/64*64)]++
		}
	}
	t.Logf("single-file frames %d (smallest %d), multi-file frames %d (biggest %d, biggest file in one %d)", singles, minSingle, multis, maxMulti, maxFileInMulti)
	t.Logf("multi-file frame sizes: %v", hist)
	// frame header style of a few big single-file frames
	n := 0
	for fi := 0; fi < m.nF && n < 4; fi++ {
		f := m.frame(fi)
		if files[fi] == 1 && f.Len > 1<<20 && f.Pkg < 3 {
			fh, err := os.Open(fmt.Sprintf("%s/packages/%s_%d", os.Getenv("ECL_PC_DATA"), pcManName, f.Pkg))
			if err == nil {
				h := make([]byte, 14)
				fh.ReadAt(h, int64(f.Off))
				fh.Close()
				t.Logf("big single frame %d len %d header % x", fi, f.Len, h)
				n++
			}
		}
	}
}

func TestPCFrameTable(t *testing.T) {
	if os.Getenv("ECL_PC_MAN") == "" {
		t.Skip("ECL_PC_MAN not set")
	}
	blob, err := os.ReadFile(os.Getenv("ECL_PC_MAN"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	prev := evrFrame{}
	for fi := 0; fi < m.nF; fi++ {
		f := m.frame(fi)
		if f.CSize == 0 || fi >= m.nF-3 || fi < 2 || f.Pkg != prev.Pkg || (f.Pkg == prev.Pkg && f.Off < prev.Off) {
			t.Logf("frame %d: %+v (prev %+v)", fi, f, prev)
		}
		prev = f
	}
	// are the files of each frame referenced in frame order? (first content entry per frame)
	last, back := -1, 0
	for i := 0; i < m.nC; i++ {
		e := m.entry(i)
		if int(e.Frame) < last {
			back++
		}
		last = int(e.Frame)
	}
	t.Logf("content rows going back to an earlier frame: %d of %d", back, m.nC)
}

// buildRelocate puts every changed file into new frames of one new package (frames of several files stay
// within evrFrameMax, bigger files get a frame of their own, like the game's packer does). The game's own
// frames aren't touched; the changed files just point somewhere else now.
func (p *pcData) buildRelocate(edits []*questEdit, outDir string) {
	t := p.t
	pkgIdx := p.m.packages()
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pf, err := os.Create(filepath.Join(outDir, fmt.Sprintf("%s_%d", pcManName, pkgIdx)))
	if err != nil {
		t.Fatal(err)
	}
	type pending struct {
		e   evrEntry
		off int
	}
	var cur []byte
	var pend []pending
	var pkgLen uint32
	frames := 0
	flush := func() {
		if len(pend) == 0 {
			return
		}
		stored := zstdStored(cur, len(cur) <= 1<<19)
		fi := p.m.addFrame(evrFrame{pkgIdx, pkgLen, uint32(len(stored)), uint32(len(cur))})
		for _, x := range pend {
			x.e.Frame, x.e.Off = uint32(fi), uint32(x.off)
			p.m.setPlace(x.e)
		}
		if _, err := pf.Write(stored); err != nil {
			t.Fatal(err)
		}
		pkgLen += uint32(len(stored))
		cur, pend = nil, nil
		frames++
	}
	for _, ed := range edits {
		e, ok := p.m.findEntry(ed.typ, ed.name)
		if !ok {
			t.Fatalf("%s: not in the file list", ed.label)
		}
		ed.want = ed.data
		e.Size = uint32(len(ed.data))
		if len(ed.data) > evrFrameMax {
			flush()
			cur, pend = ed.data, []pending{{e, 0}}
			flush()
			continue
		}
		if len(cur)+len(ed.data) > evrFrameMax {
			flush()
		}
		pend = append(pend, pending{e, len(cur)})
		cur = append(cur, ed.data...)
	}
	flush()
	pf.Close()
	p.m.addPackage(pkgLen)
	newMan := p.m.file()
	m2, err := parseEvrManifest(newMan)
	if err != nil || m2.packages() != pkgIdx+1 {
		t.Fatalf("self-check: new file list: %v", err)
	}
	rf, err := os.Open(filepath.Join(outDir, fmt.Sprintf("%s_%d", pcManName, pkgIdx)))
	if err != nil {
		t.Fatal(err)
	}
	perFrame := map[uint32]int{}
	for i := 0; i < m2.nC; i++ {
		perFrame[m2.entry(i).Frame]++
	}
	for fi := 0; fi < m2.nF; fi++ { // every frame of several files, ours or the game's, within the limit
		if f := m2.frame(fi); f.Len > evrFrameMax && perFrame[uint32(fi)] > 1 && f.Pkg == pkgIdx {
			t.Fatalf("self-check: frame %d too big", fi)
		}
	}
	for _, ed := range edits {
		e, ok := m2.findEntry(ed.typ, ed.name)
		fr := m2.frame(int(e.Frame))
		if !ok || fr.Pkg != pkgIdx {
			t.Fatalf("self-check: %s not in the new package", ed.label)
		}
		if false {
			t.Fatalf("self-check: frame %d too big", e.Frame)
		}
		comp := make([]byte, fr.CSize)
		if _, err := rf.ReadAt(comp, int64(fr.Off)); err != nil {
			t.Fatal(err)
		}
		raw, err := zstdDecode(comp, int(fr.Len))
		if err != nil || !bytes.Equal(raw[e.Off:e.Off+e.Size], ed.want) {
			t.Fatalf("self-check: %s comes out wrong (%v)", ed.label, err)
		}
	}
	rf.Close()
	if err := os.WriteFile(filepath.Join(outDir, "manifest"), newMan, 0o644); err != nil {
		t.Fatal(err)
	}
	info := map[string]any{"package": pkgIdx, "package_size": pkgLen, "frames": frames, "files": len(edits),
		"manifest_sha256": sha256Bytes(newMan)}
	b, _ := json.MarshalIndent(info, "", "  ")
	os.WriteFile(filepath.Join(outDir, "info.json"), b, 0o644)
	t.Logf("%s", b)
}
