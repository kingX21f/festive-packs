package main

// Finding Echo VR on a PC for the body pillow. Any copy counts that has the game (bin\win10\echovr.exe)
// and its data (_data\...\win10\manifests\48037dc70b0ecab2) - EchoVRCE isn't needed for the pillow.
// Places looked at, most useful first:
//   - the copy that is running right now (and every copy seen running before, remembered)
//   - folders the player chose with "Choose game folder"
//   - the usual library folders, EchoVRCE's install note, the Meta app's library list
//   - paths in launcher / Spark settings files
//   - a short search of the drives and the user's own folders (in the background)
//   - launcher copies inside a found copy (bin\win10\<name>\<game>)

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// pcGames is what the app remembers about the copies of Echo VR on this PC.
type pcGames struct {
	Chosen []string          `json:"chosen,omitempty"` // picked with "Choose game folder"
	Seen   map[string]string `json:"seen,omitempty"`   // copies seen running -> when (RFC 3339)
	Found  []string          `json:"found,omitempty"`  // from the last drive search
	Search string            `json:"search,omitempty"` // when that search ran
}

var pcGamesMu sync.Mutex

func pcGamesPath() string { return filepath.Join(pcStateDir(), "games.json") }

func loadPCGames() *pcGames {
	g := &pcGames{}
	if b, err := os.ReadFile(pcGamesPath()); err == nil {
		_ = json.Unmarshal(b, g)
	}
	if g.Seen == nil {
		g.Seen = map[string]string{}
	}
	return g
}

func (g *pcGames) save() {
	b, _ := json.MarshalIndent(g, "", "  ")
	_ = os.MkdirAll(pcStateDir(), 0o755)
	_ = writeAtomic(pcGamesPath(), b)
}

func updatePCGames(f func(g *pcGames)) {
	pcGamesMu.Lock()
	defer pcGamesMu.Unlock()
	g := loadPCGames()
	f(g)
	g.save()
}

// pcHasGame: a folder with Echo VR for PC and its data in it.
func pcHasGame(r string) bool {
	if !exists(filepath.Join(r, "bin", "win10", "echovr.exe")) {
		return false
	}
	_, err := pcDataDir(r)
	return err == nil
}

// pcGameRoot turns a folder (or echovr.exe, or bin\win10) into a game folder, also looking a little
// way inside it in case the player picked the folder above the game.
func pcGameRoot(p string) (string, bool) {
	if p == "" {
		return "", false
	}
	r := filepath.Clean(normalizeRoot(strings.TrimSpace(p)))
	if pcHasGame(r) {
		return r, true
	}
	for _, pat := range []string{"*", filepath.Join("*", "*"), filepath.Join("Software", "*"), filepath.Join("bin", "win10", "*", "*")} {
		ms, _ := filepath.Glob(filepath.Join(r, pat, "bin", "win10", "echovr.exe"))
		sort.Strings(ms)
		for _, m := range ms {
			if g := normalizeRoot(m); pcHasGame(g) {
				return g, true
			}
		}
	}
	return "", false
}

// launcherCopies: copies a launcher keeps inside a game folder (bin\win10\<name>\<game>).
func launcherCopies(r string) []string {
	ms, _ := filepath.Glob(filepath.Join(r, "bin", "win10", "*", "*", "bin", "win10", "echovr.exe"))
	sort.Strings(ms)
	var out []string
	for _, m := range ms {
		out = append(out, normalizeRoot(m))
	}
	return out
}

// ---------------------------------------------------------------- the copy being played

