// Echo VR Christmas Lobby - installer and auto-updater.
//
// Double-click: menu (install/update PC, Quest over USB, Quest report, uninstall).
// --update --quiet : what the hourly scheduled task runs (no window).
// --uninstall      : remove everything.
// --source <url|path to latest.json>, --game <EchoVRCE folder> : overrides (testing / unusual installs).
//
// It only ever touches EchoVRCE's asset-patch list (bin\win10\asset_patches\manifest.json) and its own
// files in asset_patches\posters_xmas. EchoVRCE's own posters are never modified.
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

var appVersion = "1.2.1"

// urlSlot is filled in by tools/publish.py when it publishes a release (it overwrites the '#'s in the
// exe with the GitHub address), so the installer never has to be rebuilt to point at a repo.
var urlSlot = "@@ECL-UPDATE-URL@@" +
	"################################################################################################" +
	"################################################################################################" +
	"################################################################"

func defaultSource() string {
	return strings.Trim(urlSlot[18:], "# \x00") // 18 = len of the marker
}

const (
	appName      = "EchoChristmasLobby"
	taskName     = "EchoChristmasLobby Updater"
	questPackage = "com.readyatdawn.r15"
	questPatches = "/sdcard/Android/media/com.readyatdawn.r15/asset_patches"
	xmasFolder   = "posters_xmas"
)

// ---------------------------------------------------------------- data

type Base struct {
	Size      int64  `json:"size"`
	HeaderSHA string `json:"header_sha256,omitempty"`
	SHA       string `json:"sha256,omitempty"`
}

