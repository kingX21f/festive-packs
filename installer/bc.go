package main

// BC (DXT) texture encoding for the PC body pillow: the picture as BC3, and the plain textures
// (black, flat normal, plain mask) as single-colour blocks in whatever format the game's file uses.

import (
	"errors"
	"math"
	"runtime"
	"sync"
)

// bcBlockBytes is the size of one 4x4 block, or 0 for a format this app doesn't write.
func bcBlockBytes(format string) int {
	switch format {
	case "BC1", "BC1_SRGB", "BC4":
		return 8
	case "BC3", "BC3_SRGB", "BC5", "BC7", "BC7_SRGB":
		return 16
	}
	return 0
}

func bcLevelSize(format string, w, h int) int {
	return max(1, (w+3)/4) * max(1, (h+3)/4) * bcBlockBytes(format)
}

// ---------------------------------------------------------------- single colour blocks

func to565(r, g, b uint8) uint16 {
	return uint16(int(r)*31+127)/255<<11 | uint16(int(g)*63+127)/255<<5 | uint16(int(b)*31+127)/255
}

// bcSolidBlock is one block of a single RGBA colour in the given format.
func bcSolidBlock(format string, c [4]uint8) ([]byte, error) {
	switch format {
	case "BC1", "BC1_SRGB":
		v := to565(c[0], c[1], c[2])
		return []byte{byte(v), byte(v >> 8), byte(v), byte(v >> 8), 0, 0, 0, 0}, nil // both ends the colour, every texel index 0
	case "BC3", "BC3_SRGB":
		col, _ := bcSolidBlock("BC1", c)
		return append([]byte{c[3], c[3], 0, 0, 0, 0, 0, 0}, col...), nil
	case "BC4":
		return []byte{c[0], c[0], 0, 0, 0, 0, 0, 0}, nil
	case "BC5":
		return []byte{c[0], c[0], 0, 0, 0, 0, 0, 0, c[1], c[1], 0, 0, 0, 0, 0, 0}, nil
	case "BC7", "BC7_SRGB":
		// mode 5: 7-bit colour ends, 8-bit alpha ends, every index 0 -> the first ends
		var bw bitWriter
		bw.put(1<<5, 6)              // mode 5
		bw.put(0, 2)                 // no channel rotation
		q7 := func(v uint8) uint64 { // nearest 7-bit end (it expands as e<<1 | e>>6)
			best, be := uint64(0), 1<<30
			for e := 0; e < 128; e++ {
				x := e<<1 | e>>6
				if d := iabs(x - int(v)); d < be {
					best, be = uint64(e), d
				}
			}
			return best
		}
		for ch := 0; ch < 3; ch++ {
			e := q7(c[ch])
			bw.put(e, 7)
			bw.put(e, 7)
		}
		bw.put(uint64(c[3]), 8)
		bw.put(uint64(c[3]), 8)
		// the rest (31 + 31 index bits) stays zero
		return bw.bytes(), nil
	}
	return nil, errors.New("texture format " + format + " isn't supported")
}

type bitWriter struct {
	b   [16]byte
	pos int
}

func (w *bitWriter) put(v uint64, n int) {
	for i := 0; i < n; i++ {
		if v>>i&1 != 0 {
			w.b[w.pos>>3] |= 1 << (w.pos & 7)
		}
		w.pos++
	}
}
func (w *bitWriter) bytes() []byte { return append([]byte(nil), w.b[:]...) }

