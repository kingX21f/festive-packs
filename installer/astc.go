package main

// ASTC (LDR, 2D) textures for the Quest lobby screens, written from the Khronos ASTC spec.
// The same rules as tools/evrtheme/astc.py:
//   - astcDecodeBlock reads any LDR block (partitions, dual plane, all LDR endpoint modes, void extent)
//   - astcEncodeBlock writes one of a few simple layouts (1 partition, RGB endpoints), the best-fitting one
//   - astcChain makes a whole texture: mip levels straight from the full picture (Lanczos, linear light),
//     each encoded at the chosen block size

import (
	"errors"
	"image"
	"math"
	"math/bits"
	"runtime"
	"sync"
)

type astcQuant struct{ levels, trits, quints, bits int }

var astcQ = [21]astcQuant{
	{2, 0, 0, 1}, {3, 1, 0, 0}, {4, 0, 0, 2}, {5, 0, 1, 0}, {6, 1, 0, 1}, {8, 0, 0, 3},
	{10, 0, 1, 1}, {12, 1, 0, 2}, {16, 0, 0, 4}, {20, 0, 1, 2}, {24, 1, 0, 3}, {32, 0, 0, 5},
	{40, 0, 1, 3}, {48, 1, 0, 4}, {64, 0, 0, 6}, {80, 0, 1, 4}, {96, 1, 0, 5}, {128, 0, 0, 7},
	{160, 0, 1, 5}, {192, 1, 0, 6}, {256, 0, 0, 8},
}

func iseBits(count, q int) int {
	t := astcQ[q]
	switch {
	case t.trits == 1:
		return count*t.bits + (8*count+4)/5
	case t.quints == 1:
		return count*t.bits + (7*count+2)/3
	}
	return count * t.bits
}

// ---------------------------------------------------------------- 128-bit helpers

type u128 struct{ lo, hi uint64 }

func u128From(b []byte) u128 {
	var v u128
	for i := 7; i >= 0; i-- {
		v.lo = v.lo<<8 | uint64(b[i])
		v.hi = v.hi<<8 | uint64(b[8+i])
	}
	return v
}

func (v u128) bytes(out []byte) {
	for i := 0; i < 8; i++ {
		out[i] = byte(v.lo >> (8 * i))
		out[8+i] = byte(v.hi >> (8 * i))
	}
}

func (v u128) shr(n int) u128 {
	switch {
	case n == 0:
		return v
	case n >= 128:
		return u128{}
	case n >= 64:
		return u128{v.hi >> (n - 64), 0}
	}
	return u128{v.lo>>n | v.hi<<(64-n), v.hi >> n}
}

func (v u128) mask(n int) u128 {
	switch {
	case n >= 128:
		return v
	case n >= 64:
		return u128{v.lo, v.hi & (1<<(n-64) - 1)}
	case n <= 0:
		return u128{}
	}
	return u128{v.lo & (1<<n - 1), 0}
}

// get returns n (<= 32) bits starting at pos.
func (v u128) get(pos, n int) int {
	if n == 0 {
		return 0
	}
	return int(v.shr(pos).lo & (1<<n - 1))
}

func (v *u128) set(pos, n int, val uint64) {
	for i := 0; i < n; i++ {
		if val>>i&1 == 0 {
			continue
		}
		p := pos + i
		if p < 64 {
			v.lo |= 1 << p
		} else {
			v.hi |= 1 << (p - 64)
		}
	}
}

func (v u128) reverse() u128 { return u128{bits.Reverse64(v.hi), bits.Reverse64(v.lo)} }

// ---------------------------------------------------------------- tables

var (
	tritTable  [256][5]int
	quintTable [128][3]int
	tritEnc    [243]int
	quintEnc   [125]int
	colorUnq   [21][]int
	weightUnq  [12][]int
)

func init() {
	b := func(v, hi, lo int) int { return v >> lo & (1<<(hi-lo+1) - 1) }
	for T := 0; T < 256; T++ {
		var C, t0, t1, t2, t3, t4 int
		if b(T, 4, 2) == 7 {
			C = b(T, 7, 5)<<2 | b(T, 1, 0)
			t4, t3 = 2, 2
		} else {
			C = b(T, 4, 0)
			if b(T, 6, 5) == 3 {
				t4, t3 = 2, b(T, 7, 7)
			} else {
				t4, t3 = b(T, 7, 7), b(T, 6, 5)
			}
		}
		switch {
		case b(C, 1, 0) == 3:
			t2, t1 = 2, b(C, 4, 4)
			t0 = b(C, 3, 3)<<1 | (b(C, 2, 2) & (1 - b(C, 3, 3)))
		case b(C, 3, 2) == 3:
			t2, t1, t0 = 2, 2, b(C, 1, 0)
		default:
			t2, t1 = b(C, 4, 4), b(C, 3, 2)
			t0 = b(C, 1, 1)<<1 | (b(C, 0, 0) & (1 - b(C, 1, 1)))
		}
		tritTable[T] = [5]int{t0, t1, t2, t3, t4}
	}
	for Q := 0; Q < 128; Q++ {
		var q0, q1, q2 int
		if b(Q, 2, 1) == 3 && b(Q, 6, 5) == 0 {
			q2 = b(Q, 0, 0)<<2 | (b(Q, 4, 4)&(1-b(Q, 0, 0)))<<1 | (b(Q, 3, 3) & (1 - b(Q, 0, 0)))
			q1, q0 = 4, 4
		} else {
			var C int
			if b(Q, 2, 1) == 3 {
				q2 = 4
				C = b(Q, 4, 3)<<3 | (3-b(Q, 6, 5))<<1 | b(Q, 0, 0)
			} else {
				q2 = b(Q, 6, 5)
				C = b(Q, 4, 0)
			}
			if b(C, 2, 0) == 5 {
				q1, q0 = 4, b(C, 4, 3)
			} else {
				q1, q0 = b(C, 4, 3), b(C, 2, 0)
			}
		}
		quintTable[Q] = [3]int{q0, q1, q2}
	}
	for i := range tritEnc {
		tritEnc[i] = -1
	}
	for i := range quintEnc {
		quintEnc[i] = -1
	}
	for T := 0; T < 256; T++ {
		d := tritTable[T]
		k := d[0] + 3*d[1] + 9*d[2] + 27*d[3] + 81*d[4]
		if tritEnc[k] < 0 {
			tritEnc[k] = T
		}
	}
	for Q := 0; Q < 128; Q++ {
		d := quintTable[Q]
		k := d[0] + 5*d[1] + 25*d[2]
		if quintEnc[k] < 0 {
			quintEnc[k] = Q
		}
	}
	for q := 0; q < 21; q++ {
		if q == 1 || q == 3 { // colors never use the 3- and 5-level ranges
			continue
		}
		for v := 0; v < astcQ[q].levels; v++ {
			colorUnq[q] = append(colorUnq[q], unqColor(v, q))
		}
	}
	for q := 0; q < 12; q++ {
		for v := 0; v < astcQ[q].levels; v++ {
			weightUnq[q] = append(weightUnq[q], unqWeight(v, q))
		}
	}
}

