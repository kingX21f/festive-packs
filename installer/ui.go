package main

// App state and actions behind the window: status (refreshed in the background), jobs (install,
// remove, Quest...), the administrator helper, and screen previews.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type jobState struct {
	ID       int      `json:"id"`
	Kind     string   `json:"kind"`
	Running  bool     `json:"running"`
	Lines    []string `json:"lines"`
	Progress float64  `json:"progress"` // 0..1, or -1 when unknown
	Label    string   `json:"label"`
	Error    string   `json:"error,omitempty"`
	Result   string   `json:"result,omitempty"`
	Path     string   `json:"path,omitempty"`
}

type questInfo struct {
	Tools     bool   `json:"tools"`     // adb available
	State     string `json:"state"`     // none | unauthorized | connected | offline
	Model     string `json:"model"`     // e.g. Quest 3
	Game      bool   `json:"game"`      // Echo VR is installed on the headset
	Data      bool   `json:"data"`      // Echo VR's data is on the headset (it was started once)
	Xmas      string `json:"xmas"`      // Christmas screens: "", on, off, gone (Echo VR's data changed since)
	XmasVer   string `json:"xmasVer"`   // version on the headset
	Started   string `json:"started"`   // last start with our data: "", ok, or what EchoVRCE reported
	Pillow    string `json:"pillow"`    // body pillow: "" or on
	PillowSHA string `json:"pillowSHA"` // picture of the pillow on the headset
	serial    string
	checked   time.Time
}

type app struct {
	mu          sync.Mutex
	source      string
	game        string
	job         *jobState
	jobSeq      int
	jobDone     time.Time
	latest      *Latest
	latestErr   string
	fetched     bool
	fetching    bool
	quest       questInfo
	adb         string
	echoRun     bool
	autoOn      bool
	removed     bool
	installs    []installView
	questAt     time.Time // forces a fresh Quest status check
	lastCheck   string
	refreshed   bool
	rootsAt     time.Time
	roots       []string
	polled      bool         // the headset was checked at least once
	pillowCur   *PillowState // this PC's pillow (from the state file)
	pillowNew   *PillowState // a picture picked in the window, not on a headset yet
	pc          pcPillowView // the pillow on this PC's copies of Echo VR
	pcRoots     []string
	pcRootsAt   time.Time
	pcSearching bool
}

// pcPillowView is what the Body Pillow window shows about this PC's copies of Echo VR.
type pcPillowView struct {
	Checked     bool     `json:"checked"`
	Roots       []string `json:"roots"`       // copies the pillow can go on
	On          []string `json:"on"`          // copies it is on
	Changed     []string `json:"changed"`     // it was on, then something else changed the game's file list
	SHA         string   `json:"sha"`         // picture of the pillow that is on (first copy)
	Running     bool     `json:"running"`     // Echo VR is running
	RunningFrom string   `json:"runningFrom"` // the copy that is running
	Played      string   `json:"played"`      // the copy seen running most recently
	Searching   bool     `json:"searching"`   // the drive search is going
}

// pillowView is what the Body Pillow window shows about the picture.
type pillowView struct {
	Picture string `json:"picture"` // prepared texture to preview ("" = none)
	SHA     string `json:"sha"`
	From    string `json:"from"`
	New     bool   `json:"new"` // picked, not put on the headset yet
}

// ---------------------------------------------------------------- status

type screenView struct {
	Slot    string `json:"slot"`
	Label   string `json:"label"`
	Preview bool   `json:"preview"`
}

type installView struct {
	Root       string `json:"root"`
	Installed  bool   `json:"installed"`
	Version    string `json:"version"`
	Screens    int    `json:"screens"`
	NeedsAdmin bool   `json:"needsAdmin"`
}

type statusView struct {
	App         string        `json:"app"`
	Name        string        `json:"name"`
	Version     string        `json:"version"`
	Published   string        `json:"published"`
	Screens     []screenView  `json:"screens"`
	QuestReady  bool          `json:"questReady"`
	LatestErr   string        `json:"latestErr"`
	Fetching    bool          `json:"fetching"`
	Installs    []installView `json:"installs"`
	EchoRunning bool          `json:"echoRunning"`
	AutoUpdate  bool          `json:"autoUpdate"`
	Quest       questInfo     `json:"quest"`
	Job         *jobState     `json:"job"`
	Windows     bool          `json:"windows"`
	LastCheck   string        `json:"lastCheck"`
	Repo        string        `json:"repo"`
	Source      string        `json:"source"`
	Ready       bool          `json:"ready"`
	Busy        bool          `json:"busy"`
	JobAgo      float64       `json:"jobAgo"`
	Pillow      pillowView    `json:"pillowView"`
	PC          pcPillowView  `json:"pc"`
}

