package main

// Quest over USB (adb).
//
// EchoVRCE on Quest has no screen-patch folder, so the Christmas screens go into Echo VR's own
// data the way community texture tools do it: the few frames that hold the lobby-screen textures
// are written to one new package file, and the game's file index (manifest) is pointed at it.
// Nothing in the game's existing packages is changed. Removing puts the original manifest back
// (kept on this PC) and deletes the new package. Only textures change - nothing about gameplay.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const (
	questPackage = "com.readyatdawn.r15"
	questFiles   = "/sdcard/Android/media/com.readyatdawn.r15/files"
)

// QuestData is the "quest_data" part of latest.json.
type QuestData struct {
	Manifest string       `json:"manifest"`            // which manifest holds the screens (48037dc70b0ecab2)
	Type     string       `json:"type"`                // file type hash of Quest texture data
	MetaType string       `json:"meta_type,omitempty"` // file type hash of Quest texture info
	Files    []FileEntry  `json:"files"`               // screens replaced outright. Name = file name hash; Base.Size = the game's size
	Decorate []QuestDecor `json:"decorate,omitempty"`  // slideshows that get lights + snow laid over the headset's own slides
	Overlays []FileEntry  `json:"overlays,omitempty"`  // the lights + snow pictures (PNG with transparency)
	// Lobby decorations: patches ("xor") for the lobby's own textures, streamed mips and lighting. A separate list so
	// apps from before 1.6.0, which don't know patches, never see them.
	Lobby []FileEntry `json:"lobby,omitempty"`
}

// lobbyKey identifies a set of lobby decorations, so a headset that got the screens from an older app
// still gets the lobby once this app runs.
func lobbyKey(qd *QuestData) string {
	if qd == nil || len(qd.Lobby) == 0 {
		return ""
	}
	h := sha256.New()
	for _, e := range qd.Lobby {
		io.WriteString(h, e.Slot+"="+e.ResultSHA+";")
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// QuestDecor describes one of the game's slideshow textures (ASTC, all slides and mip levels).
type QuestDecor struct {
	Slot   string `json:"slot"`
	Label  string `json:"label"`
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Block  int    `json:"block"`
	Mips   int    `json:"mips"`
	Slices int    `json:"slices"`
	Size   int    `json:"size"`
	Keep   []int  `json:"keep,omitempty"`    // slides left as they are (when lights + snow go on the Quest's own)
	FromPC bool   `json:"from_pc,omitempty"` // use the PC's slides (EchoVRCE's posters, already decorated)
	// what the app makes: block size and Echo VR's format number (0 = keep the game's 8x8)
	OutBlock  int `json:"out_block,omitempty"`
	OutFormat int `json:"out_format,omitempty"`
}

// QuestState is what this PC remembers about one headset.
type QuestState struct {
	DataVersion string            `json:"data_version"`
	Manifest    string            `json:"manifest"`
	OrigSHA     string            `json:"orig_sha256"`
	ModSHA      string            `json:"mod_sha256"`
	Package     uint32            `json:"package"`
	PackageSize int               `json:"package_size"`
	Applied     map[string]string `json:"applied"`
	Version     string            `json:"version"`
	Lobby       string            `json:"lobby,omitempty"`  // lobbyKey of the lobby decorations that went in
	Xmas        *bool             `json:"xmas,omitempty"`   // Christmas screens asked for on this headset (unset: from before the pillow)
	Pillow      string            `json:"pillow,omitempty"` // pillowKey of the body pillow that went in
	Model       string            `json:"model,omitempty"`
	When        string            `json:"when"`
}

// ---------------------------------------------------------------- adb

func findAdb(allowDownload bool) string {
	if p, err := exec.LookPath("adb"); err == nil {
		return p
	}
	var cands []string
	if a := os.Getenv("APPDATA"); a != "" {
		cands = append(cands, filepath.Join(a, "SideQuest", "platform-tools", "adb.exe"))
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		cands = append(cands, filepath.Join(la, "Android", "Sdk", "platform-tools", "adb.exe"))
	}
	cands = append(cands, filepath.Join(stateDir(), "platform-tools", "adb.exe"))
	for _, c := range cands {
		if exists(c) {
			return c
		}
	}
	if !allowDownload || runtime.GOOS != "windows" {
		return ""
	}
	say("Downloading Android platform-tools (adb) from Google...")
	r, err := openURL("https://dl.google.com/android/repository/platform-tools-latest-windows.zip")
	if err != nil {
		say("  %v", err)
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(r, 200<<20))
	r.Close()
	if err != nil {
		return ""
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return ""
	}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") || strings.Contains(f.Name, "..") {
			continue
		}
		dst := filepath.Join(stateDir(), filepath.FromSlash(f.Name))
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		rc, err := f.Open()
		if err != nil {
			continue
		}
		out, err := os.Create(dst)
		if err == nil {
			_, _ = io.Copy(out, rc)
			out.Close()
		}
		rc.Close()
	}
	p := filepath.Join(stateDir(), "platform-tools", "adb.exe")
	if exists(p) {
		return p
	}
	return ""
}

