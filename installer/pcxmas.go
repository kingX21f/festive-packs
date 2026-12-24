package main

// The Christmas screens and tags on PC, written into Echo VR's own files.
//
// The asset_patches folder only works while nEVR loads its asset-patches plugin, and newer nEVR builds
// refuse it (and a settings file nEVR can't read turns every plugin off). So the same screens and tags
// also go into the game's data, the way the PC body pillow does: one new package plus a new file list
// that points at it. The game's own packages are never changed; the file list as it was is kept in this
// app's folder, and removing puts it back.
//
// Nothing new is published for this: the pictures are the ones the app already downloads for
// asset_patches (our own art), and the texture info for a screen comes from EchoVRCE's own folder.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const pcPatchTexType = 0xb3ebe9e0bf0eb81f // what EchoVRCE's asset list calls a texture (buffer 0 = info, 1 = picture)

// pcDataState is what this app wrote into one PC copy's game files.
type pcDataState struct {
	Data        string `json:"data"`     // the _data\...\win10 folder
	OrigSHA     string `json:"orig_sha"` // file list before (kept in Backup)
	ModSHA      string `json:"mod_sha"`  // file list with the Christmas files
	Backup      string `json:"backup"`
	Package     uint32 `json:"package"`
	PackageSize int    `json:"package_size"`
	Aside       string `json:"aside,omitempty"` // another tool's unused file that had our package's name
	Key         string `json:"key"`             // which pictures are in
	Files       int    `json:"files"`
	When        string `json:"when"`
}

// pcDataFile: one file to put into the game's data.
type pcDataFile struct {
	label string
	typ   uint64
	name  uint64
	path  string // the picture or texture info on disk
	sha   string
	desc  string // pictures: the texture info that will describe it ("" = the game's own)
}

// pcDataWanted lists the files from what the asset-patch side of the app has put in place.
func pcDataWanted(ap string, l *Latest, t *Target) []pcDataFile {
	manB, err := os.ReadFile(filepath.Join(ap, "manifest.json"))
	if err != nil {
		return nil
	}
	_, theirs, _, err := splitPCPatches(string(manB))
	if err != nil {
		return nil
	}
	hexU := func(v any) (uint64, bool) {
		s, _ := v.(string)
		n, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(s), "0x"), 16, 64)
		return n, err == nil
	}
	bufIdx := func(v any) int {
		if f, ok := v.(float64); ok {
			return int(f)
		}
		return -1
	}
	var out []pcDataFile
	if l.PC != nil {
		for _, e := range l.PC.Files {
			if t.Applied[e.Slot] != e.SHA256 {
				continue // the asset-patch side didn't put this one in (EchoVRCE changed it, or it failed)
			}
			pic := filepath.Join(ap, xmasFolder, e.Slot)
			if h, _ := sha256File(pic); h != e.SHA256 {
				continue
			}
			var name uint64
			found := false
			for _, p := range theirs {
				f, _ := p["file"].(string)
				typ, ok1 := hexU(p["type_hash"])
				n, ok2 := hexU(p["name_hash"])
				if ok1 && ok2 && typ == pcPatchTexType && bufIdx(p["buffer_index"]) == 1 &&
					(f == "posters/"+e.Slot || f == xmasFolder+"/"+e.Slot) {
					name, found = n, true
					break
				}
			}
			if !found {
				continue
			}
			// EchoVRCE's own texture info for this screen, when it brings one (its picture has another format)
			desc := ""
			for _, p := range theirs {
				f, _ := p["file"].(string)
				typ, ok1 := hexU(p["type_hash"])
				n, ok2 := hexU(p["name_hash"])
				if ok1 && ok2 && typ == pcPatchTexType && n == name && bufIdx(p["buffer_index"]) == 0 && strings.HasPrefix(f, "posters/") {
					desc = filepath.Join(ap, filepath.FromSlash(f))
				}
			}
			if desc != "" {
				h, err := sha256File(desc)
				if err != nil {
					continue
				}
				out = append(out, pcDataFile{label: e.name() + " (texture info)", typ: pcTexDescType, name: name, path: desc, sha: h})
			}
			out = append(out, pcDataFile{label: e.name(), typ: pcTexDDSType, name: name, path: pic, sha: e.SHA256, desc: desc})
		}
	}
	for _, e := range l.PCPatches {
		typ, err1 := strconv.ParseUint(e.Type, 16, 64)
		name, err2 := strconv.ParseUint(e.Name, 16, 64)
		if err1 != nil || err2 != nil || typ != pcPatchTexType || e.Buffer != 1 {
			continue
		}
		p := filepath.Join(ap, extraFolder, e.Slot)
		if h, _ := sha256File(p); h != e.SHA256 {
			continue
		}
		out = append(out, pcDataFile{label: e.name(), typ: pcTexDDSType, name: name, path: p, sha: e.SHA256})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].typ != out[j].typ {
			return out[i].typ < out[j].typ
		}
		return out[i].name < out[j].name
	})
	return out
}

