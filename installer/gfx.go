package main

// A small software renderer: the app draws every pixel itself into a BGRA buffer that the window
// shows. Shapes are anti-aliased with signed distance functions.

import (
	"image"
	"image/draw"
	"math"
)

type Color struct{ R, G, B, A uint8 }

func rgb(hex uint32) Color { return Color{uint8(hex >> 16), uint8(hex >> 8), uint8(hex), 255} }
func rgba(hex uint32, a float64) Color {
	c := rgb(hex)
	c.A = uint8(clamp01(a) * 255)
	return c
}
func (c Color) Alpha(a float64) Color { c.A = uint8(float64(c.A) * clamp01(a)); return c }

func mix(a, b Color, t float64) Color {
	t = clamp01(t)
	l := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5) }
	return Color{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), l(a.A, b.A)}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

type Rect struct{ X, Y, W, H float64 }

func (r Rect) Contains(x, y float64) bool { return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H }
func (r Rect) Inset(d float64) Rect       { return Rect{r.X + d, r.Y + d, r.W - 2*d, r.H - 2*d} }
func (r Rect) CX() float64                { return r.X + r.W/2 }
func (r Rect) CY() float64                { return r.Y + r.H/2 }

// Canvas is an opaque BGRA image.
type Canvas struct {
	W, H int
	Pix  []byte
	clip image.Rectangle
}

func NewCanvas(w, h int) *Canvas {
	c := &Canvas{W: w, H: h, Pix: make([]byte, w*h*4)}
	c.ResetClip()
	return c
}

func (c *Canvas) ResetClip()            { c.clip = image.Rect(0, 0, c.W, c.H) }
func (c *Canvas) Clip() image.Rectangle { return c.clip }
func (c *Canvas) SetClip(r Rect) image.Rectangle {
	old := c.clip
	c.clip = c.clip.Intersect(image.Rect(int(math.Floor(r.X)), int(math.Floor(r.Y)), int(math.Ceil(r.X+r.W)), int(math.Ceil(r.Y+r.H))))
	return old
}
func (c *Canvas) RestoreClip(r image.Rectangle) { c.clip = r }

func (c *Canvas) bounds(r Rect, pad float64) (x0, y0, x1, y1 int) {
	b := image.Rect(int(math.Floor(r.X-pad)), int(math.Floor(r.Y-pad)), int(math.Ceil(r.X+r.W+pad)), int(math.Ceil(r.Y+r.H+pad))).Intersect(c.clip)
	return b.Min.X, b.Min.Y, b.Max.X, b.Max.Y
}

// blend one pixel; a is 0..255
func (c *Canvas) blend(i int, col Color, a int) {
	if a <= 0 {
		return
	}
	p := c.Pix[i : i+3 : i+3]
	if a >= 255 {
		p[0], p[1], p[2] = col.B, col.G, col.R
		return
	}
	p[0] = uint8(int(p[0]) + (int(col.B)-int(p[0]))*a/255)
	p[1] = uint8(int(p[1]) + (int(col.G)-int(p[1]))*a/255)
	p[2] = uint8(int(p[2]) + (int(col.R)-int(p[2]))*a/255)
}

func (c *Canvas) Clear(col Color) {
	for i := 0; i < len(c.Pix); i += 4 {
		c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = col.B, col.G, col.R, 255
	}
}

// FillRect fills an axis-aligned rectangle with anti-aliased edges.
func (c *Canvas) FillRect(r Rect, col Color) {
	if col.A == 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	x0, y0, x1, y1 := c.bounds(r, 0)
	a := int(col.A)
	cb, cg, cr := int(col.B), int(col.G), int(col.R)
	for y := y0; y < y1; y++ {
		cy := coverage1(float64(y), r.Y, r.Y+r.H)
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			cov := cy * coverage1(float64(x), r.X, r.X+r.W)
			if cov < 1 {
				c.blend(row+x*4, col, int(cov*float64(a)+0.5))
				continue
			}
			i := row + x*4
			if a >= 255 {
				c.Pix[i], c.Pix[i+1], c.Pix[i+2] = col.B, col.G, col.R
				continue
			}
			p := c.Pix[i : i+3 : i+3]
			p[0] = uint8(int(p[0]) + (cb-int(p[0]))*a/255)
			p[1] = uint8(int(p[1]) + (cg-int(p[1]))*a/255)
			p[2] = uint8(int(p[2]) + (cr-int(p[2]))*a/255)
		}
	}
}

// coverage of pixel [p, p+1) by the span [a, b)
func coverage1(p, a, b float64) float64 {
	lo, hi := math.Max(p, a), math.Min(p+1, b)
	if hi <= lo {
		return 0
	}
	return hi - lo
}

