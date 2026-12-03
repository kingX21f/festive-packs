package main

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// extra textures go into EchoVRCE's list as their own entries and come back out cleanly
func TestPCPatches(t *testing.T) {
	src := os.Getenv("ECL_PC_MANIFEST")
	if src == "" {
		t.Skip("ECL_PC_MANIFEST not set")
	}
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "appdata"))
	ap := filepath.Join(tmp, "bin", "win10", "asset_patches")
	os.MkdirAll(ap, 0o755)
	orig, _ := os.ReadFile(src)
	os.WriteFile(filepath.Join(ap, "manifest.json"), orig, 0o644)
	data := []byte(strings.Repeat("tag!", 1000))
	gzp := filepath.Join(tmp, "tag.dds.gz")
	f, _ := os.Create(gzp)
	zw := gzip.NewWriter(f)
	zw.Write(data)
	zw.Close()
	f.Close()
	sum := sha256.Sum256(data)
	l := &Latest{PCPatches: []FileEntry{{Slot: "tag_c3fd4ba047ffa5a4.dds", Label: "Season 4 tag", Name: "c3fd4ba047ffa5a4",
		Type: "b3ebe9e0bf0eb81f", Buffer: 1, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)), URL: gzp}}}
	man, n, cleanup, err := applyPCPatches(ap, string(orig), l)
	if err != nil || n != 1 {
		t.Fatalf("apply: %v %d", err, n)
	}
	cleanup()
	var doc struct {
		Version string           `json:"version"`
		Patches []map[string]any `json:"patches"`
	}
	if err := json.Unmarshal([]byte(man), &doc); err != nil {
		t.Fatal(err)
	}
	var origDoc struct {
		Patches []map[string]any `json:"patches"`
	}
	json.Unmarshal(orig, &origDoc)
	if len(doc.Patches) != len(origDoc.Patches)+1 || doc.Version == "" {
		t.Fatalf("patches %d (was %d), version %q", len(doc.Patches), len(origDoc.Patches), doc.Version)
	}
	last := doc.Patches[len(doc.Patches)-1]
	t.Logf("added: %v", last)
	if b, _ := os.ReadFile(filepath.Join(ap, "festive_extra", "tag_c3fd4ba047ffa5a4.dds")); string(b) != string(data) {
		t.Fatal("file not in place")
	}
	// second run: nothing changes
	man2, _, _, _ := applyPCPatches(ap, man, l)
	if man2 != man {
		t.Fatal("second run changed the list")
	}
	// no extra textures any more: ours go away, EchoVRCE's stay byte-identical in meaning
	man3, n3, cleanup3, _ := applyPCPatches(ap, man, &Latest{})
	cleanup3()
	var d3 struct {
		Patches []map[string]any `json:"patches"`
	}
	json.Unmarshal([]byte(man3), &d3)
	a, _ := json.Marshal(d3.Patches)
	b, _ := json.Marshal(origDoc.Patches)
	if n3 != 0 || string(a) != string(b) {
		t.Fatalf("removal: %d\n%s\n%s", n3, a, b)
	}
	if _, err := os.Stat(filepath.Join(ap, "festive_extra")); err == nil {
		t.Fatal("folder left behind")
	}
	if s := stripPCPatches(man); strings.Contains(s, "festive_") {
		t.Fatal("strip left ours in")
	}
}