func (v statusView) anyOnPC() bool {
	for _, i := range v.Installs {
		if i.Installed {
			return true
		}
	}
	return false
}

func (v statusView) anyOn() bool { return v.anyOnPC() || v.Quest.Xmas == "on" }

func (v statusView) updateReady() bool {
	if v.Version == "" {
		return false
	}
	for _, i := range v.Installs {
		if i.Installed && i.Version != v.Version {
			return true
		}
	}
	return false
}

// refresh re-reads the slow things (installs, permissions) - in the background, never per frame.
func (a *app) refresh(force bool) {
	st := loadState()
	a.mu.Lock()
	game, old, at := a.game, a.roots, a.rootsAt
	a.mu.Unlock()
	roots := old
	if force || time.Since(at) > 15*time.Second || roots == nil {
		roots = allRoots(game, st)
	} else { // between full searches, still pick up installs managed in state
		for r := range st.PC {
			if !contains(roots, r) && validRoot(r) {
				roots = append(roots, r)
			}
		}
		for _, r := range st.Extra {
			if !contains(roots, r) && validRoot(r) {
				roots = append(roots, r)
			}
		}
	}
	a.mu.Lock()
	prevIV := map[string]installView{}
	for _, v := range a.installs {
		prevIV[v.Root] = v
	}
	a.mu.Unlock()
	var iv []installView
	for _, r := range roots {
		v := installView{Root: r}
		if t := st.PC[r]; t != nil && len(t.Applied) > 0 {
			v.Installed, v.Version, v.Screens = true, t.Version, len(t.Applied)
		} else if n := xmasScreensIn(r); n > 0 { // put in by hand before this app existed
			v.Installed, v.Version, v.Screens = true, "earlier", n
		}
		// whether the folder needs admin: only checked now and then (it writes a test file)
		if p, ok := prevIV[r]; ok && !force {
			v.NeedsAdmin = p.NeedsAdmin
		} else {
			v.NeedsAdmin = !isAdmin() && checkWritable(filepath.Join(r, "bin", "win10", "asset_patches")) != nil
		}
		iv = append(iv, v)
	}
	a.mu.Lock()
	if force || roots == nil || time.Since(at) > 15*time.Second {
		a.roots, a.rootsAt = roots, time.Now()
	}
	a.installs, a.lastCheck, a.refreshed = iv, st.LastCheck, true
	a.mu.Unlock()
}

// xmasScreensIn counts Christmas screens already switched on in an install's patch list.
func xmasScreensIn(root string) int {
	b, err := os.ReadFile(filepath.Join(root, "bin", "win10", "asset_patches", "manifest.json"))
	if err != nil {
		return 0
	}
	return strings.Count(string(b), `"`+xmasFolder+`/`)
}

// snapshot is what the window draws from; it only copies memory.
func (a *app) snapshot() statusView {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := statusView{App: appVersion, LatestErr: a.latestErr, Fetching: a.fetching, EchoRunning: a.echoRun,
		AutoUpdate: a.autoOn, Quest: a.quest, Windows: isWindows, LastCheck: a.lastCheck, Installs: a.installs,
		Ready: a.refreshed && (a.fetched || a.latestErr != ""), JobAgo: 1e9, Source: a.source}
	if pillowApp() {
		v.App, v.Ready = pillowAppVersion, a.polled
		v.PC = a.pc
	}
	switch p := a.pillowNew; {
	case p != nil:
		v.Pillow = pillowView{p.Picture, p.SHA, p.From, true}
	case a.pillowCur != nil:
		p = a.pillowCur
		v.Pillow = pillowView{p.Picture, p.SHA, p.From, false}
	}
	if l := a.latest; l != nil {
		v.Name, v.Version, v.Published, v.Repo = l.Name, l.Version, l.Published, l.Repo
		if l.PC != nil {
			for _, e := range l.PC.Files {
				v.Screens = append(v.Screens, screenView{e.Slot, e.name(), e.Preview != ""})
			}
		}
		v.QuestReady = l.QuestData != nil && len(l.QuestData.Files)+len(l.QuestData.Decorate) > 0
	}
	if a.job != nil {
		j := *a.job
		j.Lines = append([]string{}, j.Lines...)
		v.Job = &j
		v.Busy = j.Running
		if !j.Running {
			v.JobAgo = time.Since(a.jobDone).Seconds()
		}
	}
	return v
}

