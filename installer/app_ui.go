package main

// The launcher window, drawn by the app itself (immediate mode: every frame redraws and records
// where the clickable things are).

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/rand"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed assets/hero.jpg
var heroJPG []byte

//go:embed assets/icon.png
var iconPNG []byte

// logical layout (multiplied by the screen scale)
const (
	LW, LH = 1040.0, 660.0
	SW     = 212.0 // sidebar
	BB     = 88.0  // bottom bar
	TB     = 40.0  // title bar
)

var (
	cBG     = rgb(0x0A1120)
	cSide   = rgb(0x0C1526)
	cPanel  = rgb(0x111C30)
	cPanel2 = rgb(0x17243C)
	cLine   = rgb(0x22304A)
	cText   = rgb(0xEEF3FA)
	cSoft   = rgb(0xC5D3E4)
	cMuted  = rgb(0x8C9DB5)
	cDim    = rgb(0x5D6E86)
	cOrange = rgb(0xFF6A13)
	cOrHi   = rgb(0xFF8743)
	cOrLo   = rgb(0xE35707)
	cBlue   = rgb(0x2E9BFF)
	cGold   = rgb(0xFFC53D)
	cGreen  = rgb(0x22B07D)
	cRed    = rgb(0xFF5A4E)
	cWhite  = rgb(0xFFFFFF)
	bulbCol = []Color{cOrange, cBlue, cGold, cGreen, rgb(0xF4FAFF)}
)

type hit struct {
	r      Rect
	id     string
	fn     func()
	cursor bool
}

type flake struct{ x, y, r, vy, ph, a float64 }

type UI struct {
	a      *app
	scale  float64
	W, H   int
	cv     *Canvas
	start  time.Time
	now    float64
	last   float64
	mx, my float64
	down   string
	hover  string
	hits   []hit

	page      string
	pageT     float64
	heroIdx   int
	heroPrev  int
	heroT     float64
	dialog    string
	lightbox  int
	snow      []flake
	snap      statusView
	toast     string
	toastT    float64
	revealT   float64
	quit      bool
	minimize  bool
	hideUntil bool // window closed during a job: finish it, then exit

	mu      sync.Mutex
	imgs    map[string]*Img // decoded previews by slot ("" = built-in hero)
	loading map[string]bool
	scaled  map[string]*Img
	layers  map[string]*Canvas
	logo    *Img

	static    *Canvas // everything except the snow and the lights, redrawn only when something changes
	staticKey string
}

func newUI(a *app, scale float64) *UI {
	u := &UI{a: a, start: time.Now(), page: "home", lightbox: -1, imgs: map[string]*Img{}, loading: map[string]bool{},
		scaled: map[string]*Img{}, layers: map[string]*Canvas{}, heroPrev: -1, revealT: -1}
	if m, _, err := image.Decode(bytes.NewReader(heroJPG)); err == nil {
		u.imgs[""] = FromImage(m)
	}
	if m, _, err := image.Decode(bytes.NewReader(iconPNG)); err == nil {
		u.logo = FromImage(m)
	}
	rnd := rand.New(rand.NewSource(7))
	for i := 0; i < 80; i++ {
		u.snow = append(u.snow, flake{x: rnd.Float64() * (LW - SW), y: rnd.Float64() * (LH - BB), r: 0.7 + rnd.Float64()*1.9,
			vy: 9 + rnd.Float64()*22, ph: rnd.Float64() * 6.28, a: 0.35 + rnd.Float64()*0.55})
	}
	if pillowApp() {
		u.page = "pillow"
	}
	u.setScale(scale)
	return u
}

func (u *UI) setScale(s float64) {
	u.scale = nearestScale(s)
	u.W, u.H = int(math.Round(LW*u.scale)), int(math.Round(LH*u.scale))
	u.cv = NewCanvas(u.W, u.H)
	u.static = NewCanvas(u.W, u.H)
	u.staticKey = ""
	u.mu.Lock()
	u.scaled = map[string]*Img{}
	u.layers = map[string]*Canvas{}
	u.mu.Unlock()
}

func (u *UI) p(v float64) float64 { return v * u.scale }
func (u *UI) R(x, y, w, h float64) Rect {
	return Rect{math.Round(x * u.scale), math.Round(y * u.scale), math.Round(w * u.scale), math.Round(h * u.scale)}
}
func (u *UI) f(name string, px int) *Face { return font(name, px, u.scale) }

// ---------------------------------------------------------------- input

func (u *UI) hitAt(x, y float64) *hit {
	for i := len(u.hits) - 1; i >= 0; i-- {
		if u.hits[i].r.Contains(x, y) {
			return &u.hits[i]
		}
	}
	return nil
}

func (u *UI) MouseMove(x, y float64) {
	u.mx, u.my = x, y
	id := ""
	if h := u.hitAt(x, y); h != nil {
		id = h.id
	}
	u.hover = id
}

func (u *UI) MouseLeave() { u.hover, u.mx, u.my = "", -1, -1 }

func (u *UI) MouseDown(x, y float64) {
	u.down = ""
	if h := u.hitAt(x, y); h != nil {
		u.down = h.id
	}
}

func (u *UI) MouseUp(x, y float64) {
	h := u.hitAt(x, y)
	if h != nil && h.id == u.down && h.fn != nil {
		h.fn()
	}
	u.down = ""
}

func (u *UI) Key(k string) {
	switch k {
	case "esc":
		if u.lightbox >= 0 {
			u.lightbox = -1
		} else if u.dialog != "" {
			u.dialog = ""
		}
	case "left", "right":
		n := len(u.snap.Screens)
		if u.lightbox >= 0 && n > 0 {
			d := 1
			if k == "left" {
				d = n - 1
			}
			u.lightbox = (u.lightbox + d) % n
		}
	}
}

// Cursor says whether the pointer is over something clickable.
func (u *UI) Cursor() bool {
	h := u.hitAt(u.mx, u.my)
	return h != nil && h.cursor
}

// Draggable says whether a point moves the window (title bar, logo).
func (u *UI) Draggable(x, y float64) bool {
	if u.dialog != "" || u.lightbox >= 0 {
		return y < u.p(TB) && u.hitAt(x, y) == nil
	}
	if h := u.hitAt(x, y); h != nil && h.fn != nil {
		return false
	}
	return y < u.p(TB) || (x < u.p(SW) && y < u.p(96))
}

func (u *UI) add(r Rect, id string, fn func()) {
	u.hits = append(u.hits, hit{r: r, id: id, fn: fn, cursor: fn != nil})
}

func (u *UI) act(name string) {
	go func() {
		if _, err := u.a.action(name); err != nil && err.Error() != "busy" {
			u.showToast(err.Error())
		}
		u.a.refresh(true)
	}()
}

func (u *UI) showToast(s string) {
	u.mu.Lock()
	u.toast, u.toastT = s, u.now
	u.mu.Unlock()
}

// Animating says whether frames should keep coming.
func (u *UI) Animating() bool { return true }

// ---------------------------------------------------------------- images