type FileEntry struct {
	Slot     string `json:"slot"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	GzSHA256 string `json:"gz_sha256"`
	GzSize   int64  `json:"gz_size"`
	URL      string `json:"url"`
	Base     Base   `json:"base"`
	Label    string `json:"label,omitempty"`
	Preview  string `json:"preview,omitempty"`
}

func (e FileEntry) name() string {
	if e.Label != "" {
		return e.Label
	}
	return e.Slot
}

type Platform struct {
	Target string      `json:"target"`
	Folder string      `json:"folder"`
	Files  []FileEntry `json:"files"`
}

type InstallerInfo struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	URL     string `json:"url"`
}

type Latest struct {
	Schema    int            `json:"schema"`
	Name      string         `json:"name"`
	Version   string         `json:"version"`
	Published string         `json:"published"`
	Repo      string         `json:"repo"`
	PC        *Platform      `json:"pc"`
	Quest     *Platform      `json:"quest"`
	Installer *InstallerInfo `json:"installer"`
	base      string         // where latest.json came from (to resolve relative URLs)
}

type Target struct {
	Applied map[string]string `json:"applied"` // slot -> sha256 we put in place
	Version string            `json:"version"`
}

type State struct {
	PC        map[string]*Target `json:"pc"` // key: game folder
	Quest     *Target            `json:"quest,omitempty"`
	Extra     []string           `json:"extra_games,omitempty"` // folders picked by hand
	LastCheck string             `json:"last_check"`
	Source    string             `json:"source,omitempty"`
}

// ---------------------------------------------------------------- logging

var quiet bool
var logFile *os.File
var rawLog bool          // helper mode: plain lines, read live by the window
var sayHook func(string) // the window's activity log
var progressHook func(step, steps int, frac float64, label string)

func say(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	if !quiet {
		fmt.Println(msg)
	}
	if logFile != nil {
		if rawLog {
			fmt.Fprintln(logFile, msg)
		} else {
			fmt.Fprintf(logFile, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
		}
	}
	if sayHook != nil {
		sayHook(msg)
	}
}

func reportProgress(step, steps int, frac float64, label string) {
	if progressHook != nil {
		progressHook(step, steps, frac, label)
	}
	if rawLog && logFile != nil && steps > 0 { // lets the window show progress for an admin helper too
		fmt.Fprintf(logFile, "@progress %d %d %.3f %s\n", step, steps, frac, label)
	}
}

type countingReader struct {
	r     io.Reader
	n     int64
	total int64
	cb    func(float64)
	last  time.Time
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.cb != nil && c.total > 0 && time.Since(c.last) > 150*time.Millisecond {
		c.last = time.Now()
		c.cb(float64(c.n) / float64(c.total))
	}
	return n, err
}

// ---------------------------------------------------------------- paths & state

func stateDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, appName)
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "."+appName)
}

func loadState() *State {
	s := &State{PC: map[string]*Target{}}
	b, err := os.ReadFile(filepath.Join(stateDir(), "state.json"))
	if err == nil {
		_ = json.Unmarshal(b, s)
	}
	if s.PC == nil {
		s.PC = map[string]*Target{}
	}
	return s
}

func (s *State) save() {
	b, _ := json.MarshalIndent(s, "", "  ")
	_ = os.MkdirAll(stateDir(), 0o755)
	_ = writeAtomic(filepath.Join(stateDir(), "state.json"), b)
}

func writeAtomic(p string, b []byte) error {
	tmp := p + ".tmp-" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha256Bytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// DDS header length: 128 bytes, or 148 with the DX10 extension.
func ddsHeaderLen(b []byte) int {
	if len(b) >= 148 && string(b[84:88]) == "DX10" {
		return 148
	}
	return 128
}

// ---------------------------------------------------------------- versions

func versionGreater(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// ---------------------------------------------------------------- fetching

var client = &http.Client{Timeout: 10 * time.Minute}

func openURL(u string) (io.ReadCloser, error) {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", appName+"/"+appVersion)
		req.Header.Set("Cache-Control", "no-cache")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			if resp.StatusCode == 404 {
				return nil, errNotPublished
			}
			return nil, fmt.Errorf("the download page answered HTTP %d", resp.StatusCode)
		}
		return resp.Body, nil
	}
	return os.Open(strings.TrimPrefix(u, "file://"))
}

func resolve(base, ref string) string {
	if strings.Contains(ref, "://") || filepath.IsAbs(ref) {
		return ref
	}
	if strings.HasPrefix(base, "http://") || strings.HasPrefix(base, "https://") {
		bu, err := url.Parse(base)
		if err == nil {
			if r, err := bu.Parse(ref); err == nil {
				return r.String()
			}
		}
		return ref
	}
	return filepath.Join(filepath.Dir(base), filepath.FromSlash(ref))
}

func fetchLatest(src string) (*Latest, error) {
	u := src
	if strings.HasPrefix(u, "http") {
		u += map[bool]string{true: "&", false: "?"}[strings.Contains(u, "?")] + "t=" + strconv.FormatInt(time.Now().Unix(), 10)
	}
	r, err := openURL(u)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	l := &Latest{}
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(l); err != nil {
		return nil, fmt.Errorf("update info unreadable: %w", err)
	}
	if l.Schema != 1 {
		return nil, fmt.Errorf("update info is for a newer installer (schema %d) - download the latest installer", l.Schema)
	}
	l.base = src
	return l, nil
}

// getFile returns a local path holding the verified, unpacked file for entry e (cached by sha256).
func getFile(l *Latest, e FileEntry, cb func(float64)) (string, error) {
	cache := filepath.Join(stateDir(), "cache")
	_ = os.MkdirAll(cache, 0o755)
	dst := filepath.Join(cache, e.SHA256+".dds")
	if h, err := sha256File(dst); err == nil && h == e.SHA256 {
		return dst, nil
	}
	say("  downloading %s (%.1f MB)...", e.name(), float64(e.GzSize)/1e6)
	r, err := openURL(resolve(l.base, e.URL))
	if err != nil {
		return "", err
	}
	defer r.Close()
	gz, err := gzip.NewReader(&countingReader{r: r, total: e.GzSize, cb: cb})
	if err != nil {
		return "", err
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(gz, e.Size+1))
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	if n != e.Size || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		os.Remove(tmp)
		return "", errors.New("download didn't match (corrupt or tampered) - not used")
	}
	return dst, os.Rename(tmp, dst)
}

// ---------------------------------------------------------------- finding EchoVRCE

func normalizeRoot(p string) string {
	p = filepath.Clean(p)
	if strings.EqualFold(filepath.Base(p), "win10") && strings.EqualFold(filepath.Base(filepath.Dir(p)), "bin") {
		p = filepath.Dir(filepath.Dir(p))
	}
	if strings.EqualFold(filepath.Base(p), "echovr.exe") {
		p = filepath.Dir(filepath.Dir(filepath.Dir(p)))
	}
	return p
}

func validRoot(r string) bool {
	return exists(filepath.Join(r, "bin", "win10", "asset_patches", "manifest.json"))
}

func findInstalls(override string) []string {
	var cands []string
	if override != "" {
		cands = append(cands, normalizeRoot(override))
	} else {
		// 1. where the nEVR runtime says it's installed
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			if b, err := os.ReadFile(filepath.Join(la, "nevr", "echovr", "installer", "nevr-install.txt")); err == nil {
				re := regexp.MustCompile(`(?i)[a-z]:\\[^\r\n"<>|]*?\\bin\\win10`)
				for _, m := range re.FindAllString(string(b), -1) {
					cands = append(cands, normalizeRoot(m))
				}
			}
		}
		// 2. the usual library folders on every drive, plus launcher-managed copies inside them
		if runtime.GOOS == "windows" {
			bases := []string{`Program Files\Meta Horizon\Software\Software`, `Program Files\Oculus\Software\Software`,
				`Meta Horizon\Software\Software`, `Oculus\Software\Software`, `OculusApps\Software`, `Games`, ``,
				`Program Files (x86)\Oculus\Software\Software`, `SteamLibrary\steamapps\common`}
			for d := 'C'; d <= 'Z'; d++ {
				drive := string(d) + `:\`
				if !exists(drive) {
					continue
				}
				for _, b := range bases {
					r := filepath.Join(drive, b, "ready-at-dawn-echo-arena")
					cands = append(cands, r)
					nested, _ := filepath.Glob(filepath.Join(r, "bin", "win10", "*", "ready-at-dawn-echo-arena"))
					cands = append(cands, nested...)
				}
			}
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range cands {
		k := strings.ToLower(filepath.Clean(c))
		if seen[k] || !validRoot(c) {
			continue
		}
		seen[k] = true
		out = append(out, filepath.Clean(c))
	}
	// the copy that was played most recently first (the launcher-managed one, not Meta's original)
	played := func(r string) int64 {
		if fi, err := os.Stat(filepath.Join(r, "bin", "win10", "logs", "nevr-boot.jsonl")); err == nil {
			return fi.ModTime().Unix()
		}
		if fi, err := os.Stat(filepath.Join(r, "bin", "win10", "logs")); err == nil {
			return fi.ModTime().Unix() / 2
		}
		return 0
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := played(out[i]), played(out[j])
		if pi != pj {
			return pi > pj
		}
		return out[i] < out[j]
	})
	return out
}

// ---------------------------------------------------------------- PC install

// applyPC makes one EchoVRCE install match latest.json. Returns a short summary.
func applyPC(root string, l *Latest, st *State) (string, error) {
	ap := filepath.Join(root, "bin", "win10", "asset_patches")
	manPath := filepath.Join(ap, "manifest.json")
	manB, err := os.ReadFile(manPath)
	if err != nil {
		return "", err
	}
	man := string(manB)
	orig := man
	if err := checkWritable(ap); err != nil {
		return "", err
	}
	t := st.PC[root]
	if t == nil {
		t = &Target{Applied: map[string]string{}}
		st.PC[root] = t
	}
	// keep a copy of EchoVRCE's list the first time we touch it
	bk := filepath.Join(stateDir(), "backups", sha256Bytes([]byte(strings.ToLower(root)))[:12])
	if !exists(filepath.Join(bk, "manifest.json")) && !strings.Contains(man, `"`+xmasFolder+`/`) {
		_ = os.MkdirAll(bk, 0o755)
		_ = os.WriteFile(filepath.Join(bk, "manifest.json"), manB, 0o644)
		_ = os.WriteFile(filepath.Join(bk, "game-folder.txt"), []byte(root), 0o644)
	}
	want := map[string]bool{}
	applied, kept := 0, 0
	if l.PC != nil {
		for i, e := range l.PC.Files {
			want[e.Slot] = true
			i, n, label := i, len(l.PC.Files), e.name()
			reportProgress(i, n, 0, label)
			ref, xref := `"posters/`+e.Slot+`"`, `"`+xmasFolder+`/`+e.Slot+`"`
			if !strings.Contains(man, ref) && !strings.Contains(man, xref) {
				say("  %s: not used by this EchoVRCE version - skipped", e.Slot)
				continue
			}
			ok, why := baseMatches(filepath.Join(ap, "posters", e.Slot), e.Base)
			if !ok {
				say("  %s: %s - keeping EchoVRCE's screen until the add-on catches up", e.Slot, why)
				man = strings.ReplaceAll(man, xref, ref)
				delete(t.Applied, e.Slot)
				kept++
				continue
			}
			dst := filepath.Join(ap, xmasFolder, e.Slot)
			if h, _ := sha256File(dst); h != e.SHA256 {
				src, err := getFile(l, e, func(f float64) { reportProgress(i, n, f, label) })
				if err != nil {
					say("  %s: %v", e.name(), err)
					man = strings.ReplaceAll(man, xref, ref)
					delete(t.Applied, e.Slot)
					continue
				}
				_ = os.MkdirAll(filepath.Join(ap, xmasFolder), 0o755)
				if err := copyFile(src, dst); err != nil {
					return "", err
				}
			}
			man = strings.ReplaceAll(man, ref, xref)
			t.Applied[e.Slot] = e.SHA256
			applied++
		}
	}
	// screens the add-on no longer changes go back to EchoVRCE's
	for slot := range t.Applied {
		if !want[slot] {
			man = strings.ReplaceAll(man, `"`+xmasFolder+`/`+slot+`"`, `"posters/`+slot+`"`)
			delete(t.Applied, slot)
			defer os.Remove(filepath.Join(ap, xmasFolder, slot)) // after the list no longer points at it
		}
	}
	if man != orig {
		if err := writeAtomic(manPath, []byte(man)); err != nil {
			return "", err
		}
	}
	t.Version = l.Version
	return fmt.Sprintf("%d Christmas screen(s) on, %d left as EchoVRCE's", applied, kept), nil
}