// ---------------------------------------------------------------- background work

func (a *app) fetchLatest() {
	a.mu.Lock()
	if a.fetching {
		a.mu.Unlock()
		return
	}
	a.fetching = true
	src := a.source
	a.mu.Unlock()
	l, err := fetchLatest(src)
	a.mu.Lock()
	a.fetching = false
	if err != nil {
		a.latestErr = err.Error()
	} else {
		a.latest, a.latestErr, a.fetched = l, "", true
	}
	a.mu.Unlock()
}

func (a *app) watch() {
	tick := 0
	for {
		running := !pillowApp() && echoRunning()
		var auto bool
		if tick%5 == 0 && !pillowApp() {
			auto = taskExists()
		}
		a.mu.Lock()
		a.echoRun = running
		if tick%5 == 0 {
			a.autoOn = auto
		}
		adb := a.adb
		a.mu.Unlock()
		if tick%2 == 0 {
			a.pollQuest(adb)
		}
		if pillowApp() && !a.jobRunning() {
			a.pollPC(false)
		}
		if !a.jobRunning() && !pillowApp() {
			a.refresh(false)
		}
		if tick%300 == 299 && !pillowApp() { // every ~10 minutes
			go a.fetchLatest()
		}
		tick++
		time.Sleep(2 * time.Second)
	}
}

// pollPC checks the pillow on this PC's copies of Echo VR (the folder search only now and then, or
// right away when a copy of Echo VR it didn't know about is running).
func (a *app) pollPC(force bool) {
	running := noteRunningEcho()
	a.mu.Lock()
	game, roots, at := a.game, a.pcRoots, a.pcRootsAt
	searching := a.pcSearching
	a.mu.Unlock()
	for _, r := range running {
		if !containsFold(roots, r) {
			force = true
		}
	}
	if force || roots == nil || time.Since(at) > 20*time.Second {
		roots, at = pcPillowRoots(game), time.Now()
	}
	g := loadPCGames()
	v := pcPillowView{Checked: true, Roots: roots, Running: len(running) > 0 || echoRunning(), Played: g.lastPlayed(), Searching: searching}
	if len(running) > 0 {
		v.RunningFrom = running[0]
	}
	for _, r := range roots {
		switch pcPillowStatus(r) {
		case "on":
			v.On = append(v.On, r)
			if ps := loadPCPillow(r); v.SHA == "" && ps != nil && ps.Pillow != nil {
				v.SHA = ps.Pillow.SHA
			}
		case "changed":
			v.Changed = append(v.Changed, r)
		}
	}
	a.mu.Lock()
	a.pc, a.pcRoots, a.pcRootsAt = v, roots, at
	a.mu.Unlock()
}

// searchPC runs the drive search (in the background at start, or for "Search again").
func (a *app) searchPC(budget time.Duration) []string {
	a.mu.Lock()
	a.pcSearching = true
	a.mu.Unlock()
	found := searchDrives(budget)
	a.mu.Lock()
	a.pcSearching = false
	a.mu.Unlock()
	a.pollPC(true)
	return found
}