// image returns the preview for slot, scaled with cover to w x h pixels (loads it in the background).
func (u *UI) image(slot string, w, h int, contain bool) *Img {
	key := fmt.Sprintf("%s|%d|%d|%v", slot, w, h, contain)
	u.mu.Lock()
	if m := u.scaled[key]; m != nil {
		u.mu.Unlock()
		return m
	}
	src := u.imgs[slot]
	if src == nil && slot != "" && !u.loading[slot] {
		u.loading[slot] = true
		go u.loadPreview(slot)
	}
	u.mu.Unlock()
	if src == nil {
		return nil
	}
	var m *Img
	if contain {
		m = src.Contain(w, h)
	} else {
		m = src.Cover(w, h)
	}
	u.mu.Lock()
	u.scaled[key] = m
	u.mu.Unlock()
	return m
}

func (u *UI) loadPreview(slot string) {
	p, err := u.a.preview(slot)
	var m *Img
	if err == nil {
		if b, err := os.ReadFile(p); err == nil {
			if im, _, err := image.Decode(bytes.NewReader(b)); err == nil {
				m = FromImage(im)
			}
		}
	}
	u.mu.Lock()
	if m != nil {
		u.imgs[slot] = m
		u.layers = map[string]*Canvas{}
	}
	if m == nil { // try again later
		go func() { time.Sleep(20 * time.Second); u.mu.Lock(); delete(u.loading, slot); u.mu.Unlock() }()
	}
	u.mu.Unlock()
}

func (u *UI) heroSlot(i int) string {
	s := u.snap.Screens
	if i >= 0 && i < len(s) && s[i].Preview {
		return s[i].Slot
	}
	return ""
}

// background layer for the content area (hero art + shading), cached
func (u *UI) contentLayer(page string, idx int) *Canvas {
	slot := u.heroSlot(idx)
	u.mu.Lock()
	have := u.imgs[slot] != nil
	u.mu.Unlock()
	if !have {
		u.image(slot, 1, 1, false) // start loading
		slot = ""
	}
	key := page + "|" + slot
	if page != "home" {
		key = "page|" + slot
	}
	u.mu.Lock()
	if l := u.layers[key]; l != nil {
		u.mu.Unlock()
		return l
	}
	u.mu.Unlock()
	w, h := int(u.p(LW-SW)), int(u.p(LH-BB))
	l := NewCanvas(w, h)
	l.Clear(cBG)
	u.mu.Lock()
	src := u.imgs[slot]
	u.mu.Unlock()
	if pillowApp() {
		src = nil // no Christmas art in the Body Pillow app
	}
	if src != nil {
		if page == "home" { // the picture sits at the top; the text goes on the snow below it
			bh := int(float64(h) * 0.8)
			l.DrawImage(src.Cover(w, bh), 0, 0, 1)
			l.VGradient(Rect{0, float64(bh) * 0.7, float64(w), float64(bh)*0.3 + 1}, cBG.Alpha(0), cBG)
		} else {
			l.DrawImage(src.Cover(w, h), 0, 0, 1)
		}
	}
	fw, fh := float64(w), float64(h)
	if page == "home" {
		l.HGradient(Rect{0, 0, fw * 0.6, fh}, cBG.Alpha(0.45), cBG.Alpha(0))
		l.VGradient(Rect{0, fh * 0.42, fw, fh * 0.2}, cBG.Alpha(0), cBG.Alpha(0.7))
		l.FillRect(Rect{0, fh * 0.62, fw, fh * 0.38}, cBG.Alpha(0.7))
		l.VGradient(Rect{0, 0, fw, u.p(120)}, cBG.Alpha(0.75), cBG.Alpha(0))
	} else {
		l.FillRect(Rect{0, 0, fw, fh}, cBG.Alpha(0.93))
		l.VGradient(Rect{0, 0, fw, fh}, cBG.Alpha(0.2), cBG.Alpha(0.85))
	}
	u.mu.Lock()
	u.layers[key] = l
	u.mu.Unlock()
	return l
}

// ---------------------------------------------------------------- frame

func (u *UI) Frame() *Canvas {
	u.now = time.Since(u.start).Seconds()
	dt := math.Min(0.1, u.now-u.last)
	u.last = u.now
	u.snap = u.a.snapshot()
	if u.revealT < 0 && u.snap.Ready {
		u.revealT = u.now
	}
	overlay := u.dialog != "" || u.lightbox >= 0
	if key := u.stateKey(); key != u.staticKey {
		u.staticKey = key
		u.renderStatic(dt, overlay)
	}
	u.cv.CopyFrom(u.static)
	if !overlay && !pillowApp() { // the moving parts go on top
		old := u.cv.SetClip(Rect{u.p(SW), 0, u.p(LW - SW), u.p(LH - BB)})
		u.drawSnow(dt)
		u.drawGarland()
		u.cv.RestoreClip(old)
	}
	u.hover = ""
	if h := u.hitAt(u.mx, u.my); h != nil {
		u.hover = h.id
	}
	return u.cv
}

// stateKey changes whenever something visible (other than snow and lights) changes.
func (u *UI) stateKey() string {
	s := u.snap
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s|%d|%s|%d|%.2f|", u.page, u.hover, u.down, u.heroIdx, u.dialog, u.lightbox, u.scale)
	if u.heroPrev >= 0 {
		fmt.Fprintf(&b, "fade%.3f|", u.now)
	}
	u.mu.Lock()
	toastOn := u.toast != "" && u.now-u.toastT < 6.5
	nimg, nlayers := len(u.imgs), len(u.layers)
	u.mu.Unlock()
	if toastOn {
		fmt.Fprintf(&b, "toast%.2f|", u.now)
	}
	fmt.Fprintf(&b, "%d|%d|%v|%v|%s|%s|%v|%v|%v|%v|%v|%s|", nimg, nlayers, s.Ready, s.Busy, s.Version, s.LatestErr,
		s.EchoRunning, s.AutoUpdate, s.Quest, s.QuestReady, s.Installs, s.Repo)
	fmt.Fprintf(&b, "%v|%v|", s.Pillow, s.PC)
	for _, sc := range s.Screens {
		fmt.Fprintf(&b, "%s%v%s,", sc.Slot, sc.Preview, sc.Label)
	}
	if j := s.Job; j != nil {
		fmt.Fprintf(&b, "|%d|%s|%v|%d|%s|%s|%s|%s|%v|", j.ID, j.Kind, j.Running, int(j.Progress*200), j.Label, j.Error, j.Result, j.Path, s.JobAgo < 30)
		if len(j.Lines) > 0 {
			b.WriteString(j.Lines[len(j.Lines)-1])
		}
		if j.Running && j.Progress < 0 {
			fmt.Fprintf(&b, "|t%.2f", u.now) // the busy bar moves
		}
	}
	return b.String()
}

func (u *UI) renderStatic(dt float64, overlay bool) {
	main := u.cv
	u.cv = u.static
	defer func() { u.cv = main }()
	u.hits = u.hits[:0]
	c := u.cv
	c.ResetClip()
	c.Clear(cBG)
	u.drawContent(dt)
	if overlay && !pillowApp() { // frozen snow and lights under the overlay
		old := c.SetClip(Rect{u.p(SW), 0, u.p(LW - SW), u.p(LH - BB)})
		u.drawSnow(0)
		u.drawGarland()
		c.RestoreClip(old)
	}
	u.drawSidebar()
	u.drawBottomBar()
	u.drawWindowButtons()
	if u.lightbox >= 0 {
		u.drawLightbox()
	}
	if u.dialog != "" {
		u.drawDialog()
	}
	u.drawToast()
}