func pcDataKey(files []pcDataFile) string {
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "%016x %016x %s\n", f.typ, f.name, f.sha)
	}
	return "d1:" + sha256Bytes([]byte(b.String()))[:32]
}

// ddsFitsDesc: does a whole-texture DDS match the texture info the game will read with it?
func ddsFitsDesc(desc, dds []byte) bool {
	if len(desc) < 256 || len(dds) < 128 || string(dds[:4]) != "DDS " {
		return false
	}
	le := binary.LittleEndian
	v := func(k int) uint32 { return le.Uint32(desc[192+4*k:]) }
	h, w, mips := le.Uint32(dds[12:]), le.Uint32(dds[16:]), max(1, le.Uint32(dds[28:]))
	return v(0) == 1 && v(1) == w && v(2) == h && max(1, v(3)) == mips
}

func pcDataBackupPath(root, sha string) string {
	return filepath.Join(stateDir(), "backups", sha256Bytes([]byte(strings.ToLower(filepath.Clean(root))))[:12]+"-"+sha[:16]+".manifest")
}

// applyPCData puts the Christmas files into one PC copy's game data (or brings them up to date).
func applyPCData(root, ap string, l *Latest, t *Target) (string, error) {
	data, err := pcDataDir(root)
	if err != nil {
		return "", nil // nothing to do in a folder without the game's data
	}
	want := pcDataWanted(ap, l, t)
	key := pcDataKey(want)
	mpath := filepath.Join(data, "manifests", pillowManifest)
	cur, err := os.ReadFile(mpath)
	if err != nil {
		return "", fmt.Errorf("couldn't read Echo VR's file list: %w", err)
	}
	curSHA := sha256Bytes(cur)
	old := t.Data
	if old != nil && old.Data != data {
		_ = os.Remove(old.Backup) // the game moved; what was recorded is for a folder that isn't there
		old, t.Data = nil, nil
	}
	if old != nil && curSHA == old.ModSHA && old.Key == key {
		return fmt.Sprintf("%d file(s) in the game files", old.Files), nil
	}
	if len(want) == 0 && old == nil {
		return "", nil
	}
	if err := checkWritable(filepath.Join(data, "packages")); err != nil {
		return "", err
	}
	if err := checkWritable(filepath.Join(data, "manifests")); err != nil {
		return "", err
	}
	base, replacing := cur, false
	switch {
	case old != nil && curSHA == old.ModSHA:
		b, err := os.ReadFile(old.Backup)
		if err != nil || sha256Bytes(b) != old.OrigSHA {
			return "", errors.New("the copy of Echo VR's file list from before is missing, so the game files can't be updated safely (remove the add-on, verify the game's files in the launcher, then install again)")
		}
		base, replacing = b, true
	case old != nil && curSHA == old.OrigSHA:
		// our package isn't used any more (the file list went back); start over from it
	case old != nil:
		if m, err := parseEvrManifest(cur); err == nil && m.packages() > old.Package {
			return "another mod changed the game files after the Christmas files went in - left as it is", nil
		}
		say("  Echo VR's file list changed (game update?) - starting from the new one.")
	}

	m, err := parseEvrManifest(base)
	if err != nil {
		return "", fmt.Errorf("Echo VR's file list isn't readable: %w", err)
	}
	pkgIdx := m.packages()
	files := map[uint32]*os.File{}
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	cache := map[uint32][]byte{}
	readFrame := func(fi uint32) ([]byte, error) {
		if b, ok := cache[fi]; ok {
			return b, nil
		}
		fr := m.frame(int(fi))
		if fr.Pkg >= pkgIdx {
			return nil, errors.New("Echo VR's file list points at a package that isn't there")
		}
		f := files[fr.Pkg]
		if f == nil {
			if f, err = os.Open(pcPkgPath(data, fr.Pkg)); err != nil {
				return nil, fmt.Errorf("couldn't read Echo VR's data: %w", err)
			}
			files[fr.Pkg] = f
		}
		comp := make([]byte, fr.CSize)
		if _, err := f.ReadAt(comp, int64(fr.Off)); err != nil {
			return nil, fmt.Errorf("couldn't read Echo VR's data: %w", err)
		}
		b, err := zstdDecode(comp, int(fr.Len))
		if err != nil {
			return nil, fmt.Errorf("couldn't read Echo VR's data: %w", err)
		}
		if len(b) <= 8<<20 {
			cache[fi] = b
		}
		return b, nil
	}
	readEntry := func(typ, name uint64) ([]byte, bool, error) {
		e, ok := m.findEntry(typ, name)
		if !ok {
			return nil, false, nil
		}
		b, err := readFrame(e.Frame)
		if err != nil {
			return nil, true, err
		}
		if int(e.Off)+int(e.Size) > len(b) {
			return nil, true, errors.New("Echo VR's data isn't laid out as expected")
		}
		return b[e.Off : e.Off+e.Size], true, nil
	}

	var edits []*questEdit
	present := 0
	leftOut := map[uint64]bool{} // pictures that can't go in: their texture info stays out too
	for _, f := range want {
		if f.typ != pcTexDDSType {
			continue
		}
		data, err := os.ReadFile(f.path)
		ok := err == nil && sha256Bytes(data) == f.sha
		if ok {
			info, has, err := readEntry(pcTexDescType, f.name)
			if err != nil {
				return "", err
			}
			if f.desc != "" {
				info, err = os.ReadFile(f.desc)
				has = err == nil
			}
			if _, inGame, _ := readEntry(f.typ, f.name); !inGame {
				say("  %s: not in this version of Echo VR - left out", f.label)
				ok = false
			} else if !has || !ddsFitsDesc(info, data) {
				say("  %s: Echo VR describes this texture differently - left out", f.label)
				ok = false
			}
		} else {
			say("  %s: its file changed on disk - left out", f.label)
		}
		if !ok {
			leftOut[f.name] = true
		}
	}
	for _, f := range want {
		if leftOut[f.name] {
			continue
		}
		data, err := os.ReadFile(f.path)
		if err != nil || sha256Bytes(data) != f.sha {
			say("  %s: its file changed on disk - left out", f.label)
			continue
		}
		curB, ok, err := readEntry(f.typ, f.name)
		if err != nil {
			return "", err
		}
		if !ok {
			say("  %s: not in this version of Echo VR - left out", f.label)
			continue
		}
		if string(curB) == string(data) {
			present++
			continue // already in the game's files (another mod or an earlier install put the same file in)
		}
		edits = append(edits, &questEdit{slot: fmt.Sprintf("xmas_%016x_%016x", f.typ, f.name), label: f.label, typ: f.typ, name: f.name, data: data})
	}

	if len(edits) == 0 {
		if replacing { // everything is in the game's files without us now: take our package back out
			if err := writeAtomic(mpath, base); err != nil {
				return "", fmt.Errorf("couldn't write to the game folder: %w", err)
			}
		}
		if old != nil {
			old.removePackage()
			old.putBack()
			_ = os.Remove(old.Backup)
			t.Data = nil
		}
		if present > 0 {
			return fmt.Sprintf("%d file(s) already in the game files", present), nil
		}
		return "", nil
	}

	pkg, err := buildPackage(m, pkgIdx, edits, readFrame)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		f.Close()
	}
	files = map[uint32]*os.File{}
	cache = nil
	m.addPackage(uint32(len(pkg)))
	newMan := m.file()
	if err := checkQuestBuild(newMan, pkg, pkgIdx, edits); err != nil {
		return "", fmt.Errorf("self-check failed, nothing was changed: %w", err)
	}

	ns := &pcDataState{Data: data, OrigSHA: sha256Bytes(base), Backup: pcDataBackupPath(root, sha256Bytes(base))}
	if !replacing {
		_ = os.MkdirAll(filepath.Dir(ns.Backup), 0o755)
		if b, err := os.ReadFile(ns.Backup); err != nil || sha256Bytes(b) != ns.OrigSHA {
			if err := writeAtomic(ns.Backup, base); err != nil {
				return "", fmt.Errorf("couldn't save a copy of Echo VR's file list: %w", err)
			}
		}
	}
	say("  Copying %d MB of Christmas files into the game's data...", (len(pkg)+len(newMan))>>20)
	// the package first (nothing points at it yet), then the file list. When the files are being
	// updated, the file list from before goes back first, so it never points at a package being rewritten.
	if replacing {
		if err := writeAtomic(mpath, base); err != nil {
			return "", fmt.Errorf("couldn't write to the game folder: %w", err)
		}
	}
	pp := pcPkgPath(data, pkgIdx)
	ours := old != nil && old.Package == pkgIdx
	if ours && old.Aside != "" {
		ns.Aside = old.Aside
	}
	if exists(pp) && !ours {
		aside := pp + ".before-xmas"
		if exists(aside) {
			return "", fmt.Errorf("%s is in the way - move it out of the game folder and try again", filepath.Base(pp))
		}
		if err := os.Rename(pp, aside); err != nil {
			return "", fmt.Errorf("couldn't write to the game folder: %w", err)
		}
		ns.Aside = aside
		say("  Kept an unused %s from another tool as %s.", filepath.Base(pp), filepath.Base(aside))
	}
	if err := writeAtomic(pp, pkg); err != nil {
		ns.putBack()
		return "", fmt.Errorf("couldn't write to the game folder: %w", err)
	}
	if err := writeAtomic(mpath, newMan); err != nil {
		_ = os.Remove(pp)
		ns.putBack()
		if replacing {
			t.Data = nil
		}
		return "", fmt.Errorf("couldn't write to the game folder: %w", err)
	}
	if sha, _ := sha256File(mpath); sha != sha256Bytes(newMan) {
		_ = writeAtomic(mpath, base)
		_ = os.Remove(pp)
		ns.putBack()
		if replacing {
			t.Data = nil
		}
		return "", errors.New("Echo VR's file list didn't save right - the game files are as they were")
	}
	if old != nil && old.Package > pkgIdx { // from an earlier install, nothing points at it now
		old.removePackage()
		old.putBack()
	}
	if old != nil && old.Backup != ns.Backup {
		_ = os.Remove(old.Backup)
	}
	ns.ModSHA, ns.Package, ns.PackageSize = sha256Bytes(newMan), pkgIdx, len(pkg)
	ns.Key, ns.Files, ns.When = key, len(edits)+present, time.Now().Format(time.RFC3339)
	t.Data = ns
	return fmt.Sprintf("%d file(s) in the game files", ns.Files), nil
}