func baseMatches(p string, b Base) (bool, string) {
	fi, err := os.Stat(p)
	if err != nil {
		return false, "EchoVRCE's original is missing"
	}
	if b.Size != 0 && fi.Size() != b.Size {
		return false, "EchoVRCE changed this screen"
	}
	if b.SHA != "" {
		if h, _ := sha256File(p); h != b.SHA {
			return false, "EchoVRCE changed this screen"
		}
	}
	if b.HeaderSHA != "" {
		f, err := os.Open(p)
		if err != nil {
			return false, err.Error()
		}
		head := make([]byte, 148)
		n, _ := io.ReadFull(f, head)
		f.Close()
		head = head[:n]
		if sha256Bytes(head[:min(len(head), ddsHeaderLen(head))]) != b.HeaderSHA {
			return false, "EchoVRCE changed this screen's format"
		}
	}
	return true, ""
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	out.Close()
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}

func checkWritable(dir string) error {
	if fakeReadOnly() {
		return errNeedAdmin
	}
	p := filepath.Join(dir, ".ecl-write-test")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		return errNeedAdmin
	}
	os.Remove(p)
	return nil
}

var errNotPublished = errors.New("not published")

var errNeedAdmin = errors.New("no permission to change the game folder (needs administrator)")

func uninstallPC(root string, st *State) error {
	ap := filepath.Join(root, "bin", "win10", "asset_patches")
	manPath := filepath.Join(ap, "manifest.json")
	if b, err := os.ReadFile(manPath); err == nil {
		man := strings.ReplaceAll(string(b), `"`+xmasFolder+`/`, `"posters/`)
		if man != string(b) {
			if err := writeAtomic(manPath, []byte(man)); err != nil {
				return err
			}
		}
	}
	_ = os.RemoveAll(filepath.Join(ap, xmasFolder))
	delete(st.PC, root)
	return nil
}