func (a *app) pollQuest(adb string) {
	q := questInfo{Tools: adb != "", State: "none"}
	if adb != "" {
		out, _ := adbRun(adb, "devices")
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[0] != "List" {
				q.State, q.serial = f[1], f[0]
				if f[1] == "device" {
					q.State = "connected"
					break
				}
			}
		}
		if q.State == "connected" {
			a.mu.Lock()
			prev, force := a.quest, a.questAt
			a.mu.Unlock()
			same := prev.serial == q.serial && prev.Model != ""
			if same && time.Since(prev.checked) < 20*time.Second && prev.checked.After(force) {
				q.Model, q.Game, q.Data, q.Xmas, q.XmasVer, q.Started, q.Pillow, q.PillowSHA, q.checked =
					prev.Model, prev.Game, prev.Data, prev.Xmas, prev.XmasVer, prev.Started, prev.Pillow, prev.PillowSHA, prev.checked
			} else {
				if same {
					q.Model = prev.Model
				} else {
					m, _ := adbRun(adb, "shell", "getprop ro.product.model")
					q.Model = strings.TrimSpace(m)
				}
				p, _ := adbRun(adb, "shell", "pm list packages "+questPackage)
				q.Game = strings.Contains(p, questPackage)
				if q.Game {
					_, _, err := questDataDir(adb, "48037dc70b0ecab2")
					q.Data = err == nil
					st := loadState()
					x := questStatus(adb, q.serial, st)
					q.Xmas, q.XmasVer, q.Started = x.State, x.Version, x.Started
					if qs := st.QuestData[q.serial]; qs != nil && x.State == "on" {
						if !xmasOn(qs) {
							q.Xmas, q.XmasVer = "", "" // only the body pillow is on it
						}
						if qs.Pillow != "" {
							q.Pillow = "on"
							if st.Pillow != nil {
								q.PillowSHA = st.Pillow.SHA
							}
						}
					}
				}
				q.checked = time.Now()
			}
		}
	}
	a.mu.Lock()
	a.quest, a.polled = q, true
	a.mu.Unlock()
}

// ---------------------------------------------------------------- jobs

func (a *app) startJob(kind string, fn func(j *jobState) error) error {
	a.mu.Lock()
	if a.job != nil && a.job.Running {
		a.mu.Unlock()
		return errors.New("busy")
	}
	a.jobSeq++
	j := &jobState{ID: a.jobSeq, Kind: kind, Running: true, Progress: -1}
	a.job = j
	a.mu.Unlock()

	sayHook = func(msg string) {
		a.mu.Lock()
		j.Lines = append(j.Lines, strings.TrimSpace(msg))
		a.mu.Unlock()
	}
	progressHook = func(step, steps int, frac float64, label string) {
		a.mu.Lock()
		j.Progress = (float64(step) + frac) / float64(steps)
		if label != "" {
			j.Label = label
		}
		a.mu.Unlock()
	}
	go func() {
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("unexpected problem: %v", r)
				}
			}()
			return fn(j)
		}()
		auto := taskExists()
		a.refresh(true)
		a.mu.Lock()
		a.autoOn = auto
		a.jobDone = time.Now()
		j.Running = false
		if err != nil {
			j.Error = err.Error()
			if logFile != nil {
				fmt.Fprintf(logFile, "%s ERROR %s: %v\n", time.Now().Format("2006-01-02 15:04:05"), kind, err)
			}
		} else if j.Progress >= 0 {
			j.Progress = 1
		}
		a.mu.Unlock()
		sayHook, progressHook = nil, nil
	}()
	return nil
}

func (a *app) needsAdmin() bool {
	if isAdmin() {
		return false
	}
	for _, r := range allRoots(a.game, loadState()) {
		if checkWritable(filepath.Join(r, "bin", "win10", "asset_patches")) != nil {
			return true
		}
	}
	return false
}

// elevated runs "--do <action>" as administrator and streams its log into the job.
func (a *app) elevated(j *jobState, action string) error {
	say("Windows will ask for permission to change the game folder.")
	logp := filepath.Join(os.TempDir(), fmt.Sprintf("ecl-%d.log", time.Now().UnixNano()))
	_ = os.WriteFile(logp, nil, 0o644)
	defer os.Remove(logp)
	args := []string{"--do", action, "--log", logp}
	if a.game != "" {
		args = append(args, "--game", a.game)
	}
	wait, err := startElevated(args...)
	if err != nil {
		return errors.New("Windows didn't give permission, so nothing was changed.")
	}
	var off int64
	var last string
	done := make(chan int, 1)
	go func() { done <- wait() }()
	read := func() {
		f, err := os.Open(logp)
		if err != nil {
			return
		}
		defer f.Close()
		_, _ = f.Seek(off, io.SeekStart)
		b, _ := io.ReadAll(f)
		i := strings.LastIndexByte(string(b), '\n')
		if i < 0 {
			return
		}
		off += int64(i + 1)
		for _, line := range strings.Split(string(b[:i]), "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.HasPrefix(line, "@progress ") {
				var step, steps int
				var frac float64
				f := strings.SplitN(line, " ", 5)
				if len(f) >= 4 {
					step, _ = strconv.Atoi(f[1])
					steps, _ = strconv.Atoi(f[2])
					frac, _ = strconv.ParseFloat(f[3], 64)
					label := ""
					if len(f) == 5 {
						label = f[4]
					}
					reportProgress(step, steps, frac, label)
				}
				continue
			}
			if strings.HasPrefix(line, "ERROR: ") {
				last = strings.TrimPrefix(line, "ERROR: ")
				continue
			}
			say("%s", line)
		}
	}
	for {
		select {
		case code := <-done:
			read()
			if code != 0 {
				if last == "" {
					last = "the administrator helper stopped unexpectedly"
				}
				return errors.New(last)
			}
			return nil
		case <-time.After(300 * time.Millisecond):
			read()
		}
	}
}