func rep(bit, width int) int {
	if bit != 0 {
		return 1<<width - 1
	}
	return 0
}

func replicate(v, n, width int) int {
	out, have := 0, 0
	for have < width {
		out = out<<n | v
		have += n
	}
	return out >> (have - width)
}

func unqColor(v, q int) int {
	t := astcQ[q]
	n := t.bits
	if t.trits == 0 && t.quints == 0 {
		return replicate(v, n, 8)
	}
	D, m := v>>n, v&(1<<n-1)
	a := m & 1
	bb, c, d, e, f := m>>1&1, m>>2&1, m>>3&1, m>>4&1, m>>5&1
	A := rep(a, 9)
	var B, C int
	if t.trits == 1 {
		switch n {
		case 1:
			B, C = 0, 204
		case 2:
			B, C = bb<<8|bb<<4|bb<<2|bb<<1, 93
		case 3:
			B, C = c<<8|bb<<7|c<<3|bb<<2|c<<1|bb, 44
		case 4:
			B, C = d<<8|c<<7|bb<<6|d<<2|c<<1|bb, 22
		case 5:
			B, C = e<<8|d<<7|c<<6|bb<<5|e<<1|d, 11
		case 6:
			B, C = f<<8|e<<7|d<<6|c<<5|bb<<4|f, 5
		}
	} else {
		switch n {
		case 1:
			B, C = 0, 113
		case 2:
			B, C = bb<<8|bb<<3|bb<<2, 54
		case 3:
			B, C = c<<8|bb<<7|c<<2|bb<<1|c, 26
		case 4:
			B, C = d<<8|c<<7|bb<<6|d<<1|c, 13
		case 5:
			B, C = e<<8|d<<7|c<<6|bb<<5|e, 6
		}
	}
	T := (D*C + B) ^ A
	return A&0x80 | T>>2
}

func unqWeight(v, q int) int {
	t := astcQ[q]
	n := t.bits
	var r int
	switch {
	case t.trits == 0 && t.quints == 0:
		r = replicate(v, n, 6)
	case n == 0:
		if t.levels == 3 {
			return []int{0, 32, 64}[v]
		}
		return []int{0, 16, 32, 48, 64}[v]
	default:
		D, m := v>>n, v&(1<<n-1)
		a, bb, c := m&1, m>>1&1, m>>2&1
		A := rep(a, 7)
		var B, C int
		if t.trits == 1 {
			switch n {
			case 1:
				B, C = 0, 50
			case 2:
				B, C = bb<<6|bb<<2|bb, 23
			case 3:
				B, C = c<<6|bb<<5|c<<1|bb, 11
			}
		} else {
			switch n {
			case 1:
				B, C = 0, 28
			case 2:
				B, C = bb<<6|bb<<1|bb, 13
			}
		}
		T := (D*C + B) ^ A
		r = A&0x20 | T>>2
	}
	if r > 32 {
		r++
	}
	return r
}

// ---------------------------------------------------------------- ISE

func iseDecode(src u128, start, count, q int, out []int) {
	t := astcQ[q]
	n := t.bits
	r := src.shr(start).mask(iseBits(count, q)) // a short last group reads zeros past the end
	pos := 0
	take := func(w int) int { v := r.get(pos, w); pos += w; return v }
	switch {
	case t.trits == 1:
		for g := 0; g < count; g += 5 {
			var m [5]int
			T := 0
			for i, tb := range [5]int{2, 2, 1, 2, 1} {
				m[i] = take(n)
				T |= take(tb) << [5]int{0, 2, 4, 5, 7}[i]
			}
			for i := 0; i < 5 && g+i < count; i++ {
				out[g+i] = tritTable[T][i]<<n | m[i]
			}
		}
	case t.quints == 1:
		for g := 0; g < count; g += 3 {
			var m [3]int
			Q := 0
			for i, qb := range [3]int{3, 2, 2} {
				m[i] = take(n)
				Q |= take(qb) << [3]int{0, 3, 5}[i]
			}
			for i := 0; i < 3 && g+i < count; i++ {
				out[g+i] = quintTable[Q][i]<<n | m[i]
			}
		}
	default:
		for i := 0; i < count; i++ {
			out[i] = take(n)
		}
	}
}

