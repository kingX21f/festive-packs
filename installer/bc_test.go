package main

import (
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBC3Picture(t *testing.T) {
	const w, h = 64, 48
	p := rgbaPic{w, h, make([]uint8, w*h*4)}
	rnd := rand.New(rand.NewSource(1))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			o := (y*w + x) * 4
			p.px[o] = uint8(x * 4)
			p.px[o+1] = uint8(255 - y*5)
			p.px[o+2] = uint8((x*y)%256/2 + rnd.Intn(20))
			p.px[o+3] = 255
		}
	}
	enc := bc3Level(p)
	if len(enc) != bcLevelSize("BC3", w, h) {
		t.Fatalf("size %d", len(enc))
	}
	dec := ddsInfo{bc3: true}.decodeBC(enc, w, h)
	var se float64
	for i := range dec {
		if i%4 == 3 {
			if dec[i] != 255 {
				t.Fatalf("alpha %d", dec[i])
			}
			continue
		}
		d := float64(dec[i]) - float64(p.px[i])
		se += d * d
	}
	psnr := 10 * math.Log10(255*255/(se/float64(w*h*3)))
	t.Logf("BC3 PSNR %.1f dB", psnr)
	if psnr < 32 {
		t.Fatalf("BC3 quality too low: %.1f dB", psnr)
	}
}

func TestBCSolid(t *testing.T) {
	for _, c := range [][4]uint8{{0, 0, 0, 255}, {127, 255, 255, 255}, {200, 30, 90, 255}} {
		for _, f := range []string{"BC1", "BC3"} {
			blk, err := bcSolidBlock(f, c)
			if err != nil || len(blk) != bcBlockBytes(f) {
				t.Fatal(f, err)
			}
			dec := ddsInfo{bc3: f == "BC3"}.decodeBC(blk, 4, 4)
			for k := 0; k < 16; k++ {
				for ch := 0; ch < 3; ch++ {
					if d := int(dec[k*4+ch]) - int(c[ch]); d > 4 || d < -4 {
						t.Fatalf("%s %v texel %d ch %d: %d", f, c, k, ch, dec[k*4+ch])
					}
				}
				if dec[k*4+3] != 255 {
					t.Fatalf("%s alpha", f)
				}
			}
		}
	}
	for _, f := range []string{"BC4", "BC5", "BC7", "BC1_SRGB", "BC3_SRGB"} {
		ch, err := bcSolidChain(f, [4]uint8{0, 150, 0, 255}, 1024, 1024, 3, 8)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		for l := 3; l < 11; l++ {
			want += bcLevelSize(f, max(1, 1024>>l), max(1, 1024>>l))
		}
		if len(ch) != want {
			t.Fatalf("%s chain %d want %d", f, len(ch), want)
		}
	}
}

func TestPCPillowAssets(t *testing.T) {
	var mesh []pcMeshEntry
	var texs []pcTexEntry
	if err := pillowAsset("pc/mesh.json", &mesh); err != nil {
		t.Fatal(err)
	}
	if err := pillowAsset("pc/textures.json", &texs); err != nil {
		t.Fatal(err)
	}
	for _, me := range mesh {
		if me.File != "" {
			b, err := gunzipAsset("pc/" + me.File)
			if err != nil || len(b) != me.Size || sha256Bytes(b) != me.ResultSHA {
				t.Fatalf("%s: %v", me.Label, err)
			}
		}
	}
	kinds := map[string]int{}
	for _, te := range texs {
		kinds[te.Kind]++
		if bcBlockBytes(te.Fmt) == 0 {
			t.Fatalf("format %s", te.Fmt)
		}
		first := len(te.Streams)
		if te.File == "dds" {
			first = 0
		}
		n := 0
		for l := first; l < te.Mips; l++ {
			n += bcLevelSize(te.Fmt, max(1, te.Width>>l), max(1, te.Height>>l))
		}
		if te.Head+n != te.Size {
			t.Fatalf("texture %s: %d + %d != %d", te.Name, te.Head, n, te.Size)
		}
	}
	if kinds["picture"] != 1 || len(mesh) != 6 {
		t.Fatalf("assets: %v %d", kinds, len(mesh))
	}
}

func TestPCCopyName(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Program Files\Meta Horizon\Software\Software\ready-at-dawn-echo-arena`:                                              "Echo VR (Meta app folder)",
		`C:\Program Files\Meta Horizon\Software\Software\ready-at-dawn-echo-arena\bin\win10\pc-latest\ready-at-dawn-echo-arena`: "Echo VR (pc-latest copy)",
		`D:\Games\ready-at-dawn-echo-arena`: "Echo VR in Games",
	} {
		if got := pcCopyName(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestFindGames(t *testing.T) {
	tmp := t.TempDir()
	mk := func(root string) {
		_ = os.MkdirAll(filepath.Join(root, "bin", "win10"), 0o755)
		_ = os.WriteFile(filepath.Join(root, "bin", "win10", "echovr.exe"), []byte("x"), 0o644)
		_ = os.MkdirAll(filepath.Join(root, "_data", "5932408047", "rad15", "win10", "manifests"), 0o755)
		_ = os.WriteFile(filepath.Join(root, "_data", "5932408047", "rad15", "win10", "manifests", pillowManifest), []byte("x"), 0o644)
	}
	a := filepath.Join(tmp, "Desktop", "EchoVR")
	b := filepath.Join(a, "bin", "win10", "pc-latest", "ready-at-dawn-echo-arena")
	c := filepath.Join(tmp, "Games", "Stuff", "ready-at-dawn-echo-arena")
	mk(a)
	mk(b)
	mk(c)
	if r, ok := pcGameRoot(filepath.Join(a, "bin", "win10", "echovr.exe")); !ok || r != a {
		t.Fatalf("exe -> %q %v", r, ok)
	}
	if r, ok := pcGameRoot(filepath.Join(tmp, "Games")); !ok || r != c { // picked two levels above
		t.Fatalf("outer folder -> %q %v", r, ok)
	}
	if l := launcherCopies(a); len(l) != 1 || l[0] != b {
		t.Fatalf("launcher copies %v", l)
	}
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "la"))
	t.Setenv("ECL_SCAN_ROOTS", tmp)
	found := searchDrives(5 * time.Second)
	if len(found) != 2 || !containsFold(found, a) || !containsFold(found, c) {
		t.Fatalf("search found %v", found)
	}
	t.Setenv("ECL_FAKE_RUNNING", filepath.Join(c, "bin", "win10", "echovr.exe"))
	roots := pcPillowRoots("")
	if len(roots) != 3 || roots[0] != c {
		t.Fatalf("roots %v (running copy first, then the search, then launcher copies)", roots)
	}
	if lp := loadPCGames().lastPlayed(); lp != c {
		t.Fatalf("last played %q", lp)
	}
	// paths written in settings files (JSON doubles backslashes)
	f := filepath.Join(tmp, "s.json")
	_ = os.WriteFile(f, []byte(`{"gamePath":"D:\\Games\\EchoVR\\bin\\win10\\echovr.exe","x":"C:\\Program Files\\Meta Horizon\\Software\\Software\\ready-at-dawn-echo-arena\\_data"}`), 0o644)
	got := pathsInFile(f)
	if len(got) != 2 || got[0] != `D:\Games\EchoVR\bin\win10\echovr.exe` || got[1] != `C:\Program Files\Meta Horizon\Software\Software\ready-at-dawn-echo-arena` {
		t.Fatalf("paths in file %q", got)
	}
}
