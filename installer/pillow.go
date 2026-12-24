package main

// The body pillow: the Quest's default booster swapped for a pillow with a picture the player picks.
//
// The pillow's shape (model, model info, scene, materials) ships as small xor patches against the
// headset's own files, like the lobby decorations. Its textures are made here from the picked
// picture, so no picture is ever built into the app. The booster's four unique textures are used:
// the colour map gets the picture, the glow and both tint masks go black (no glow, no team colours).
// Only looks change: the booster's hit shapes and everything about movement stay as they are.

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	_ "image/gif"
	_ "image/jpeg"
)

//go:embed assets/pillow
var pillowFS embed.FS

const (
	pillowManifest = "48037dc70b0ecab2"
	qTexInfoType   = 0xe2efe7289d5985b8 // Quest texture info (248-byte header + the small mip levels)
	qTexStreamType = 0xb3a48859dea50b62 // Quest streamed mip level
	pillowTex      = 1024               // the booster's textures are 1024 x 1024, ASTC 8x8, 11 levels
	pillowArtRows  = 960                // texture rows the pillow's face uses; the rest is never shown
	pillowAspect   = 323.0 / 928.0      // width / height of the pillow's face
	pillowShapeVer = "4"                // bump when the shipped shape changes
)

// PillowState is the pillow this PC puts on the Quest (nil = no pillow).
type PillowState struct {
	Picture string `json:"picture"`        // the prepared texture (PNG) in the app's folder
	SHA     string `json:"sha256"`         // of that PNG
	From    string `json:"from,omitempty"` // the file the player picked (shown in the window)
	When    string `json:"when,omitempty"`
}