// Shape is a rectangle with rounded corners (R) and/or Echo-style cut corners (Cut, top-left and bottom-right).
type Shape struct {
	Rect
	R   float64
	Cut float64
}

func (s Shape) SD(px, py float64) float64 {
	hw, hh := s.W/2, s.H/2
	cx, cy := s.X+hw, s.Y+hh
	qx, qy := math.Abs(px-cx)-(hw-s.R), math.Abs(py-cy)-(hh-s.R)
	d := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - s.R
	if s.Cut > 0 {
		const r2 = 0.70710678
		d = math.Max(d, (s.Cut-(px-s.X)-(py-s.Y))*r2)
		d = math.Max(d, (s.Cut-(s.X+s.W-px)-(s.Y+s.H-py))*r2)
	}
	return d
}

// inner box where every pixel is surely inside (fast path)
func (s Shape) inner() Rect {
	m := math.Max(s.R, s.Cut) + 1
	return Rect{s.X + m, s.Y + 1, s.W - 2*m, s.H - 2}
}

func (c *Canvas) FillShape(s Shape, col Color) { c.fillShapeFn(s, func(x, y int) Color { return col }) }

// fillShapeFn fills a shape with a per-pixel color (gradients, images).
func (c *Canvas) fillShapeFn(s Shape, colorAt func(x, y int) Color) {
	x0, y0, x1, y1 := c.bounds(s.Rect, 1)
	in := s.inner()
	in2 := Rect{s.X + 1, s.Y + math.Max(s.R, s.Cut) + 1, s.W - 2, s.H - 2*math.Max(s.R, s.Cut) - 2}
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		fy := float64(y) + 0.5
		for x := x0; x < x1; x++ {
			fx := float64(x) + 0.5
			cov := 1.0
			if !(in.Contains(fx, fy) || in2.Contains(fx, fy)) {
				cov = clamp01(0.5 - s.SD(fx, fy))
				if cov <= 0 {
					continue
				}
			}
			col := colorAt(x, y)
			c.blend(row+x*4, col, int(cov*float64(col.A)+0.5))
		}
	}
}

// StrokeShape draws an outline of width w centered inside the shape edge.
func (c *Canvas) StrokeShape(s Shape, w float64, col Color) {
	x0, y0, x1, y1 := c.bounds(s.Rect, 1)
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		fy := float64(y) + 0.5
		for x := x0; x < x1; x++ {
			fx := float64(x) + 0.5
			d := s.SD(fx, fy)
			if d < -w-1 || d > 1 {
				continue
			}
			cov := clamp01(0.5-d) * clamp01(0.5+d+w)
			c.blend(row+x*4, col, int(cov*float64(col.A)+0.5))
		}
	}
}

// Shadow paints a soft shadow around a shape.
func (c *Canvas) Shadow(s Shape, blur, dy float64, col Color) {
	s.Y += dy
	x0, y0, x1, y1 := c.bounds(s.Rect, blur)
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			d := s.SD(float64(x)+0.5, float64(y)+0.5)
			if d >= blur {
				continue
			}
			t := clamp01(1 - (d+blur*0.3)/(blur*1.3))
			c.blend(row+x*4, col, int(t*t*float64(col.A)+0.5))
		}
	}
}

func (c *Canvas) FillCircle(cx, cy, r float64, col Color) {
	x0, y0, x1, y1 := c.bounds(Rect{cx - r, cy - r, 2 * r, 2 * r}, 1)
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy) - r
			cov := clamp01(0.5 - d)
			if cov > 0 {
				c.blend(row+x*4, col, int(cov*float64(col.A)+0.5))
			}
		}
	}
}

func (c *Canvas) StrokeCircle(cx, cy, r, w float64, col Color) {
	x0, y0, x1, y1 := c.bounds(Rect{cx - r - w, cy - r - w, 2 * (r + w), 2 * (r + w)}, 1)
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			d := math.Abs(math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)-r) - w/2
			cov := clamp01(0.5 - d)
			if cov > 0 {
				c.blend(row+x*4, col, int(cov*float64(col.A)+0.5))
			}
		}
	}
}

// Glow paints a soft radial light.
func (c *Canvas) Glow(cx, cy, r float64, col Color) {
	x0, y0, x1, y1 := c.bounds(Rect{cx - r, cy - r, 2 * r, 2 * r}, 0)
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			t := 1 - math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)/r
			if t > 0 {
				c.blend(row+x*4, col, int(t*t*float64(col.A)+0.5))
			}
		}
	}
}