// ---------------------------------------------------------------- updates

// runUpdate brings every EchoVRCE install (and a set-up Quest) up to date. Returns how many PC installs it updated.
func runUpdate(src, game string, interactive bool) (int, error) {
	st := loadState()
	st.LastCheck = time.Now().Format(time.RFC3339)
	defer st.save()
	l, err := fetchLatest(src)
	if err != nil {
		return 0, fmt.Errorf("couldn't get update info: %w", err)
	}
	say("%s version %s", l.Name, l.Version)
	done := 0
	selfUpdate(l)

	roots := allRoots(game, st)
	if len(roots) == 0 {
		say("No EchoVRCE install found (needs bin\\win10\\asset_patches).")
	} else if echoRunning() {
		say("Echo VR is running - PC update waits until it's closed.")
	} else {
		for _, r := range roots {
			say("PC: %s", r)
			sum, err := applyPC(r, l, st)
			if errors.Is(err, errNeedAdmin) && interactive && !isAdmin() {
				return done, err
			}
			if err != nil {
				say("  failed: %v", err)
				continue
			}
			say("  %s", sum)
			done++
		}
	}
	if st.Quest != nil { // keep a Quest that was set up in sync when it's plugged in
		if adb := findAdb(false); adb != "" {
			if serial, _ := questDevice(adb); serial != "" {
				say("Quest: updating over USB")
				if err := applyQuest(adb, l, st); err != nil {
					say("  Quest: %v", err)
				}
			}
		}
	}
	reportProgress(1, 1, 0, "")
	return done, nil
}