func (a *app) action(name string) (any, error) {
	a.mu.Lock()
	source, game, adb := a.source, a.game, a.adb
	a.mu.Unlock()
	switch name {
	case "check":
		go a.fetchLatest()
		return nil, nil
	case "install":
		return nil, a.startJob("install", func(j *jobState) error {
			if len(allRoots(game, loadState())) == 0 {
				return errors.New("Echo VR (EchoVRCE) wasn't found on this PC. Choose its game folder first.")
			}
			if echoRunning() {
				return errors.New("Close Echo VR first, then try again.")
			}
			var err error
			if a.needsAdmin() {
				err = a.elevated(j, "install")
			} else {
				err = installPC(source, game)
			}
			if err == nil {
				a.mu.Lock()
				a.removed = false
				a.autoOn = taskExists()
				j.Result = "Start Echo VR and go to the lobby."
				a.mu.Unlock()
			}
			go a.fetchLatest()
			return err
		})
	case "remove":
		return nil, a.startJob("remove", func(j *jobState) error {
			var all bool
			var err error
			if a.needsAdmin() {
				if err = a.elevated(j, "remove"); err == nil {
					st := loadState()
					all = len(st.PC) == 0 && len(st.QuestData) == 0
					if all { // the helper ran as admin; take the schedule and Apps entry away here too
						removeSchedule()
						unregisterUninstaller()
					}
				}
			} else {
				all, err = uninstallAll(game)
			}
			if err != nil {
				return err
			}
			a.mu.Lock()
			a.removed = all
			a.autoOn = taskExists()
			if all {
				j.Result = "EchoVRCE's own screens are back."
			} else {
				j.Result = "Removed from this PC. Plug in the Quest and remove again to finish."
			}
			a.mu.Unlock()
			return nil
		})
	case "pick-folder":
		return nil, a.startJob("pick", func(j *jobState) error {
			p, err := pickFolder()
			if err != nil || p == "" {
				return err
			}
			r := normalizeRoot(p)
			if !validRoot(r) {
				// they may have picked the outer Meta folder, or the launcher's folder (pc-latest) around the game
				nested, _ := filepath.Glob(filepath.Join(r, "bin", "win10", "*", "ready-at-dawn-echo-arena"))
				nested = append(nested, filepath.Join(r, "ready-at-dawn-echo-arena"))
				side, _ := filepath.Glob(filepath.Join(r, "*", "ready-at-dawn-echo-arena"))
				nested = append(nested, side...)
				for _, n := range nested {
					if validRoot(n) {
						r = n
						break
					}
				}
			}
			if !validRoot(r) {
				return errors.New("That folder doesn't have EchoVRCE in it. Pick the ready-at-dawn-echo-arena folder that has bin\\win10\\asset_patches inside.")
			}
			st := loadState()
			if !contains(st.Extra, r) {
				st.Extra = append(st.Extra, r)
				st.save()
			}
			j.Result = "Found Echo VR in " + r
			return nil
		})
	case "get-tools":
		return nil, a.startJob("tools", func(j *jobState) error {
			say("Downloading Android's USB tools (adb) from Google...")
			p := findAdb(true)
			if p == "" {
				return errors.New("The USB tools couldn't be downloaded. Check your internet connection and try again.")
			}
			a.mu.Lock()
			a.adb = p
			a.mu.Unlock()
			a.pollQuest(p)
			j.Result = "USB tools are ready."
			return nil
		})
	case "pillow-pick":
		return nil, a.startJob("pillow-pick", func(j *jobState) error {
			p, err := pickPicture()
			if err != nil || p == "" {
				return err
			}
			say("Fitting the picture onto the pillow...")
			ps, err := preparePillowFile(p)
			if err != nil {
				return err
			}
			a.mu.Lock()
			a.pillowNew = ps
			a.mu.Unlock()
			j.Result = "Now put it on your Quest or this PC."
			return nil
		})
	case "pillow-install", "pillow-remove":
		return nil, a.startJob(name, func(j *jobState) error {
			defer func() {
				a.mu.Lock()
				a.questAt = time.Now()
				a.mu.Unlock()
			}()
			if adb == "" {
				return errors.New("The USB tools (adb) aren't set up yet.")
			}
			serial, problem := questDevice(adb)
			if serial == "" {
				return errors.New(strings.ToUpper(problem[:1]) + problem[1:] + ".")
			}
			st := loadState()
			defer st.save()
			if name == "pillow-remove" {
				if err := pillowQuestRemove(adb, serial, source, st); err != nil {
					return err
				}
				a.mu.Lock()
				a.pillowCur, a.pillowNew = latestPCPillow(), nil // a pillow on this PC keeps its picture
				a.mu.Unlock()
				j.Result = "The default booster is back to normal."
				return nil
			}
			a.mu.Lock()
			pick := a.pillowNew
			if cur := a.pillowCur; pick == nil && cur != nil && (st.Pillow == nil || st.Pillow.SHA != cur.SHA) {
				pick = cur // put on this PC since: the same picture goes on the Quest
			}
			a.mu.Unlock()
			old := st.Pillow
			if pick != nil {
				st.Pillow = pick
			}
			if err := pillowQuestInstall(adb, serial, source, st); err != nil {
				st.Pillow = old
				return err
			}
			a.mu.Lock()
			a.pillowCur, a.pillowNew = st.Pillow, nil
			a.mu.Unlock()
			j.Result = "Start Echo VR, wear the default booster and look at yourself."
			return nil
		})
	case "pillow-pc-pick":
		return nil, a.startJob("pillow-pc-pick", func(j *jobState) error {
			p, err := pickFolder()
			if err != nil || p == "" {
				return err
			}
			r, ok := pcGameRoot(p)
			if !ok {
				return errors.New("That folder doesn't have Echo VR for PC in it. Choose the folder that has bin\\win10\\echovr.exe inside (usually called ready-at-dawn-echo-arena).")
			}
			updatePCGames(func(g *pcGames) {
				if !containsFold(g.Chosen, r) {
					g.Chosen = append(g.Chosen, r)
				}
			})
			a.pollPC(true)
			j.Result = "Found " + pcCopyName(r) + "."
			return nil
		})
	case "pillow-pc-search":
		return nil, a.startJob("pillow-pc-search", func(j *jobState) error {
			say("Looking through this PC's drives for Echo VR...")
			found := a.searchPC(25 * time.Second)
			a.mu.Lock()
			n := len(a.pc.Roots)
			a.mu.Unlock()
			switch {
			case n == 0:
				return errors.New("Echo VR still wasn't found. Start it once with this app open, or choose its folder.")
			case len(found) == 0:
				j.Result = "Nothing new found."
			default:
				j.Result = fmt.Sprintf("Found Echo VR in %d place(s).", n)
			}
			return nil
		})
	case "pillow-pc-install", "pillow-pc-remove":
		return nil, a.startJob(name, func(j *jobState) error {
			defer a.pollPC(true)
			if echoRunning() {
				return errors.New("Close Echo VR first, then try again.")
			}
			roots := pcPillowRoots(game)
			if len(roots) == 0 {
				return errors.New("Echo VR (EchoVRCE) wasn't found on this PC.")
			}
			if name == "pillow-pc-remove" {
				var err error
				if pcNeedsAdmin(roots) {
					err = a.elevated(j, name)
				} else {
					err = pillowPCRemove(game)
				}
				if err != nil {
					return err
				}
				j.Result = "The default booster is back to normal on this PC."
				return nil
			}
			a.mu.Lock()
			pick := a.pillowNew
			if pick == nil {
				pick = a.pillowCur
			}
			a.mu.Unlock()
			if pick == nil {
				return errors.New("Choose a picture first.")
			}
			var err error
			if pcNeedsAdmin(roots) {
				if err = savePCPending(pick); err != nil {
					return err
				}
				err = a.elevated(j, name)
			} else {
				err = pillowPCInstall(game, pick)
			}
			if err != nil {
				return err
			}
			a.mu.Lock()
			a.pillowCur, a.pillowNew = pick, nil
			a.mu.Unlock()
			j.Result = "Start Echo VR on this PC, wear the default booster and look at yourself."
			return nil
		})
	case "quest-install", "quest-remove", "quest-report":
		kind := map[string]string{"quest-install": "quest", "quest-remove": "quest-remove", "quest-report": "report"}[name]
		return nil, a.startJob(kind, func(j *jobState) error {
			defer func() {
				a.mu.Lock()
				a.questAt = time.Now()
				a.mu.Unlock()
			}()
			if adb == "" {
				return errors.New("The USB tools (adb) aren't set up yet.")
			}
			serial, problem := questDevice(adb)
			if serial == "" {
				return errors.New(strings.ToUpper(problem[:1]) + problem[1:] + ".")
			}
			st := loadState()
			defer st.save()
			switch name {
			case "quest-install":
				l, err := fetchLatest(source)
				if err != nil {
					return err
				}
				if err := applyQuest(adb, serial, l, st); err != nil {
					return err
				}
				st.save()
				enableAutoUpdate()
				j.Result = "Start Echo VR on the headset and go to the lobby."
			case "quest-remove":
				if err := removeXmasQuest(adb, serial, st); err != nil {
					return err
				}
				j.Result = "Echo VR's own screens are back on the headset."
			default:
				say("Reading the headset's setup...")
				p, err := questReport(adb, serial, st)
				if err != nil {
					return err
				}
				j.Path = p
				j.Result = "Saved " + filepath.Base(p) + " to your Desktop."
			}
			return nil
		})
	case "auto-on":
		enableAutoUpdate()
	case "auto-off":
		removeSchedule()
	case "show-log":
		showFile(filepath.Join(stateDir(), "log.txt"))
	case "show-report":
		a.mu.Lock()
		p := ""
		if a.job != nil {
			p = a.job.Path
		}
		a.mu.Unlock()
		if p != "" {
			showFile(p)
		}
	default:
		return nil, fmt.Errorf("unknown action %q", name)
	}
	a.mu.Lock()
	a.autoOn = taskExists()
	a.mu.Unlock()
	return nil, nil
}