// iseEncode packs values; returns the stream (LSB first) and its bit length.
func iseEncode(vals []int, q int) (u128, int) {
	t := astcQ[q]
	n := t.bits
	var out u128
	pos := 0
	put := func(v, w int) { out.set(pos, w, uint64(v)&(1<<w-1)); pos += w }
	count := len(vals)
	get := func(i int) int {
		if i < count {
			return vals[i]
		}
		return 0
	}
	switch {
	case t.trits == 1:
		for g := 0; g < count; g += 5 {
			k := 0
			for i, mul := range [5]int{1, 3, 9, 27, 81} {
				k += (get(g+i) >> n) * mul
			}
			T := tritEnc[k]
			for i, tb := range [5]int{2, 2, 1, 2, 1} {
				put(get(g+i), n)
				put(T>>[5]int{0, 2, 4, 5, 7}[i], tb)
			}
		}
	case t.quints == 1:
		for g := 0; g < count; g += 3 {
			k := 0
			for i, mul := range [3]int{1, 5, 25} {
				k += (get(g+i) >> n) * mul
			}
			Q := quintEnc[k]
			for i, qb := range [3]int{3, 2, 2} {
				put(get(g+i), n)
				put(Q>>[3]int{0, 3, 5}[i], qb)
			}
		}
	default:
		for _, v := range vals {
			put(v, n)
		}
	}
	total := iseBits(count, q)
	return out.mask(total), total
}

// ---------------------------------------------------------------- block mode

type blockMode struct {
	gw, gh int
	dual   bool
	q      int
}

func decodeBlockMode(bm int) (blockMode, bool) {
	r := bm >> 4 & 1
	H := bm >> 9 & 1
	D := bm >> 10 & 1
	A := bm >> 5 & 3
	var x, y int
	if bm&3 != 0 {
		r |= (bm & 3) << 1
		B := bm >> 7 & 3
		switch bm >> 2 & 3 {
		case 0:
			x, y = B+4, A+2
		case 1:
			x, y = B+8, A+2
		case 2:
			x, y = A+2, B+8
		case 3:
			B &= 1
			if bm&0x100 != 0 {
				x, y = B+2, A+2
			} else {
				x, y = A+2, B+6
			}
		}
	} else {
		r |= (bm >> 2 & 3) << 1
		if bm>>2&3 == 0 {
			return blockMode{}, false
		}
		B := bm >> 9 & 3
		switch bm >> 7 & 3 {
		case 0:
			x, y = 12, A+2
		case 1:
			x, y = A+2, 12
		case 2:
			x, y = A+6, B+6
			D, H = 0, 0
		case 3:
			switch bm >> 5 & 3 {
			case 0:
				x, y = 6, 10
			case 1:
				x, y = 10, 6
			default:
				return blockMode{}, false
			}
		}
	}
	return blockMode{x, y, D == 1, (r - 2) + 6*H}, true
}

// ---------------------------------------------------------------- partitions

func hash52(p uint32) uint32 {
	p ^= p >> 15
	p *= 0xEEDE0891
	p ^= p >> 5
	p += p << 16
	p ^= p >> 7
	p ^= p >> 3
	p ^= p << 6
	p ^= p >> 17
	return p
}

func selectPartition(seed, x, y, z, count int, small bool) int {
	if small {
		x, y, z = x<<1, y<<1, z<<1
	}
	seed += (count - 1) * 1024
	rnum := hash52(uint32(seed))
	var s [12]int
	for i, sh := range [11]uint{0, 4, 8, 12, 16, 20, 24, 28, 18, 22, 26} {
		s[i] = int(rnum >> sh & 0xF)
	}
	s[11] = int((rnum>>30 | rnum<<2) & 0xF)
	for i := range s {
		s[i] *= s[i]
	}
	var sh1, sh2 int
	if seed&1 != 0 {
		sh1 = 5
		if seed&2 != 0 {
			sh1 = 4
		}
		sh2 = 5
		if count == 3 {
			sh2 = 6
		}
	} else {
		sh1 = 5
		if count == 3 {
			sh1 = 6
		}
		sh2 = 5
		if seed&2 != 0 {
			sh2 = 4
		}
	}
	sh3 := sh2
	if seed&0x10 != 0 {
		sh3 = sh1
	}
	for i := 0; i < 8; i++ {
		if i%2 == 0 {
			s[i] >>= sh1
		} else {
			s[i] >>= sh2
		}
	}
	for i := 8; i < 12; i++ {
		s[i] >>= sh3
	}
	r := int(rnum)
	a := (s[0]*x + s[1]*y + s[10]*z + r>>14) & 0x3F
	b := (s[2]*x + s[3]*y + s[11]*z + r>>10) & 0x3F
	c := (s[4]*x + s[5]*y + s[8]*z + r>>6) & 0x3F
	d := (s[6]*x + s[7]*y + s[9]*z + r>>2) & 0x3F
	if count < 4 {
		d = 0
	}
	if count < 3 {
		c = 0
	}
	switch {
	case a >= b && a >= c && a >= d:
		return 0
	case b >= c && b >= d:
		return 1
	case c >= d:
		return 2
	}
	return 3
}

// ---------------------------------------------------------------- endpoints