// Line draws a round-capped line of width w.
func (c *Canvas) Line(ax, ay, bx, by, w float64, col Color) {
	minx, maxx := math.Min(ax, bx)-w, math.Max(ax, bx)+w
	miny, maxy := math.Min(ay, by)-w, math.Max(ay, by)+w
	x0, y0, x1, y1 := c.bounds(Rect{minx, miny, maxx - minx, maxy - miny}, 1)
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			px, py := float64(x)+0.5-ax, float64(y)+0.5-ay
			t := 0.0
			if l2 > 0 {
				t = clamp01((px*dx + py*dy) / l2)
			}
			d := math.Hypot(px-t*dx, py-t*dy) - w/2
			cov := clamp01(0.5 - d)
			if cov > 0 {
				c.blend(row+x*4, col, int(cov*float64(col.A)+0.5))
			}
		}
	}
}

// Polyline draws connected segments.
func (c *Canvas) Polyline(pts [][2]float64, w float64, col Color) {
	for i := 1; i < len(pts); i++ {
		c.Line(pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1], w, col)
	}
}

// VGradient fills a rectangle with a vertical gradient between colors (with alpha).
func (c *Canvas) VGradient(r Rect, top, bottom Color) {
	x0, y0, x1, y1 := c.bounds(r, 0)
	for y := y0; y < y1; y++ {
		col := mix(top, bottom, (float64(y)+0.5-r.Y)/r.H)
		a := int(col.A)
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			c.blend(row+x*4, col, a)
		}
	}
}

// HGradient fills a rectangle with a horizontal gradient.
func (c *Canvas) HGradient(r Rect, left, right Color) {
	x0, y0, x1, y1 := c.bounds(r, 0)
	cols := make([]Color, x1-x0)
	for x := x0; x < x1; x++ {
		cols[x-x0] = mix(left, right, (float64(x)+0.5-r.X)/r.W)
	}
	for y := y0; y < y1; y++ {
		row := y * c.W * 4
		for x := x0; x < x1; x++ {
			col := cols[x-x0]
			c.blend(row+x*4, col, int(col.A))
		}
	}
}

// ---------------------------------------------------------------- images

// Img is a straight-alpha BGRA bitmap.
type Img struct {
	W, H int
	Pix  []byte
}

func FromImage(src image.Image) *Img {
	b := src.Bounds()
	rgbaImg := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgbaImg, rgbaImg.Bounds(), src, b.Min, draw.Src)
	out := &Img{W: b.Dx(), H: b.Dy(), Pix: make([]byte, len(rgbaImg.Pix))}
	for i := 0; i < len(out.Pix); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = rgbaImg.Pix[i+2], rgbaImg.Pix[i+1], rgbaImg.Pix[i], rgbaImg.Pix[i+3]
	}
	return out
}

// Resize scales with a tent filter (smooth when shrinking, bilinear when growing).
func (m *Img) Resize(w, h int) *Img {
	if w <= 0 || h <= 0 {
		return &Img{}
	}
	tmp := resample(m.Pix, m.W, m.H, w, true)
	pix := resample(tmp, w, m.H, h, false)
	return &Img{W: w, H: h, Pix: pix}
}

func resample(src []byte, sw, sh, n int, horizontal bool) []byte {
	in := sw
	if !horizontal {
		in = sh
	}
	scale := float64(n) / float64(in)
	support := 1.0
	if scale < 1 {
		support = 1 / scale
	}
	type tap struct {
		i int
		w float64
	}
	taps := make([][]tap, n)
	for o := 0; o < n; o++ {
		center := (float64(o)+0.5)/scale - 0.5
		lo, hi := int(math.Floor(center-support)), int(math.Ceil(center+support))
		var sum float64
		var ts []tap
		for i := lo; i <= hi; i++ {
			w := 1 - math.Abs(float64(i)-center)/support
			if w <= 0 {
				continue
			}
			ii := i
			if ii < 0 {
				ii = 0
			}
			if ii >= in {
				ii = in - 1
			}
			ts = append(ts, tap{ii, w})
			sum += w
		}
		for k := range ts {
			ts[k].w /= sum
		}
		taps[o] = ts
	}
	var ow, oh int
	if horizontal {
		ow, oh = n, sh
	} else {
		ow, oh = sw, n
	}
	out := make([]byte, ow*oh*4)
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var acc [4]float64
			o := x
			if !horizontal {
				o = y
			}
			for _, t := range taps[o] {
				var si int
				if horizontal {
					si = (y*sw + t.i) * 4
				} else {
					si = (t.i*sw + x) * 4
				}
				a := float64(src[si+3]) * t.w
				acc[0] += float64(src[si]) * a
				acc[1] += float64(src[si+1]) * a
				acc[2] += float64(src[si+2]) * a
				acc[3] += a
			}
			di := (y*ow + x) * 4
			if acc[3] > 0 {
				out[di] = uint8(math.Min(255, acc[0]/acc[3]+0.5))
				out[di+1] = uint8(math.Min(255, acc[1]/acc[3]+0.5))
				out[di+2] = uint8(math.Min(255, acc[2]/acc[3]+0.5))
			}
			out[di+3] = uint8(math.Min(255, acc[3]+0.5))
		}
	}
	return out
}

