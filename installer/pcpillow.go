package main

// The body pillow on PC: the same pillow on the PC game's default booster.
//
// Echo VR on PC keeps its files in _data\<build>\rad15\win10: a file list (manifests\48037dc70b0ecab2)
// and packages (packages\48037dc70b0ecab2_<n>). Putting the pillow on writes the changed files into one
// new package and a new file list that points at it - the game's own packages are never changed. The
// file list as it was is kept in this app's folder, and putting it back takes the pillow off again.
//
// What ships in the app is only our own data: the pillow's model buffer, its bounds, and which of the
// booster's own textures each material slot uses. Each change is checked: the result must match what it
// gives on Echo VR's own files (or the PC cat test's, which differ only in the same places). Textures are
// made here from the picked picture. Only looks change: hit shapes and movement stay as they are.

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pcTexDescType   = 0x4a4c32c49300b8a0 // PC texture info (256-byte header + a DDS with the small mip levels)
	pcTexDDSType    = 0xbeac1969cb7b8861 // PC texture kept whole as a DDS
	pcTexStreamType = 0xae49fad43254367a // PC streamed mip level
	pcPillowShape   = "pc1"              // bump when the shipped PC shape changes
)

type pcMeshEntry struct {
	Label  string `json:"label"`
	Type   string `json:"type"`
	Name   string `json:"name"`
	Size   int    `json:"size"`
	File   string `json:"file,omitempty"` // the whole file (our own data)
	Writes []struct {
		Off int    `json:"off"`
		Hex string `json:"hex"`
	} `json:"writes,omitempty"`
	ResultSHA string `json:"result_sha256"`
}

type pcTexEntry struct {
	Slot      int    `json:"slot"`
	Kind      string `json:"kind"` // picture | black | pack | mask | normal
	Name      string `json:"name"`
	File      string `json:"file"` // desc (info + small levels, the big ones streamed) | dds (all in one file)
	Size      int    `json:"size"`
	Head      int    `json:"head"` // bytes before the pixels
	HeadSHA   string `json:"head_sha256"`
	Fmt       string `json:"fmt"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Mips      int    `json:"mips"`
	TailMips  int    `json:"tail_mips"`
	TailWidth int    `json:"tail_width"`
	Streams   []struct {
		Name   string `json:"name"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Size   int    `json:"size"`
	} `json:"streams"`
}

// colours of the plain textures
var pcPlain = map[string][4]uint8{
	"black":  {0, 0, 0, 255},
	"pack":   {127, 255, 255, 255},
	"mask":   {0, 150, 0, 255}, // not shiny
	"normal": {128, 128, 255, 255},
}