func clamp255(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func blueContract(r, g, b, a int) [4]int { return [4]int{(r + b) >> 1, (g + b) >> 1, b, a} }

func bitTransferSigned(a, b int) (int, int) {
	b = b>>1 | a&0x80
	a = a >> 1 & 0x3F
	if a&0x20 != 0 {
		a -= 0x40
	}
	return a, b
}

func decodeEndpoints(cem int, v []int) (e0, e1 [4]int, ok bool) {
	switch cem {
	case 0:
		return [4]int{v[0], v[0], v[0], 255}, [4]int{v[1], v[1], v[1], 255}, true
	case 1:
		l0 := v[0]>>2 | v[1]&0xC0
		l1 := min(255, l0+v[1]&0x3F)
		return [4]int{l0, l0, l0, 255}, [4]int{l1, l1, l1, 255}, true
	case 4:
		return [4]int{v[0], v[0], v[0], v[2]}, [4]int{v[1], v[1], v[1], v[3]}, true
	case 5:
		o0, b0 := bitTransferSigned(v[1], v[0])
		o1, b1 := bitTransferSigned(v[3], v[2])
		l, a := clamp255(b0+o0), clamp255(b1+o1)
		return [4]int{b0, b0, b0, b1}, [4]int{l, l, l, a}, true
	case 6:
		return [4]int{v[0] * v[3] >> 8, v[1] * v[3] >> 8, v[2] * v[3] >> 8, 255}, [4]int{v[0], v[1], v[2], 255}, true
	case 8, 12:
		a0, a1 := 255, 255
		if cem == 12 {
			a0, a1 = v[6], v[7]
		}
		if v[1]+v[3]+v[5] >= v[0]+v[2]+v[4] {
			return [4]int{v[0], v[2], v[4], a0}, [4]int{v[1], v[3], v[5], a1}, true
		}
		return blueContract(v[1], v[3], v[5], a1), blueContract(v[0], v[2], v[4], a0), true
	case 9, 13:
		var o, b [4]int
		n := 3
		if cem == 13 {
			n = 4
		}
		for i := 0; i < n; i++ {
			o[i], b[i] = bitTransferSigned(v[2*i+1], v[2*i])
		}
		if cem == 9 {
			o[3], b[3] = 0, 255
		}
		if o[0]+o[1]+o[2] >= 0 {
			for i := 0; i < 4; i++ {
				e0[i], e1[i] = b[i], clamp255(b[i]+o[i])
			}
			return e0, e1, true
		}
		x := blueContract(b[0]+o[0], b[1]+o[1], b[2]+o[2], b[3]+o[3])
		y := blueContract(b[0], b[1], b[2], b[3])
		for i := 0; i < 4; i++ {
			e0[i], e1[i] = clamp255(x[i]), clamp255(y[i])
		}
		return e0, e1, true
	case 10:
		return [4]int{v[0] * v[3] >> 8, v[1] * v[3] >> 8, v[2] * v[3] >> 8, v[4]}, [4]int{v[0], v[1], v[2], v[5]}, true
	}
	return e0, e1, false // HDR
}

// ---------------------------------------------------------------- decode

func infillWeights(grid []int, gw, gh, bw, bh int, out []int) {
	ds := (1024 + bw/2) / (bw - 1)
	dt := (1024 + bh/2) / (bh - 1)
	at := func(i int) int {
		if i < len(grid) {
			return grid[i]
		}
		return 0
	}
	for t := 0; t < bh; t++ {
		for s := 0; s < bw; s++ {
			gs := (ds*s*(gw-1) + 32) >> 6
			gt := (dt*t*(gh-1) + 32) >> 6
			js, fs, jt, ft := gs>>4, gs&0xF, gt>>4, gt&0xF
			v0 := js + jt*gw
			w11 := (fs*ft + 8) >> 4
			w10 := ft - w11
			w01 := fs - w11
			w00 := 16 - fs - ft + w11
			out[t*bw+s] = (at(v0)*w00 + at(v0+1)*w01 + at(v0+gw)*w10 + at(v0+gw+1)*w11 + 8) >> 4
		}
	}
}

// astcDecodeBlock decodes one block into out (bw*bh RGBA). ok is false for blocks this decoder
// doesn't handle (HDR, reserved): callers keep such blocks as they are.
func astcDecodeBlock(blk []byte, bw, bh int, out [][4]uint8) bool {
	v := u128From(blk)
	n := bw * bh
	if v.lo&0x1FF == 0x1FC { // void extent
		if v.get(9, 1) == 1 {
			return false
		}
		c := [4]uint8{uint8(v.get(64, 16) >> 8), uint8(v.get(80, 16) >> 8), uint8(v.get(96, 16) >> 8), uint8(v.get(112, 16) >> 8)}
		for i := 0; i < n; i++ {
			out[i] = c
		}
		return true
	}
	mode, ok := decodeBlockMode(int(v.lo & 0x7FF))
	if !ok || mode.gw > bw || mode.gh > bh {
		return false
	}
	planes := 1
	if mode.dual {
		planes = 2
	}
	nw := mode.gw * mode.gh * planes
	wbits := iseBits(nw, mode.q)
	if nw > 64 || wbits < 24 || wbits > 96 {
		return false
	}
	parts := v.get(11, 2) + 1
	if mode.dual && parts == 4 {
		return false
	}
	below := 128 - wbits
	var cems [4]int
	seed, cstart := 0, 17
	if parts == 1 {
		cems[0] = v.get(13, 4)
	} else {
		seed = v.get(13, 10)
		enc := v.get(23, 6)
		if enc&3 != 0 {
			hi := 3*parts - 4
			below -= hi
			enc |= v.get(below, hi) << 6
			base := enc&3 - 1
			for i := 0; i < parts; i++ {
				cems[i] = ((enc>>(2+i))&1 + base) << 2
				cems[i] |= enc >> (2 + parts + 2*i) & 3
			}
		} else {
			for i := 0; i < parts; i++ {
				cems[i] = enc >> 2 & 0xF
			}
		}
		cstart = 29
	}
	ccs := -1
	if mode.dual {
		below -= 2
		ccs = v.get(below, 2)
	}
	ncol := 0
	for i := 0; i < parts; i++ {
		ncol += (cems[i]>>2 + 1) * 2
	}
	if ncol > 18 {
		return false
	}
	cq := -1
	for q := 20; q >= 4; q-- {
		if iseBits(ncol, q) <= below-cstart {
			cq = q
			break
		}
	}
	if cq < 0 {
		return false
	}
	var cv [18]int
	iseDecode(v, cstart, ncol, cq, cv[:])
	for i := 0; i < ncol; i++ {
		cv[i] = colorUnq[cq][cv[i]]
	}
	var eps [4][2][4]int
	k := 0
	for i := 0; i < parts; i++ {
		cnt := (cems[i]>>2 + 1) * 2
		e0, e1, ok := decodeEndpoints(cems[i], cv[k:k+cnt])
		if !ok {
			return false
		}
		eps[i] = [2][4]int{e0, e1}
		k += cnt
	}
	var wv [64]int
	iseDecode(v.reverse(), 0, nw, mode.q, wv[:])
	for i := 0; i < nw; i++ {
		wv[i] = weightUnq[mode.q][wv[i]]
	}
	var p0, p1 [144]int
	if mode.dual {
		var g0, g1 [32]int
		for i := 0; i < nw/2; i++ {
			g0[i], g1[i] = wv[2*i], wv[2*i+1]
		}
		infillWeights(g0[:nw/2], mode.gw, mode.gh, bw, bh, p0[:])
		infillWeights(g1[:nw/2], mode.gw, mode.gh, bw, bh, p1[:])
	} else {
		infillWeights(wv[:nw], mode.gw, mode.gh, bw, bh, p0[:])
	}
	small := n < 31
	for t := 0; t < bh; t++ {
		for s := 0; s < bw; s++ {
			i := t*bw + s
			part := 0
			if parts > 1 {
				part = selectPartition(seed, s, t, 0, parts, small)
			}
			for ch := 0; ch < 4; ch++ {
				w := p0[i]
				if ch == ccs {
					w = p1[i]
				}
				c0, c1 := eps[part][0][ch]*257, eps[part][1][ch]*257
				out[i][ch] = uint8(((c0*(64-w) + c1*w + 32) >> 6) >> 8)
			}
		}
	}
	return true
}

// ---------------------------------------------------------------- encode

type astcConfig struct {
	gw, gh, q, mode, wbits, cq int
	mi                         [][]int     // texel x grid integer infill weights (sum 16)
	sp                         [][][2]int  // the same, sparse: (grid index, weight) per texel
	identity                   bool        // grid = block: texel weights are the grid
	pinv                       [][]float64 // grid x texel least-squares fit
	cnear                      [256]int
	wnear                      [65]int
}

var astcConfigs = map[[2]int][][3]int{
	{8, 8}: {{8, 8, 0}, {6, 6, 2}, {5, 5, 5}, {8, 5, 2}, {6, 5, 4}, {4, 4, 8}},
	{6, 6}: {{6, 6, 2}, {5, 5, 5}, {6, 5, 4}, {4, 4, 8}, {6, 6, 3}, {4, 4, 11}},
	{4, 4}: {{4, 4, 5}, {4, 4, 7}, {4, 4, 8}, {4, 4, 9}, {4, 4, 11}},
}

var (
	astcCfgMu    sync.Mutex
	astcCfgCache = map[[2]int][]*astcConfig{}
)

func configsFor(bw, bh int) ([]*astcConfig, error) {
	astcCfgMu.Lock()
	defer astcCfgMu.Unlock()
	key := [2]int{bw, bh}
	if c, ok := astcCfgCache[key]; ok {
		return c, nil
	}
	specs, ok := astcConfigs[key]
	if !ok {
		return nil, errors.New("no ASTC encoder settings for this block size")
	}
	var out []*astcConfig
	for _, sp := range specs {
		c := &astcConfig{gw: sp[0], gh: sp[1], q: sp[2], mode: -1}
		for bm := 0; bm < 2048; bm++ {
			if bm&0x1FF == 0x1FC {
				continue
			}
			if m, ok := decodeBlockMode(bm); ok && m == (blockMode{c.gw, c.gh, false, c.q}) {
				c.mode = bm
				break
			}
		}
		c.wbits = iseBits(c.gw*c.gh, c.q)
		c.cq = -1
		for q := 20; q >= 4; q-- {
			if iseBits(6, q) <= 128-17-c.wbits {
				c.cq = q
				break
			}
		}
		if c.mode < 0 || c.cq < 0 {
			return nil, errors.New("bad ASTC encoder settings")
		}
		T, G := bw*bh, c.gw*c.gh
		c.mi = make([][]int, T)
		ds := (1024 + bw/2) / (bw - 1)
		dt := (1024 + bh/2) / (bh - 1)
		for t := 0; t < bh; t++ {
			for s := 0; s < bw; s++ {
				row := make([]int, G)
				gs := (ds*s*(c.gw-1) + 32) >> 6
				gt := (dt*t*(c.gh-1) + 32) >> 6
				js, fs, jt, ft := gs>>4, gs&0xF, gt>>4, gt&0xF
				v0 := js + jt*c.gw
				w11 := (fs*ft + 8) >> 4
				for _, iw := range [4][2]int{{v0, 16 - fs - ft + w11}, {v0 + 1, fs - w11}, {v0 + c.gw, ft - w11}, {v0 + c.gw + 1, w11}} {
					if iw[1] != 0 {
						row[iw[0]] += iw[1]
					}
				}
				c.mi[t*bw+s] = row
			}
		}
		pinv, err := pseudoInverse(c.mi, G)
		if err != nil {
			return nil, err
		}
		c.pinv = pinv
		c.identity = c.gw == bw && c.gh == bh
		c.sp = make([][][2]int, T)
		for t, row := range c.mi {
			for g, m := range row {
				if m != 0 {
					c.sp[t] = append(c.sp[t], [2]int{g, m})
				}
				if c.identity && m != 0 && (g != t || m != 16) {
					c.identity = false
				}
			}
		}
		cu := colorUnq[c.cq]
		for x := 0; x < 256; x++ {
			best := 0
			for i, u := range cu {
				if iabs(u-x) < iabs(cu[best]-x) {
					best = i
				}
			}
			c.cnear[x] = best
		}
		wu := weightUnq[c.q]
		for x := 0; x <= 64; x++ {
			best := 0
			for i, u := range wu {
				if iabs(u-x) < iabs(wu[best]-x) {
					best = i
				}
			}
			c.wnear[x] = best
		}
		out = append(out, c)
	}
	astcCfgCache[key] = out
	return out, nil
}

func iabs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// pseudoInverse returns (MᵀM)⁻¹Mᵀ for M = mi/16 (texels x grid, full column rank).
func pseudoInverse(mi [][]int, G int) ([][]float64, error) {
	T := len(mi)
	a := make([][]float64, G)
	for i := range a {
		a[i] = make([]float64, 2*G)
		for j := 0; j < G; j++ {
			s := 0.0
			for t := 0; t < T; t++ {
				s += float64(mi[t][i]*mi[t][j]) / 256
			}
			a[i][j] = s
		}
		a[i][G+i] = 1
	}
	for col := 0; col < G; col++ {
		piv := col
		for r := col + 1; r < G; r++ {
			if math.Abs(a[r][col]) > math.Abs(a[piv][col]) {
				piv = r
			}
		}
		if math.Abs(a[piv][col]) < 1e-12 {
			return nil, errors.New("weight grid fit is singular")
		}
		a[col], a[piv] = a[piv], a[col]
		f := a[col][col]
		for j := range a[col] {
			a[col][j] /= f
		}
		for r := 0; r < G; r++ {
			if r != col && a[r][col] != 0 {
				f := a[r][col]
				for j := range a[r] {
					a[r][j] -= f * a[col][j]
				}
			}
		}
	}
	out := make([][]float64, G)
	for i := 0; i < G; i++ {
		out[i] = make([]float64, T)
		for t := 0; t < T; t++ {
			s := 0.0
			for j := 0; j < G; j++ {
				s += a[i][G+j] * float64(mi[t][j]) / 16
			}
			out[i][t] = s
		}
	}
	return out, nil
}

type astcTry struct {
	cise [6]int
	gi   [64]int
	dec  [144][3]int
	sse  float64
}

func (c *astcConfig) quantizeEndpoints(e0, e1 [3]float64) (cise [6]int, d0, d1 [3]int) {
	var q0, q1 [3]int
	for ch := 0; ch < 3; ch++ {
		q0[ch] = c.cnear[clamp255(int(math.Round(e0[ch])))]
		q1[ch] = c.cnear[clamp255(int(math.Round(e1[ch])))]
	}
	cu := colorUnq[c.cq]
	s0 := cu[q0[0]] + cu[q0[1]] + cu[q0[2]]
	s1 := cu[q1[0]] + cu[q1[1]] + cu[q1[2]]
	if s1 < s0 { // the decoder would blue-contract: swap the ends instead
		q0, q1 = q1, q0
	}
	for ch := 0; ch < 3; ch++ {
		d0[ch], d1[ch] = cu[q0[ch]], cu[q1[ch]]
	}
	return [6]int{q0[0], q1[0], q0[1], q1[1], q0[2], q1[2]}, d0, d1
}

func (c *astcConfig) try(px [][3]float64, e0, e1 [3]float64) (astcTry, [144]int) {
	var r astcTry
	var tw [144]int
	cise, d0, d1 := c.quantizeEndpoints(e0, e1)
	r.cise = cise
	T := len(px)
	var axis [3]float64
	ll := 0.0
	for ch := 0; ch < 3; ch++ {
		axis[ch] = float64(d1[ch] - d0[ch])
		ll += axis[ch] * axis[ch]
	}
	var ideal [144]float64
	if ll > 1e-9 {
		for t := 0; t < T; t++ {
			p := 0.0
			for ch := 0; ch < 3; ch++ {
				p += (px[t][ch] - float64(d0[ch])) * axis[ch]
			}
			ideal[t] = math.Min(1, math.Max(0, p/ll)) * 64
		}
	}
	G := c.gw * c.gh
	var gwv [64]int
	for g := 0; g < G; g++ {
		s := ideal[g]
		if !c.identity {
			s = 0
			row := c.pinv[g]
			for t := 0; t < T; t++ {
				s += row[t] * ideal[t]
			}
		}
		x := clamp(int(math.Round(math.Min(64, math.Max(0, s)))), 0, 64)
		r.gi[g] = c.wnear[x]
		gwv[g] = weightUnq[c.q][r.gi[g]]
	}
	for t := 0; t < T; t++ {
		s := 0
		for _, gm := range c.sp[t] {
			s += gm[1] * gwv[gm[0]]
		}
		tw[t] = (s + 8) >> 4
		w := tw[t]
		for ch := 0; ch < 3; ch++ {
			c0, c1 := d0[ch]*257, d1[ch]*257
			v := ((c0*(64-w) + c1*w + 32) >> 6) >> 8
			r.dec[t][ch] = v
			dd := float64(v) - px[t][ch]
			r.sse += dd * dd
		}
	}
	return r, tw
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// encode returns the best result of this layout for the block (PCA ends, then two refinements).
func (c *astcConfig) encode(px [][3]float64) astcTry {
	T := len(px)
	var mean [3]float64
	for _, p := range px {
		for ch := 0; ch < 3; ch++ {
			mean[ch] += p[ch] / float64(T)
		}
	}
	var cov [3][3]float64
	for _, p := range px {
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				cov[i][j] += (p[i] - mean[i]) * (p[j] - mean[j])
			}
		}
	}
	v := [3]float64{1 / math.Sqrt(3), 1 / math.Sqrt(3), 1 / math.Sqrt(3)}
	for it := 0; it < 8; it++ {
		var nv [3]float64
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				nv[i] += cov[i][j] * v[j]
			}
		}
		l := math.Sqrt(nv[0]*nv[0] + nv[1]*nv[1] + nv[2]*nv[2])
		if l < 1e-9 {
			break
		}
		for i := range nv {
			nv[i] /= l
		}
		v = nv
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range px {
		d := (p[0]-mean[0])*v[0] + (p[1]-mean[1])*v[1] + (p[2]-mean[2])*v[2]
		lo, hi = math.Min(lo, d), math.Max(hi, d)
	}
	var e0, e1 [3]float64
	for ch := 0; ch < 3; ch++ {
		e0[ch], e1[ch] = mean[ch]+lo*v[ch], mean[ch]+hi*v[ch]
	}
	best, tw := c.try(px, e0, e1)
	for it := 0; it < 2; it++ {
		// least-squares ends for the weights we got
		var sbb, sab, saa float64
		var rb, ra [3]float64
		for t := 0; t < T; t++ {
			a := float64(tw[t]) / 64
			b := 1 - a
			sbb += b * b
			sab += a * b
			saa += a * a
			for ch := 0; ch < 3; ch++ {
				rb[ch] += b * px[t][ch]
				ra[ch] += a * px[t][ch]
			}
		}
		det := sbb*saa - sab*sab
		if math.Abs(det) < 1e-6 {
			break
		}
		for ch := 0; ch < 3; ch++ {
			e0[ch] = (saa*rb[ch] - sab*ra[ch]) / det
			e1[ch] = (sbb*ra[ch] - sab*rb[ch]) / det
		}
		r, tw2 := c.try(px, e0, e1)
		tw = tw2
		if r.sse < best.sse {
			best = r
		}
	}
	return best
}