func adbRun(adb string, args ...string) (string, error) {
	cmd := exec.Command(adb, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// adbOut runs a shell command on the headset and returns its raw stdout (binary-safe).
func adbOut(adb, shellCmd string) ([]byte, error) {
	cmd := exec.Command(adb, "exec-out", shellCmd)
	hideWindow(cmd)
	return cmd.Output()
}

func questDevice(adb string) (serial, problem string) {
	out, _ := adbRun(adb, "devices")
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] != "List" {
			switch f[1] {
			case "device":
				return f[0], ""
			case "unauthorized":
				problem = "put the headset on and allow USB debugging for this PC"
			default:
				problem = "headset state: " + f[1]
			}
		}
	}
	if problem == "" {
		problem = "no headset found - plug it in with USB and turn on developer mode"
	}
	return "", problem
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func remoteSHA(adb, p string) (string, error) {
	out, err := adbRun(adb, "shell", "sha256sum "+shq(p)+" 2>/dev/null")
	f := strings.Fields(out)
	if err != nil || len(f) == 0 || len(f[0]) != 64 {
		return "", fmt.Errorf("couldn't read %s on the headset", p)
	}
	return f[0], nil
}

func adbPull(adb, remote string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "ecl")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	local := filepath.Join(tmp, "f")
	if out, err := adbRun(adb, "pull", remote, local); err != nil {
		return nil, fmt.Errorf("couldn't copy %s from the headset: %s", filepath.Base(remote), strings.TrimSpace(out))
	}
	return os.ReadFile(local)
}

// adbPushTemp copies data next to remote as remote+".xmas-new" and checks its size.
func adbPushTemp(adb string, data []byte, remote string) (string, error) {
	tmp, err := os.MkdirTemp("", "ecl")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	local := filepath.Join(tmp, "f")
	if err := os.WriteFile(local, data, 0o644); err != nil {
		return "", err
	}
	dst := remote + ".xmas-new"
	if out, err := adbRun(adb, "push", local, dst); err != nil {
		return "", fmt.Errorf("couldn't copy to the headset: %s", strings.TrimSpace(out))
	}
	out, _ := adbRun(adb, "shell", "stat -c %s "+shq(dst))
	if n, _ := strconv.Atoi(strings.TrimSpace(out)); n != len(data) {
		_, _ = adbRun(adb, "shell", "rm -f "+shq(dst))
		return "", errors.New("the copy on the headset came out the wrong size")
	}
	return dst, nil
}

// adbReadRange reads n bytes at off from a file on the headset.
func adbReadRange(adb, p string, off, n int64) ([]byte, error) {
	const bs = 65536
	skip := off / bs
	count := (off+n+bs-1)/bs - skip
	out, err := adbOut(adb, fmt.Sprintf("dd if=%s bs=%d skip=%d count=%d 2>/dev/null", shq(p), bs, skip, count))
	start := off - skip*bs
	if err != nil || int64(len(out)) < start+n {
		return nil, fmt.Errorf("couldn't read Echo VR's data on the headset (%d of %d bytes)", len(out), start+n)
	}
	return out[start : start+n], nil
}

// questDataDir finds Echo VR's data folder holding manifest name (newest first).
func questDataDir(adb, name string) (version, dir string, err error) {
	out, _ := adbRun(adb, "shell", "ls -t "+questFiles+"/_data/*/rad15/android/manifests/"+name+" 2>/dev/null")
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimSpace(line)
		if !strings.HasSuffix(p, "/manifests/"+name) {
			continue
		}
		dir = strings.TrimSuffix(p, "/manifests/"+name)
		rest := strings.TrimPrefix(dir, questFiles+"/_data/")
		version = strings.SplitN(rest, "/", 2)[0]
		return version, dir, nil
	}
	return "", "", errors.New("Echo VR's data isn't on the headset yet. Start Echo VR once and let it finish setting up, then try again.")
}

func questDirFor(version string) string { return questFiles + "/_data/" + version + "/rad15/android" }

