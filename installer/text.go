package main

// Text: glyph atlases made by tools/make_fonts.py (Anton + Inter, pre-rendered for each screen scale).

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/binary"
	"io"
	"math"
	"strings"
	"sync"
)

//go:embed assets/fonts.bin
var fontsBin []byte

type glyph struct {
	w, h, bx, by int
	adv          float64
	bits         []byte
}

type Face struct {
	Ascent, Descent float64
	glyphs          map[rune]*glyph
	kern            map[[2]rune]float64
}

type faceKey struct {
	name  string
	px    int
	scale int // percent
}

var (
	fontsOnce sync.Once
	faces     map[faceKey]*Face
	scalesAv  []int
)

func loadFonts() {
	faces = map[faceKey]*Face{}
	zr, err := zlib.NewReader(bytes.NewReader(fontsBin))
	if err != nil {
		panic(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil || string(raw[:5]) != "ECLF1" {
		panic("fonts.bin unreadable")
	}
	r := bytes.NewReader(raw[5:])
	var n uint32
	_ = binary.Read(r, binary.LittleEndian, &n)
	seen := map[int]bool{}
	for i := 0; i < int(n); i++ {
		var size uint32
		_ = binary.Read(r, binary.LittleEndian, &size)
		blob := make([]byte, size)
		_, _ = io.ReadFull(r, blob)
		br := bytes.NewReader(blob)
		nl, _ := br.ReadByte()
		name := make([]byte, nl)
		_, _ = io.ReadFull(br, name)
		var hdr struct {
			Px, Scale       uint16
			Ascent, Descent int16
			NGlyphs         uint16
		}
		_ = binary.Read(br, binary.LittleEndian, &hdr)
		f := &Face{Ascent: float64(hdr.Ascent), Descent: float64(hdr.Descent), glyphs: map[rune]*glyph{}, kern: map[[2]rune]float64{}}
		for g := 0; g < int(hdr.NGlyphs); g++ {
			var gh struct {
				Code   uint32
				W, H   uint16
				Bx, By int16
				Adv    float32
			}
			_ = binary.Read(br, binary.LittleEndian, &gh)
			bits := make([]byte, int(gh.W)*int(gh.H))
			_, _ = io.ReadFull(br, bits)
			f.glyphs[rune(gh.Code)] = &glyph{int(gh.W), int(gh.H), int(gh.Bx), int(gh.By), float64(gh.Adv), bits}
		}
		var nk uint32
		_ = binary.Read(br, binary.LittleEndian, &nk)
		for k := 0; k < int(nk); k++ {
			var kp struct {
				A, B uint32
				K    float32
			}
			_ = binary.Read(br, binary.LittleEndian, &kp)
			f.kern[[2]rune{rune(kp.A), rune(kp.B)}] = float64(kp.K)
		}
		faces[faceKey{string(name), int(hdr.Px), int(hdr.Scale)}] = f
		if !seen[int(hdr.Scale)] {
			seen[int(hdr.Scale)] = true
			scalesAv = append(scalesAv, int(hdr.Scale))
		}
	}
}

// nearestScale picks the pre-rendered scale closest to the screen's.
func nearestScale(s float64) float64 {
	fontsOnce.Do(loadFonts)
	best := 100
	for _, v := range scalesAv {
		if math.Abs(float64(v)/100-s) < math.Abs(float64(best)/100-s) {
			best = v
		}
	}
	return float64(best) / 100
}

// floorScale picks the biggest pre-rendered scale that is not bigger than s (at least 1).
func floorScale(s float64) float64 {
	fontsOnce.Do(loadFonts)
	best := 100
	for _, v := range scalesAv {
		if float64(v)/100 <= s+0.001 && v > best {
			best = v
		}
	}
	return float64(best) / 100
}

// font returns the face for a logical size at the current scale.
func font(name string, px int, scale float64) *Face {
	fontsOnce.Do(loadFonts)
	if f := faces[faceKey{name, px, int(math.Round(scale * 100))}]; f != nil {
		return f
	}
	// never crash over a missing size: use the closest one there is
	sc := int(math.Round(scale * 100))
	var best *Face
	bestD := 1 << 30
	for k, f := range faces {
		if k.name != name && !strings.HasPrefix(name, k.name) {
			continue
		}
		d := abs(k.px*k.scale-px*sc)*2 + abs(k.scale-sc)
		if k.name != name {
			d += 100000
		}
		if d < bestD {
			best, bestD = f, d
		}
	}
	if best == nil {
		for _, f := range faces {
			return f
		}
	}
	return best
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (f *Face) g(r rune) *glyph {
	if g := f.glyphs[r]; g != nil {
		return g
	}
	switch r {
	case '\u2019', '\u2018':
		return f.glyphs['\'']
	case '\u201c', '\u201d':
		return f.glyphs['"']
	}
	return f.glyphs['?']
}

// Width of a single line of text.
func (f *Face) Width(s string) float64 {
	w := 0.0
	var prev rune
	for _, r := range s {
		if g := f.g(r); g != nil {
			w += g.adv + f.kern[[2]rune{prev, r}]
		}
		prev = r
	}
	return w
}

func (f *Face) LineHeight() float64 { return math.Round((f.Ascent + f.Descent) * 1.22) }

// Text draws one line with its baseline at y; tracking adds letter spacing (pixels). Returns the width.
func (c *Canvas) Text(f *Face, x, y float64, s string, col Color, tracking float64) float64 {
	pen := x
	var prev rune
	by := int(math.Round(y))
	for _, r := range s {
		g := f.g(r)
		if g == nil {
			continue
		}
		pen += f.kern[[2]rune{prev, r}]
		prev = r
		if g.w > 0 {
			gx, gy := int(math.Round(pen))+g.bx, by+g.by
			x0, y0 := max(gx, c.clip.Min.X), max(gy, c.clip.Min.Y)
			x1, y1 := min(gx+g.w, c.clip.Max.X), min(gy+g.h, c.clip.Max.Y)
			for py := y0; py < y1; py++ {
				row := py * c.W * 4
				src := (py - gy) * g.w
				for px := x0; px < x1; px++ {
					a := int(g.bits[src+px-gx])
					if a > 0 {
						c.blend(row+px*4, col, a*int(col.A)/255)
					}
				}
			}
		}
		pen += g.adv + tracking
	}
	return pen - x
}

// TextCenter draws text centered on cx.
func (c *Canvas) TextCenter(f *Face, cx, y float64, s string, col Color, tracking float64) {
	w := f.Width(s) + tracking*float64(len([]rune(s))-1)
	c.Text(f, cx-w/2, y, s, col, tracking)
}

// Ellipsize shortens s to fit maxW, keeping the start and end ("C:\Program…\arena").
func (f *Face) Ellipsize(s string, maxW float64, middle bool) string {
	if f.Width(s) <= maxW {
		return s
	}
	r := []rune(s)
	if middle {
		for keep := len(r) - 1; keep > 4; keep-- {
			head := keep * 2 / 5
			t := string(r[:head]) + "…" + string(r[len(r)-(keep-head):])
			if f.Width(t) <= maxW {
				return t
			}
		}
	}
	for n := len(r) - 1; n > 0; n-- {
		t := strings.TrimRight(string(r[:n]), " ,.") + "…"
		if f.Width(t) <= maxW {
			return t
		}
	}
	return "…"
}

// Wrap breaks text into lines no wider than maxW.
func (f *Face) Wrap(s string, maxW float64) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		line := ""
		for _, w := range words {
			try := w
			if line != "" {
				try = line + " " + w
			}
			if f.Width(try) <= maxW || line == "" {
				line = try
				continue
			}
			lines = append(lines, line)
			line = w
		}
		lines = append(lines, line)
	}
	return lines
}

// Paragraph draws wrapped text starting with the first baseline at y; returns the y after the last line.
func (c *Canvas) Paragraph(f *Face, x, y, maxW float64, s string, col Color, lineH float64) float64 {
	for _, l := range f.Wrap(s, maxW) {
		c.Text(f, x, y, l, col, 0)
		y += lineH
	}
	return y
}