func (c *astcConfig) pack(r astcTry, out []byte) {
	var v u128
	v.set(0, 11, uint64(c.mode))
	v.set(13, 4, 8) // CEM 8: LDR RGB direct; 1 partition (bits 11..12 = 0)
	cs, cn := iseEncode(r.cise[:], c.cq)
	v.lo |= cs.lo << 17
	v.hi |= cs.lo>>(64-17) | cs.hi<<17
	_ = cn
	ws, wn := iseEncode(r.gi[:c.gw*c.gh], c.q)
	rev := ws.reverse() // weights go in bit-reversed from the top
	_ = wn
	v.lo |= rev.lo
	v.hi |= rev.hi
	v.bytes(out)
}

// astcEncodeBlock encodes bw*bh RGB pixels (alpha is opaque) into out[16] and returns what the
// game will see.
func astcEncodeBlock(px [][3]float64, bw, bh int, out []byte, dec [][3]uint8) error {
	cfgs, err := configsFor(bw, bh)
	if err != nil {
		return err
	}
	flat := true
	for _, p := range px[1:] {
		if p != px[0] {
			flat = false
			break
		}
	}
	if flat && px[0][0] == math.Round(px[0][0]) && px[0][1] == math.Round(px[0][1]) && px[0][2] == math.Round(px[0][2]) {
		var v u128
		v.lo = 0x1FC | 3<<10 | (1<<52-1)<<12 // void extent, LDR, no extent
		c := [3]int{int(px[0][0]), int(px[0][1]), int(px[0][2])}
		v.lo |= 0
		v.hi = uint64(c[0]*257) | uint64(c[1]*257)<<16 | uint64(c[2]*257)<<32 | 0xFFFF<<48
		// red lives in bits 64..79 (hi), green 80..95, blue 96..111, alpha 112..127
		v.bytes(out)
		for i := range dec {
			dec[i] = [3]uint8{uint8(c[0]), uint8(c[1]), uint8(c[2])}
		}
		return nil
	}
	var best astcTry
	var bestCfg *astcConfig
	for _, c := range cfgs {
		r := c.encode(px)
		if bestCfg == nil || r.sse < best.sse {
			best, bestCfg = r, c
		}
	}
	bestCfg.pack(best, out)
	for i := range dec {
		dec[i] = [3]uint8{uint8(best.dec[i][0]), uint8(best.dec[i][1]), uint8(best.dec[i][2])}
	}
	return nil
}