type pillowMeshEntry struct {
	Label     string `json:"label"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	File      string `json:"file"`
	Size      int    `json:"size"`
	BaseSHA   string `json:"base_sha256"`
	ResultSHA string `json:"result_sha256"`
}

type pillowTexEntry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // picture | black
	InfoSize int    `json:"info_size"`
	InfoSHA  string `json:"info_sha256"`
	Streams  []struct {
		Name  string `json:"name"`
		Size  int    `json:"size"`
		SHA   string `json:"sha256"`
		Label string `json:"label"`
	} `json:"streams"`
}

func pillowDir() string { return filepath.Join(stateDir(), "pillow") }

// pillowKey identifies what is on a headset (picture + shape), so a sync can tell when it changed.
func pillowKey(p *PillowState) string {
	if p == nil {
		return ""
	}
	sha := p.SHA
	if len(sha) > 16 {
		sha = sha[:16]
	}
	return pillowShapeVer + ":" + sha
}

// ---------------------------------------------------------------- picture

// preparePillowPicture fits a picture onto the pillow's face without stretching it (white around it,
// like the fabric) and returns the texture as an RGBA picture.
func preparePillowPicture(src image.Image) rgbaPic {
	out := rgbaPic{pillowTex, pillowTex, make([]uint8, pillowTex*pillowTex*4)}
	for i := range out.px {
		out.px[i] = 255
	}
	b := src.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return out
	}
	a := float64(b.Dx()) / float64(b.Dy())
	// the face is pillowTex texels wide and pillowArtRows tall, for a face pillowAspect as wide as tall
	tw, th := float64(pillowTex), float64(pillowArtRows)
	if a < pillowAspect {
		tw = a / pillowAspect * pillowTex
	} else {
		th = pillowAspect / a * pillowArtRows
	}
	w, h := max(1, int(tw+0.5)), max(1, int(th+0.5))
	img := FromImage(src).Resize(w, h) // BGRA
	x0, y0 := (pillowTex-w)/2, (pillowArtRows-h)/2
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := (y*img.W + x) * 4
			d := ((y0+y)*pillowTex + x0 + x) * 4
			al := int(img.Pix[s+3])
			for c := 0; c < 3; c++ { // see-through parts show the white fabric
				out.px[d+c] = uint8((int(img.Pix[s+2-c])*al + 255*(255-al)) / 255)
			}
		}
	}
	return out
}

// preparePillowFile turns a picture file into the pillow's texture, saved in the app's folder.
// It isn't this PC's pillow until it's put on a headset (or setPillowPicture is used).
func preparePillowFile(path string) (*PillowState, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("couldn't open the picture: %w", err)
	}
	src, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return nil, errors.New("that file isn't a picture this app can read (use PNG, JPG or GIF)")
	}
	pic := preparePillowPicture(src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, &image.NRGBA{Pix: pic.px, Stride: pic.w * 4, Rect: image.Rect(0, 0, pic.w, pic.h)}); err != nil {
		return nil, err
	}
	sha := sha256Bytes(buf.Bytes())
	_ = os.MkdirAll(pillowDir(), 0o755)
	dst := filepath.Join(pillowDir(), "picture-"+sha[:16]+".png")
	if err := writeAtomic(dst, buf.Bytes()); err != nil {
		return nil, fmt.Errorf("couldn't save the picture: %w", err)
	}
	return &PillowState{Picture: dst, SHA: sha, From: path, When: time.Now().Format(time.RFC3339)}, nil
}

// setPillowPicture prepares a picture file and makes it this PC's pillow.
func setPillowPicture(st *State, path string) error {
	p, err := preparePillowFile(path)
	if err != nil {
		return err
	}
	st.Pillow = p
	return nil
}

func loadPillowPicture(p *PillowState) (rgbaPic, error) {
	b, err := os.ReadFile(p.Picture)
	if err != nil || sha256Bytes(b) != p.SHA {
		return rgbaPic{}, errors.New("the pillow's picture is missing on this PC - pick it again in the Body Pillow app")
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return rgbaPic{}, err
	}
	if img.Bounds().Dx() != pillowTex || img.Bounds().Dy() != pillowTex {
		return rgbaPic{}, errors.New("the pillow's picture on this PC is damaged - pick it again")
	}
	nr := image.NewNRGBA(image.Rect(0, 0, pillowTex, pillowTex))
	draw.Draw(nr, nr.Rect, img, img.Bounds().Min, draw.Src)
	return rgbaPic{pillowTex, pillowTex, nr.Pix}, nil
}

// ---------------------------------------------------------------- the Christmas app

var versionMarkRe = regexp.MustCompile(`@@ECL-APP-VERSION@@([0-9]+\.[0-9]+\.[0-9]+)@@`)

// installedVersion reads the version of an installed copy of the app ("" = from before 1.6.2).
func installedVersion(b []byte) string {
	if m := versionMarkRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// upgradeChristmasApp: a Christmas Lobby updater from before 1.6.2 on this PC would take the pillow off
// the Quest at its next hourly update. This program is also the Christmas app, so it puts a copy of
// itself in place of the older one (it runs as the Christmas app under that name).
func upgradeChristmasApp() {
	dst := filepath.Join(stateDir(), appName+".exe")
	b, err := os.ReadFile(dst)
	if err != nil {
		return // not installed on this PC
	}
	if v := installedVersion(b); v != "" && !versionGreater(appVersion, v) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	self, err := os.ReadFile(exe)
	if err != nil || installedVersion(self) != appVersion {
		return
	}
	_ = os.Remove(dst + ".old")
	if err := os.Rename(dst, dst+".old"); err != nil {
		say("Couldn't update the Christmas Lobby app on this PC (%v). Until it updates itself it may take the pillow off when it updates the Quest.", err)
		return
	}
	if err := os.WriteFile(dst, self, 0o755); err != nil {
		_ = os.Rename(dst+".old", dst)
		say("Couldn't update the Christmas Lobby app on this PC (%v).", err)
		return
	}
	say("Updated the Christmas Lobby app on this PC to %s, so its updates keep the body pillow on.", appVersion)
}

// ---------------------------------------------------------------- edits

func pillowAsset(name string, v any) error {
	b, err := pillowFS.ReadFile("assets/pillow/" + name)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func gunzipAsset(name string) ([]byte, error) {
	b, err := pillowFS.ReadFile("assets/pillow/" + name)
	if err != nil {
		return nil, err
	}
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// pillowEdits returns the changes that put the pillow on: all of them, or an error (never half a pillow).
func pillowEdits(m *evrManifest, readFile func(evrEntry) ([]byte, error), p *PillowState) ([]*questEdit, error) {
	var mesh []pillowMeshEntry
	var texs []pillowTexEntry
	if err := pillowAsset("mesh.json", &mesh); err != nil {
		return nil, err
	}
	if err := pillowAsset("textures.json", &texs); err != nil {
		return nil, err
	}
	pic, err := loadPillowPicture(p)
	if err != nil {
		return nil, err
	}
	notThis := errors.New("this version of Echo VR's booster isn't the one the pillow was made for")
	var edits []*questEdit
	for _, me := range mesh {
		typ, err1 := strconv.ParseUint(me.Type, 16, 64)
		name, err2 := strconv.ParseUint(me.Name, 16, 64)
		if err1 != nil || err2 != nil {
			return nil, errors.New("the pillow's shape files are damaged")
		}
		e, ok := m.findEntry(typ, name)
		if !ok || int(e.Size) != me.Size {
			return nil, notThis
		}
		old, err := readFile(e)
		if err != nil {
			return nil, err
		}
		if sha256Bytes(old) != me.BaseSHA {
			return nil, notThis
		}
		diff, err := gunzipAsset(me.File)
		if err != nil || len(diff) != me.Size {
			return nil, errors.New("the pillow's shape files are damaged")
		}
		want := me.ResultSHA
		edits = append(edits, &questEdit{slot: "pillow_" + me.Type + "_" + me.Name, label: "body pillow " + me.Label, typ: typ, name: name,
			patch: func(old []byte) ([]byte, error) {
				if len(old) != len(diff) {
					return nil, errors.New("size changed")
				}
				out := make([]byte, len(old))
				for i := range old {
					out[i] = old[i] ^ diff[i]
				}
				if sha256Bytes(out) != want {
					return nil, errors.New("the pillow's shape didn't come out right")
				}
				return out, nil
			}})
	}
	black := rgbaPic{pillowTex, pillowTex, make([]uint8, pillowTex*pillowTex*4)}
	chains := map[string][]byte{}
	le := binary.LittleEndian
	for _, te := range texs {
		name, err := strconv.ParseUint(te.Name, 16, 64)
		if err != nil {
			return nil, errors.New("the pillow's texture list is damaged")
		}
		e, ok := m.findEntry(qTexInfoType, name)
		if !ok || int(e.Size) != te.InfoSize {
			return nil, notThis
		}
		info, err := readFile(e)
		if err != nil {
			return nil, err
		}
		if sha256Bytes(info) != te.InfoSHA || len(info) < 248 {
			return nil, notThis
		}
		u := func(i int) int { return int(le.Uint32(info[192+4*i:])) }
		W, H, mips, tw, tm, tsize := u(1), u(2), u(3), u(10), u(12), u(13)
		nst := mips - tm
		if u(0) != 0 || W != pillowTex || H != pillowTex || mips != 11 || tw != W>>nst || nst != len(te.Streams) || len(info) != 248+tsize {
			return nil, notThis
		}
		chain, ok := chains[te.Kind]
		if !ok {
			src := black
			if te.Kind == "picture" {
				src = pic
			}
			if chain, err = astcChain(src, mips, 8, 8); err != nil {
				return nil, err
			}
			chains[te.Kind] = chain
		}
		// split the chain: levels 0..nst-1 go to the streamed files, the rest to the info's tail
		offs := []int{0}
		for l := 0; l < mips; l++ {
			offs = append(offs, offs[l]+astcLevelSize(max(1, W>>l), max(1, H>>l), 8, 8))
		}
		tail := chain[offs[nst]:offs[mips]]
		if len(tail) != tsize {
			return nil, errors.New("the pillow's texture came out the wrong size")
		}
		tailCopy := append([]byte(nil), tail...)
		infoSHA := te.InfoSHA
		edits = append(edits, &questEdit{slot: "pillow_info_" + te.Name, label: "body pillow texture " + te.Name, typ: qTexInfoType, name: name,
			patch: func(old []byte) ([]byte, error) {
				if sha256Bytes(old) != infoSHA {
					return nil, errors.New("texture info changed")
				}
				return append(append([]byte(nil), old[:248]...), tailCopy...), nil
			}})
		for j, s := range te.Streams {
			sn, err := strconv.ParseUint(s.Name, 16, 64)
			if err != nil || le.Uint64(info[8*(8+j):]) != sn {
				return nil, notThis
			}
			lvl := nst - 1 - j // stream 0 is the smallest of the streamed levels
			data := chain[offs[lvl]:offs[lvl+1]]
			se, ok := m.findEntry(qTexStreamType, sn)
			if !ok || int(se.Size) != s.Size || len(data) != s.Size {
				return nil, notThis
			}
			old, err := readFile(se)
			if err != nil {
				return nil, err
			}
			if sha256Bytes(old) != s.SHA {
				return nil, notThis
			}
			edits = append(edits, &questEdit{slot: "pillow_" + s.Name, label: "body pillow texture " + s.Label, typ: qTexStreamType, name: sn,
				data: append([]byte(nil), data...)})
		}
	}
	return edits, nil
}