// allRoots: what the search finds, plus folders picked by hand and installs we already manage.
func allRoots(game string, st *State) []string {
	roots := findInstalls(game)
	extra := append([]string{}, st.Extra...)
	for r := range st.PC {
		extra = append(extra, r)
	}
	sort.Strings(extra)
	for _, r := range extra {
		if validRoot(r) && !contains(roots, r) {
			roots = append(roots, r)
		}
	}
	return roots
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// selfUpdate swaps in a newer installer when running from the installed copy.
func selfUpdate(l *Latest) {
	if l.Installer == nil || !versionGreater(l.Installer.Version, appVersion) {
		return
	}
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Dir(exe), stateDir()) {
		return
	}
	say("Updating the updater to %s...", l.Installer.Version)
	r, err := openURL(resolve(l.base, l.Installer.URL))
	if err != nil {
		say("  %v", err)
		return
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 64<<20))
	if err != nil || sha256Bytes(b) != l.Installer.SHA256 {
		say("  download didn't match - skipped")
		return
	}
	_ = os.Remove(exe + ".old")
	if err := os.Rename(exe, exe+".old"); err != nil {
		return
	}
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		_ = os.Rename(exe+".old", exe)
	}
}

// ---------------------------------------------------------------- Quest (USB / adb)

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

