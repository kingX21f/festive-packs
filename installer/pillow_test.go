package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func solid(w, h int, c color.NRGBA) image.Image {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		m.Pix[i*4], m.Pix[i*4+1], m.Pix[i*4+2], m.Pix[i*4+3] = c.R, c.G, c.B, c.A
	}
	return m
}

func px(p rgbaPic, x, y int) [3]uint8 {
	o := (y*p.w + x) * 4
	return [3]uint8{p.px[o], p.px[o+1], p.px[o+2]}
}

func TestPillowPictureFit(t *testing.T) {
	red := color.NRGBA{220, 10, 10, 255}
	// as tall as the pillow: fills the whole face
	p := preparePillowPicture(solid(323, 928, red))
	if px(p, 3, 3) != [3]uint8{220, 10, 10} || px(p, 1020, 956) != [3]uint8{220, 10, 10} {
		t.Fatalf("a pillow-shaped picture should fill the face: %v %v", px(p, 3, 3), px(p, 1020, 956))
	}
	if px(p, 512, 1000) != [3]uint8{255, 255, 255} {
		t.Fatal("rows below the face should stay white")
	}
	// wide picture: full width, white above and below
	p = preparePillowPicture(solid(600, 100, red))
	if px(p, 512, 480) != [3]uint8{220, 10, 10} || px(p, 512, 20) != [3]uint8{255, 255, 255} || px(p, 512, 940) != [3]uint8{255, 255, 255} {
		t.Fatal("a wide picture should sit in the middle with white above and below")
	}
	// thin picture: full height, white at the sides
	p = preparePillowPicture(solid(50, 900, red))
	if px(p, 512, 480) != [3]uint8{220, 10, 10} || px(p, 10, 480) != [3]uint8{255, 255, 255} || px(p, 1013, 480) != [3]uint8{255, 255, 255} {
		t.Fatal("a thin picture should sit in the middle with white at the sides")
	}
	// see-through shows the white fabric
	p = preparePillowPicture(solid(323, 928, color.NRGBA{0, 0, 0, 0}))
	if px(p, 512, 480) != [3]uint8{255, 255, 255} {
		t.Fatal("see-through parts should be white")
	}
}

func TestPillowPictureRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HOME", dir)
	src := filepath.Join(dir, "in.png")
	f, _ := os.Create(src)
	_ = png.Encode(f, solid(323, 928, color.NRGBA{20, 200, 30, 255}))
	f.Close()
	st := &State{}
	if err := setPillowPicture(st, src); err != nil {
		t.Fatal(err)
	}
	p, err := loadPillowPicture(st.Pillow)
	if err != nil {
		t.Fatal(err)
	}
	if px(p, 500, 500) != [3]uint8{20, 200, 30} {
		t.Fatalf("picture came back as %v", px(p, 500, 500))
	}
}

func TestPillowAssets(t *testing.T) {
	var mesh []pillowMeshEntry
	var texs []pillowTexEntry
	if err := pillowAsset("mesh.json", &mesh); err != nil || len(mesh) != 12 {
		t.Fatalf("mesh.json: %v (%d entries)", err, len(mesh))
	}
	for _, me := range mesh {
		b, err := gunzipAsset(me.File)
		if err != nil || len(b) != me.Size {
			t.Fatalf("%s: %v (%d bytes, want %d)", me.File, err, len(b), me.Size)
		}
	}
	if err := pillowAsset("textures.json", &texs); err != nil || len(texs) != 4 {
		t.Fatalf("textures.json: %v", err)
	}
	pictures := 0
	for _, te := range texs {
		if te.Kind == "picture" {
			pictures++
		}
		if len(te.Streams) != 3 || te.InfoSize != 248+5504 {
			t.Fatalf("%s: unexpected layout", te.Name)
		}
	}
	if pictures != 1 {
		t.Fatal("exactly one texture should get the picture")
	}
	// the info's tail holds levels 3..10 of a 1024 x 1024 ASTC 8x8 chain
	tail := 0
	for l := 3; l < 11; l++ {
		tail += astcLevelSize(max(1, 1024>>l), max(1, 1024>>l), 8, 8)
	}
	if tail != 5504 {
		t.Fatalf("tail %d", tail)
	}
}

func TestVersionMark(t *testing.T) {
	if installedVersion([]byte("xx"+appVersionMark+"yy")) != appVersion {
		t.Fatalf("appVersionMark %q doesn't match appVersion %q", appVersionMark, appVersion)
	}
	if installedVersion([]byte("old build without a mark")) != "" {
		t.Fatal("no mark should read as an old build")
	}
}
