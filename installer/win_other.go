//go:build !windows

package main

// Test harness: instead of a window, run a script of clicks and save frames as PNG files.
//   ECL_SCRIPT="wait 3; shot home; click 900 600; until-idle; shot done"  ECL_SHOTS=/tmp/shots

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func runWindow(u *UI) { renderTests(u) }

func renderTests(u *UI) {
	dir := os.Getenv("ECL_SHOTS")
	if dir == "" {
		dir = "shots"
	}
	_ = os.MkdirAll(dir, 0o755)
	if s, err := strconv.ParseFloat(os.Getenv("ECL_SCALE"), 64); err == nil {
		u.setScale(s)
	}
	frame := func() { u.Frame() }
	run := func(sec float64) {
		end := time.Now().Add(time.Duration(sec * float64(time.Second)))
		for time.Now().Before(end) {
			frame()
			time.Sleep(33 * time.Millisecond)
		}
	}
	for _, cmd := range strings.Split(os.Getenv("ECL_SCRIPT"), ";") {
		f := strings.Fields(cmd)
		if len(f) == 0 {
			continue
		}
		num := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v * u.scale }
		switch f[0] {
		case "wait":
			v, _ := strconv.ParseFloat(f[1], 64)
			run(v)
		case "move":
			u.MouseMove(num(1), num(2))
			frame()
		case "click":
			u.MouseMove(num(1), num(2))
			frame()
			u.MouseDown(num(1), num(2))
			frame()
			u.MouseUp(num(1), num(2))
			frame()
		case "key":
			u.Key(f[1])
		case "until-idle":
			time.Sleep(300 * time.Millisecond)
			for i := 0; i < 600 && u.a.jobRunning(); i++ {
				run(0.1)
			}
			run(0.5)
		case "until-busy":
			for i := 0; i < 100 && !u.a.jobRunning(); i++ {
				run(0.05)
			}
		case "shot":
			start := time.Now()
			c := u.Frame()
			ms := time.Since(start).Milliseconds()
			out, err := os.Create(filepath.Join(dir, f[1]+".png"))
			if err == nil {
				_ = png.Encode(out, c.ToImage())
				out.Close()
			}
			fmt.Printf("shot %s (%dx%d, frame %d ms)\n", f[1], c.W, c.H, ms)
		case "bench":
			start := time.Now()
			for i := 0; i < 30; i++ {
				u.Frame()
			}
			fmt.Printf("frame avg %.1f ms at scale %.2f\n", float64(time.Since(start).Milliseconds())/30, u.scale)
		}
	}
}
