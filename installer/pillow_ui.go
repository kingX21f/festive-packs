package main

// The Body Pillow app's window: one page, drawn with the same parts as the Christmas app's window.

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

// pillowFace returns the pillow's picture (the part of the texture the pillow shows), scaled to w x h.
func (u *UI) pillowFace(path, sha string, w, h int) *Img {
	key := fmt.Sprintf("pillow|%s|%d|%d", sha, w, h)
	src := "pillow|" + sha
	u.mu.Lock()
	if m := u.scaled[key]; m != nil {
		u.mu.Unlock()
		return m
	}
	face := u.imgs[src]
	if face == nil && !u.loading[src] {
		u.loading[src] = true
		go func() {
			var m *Img
			if b, err := os.ReadFile(path); err == nil {
				if im, err := png.Decode(bytes.NewReader(b)); err == nil {
					full := FromImage(im)
					if full.W == pillowTex && full.H == pillowTex {
						m = &Img{W: pillowTex, H: pillowArtRows, Pix: full.Pix[:pillowTex*pillowArtRows*4]}
					}
				}
			}
			u.mu.Lock()
			if m != nil {
				u.imgs[src] = m
			}
			u.mu.Unlock()
		}()
	}
	u.mu.Unlock()
	if face == nil {
		return nil
	}
	m := face.Resize(w, h)
	u.mu.Lock()
	u.scaled[key] = m
	u.mu.Unlock()
	return m
}

func (u *UI) pagePillow() {
	s := u.snap
	u.heading("Body Pillow on Quest", "Turns your Quest's default booster into a body pillow with your own picture.")
	u.pillowCard()
	c := u.cv
	q := s.Quest

	// the headset, step by step
	x, y := SW+40, 200.0
	steps := []struct {
		title, desc string
		done        bool
	}{
		{"Get the USB tools", "Android's adb from Google, about 7 MB.", q.Tools},
		{"Plug in your Quest", "USB cable, with developer mode turned on.", q.Tools && q.State != "none"},
		{"Allow USB debugging", "Put the headset on and tap Allow.", q.State == "connected"},
	}
	current := -1
	for i, st := range steps {
		if !st.done {
			current = i
			break
		}
	}
	for i, st := range steps {
		r := u.R(x, y+float64(i)*62, 400, 54)
		c.FillShape(Shape{Rect: r, R: u.p(10)}, cPanel.Alpha(0.95))
		cx, cy := r.X+u.p(28), r.CY()
		switch {
		case st.done:
			c.FillCircle(cx, cy, u.p(12), cGreen)
			s1 := u.p(1)
			c.Polyline([][2]float64{{cx - 5*s1, cy}, {cx - 1.5*s1, cy + 4*s1}, {cx + 5.5*s1, cy - 4*s1}}, u.p(2.2), cWhite)
		case i == current:
			c.StrokeCircle(cx, cy, u.p(11), u.p(2), cOrange)
			c.TextCenter(u.f("inter-bold", 14), cx, cy+u.p(5), fmt.Sprint(i+1), cOrHi, 0)
		default:
			c.StrokeCircle(cx, cy, u.p(11), u.p(1.5), cDim)
			c.TextCenter(u.f("inter-bold", 14), cx, cy+u.p(5), fmt.Sprint(i+1), cDim, 0)
		}
		tc := cText
		if !st.done && i != current {
			tc = cMuted
		}
		c.Text(u.f("inter-semibold", 14), r.X+u.p(54), r.Y+u.p(23), st.title, tc, 0)
		c.Text(u.f("inter", 12), r.X+u.p(54), r.Y+u.p(41), st.desc, cMuted, 0)
	}

	// what to do now
	ay := y + 3*62 + 8
	msg, btn, act, alt, altAct := pillowAdvice(s)
	yy := c.Paragraph(u.f("inter", 14), u.p(x), u.p(ay+14), u.p(400), msg, cSoft, u.p(21))
	if btn != "" {
		r := Rect{u.p(x), yy + u.p(4), u.p(190), u.p(40)}
		label := btn
		if j := s.Job; s.Busy && j != nil && (j.Kind == "tools" || strings.HasPrefix(j.Kind, "pillow-install") || j.Kind == "pillow-remove") {
			label = "Working..."
		}
		a := act
		u.button("pillow-btn", r, label, stSecondary, !s.Busy, func() { u.act(a) })
		if alt != "" {
			aa := altAct
			u.button("pillow-alt", Rect{r.X + r.W + u.p(12), r.Y, u.p(150), r.H}, alt, stGhost, !s.Busy, func() { u.act(aa) })
		}
	}
}