func (u *UI) drawContent(dt float64) {
	c := u.cv
	ox, oy := int(u.p(SW)), 0
	// hero crossfade
	if u.heroPrev >= 0 && u.page == "home" {
		u.heroT += dt / 0.45
		if u.heroT >= 1 {
			u.heroPrev = -1
		}
	}
	page := u.page
	if page != "home" {
		page = "page"
	}
	c.Blit(u.contentLayer(page, u.heroIdx), ox, oy)
	if u.heroPrev >= 0 && u.page == "home" {
		prev := u.contentLayer(page, u.heroPrev)
		blendCanvas(c, prev, ox, oy, 1-easeOut(u.heroT))
	}
	old := c.SetClip(Rect{u.p(SW), 0, u.p(LW - SW), u.p(LH - BB)})
	switch u.page {
	case "home":
		u.pageHome()
	case "screens":
		u.pageScreens()
	case "quest":
		u.pageQuest()
	case "settings":
		u.pageSettings()
	case "pillow":
		u.pagePillow()
	case "pillow-pc":
		u.pagePillowPC()
	}
	c.RestoreClip(old)
}

func blendCanvas(dst, src *Canvas, x, y int, alpha float64) {
	a := int(clamp01(alpha) * 255)
	if a <= 0 {
		return
	}
	for py := 0; py < src.H; py++ {
		dy := py + y
		if dy < 0 || dy >= dst.H {
			continue
		}
		for px := 0; px < src.W; px++ {
			dx := px + x
			if dx < 0 || dx >= dst.W {
				continue
			}
			si, di := (py*src.W+px)*4, (dy*dst.W+dx)*4
			dst.blend(di, Color{src.Pix[si+2], src.Pix[si+1], src.Pix[si], 255}, a)
		}
	}
}

func easeOut(t float64) float64 { t = clamp01(t); return 1 - (1-t)*(1-t)*(1-t) }

func (u *UI) drawSnow(dt float64) {
	c := u.cv
	h := LH - BB
	for i := range u.snow {
		f := &u.snow[i]
		f.y += f.vy * dt
		if f.y > h+4 {
			f.y = -4
		}
		x := f.x + math.Sin(u.now*0.7+f.ph)*8
		c.FillCircle(u.p(SW+x), u.p(f.y), u.p(f.r), cWhite.Alpha(f.a*0.85))
	}
}

// ---------------------------------------------------------------- the lights (also the progress bar)

func (u *UI) drawGarland() {
	c := u.cv
	x0, x1 := SW, LW
	top, sag := TB+2, 20.0
	segs := 4
	seg := (x1 - x0) / float64(segs)
	yAt := func(x float64) float64 {
		t := math.Mod(x-x0, seg) / seg
		return top + sag*4*t*(1-t)
	}
	// wire
	var pts [][2]float64
	for x := x0; x <= x1; x += 6 {
		pts = append(pts, [2]float64{u.p(x), u.p(yAt(math.Min(x, x1-0.01)))})
	}
	c.Polyline(pts, u.p(1.4), rgb(0x1A2433))

	n := int(math.Round((x1 - x0) / 32))
	lit, next, chase := u.lightsState(n)
	for i := 0; i < n; i++ {
		x := x0 + (float64(i)+0.5)*(x1-x0)/float64(n)
		y := yAt(x)
		col := bulbCol[i%len(bulbCol)]
		on := i < lit
		bright := 0.0
		if on {
			bright = 1
			if u.revealT >= 0 && !u.snap.Busy { // the lights come on one by one once
				bright = clamp01((u.now - u.revealT - float64(i)*0.035) / 0.25)
			}
		}
		if i == next {
			bright = 0.45 + 0.55*(0.5+0.5*math.Sin(u.now*7))
			col = cGold
		}
		if chase >= 0 {
			d := math.Abs(float64(i) - chase)
			bright = math.Max(bright, clamp01(1-d/2.5))
			col = bulbCol[i%len(bulbCol)]
		}
		u.bulb(x, y, col, bright)
	}
}

// lightsState: how many bulbs are lit, which one pulses, and where the chase is (-1 = none)
func (u *UI) lightsState(n int) (lit, next int, chase float64) {
	s := u.snap
	next, chase = -1, -1
	if j := s.Job; j != nil && j.Running && (j.Kind == "install" || j.Kind == "quest") {
		if j.Progress >= 0 {
			lit = int(j.Progress * float64(n))
			if lit < n {
				next = lit
			}
			return
		}
		chase = math.Mod(u.now*14, float64(n+6)) - 3
		return
	}
	if j := s.Job; j != nil && j.Running && j.Kind == "remove" {
		chase = float64(n) - math.Mod(u.now*14, float64(n+6)) + 3
		return
	}
	if s.anyOn() {
		return n, -1, -1
	}
	return 0, -1, -1
}

func (u *UI) bulb(x, y float64, col Color, bright float64) {
	c := u.cv
	px, py := u.p(x), u.p(y)
	// socket
	c.FillShape(Shape{Rect: Rect{px - u.p(2.6), py - u.p(1), u.p(5.2), u.p(6)}, R: u.p(1.2)}, rgb(0x2A3646))
	body := mix(rgb(0x2A3647), col, 0.18+0.82*bright)
	if bright > 0.02 {
		c.Glow(px, py+u.p(13), u.p(22), col.Alpha(0.42*bright))
	}
	c.FillCircle(px, py+u.p(11.5), u.p(5.6), body)
	c.FillCircle(px, py+u.p(16.5), u.p(3.2), body)
	if bright > 0.3 {
		c.FillCircle(px-u.p(1.8), py+u.p(9.5), u.p(1.6), cWhite.Alpha(0.55*bright))
	}
}

// ---------------------------------------------------------------- sidebar

