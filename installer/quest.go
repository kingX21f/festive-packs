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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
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
	Manifest string      `json:"manifest"` // which manifest holds the screens (48037dc70b0ecab2)
	Type     string      `json:"type"`     // file type hash of Quest texture data
	Files    []FileEntry `json:"files"`    // Name = file name hash; Base.Size = the game's size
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

type questItem struct {
	e    FileEntry
	name uint64
	data []byte
}

func applyQuest(adb, serial string, l *Latest, st *State) error {
	qd := l.QuestData
	if qd == nil || len(qd.Files) == 0 {
		return errors.New("Quest screens aren't published yet.")
	}
	typ, err := strconv.ParseUint(qd.Type, 16, 64)
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(qd.Manifest) {
		return errors.New("the published Quest screens look damaged (bad file names)")
	}
	say("Finding Echo VR's data on the headset...")
	ver, dir, err := questDataDir(adb, qd.Manifest)
	if err != nil {
		return err
	}
	mpath := dir + "/manifests/" + qd.Manifest
	pkgPath := func(i uint32) string { return fmt.Sprintf("%s/packages/%s_%d", dir, qd.Manifest, i) }
	steps := len(qd.Files) + 2

	// 1. downloads (nothing on the headset changes if these fail)
	var items []questItem
	for i, e := range qd.Files {
		name, err := strconv.ParseUint(e.Name, 16, 64)
		if err != nil {
			return fmt.Errorf("%s: bad name in the published list", e.name())
		}
		label := e.name()
		p, err := getFile(l, e, func(f float64) { reportProgress(i, steps, f, label) })
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		b, err := os.ReadFile(p)
		if err != nil || int64(len(b)) != e.Size {
			return fmt.Errorf("%s: download is damaged", label)
		}
		items = append(items, questItem{e, name, b})
	}

	// 2. the headset's current file list, and which one to start from
	reportProgress(len(qd.Files), steps, 0, "")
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

	// 3. rebuild the frames that hold our screens
	type work struct {
		items []questItem
		offs  []uint32
	}
	byFrame := map[uint32]*work{}
	var order []uint32
	for _, it := range items {
		f, ok := m.find(typ, it.name)
		switch {
		case !ok:
			say("  %s: not in this version of Echo VR - skipped", it.e.name())
			continue
		case int64(f.Size) != it.e.Base.Size || int(f.Size) != len(it.data):
			say("  %s: Echo VR's version of this screen has another size - skipped", it.e.name())
			continue
		}
		w := byFrame[f.Frame]
		if w == nil {
			w = &work{}
			byFrame[f.Frame] = w
			order = append(order, f.Frame)
		}
		w.items = append(w.items, it)
		w.offs = append(w.offs, f.Off)
	}
	if len(order) == 0 {
		return errors.New("none of the Christmas screens fit this version of Echo VR on the headset")
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	var pkg []byte
	applied := map[string]string{}
	for _, fi := range order {
		w := byFrame[fi]
		fr := m.frame(int(fi))
		var content []byte
		if len(w.items) == 1 && w.offs[0] == 0 && len(w.items[0].data) == int(fr.Len) {
			content = w.items[0].data
		} else { // the frame holds other files too: keep them exactly as they are
			comp, err := adbReadRange(adb, pkgPath(fr.Pkg), int64(fr.Off), int64(fr.CSize))
			if err != nil {
				return err
			}
			if content, err = zstdDecode(comp, int(fr.Len)); err != nil {
				return fmt.Errorf("couldn't read Echo VR's data: %w", err)
			}
			for k, it := range w.items {
				if int(w.offs[k])+len(it.data) > len(content) {
					return errors.New("Echo VR's data isn't laid out as expected")
				}
				copy(content[w.offs[k]:], it.data)
			}
		}
		stored := zstdStored(content, fr.Len <= 1<<19)
		m.setFrame(int(fi), evrFrame{pkgIdx, uint32(len(pkg)), uint32(len(stored)), fr.Len})
		pkg = append(pkg, stored...)
		for _, it := range w.items {
			applied[it.e.Slot] = it.e.SHA256
		}
	}
	m.addPackage(uint32(len(pkg)))
	newMan := m.file()
	if err := checkQuestBuild(newMan, pkg, pkgIdx, typ, items, applied); err != nil {
		return fmt.Errorf("self-check failed, nothing was changed on the headset: %w", err)
	}

	// 4. copy both files next to the real ones, then swap them in together
	reportProgress(len(qd.Files)+1, steps, 0, "")
	say("Closing Echo VR on the headset and copying %d KB...", (len(pkg)+len(newMan))/1024)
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
	qs.Applied, qs.Version, qs.When = applied, l.Version, time.Now().Format(time.RFC3339)
	if mm, _ := adbRun(adb, "shell", "getprop ro.product.model"); strings.TrimSpace(mm) != "" {
		qs.Model = strings.TrimSpace(mm)
	}
	st.QuestData[serial] = qs
	reportProgress(steps, steps, 1, "")
	say("Quest: %d Christmas screen(s) are in. Start Echo VR on the headset to see them.", len(applied))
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

// checkQuestBuild reads the new manifest + package back and checks every screen comes out right.
func checkQuestBuild(man, pkg []byte, pkgIdx uint32, typ uint64, items []questItem, applied map[string]string) error {
	m, err := parseEvrManifest(man)
	if err != nil {
		return err
	}
	if m.packages() != pkgIdx+1 {
		return errors.New("package count")
	}
	for _, it := range items {
		if _, ok := applied[it.e.Slot]; !ok {
			continue
		}
		f, ok := m.find(typ, it.name)
		if !ok {
			return errors.New("screen missing")
		}
		fr := m.frame(int(f.Frame))
		if fr.Pkg != pkgIdx || int(fr.Off)+int(fr.CSize) > len(pkg) {
			return errors.New("frame points outside the new package")
		}
		raw, err := zstdDecode(pkg[fr.Off:fr.Off+fr.CSize], int(fr.Len))
		if err != nil {
			return err
		}
		if !bytes.Equal(raw[f.Off:f.Off+f.Size], it.data) {
			return fmt.Errorf("%s reads back wrong", it.e.Slot)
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
		say("Quest: Echo VR's own screens are back.")
	case sha == qs.OrigSHA:
		_, _ = adbRun(adb, "shell", "rm -f "+shq(pkg))
		say("Quest: Echo VR's own screens were already back.")
	default:
		// Echo VR's data was replaced since (an update): only tidy up our package if nothing uses it.
		if cur, err := adbPull(adb, mpath); err == nil {
			if m, err := parseEvrManifest(cur); err == nil && m.packages() <= qs.Package {
				_, _ = adbRun(adb, "shell", "rm -f "+shq(pkg))
			}
		}
		say("Quest: Echo VR's data was updated since, so the Christmas screens were already gone.")
	}
	delete(st.QuestData, serial)
	return nil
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