// noteRunningEcho remembers the copies of Echo VR running now. Returns their game folders.
func noteRunningEcho() []string {
	var roots []string
	for _, exe := range runningEchoExes() {
		if r, ok := pcGameRoot(exe); ok && !containsFold(roots, r) {
			roots = append(roots, r)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	now := time.Now()
	g := loadPCGames()
	stale := false
	for _, r := range roots {
		t, err := time.Parse(time.RFC3339, g.Seen[r])
		if err != nil || now.Sub(t) > 10*time.Minute {
			stale = true
		}
	}
	if stale {
		updatePCGames(func(g *pcGames) {
			for _, r := range roots {
				g.Seen[r] = now.Format(time.RFC3339)
			}
		})
	}
	return roots
}

// lastPlayed is the copy seen running most recently ("" = none seen).
func (g *pcGames) lastPlayed() string {
	best, bt := "", ""
	for r, t := range g.Seen {
		if t > bt {
			best, bt = r, t
		}
	}
	return best
}

// ---------------------------------------------------------------- settings files and the Meta app

var gamePathRe = regexp.MustCompile(`(?i)[a-z]:(?:\\{1,2}|/)[^"'\r\n<>|*?]*?(?:ready-at-dawn-echo-arena|(?:\\{1,2}|/)bin(?:\\{1,2}|/)win10(?:\\{1,2}|/)echovr\.exe)`)

// pathsInFile finds game paths written in a settings file (JSON doubles its backslashes).
func pathsInFile(p string) []string {
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() || fi.Size() > 4<<20 {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []string
	for _, m := range gamePathRe.FindAllString(string(b), -1) {
		m = strings.ReplaceAll(m, `\\`, `\`)
		if !containsFold(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// settingsFileRoots: game folders named in launcher / Spark / EchoVRCE settings.
func settingsFileRoots() []string {
	var dirs []string
	for _, env := range []string{"LOCALAPPDATA", "APPDATA"} {
		if d := os.Getenv(env); d != "" {
			dirs = append(dirs, filepath.Join(d, "nevr"), filepath.Join(d, "IgniteVR"), filepath.Join(d, "EchoVRCE"),
				filepath.Join(d, "EchoRelay"), filepath.Join(d, "echovr-launcher"))
		}
	}
	if runtime.GOOS == "windows" {
		dirs = append(dirs, `C:\Spark`)
	}
	var out []string
	deadline := time.Now().Add(1500 * time.Millisecond)
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, e os.DirEntry, err error) error {
			if err != nil || time.Now().After(deadline) {
				return filepath.SkipDir
			}
			if e.IsDir() {
				if rel, _ := filepath.Rel(d, p); strings.Count(rel, string(filepath.Separator)) >= 3 {
					return filepath.SkipDir
				}
				return nil
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".json", ".txt", ".yaml", ".yml", ".ini", ".cfg", ".config", ".xml", "":
				for _, m := range pathsInFile(p) {
					if r, ok := pcGameRoot(m); ok && !containsFold(out, r) {
						out = append(out, r)
					}
				}
			}
			return nil
		})
	}
	return out
}

// ---------------------------------------------------------------- the drive search

var searchMu sync.Mutex

// searchDrives looks for Echo VR in the user's folders and near the top of every drive. It stops after
// a few seconds or enough folders, and remembers what it found (the administrator helper reads that).
func searchDrives(budget time.Duration) []string {
	searchMu.Lock()
	defer searchMu.Unlock()
	type start struct {
		dir   string
		depth int
	}
	var starts []start
	if env := os.Getenv("ECL_SCAN_ROOTS"); env != "" { // tests
		for _, d := range filepath.SplitList(env) {
			starts = append(starts, start{d, 5})
		}
	} else {
		if h, err := os.UserHomeDir(); err == nil {
			for _, d := range []string{"Desktop", "Downloads", "Documents", "Games", filepath.Join("OneDrive", "Desktop"), filepath.Join("OneDrive", "Documents")} {
				starts = append(starts, start{filepath.Join(h, d), 4})
			}
		}
		if runtime.GOOS == "windows" {
			for c := 'C'; c <= 'Z'; c++ {
				if d := string(c) + `:\`; exists(d) {
					starts = append(starts, start{d, 4})
				}
			}
		}
	}
	skip := map[string]bool{"windows": true, "$recycle.bin": true, "system volume information": true, "programdata": true,
		"appdata": true, "windowsapps": true, "node_modules": true, ".git": true, "winsxs": true, "$windows.~bt": true,
		"$windows.~ws": true, "recovery": true, "msocache": true, "perflogs": true, "_data": true, "packages": true}
	deadline := time.Now().Add(budget)
	visited := 0
	var found []string
	for _, s := range starts {
		_ = filepath.WalkDir(s.dir, func(p string, e os.DirEntry, err error) error {
			if err != nil {
				if e != nil && e.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !e.IsDir() {
				return nil
			}
			visited++
			if visited > 60000 || time.Now().After(deadline) {
				return filepath.SkipAll
			}
			if skip[strings.ToLower(e.Name())] || (e.Type()&os.ModeSymlink != 0) {
				return filepath.SkipDir
			}
			if exists(filepath.Join(p, "bin", "win10", "echovr.exe")) {
				if r, ok := pcGameRoot(p); ok && !containsFold(found, r) {
					found = append(found, r)
				}
				return filepath.SkipDir // launcher copies inside are added later
			}
			if rel, _ := filepath.Rel(s.dir, p); rel != "." && strings.Count(rel, string(filepath.Separator))+1 >= s.depth {
				return filepath.SkipDir
			}
			return nil
		})
	}
	updatePCGames(func(g *pcGames) {
		g.Found, g.Search = found, time.Now().Format(time.RFC3339)
	})
	return found
}

// ---------------------------------------------------------------- all of them

var (
	pcFastMu   sync.Mutex
	pcFastAt   time.Time
	pcFastList []string
)

// pcPillowRoots: the PC copies of Echo VR the pillow can go on (and any it is on), the one played
// most recently first. game: a folder given on the command line (then only that one, plus copies
// the pillow is on).
func pcPillowRoots(game string) []string {
	var out []string
	add := func(p string) {
		if r, ok := pcGameRoot(p); ok && !containsFold(out, r) {
			out = append(out, r)
		}
	}
	g := loadPCGames()
	if game != "" {
		add(game)
	} else {
		for _, r := range noteRunningEcho() {
			add(r)
		}
		seen := make([]string, 0, len(g.Seen))
		for r := range g.Seen {
			seen = append(seen, r)
		}
		sort.Slice(seen, func(i, j int) bool { return g.Seen[seen[i]] > g.Seen[seen[j]] })
		for _, r := range seen {
			add(r)
		}
		for _, r := range g.Chosen {
			add(r)
		}
		// the slower places, at most every 30 seconds
		pcFastMu.Lock()
		if time.Since(pcFastAt) > 30*time.Second || pcFastList == nil {
			var l []string
			l = append(l, findInstalls("")...)
			l = append(l, libraryRoots()...)
			l = append(l, settingsFileRoots()...)
			pcFastList, pcFastAt = l, time.Now()
		}
		fast := append([]string(nil), pcFastList...)
		pcFastMu.Unlock()
		for _, r := range fast {
			add(r)
		}
		for _, r := range g.Found {
			add(r)
		}
		for _, r := range append([]string(nil), out...) {
			for _, n := range launcherCopies(r) {
				add(n)
			}
		}
	}
	if es, err := os.ReadDir(pcStateDir()); err == nil {
		for _, e := range es {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			if b, err := os.ReadFile(filepath.Join(pcStateDir(), e.Name())); err == nil {
				var ps pcPillowState
				if json.Unmarshal(b, &ps) == nil && ps.Root != "" {
					add(ps.Root)
				}
			}
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(filepath.Clean(x), filepath.Clean(s)) {
			return true
		}
	}
	return false
}