// pcPillowEdits returns the changes that put the pillow on a PC copy: all of them, or an error.
func pcPillowEdits(m *evrManifest, readFile func(evrEntry) ([]byte, error), p *PillowState) ([]*questEdit, error) {
	var mesh []pcMeshEntry
	var texs []pcTexEntry
	if err := pillowAsset("pc/mesh.json", &mesh); err != nil {
		return nil, err
	}
	if err := pillowAsset("pc/textures.json", &texs); err != nil {
		return nil, err
	}
	notThis := errors.New("this copy of Echo VR has a booster the pillow wasn't made for (another mod may have changed it)")
	damaged := errors.New("the pillow's files in this app are damaged")
	hexName := func(s string) (uint64, error) { return strconv.ParseUint(s, 16, 64) }
	var edits []*questEdit
	for _, me := range mesh {
		typ, err1 := hexName(me.Type)
		name, err2 := hexName(me.Name)
		if err1 != nil || err2 != nil {
			return nil, damaged
		}
		e, ok := m.findEntry(typ, name)
		if !ok || int(e.Size) != me.Size {
			return nil, notThis
		}
		var whole []byte
		if me.File != "" {
			b, err := gunzipAsset("pc/" + me.File)
			if err != nil || len(b) != me.Size || sha256Bytes(b) != me.ResultSHA {
				return nil, damaged
			}
			whole = b
		}
		type write struct {
			off int
			b   []byte
		}
		var ws []write
		for _, w := range me.Writes {
			b, err := hex.DecodeString(w.Hex)
			if err != nil || w.Off < 0 || w.Off+len(b) > me.Size {
				return nil, damaged
			}
			ws = append(ws, write{w.Off, b})
		}
		want, size := me.ResultSHA, me.Size // (go 1.21: the loop variable is shared, so copy what the patch needs)
		edits = append(edits, &questEdit{slot: "pillow_pc_" + me.Type + "_" + me.Name, label: "body pillow " + me.Label, typ: typ, name: name,
			patch: func(old []byte) ([]byte, error) {
				if len(old) != size {
					return nil, notThis
				}
				out := append([]byte(nil), old...)
				if whole != nil {
					out = append([]byte(nil), whole...)
				}
				for _, w := range ws {
					copy(out[w.off:], w.b)
				}
				if sha256Bytes(out) != want {
					return nil, notThis
				}
				return out, nil
			}})
	}

	// textures: the picture's mip levels once, the plain ones as single-colour blocks
	var levels []rgbaPic
	for _, te := range texs {
		if te.Kind == "picture" && levels == nil {
			pic, err := loadPillowPicture(p)
			if err != nil {
				return nil, err
			}
			if te.Width != pillowTex || te.Height != pillowTex || te.Fmt != "BC3_SRGB" {
				return nil, notThis
			}
			levels = mipLevels(pic, te.Mips)
		}
	}
	chain := func(te pcTexEntry, first, n int) ([]byte, error) {
		if te.Kind == "picture" {
			return bc3Chain(levels, first, n), nil
		}
		c, ok := pcPlain[te.Kind]
		if !ok {
			return nil, damaged
		}
		return bcSolidChain(te.Fmt, c, te.Width, te.Height, first, n)
	}
	for _, te := range texs {
		name, err := hexName(te.Name)
		if err != nil || bcBlockBytes(te.Fmt) == 0 {
			return nil, damaged
		}
		nst := len(te.Streams)
		typ, first := uint64(pcTexDescType), nst
		if te.File == "dds" {
			typ, first = pcTexDDSType, 0
		}
		e, ok := m.findEntry(typ, name)
		if !ok || int(e.Size) != te.Size {
			return nil, notThis
		}
		old, err := readFile(e)
		if err != nil {
			return nil, err
		}
		if len(old) != te.Size || sha256Bytes(old[:te.Head]) != te.HeadSHA {
			return nil, notThis
		}
		px, err := chain(te, first, te.Mips-first)
		if err != nil {
			return nil, err
		}
		if te.Head+len(px) != te.Size {
			return nil, errors.New("the pillow's texture came out the wrong size")
		}
		head := append([]byte(nil), old[:te.Head]...)
		data := append(head, px...)
		headSHA := te.HeadSHA
		edits = append(edits, &questEdit{slot: "pillow_pc_tex_" + te.Name, label: fmt.Sprintf("body pillow texture %d", te.Slot), typ: typ, name: name,
			patch: func(cur []byte) ([]byte, error) {
				if len(cur) != len(data) || sha256Bytes(cur[:len(head)]) != headSHA {
					return nil, notThis
				}
				return data, nil
			}})
		if te.File == "dds" {
			continue
		}
		le := binary.LittleEndian
		for j, s := range te.Streams {
			sn, err := hexName(s.Name)
			if err != nil || len(old) < 192 || le.Uint64(old[8*(8+j):]) != sn {
				return nil, notThis
			}
			lvl := nst - 1 - j // stream 0 is the smallest of the streamed levels
			if max(1, te.Width>>lvl) != s.Width || bcLevelSize(te.Fmt, s.Width, s.Height) != s.Size {
				return nil, damaged
			}
			se, ok := m.findEntry(pcTexStreamType, sn)
			if !ok || int(se.Size) != s.Size {
				return nil, notThis
			}
			lv, err := chain(te, lvl, 1)
			if err != nil {
				return nil, err
			}
			edits = append(edits, &questEdit{slot: "pillow_pc_" + s.Name, label: fmt.Sprintf("body pillow texture %d (%d)", te.Slot, s.Width),
				typ: pcTexStreamType, name: sn, data: lv})
		}
	}
	return edits, nil
}

