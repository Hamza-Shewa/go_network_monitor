package window

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// drawIcon returns the window's icon as a PNG: three white bars on blue.
func drawIcon(size int) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	blue := color.NRGBA{R: 0x25, G: 0x7d, B: 0xe0, A: 0xff}
	radius := float64(size) / 5
	for y := range size {
		for x := range size {
			// How far this pixel is outside the rounded corner it is nearest to.
			dx := max(radius-float64(x)-0.5, float64(x)+0.5-(float64(size)-radius), 0)
			dy := max(radius-float64(y)-0.5, float64(y)+0.5-(float64(size)-radius), 0)
			if dx*dx+dy*dy <= radius*radius {
				img.SetNRGBA(x, y, blue)
			}
		}
	}
	for i, height := range []int{3, 5, 8} { // in sixteenths of the icon
		left := (3 + i*4) * size / 16
		bar := image.Rect(left, (13-height)*size/16, left+max(2*size/16, 1), 13*size/16)
		draw.Draw(img, bar, image.White, image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