// bcSolidChain is levels first..first+n-1 of a w x h texture, all one colour.
func bcSolidChain(format string, c [4]uint8, w, h, first, n int) ([]byte, error) {
	blk, err := bcSolidBlock(format, c)
	if err != nil {
		return nil, err
	}
	var out []byte
	for l := first; l < first+n; l++ {
		lw, lh := max(1, w>>l), max(1, h>>l)
		for k := bcLevelSize(format, lw, lh) / len(blk); k > 0; k-- {
			out = append(out, blk...)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- BC1 colour (pictures)

func from565(v uint16) [3]float64 {
	r, g, b := int(v>>11&31), int(v>>5&63), int(v&31)
	return [3]float64{float64(r<<3 | r>>2), float64(g<<2 | g>>4), float64(b<<3 | b>>2)}
}

// bc1Colour encodes 16 RGB texels as a 4-colour BC1 block (the colour half of BC3 too).
func bc1Colour(px *[16][3]float64, out []byte) {
	var mean [3]float64
	for _, p := range px {
		for c := 0; c < 3; c++ {
			mean[c] += p[c] / 16
		}
	}
	// main direction of the colours (power iteration on the covariance)
	var cov [3][3]float64
	for _, p := range px {
		d := [3]float64{p[0] - mean[0], p[1] - mean[1], p[2] - mean[2]}
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				cov[i][j] += d[i] * d[j]
			}
		}
	}
	axis := [3]float64{1, 1, 1}
	for it := 0; it < 8; it++ {
		var n [3]float64
		for i := 0; i < 3; i++ {
			n[i] = cov[i][0]*axis[0] + cov[i][1]*axis[1] + cov[i][2]*axis[2]
		}
		l := math.Sqrt(n[0]*n[0] + n[1]*n[1] + n[2]*n[2])
		if l < 1e-9 {
			break
		}
		axis = [3]float64{n[0] / l, n[1] / l, n[2] / l}
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range px {
		t := (p[0]-mean[0])*axis[0] + (p[1]-mean[1])*axis[1] + (p[2]-mean[2])*axis[2]
		lo, hi = math.Min(lo, t), math.Max(hi, t)
	}
	inset := (hi - lo) / 32
	lo, hi = lo+inset, hi-inset
	end := func(t float64) uint16 {
		q := func(v float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Round(v)))) }
		return to565(q(mean[0]+axis[0]*t), q(mean[1]+axis[1]*t), q(mean[2]+axis[2]*t))
	}
	c0, c1 := end(hi), end(lo)
	best := -1.0
	var bestBlk [8]byte
	for pass := 0; pass < 2; pass++ {
		if c0 < c1 {
			c0, c1 = c1, c0
		}
		blk, idx, errSum := bc1Pick(px, c0, c1)
		if best < 0 || errSum < best {
			best, bestBlk = errSum, blk
		}
		if c0 == c1 {
			break
		}
		// refine both ends by least squares on the chosen indices
		w := [4]float64{0, 1, 1.0 / 3, 2.0 / 3}
		var a2, b2, ab float64
		var ax, bx [3]float64
		for i, p := range px {
			al := 1 - w[idx[i]]
			be := w[idx[i]]
			a2 += al * al
			b2 += be * be
			ab += al * be
			for c := 0; c < 3; c++ {
				ax[c] += al * p[c]
				bx[c] += be * p[c]
			}
		}
		det := a2*b2 - ab*ab
		if math.Abs(det) < 1e-9 {
			break
		}
		var e0, e1 [3]uint8
		for c := 0; c < 3; c++ {
			v0 := (ax[c]*b2 - bx[c]*ab) / det
			v1 := (bx[c]*a2 - ax[c]*ab) / det
			e0[c] = uint8(math.Max(0, math.Min(255, math.Round(v0))))
			e1[c] = uint8(math.Max(0, math.Min(255, math.Round(v1))))
		}
		c0, c1 = to565(e0[0], e0[1], e0[2]), to565(e1[0], e1[1], e1[2])
	}
	copy(out, bestBlk[:])
}

// bc1Pick chooses each texel's nearest of the four colours between c0 and c1 (c0 >= c1).
func bc1Pick(px *[16][3]float64, c0, c1 uint16) (blk [8]byte, idx [16]int, errSum float64) {
	a, b := from565(c0), from565(c1)
	var pal [4][3]float64
	for c := 0; c < 3; c++ {
		pal[0][c], pal[1][c] = a[c], b[c]
		if c0 > c1 {
			pal[2][c], pal[3][c] = (2*a[c]+b[c])/3, (a[c]+2*b[c])/3
		} else { // only when both ends are the same colour
			pal[2][c], pal[3][c] = a[c], a[c]
		}
	}
	var bits uint32
	for i, p := range px {
		bi, bd := 0, math.Inf(1)
		for k := 0; k < 4; k++ {
			d := 0.0
			for c := 0; c < 3; c++ {
				x := p[c] - pal[k][c]
				d += x * x
			}
			if d < bd {
				bi, bd = k, d
			}
		}
		idx[i] = bi
		errSum += bd
		bits |= uint32(bi) << (2 * i)
	}
	blk = [8]byte{byte(c0), byte(c0 >> 8), byte(c1), byte(c1 >> 8), byte(bits), byte(bits >> 8), byte(bits >> 16), byte(bits >> 24)}
	return
}

// bc3Level encodes a picture (opaque: alpha is written as 255) as BC3, using every CPU core.
func bc3Level(p rgbaPic) []byte {
	bx, by := max(1, (p.w+3)/4), max(1, (p.h+3)/4)
	out := make([]byte, bx*by*16)
	rows := make(chan int, by)
	for j := 0; j < by; j++ {
		rows <- j
	}
	close(rows)
	var wg sync.WaitGroup
	for k := 0; k < runtime.NumCPU(); k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var px [16][3]float64
			for j := range rows {
				for i := 0; i < bx; i++ {
					for t := 0; t < 16; t++ {
						x, y := min(i*4+t%4, p.w-1), min(j*4+t/4, p.h-1)
						o := (y*p.w + x) * 4
						px[t] = [3]float64{float64(p.px[o]), float64(p.px[o+1]), float64(p.px[o+2])}
					}
					blk := out[(j*bx+i)*16:]
					copy(blk, []byte{255, 255, 0, 0, 0, 0, 0, 0})
					bc1Colour(&px, blk[8:16])
				}
			}
		}()
	}
	wg.Wait()
	return out
}

// bc3Chain is levels first..first+n-1 of a picture (from its full mip chain, largest first).
func bc3Chain(levels []rgbaPic, first, n int) []byte {
	var out []byte
	for l := first; l < first+n; l++ {
		out = append(out, bc3Level(levels[l])...)
	}
	return out
}