// ---------------------------------------------------------------- one PC copy of the game

// pcPillowState is what this app put on one PC copy of Echo VR.
type pcPillowState struct {
	Root        string       `json:"root"`
	Data        string       `json:"data"`     // the _data\...\win10 folder
	OrigSHA     string       `json:"orig_sha"` // file list before the pillow (kept in Backup)
	ModSHA      string       `json:"mod_sha"`  // file list with the pillow
	Backup      string       `json:"backup"`
	Package     uint32       `json:"package"`
	PackageSize int          `json:"package_size"`
	Aside       string       `json:"aside,omitempty"` // another tool's unused file that had our package's name, put back on remove
	Key         string       `json:"key"`             // shape + picture
	Pillow      *PillowState `json:"pillow"`
	When        string       `json:"when"`
}

// pcStateDir holds what the PC pillow needs to come off again (file list backups). It is kept beside the
// Christmas app's folder, not in it, so uninstalling the Christmas app never takes it away.
func pcStateDir() string { return filepath.Join(filepath.Dir(stateDir()), "EchoBodyPillow", "pc") }

func pcStatePath(root string) string {
	return filepath.Join(pcStateDir(), sha256Bytes([]byte(strings.ToLower(filepath.Clean(root))))[:16]+".json")
}

func loadPCPillow(root string) *pcPillowState {
	b, err := os.ReadFile(pcStatePath(root))
	if err != nil {
		return nil
	}
	var ps pcPillowState
	if json.Unmarshal(b, &ps) != nil {
		return nil
	}
	return &ps
}

func (ps *pcPillowState) save() error {
	b, _ := json.MarshalIndent(ps, "", "  ")
	_ = os.MkdirAll(pcStateDir(), 0o755)
	return writeAtomic(pcStatePath(ps.Root), b)
}

// pcDataDir finds the folder with Echo VR's PC file list in a game folder.
func pcDataDir(root string) (string, error) {
	ms, _ := filepath.Glob(filepath.Join(root, "_data", "*", "rad15", "win10", "manifests", pillowManifest))
	sort.Strings(ms)
	if len(ms) == 0 {
		return "", errors.New("Echo VR's data isn't in this game folder")
	}
	return filepath.Dir(filepath.Dir(ms[len(ms)-1])), nil
}

func pcPkgPath(data string, i uint32) string {
	return filepath.Join(data, "packages", fmt.Sprintf("%s_%d", pillowManifest, i))
}

// pcPillowStatus: "on" (this app's pillow is in), "" (not), "changed" (it was in, then something else
// changed Echo VR's file list).
func pcPillowStatus(root string) string {
	ps := loadPCPillow(root)
	if ps == nil {
		return ""
	}
	sha, err := sha256File(filepath.Join(ps.Data, "manifests", pillowManifest))
	switch {
	case err != nil:
		return ""
	case sha == ps.ModSHA:
		return "on"
	case sha == ps.OrigSHA:
		return ""
	}
	return "changed"
}

