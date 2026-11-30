//go:build ignore

// Command genicons draws Orca's app icons (a ring with a centre dot, like a lens) as PNGs.
//
//	go run tools/genicons.go web/static/icons
//
// It lives outside the normal build (see the build tag); run it only to change the icons.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

var (
	background = [3]float64{0x1f, 0x6f, 0xeb}
	glyph      = [3]float64{255, 255, 255}
)

// draw renders a size x size icon. With rounded set, the corners are transparent (for ordinary
// icons); otherwise the background fills the square, as maskable and Apple icons require.
func draw(size int, rounded bool) *image.NRGBA {
	const samples = 4 // 4x4 supersampling for smooth edges
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	cx, cy := s/2, s/2
	outer, inner, dot := 0.30*s, 0.19*s, 0.075*s
	radius := 0.22 * s

	inBackground := func(x, y float64) bool {
		if !rounded {
			return true
		}
		// Distance from the nearest corner-circle centre, when in a corner region.
		dx := math.Max(radius-x, x-(s-radius))
		dy := math.Max(radius-y, y-(s-radius))
		if dx > 0 && dy > 0 {
			return dx*dx+dy*dy <= radius*radius
		}
		return x >= 0 && x <= s && y >= 0 && y <= s
	}
	inGlyph := func(x, y float64) bool {
		d := math.Hypot(x-cx, y-cy)
		return (d >= inner && d <= outer) || d <= dot
	}

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var bg, gl int
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					x := float64(px) + (float64(sx)+0.5)/samples
					y := float64(py) + (float64(sy)+0.5)/samples
					if inBackground(x, y) {
						bg++
						if inGlyph(x, y) {
							gl++
						}
					}
				}
			}
			if bg == 0 {
				continue
			}
			mix := float64(gl) / float64(bg)
			c := color.NRGBA{A: uint8(math.Round(255 * float64(bg) / (samples * samples)))}
			c.R = uint8(math.Round(background[0]*(1-mix) + glyph[0]*mix))
			c.G = uint8(math.Round(background[1]*(1-mix) + glyph[1]*mix))
			c.B = uint8(math.Round(background[2]*(1-mix) + glyph[2]*mix))
			img.SetNRGBA(px, py, c)
		}
	}
	return img
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run tools/genicons.go <output dir>")
		os.Exit(2)
	}
	dir := os.Args[1]
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	for name, spec := range map[string]struct {
		size    int
		rounded bool
	}{
		"icon-192.png":          {192, true},
		"icon-512.png":          {512, true},
		"icon-maskable-512.png": {512, false},
		"apple-touch-icon.png":  {180, false},
	} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			panic(err)
		}
		if err := png.Encode(f, draw(spec.size, spec.rounded)); err != nil {
			panic(err)
		}
		f.Close()
		fmt.Println("wrote", filepath.Join(dir, name))
	}
}