// pillowCard: the picture on a pillow-shaped card, with the button to choose it (both pages).
func (u *UI) pillowCard() {
	c := u.cv
	s := u.snap
	pv := s.Pillow
	card := u.R(LW-40-250, 196, 250, 350)
	c.FillShape(Shape{Rect: card, R: u.p(14)}, cPanel.Alpha(0.95))
	ph := u.p(236)
	pw := ph * pillowAspect
	pr := Rect{card.CX() - pw/2, card.Y + u.p(20), pw, ph}
	pillow := Shape{Rect: pr, R: u.p(14)}
	c.Shadow(pillow, u.p(16), u.p(6), Color{0, 0, 0, 130})
	m := (*Img)(nil)
	if pv.Picture != "" {
		m = u.pillowFace(pv.Picture, pv.SHA, int(pr.W), int(pr.H))
	}
	if m != nil {
		c.DrawImageIn(m, pillow, 1)
		c.StrokeShape(pillow, u.p(1.2), cWhite.Alpha(0.25))
	} else {
		c.FillShape(pillow, cPanel2)
		c.StrokeShape(pillow, u.p(1.5), cLine)
		c.TextCenter(u.f("inter-semibold", 13), pr.CX(), pr.CY()-u.p(4), "No picture", cMuted, 0)
		c.TextCenter(u.f("inter", 12), pr.CX(), pr.CY()+u.p(14), "yet", cDim, 0)
	}
	name := "Tall pictures fit best"
	if pv.From != "" {
		name = filepath.Base(pv.From)
	}
	fs := u.f("inter", 12)
	c.TextCenter(fs, card.CX(), pr.Y+pr.H+u.p(19), fs.Ellipsize(name, card.W-u.p(30), true), cMuted, 0)
	label := "Choose picture"
	if pv.Picture != "" {
		label = "Change picture"
	}
	u.button("pillow-pick", Rect{card.X + u.p(25), card.Y + card.H - u.p(56), card.W - u.p(50), u.p(40)}, label, stSecondary, !s.Busy,
		func() { u.act("pillow-pick") })
}

// pillowAdvice: what the page says, and its buttons.
func pillowAdvice(s statusView) (msg, btn, act, alt, altAct string) {
	q, pv := s.Quest, s.Pillow
	model := strings.TrimPrefix(q.Model, "Meta ")
	if model == "" {
		model = "Your Quest"
	}
	switch {
	case !s.Windows && !q.Tools:
		return "Putting the pillow on a Quest works from Windows.", "", "", "", ""
	case !q.Tools:
		return "This app needs Android's USB tools to talk to the headset.", "Get USB tools", "get-tools", "", ""
	case q.State == "none":
		return "Waiting for a headset. Plug it in with a USB cable.", "", "", "", ""
	case q.State == "unauthorized":
		return "Put the headset on and allow USB debugging for this computer.", "", "", "", ""
	case q.State != "connected":
		return "The headset isn't ready. Unplug it and plug it back in.", "", "", "", ""
	case !q.Game:
		return model + " is connected, but Echo VR isn't installed on it.", "", "", "", ""
	case !q.Data:
		return "Start Echo VR on the headset once and let it finish setting up, then come back here.", "", "", "", ""
	case pv.Picture == "":
		return "Choose a picture for the pillow. Tall pictures fit best, about one wide by three tall.", "Choose picture", "pillow-pick", "", ""
	}
	newPic := pv.New || (q.PillowSHA != "" && pv.SHA != q.PillowSHA)
	xmas := ""
	if q.Xmas == "on" {
		xmas = " Your Christmas lobby stays on."
	}
	switch {
	case q.Pillow == "on" && newPic:
		return "You picked a new picture. Put it on to swap the one on your pillow." + xmas, "Put on Quest", "pillow-install", "Take it off", "pillow-remove"
	case q.Pillow == "on":
		return "The body pillow is on your " + strings.TrimPrefix(model, "Your ") + ". Start Echo VR, wear the default booster and look at yourself. Only you see it.",
			"Put on again", "pillow-install", "Take it off", "pillow-remove"
	default:
		return model + " is connected. Putting the pillow on takes a minute or two, and Echo VR closes on the headset while it goes in." + xmas,
			"Put on Quest", "pillow-install", "", ""
	}
}