func (u *UI) drawSidebar() {
	c := u.cv
	c.FillRect(u.R(0, 0, SW, LH), cSide)
	c.FillRect(Rect{u.p(SW) - 1, 0, 1, u.p(LH)}, cLine)
	// logo
	if u.logo != nil {
		key := fmt.Sprintf("logo|%d", int(u.p(40)))
		u.mu.Lock()
		m := u.scaled[key]
		if m == nil {
			m = u.logo.Resize(int(u.p(40)), int(u.p(40)))
			u.scaled[key] = m
		}
		u.mu.Unlock()
		c.DrawImage(m, int(u.p(22)), int(u.p(26)), 1)
	}
	c.Text(u.f("anton", 20), u.p(72), u.p(46), "ECHO VR", cText, u.p(1.2))
	sub := "Christmas Lobby"
	if pillowApp() {
		sub = "Body Pillow"
	}
	c.Text(u.f("inter-semibold", 12), u.p(72), u.p(63), sub, cOrHi, 0)

	items := []struct{ id, label string }{{"home", "Home"}, {"screens", "Screens"}, {"quest", "Quest"}, {"settings", "Settings"}}
	if pillowApp() {
		items = items[:0]
		items = append(items, struct{ id, label string }{"pillow", "Quest"}, struct{ id, label string }{"pillow-pc", "PC"})
	}
	y := 112.0
	for _, it := range items {
		r := u.R(12, y, SW-24, 44)
		id := "nav-" + it.id
		active := u.page == it.id
		if active {
			c.FillShape(Shape{Rect: r, R: u.p(8)}, cOrange.Alpha(0.13))
			c.FillShape(Shape{Rect: Rect{r.X, r.Y + u.p(10), u.p(3), r.H - u.p(20)}, R: u.p(1.5)}, cOrange)
		} else if u.hover == id {
			c.FillShape(Shape{Rect: r, R: u.p(8)}, cWhite.Alpha(0.045))
		}
		col := cMuted
		if active {
			col = cText
		} else if u.hover == id {
			col = cSoft
		}
		icol := col
		if active {
			icol = cOrHi
		}
		iconName := it.id
		if pillowApp() {
			iconName = map[string]string{"pillow": "quest", "pillow-pc": "screens"}[it.id]
		}
		u.icon(iconName, u.p(38), r.CY(), icol)
		c.Text(u.f("inter-semibold", 14), u.p(60), r.CY()+u.p(5), it.label, col, 0)
		// badges
		if it.id == "home" && u.snap.updateReady() {
			c.FillCircle(r.X+r.W-u.p(16), r.CY(), u.p(4), cOrange)
		}
		if (it.id == "quest" || it.id == "pillow") && u.snap.Quest.State == "connected" {
			c.FillCircle(r.X+r.W-u.p(16), r.CY(), u.p(4), cBlue)
		}
		page := it.id
		u.add(r, id, func() {
			if u.page != page {
				u.page, u.pageT = page, u.now
			}
		})
		y += 48
	}
	// bottom: auto-update + versions
	yb := LH - 74
	if pillowApp() {
		c.Text(u.f("inter", 12), u.p(24), u.p(yb+44), "App "+pillowAppVersion, cDim, 0)
		return
	}
	dot := cDim
	label := "Auto-update off"
	if u.snap.AutoUpdate {
		dot, label = cGreen, "Auto-update on"
	}
	c.FillCircle(u.p(28), u.p(yb), u.p(3.5), dot)
	c.Text(u.f("inter-medium", 13), u.p(40), u.p(yb+4.5), label, cMuted, 0)
	if u.snap.Version != "" {
		c.Text(u.f("inter", 12), u.p(24), u.p(yb+26), "Screens "+u.snap.Version, cDim, 0)
		c.Text(u.f("inter", 12), u.p(24), u.p(yb+44), "App "+appVersion, cDim, 0)
	} else {
		c.Text(u.f("inter", 12), u.p(24), u.p(yb+26), "App "+appVersion, cDim, 0)
	}
}

// icon draws the small line icons in the sidebar.
func (u *UI) icon(name string, cx, cy float64, col Color) {
	c := u.cv
	w := u.p(1.7)
	s := u.p(1)
	switch name {
	case "home":
		c.Polyline([][2]float64{{cx - 8*s, cy - 1*s}, {cx, cy - 8*s}, {cx + 8*s, cy - 1*s}}, w, col)
		c.StrokeShape(Shape{Rect: Rect{cx - 6*s, cy - 2*s, 12 * s, 10 * s}, R: 1.5 * s}, w, col)
		c.FillRect(Rect{cx - 1.5*s, cy + 3*s, 3 * s, 5 * s}, col)
	case "screens":
		c.StrokeShape(Shape{Rect: Rect{cx - 9*s, cy - 7*s, 18 * s, 12 * s}, R: 2 * s}, w, col)
		c.Line(cx-4*s, cy+8.5*s, cx+4*s, cy+8.5*s, w, col)
	case "quest":
		c.StrokeShape(Shape{Rect: Rect{cx - 9*s, cy - 5*s, 18 * s, 11 * s}, R: 4 * s}, w, col)
		c.FillCircle(cx-4*s, cy+0.5*s, 1.8*s, col)
		c.FillCircle(cx+4*s, cy+0.5*s, 1.8*s, col)
	case "pillow":
		c.StrokeShape(Shape{Rect: Rect{cx - 4.5*s, cy - 9*s, 9 * s, 18 * s}, R: 3.5 * s}, w, col)
		c.Line(cx-1.5*s, cy-4*s, cx+1.5*s, cy-4*s, w, col)
	case "settings":
		c.StrokeCircle(cx, cy, 5*s, w, col)
		for k := 0; k < 8; k++ {
			a := float64(k) * math.Pi / 4
			c.Line(cx+math.Cos(a)*6.5*s, cy+math.Sin(a)*6.5*s, cx+math.Cos(a)*8.6*s, cy+math.Sin(a)*8.6*s, w*1.3, col)
		}
		c.FillCircle(cx, cy, 1.8*s, col)
	}
}

// ---------------------------------------------------------------- window buttons

func (u *UI) drawWindowButtons() {
	c := u.cv
	bw, bh := 46.0, 34.0
	for i, id := range []string{"win-min", "win-close"} {
		r := u.R(LW-bw*float64(2-i), 0, bw, bh)
		if u.hover == id {
			bg := cWhite.Alpha(0.08)
			if id == "win-close" {
				bg = rgb(0xE81123)
			}
			c.FillRect(r, bg)
		}
		col := cSoft
		cx, cy := r.CX(), r.CY()
		s := u.p(1)
		if id == "win-min" {
			c.Line(cx-5*s, cy, cx+5*s, cy, u.p(1.2), col)
			u.add(r, id, func() { u.minimize = true })
		} else {
			c.Line(cx-5*s, cy-5*s, cx+5*s, cy+5*s, u.p(1.2), col)
			c.Line(cx-5*s, cy+5*s, cx+5*s, cy-5*s, u.p(1.2), col)
			u.add(r, id, func() { u.quit = true })
		}
	}
}

// ---------------------------------------------------------------- buttons & bits

type btnStyle int

const (
	stPrimary btnStyle = iota
	stSecondary
	stGhost
	stDanger
	stDone
)

func (u *UI) button(id string, r Rect, label string, st btnStyle, enabled bool, fn func()) {
	c := u.cv
	hov := enabled && u.hover == id
	press := hov && u.down == id
	var bg, fg Color
	switch st {
	case stPrimary:
		bg, fg = cOrange, cWhite
		if hov {
			bg = cOrHi
		}
		if press {
			bg = cOrLo
		}
	case stSecondary:
		bg, fg = cBlue.Alpha(0.16), rgb(0x8CC6FF)
		if hov {
			bg = cBlue.Alpha(0.26)
		}
	case stGhost:
		bg, fg = cWhite.Alpha(0.06), cText
		if hov {
			bg = cWhite.Alpha(0.11)
		}
	case stDanger:
		bg, fg = cRed.Alpha(0.16), rgb(0xFF8E85)
		if hov {
			bg, fg = cRed, cWhite
		}
	case stDone:
		bg, fg = cGreen.Alpha(0.16), rgb(0x4FD9A4)
	}
	if !enabled && st != stDone {
		bg, fg = cWhite.Alpha(0.07), cDim
	}
	cut := u.p(8)
	if st == stDone {
		cut = u.p(12)
	}
	if st == stPrimary {
		cut = u.p(12)
		if enabled {
			glow := 0.18
			if hov {
				glow = 0.32
			}
			c.Shadow(Shape{Rect: r, Cut: cut}, u.p(18), u.p(4), cOrange.Alpha(glow))
		}
	}
	s := Shape{Rect: r, Cut: cut}
	if st != stPrimary && st != stDone {
		s = Shape{Rect: r, R: u.p(7)}
	}
	c.FillShape(s, bg)
	if st == stPrimary || st == stDone {
		f := u.f("anton", 20)
		c.TextCenter(f, r.CX(), r.CY()+u.p(8), strings.ToUpper(label), fg, u.p(1.4))
	} else {
		f := u.f("inter-semibold", 14)
		c.TextCenter(f, r.CX(), r.CY()+u.p(5), label, fg, 0)
	}
	if enabled {
		u.add(r, id, fn)
	} else {
		u.hits = append(u.hits, hit{r: r, id: id})
	}
}

