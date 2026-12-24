// Echo VR Christmas Lobby - installer and auto-updater.
//
// Double-click: menu (install/update PC, Quest over USB, Quest report, uninstall).
// --update --quiet : what the hourly scheduled task runs (no window).
// --uninstall      : remove everything.
// --source <url|path to latest.json>, --game <EchoVRCE folder> : overrides (testing / unusual installs).
//
// On PC it only ever touches EchoVRCE's asset-patch list (bin\win10\asset_patches\manifest.json) and its
// own files in asset_patches\posters_xmas and asset_patches\festive_extra (extra textures such as tags,
// added as their own festive_... entries). EchoVRCE's own posters and entries are never modified.
// On Quest (no asset patches there) see quest.go.
package main

import (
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
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

var appVersion = "1.7.0"

// appVersionMark lets a newer app find the version of an installed copy (keep it equal to appVersion).
const appVersionMark = "@@ECL-APP-VERSION@@1.7.0@@"

// appMode: "pillow" when this program runs as the Body Pillow app. One program is both apps: a copy
// whose file name has "pillow" in it is the Body Pillow app (or -ldflags "-X main.appMode=pillow").
// Both share the state folder, so the Christmas app keeps the pillow and the other way round.
var appMode = ""

func init() {
	if exe, err := os.Executable(); err == nil && appMode == "" && strings.Contains(strings.ToLower(filepath.Base(exe)), "pillow") {
		appMode = "pillow"
	}
}

const pillowAppVersion = "1.2.0"

func pillowApp() bool { return appMode == "pillow" }

func appTitle() string {
	if pillowApp() {
		return "Echo VR Body Pillow"
	}
	return "Echo VR Christmas Lobby"
}

var pictureArg string // -picture (Body Pillow app)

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
	appName    = "EchoChristmasLobby"
	taskName   = "EchoChristmasLobby Updater"
	xmasFolder = "posters_xmas"
)

// ---------------------------------------------------------------- data

type Base struct {
	Size      int64  `json:"size"`
	HeaderSHA string `json:"header_sha256,omitempty"`
	SHA       string `json:"sha256,omitempty"`
}

type FileEntry struct {
	Slot     string        `json:"slot"`
	SHA256   string        `json:"sha256"`
	Size     int64         `json:"size"`
	GzSHA256 string        `json:"gz_sha256"`
	GzSize   int64         `json:"gz_size"`
	URL      string        `json:"url"`
	Base     Base          `json:"base"`
	Label    string        `json:"label,omitempty"`
	Preview  string        `json:"preview,omitempty"`
	Name     string        `json:"name,omitempty"` // Quest: the game's file name hash
	Meta     *questTexMeta `json:"meta,omitempty"` // Quest: new texture info, when size/format changes
	Type     string        `json:"type,omitempty"` // Quest: the game's file type hash, when it isn't the texture type (same-size swap)
	// Patch "xor": the download is a patch, not a picture. The new file is the player's own file (Base.SHA)
	// XOR the patch, and must come out as ResultSHA. Nothing of the game's art is published this way.
	Patch     string `json:"patch,omitempty"`
	ResultSHA string `json:"result_sha256,omitempty"`
	Buffer    int    `json:"buffer,omitempty"` // PC patches: which buffer of the game's resource (1 = the picture)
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
	Schema    int        `json:"schema"`
	Name      string     `json:"name"`
	Version   string     `json:"version"`
	Published string     `json:"published"`
	Repo      string     `json:"repo"`
	PC        *Platform  `json:"pc"`
	QuestData *QuestData `json:"quest_data"`
	// PCPatches: extra textures (our own art, e.g. tags) added to EchoVRCE's asset-patch list as their own
	// entries. A separate list so apps from before 1.6.1 never see it.
	PCPatches []FileEntry    `json:"pc_patches,omitempty"`
	Installer *InstallerInfo `json:"installer"`
	base      string         // where latest.json came from (to resolve relative URLs)
}

type Target struct {
	Applied map[string]string `json:"applied"` // slot -> sha256 we put in place
	Version string            `json:"version"`
	Data    *pcDataState      `json:"data,omitempty"` // the same screens written into the game's own files
}