// pcPillowInstall puts the pillow (picture p) on one PC copy of Echo VR, or swaps its picture.
func pcPillowInstall(root string, p *PillowState) error {
	if p == nil {
		return errors.New("pick a picture for the pillow first")
	}
	if echoRunning() {
		return errors.New("close Echo VR first, then try again")
	}
	data, err := pcDataDir(root)
	if err != nil {
		return err
	}
	mpath := filepath.Join(data, "manifests", pillowManifest)
	cur, err := os.ReadFile(mpath)
	if err != nil {
		return fmt.Errorf("couldn't read Echo VR's file list: %w", err)
	}
	curSHA := sha256Bytes(cur)
	ps := loadPCPillow(root)
	old := ps
	base, replacing := cur, false
	if ps != nil && ps.Data == data && curSHA == ps.ModSHA {
		replacing = true
		b, err := os.ReadFile(ps.Backup)
		if err != nil || sha256Bytes(b) != ps.OrigSHA {
			return errors.New("this PC lost its copy of Echo VR's original file list, so the pillow can't be changed safely - verify the game's files in the Meta app to get Echo VR's own files back")
		}
		base = b
	} else {
		if ps != nil && curSHA != ps.OrigSHA {
			if m, err := parseEvrManifest(cur); err == nil && m.packages() > ps.Package {
				return errors.New("something else changed Echo VR's files after the pillow went on. Take that change off first, then try again")
			}
			say("Echo VR's file list was changed since the pillow went on - starting from the current one.")
		}
		ps = &pcPillowState{Root: root, Data: data, OrigSHA: curSHA,
			Backup: filepath.Join(pcStateDir(), sha256Bytes([]byte(strings.ToLower(filepath.Clean(root))))[:16]+"-"+curSHA[:16]+".manifest")}
		_ = os.MkdirAll(pcStateDir(), 0o755)
		if err := writeAtomic(ps.Backup, cur); err != nil {
			return fmt.Errorf("couldn't save a backup of Echo VR's file list: %w", err)
		}
	}
	m, err := parseEvrManifest(base)
	if err != nil {
		return err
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
		cache[fi] = b
		return b, nil
	}
	readFile := func(e evrEntry) ([]byte, error) {
		b, err := readFrame(e.Frame)
		if err != nil {
			return nil, err
		}
		if int(e.Off)+int(e.Size) > len(b) {
			return nil, errors.New("Echo VR's data isn't laid out as expected")
		}
		return b[e.Off : e.Off+e.Size], nil
	}
	say("Making the body pillow for %s...", root)
	edits, err := pcPillowEdits(m, readFile, p)
	if err != nil {
		return err
	}
	pkg, err := buildPackage(m, pkgIdx, edits, readFrame)
	if err != nil {
		return err
	}
	for _, f := range files {
		f.Close()
	}
	files = map[uint32]*os.File{}
	m.addPackage(uint32(len(pkg)))
	newMan := m.file()
	if err := checkQuestBuild(newMan, pkg, pkgIdx, edits); err != nil {
		return fmt.Errorf("self-check failed, nothing was changed: %w", err)
	}

	// the package first (nothing points at it yet), then the file list. When this swaps the picture of a
	// pillow that is on, the file list without the pillow goes back first, so the game's list never
	// points at a package that is being rewritten.
	say("Copying %d MB into the game folder...", (len(pkg)+len(newMan))>>20)
	if replacing {
		if err := writeAtomic(mpath, base); err != nil {
			return fmt.Errorf("couldn't write to the game folder: %w", err)
		}
	}
	pp := pcPkgPath(data, pkgIdx)
	if old != nil && old.Aside != "" && old.Package == pkgIdx && old.Data == data {
		ps.Aside = old.Aside
	}
	if ours := old != nil && old.Data == data && old.Package == pkgIdx; exists(pp) && !ours {
		// a package file nothing in the file list uses (left by another tool): keep it, it goes back on remove
		aside := pp + ".before-pillow"
		if exists(aside) {
			return fmt.Errorf("%s is in the way - move it out of the game folder and try again", filepath.Base(pp))
		}
		if err := os.Rename(pp, aside); err != nil {
			return fmt.Errorf("couldn't write to the game folder: %w", err)
		}
		ps.Aside = aside
		say("Kept an unused %s from another tool as %s.", filepath.Base(pp), filepath.Base(aside))
	}
	if err := writeAtomic(pp, pkg); err != nil {
		ps.putBack()
		return fmt.Errorf("couldn't write to the game folder: %w", err)
	}
	if err := writeAtomic(mpath, newMan); err != nil {
		_ = os.Remove(pp)
		ps.putBack()
		if replacing {
			_ = ps.forget()
		}
		return fmt.Errorf("couldn't write to the game folder: %w", err)
	}
	if sha, _ := sha256File(mpath); sha != sha256Bytes(newMan) {
		_ = writeAtomic(mpath, base)
		_ = os.Remove(pp)
		ps.putBack()
		if replacing {
			_ = ps.forget()
		}
		return errors.New("Echo VR's file list didn't save right - the pillow is off")
	}
	if old != nil && old.Package > pkgIdx && old.Data == data { // left over from an earlier pillow, nothing points at it now
		_ = os.Remove(pcPkgPath(data, old.Package))
		old.putBack()
	}
	if old != nil && old.Backup != ps.Backup {
		_ = os.Remove(old.Backup)
	}
	ps.ModSHA, ps.Package, ps.PackageSize = sha256Bytes(newMan), pkgIdx, len(pkg)
	ps.Key, ps.Pillow, ps.When = pcPillowShape+":"+pillowKey(p), keepPicture(p), time.Now().Format(time.RFC3339)
	if err := ps.save(); err != nil {
		return err
	}
	say("PC: the body pillow is on the default booster in %s.", root)
	return nil
}