// Cover crops and scales the image to exactly w x h (like CSS object-fit: cover).
func (m *Img) Cover(w, h int) *Img { return m.CoverAt(w, h, 0.5) }

// CoverAt is Cover with a horizontal anchor (0 = keep the left side, 1 = keep the right side).
func (m *Img) CoverAt(w, h int, ax float64) *Img {
	if m == nil || m.W == 0 {
		return nil
	}
	sa, da := float64(m.W)/float64(m.H), float64(w)/float64(h)
	cx, cy, cw, ch := 0, 0, m.W, m.H
	if sa > da {
		cw = int(float64(m.H) * da)
		cx = int(float64(m.W-cw) * ax)
	} else {
		ch = int(float64(m.W) / da)
		cy = (m.H - ch) / 2
	}
	crop := &Img{W: cw, H: ch, Pix: make([]byte, cw*ch*4)}
	for y := 0; y < ch; y++ {
		copy(crop.Pix[y*cw*4:(y+1)*cw*4], m.Pix[((cy+y)*m.W+cx)*4:((cy+y)*m.W+cx+cw)*4])
	}
	return crop.Resize(w, h)
}

// Contain scales the image to fit inside w x h keeping its shape.
func (m *Img) Contain(w, h int) *Img {
	if m == nil || m.W == 0 {
		return nil
	}
	s := math.Min(float64(w)/float64(m.W), float64(h)/float64(m.H))
	return m.Resize(int(float64(m.W)*s+0.5), int(float64(m.H)*s+0.5))
}

// DrawImage draws img at (x, y) with an opacity, clipped by the canvas clip.
func (c *Canvas) DrawImage(m *Img, x, y int, opacity float64) {
	if m == nil {
		return
	}
	b := image.Rect(x, y, x+m.W, y+m.H).Intersect(c.clip)
	op := int(clamp01(opacity) * 255)
	for py := b.Min.Y; py < b.Max.Y; py++ {
		row := py * c.W * 4
		srow := (py - y) * m.W * 4
		if op == 255 {
			// fast path for opaque rows
			opaque := true
			for px := b.Min.X; px < b.Max.X; px++ {
				if m.Pix[srow+(px-x)*4+3] != 255 {
					opaque = false
					break
				}
			}
			if opaque {
				copy(c.Pix[row+b.Min.X*4:row+b.Max.X*4], m.Pix[srow+(b.Min.X-x)*4:srow+(b.Max.X-x)*4])
				continue
			}
		}
		for px := b.Min.X; px < b.Max.X; px++ {
			si := srow + (px-x)*4
			a := int(m.Pix[si+3]) * op / 255
			c.blend(row+px*4, Color{m.Pix[si+2], m.Pix[si+1], m.Pix[si], 255}, a)
		}
	}
}

// DrawImageIn draws an image (already sized to the shape) masked by the shape.
func (c *Canvas) DrawImageIn(m *Img, s Shape, opacity float64) {
	if m == nil {
		return
	}
	ox, oy := int(math.Round(s.X)), int(math.Round(s.Y))
	c.fillShapeFn(s, func(x, y int) Color {
		ix, iy := x-ox, y-oy
		if ix < 0 || iy < 0 || ix >= m.W || iy >= m.H {
			return Color{}
		}
		i := (iy*m.W + ix) * 4
		return Color{m.Pix[i+2], m.Pix[i+1], m.Pix[i], uint8(float64(m.Pix[i+3]) * clamp01(opacity))}
	})
}

// Copy copies another canvas (same size) wholesale.
func (c *Canvas) CopyFrom(o *Canvas) { copy(c.Pix, o.Pix) }

// Blit draws part of another canvas at (x, y).
func (c *Canvas) Blit(o *Canvas, x, y int) {
	b := image.Rect(x, y, x+o.W, y+o.H).Intersect(c.clip)
	for py := b.Min.Y; py < b.Max.Y; py++ {
		copy(c.Pix[(py*c.W+b.Min.X)*4:(py*c.W+b.Max.X)*4], o.Pix[((py-y)*o.W+b.Min.X-x)*4:((py-y)*o.W+b.Max.X-x)*4])
	}
}

func (c *Canvas) ToImage() *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, c.W, c.H))
	for i := 0; i < len(c.Pix); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = c.Pix[i+2], c.Pix[i+1], c.Pix[i], 255
	}
	return out
}