type State struct {
	PC        map[string]*Target     `json:"pc"`                    // key: game folder
	QuestData map[string]*QuestState `json:"quest_data,omitempty"`  // key: headset serial
	Extra     []string               `json:"extra_games,omitempty"` // folders picked by hand
	LastCheck string                 `json:"last_check"`
	Source    string                 `json:"source,omitempty"`
	Pillow    *PillowState           `json:"pillow,omitempty"` // the body pillow this PC puts on the Quest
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
					if b != `` { // the Echo VR launcher's own copies sit beside Meta's (...\Software\Software\pc-latest\...)
						side, _ := filepath.Glob(filepath.Join(drive, b, "*", "ready-at-dawn-echo-arena"))
						cands = append(cands, side...)
					}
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
	if !exists(filepath.Join(bk, "manifest.json")) && !strings.Contains(man, `"`+xmasFolder+`/`) && !strings.Contains(man, `"`+extraFolder+`/`) {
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
	man, extra, cleanup, err := applyPCPatches(ap, man, l)
	if err != nil {
		return "", err
	}
	if man != orig {
		if err := writeAtomic(manPath, []byte(man)); err != nil {
			return "", err
		}
	}
	cleanup() // files the list no longer points at
	t.Version = l.Version
	sum := fmt.Sprintf("%d Christmas screen(s) on, %d left as EchoVRCE's", applied, kept)
	if extra > 0 {
		sum += fmt.Sprintf(", %d extra texture(s)", extra)
	}
	// the same files in the game's own data, so they show even when nEVR doesn't load its asset-patches plugin
	dsum, err := applyPCData(root, ap, l, t)
	switch {
	case errors.Is(err, errNeedAdmin):
		sum += "; game files: need administrator - open the app and press Install once"
	case err != nil:
		sum += "; game files: " + err.Error()
	case dsum != "":
		sum += "; " + dsum
	}
	return sum, nil
}

// ---- extra textures (tags and such): our own entries in EchoVRCE's asset-patch list
const (
	extraFolder = "festive_extra"
	extraPrefix = "festive_"
)

func isHex(s string, n int) bool {
	if len(s) == 0 || len(s) > n {
		return false
	}
	_, err := strconv.ParseUint(s, 16, 64)
	return err == nil
}

func marshalNoEscape(v any, indent bool) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// splitPCPatches: EchoVRCE's list -> top level, its own entries, ours.
func splitPCPatches(man string) (map[string]json.RawMessage, []map[string]any, []map[string]any, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(man), &top); err != nil {
		return nil, nil, nil, err
	}
	var all []map[string]any
	if raw, ok := top["patches"]; ok {
		if err := json.Unmarshal(raw, &all); err != nil {
			return nil, nil, nil, err
		}
	}
	var theirs, ours []map[string]any
	for _, p := range all {
		if lab, _ := p["label"].(string); strings.HasPrefix(lab, extraPrefix) {
			ours = append(ours, p)
		} else {
			theirs = append(theirs, p)
		}
	}
	return top, theirs, ours, nil
}

func joinPCPatches(top map[string]json.RawMessage, list []map[string]any) (string, error) {
	if list == nil {
		list = []map[string]any{}
	}
	raw, err := marshalNoEscape(list, false)
	if err != nil {
		return "", err
	}
	top["patches"] = bytes.TrimSpace(raw)
	out, err := marshalNoEscape(top, true)
	return string(out), err
}