// status line and main button for the Body Pillow window
var pillowJobTitles = map[string]string{"pillow-pick": "Choose a picture", "pillow-install": "Putting the pillow on your Quest",
	"pillow-remove": "Taking the pillow off", "tools": "Getting the USB tools",
	"pillow-pc-install": "Putting the pillow on this PC", "pillow-pc-remove": "Taking the pillow off this PC",
	"pillow-pc-pick": "Choose the game folder", "pillow-pc-search": "Looking for Echo VR"}

var pillowJobDone = map[string]string{"pillow-install": "The pillow is on your Quest", "pillow-remove": "The pillow is off",
	"pillow-pick": "Picture ready", "tools": "USB tools are ready",
	"pillow-pc-install": "The pillow is on this PC", "pillow-pc-remove": "The pillow is off this PC",
	"pillow-pc-pick": "Echo VR found", "pillow-pc-search": "Search done"}

func (u *UI) pillowStatus() (title, sub string, dot Color) {
	s := u.snap
	q := s.Quest
	dot = cDim
	if j := s.Job; j != nil {
		if j.Running {
			title = pillowJobTitles[j.Kind]
			if title == "" {
				title = "Working"
			}
			sub = "Working..."
			if len(j.Lines) > 0 {
				sub = j.Lines[len(j.Lines)-1]
			}
			return title, sub, cOrange
		}
		if j.Error != "" && s.JobAgo < 30 {
			return "That didn't work", j.Error, cRed
		}
		if j.Result != "" && s.JobAgo < 30 {
			t := pillowJobDone[j.Kind]
			if t == "" {
				t = "Done"
			}
			return t, j.Result, cGreen
		}
	}
	if u.page == "pillow-pc" {
		return pcPillowLine(s)
	}
	switch {
	case !s.Ready:
		return "Getting ready", "Looking for your Quest.", cDim
	case q.Pillow == "on":
		return "The pillow is on your Quest", "Wear the default booster in Echo VR to see it.", cGreen
	case q.State != "connected":
		return "No headset", "Plug in your Quest with a USB cable.", cDim
	default:
		return "Ready", "Choose a picture, then put it on your Quest.", cDim
	}
}

func (u *UI) pillowMainAction() (label, act string, enabled bool) {
	s := u.snap
	q := s.Quest
	if u.page == "pillow-pc" {
		return pcPillowMain(s)
	}
	switch {
	case s.Busy:
		return "Working", "", false
	case !s.Ready:
		return "Put on Quest", "", false
	case !q.Tools:
		return "Get USB tools", "get-tools", true
	case s.Pillow.Picture == "":
		return "Choose picture", "pillow-pick", true
	case q.State != "connected" || !q.Game || !q.Data:
		return "Put on Quest", "", false
	case q.Pillow == "on" && !s.Pillow.New && (q.PillowSHA == "" || q.PillowSHA == s.Pillow.SHA):
		return "Installed", "", false
	default:
		return "Put on Quest", "pillow-install", true
	}
}

// ---------------------------------------------------------------- the PC page