func remoteExists(adb, p string) bool {
	out, _ := adbRun(adb, "shell", "ls "+shq(p)+" >/dev/null 2>&1 && echo yes")
	return strings.Contains(out, "yes")
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func remoteBaseMatches(adb, p string, b Base) (bool, string) {
	out, err := adbRun(adb, "shell", "stat -c %s "+shq(p))
	if err != nil {
		return false, "EchoVRCE's original is missing on the Quest"
	}
	size, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if b.Size != 0 && size != b.Size {
		return false, "EchoVRCE changed this screen"
	}
	if b.SHA != "" {
		out, _ := adbRun(adb, "shell", "sha256sum "+shq(p))
		if f := strings.Fields(out); len(f) == 0 || f[0] != b.SHA {
			return false, "EchoVRCE changed this screen"
		}
	}
	if b.HeaderSHA != "" {
		cmd := exec.Command(adb, "exec-out", "head -c 148 "+shq(p))
		hideWindow(cmd)
		head, _ := cmd.Output()
		if sha256Bytes(head[:min(len(head), ddsHeaderLen(head))]) != b.HeaderSHA {
			return false, "EchoVRCE changed this screen's format"
		}
	}
	return true, ""
}

func applyQuest(adb string, l *Latest, st *State) error {
	if !remoteExists(adb, questPatches+"/manifest.json") {
		return errors.New("EchoVRCE's patch folder isn't on this Quest (is EchoVRCE installed and started once?)")
	}
	if l.Quest == nil || len(l.Quest.Files) == 0 {
		return errors.New("Quest screens aren't published yet - the PC part is installed. Run 'Quest report' and send it to the add-on maker")
	}
	tmp, _ := os.MkdirTemp("", "ecl")
	defer os.RemoveAll(tmp)
	local := filepath.Join(tmp, "manifest.json")
	if out, err := adbRun(adb, "pull", questPatches+"/manifest.json", local); err != nil {
		return fmt.Errorf("couldn't read the Quest's patch list: %s", strings.TrimSpace(out))
	}
	manB, _ := os.ReadFile(local)
	bk := filepath.Join(stateDir(), "backups", "quest")
	if !exists(filepath.Join(bk, "manifest.json")) && !strings.Contains(string(manB), `"`+xmasFolder+`/`) {
		_ = os.MkdirAll(bk, 0o755)
		_ = os.WriteFile(filepath.Join(bk, "manifest.json"), manB, 0o644)
	}
	man := string(manB)
	if st.Quest == nil {
		st.Quest = &Target{Applied: map[string]string{}}
	}
	_, _ = adbRun(adb, "shell", "mkdir -p "+shq(questPatches+"/"+xmasFolder))
	n := 0
	for _, e := range l.Quest.Files {
		ref, xref := `"posters/`+e.Slot+`"`, `"`+xmasFolder+`/`+e.Slot+`"`
		if !strings.Contains(man, ref) && !strings.Contains(man, xref) {
			continue
		}
		if ok, why := remoteBaseMatches(adb, questPatches+"/posters/"+e.Slot, e.Base); !ok {
			say("  %s: %s - keeping EchoVRCE's", e.Slot, why)
			man = strings.ReplaceAll(man, xref, ref)
			continue
		}
		i, n, label := len(st.Quest.Applied), len(l.Quest.Files), e.name()
		src, err := getFile(l, e, func(f float64) { reportProgress(i, n, f, label) })
		if err != nil {
			say("  %s: %v", e.name(), err)
			continue
		}
		if out, err := adbRun(adb, "push", src, questPatches+"/"+xmasFolder+"/"+e.Slot); err != nil {
			say("  %s: push failed: %s", e.Slot, strings.TrimSpace(out))
			continue
		}
		man = strings.ReplaceAll(man, ref, xref)
		st.Quest.Applied[e.Slot] = e.SHA256
		n++
	}
	if man != string(manB) {
		_ = os.WriteFile(local, []byte(man), 0o644)
		if out, err := adbRun(adb, "push", local, questPatches+"/manifest.json"); err != nil {
			return fmt.Errorf("couldn't update the Quest's patch list: %s", strings.TrimSpace(out))
		}
	}
	st.Quest.Version = l.Version
	say("  Quest: %d Christmas screen(s) on - restart Echo VR on the headset", n)
	return nil
}

func uninstallQuest(adb string, st *State) error {
	tmp, _ := os.MkdirTemp("", "ecl")
	defer os.RemoveAll(tmp)
	local := filepath.Join(tmp, "manifest.json")
	if _, err := adbRun(adb, "pull", questPatches+"/manifest.json", local); err == nil {
		b, _ := os.ReadFile(local)
		man := strings.ReplaceAll(string(b), `"`+xmasFolder+`/`, `"posters/`)
		if man != string(b) {
			_ = os.WriteFile(local, []byte(man), 0o644)
			if out, err := adbRun(adb, "push", local, questPatches+"/manifest.json"); err != nil {
				return fmt.Errorf("couldn't restore the Quest's patch list: %s", strings.TrimSpace(out))
			}
		}
	}
	_, _ = adbRun(adb, "shell", "rm -rf "+shq(questPatches+"/"+xmasFolder))
	st.Quest = nil
	return nil
}

// questReport saves what's needed to build Quest screens (no personal data) into a zip on the Desktop.
func questReport(adb string) (string, error) {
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
	info := ""
	for _, c := range []string{"getprop ro.product.model", "getprop ro.build.version.release",
		"dumpsys package " + questPackage + " | grep -m2 -E 'versionName|versionCode'",
		"ls -la " + shq(questPatches), "ls -la " + shq(questPatches+"/posters"),
		"ls -la /sdcard/Android/media/" + questPackage + "/files/_data/*/rad15/android/manifests 2>/dev/null"} {
		out, _ := adbRun(adb, "shell", c)
		info += "$ " + c + "\n" + out + "\n"
	}
	add("info.txt", []byte(info))
	tmp, _ := os.MkdirTemp("", "ecl")
	defer os.RemoveAll(tmp)
	if _, err := adbRun(adb, "pull", questPatches+"/manifest.json", filepath.Join(tmp, "m.json")); err == nil {
		b, _ := os.ReadFile(filepath.Join(tmp, "m.json"))
		add("manifest.json", b)
	}
	out, _ := adbRun(adb, "shell", "ls "+shq(questPatches+"/posters"))
	for _, f := range strings.Fields(out) {
		p := questPatches + "/posters/" + f
		cmd := exec.Command(adb, "exec-out", "head -c 4096 "+shq(p))
		hideWindow(cmd)
		head, _ := cmd.Output()
		add("posters/"+f+".head", head)
		s, _ := adbRun(adb, "shell", "stat -c %s "+shq(p)+"; sha256sum "+shq(p))
		add("posters/"+f+".info", []byte(s))
	}
	return zpath, nil
}

// ---------------------------------------------------------------- install / uninstall

func installSelf() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dst := filepath.Join(stateDir(), appName+".exe")
	if strings.EqualFold(exe, dst) {
		return dst
	}
	_ = os.MkdirAll(stateDir(), 0o755)
	if err := copyFile(exe, dst); err != nil {
		say("Couldn't copy the updater into %s: %v", stateDir(), err)
		return exe
	}
	return dst
}