// applyPCPatches puts the extra textures in asset_patches\festive_extra and makes the list hold exactly those
// (as entries labelled festive_...). EchoVRCE's own entries are left as they are.
func applyPCPatches(ap, man string, l *Latest) (string, int, func(), error) {
	nothing := func() {}
	top, theirs, ours, err := splitPCPatches(man)
	if err != nil {
		if len(l.PCPatches) == 0 {
			return man, 0, nothing, nil
		}
		return man, 0, nothing, fmt.Errorf("EchoVRCE's asset list isn't readable: %w", err)
	}
	var want []map[string]any
	keep := map[string]bool{}
	for i, e := range l.PCPatches {
		if !isHex(e.Name, 16) || !isHex(e.Type, 16) || e.Slot == "" || strings.ContainsAny(e.Slot, `/\:*?"<>|`) || e.Buffer < 0 || e.Buffer > 8 {
			say("  %s: not a valid extra texture - skipped", e.name())
			continue
		}
		label := e.name()
		dst := filepath.Join(ap, extraFolder, e.Slot)
		if h, _ := sha256File(dst); h != e.SHA256 {
			src, err := getFile(l, e, func(f float64) { reportProgress(i, len(l.PCPatches), f, label) })
			if err != nil {
				say("  %s: %v", label, err)
				continue
			}
			_ = os.MkdirAll(filepath.Join(ap, extraFolder), 0o755)
			if err := copyFile(src, dst); err != nil {
				return man, 0, nothing, err
			}
		}
		keep[e.Slot] = true
		want = append(want, map[string]any{"label": extraPrefix + strings.TrimSuffix(e.Slot, filepath.Ext(e.Slot)),
			"type_hash": "0x" + strings.ToUpper(e.Type), "name_hash": "0x" + strings.ToUpper(e.Name),
			"file": extraFolder + "/" + e.Slot, "buffer_index": e.Buffer, "enabled": true})
	}
	cleanup := func() {
		ents, _ := os.ReadDir(filepath.Join(ap, extraFolder))
		for _, d := range ents {
			if !keep[d.Name()] {
				_ = os.Remove(filepath.Join(ap, extraFolder, d.Name()))
			}
		}
		if len(keep) == 0 {
			_ = os.Remove(filepath.Join(ap, extraFolder))
		}
	}
	a, _ := marshalNoEscape(ours, false)
	b, _ := marshalNoEscape(want, false)
	if bytes.Equal(a, b) || (len(ours) == 0 && len(want) == 0) {
		return man, len(want), cleanup, nil // already right
	}
	out, err := joinPCPatches(top, append(theirs, want...))
	if err != nil {
		return man, 0, nothing, err
	}
	return out, len(want), cleanup, nil
}

