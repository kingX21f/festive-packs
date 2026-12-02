package main

// Just enough DDS reading to turn the PC screens (BC1 / BC3) back into pictures, so the Quest can get
// the same slides as the PC.

import (
	"encoding/binary"
	"errors"
)

type ddsInfo struct {
	w, h, mips, slices int
	bc3                bool // false: BC1
	offset             int  // where pixel data starts
}

func parseDDS(b []byte) (ddsInfo, error) {
	var d ddsInfo
	if len(b) < 128 || string(b[:4]) != "DDS " {
		return d, errors.New("not a DDS file")
	}
	le := binary.LittleEndian
	d.h, d.w = int(le.Uint32(b[12:])), int(le.Uint32(b[16:]))
	d.mips = max(1, int(le.Uint32(b[28:])))
	d.slices, d.offset = 1, 128
	switch string(b[84:88]) {
	case "DXT1":
	case "DXT5":
		d.bc3 = true
	case "DX10":
		if len(b) < 148 {
			return d, errors.New("DDS header too short")
		}
		switch le.Uint32(b[128:]) {
		case 70, 71, 72:
		case 76, 77, 78:
			d.bc3 = true
		default:
			return d, errors.New("DDS format isn't BC1 or BC3")
		}
		if le.Uint32(b[136:])&4 != 0 {
			return d, errors.New("cube maps aren't supported")
		}
		d.slices = max(1, int(le.Uint32(b[140:])))
		d.offset = 148
	default:
		return d, errors.New("DDS format isn't BC1 or BC3")
	}
	if d.offset+d.chainSize()*d.slices != len(b) {
		return d, errors.New("DDS size doesn't match its header")
	}
	return d, nil
}

func (d ddsInfo) blockBytes() int {
	if d.bc3 {
		return 16
	}
	return 8
}

func (d ddsInfo) levelSize(w, h int) int { return max(1, (w+3)/4) * max(1, (h+3)/4) * d.blockBytes() }

func (d ddsInfo) chainSize() int {
	t, w, h := 0, d.w, d.h
	for i := 0; i < d.mips; i++ {
		t += d.levelSize(w, h)
		w, h = max(1, w/2), max(1, h/2)
	}
	return t
}

// level returns the bytes of mip level l of slide s.
func (d ddsInfo) level(b []byte, s, l int) (data []byte, w, h int) {
	off := d.offset + s*d.chainSize()
	w, h = d.w, d.h
	for i := 0; i < l; i++ {
		off += d.levelSize(w, h)
		w, h = max(1, w/2), max(1, h/2)
	}
	return b[off : off+d.levelSize(w, h)], w, h
}

func expand565(c uint16) [3]int {
	r, g, b := int(c>>11&31), int(c>>5&63), int(c&31)
	return [3]int{r<<3 | r>>2, g<<2 | g>>4, b<<3 | b>>2}
}

// decodeBC returns w*h RGBA pixels.
func (d ddsInfo) decodeBC(data []byte, w, h int) []uint8 {
	out := make([]uint8, w*h*4)
	bx, by := max(1, (w+3)/4), max(1, (h+3)/4)
	bb := d.blockBytes()
	for j := 0; j < by; j++ {
		for i := 0; i < bx; i++ {
			blk := data[(j*bx+i)*bb:]
			var alpha [16]int
			for k := range alpha {
				alpha[k] = 255
			}
			if d.bc3 {
				a0, a1 := int(blk[0]), int(blk[1])
				var pal [8]int
				pal[0], pal[1] = a0, a1
				if a0 > a1 {
					for k := 1; k < 7; k++ {
						pal[k+1] = ((7-k)*a0 + k*a1 + 3) / 7
					}
				} else {
					for k := 1; k < 5; k++ {
						pal[k+1] = ((5-k)*a0 + k*a1 + 2) / 5
					}
					pal[6], pal[7] = 0, 255
				}
				var idx uint64
				for k := 0; k < 6; k++ {
					idx |= uint64(blk[2+k]) << (8 * k)
				}
				for k := 0; k < 16; k++ {
					alpha[k] = pal[idx>>(3*k)&7]
				}
				blk = blk[8:]
			}
			c0, c1 := binary.LittleEndian.Uint16(blk), binary.LittleEndian.Uint16(blk[2:])
			e0, e1 := expand565(c0), expand565(c1)
			var pal [4][4]int
			pal[0] = [4]int{e0[0], e0[1], e0[2], 255}
			pal[1] = [4]int{e1[0], e1[1], e1[2], 255}
			if c0 > c1 || d.bc3 {
				for c := 0; c < 3; c++ {
					pal[2][c] = (2*e0[c] + e1[c] + 1) / 3
					pal[3][c] = (e0[c] + 2*e1[c] + 1) / 3
				}
				pal[2][3], pal[3][3] = 255, 255
			} else {
				for c := 0; c < 3; c++ {
					pal[2][c] = (e0[c] + e1[c]) / 2
				}
				pal[2][3] = 255
				pal[3] = [4]int{0, 0, 0, 0}
			}
			idx := binary.LittleEndian.Uint32(blk[4:])
			for k := 0; k < 16; k++ {
				x, y := i*4+k%4, j*4+k/4
				if x >= w || y >= h {
					continue
				}
				p := pal[idx>>(2*k)&3]
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2] = uint8(p[0]), uint8(p[1]), uint8(p[2])
				a := p[3]
				if d.bc3 {
					a = alpha[k]
				}
				out[o+3] = uint8(a)
			}
		}
	}
	return out
}