func (u *UI) toggle(id string, r Rect, on, enabled bool, fn func()) {
	c := u.cv
	track := cWhite.Alpha(0.14)
	if on {
		track = cGreen
	}
	if !enabled {
		track = track.Alpha(0.4)
	}
	c.FillShape(Shape{Rect: r, R: r.H / 2}, track)
	k := r.H - u.p(6)
	x := r.X + u.p(3)
	if on {
		x = r.X + r.W - u.p(3) - k
	}
	c.FillCircle(x+k/2, r.CY(), k/2, cWhite)
	if enabled {
		u.add(r, id, fn)
	}
}

func (u *UI) chip(x, y float64, text string, dot Color) float64 {
	c := u.cv
	f := u.f("inter-semibold", 12)
	w := f.Width(text) + u.p(24)
	if dot.A > 0 {
		w += u.p(12)
	}
	r := Rect{x, y, w, u.p(26)}
	c.FillShape(Shape{Rect: r, R: r.H / 2}, cWhite.Alpha(0.08))
	c.StrokeShape(Shape{Rect: r, R: r.H / 2}, u.p(1), cWhite.Alpha(0.1))
	tx := x + u.p(12)
	if dot.A > 0 {
		c.FillCircle(tx+u.p(3), r.CY(), u.p(3.5), dot)
		tx += u.p(12)
	}
	c.Text(f, tx, r.CY()+u.p(4.2), text, cSoft, 0)
	return w
}

func (u *UI) heading(title, sub string) {
	c := u.cv
	x := u.p(SW + 40)
	c.Text(u.f("anton", 34), x, u.p(146), title, cText, u.p(0.6))
	if sub != "" {
		c.Text(u.f("inter", 14), x, u.p(172), sub, cMuted, 0)
	}
}

// ---------------------------------------------------------------- pages

func (u *UI) pageHome() {
	c := u.cv
	s := u.snap
	x := SW + 44
	// version chip
	cy := 300.0
	if s.Version != "" {
		label := "Screens version " + s.Version
		dot := Color{}
		if s.updateReady() {
			label, dot = "New screens are ready", cOrange
		}
		u.chip(u.p(x), u.p(cy), label, dot)
	}
	shadow := Color{0, 0, 0, 110}
	ft := u.f("anton", 72)
	by := u.p(404)
	c.Text(ft, u.p(x)+u.p(2), by+u.p(3), "CHRISTMAS LOBBY", shadow, u.p(1.5))
	c.Text(ft, u.p(x), by, "CHRISTMAS LOBBY", cText, u.p(1.5))
	c.Text(u.f("inter", 15), u.p(x), u.p(437), "Holiday screens for the Echo VR lobby. Install once, and new screens arrive on their own.", cSoft, 0)

	// screen picker
	n := len(s.Screens)
	if n == 0 {
		return
	}
	tw, th, gap := 96.0, 48.0, 10.0
	ty := LH - BB - 26 - th
	label := s.Screens[u.heroIdx%n].Label
	c.Text(u.f("inter-semibold", 13), u.p(x), u.p(ty-11), label, cMuted, 0)
	for i, sc := range s.Screens {
		r := u.R(x+float64(i)*(tw+gap), ty, tw, th)
		id := fmt.Sprintf("hero-%d", i)
		sel := i == u.heroIdx
		shape := Shape{Rect: r, R: u.p(6)}
		if sel {
			c.FillShape(Shape{Rect: r.Inset(-u.p(2.5)), R: u.p(8)}, cOrange)
		} else if u.hover == id {
			c.FillShape(Shape{Rect: r.Inset(-u.p(2)), R: u.p(7.5)}, cWhite.Alpha(0.5))
		}
		if m := u.image(sc.Slot, int(r.W), int(r.H), false); sc.Preview && m != nil {
			op := 0.75
			if sel || u.hover == id {
				op = 1
			}
			c.FillShape(shape, rgb(0x050A12))
			c.DrawImageIn(m, shape, op)
		} else {
			c.FillShape(shape, cPanel2)
		}
		idx := i
		u.add(r, id, func() {
			if idx != u.heroIdx {
				u.heroPrev, u.heroIdx, u.heroT = u.heroIdx, idx, 0
			}
		})
	}
}

func (u *UI) pageScreens() {
	c := u.cv
	s := u.snap
	u.heading("Lobby screens", "The Christmas version of every screen in the Echo VR lobby. Click one to see it bigger.")
	cols := 3.0
	gx, gy := SW+40, 200.0
	gap := 18.0
	cw := (LW - SW - 80 - gap*(cols-1)) / cols
	ih := cw / 2
	on := s.anyOnPC()
	for i, sc := range s.Screens {
		col, row := float64(i%3), float64(i/3)
		x, y := gx+col*(cw+gap), gy+row*(ih+58)
		r := u.R(x, y, cw, ih)
		id := fmt.Sprintf("card-%d", i)
		shape := Shape{Rect: r, R: u.p(8)}
		if u.hover == id {
			c.Shadow(shape, u.p(16), u.p(6), cOrange.Alpha(0.25))
		}
		c.FillShape(shape, cPanel2)
		if m := u.image(sc.Slot, int(r.W), int(r.H), false); sc.Preview && m != nil {
			c.DrawImageIn(m, shape, 1)
		} else {
			c.TextCenter(u.f("inter", 12), r.CX(), r.CY()+u.p(4), "Picture comes with the next update", cDim, 0)
		}
		if u.hover == id {
			c.StrokeShape(shape, u.p(2), cOrange)
		}
		c.Text(u.f("inter-semibold", 14), u.p(x), u.p(y+ih+22), u.f("inter-semibold", 14).Ellipsize(sc.Label, u.p(cw), false), cText, 0)
		st, dot := "Not installed yet", cDim
		if on {
			st, dot = "On in your lobby", cGreen
		}
		c.FillCircle(u.p(x+3.5), u.p(y+ih+38), u.p(3), dot)
		c.Text(u.f("inter", 12), u.p(x+12), u.p(y+ih+42), st, cMuted, 0)
		idx := i
		u.add(r, id, func() { u.lightbox = idx })
	}
	if len(s.Screens) == 0 {
		msg := "Loading the screens..."
		if s.LatestErr != "" {
			msg = "Couldn't load the screens. Check your internet connection."
		}
		c.Text(u.f("inter", 14), u.p(gx), u.p(gy+20), msg, cMuted, 0)
	}
}