// removePCData takes the Christmas files back out of one PC copy's game data.
func removePCData(root string, t *Target) error {
	ds := t.Data
	if ds == nil {
		return nil
	}
	mpath := filepath.Join(ds.Data, "manifests", pillowManifest)
	cur, err := os.ReadFile(mpath)
	if err != nil {
		t.Data = nil // the game's data isn't there any more: nothing to undo
		_ = os.Remove(ds.Backup)
		return nil
	}
	switch sha := sha256Bytes(cur); {
	case sha == ds.ModSHA:
		orig, err := os.ReadFile(ds.Backup)
		if err != nil || sha256Bytes(orig) != ds.OrigSHA {
			return errors.New("the copy of Echo VR's file list from before is missing - verify the game's files in the launcher to get Echo VR's own files back")
		}
		if err := checkWritable(filepath.Join(ds.Data, "manifests")); err != nil {
			return err
		}
		if err := writeAtomic(mpath, orig); err != nil {
			return fmt.Errorf("couldn't write to the game folder: %w", err)
		}
		if back, _ := sha256File(mpath); back != ds.OrigSHA {
			return errors.New("Echo VR's file list didn't come back right - try again")
		}
	case sha == ds.OrigSHA:
		// already back
	default:
		if m, err := parseEvrManifest(cur); err == nil && m.packages() > ds.Package {
			return errors.New("another mod changed the game files after the Christmas files went in. Take that mod off first, then remove again")
		}
		// the game was updated or repaired since: our package isn't used
	}
	ds.removePackage()
	ds.putBack()
	_ = os.Remove(ds.Backup)
	t.Data = nil
	return nil
}

// removePackage deletes our package file (only if it is still the one we wrote).
func (ds *pcDataState) removePackage() {
	p := pcPkgPath(ds.Data, ds.Package)
	if fi, err := os.Stat(p); err == nil && int(fi.Size()) == ds.PackageSize {
		_ = os.Remove(p)
	}
}

func (ds *pcDataState) putBack() {
	if ds.Aside == "" {
		return
	}
	pp := strings.TrimSuffix(ds.Aside, ".before-xmas")
	if exists(ds.Aside) && !exists(pp) {
		_ = os.Rename(ds.Aside, pp)
	}
	ds.Aside = ""
}