func (u *UI) pagePillowPC() {
	c := u.cv
	s := u.snap
	pc := s.PC
	u.heading("Body Pillow on PC", "Puts the same pillow on the default booster in Echo VR on this PC.")
	u.pillowCard()

	// the copies of Echo VR found on this PC
	x, y := SW+40, 200.0
	rows := pc.Roots
	if len(rows) > 3 {
		rows = rows[:3]
	}
	h := 54.0
	if len(rows) == 0 {
		r := u.R(x, y, 400, h)
		c.FillShape(Shape{Rect: r, R: u.p(10)}, cPanel.Alpha(0.95))
		msg := "Looking for Echo VR..."
		if pc.Checked && !pc.Searching {
			msg = "Echo VR wasn't found on this PC"
		}
		c.StrokeCircle(r.X+u.p(28), r.CY(), u.p(11), u.p(1.5), cDim)
		c.Text(u.f("inter-semibold", 14), r.X+u.p(54), r.CY()+u.p(5), msg, cMuted, 0)
		y += h + 8
	}
	for _, root := range rows {
		r := u.R(x, y, 400, h)
		c.FillShape(Shape{Rect: r, R: u.p(10)}, cPanel.Alpha(0.95))
		cx, cy := r.X+u.p(28), r.CY()
		state, col := "Normal booster", cMuted
		switch {
		case contains(pc.On, root):
			state, col = "Pillow on", cGreen
			c.FillCircle(cx, cy, u.p(12), cGreen)
			s1 := u.p(1)
			c.Polyline([][2]float64{{cx - 5*s1, cy}, {cx - 1.5*s1, cy + 4*s1}, {cx + 5.5*s1, cy - 4*s1}}, u.p(2.2), cWhite)
		case contains(pc.Changed, root):
			state, col = "Pillow gone (game files changed)", cOrHi
			c.StrokeCircle(cx, cy, u.p(11), u.p(2), cOrange)
		default:
			c.StrokeCircle(cx, cy, u.p(11), u.p(1.5), cDim)
		}
		if strings.EqualFold(root, pc.RunningFrom) {
			state += ", running now"
		} else if strings.EqualFold(root, pc.Played) {
			state += ", the one you played last"
		}
		fs := u.f("inter-semibold", 14)
		c.Text(fs, r.X+u.p(54), r.Y+u.p(23), fs.Ellipsize(pcCopyName(root), u.p(330), true), cText, 0)
		c.Text(u.f("inter", 12), r.X+u.p(54), r.Y+u.p(41), state, col, 0)
		y += h + 8
	}

	// what to do now
	msg, btn, act, alt, altAct := pcPillowAdvice(s)
	yy := c.Paragraph(u.f("inter", 14), u.p(x), u.p(y+14), u.p(400), msg, cSoft, u.p(21))
	if btn != "" {
		r := Rect{u.p(x), yy + u.p(4), u.p(190), u.p(40)}
		label := btn
		if j := s.Job; s.Busy && j != nil && strings.HasPrefix(j.Kind, "pillow-pc") {
			label = "Working..."
		}
		a := act
		u.button("pillow-pc-btn", r, label, stSecondary, !s.Busy, func() { u.act(a) })
		if alt != "" {
			aa := altAct
			u.button("pillow-pc-alt", Rect{r.X + r.W + u.p(12), r.Y, u.p(150), r.H}, alt, stGhost, !s.Busy, func() { u.act(aa) })
		}
		yy = r.Y + r.H
	}
	if len(pc.Roots) > 0 && !pc.Running {
		fs := u.f("inter", 12)
		c.Text(fs, u.p(x), yy+u.p(34), "Plays a copy that isn't listed?", cMuted, 0)
		u.button("pillow-pc-add", Rect{u.p(x) + fs.Width("Plays a copy that isn't listed?") + u.p(10), yy + u.p(14), u.p(150), u.p(30)},
			"Choose game folder", stGhost, !s.Busy, func() { u.act("pillow-pc-pick") })
	}
}

// pcCopyName: a short name for a copy of Echo VR.
func pcCopyName(root string) string {
	parts := strings.FieldsFunc(root, func(r rune) bool { return r == '\\' || r == '/' })
	n := len(parts)
	low := strings.ToLower(root)
	switch {
	case n >= 4 && strings.EqualFold(parts[n-3], "win10"): // a launcher's copy inside the game's own folder
		return "Echo VR (" + parts[n-2] + " copy)"
	case strings.Contains(low, "meta horizon") || strings.Contains(low, "oculus"):
		return "Echo VR (Meta app folder)"
	case n >= 2:
		return "Echo VR in " + parts[n-2]
	}
	return root
}