// ---------------------------------------------------------------- textures

func astcLevelSize(w, h, bw, bh int) int { return ((w + bw - 1) / bw) * ((h + bh - 1) / bh) * 16 }

func astcChainSize(w, h, bw, bh, mips int) int {
	t := 0
	for i := 0; i < mips; i++ {
		t += astcLevelSize(w, h, bw, bh)
		w, h = max(1, w/2), max(1, h/2)
	}
	return t
}

// rgbaPic is an 8-bit RGBA picture.
type rgbaPic struct {
	w, h int
	px   []uint8
}

// astcDecodeLevel decodes one mip level (blocks it can't read come out magenta).
func astcDecodeLevel(data []byte, w, h, bw, bh int) rgbaPic {
	bx, by := (w+bw-1)/bw, (h+bh-1)/bh
	out := rgbaPic{w, h, make([]uint8, w*h*4)}
	px := make([][4]uint8, bw*bh)
	for j := 0; j < by; j++ {
		for i := 0; i < bx; i++ {
			if !astcDecodeBlock(data[(j*bx+i)*16:(j*bx+i)*16+16], bw, bh, px) {
				for k := range px {
					px[k] = [4]uint8{255, 0, 255, 255}
				}
			}
			for t := 0; t < bh; t++ {
				for s := 0; s < bw; s++ {
					x, y := i*bw+s, j*bh+t
					if x < w && y < h {
						copy(out.px[(y*w+x)*4:], px[t*bw+s][:])
					}
				}
			}
		}
	}
	return out
}