func questBackupPath(serial string, qs *QuestState) string {
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]`).ReplaceAllString(serial, "_")
	return filepath.Join(stateDir(), "backups", "quest", safe, qs.DataVersion+"_"+qs.Manifest)
}

// ---------------------------------------------------------------- install

// questTexMeta is the texture info the app writes for a screen whose size/format changes.
type questTexMeta struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	Mips   int `json:"mips"`
	Slices int `json:"slices"`
	Format int `json:"format"` // Echo VR's format number (ASTC 4x4 = 74, 6x6 = 82, 8x8 = 88)
}

// questEdit is one file to change in Echo VR's data: new contents, or a change to the old contents.
type questEdit struct {
	slot, label string
	typ, name   uint64
	data        []byte
	patch       func(old []byte) ([]byte, error)
	want        []byte // what the file must read back as
}

// metaPatch changes a texture-info file (248 bytes) to describe the new texture.
func metaPatch(m questTexMeta, oldSize, newSize int) func([]byte) ([]byte, error) {
	return func(old []byte) ([]byte, error) {
		if len(old) != 248 {
			return nil, errors.New("texture info has a layout this app doesn't know")
		}
		le := binary.LittleEndian
		b := append([]byte(nil), old...)
		u := func(i int) uint32 { return le.Uint32(b[192+4*i:]) }
		if u(0) != 1 || int(u(13)) != oldSize || int(u(4)) != m.Slices || u(1) != u(10) || u(2) != u(11) || u(3) != u(12) {
			return nil, errors.New("texture info isn't what this add-on expects")
		}
		for i, v := range [][2]int{{1, m.Width}, {2, m.Height}, {3, m.Mips}, {6, m.Format}, {10, m.Width}, {11, m.Height}, {12, m.Mips}, {13, newSize}} {
			_ = i
			le.PutUint32(b[192+4*v[0]:], uint32(v[1]))
		}
		return b, nil
	}
}

// xmasOn: did this headset get the Christmas screens from this PC (rather than only the body pillow)?
func xmasOn(qs *QuestState) bool {
	if qs == nil {
		return false
	}
	if qs.Xmas != nil {
		return *qs.Xmas
	}
	return qs.Version != ""
}

// applyQuest puts the Christmas screens on the headset (and keeps this PC's body pillow on it).
func applyQuest(adb, serial string, l *Latest, st *State) error {
	return questSync(adb, serial, l, st, true)
}

// questSync makes the headset hold what this PC wants on it: the Christmas screens when xmas is true
// (from l), and the body pillow whenever this PC has one. Everything goes into one new package, built
// from the headset's original file list.
func questSync(adb, serial string, l *Latest, st *State, xmas bool) error {
	// Big installs hold hundreds of MB of textures at once: collect garbage often so memory stays near what is live.
	defer debug.SetGCPercent(debug.SetGCPercent(25))
	qd := &QuestData{Manifest: pillowManifest}
	var typ, metaTyp uint64
	if xmas {
		qd = l.QuestData
		if qd == nil || len(qd.Files)+len(qd.Decorate) == 0 {
			return errors.New("Quest screens aren't published yet.")
		}
		var err error
		typ, err = strconv.ParseUint(qd.Type, 16, 64)
		if err != nil || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(qd.Manifest) {
			return errors.New("the published Quest screens look damaged (bad file names)")
		}
		metaTyp, _ = strconv.ParseUint(qd.MetaType, 16, 64)
	} else if st.Pillow == nil {
		return errors.New("there's nothing to put on the headset")
	}
	say("Finding Echo VR's data on the headset...")
	ver, dir, err := questDataDir(adb, qd.Manifest)
	if err != nil {
		return err
	}
	mpath := dir + "/manifests/" + qd.Manifest
	pkgPath := func(i uint32) string { return fmt.Sprintf("%s/packages/%s_%d", dir, qd.Manifest, i) }
	all := append(append([]FileEntry(nil), qd.Files...), qd.Lobby...)
	steps := len(all) + len(qd.Overlays) + len(qd.Decorate) + 2

	// 1. downloads (nothing on the headset changes if these fail)
	var overlays []image.Image
	for i, e := range qd.Overlays {
		label := "Christmas lights"
		p, err := getFile(l, e, func(f float64) { reportProgress(i, steps, f, label) })
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: picture is damaged", label)
		}
		overlays = append(overlays, img)
	}
	type download struct {
		e    FileEntry
		name uint64
		data []byte
	}
	var files []download
	for i, e := range all {
		name, err := strconv.ParseUint(e.Name, 16, 64)
		if err != nil {
			return fmt.Errorf("%s: bad name in the published list", e.name())
		}
		label, s0 := e.name(), len(qd.Overlays)+i
		p, err := getFile(l, e, func(f float64) { reportProgress(s0, steps, f, label) })
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		b, err := os.ReadFile(p)
		if err != nil || int64(len(b)) != e.Size {
			return fmt.Errorf("%s: download is damaged", label)
		}
		files = append(files, download{e, name, b})
	}

	// 2. the headset's current file list, and which one to start from
	step := len(all) + len(qd.Overlays)
	reportProgress(step, steps, 0, "")
	say("Reading Echo VR's file list from the headset...")
	cur, err := adbPull(adb, mpath)
	if err != nil {
		return err
	}
	curSHA := sha256Bytes(cur)
	if st.QuestData == nil {
		st.QuestData = map[string]*QuestState{}
	}
	qs := st.QuestData[serial]
	base := cur
	if qs != nil && qs.DataVersion == ver && qs.Manifest == qd.Manifest && curSHA == qs.ModSHA {
		b, err := os.ReadFile(questBackupPath(serial, qs))
		if err != nil || sha256Bytes(b) != qs.OrigSHA {
			return errors.New("this PC lost its copy of the headset's original Echo VR file list, so the screens can't be changed safely from here")
		}
		base = b
	} else {
		if qs != nil && qs.ModSHA != "" && curSHA != qs.ModSHA {
			say("Echo VR's data on the headset changed since the last install - starting from the new data.")
		}
		qs = &QuestState{DataVersion: ver, Manifest: qd.Manifest, OrigSHA: curSHA}
		bk := questBackupPath(serial, qs)
		_ = os.MkdirAll(filepath.Dir(bk), 0o755)
		if err := writeAtomic(bk, cur); err != nil {
			return fmt.Errorf("couldn't save a backup on this PC: %w", err)
		}
	}
	m, err := parseEvrManifest(base)
	if err != nil {
		return err
	}
	pkgIdx := m.packages()
	frameCache := map[uint32][]byte{}
	readFrame := func(fi uint32) ([]byte, error) {
		if b, ok := frameCache[fi]; ok {
			return b, nil
		}
		fr := m.frame(int(fi))
		comp, err := adbReadRange(adb, pkgPath(fr.Pkg), int64(fr.Off), int64(fr.CSize))
		if err != nil {
			return nil, err
		}
		b, err := zstdDecode(comp, int(fr.Len))
		if err != nil {
			return nil, fmt.Errorf("couldn't read Echo VR's data: %w", err)
		}
		frameCache[fi] = b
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

	// 3. what to change
	var edits []*questEdit
	addTexture := func(slot, label string, name uint64, data []byte, meta *questTexMeta, oldSize int) {
		edits = append(edits, &questEdit{slot: slot, label: label, typ: typ, name: name, data: data})
		if meta != nil {
			edits = append(edits, &questEdit{slot: slot + "#info", label: label, typ: metaTyp, name: name,
				patch: metaPatch(*meta, oldSize, len(data))})
		}
	}
	for _, f := range files {
		ftyp := typ
		if f.e.Type != "" { // other file types (streamed mips, texture info) are swapped as-is, same size only
			t, err := strconv.ParseUint(f.e.Type, 16, 64)
			if err != nil || f.e.Meta != nil {
				return fmt.Errorf("%s: bad file type", f.e.name())
			}
			ftyp = t
		}
		e, ok := m.findEntry(ftyp, f.name)
		switch {
		case !ok:
			say("  %s: not in this version of Echo VR - skipped", f.e.name())
			continue
		case f.e.Base.Size != 0 && int64(e.Size) != f.e.Base.Size,
			f.e.Meta == nil && int(e.Size) != len(f.data):
			say("  %s: Echo VR's version of this screen has another size - skipped", f.e.name())
			continue
		}
		if f.e.Meta != nil && metaTyp == 0 {
			continue
		}
		if f.e.Patch != "" {
			if f.e.Patch != "xor" || f.e.Meta != nil || f.e.ResultSHA == "" || f.e.Base.SHA == "" {
				say("  %s: this app can't use it - skipped", f.e.name())
				continue
			}
			old, err := readFile(e)
			if err != nil {
				return err
			}
			if sha256Bytes(old) != f.e.Base.SHA {
				say("  %s: Echo VR's version of this texture is different - skipped", f.e.name())
				continue
			}
			diff, want := f.data, f.e.ResultSHA
			edits = append(edits, &questEdit{slot: f.e.Slot, label: f.e.name(), typ: ftyp, name: f.name,
				patch: func(old []byte) ([]byte, error) {
					if len(old) != len(diff) {
						return nil, errors.New("size changed")
					}
					out := make([]byte, len(old))
					for i := range old {
						out[i] = old[i] ^ diff[i]
					}
					if sha256Bytes(out) != want {
						return nil, errors.New("the patched texture didn't come out right")
					}
					return out, nil
				}})
			continue
		}
		if ftyp != typ {
			edits = append(edits, &questEdit{slot: f.e.Slot, label: f.e.name(), typ: ftyp, name: f.name, data: f.data})
			continue
		}
		addTexture(f.e.Slot, f.e.name(), f.name, f.data, f.e.Meta, int(e.Size))
	}
	for _, dc := range qd.Decorate {
		step++
		s0 := step
		name, err := strconv.ParseUint(dc.Name, 16, 64)
		if err != nil {
			continue
		}
		e, ok := m.findEntry(typ, name)
		if !ok || int(e.Size) != dc.Size || dc.Size != astcChainSize(dc.Width, dc.Height, dc.Block, dc.Block, dc.Mips)*dc.Slices {
			say("  %s: not like this in this version of Echo VR - skipped", dc.Label)
			continue
		}
		orig, err := readFile(e)
		if err != nil {
			return err
		}
		ob := dc.OutBlock
		if ob == 0 || metaTyp == 0 {
			ob = dc.Block
		}
		var pc []byte
		var pcInfo ddsInfo
		if pcEntry := pcFileFor(l, dc.Slot); dc.FromPC && pcEntry != nil {
			say("Getting %s from the PC version...", dc.Label)
			p, err := getFile(l, *pcEntry, func(fr float64) { reportProgress(s0, steps, fr*0.15, pcEntry.name()) })
			if err == nil {
				if pc, err = os.ReadFile(p); err == nil {
					if pcInfo, err = parseDDS(pc); err == nil && (pcInfo.w != dc.Width || pcInfo.h != dc.Height || pcInfo.slices != dc.Slices) {
						err = errors.New("the PC version has another size or number of slides")
					}
				}
			}
			if err != nil {
				say("  %s: the PC version can't be used (%v) - lights and snow go on the Quest's own slides", dc.Label, err)
				pc = nil
			}
		}
		if pc == nil && len(overlays) == 0 {
			continue
		}
		keep := map[int]bool{}
		for _, k := range dc.Keep {
			keep[k] = true
		}
		say("Making %s for the Quest (the slow part)...", dc.Label)
		per := astcChainSize(dc.Width, dc.Height, dc.Block, dc.Block, dc.Mips)
		var out []byte
		for sl := 0; sl < dc.Slices; sl++ {
			var pic rgbaPic
			fromPC := false
			if pc != nil {
				lv, w, h := pcInfo.level(pc, sl, 0)
				px := pcInfo.decodeBC(lv, w, h)
				sum := 0
				for i := 3; i < len(px); i += 4 {
					sum += int(px[i])
				}
				if sum >= 250*(len(px)/4) { // see-through slots on the PC keep the Quest's own slide
					pic, fromPC = rgbaPic{w, h, px}, true
				}
			}
			if !fromPC {
				pic = astcDecodeLevel(orig[sl*per:], dc.Width, dc.Height, dc.Block, dc.Block)
				if len(overlays) > 0 && !keep[sl] {
					overlayOnto(pic, overlays[sl%len(overlays)])
				}
			}
			chain, err := astcChain(pic, dc.Mips, ob, ob)
			if err != nil {
				return err
			}
			out = append(out, chain...)
			reportProgress(s0, steps, 0.15+0.85*float64(sl+1)/float64(dc.Slices), "")
		}
		var meta *questTexMeta
		if ob != dc.Block {
			meta = &questTexMeta{dc.Width, dc.Height, dc.Mips, dc.Slices, dc.OutFormat}
		}
		addTexture(dc.Slot, dc.Label, name, out, meta, dc.Size)
	}
	if xmas && len(edits) == 0 {
		return errors.New("none of the Christmas screens fit this version of Echo VR on the headset")
	}
	pillowOn := false
	if st.Pillow != nil {
		var pe []*questEdit
		var err error
		if qd.Manifest != pillowManifest {
			err = errors.New("this version of Echo VR keeps its booster somewhere else")
		} else {
			say("Making the body pillow...")
			pe, err = pillowEdits(m, readFile, st.Pillow)
		}
		switch {
		case err != nil && xmas:
			say("  Body pillow: %v - it stays off.", err)
		case err != nil:
			return fmt.Errorf("body pillow: %w", err)
		default:
			edits, pillowOn = append(edits, pe...), true
		}
	}
	if len(edits) == 0 {
		return errors.New("nothing fits this version of Echo VR on the headset")
	}

	// 4. rebuild every frame that holds a changed file, into one new package
	pkg, err := buildPackage(m, pkgIdx, edits, readFrame)
	if err != nil {
		return err
	}
	m.addPackage(uint32(len(pkg)))
	newMan := m.file()
	if err := checkQuestBuild(newMan, pkg, pkgIdx, edits); err != nil {
		return fmt.Errorf("self-check failed, nothing was changed on the headset: %w", err)
	}
	applied := map[string]string{}
	for _, ed := range edits {
		applied[ed.slot] = sha256Bytes(ed.want)
	}

	// 5. copy both files next to the real ones, then swap them in together
	reportProgress(steps-1, steps, 0, "")
	say("Closing Echo VR on the headset and copying %d MB...", (len(pkg)+len(newMan))>>20)
	_, _ = adbRun(adb, "shell", "am force-stop "+questPackage)
	pkgTmp, err := adbPushTemp(adb, pkg, pkgPath(pkgIdx))
	if err != nil {
		return err
	}
	manTmp, err := adbPushTemp(adb, newMan, mpath)
	if err != nil {
		_, _ = adbRun(adb, "shell", "rm -f "+shq(pkgTmp))
		return err
	}
	out, err := adbRun(adb, "shell", "mv -f "+shq(pkgTmp)+" "+shq(pkgPath(pkgIdx))+" && mv -f "+shq(manTmp)+" "+shq(mpath)+" && echo swapped")
	if err != nil || !strings.Contains(out, "swapped") {
		_, _ = adbRun(adb, "shell", "rm -f "+shq(pkgTmp)+" "+shq(manTmp))
		return restoreAfterFailure(adb, mpath, base, fmt.Errorf("couldn't switch the files on the headset: %s", strings.TrimSpace(out)))
	}
	if sha, _ := remoteSHA(adb, mpath); sha != sha256Bytes(newMan) {
		return restoreAfterFailure(adb, mpath, base, errors.New("the headset's copy didn't match after copying"))
	}
	qs.ModSHA, qs.Package, qs.PackageSize = sha256Bytes(newMan), pkgIdx, len(pkg)
	qs.Applied, qs.When = applied, time.Now().Format(time.RFC3339)
	qs.Version, qs.Lobby = "", ""
	if xmas {
		qs.Version, qs.Lobby = l.Version, lobbyKey(qd)
	}
	qs.Xmas, qs.Pillow = &xmas, ""
	if pillowOn {
		qs.Pillow = pillowKey(st.Pillow)
	}
	if mm, _ := adbRun(adb, "shell", "getprop ro.product.model"); strings.TrimSpace(mm) != "" {
		qs.Model = strings.TrimSpace(mm)
	}
	st.QuestData[serial] = qs
	reportProgress(steps, steps, 1, "")
	lobbySlots := map[string]bool{}
	for _, e := range qd.Lobby {
		lobbySlots[e.Slot] = true
	}
	n, nLobby := 0, 0
	for _, ed := range edits {
		switch {
		case lobbySlots[ed.slot]:
			nLobby++
		case strings.HasPrefix(ed.slot, "pillow_"):
		case ed.data != nil:
			n++
		}
	}
	switch {
	case !xmas:
		say("Quest: the body pillow is on the default booster. Start Echo VR on the headset to see it.")
	case nLobby > 0:
		say("Quest: %d Christmas screen(s) and the lobby decorations (%d of %d files) are in. Start Echo VR on the headset to see them.", n, nLobby, len(qd.Lobby))
	default:
		say("Quest: %d Christmas screen(s) are in. Start Echo VR on the headset to see them.", n)
	}
	if xmas && pillowOn {
		say("Quest: the body pillow is on too.")
	}
	return nil
}

// pcFileFor finds the PC screen file for a slot in latest.json.
func pcFileFor(l *Latest, slot string) *FileEntry {
	if l.PC == nil {
		return nil
	}
	for i := range l.PC.Files {
		if l.PC.Files[i].Slot == slot {
			return &l.PC.Files[i]
		}
	}
	return nil
}

// restoreAfterFailure puts the original file list back if a swap went wrong half-way.
func restoreAfterFailure(adb, mpath string, orig []byte, cause error) error {
	if tmp, err := adbPushTemp(adb, orig, mpath); err == nil {
		if out, _ := adbRun(adb, "shell", "mv -f "+shq(tmp)+" "+shq(mpath)+" && echo ok"); strings.Contains(out, "ok") {
			return fmt.Errorf("%w (Echo VR's original files are back in place)", cause)
		}
	}
	return fmt.Errorf("%w. Echo VR on the headset may not start until it is repaired: run Remove from Quest, or reinstall Echo VR", cause)
}

// checkQuestBuild reads the new manifest + package back and checks every changed file comes out right.
func checkQuestBuild(man, pkg []byte, pkgIdx uint32, edits []*questEdit) error {
	m, err := parseEvrManifest(man)
	if err != nil {
		return err
	}
	if m.packages() != pkgIdx+1 {
		return errors.New("package count")
	}
	perFrame := map[uint32]int{}
	for i := 0; i < m.nC; i++ {
		perFrame[m.entry(i).Frame]++
	}
	for fi := 0; fi < m.nF; fi++ {
		if f := m.frame(fi); f.Pkg == pkgIdx && f.Len > evrFrameMax && perFrame[uint32(fi)] > 1 {
			return errors.New("a rebuilt frame is too big")
		}
	}
	for _, ed := range edits {
		e, ok := m.findEntry(ed.typ, ed.name)
		if !ok {
			return fmt.Errorf("%s missing", ed.slot)
		}
		fr := m.frame(int(e.Frame))
		if fr.Pkg != pkgIdx || int(fr.Off)+int(fr.CSize) > len(pkg) {
			return errors.New("frame points outside the new package")
		}
		raw, err := zstdDecode(pkg[fr.Off:fr.Off+fr.CSize], int(fr.Len))
		if err != nil {
			return err
		}
		if int(e.Off)+int(e.Size) > len(raw) || !bytes.Equal(raw[e.Off:e.Off+e.Size], ed.want) {
			return fmt.Errorf("%s reads back wrong", ed.slot)
		}
	}
	return nil
}

// ---------------------------------------------------------------- remove

func uninstallQuest(adb, serial string, st *State) error {
	qs := st.QuestData[serial]
	if qs == nil {
		return nil
	}
	dir := questDirFor(qs.DataVersion)
	mpath := dir + "/manifests/" + qs.Manifest
	pkg := fmt.Sprintf("%s/packages/%s_%d", dir, qs.Manifest, qs.Package)
	sha, err := remoteSHA(adb, mpath)
	switch {
	case err != nil:
		say("Quest: Echo VR's data isn't there any more (reinstalled?) - nothing to undo.")
	case sha == qs.ModSHA:
		orig, err := os.ReadFile(questBackupPath(serial, qs))
		if err != nil || sha256Bytes(orig) != qs.OrigSHA {
			return errors.New("this PC lost its copy of the headset's original Echo VR file list. Reinstalling Echo VR on the headset also removes the Christmas screens")
		}
		_, _ = adbRun(adb, "shell", "am force-stop "+questPackage)
		tmp, err := adbPushTemp(adb, orig, mpath)
		if err != nil {
			return err
		}
		if out, _ := adbRun(adb, "shell", "mv -f "+shq(tmp)+" "+shq(mpath)+" && echo ok"); !strings.Contains(out, "ok") {
			return fmt.Errorf("couldn't put Echo VR's file list back: %s", strings.TrimSpace(out))
		}
		if back, _ := remoteSHA(adb, mpath); back != qs.OrigSHA {
			return errors.New("Echo VR's file list didn't come back right - try Remove again")
		}
		_, _ = adbRun(adb, "shell", "rm -f "+shq(pkg))
		say("Quest: Echo VR's own %s are back.", ownWord())
	case sha == qs.OrigSHA:
		_, _ = adbRun(adb, "shell", "rm -f "+shq(pkg))
		say("Quest: Echo VR's own %s were already back.", ownWord())
	default:
		// Echo VR's data was replaced since (an update): only tidy up our package if nothing uses it.
		if cur, err := adbPull(adb, mpath); err == nil {
			if m, err := parseEvrManifest(cur); err == nil && m.packages() <= qs.Package {
				_, _ = adbRun(adb, "shell", "rm -f "+shq(pkg))
			}
		}
		say("Quest: Echo VR's data was updated since, so the changes were already gone.")
	}
	delete(st.QuestData, serial)
	return nil
}

// ownWord: what "Echo VR's own ..." are, in messages.
func ownWord() string {
	if pillowApp() {
		return "files"
	}
	return "screens"
}

// removeXmasQuest takes the Christmas screens off the headset; a body pillow set up on this PC stays on.
func removeXmasQuest(adb, serial string, st *State) error {
	if qs := st.QuestData[serial]; st.Pillow != nil && qs != nil && questStatus(adb, serial, st).State == "on" {
		say("Taking the Christmas screens off the headset (the body pillow stays on)...")
		return questSync(adb, serial, nil, st, false)
	}
	return uninstallQuest(adb, serial, st)
}

// pillowQuestInstall puts this PC's body pillow on the headset, keeping the Christmas screens if they're on it.
func pillowQuestInstall(adb, serial, source string, st *State) error {
	if st.Pillow == nil {
		return errors.New("pick a picture for the pillow first")
	}
	upgradeChristmasApp()
	var l *Latest
	keepXmas := xmasOn(st.QuestData[serial]) && questStatus(adb, serial, st).State == "on"
	if keepXmas {
		say("The Christmas screens are on this headset - they stay on.")
		var err error
		if l, err = fetchLatest(source); err != nil {
			return fmt.Errorf("the Christmas screens on this headset need their update info to stay on, and it couldn't be read: %w", err)
		}
	}
	return questSync(adb, serial, l, st, keepXmas)
}

// pillowQuestRemove takes the body pillow off the headset (the Christmas screens stay if they're on it)
// and forgets this PC's pillow.
func pillowQuestRemove(adb, serial, source string, st *State) error {
	old := st.Pillow
	st.Pillow = nil
	qs := st.QuestData[serial]
	var err error
	switch {
	case qs == nil || qs.Pillow == "":
		say("There's no body pillow on this headset.")
	case xmasOn(qs) && questStatus(adb, serial, st).State == "on":
		say("Taking the body pillow off (the Christmas screens stay on)...")
		var l *Latest
		if l, err = fetchLatest(source); err == nil {
			err = questSync(adb, serial, l, st, true)
		}
	default:
		if err = uninstallQuest(adb, serial, st); err == nil {
			say("Quest: the default booster is back to normal.")
		}
	}
	if err != nil {
		st.Pillow = old
	}
	return err
}

// ---------------------------------------------------------------- status

func questGameRunning(adb string) bool {
	out, _ := adbRun(adb, "shell", "pidof "+questPackage)
	return strings.TrimSpace(out) != ""
}

type questXmas struct {
	State   string // "", on, off, gone (data changed since)
	Version string
	Started string // what Echo VR said the last time it started with our data: "", ok, or its word
}

func questStatus(adb, serial string, st *State) questXmas {
	qs := st.QuestData[serial]
	if qs == nil {
		return questXmas{}
	}
	sha, err := remoteSHA(adb, questDirFor(qs.DataVersion)+"/manifests/"+qs.Manifest)
	x := questXmas{Version: qs.Version}
	switch {
	case err != nil:
		x.State = "gone"
	case sha == qs.ModSHA:
		x.State = "on"
	case sha == qs.OrigSHA:
		x.State = "off"
	default:
		x.State = "gone"
	}
	if x.State == "on" {
		x.Started = questLastStart(adb, qs.ModSHA)
	}
	return x
}

// questLastStart reads EchoVRCE's start-up log on the headset: did the game load our data?
func questLastStart(adb, modSHA string) string {
	out, _ := adbRun(adb, "shell", "grep '\"event\":\"data_packages\"' "+shq(questFiles+"/nevr-sentinel.log")+" 2>/dev/null | tail -n 1")
	line := strings.TrimSpace(out)
	if line == "" {
		return ""
	}
	var ev struct {
		Outcome string `json:"outcome"`
		SHA     string `json:"manifest_sha256"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil || ev.SHA != modSHA {
		return "" // the log is from before the install
	}
	if ev.Outcome == "verified" {
		return "ok"
	}
	return ev.Outcome
}

