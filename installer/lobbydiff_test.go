package main

// Builds the shareable lobby pack: for every lobby file of a finished test set, the XOR of the Christmas
// version with the player's own (unchanged) Echo VR file. Only these patches get published, never the
// game's own textures. Dev tool, not part of the app:
//
//	ECL_LOBBY_DATA=<quest data .../rad15/android> ECL_LOBBY_SET=<probe.json> ECL_LOBBY_OUT=<screens/lobby> \
//	  go test -run TestBuildLobbyPack

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestBuildLobbyPack(t *testing.T) {
	dataDir, setPath, outDir := os.Getenv("ECL_LOBBY_DATA"), os.Getenv("ECL_LOBBY_SET"), os.Getenv("ECL_LOBBY_OUT")
	if dataDir == "" || setPath == "" || outDir == "" {
		t.Skip("ECL_LOBBY_DATA / ECL_LOBBY_SET / ECL_LOBBY_OUT not set")
	}
	var set Latest
	raw, err := os.ReadFile(setPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		t.Fatal(err)
	}
	qd := set.QuestData
	blob, err := os.ReadFile(filepath.Join(dataDir, "manifests", qd.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseEvrManifest(blob)
	if err != nil {
		t.Fatal(err)
	}
	typ, _ := strconv.ParseUint(qd.Type, 16, 64)
	frames := map[uint32][]byte{}
	readOrig := func(e evrEntry) []byte {
		b, ok := frames[e.Frame]
		if !ok {
			fr := m.frame(int(e.Frame))
			f, err := os.Open(fmt.Sprintf("%s/packages/%s_%d", dataDir, qd.Manifest, fr.Pkg))
			if err != nil {
				t.Fatal(err)
			}
			comp := make([]byte, fr.CSize)
			if _, err := f.ReadAt(comp, int64(fr.Off)); err != nil {
				t.Fatal(err)
			}
			f.Close()
			if b, err = zstdDecode(comp, int(fr.Len)); err != nil {
				t.Fatal(err)
			}
			frames[e.Frame] = b
		}
		return b[e.Off : e.Off+e.Size]
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var pack []FileEntry
	total := 0
	for _, f := range qd.Files {
		if filepath.IsAbs(f.URL) || strings.Contains(f.URL, ":/") || f.Meta != nil {
			continue // the screens: published by publish.py as before
		}
		gz, err := os.ReadFile(filepath.Join(filepath.Dir(setPath), f.URL))
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			t.Fatal(err)
		}
		target, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		if sha256Bytes(target) != f.SHA256 {
			t.Fatalf("%s: target doesn't match its sha", f.Slot)
		}
		ftyp := typ
		if f.Type != "" {
			ftyp, _ = strconv.ParseUint(f.Type, 16, 64)
		}
		name, _ := strconv.ParseUint(f.Name, 16, 64)
		e, ok := m.findEntry(ftyp, name)
		if !ok {
			t.Fatalf("%s: not in the manifest", f.Slot)
		}
		orig := readOrig(e)
		if len(orig) != len(target) {
			t.Fatalf("%s: size %d -> %d, can't patch", f.Slot, len(orig), len(target))
		}
		if bytes.Equal(orig, target) {
			t.Logf("%s: unchanged, left out", f.Slot)
			continue
		}
		diff := make([]byte, len(orig))
		for i := range orig {
			diff[i] = orig[i] ^ target[i]
		}
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		zw.Write(diff)
		zw.Close()
		short := "data"
		switch f.Type {
		case "b3a48859dea50b62":
			short = "mip"
		case "e2efe7289d5985b8":
			short = "info"
		}
		file := fmt.Sprintf("%s.%s.xor.gz", f.Name, short)
		if err := os.WriteFile(filepath.Join(outDir, file), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		total += buf.Len()
		pack = append(pack, FileEntry{Slot: f.Slot, Label: f.Label, Name: f.Name, Type: f.Type, Patch: "xor",
			SHA256: sha256Bytes(diff), Size: int64(len(diff)), GzSHA256: sha256Bytes(buf.Bytes()), GzSize: int64(buf.Len()),
			URL: file, ResultSHA: f.SHA256, Base: Base{Size: int64(len(orig)), SHA: sha256Bytes(orig)}})
	}
	sort.SliceStable(pack, func(a, b int) bool { return pack[a].Slot < pack[b].Slot })
	out, _ := json.MarshalIndent(map[string]any{"manifest": qd.Manifest, "set": set.Version, "files": pack}, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "lobby_pack.json"), out, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d patches, %.1f MB to download", len(pack), float64(total)/1e6)
}
