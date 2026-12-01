package main

import (
	"bytes"
	"os"
	"testing"
)

// Needs a copy of the Quest manifest + one frame: ECL_QUEST_TESTDATA=<folder>.
func TestEvrManifest(t *testing.T) {
	dir := os.Getenv("ECL_QUEST_TESTDATA")
	if dir == "" {
		t.Skip("ECL_QUEST_TESTDATA not set")
	}
	blob, err := os.ReadFile(dir + "/manifest_48037dc70b0ecab2")
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("packages=%d contents=%d meta=%d frames=%d", m.packages(), m.nC, m.nM, m.nF)
	f, ok := m.find(0x489bb35d53ca50e9, 0x2DFE2E7610506F03)
	if !ok || f.Frame != 2382 || f.Size != 349568 {
		t.Fatalf("poster_a lookup: %+v %v", f, ok)
	}
	if n := len(m.filesIn(2382)); n != 5 {
		t.Fatalf("frame 2382 holds %d files", n)
	}
	fr := m.frame(2382)
	comp, _ := os.ReadFile(dir + "/frame2382.zst")
	want, _ := os.ReadFile(dir + "/frame2382.bin")
	got, err := zstdDecode(comp, int(fr.Len))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("frame decode: %v", err)
	}
	for _, name := range []string{"frame2407.zst", "frame239.zst"} {
		c, _ := os.ReadFile(dir + "/" + name)
		fi := 2407
		if name == "frame239.zst" {
			fi = 239
		}
		if _, err := zstdDecode(c, int(m.frame(fi).Len)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// round trip: re-point a frame, add a package, write, read back
	orig := append([]byte(nil), m.raw...)
	stored := zstdStored(want, true)
	if back, err := zstdDecode(stored, len(want)); err != nil || !bytes.Equal(back, want) {
		t.Fatalf("stored frame: %v", err)
	}
	big := bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7}, 1300000)
	if back, err := zstdDecode(zstdStored(big, false), len(big)); err != nil || !bytes.Equal(back, big) {
		t.Fatalf("stored windowed frame: %v", err)
	}
	m.setFrame(2382, evrFrame{2, 0, uint32(len(stored)), fr.Len})
	idx := m.addPackage(uint32(len(stored)))
	if idx != 2 {
		t.Fatalf("new package index %d", idx)
	}
	m2, err := parseEvrManifest(m.file())
	if err != nil {
		t.Fatal(err)
	}
	if m2.packages() != 3 || m2.nF != m.nF || m2.frame(2382).Pkg != 2 || m2.frame(m2.nF-1) != (evrFrame{2, uint32(len(stored)), 0, 0}) {
		t.Fatalf("round trip: %+v %+v", m2.frame(2382), m2.frame(m2.nF-1))
	}
	// everything except package count, frames header and the two frame entries is unchanged
	diff := 0
	for i := range orig {
		if orig[i] != m2.raw[i] {
			diff++
		}
	}
	t.Logf("bytes changed in the old part: %d, new size %d (was %d)", diff, len(m2.raw), len(orig))
	t.Logf("frames section: len=%d cap=%d count=%d", m2.sec(evrSecFrames, 0), m2.sec(evrSecFrames, 4), m2.sec(evrSecFrames, 5))
}
