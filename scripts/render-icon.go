//go:build ignore

// Renders app/icon.png: a mosaic of tesserae (small tiles) on a paper-white
// ground, drawn in the greys an e-ink panel shows well.
//
//	go run scripts/render-icon.go app/icon.png
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

func main() {
	out := "app/icon.png"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	const size = 512
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	paper := color.NRGBA{245, 243, 235, 255}
	ink := color.NRGBA{17, 17, 17, 255}
	// Rounded square background with a dark border.
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if inRoundedRect(x, y, 16, 16, size-32, size-32, 72) {
				img.SetNRGBA(x, y, ink)
			}
			if inRoundedRect(x, y, 34, 34, size-68, size-68, 56) {
				img.SetNRGBA(x, y, paper)
			}
		}
	}
	// A 4x4 mosaic of tiles with a grout gap; each tile a different grey and
	// the four corner tiles slightly rotated to read as hand-laid stone.
	shades := []uint8{17, 60, 110, 150, 190, 225}
	grid, gap, inset := 4, 14, 96
	tile := (size - 2*inset - (grid-1)*gap) / grid
	for gy := 0; gy < grid; gy++ {
		for gx := 0; gx < grid; gx++ {
			shade := shades[(gx*7+gy*3+(gx*gy)%5)%len(shades)]
			if (gx+gy)%2 == 0 && shade > 200 {
				shade = 190
			}
			angle := 0.0
			if (gx == 0 || gx == grid-1) && (gy == 0 || gy == grid-1) {
				angle = 0.08 * float64((gx+gy)%3-1)
			}
			cx := float64(inset+gx*(tile+gap)) + float64(tile)/2
			cy := float64(inset+gy*(tile+gap)) + float64(tile)/2
			drawTile(img, cx, cy, float64(tile)/2, angle, color.NRGBA{shade, shade, shade, 255})
		}
	}
	f, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}

func inRoundedRect(x, y, rx, ry, w, h, r int) bool {
	if x < rx || y < ry || x >= rx+w || y >= ry+h {
		return false
	}
	dx, dy := 0, 0
	if x < rx+r {
		dx = rx + r - x
	} else if x >= rx+w-r {
		dx = x - (rx + w - r - 1)
	}
	if y < ry+r {
		dy = ry + r - y
	} else if y >= ry+h-r {
		dy = y - (ry + h - r - 1)
	}
	return dx*dx+dy*dy <= r*r
}

func drawTile(img *image.NRGBA, cx, cy, half, angle float64, c color.NRGBA) {
	cos, sin := math.Cos(angle), math.Sin(angle)
	r := int(half*1.5) + 2
	for y := int(cy) - r; y <= int(cy)+r; y++ {
		for x := int(cx) - r; x <= int(cx)+r; x++ {
			// Rotate the point into the tile's frame and test the square.
			px, py := float64(x)-cx, float64(y)-cy
			tx := px*cos + py*sin
			ty := -px*sin + py*cos
			if math.Abs(tx) <= half-6 && math.Abs(ty) <= half-6 {
				img.SetNRGBA(x, y, c)
			}
		}
	}
}