// pcPillowRemove takes the pillow off one PC copy of Echo VR.
func pcPillowRemove(root string) error {
	ps := loadPCPillow(root)
	if ps == nil {
		say("There's no body pillow from this app in %s.", root)
		return nil
	}
	if echoRunning() {
		return errors.New("close Echo VR first, then try again")
	}
	mpath := filepath.Join(ps.Data, "manifests", pillowManifest)
	cur, err := os.ReadFile(mpath)
	if err != nil {
		say("PC: Echo VR's data isn't there any more in %s - nothing to undo.", root)
		return ps.forget()
	}
	switch sha := sha256Bytes(cur); {
	case sha == ps.ModSHA:
		orig, err := os.ReadFile(ps.Backup)
		if err != nil || sha256Bytes(orig) != ps.OrigSHA {
			return errors.New("this PC lost its copy of Echo VR's original file list - verify the game's files in the Meta app to get Echo VR's own files back")
		}
		if err := writeAtomic(mpath, orig); err != nil {
			return fmt.Errorf("couldn't write to the game folder: %w", err)
		}
		if back, _ := sha256File(mpath); back != ps.OrigSHA {
			return errors.New("Echo VR's file list didn't come back right - try again")
		}
		_ = os.Remove(pcPkgPath(ps.Data, ps.Package))
		ps.putBack()
		say("PC: the default booster is back to normal in %s.", root)
	case sha == ps.OrigSHA:
		_ = os.Remove(pcPkgPath(ps.Data, ps.Package))
		ps.putBack()
		say("PC: the default booster was already back to normal in %s.", root)
	default:
		m, err := parseEvrManifest(cur)
		if err == nil && m.packages() > ps.Package {
			return errors.New("something else changed Echo VR's files after the pillow went on. Take that change off first, then try again")
		}
		_ = os.Remove(pcPkgPath(ps.Data, ps.Package))
		ps.putBack()
		say("PC: Echo VR's file list was changed since, so the pillow was already gone from %s.", root)
	}
	return ps.forget()
}

// putBack returns another tool's file that was moved aside for our package (once our package is gone).
func (ps *pcPillowState) putBack() {
	if ps.Aside == "" {
		return
	}
	pp := strings.TrimSuffix(ps.Aside, ".before-pillow")
	if exists(ps.Aside) {
		_ = os.Remove(pp)
		_ = os.Rename(ps.Aside, pp)
	}
	ps.Aside = ""
}