func pcPillowAdvice(s statusView) (msg, btn, act, alt, altAct string) {
	pc, pv := s.PC, s.Pillow
	switch {
	case !pc.Checked || (len(pc.Roots) == 0 && pc.Searching):
		return "Looking for Echo VR on this PC...", "", "", "", ""
	case len(pc.Roots) == 0:
		return "Start Echo VR once while this app is open and it finds the copy you play. Or choose the game's folder (the one with bin\\win10\\echovr.exe in it).",
			"Choose game folder", "pillow-pc-pick", "Search again", "pillow-pc-search"
	case pc.Running && pc.RunningFrom != "":
		return pcCopyName(pc.RunningFrom) + " is running. Close it first: the pillow goes in while the game is closed.", "", "", "", ""
	case pc.Running:
		return "Echo VR is running. Close it first: the pillow goes in while the game is closed.", "", "", "", ""
	case pv.Picture == "":
		return "Choose a picture for the pillow. Tall pictures fit best, about one wide by three tall.", "Choose picture", "pillow-pick", "", ""
	case len(pc.On) > 0 && pc.Played != "" && !containsFold(pc.On, pc.Played) && containsFold(pc.Roots, pc.Played):
		return "The pillow isn't on the copy you played last (" + pcCopyName(pc.Played) + "). Put it on again to add it there.",
			"Put on again", "pillow-pc-install", "Take it off", "pillow-pc-remove"
	case len(pc.On) > 0 && pv.SHA != pc.SHA:
		return "You picked a new picture. Put it on to swap the one on your pillow.", "Put on PC", "pillow-pc-install", "Take it off", "pillow-pc-remove"
	case len(pc.On) > 0 && len(pc.On) < len(pc.Roots):
		return fmt.Sprintf("The pillow is on %d of the %d copies of Echo VR found here. Put it on again to add it to the others.", len(pc.On), len(pc.Roots)),
			"Put on again", "pillow-pc-install", "Take it off", "pillow-pc-remove"
	case len(pc.On) > 0:
		return "The body pillow is on. Start Echo VR, wear the default booster and look at yourself. Only you see it: other players see the normal booster.",
			"Put on again", "pillow-pc-install", "Take it off", "pillow-pc-remove"
	case len(pc.Changed) > 0:
		return "Echo VR's files changed since the pillow went on (an update or another mod), so it's off now. Put it on again to get it back.",
			"Put on PC", "pillow-pc-install", "Clean up", "pillow-pc-remove"
	}
	return "Takes a few seconds. Echo VR's own files stay as they are, and Take it off puts everything back. Windows may ask for permission, because the game is in Program Files.",
		"Put on PC", "pillow-pc-install", "", ""
}

func pcPillowLine(s statusView) (title, sub string, dot Color) {
	pc := s.PC
	switch {
	case !pc.Checked:
		return "Getting ready", "Looking for Echo VR on this PC.", cDim
	case len(pc.Roots) == 0 && pc.Searching:
		return "Looking for Echo VR", "Searching this PC's drives.", cOrange
	case len(pc.Roots) == 0:
		return "Echo VR not found", "Start it once with this app open, or choose its folder.", cDim
	case len(pc.On) > 0:
		return "The pillow is on this PC", "Wear the default booster in Echo VR to see it.", cGreen
	case pc.Running:
		return "Echo VR is running", "Close it to put the pillow on.", cDim
	}
	return "Ready", "Choose a picture, then put it on this PC.", cDim
}

func pcPillowMain(s statusView) (label, act string, enabled bool) {
	pc := s.PC
	switch {
	case s.Busy:
		return "Working", "", false
	case !pc.Checked || (len(pc.Roots) == 0 && pc.Searching):
		return "Put on PC", "", false
	case len(pc.Roots) == 0:
		return "Choose folder", "pillow-pc-pick", true
	case s.Pillow.Picture == "":
		return "Choose picture", "pillow-pick", true
	case pc.Running:
		return "Put on PC", "", false
	case len(pc.On) > 0 && len(pc.On) == len(pc.Roots) && s.Pillow.SHA == pc.SHA:
		return "Installed", "", false
	}
	return "Put on PC", "pillow-pc-install", true
}

var _ = image.Rect