// ---- mip levels: each one straight from the full picture, Lanczos filter, in linear light

var srgbToLin [256]float32

func init() {
	for i := range srgbToLin {
		x := float64(i) / 255
		if x <= 0.04045 {
			srgbToLin[i] = float32(x / 12.92)
		} else {
			srgbToLin[i] = float32(math.Pow((x+0.055)/1.055, 2.4))
		}
	}
}

func linToSRGB(v float32) uint8 {
	x := math.Min(1, math.Max(0, float64(v)))
	if x <= 0.0031308 {
		x *= 12.92
	} else {
		x = 1.055*math.Pow(x, 1/2.4) - 0.055
	}
	return uint8(math.Min(255, x*255+0.5))
}

func lanczos3(x float64) float64 {
	if x == 0 {
		return 1
	}
	if x <= -3 || x >= 3 {
		return 0
	}
	px := math.Pi * x
	return 3 * math.Sin(px) * math.Sin(px/3) / (px * px)
}

// resize1D makes the filter taps for shrinking n samples to m (Lanczos3, widened when shrinking).
func resize1D(n, m int) (starts []int, taps [][]float32) {
	scale := float64(n) / float64(m)
	support := 3 * math.Max(1, scale)
	for i := 0; i < m; i++ {
		c := (float64(i)+0.5)*scale - 0.5
		lo := int(math.Floor(c - support + 1))
		hi := int(math.Ceil(c + support))
		var ws []float32
		sum := 0.0
		for j := lo; j < hi; j++ {
			w := lanczos3((float64(j) - c) / math.Max(1, scale))
			ws = append(ws, float32(w))
			sum += w
		}
		for k := range ws {
			ws[k] /= float32(sum)
		}
		starts = append(starts, lo)
		taps = append(taps, ws)
	}
	return
}