func (a *app) preview(slot string) (string, error) {
	a.mu.Lock()
	l := a.latest
	a.mu.Unlock()
	if l == nil || l.PC == nil {
		return "", errors.New("no info")
	}
	for _, e := range l.PC.Files {
		if e.Slot != slot || e.Preview == "" {
			continue
		}
		u := resolve(l.base, e.Preview)
		dst := filepath.Join(stateDir(), "cache", "preview-"+sha256Bytes([]byte(u))[:16]+".jpg")
		if exists(dst) {
			return dst, nil
		}
		rc, err := openURL(u)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 4<<20))
		if err != nil {
			return "", err
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		return dst, writeAtomic(dst, b)
	}
	return "", errors.New("no preview")
}

func (a *app) jobRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.job != nil && a.job.Running
}

// ---------------------------------------------------------------- start

func runUI(source, game, hash string, openWindow bool) {
	if source == "" && !pillowApp() {
		showMessage("Echo VR Christmas Lobby", "This copy of the installer has no download address yet.\n\n"+
			"Download EchoChristmasLobby.exe from the add-on's GitHub releases page.")
		return
	}
	a := &app{source: source, game: game, adb: findAdb(false), pillowCur: loadState().Pillow}
	if a.pillowCur == nil {
		a.pillowCur = latestPCPillow()
	}
	if pillowApp() {
		go func() { // the drive search, once in a while, in the background
			g := loadPCGames()
			if t, err := time.Parse(time.RFC3339, g.Search); err != nil || time.Since(t) > 6*time.Hour || len(g.Found) == 0 {
				a.searchPC(10 * time.Second)
			}
		}()
	}
	if !pillowApp() {
		go a.fetchLatest()
		go a.refresh(true)
	}
	go a.watch()
	u := newUI(a, 1)
	if hash == "remove" {
		u.dialog = "remove"
	}
	if openWindow {
		runWindow(u)
	} else {
		renderTests(u)
	}
	// a window closed in the middle of a job: let the job finish first
	for a.jobRunning() {
		time.Sleep(200 * time.Millisecond)
	}
	a.mu.Lock()
	removed := a.removed
	a.mu.Unlock()
	if removed {
		if logFile != nil {
			logFile.Close()
			logFile = nil
		}
		removeStateDirLater()
	}
}

var _ = strconv.Itoa
var _ = io.EOF