func (u *UI) pageQuest() {
	c := u.cv
	s := u.snap
	q := s.Quest
	u.heading("Quest", "Put the Christmas screens on a Quest with a USB cable.")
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
		r := u.R(x, y+float64(i)*70, 420, 60)
		c.FillShape(Shape{Rect: r, R: u.p(10)}, cPanel.Alpha(0.95))
		cx, cy := r.X+u.p(30), r.CY()
		switch {
		case st.done:
			c.FillCircle(cx, cy, u.p(13), cGreen)
			s1 := u.p(1)
			c.Polyline([][2]float64{{cx - 5*s1, cy}, {cx - 1.5*s1, cy + 4*s1}, {cx + 5.5*s1, cy - 4*s1}}, u.p(2.2), cWhite)
		case i == current:
			c.StrokeCircle(cx, cy, u.p(12), u.p(2), cOrange)
			c.TextCenter(u.f("inter-bold", 15), cx, cy+u.p(5.5), fmt.Sprint(i+1), cOrHi, 0)
		default:
			c.StrokeCircle(cx, cy, u.p(12), u.p(1.5), cDim)
			c.TextCenter(u.f("inter-bold", 15), cx, cy+u.p(5.5), fmt.Sprint(i+1), cDim, 0)
		}
		tc := cText
		if !st.done && i != current {
			tc = cMuted
		}
		c.Text(u.f("inter-semibold", 15), r.X+u.p(58), r.Y+u.p(26), st.title, tc, 0)
		c.Text(u.f("inter", 13), r.X+u.p(58), r.Y+u.p(45), st.desc, cMuted, 0)
	}
	// what to do now
	ay := y + 3*70 + 14
	msg, btn, act, alt, altAct := "", "", "", "", ""
	model := q.Model
	if model == "" {
		model = "Your Quest"
	}
	switch {
	case !s.Windows && !q.Tools:
		msg = "Installing on a Quest works from Windows."
	case !q.Tools:
		msg, btn, act = "This app needs Android's USB tools to talk to the headset.", "Get USB tools", "get-tools"
	case q.State == "none":
		msg = "Waiting for a headset. Plug it in with a USB cable."
	case q.State == "unauthorized":
		msg = "Put the headset on and allow USB debugging for this computer."
	case q.State != "connected":
		msg = "The headset isn't ready. Unplug it and plug it back in."
	case !q.Game:
		msg = model + " is connected, but Echo VR isn't installed on it."
	case !q.Data:
		msg = "Start Echo VR on the headset once and let it finish setting up, then come back here."
	case !s.QuestReady:
		msg = model + " is connected. Quest screens aren't published yet - check back soon."
	case q.Xmas == "on" && q.XmasVer == s.Version:
		msg, btn, act = "Christmas screens are on your "+strings.TrimPrefix(model, "Your ")+".", "Reinstall", "quest-install"
		alt, altAct = "Remove from Quest", "quest-remove"
	case q.Xmas == "on":
		msg, btn, act = "New Quest screens are ready.", "Update Quest", "quest-install"
		alt, altAct = "Remove from Quest", "quest-remove"
	case q.Xmas == "gone":
		msg, btn, act = "Echo VR's data on the headset was updated, which took the Christmas screens out. Put them back in?", "Install on Quest", "quest-install"
	default:
		msg, btn, act = model+" is connected and ready. Installing takes a minute or two, and Echo VR closes on the headset while the screens go in.", "Install on Quest", "quest-install"
	}
	if q.Xmas == "on" {
		switch q.Started {
		case "ok":
			msg += " Echo VR loaded them the last time it started."
		case "":
			msg += " Start Echo VR on the headset and go to the lobby."
		default:
			msg += " When Echo VR last started it reported \"" + q.Started + "\" for its data. If the game misbehaves, remove them."
		}
	}
	if j := s.Job; j != nil && j.Kind == "report" && !j.Running && j.Path != "" && alt == "" {
		alt, altAct = "Show the report", "show-report"
	}
	yy := c.Paragraph(u.f("inter", 14), u.p(x), u.p(ay+14), u.p(420), msg, cSoft, u.p(21))
	busy := s.Busy
	if btn != "" {
		r := Rect{u.p(x), yy + u.p(2), u.p(200), u.p(40)}
		label := btn
		if j := s.Job; busy && j != nil && (j.Kind == "tools" || j.Kind == "quest" || j.Kind == "quest-remove" || j.Kind == "report") {
			label = "Working..."
		}
		a := act
		u.button("quest-btn", r, label, stSecondary, !busy, func() { u.act(a) })
		if alt != "" {
			aa := altAct
			u.button("quest-alt", Rect{r.X + r.W + u.p(12), r.Y, u.p(170), r.H}, alt, stGhost, !busy, func() { u.act(aa) })
		}
	}
	// headset art
	u.headset(LW-40-280, 200, 280, 230, q)
}

func (u *UI) headset(x, y, w, h float64, q questInfo) {
	c := u.cv
	r := u.R(x, y, w, h)
	c.FillShape(Shape{Rect: r, R: u.p(14)}, cPanel.Alpha(0.95))
	cx, cy := r.CX(), r.Y+u.p(100)
	on := q.State == "connected"
	glow := cDim
	if on {
		glow = cBlue
	} else if q.State == "unauthorized" {
		glow = cOrange
	}
	c.Glow(cx, cy, u.p(120), glow.Alpha(0.25))
	// strap
	c.StrokeShape(Shape{Rect: Rect{cx - u.p(96), cy - u.p(42), u.p(192), u.p(96)}, R: u.p(44)}, u.p(7), rgb(0x2B3850))
	// visor
	visor := Shape{Rect: Rect{cx - u.p(78), cy - u.p(34), u.p(156), u.p(74)}, R: u.p(28)}
	c.Shadow(visor, u.p(14), u.p(6), Color{0, 0, 0, 120})
	c.fillShapeFn(visor, func(px, py int) Color {
		t := (float64(py) - visor.Y) / visor.H
		return mix(rgb(0x3A4A66), rgb(0x1C2537), t)
	})
	c.StrokeShape(visor, u.p(1.2), cWhite.Alpha(0.14))
	// sensors
	for _, dx := range []float64{-48, 48} {
		c.FillCircle(cx+u.p(dx), cy+u.p(4), u.p(9), rgb(0x0E1420))
		c.FillCircle(cx+u.p(dx)-u.p(2.5), cy+u.p(1.5), u.p(2.5), glow.Alpha(0.9))
	}
	// status
	label := "No headset"
	dot := cDim
	switch {
	case on:
		label, dot = strings.TrimSpace(q.Model+" connected"), cGreen
		if q.Model == "" {
			label = "Quest connected"
		}
	case q.State == "unauthorized":
		label, dot = "Waiting for you to allow", cOrange
	case !q.Tools:
		label = "USB tools not set up"
	}
	f := u.f("inter-semibold", 13)
	tw := f.Width(label) + u.p(14)
	tx := cx - tw/2
	c.FillCircle(tx+u.p(4), r.Y+r.H-u.p(34), u.p(4), dot)
	c.Text(f, tx+u.p(14), r.Y+r.H-u.p(29.5), label, cSoft, 0)
}