// stripPCPatches takes our entries back out of EchoVRCE's list.
func stripPCPatches(man string) string {
	top, theirs, ours, err := splitPCPatches(man)
	if err != nil || len(ours) == 0 {
		return man
	}
	out, err := joinPCPatches(top, theirs)
	if err != nil {
		return man
	}
	return out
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
	if t := st.PC[root]; t != nil {
		if err := removePCData(root, t); err != nil {
			return err
		}
	}
	ap := filepath.Join(root, "bin", "win10", "asset_patches")
	manPath := filepath.Join(ap, "manifest.json")
	if b, err := os.ReadFile(manPath); err == nil {
		man := strings.ReplaceAll(string(b), `"`+xmasFolder+`/`, `"posters/`)
		man = stripPCPatches(man)
		if man != string(b) {
			if err := writeAtomic(manPath, []byte(man)); err != nil {
				return err
			}
		}
	}
	_ = os.RemoveAll(filepath.Join(ap, xmasFolder))
	_ = os.RemoveAll(filepath.Join(ap, extraFolder))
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
	// keep a Quest that was set up in sync while it's plugged in (never while Echo VR runs on it)
	if len(st.QuestData) > 0 && l.QuestData != nil && len(l.QuestData.Files)+len(l.QuestData.Decorate)+len(l.QuestData.Lobby) > 0 {
		if adb := findAdb(false); adb != "" {
			if serial, _ := questDevice(adb); serial != "" {
				if qs := st.QuestData[serial]; xmasOn(qs) && (qs.Version != l.Version || qs.Lobby != lobbyKey(l.QuestData)) {
					switch {
					case questGameRunning(adb):
						say("Quest: Echo VR is running on the headset - updating it later")
					case questStatus(adb, serial, st).State == "on":
						say("Quest: updating over USB")
						if err := applyQuest(adb, serial, l, st); err != nil {
							say("  Quest: %v", err)
						}
					}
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
	if len(st.QuestData) > 0 {
		adb := findAdb(false)
		serial, problem := "", "USB tools (adb) are missing"
		if adb != "" {
			serial, problem = questDevice(adb)
		}
		if serial != "" && st.QuestData[serial] != nil {
			if err := removeXmasQuest(adb, serial, st); err != nil {
				return false, fmt.Errorf("Quest: %w", err)
			}
		}
		left := 0
		for _, qs := range st.QuestData {
			if xmasOn(qs) {
				left++
			}
		}
		if left > 0 {
			if serial != "" {
				problem = "it's a different headset than the one plugged in"
			}
			say("A Quest still has the Christmas screens (%s). Plug it in and remove again to finish.", problem)
			return false, nil
		}
	}
	removeSchedule()
	unregisterUninstaller()
	return true, nil
}

// ---------------------------------------------------------------- main

func main() {
	upd := flag.Bool("update", false, "check for updates and apply them (what the hourly task runs)")
	q := flag.Bool("quiet", false, "no output")
	do := flag.String("do", "", "run one action without a window: install | remove | quest-install | quest-remove | pillow-install | pillow-remove | pillow-pc-install | pillow-pc-remove")
	logTo := flag.String("log", "", "write the action's log here (used by the window)")
	un := flag.Bool("uninstall", false, "open the window ready to remove the add-on")
	src := flag.String("source", "", "latest.json URL or path (default: the add-on's GitHub; 'default' to reset)")
	game := flag.String("game", "", "EchoVRCE game folder")
	noWindow := flag.Bool("no-window", false, "start the app's server but don't open a window (testing)")
	flag.StringVar(&pictureArg, "picture", "", "Body Pillow app: the picture for the pillow (with -do pillow-install)")
	ver := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *ver {
		fmt.Println(appTitle(), appVersion, pillowAppVersion, appVersionMark)
		return
	}
	if pillowApp() {
		*upd = false // the Body Pillow app has no hourly task
	}
	quiet = *q || *do != "" || !*upd

	_ = os.MkdirAll(stateDir(), 0o755)
	logPath := filepath.Join(stateDir(), "log.txt")
	if pillowApp() {
		logPath = filepath.Join(stateDir(), "pillow-log.txt")
	}
	if *logTo != "" {
		logPath, rawLog = *logTo, true
	}
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		if fi, _ := f.Stat(); !rawLog && fi != nil && fi.Size() > 1<<20 { // keep the log small
			f.Close()
			_ = os.Rename(logPath, strings.TrimSuffix(logPath, ".txt")+".old.txt")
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
	case "pillow-install", "pillow-remove":
		adb := findAdb(true)
		if adb == "" {
			return errors.New("the USB tools (adb) couldn't be downloaded - check the internet connection")
		}
		serial, problem := questDevice(adb)
		if serial == "" {
			return errors.New(problem)
		}
		st := loadState()
		defer st.save()
		if action == "pillow-remove" {
			return pillowQuestRemove(adb, serial, source, st)
		}
		if pictureArg != "" {
			if err := setPillowPicture(st, pictureArg); err != nil {
				return err
			}
		}
		return pillowQuestInstall(adb, serial, source, st)
	case "pillow-pc-install":
		p := loadPCPending()
		if p == nil && pictureArg != "" {
			var err error
			if p, err = preparePillowFile(pictureArg); err != nil {
				return err
			}
		}
		if p == nil {
			p = loadState().Pillow
		}
		if p == nil {
			p = latestPCPillow()
		}
		return pillowPCInstall(game, p)
	case "pillow-pc-remove":
		return pillowPCRemove(game)
	case "quest-install", "quest-remove":
		adb := findAdb(false)
		if adb == "" {
			return errors.New("the USB tools (adb) aren't set up - open the app's Quest page first")
		}
		serial, problem := questDevice(adb)
		if serial == "" {
			return errors.New(problem)
		}
		st := loadState()
		defer st.save()
		if action == "quest-remove" {
			return removeXmasQuest(adb, serial, st)
		}
		l, err := fetchLatest(source)
		if err != nil {
			return err
		}
		return applyQuest(adb, serial, l, st)
	}
	return fmt.Errorf("unknown action %q", action)
}