// installPC puts the Christmas screens in and turns on auto-update.
func installPC(src, game string) error {
	if echoRunning() {
		return errors.New("Close Echo VR first, then try again.")
	}
	n, err := runUpdate(src, game, true)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("Nothing was installed. Echo VR (EchoVRCE) wasn't found, or its screens couldn't be changed.")
	}
	enableAutoUpdate()
	return nil
}

func enableAutoUpdate() {
	exe := installSelf()
	if err := scheduleUpdates(exe); err != nil {
		say("Auto-update couldn't be set up: %v", err)
	} else {
		say("Auto-update is on.")
	}
	registerUninstaller(exe)
}

// uninstallAll removes the add-on from every PC install (and a plugged-in Quest).
// everything is true when nothing of the add-on is left anywhere.
func uninstallAll(game string) (everything bool, err error) {
	st := loadState()
	defer st.save()
	if echoRunning() {
		return false, errors.New("Close Echo VR first, then try again.")
	}
	for _, r := range allRoots(game, st) {
		if err := checkWritable(filepath.Join(r, "bin", "win10", "asset_patches")); err != nil {
			return false, err
		}
		if err := uninstallPC(r, st); err != nil {
			return false, fmt.Errorf("%s: %w", r, err)
		}
		say("PC %s: EchoVRCE's own screens are back", r)
	}
	if st.Quest != nil {
		adb := findAdb(false)
		serial, problem := "", "USB tools (adb) are missing"
		if adb != "" {
			serial, problem = questDevice(adb)
		}
		if serial == "" {
			say("The Quest still has the Christmas screens (%s). Plug it in and remove again to finish.", problem)
			return false, nil
		}
		if err := uninstallQuest(adb, st); err != nil {
			return false, fmt.Errorf("Quest: %w", err)
		}
		say("Quest: EchoVRCE's own screens are back")
	}
	removeSchedule()
	unregisterUninstaller()
	return true, nil
}