func (u *UI) pageSettings() {
	c := u.cv
	s := u.snap
	u.heading("Settings", "")
	x, y, w := SW+40, 176.0, LW-SW-80
	busy := s.Busy
	anyOn := s.anyOn()
	game := "Not found yet"
	if len(s.Installs) > 0 {
		game = s.Installs[0].Root
		if len(s.Installs) > 1 {
			game += fmt.Sprintf(" (and %d more)", len(s.Installs)-1)
		}
	}
	rows := []struct {
		id, title, desc string
		ctrl            func(r Rect)
	}{
		{"auto", "Auto-update", "Check for new screens every hour and when you sign in to Windows.", func(r Rect) {
			on := s.AutoUpdate
			u.toggle("auto-toggle", Rect{r.X + r.W - u.p(64), r.CY() - u.p(13), u.p(46), u.p(26)}, on, anyOn || on, func() {
				if on {
					u.act("auto-off")
				} else {
					u.act("auto-on")
				}
			})
		}},
		{"folder", "Game folder", game, func(r Rect) {
			u.button("set-folder", Rect{r.X + r.W - u.p(130), r.CY() - u.p(18), u.p(112), u.p(36)}, "Change", stGhost, !busy, func() { u.act("pick-folder") })
		}},
		{"reinstall", "Reinstall", "Put the Christmas screens back in if something looks wrong.", func(r Rect) {
			u.button("set-reinstall", Rect{r.X + r.W - u.p(130), r.CY() - u.p(18), u.p(112), u.p(36)}, "Reinstall", stGhost, !busy && s.anyOnPC() && s.Version != "", func() { u.act("install") })
		}},
		{"log", "Activity log", "What the app did, for troubleshooting.", func(r Rect) {
			u.button("set-log", Rect{r.X + r.W - u.p(130), r.CY() - u.p(18), u.p(112), u.p(36)}, "Open log", stGhost, true, func() { u.act("show-log") })
		}},
		{"remove", "Remove Christmas screens", "Echo VR goes back to EchoVRCE's own lobby screens.", func(r Rect) {
			u.button("set-remove", Rect{r.X + r.W - u.p(130), r.CY() - u.p(18), u.p(112), u.p(36)}, "Remove", stDanger, anyOn && !busy, func() { u.dialog = "remove" })
		}},
	}
	for i, row := range rows {
		r := u.R(x, y+float64(i)*68, w, 60)
		c.FillShape(Shape{Rect: r, R: u.p(10)}, cPanel.Alpha(0.95))
		c.Text(u.f("inter-semibold", 15), r.X+u.p(20), r.Y+u.p(25), row.title, cText, 0)
		fd := u.f("inter", 13)
		c.Text(fd, r.X+u.p(20), r.Y+u.p(44), fd.Ellipsize(row.desc, r.W-u.p(180), row.id == "folder"), cMuted, 0)
		row.ctrl(r)
	}
	foot := "App " + appVersion + "."
	if s.Version != "" {
		foot = "Screens version " + s.Version + ", app " + appVersion + "."
	}
	foot += " Updates come from " + sourceName(s.Source) + "."
	c.Text(u.f("inter", 12), u.p(x), u.p(y+5*68+18), foot, cDim, 0)
}

// sourceName: a short, readable name for where updates come from.
func sourceName(src string) string {
	src = strings.Replace(src, "raw.githubusercontent.com/", "github.com/", 1)
	if i := strings.Index(src, "github.com/"); i >= 0 {
		parts := strings.Split(src[i:], "/")
		if len(parts) >= 3 {
			return strings.Join(parts[:3], "/")
		}
	}
	if len(src) > 60 {
		return "…" + src[len(src)-58:]
	}
	return src
}

// ---------------------------------------------------------------- bottom bar

func (u *UI) drawBottomBar() {
	c := u.cv
	s := u.snap
	bar := u.R(SW, LH-BB, LW-SW, BB)
	c.FillRect(bar, cSide)
	c.FillRect(Rect{bar.X, bar.Y, bar.W, 1}, cLine)

	title, sub, dot := u.status()
	if pillowApp() {
		title, sub, dot = u.pillowStatus()
	}
	x := u.p(SW + 28)
	c.FillCircle(x+u.p(4), u.p(LH-BB+33), u.p(4.5), dot)
	if dot == cOrange || dot == cGreen {
		c.Glow(x+u.p(4), u.p(LH-BB+33), u.p(12), dot.Alpha(0.35))
	}
	c.Text(u.f("inter-bold", 15), x+u.p(18), u.p(LH-BB+38), title, cText, 0)
	fs := u.f("inter", 13)
	c.Text(fs, x+u.p(18), u.p(LH-BB+60), fs.Ellipsize(sub, u.p(LW-SW-320), true), cMuted, 0)

	// progress along the top edge of the bar
	if j := s.Job; j != nil && j.Running {
		track := Rect{bar.X, bar.Y, bar.W, u.p(3)}
		c.FillRect(track, cWhite.Alpha(0.06))
		if j.Progress >= 0 {
			w := bar.W * clamp01(j.Progress)
			c.FillRect(Rect{bar.X, bar.Y, w, u.p(3)}, cOrange)
			c.Glow(bar.X+w, bar.Y+u.p(1.5), u.p(18), cOrange.Alpha(0.5))
		} else {
			t := math.Mod(u.now*0.8, 1.4) - 0.2
			c.FillRect(Rect{bar.X + bar.W*clamp01(t), bar.Y, bar.W * 0.22, u.p(3)}, cOrange)
		}
	}

	label, act, enabled := u.mainAction()
	if pillowApp() {
		label, act, enabled = u.pillowMainAction()
	}
	r := u.R(LW-28-200, LH-BB+18, 200, 52)
	style := stPrimary
	if label == "Installed" {
		style = stDone
	}
	u.button("main", r, label, style, enabled, func() {
		switch act {
		case "remove":
			u.dialog = "remove"
		case "":
		default:
			u.act(act)
		}
	})
}

// status line for the bottom bar
func (u *UI) status() (title, sub string, dot Color) {
	s := u.snap
	inst := s.Installs
	dot = cDim
	if j := s.Job; j != nil {
		if j.Running {
			dot = cOrange
			switch j.Kind {
			case "install":
				title = "Putting in the Christmas screens"
				if s.anyOnPC() {
					title = "Updating the Christmas screens"
				}
			case "remove":
				title = "Removing the Christmas screens"
			case "pick":
				title = "Choose the Echo VR folder"
			case "tools":
				title = "Getting the USB tools"
			case "quest":
				title = "Putting the screens on your Quest"
			case "quest-remove":
				title = "Removing from your Quest"
			case "report":
				title = "Making the Quest report"
			}
			sub = "Working..."
			if j.Progress >= 0 && j.Label != "" {
				sub = fmt.Sprintf("Downloading %s, %d%%", j.Label, int(j.Progress*100))
			} else if len(j.Lines) > 0 {
				sub = j.Lines[len(j.Lines)-1]
			}
			return
		}
		if j.Error != "" && s.JobAgo < 30 {
			return "That didn't work", j.Error, cRed
		}
		if j.Result != "" && s.JobAgo < 30 && j.Kind != "pick" {
			t := map[string]string{"install": "Christmas screens are on", "remove": "Removed", "quest": "Christmas screens are on your Quest",
				"quest-remove": "Removed from your Quest", "report": "Quest report saved", "tools": "USB tools are ready"}[j.Kind]
			if t == "" {
				t = "Done"
			}
			return t, j.Result, cGreen
		}
	}
	switch {
	case !s.Ready:
		return "Getting ready", "Looking for Echo VR and the latest screens.", cDim
	case s.Version == "" && strings.Contains(s.LatestErr, errNotPublished.Error()):
		return "Nothing is published yet", "There are no screens at " + sourceName(s.Source) + " yet. Publish them, then try again.", cRed
	case s.Version == "" && s.LatestErr != "":
		return "Couldn't reach the download page", "Check your internet connection, then try again. (" + s.LatestErr + ")", cRed
	case len(inst) == 0:
		return "Echo VR wasn't found", "Choose the ready-at-dawn-echo-arena folder Echo VR is installed in.", cDim
	}
	where := "Echo VR in " + inst[0].Root
	switch {
	case !s.anyOnPC():
		if s.EchoRunning {
			return "Echo VR is running", "Close it, then install.", cOrange
		}
		return "Ready to install", where, cDim
	case s.updateReady():
		if s.EchoRunning {
			return "New screens are ready", "Close Echo VR to update.", cOrange
		}
		for _, i := range inst {
			if i.Version == "earlier" {
				return "Christmas screens are on", "Click Update so this app keeps them up to date (version " + s.Version + ").", cOrange
			}
		}
		return "New screens are ready", "Version " + s.Version + " is out.", cOrange
	default:
		return "Christmas screens are on", "Version " + s.Version + ", up to date. Start Echo VR and go to the lobby.", cGreen
	}
}