// ---------------------------------------------------------------- report

// questReport saves what helps with Quest problems (no personal data, no game files) to the Desktop.
func questReport(adb, serial string, st *State) (string, error) {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Desktop")
	if !exists(dir) {
		dir = home
	}
	name := "EchoChristmasLobby-quest-report-" + time.Now().Format("20060102-150405")
	zpath := filepath.Join(dir, name+".zip")
	zf, err := os.Create(zpath)
	if err != nil {
		return "", err
	}
	defer zf.Close()
	zw := zip.NewWriter(zf)
	defer zw.Close()
	add := func(n string, b []byte) {
		w, _ := zw.Create(name + "/" + n)
		_, _ = w.Write(b)
	}
	info := "app " + appVersion + "\n\n"
	for _, c := range []string{"getprop ro.product.model", "getprop ro.build.version.release",
		"dumpsys package " + questPackage + " | grep -m2 -E 'versionName|versionCode'",
		"ls -la " + questFiles + "/_data/*/rad15/android/manifests " + questFiles + "/_data/*/rad15/android/packages 2>/dev/null",
		"sha256sum " + questFiles + "/_data/*/rad15/android/manifests/* 2>/dev/null",
		"grep -E '\"event\":\"(data_check|data_packages|data_step)\"' " + questFiles + "/nevr-sentinel.log 2>/dev/null | tail -n 6"} {
		out, _ := adbRun(adb, "shell", c)
		info += "$ " + c + "\n" + out + "\n"
	}
	add("info.txt", []byte(info))
	if qs := st.QuestData[serial]; qs != nil {
		b, _ := json.MarshalIndent(qs, "", "  ")
		add("install.json", b)
	}
	return zpath, nil
}