func resizeLinear(lin []float32, w, h, nw, nh int) []float32 {
	xs, xt := resize1D(w, nw)
	ys, yt := resize1D(h, nh)
	tmp := make([]float32, nw*h*3)
	for y := 0; y < h; y++ {
		row := lin[y*w*3:]
		for x := 0; x < nw; x++ {
			var r, g, b float32
			for k, t := range xt[x] {
				sx := min(max(xs[x]+k, 0), w-1)
				r += t * row[sx*3]
				g += t * row[sx*3+1]
				b += t * row[sx*3+2]
			}
			o := (y*nw + x) * 3
			tmp[o], tmp[o+1], tmp[o+2] = r, g, b
		}
	}
	out := make([]float32, nw*nh*3)
	for y := 0; y < nh; y++ {
		for x := 0; x < nw; x++ {
			var r, g, b float32
			for k, t := range yt[y] {
				sy := min(max(ys[y]+k, 0), h-1)
				o := (sy*nw + x) * 3
				r += t * tmp[o]
				g += t * tmp[o+1]
				b += t * tmp[o+2]
			}
			o := (y*nw + x) * 3
			out[o], out[o+1], out[o+2] = r, g, b
		}
	}
	return out
}

// mipLevels returns levels 0..mips-1 of a picture.
func mipLevels(p rgbaPic, mips int) []rgbaPic {
	levels := []rgbaPic{p}
	if mips <= 1 {
		return levels
	}
	lin := make([]float32, p.w*p.h*3)
	for i := 0; i < p.w*p.h; i++ {
		for c := 0; c < 3; c++ {
			lin[i*3+c] = srgbToLin[p.px[i*4+c]]
		}
	}
	w, h := p.w, p.h
	for l := 1; l < mips; l++ {
		w, h = max(1, w/2), max(1, h/2)
		r := resizeLinear(lin, p.w, p.h, w, h)
		q := rgbaPic{w, h, make([]uint8, w*h*4)}
		for i := 0; i < w*h; i++ {
			for c := 0; c < 3; c++ {
				q.px[i*4+c] = linToSRGB(r[i*3+c])
			}
			q.px[i*4+3] = 255
		}
		levels = append(levels, q)
	}
	return levels
}

// astcChain encodes a picture with all its mip levels (largest first) at block size bw x bh.
func astcChain(p rgbaPic, mips, bw, bh int) ([]byte, error) {
	out := make([]byte, astcChainSize(p.w, p.h, bw, bh, mips))
	off := 0
	for _, lv := range mipLevels(p, mips) {
		n := astcLevelSize(lv.w, lv.h, bw, bh)
		if err := encodeLevelInto(out[off:off+n], lv.px, lv.w, lv.h, bw, bh); err != nil {
			return nil, err
		}
		off += n
	}
	return out, nil
}

// encodeLevelInto encodes a whole RGBA picture (alpha ignored) into dst, using every CPU core.
func encodeLevelInto(dst []byte, rgba []uint8, w, h, bw, bh int) error {
	bx, by := (w+bw-1)/bw, (h+bh-1)/bh
	rows := make(chan int, by)
	for j := 0; j < by; j++ {
		rows <- j
	}
	close(rows)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for k := 0; k < runtime.NumCPU(); k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			px := make([][3]float64, bw*bh)
			dec := make([][3]uint8, bw*bh)
			for j := range rows {
				for i := 0; i < bx; i++ {
					for t := 0; t < bh; t++ {
						for s := 0; s < bw; s++ {
							x, y := min(i*bw+s, w-1), min(j*bh+t, h-1)
							o := (y*w + x) * 4
							px[t*bw+s] = [3]float64{float64(rgba[o]), float64(rgba[o+1]), float64(rgba[o+2])}
						}
					}
					if err := astcEncodeBlock(px, bw, bh, dst[(j*bx+i)*16:(j*bx+i)*16+16], dec); err != nil {
						mu.Lock()
						firstErr = err
						mu.Unlock()
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}

// overlayOnto lays a picture with transparency (resized to fit) over p.
func overlayOnto(p rgbaPic, ov image.Image) {
	b := ov.Bounds()
	for y := 0; y < p.h; y++ {
		sy := b.Min.Y + y*b.Dy()/p.h
		for x := 0; x < p.w; x++ {
			r, g, bb, a := ov.At(b.Min.X+x*b.Dx()/p.w, sy).RGBA() // premultiplied 16-bit
			if a == 0 {
				continue
			}
			o := (y*p.w + x) * 4
			k := 1 - float64(a)/65535
			for c, v := range [3]uint32{r, g, bb} {
				p.px[o+c] = uint8(math.Min(255, math.Round(float64(v)/257+float64(p.px[o+c])*k)))
			}
		}
	}
}