func (u *UI) mainAction() (label, act string, enabled bool) {
	s := u.snap
	switch {
	case s.Busy:
		if j := s.Job; j != nil && j.Kind == "remove" {
			return "Removing", "", false
		} else if j != nil && j.Progress >= 0 && (j.Kind == "install" || j.Kind == "quest") {
			return fmt.Sprintf("%d%%", int(j.Progress*100)), "", false
		}
		return "Working", "", false
	case !s.Ready:
		return "Install", "", false
	case s.Version == "" && s.LatestErr != "":
		return "Try again", "check", true
	case len(s.Installs) == 0:
		return "Choose folder", "pick-folder", true
	case s.EchoRunning:
		return "Install", "", false
	case !s.anyOnPC():
		return "Install", "install", true
	case s.updateReady():
		return "Update", "install", true
	default:
		return "Installed", "", false
	}
}

// ---------------------------------------------------------------- overlays

func (u *UI) drawDialog() {
	c := u.cv
	c.FillRect(Rect{0, 0, float64(u.W), float64(u.H)}, Color{3, 6, 12, 165})
	u.hits = u.hits[:0] // only the dialog is clickable
	u.drawWindowButtons()
	u.add(Rect{0, 0, float64(u.W), float64(u.H)}, "dialog-bg", nil)
	r := u.R((LW-460)/2, (LH-220)/2, 460, 220)
	sh := Shape{Rect: r, Cut: u.p(16)}
	c.Shadow(sh, u.p(30), u.p(10), Color{0, 0, 0, 160})
	c.FillShape(sh, cPanel2)
	c.StrokeShape(sh, u.p(1), cWhite.Alpha(0.08))
	c.Text(u.f("inter-bold", 20), r.X+u.p(28), r.Y+u.p(50), "Remove the Christmas screens?", cText, 0)
	c.Paragraph(u.f("inter", 14), r.X+u.p(28), r.Y+u.p(82), r.W-u.p(56),
		"Echo VR goes back to EchoVRCE's own lobby screens, and auto-update turns off. You can install again any time.", cMuted, u.p(21))
	by := r.Y + r.H - u.p(64)
	u.button("dlg-keep", Rect{r.X + r.W - u.p(28+120+12+120), by, u.p(120), u.p(40)}, "Keep them", stGhost, true, func() { u.dialog = "" })
	u.button("dlg-remove", Rect{r.X + r.W - u.p(28+120), by, u.p(120), u.p(40)}, "Remove", stDanger, true, func() {
		u.dialog = ""
		u.act("remove")
	})
}

func (u *UI) drawLightbox() {
	c := u.cv
	s := u.snap
	n := len(s.Screens)
	if n == 0 {
		u.lightbox = -1
		return
	}
	i := u.lightbox % n
	c.FillRect(Rect{0, 0, float64(u.W), float64(u.H)}, Color{3, 6, 12, 225})
	u.hits = u.hits[:0]
	u.drawWindowButtons()
	u.add(Rect{0, 0, float64(u.W), float64(u.H)}, "lb-bg", func() { u.lightbox = -1 })
	box := u.R(110, 70, LW-220, LH-170)
	sc := s.Screens[i]
	if m := u.image(sc.Slot, int(box.W), int(box.H), true); sc.Preview && m != nil {
		x, y := int(box.CX())-m.W/2, int(box.CY())-m.H/2
		sh := Shape{Rect: Rect{float64(x), float64(y), float64(m.W), float64(m.H)}, R: u.p(10)}
		c.Shadow(sh, u.p(30), u.p(8), Color{0, 0, 0, 180})
		c.DrawImageIn(m, sh, 1)
		u.add(sh.Rect, "lb-img", nil)
	}
	c.TextCenter(u.f("inter-semibold", 16), u.p(LW/2), u.p(LH-62), sc.Label, cText, 0)
	c.TextCenter(u.f("inter", 13), u.p(LW/2), u.p(LH-40), fmt.Sprintf("%d of %d", i+1, n), cMuted, 0)
	for k, dir := range []float64{-1, 1} {
		cx := u.p(LW/2 + dir*(LW/2-56))
		cy := u.p(70 + (LH-170)/2)
		id := []string{"lb-prev", "lb-next"}[k]
		bg := cWhite.Alpha(0.08)
		if u.hover == id {
			bg = cWhite.Alpha(0.16)
		}
		c.FillCircle(cx, cy, u.p(22), bg)
		s1 := u.p(1)
		c.Polyline([][2]float64{{cx - dir*3*s1, cy - 7*s1}, {cx + dir*4*s1, cy}, {cx - dir*3*s1, cy + 7*s1}}, u.p(2), cText)
		d := int(dir)
		u.add(Rect{cx - u.p(22), cy - u.p(22), u.p(44), u.p(44)}, id, func() { u.lightbox = ((u.lightbox+d)%n + n) % n })
	}
}

func (u *UI) drawToast() {
	u.mu.Lock()
	t, at := u.toast, u.toastT
	u.mu.Unlock()
	if t == "" || u.now-at > 6 {
		return
	}
	c := u.cv
	f := u.f("inter-semibold", 13)
	w := math.Min(f.Width(t)+u.p(40), u.p(560))
	r := Rect{u.p(LW-28) - w, u.p(LH - BB - 60), w, u.p(40)}
	a := clamp01(math.Min((u.now-at)/0.2, (6-(u.now-at))/0.4))
	c.Shadow(Shape{Rect: r, R: u.p(8)}, u.p(16), u.p(4), Color{0, 0, 0, uint8(140 * a)})
	c.FillShape(Shape{Rect: r, R: u.p(8)}, cPanel2.Alpha(a))
	c.FillRect(Rect{r.X, r.Y + u.p(8), u.p(3), r.H - u.p(16)}, cRed.Alpha(a))
	c.Text(f, r.X+u.p(20), r.CY()+u.p(4.5), f.Ellipsize(t, w-u.p(40), false), cText.Alpha(a), 0)
}
