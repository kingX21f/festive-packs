package main

import (
	"image/png"
	"math"
	"os"
	"testing"
	"time"
)

// ECL_ASTC_TEST=<dir> holding raw texture data from the game (see evr_test.go) and test_src.png.
func astcDir(t *testing.T) string {
	d := os.Getenv("ECL_ASTC_TEST")
	if d == "" {
		t.Skip("ECL_ASTC_TEST not set")
	}
	return d
}

func decodeLevel(data []byte, w, h, b int) []byte { return astcDecodeLevel(data, w, h, b, b).px }

// Writes Go's decode of the game's own textures so the Python reference decoder can compare.
func TestAstcDecodeGame(t *testing.T) {
	d := astcDir(t)
	for _, c := range []struct {
		name    string
		w, h, b int
	}{{"news.astc.raw", 2048, 1024, 8}, {"poster_a.astc.raw", 1024, 1024, 8}, {"poster_b.astc.raw", 4096, 2048, 4}} {
		data, err := os.ReadFile(d + "/" + c.name)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		out := decodeLevel(data, c.w, c.h, c.b)
		t.Logf("%s decoded in %v", c.name, time.Since(start))
		_ = os.WriteFile(d+"/"+c.name+".go.rgba", out, 0o644)
	}
}

func TestAstcEncode(t *testing.T) {
	d := astcDir(t)
	f, err := os.Open(d + "/test_src.png")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []int{8, 4} {
		bnd := img.Bounds()
		w, h := bnd.Dx(), bnd.Dy()
		bx, by := w/b, h/b
		data := make([]byte, bx*by*16)
		pred := make([]byte, w*h*4)
		px := make([][3]float64, b*b)
		dec := make([][3]uint8, b*b)
		start := time.Now()
		sse := 0.0
		for j := 0; j < by; j++ {
			for i := 0; i < bx; i++ {
				for tt := 0; tt < b; tt++ {
					for s := 0; s < b; s++ {
						r, g, bb, _ := img.At(i*b+s, j*b+tt).RGBA()
						px[tt*b+s] = [3]float64{float64(r >> 8), float64(g >> 8), float64(bb >> 8)}
					}
				}
				if err := astcEncodeBlock(px, b, b, data[(j*bx+i)*16:], dec); err != nil {
					t.Fatal(err)
				}
				for k := range dec {
					x, y := i*b+k%b, j*b+k/b
					copy(pred[(y*w+x)*4:], []byte{dec[k][0], dec[k][1], dec[k][2], 255})
					for c := 0; c < 3; c++ {
						e := float64(dec[k][c]) - px[k][c]
						sse += e * e
					}
				}
			}
		}
		el := time.Since(start)
		got := decodeLevel(data, w, h, b)
		bad := 0
		for i := range got {
			if got[i] != pred[i] {
				bad++
			}
		}
		psnr := 10 * math.Log10(255*255/(sse/float64(w*h*3)))
		t.Logf("%dx%d blocks: %d blocks in %v, psnr %.2f dB, decode mismatches %d", b, b, bx*by, el, psnr, bad)
		if bad != 0 {
			t.Fatal("Go decoder disagrees with what the encoder predicted")
		}
		name := "8"
		if b == 4 {
			name = "4"
		}
		_ = os.WriteFile(d+"/test_go_"+name+".astc", data, 0o644)
	}
}

func TestAstcChain(t *testing.T) {
	d := astcDir(t)
	f, err := os.Open(d + "/test_src.png")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	p := rgbaPic{b.Dx(), b.Dy(), make([]uint8, b.Dx()*b.Dy()*4)}
	for y := 0; y < p.h; y++ {
		for x := 0; x < p.w; x++ {
			r, g, bb, a := img.At(x, y).RGBA()
			copy(p.px[(y*p.w+x)*4:], []uint8{uint8(r >> 8), uint8(g >> 8), uint8(bb >> 8), uint8(a >> 8)})
		}
	}
	for _, bs := range []int{4, 6, 8} {
		start := time.Now()
		data, err := astcChain(p, 10, bs, bs)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != astcChainSize(p.w, p.h, bs, bs, 10) {
			t.Fatal("chain size")
		}
		lv := mipLevels(p, 4)[3]
		off := 0
		w, h := p.w, p.h
		for l := 0; l < 3; l++ {
			off += astcLevelSize(w, h, bs, bs)
			w, h = w/2, h/2
		}
		got := astcDecodeLevel(data[off:], w, h, bs, bs)
		sse := 0.0
		for i := 0; i < w*h; i++ {
			for c := 0; c < 3; c++ {
				e := float64(got.px[i*4+c]) - float64(lv.px[i*4+c])
				sse += e * e
			}
		}
		t.Logf("%dx%d: chain in %v, mip 3 psnr %.1f dB", bs, bs, time.Since(start), 10*math.Log10(255*255/(sse/float64(w*h*3))))
		_ = os.WriteFile(d+"/chain_"+string(rune('0'+bs))+".astc", data, 0o644)
	}
}