func (ps *pcPillowState) forget() error {
	_ = os.Remove(ps.Backup)
	if err := os.Remove(pcStatePath(ps.Root)); err != nil && !os.IsNotExist(err) {
		return err
	}
	// its kept picture, unless another copy of the game still has a pillow with it
	if p := ps.Pillow; p != nil && filepath.Dir(p.Picture) == pcStateDir() {
		if lp := latestPCPillow(); lp == nil || lp.Picture != p.Picture {
			used := false
			es, _ := os.ReadDir(pcStateDir())
			for _, e := range es {
				if b, err := os.ReadFile(filepath.Join(pcStateDir(), e.Name())); err == nil && strings.HasSuffix(e.Name(), ".json") &&
					strings.Contains(string(b), filepath.Base(p.Picture)) {
					used = true
				}
			}
			if !used {
				_ = os.Remove(p.Picture)
			}
		}
	}
	return nil
}

// pillowPCInstall / pillowPCRemove: every PC copy at once (what the window's buttons do).
func pillowPCInstall(game string, p *PillowState) error {
	roots := pcPillowRoots(game)
	if len(roots) == 0 {
		return errors.New("Echo VR (EchoVRCE) wasn't found on this PC")
	}
	var errs []string
	ok := 0
	for _, r := range roots {
		if err := pcPillowInstall(r, p); err != nil {
			say("  %s: %v", r, err)
			errs = append(errs, err.Error())
			continue
		}
		ok++
	}
	if ok == 0 {
		return errors.New(errs[0])
	}
	return nil
}

func pillowPCRemove(game string) error {
	var first error
	for _, r := range pcPillowRoots(game) {
		if loadPCPillow(r) == nil {
			continue
		}
		if err := pcPillowRemove(r); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// keepPicture copies the picture next to the PC pillow's backups, so it is still there to swap or show.
func keepPicture(p *PillowState) *PillowState {
	b, err := os.ReadFile(p.Picture)
	if err != nil || sha256Bytes(b) != p.SHA {
		return p
	}
	dst := filepath.Join(pcStateDir(), "picture-"+p.SHA[:16]+".png")
	if !exists(dst) && writeAtomic(dst, b) != nil {
		return p
	}
	c := *p
	c.Picture = dst
	return &c
}

// ---------------------------------------------------------------- window helpers

// latestPCPillow is the picture of the pillow most recently put on a PC copy (nil = none).
func latestPCPillow() *PillowState {
	var best *pcPillowState
	es, _ := os.ReadDir(pcStateDir())
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".json") || e.Name() == "pending.json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(pcStateDir(), e.Name()))
		var ps pcPillowState
		if err != nil || json.Unmarshal(b, &ps) != nil || ps.Pillow == nil || !exists(ps.Pillow.Picture) {
			continue
		}
		if best == nil || ps.When > best.When {
			p := ps
			best = &p
		}
	}
	if best == nil {
		return nil
	}
	return best.Pillow
}

// The window hands the picture to its administrator helper in a file.
func pcPendingPath() string { return filepath.Join(pcStateDir(), "pending.json") }

func savePCPending(p *PillowState) error {
	b, _ := json.Marshal(p)
	_ = os.MkdirAll(pcStateDir(), 0o755)
	return writeAtomic(pcPendingPath(), b)
}

func loadPCPending() *PillowState {
	b, err := os.ReadFile(pcPendingPath())
	if err != nil {
		return nil
	}
	_ = os.Remove(pcPendingPath())
	var p PillowState
	if json.Unmarshal(b, &p) != nil || p.Picture == "" {
		return nil
	}
	return &p
}

// pcNeedsAdmin: whether changing a copy's data needs Windows' permission (Program Files).
func pcNeedsAdmin(roots []string) bool {
	if isAdmin() {
		return false
	}
	for _, r := range roots {
		d, err := pcDataDir(r)
		if err != nil {
			continue
		}
		if checkWritable(filepath.Join(d, "packages")) != nil || checkWritable(filepath.Join(d, "manifests")) != nil {
			return true
		}
	}
	return false
}