// ---------------------------------------------------------------- main

func main() {
	upd := flag.Bool("update", false, "check for updates and apply them (what the hourly task runs)")
	q := flag.Bool("quiet", false, "no output")
	do := flag.String("do", "", "run one action without a window: install | remove | quest-install")
	logTo := flag.String("log", "", "write the action's log here (used by the window)")
	un := flag.Bool("uninstall", false, "open the window ready to remove the add-on")
	src := flag.String("source", "", "latest.json URL or path (default: the add-on's GitHub; 'default' to reset)")
	game := flag.String("game", "", "EchoVRCE game folder")
	noWindow := flag.Bool("no-window", false, "start the app's server but don't open a window (testing)")
	flag.Parse()
	quiet = *q || *do != "" || !*upd

	_ = os.MkdirAll(stateDir(), 0o755)
	logPath := filepath.Join(stateDir(), "log.txt")
	if *logTo != "" {
		logPath, rawLog = *logTo, true
	}
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		if fi, _ := f.Stat(); !rawLog && fi != nil && fi.Size() > 1<<20 { // keep the log small
			f.Close()
			_ = os.Rename(logPath, filepath.Join(stateDir(), "log.old.txt"))
			f, _ = os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		}
		logFile = f
		defer f.Close()
	}
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(exe + ".old")
	}
	st := loadState()
	switch {
	case *src == "default":
		st.Source = ""
		st.save()
	case *src != "": // remember a custom source so the scheduled task uses it too
		s := *src
		if !strings.Contains(s, "://") {
			s, _ = filepath.Abs(s)
		}
		st.Source = s
		st.save()
	}
	source := defaultSource()
	if st.Source != "" {
		source = st.Source
	}

	switch {
	case *upd:
		if source == "" {
			say("No download address - get the installer from the add-on's GitHub releases page.")
			return
		}
		if _, err := runUpdate(source, *game, false); err != nil {
			say("%v", err)
		}
	case *do != "":
		if err := runAction(*do, source, *game); err != nil {
			say("ERROR: %v", err)
			if logFile != nil {
				logFile.Close()
			}
			os.Exit(1)
		}
	default:
		hash := ""
		if *un {
			hash = "remove"
		}
		runUI(source, *game, hash, !*noWindow)
	}
}

// runAction is what an administrator helper runs for the window.
func runAction(action, source, game string) error {
	switch action {
	case "install":
		return installPC(source, game)
	case "remove":
		_, err := uninstallAll(game)
		return err
	}
	return fmt.Errorf("unknown action %q", action)
}
