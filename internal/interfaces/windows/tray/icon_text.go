package tray

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
)

var hugeFont = map[rune][]string{
	'0': {
		" #####  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		" #####  ",
	},
	'1': {
		"   ##   ",
		" ####   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		" ###### ",
	},
	'2': {
		" #####  ",
		"##   ## ",
		"##   ## ",
		"     ## ",
		"     ## ",
		"    ##  ",
		"    ##  ",
		"   ##   ",
		"   ##   ",
		"  ##    ",
		"  ##    ",
		" ##     ",
		" ##     ",
		"####### ",
	},
	'3': {
		" #####  ",
		"##   ## ",
		"     ## ",
		"     ## ",
		"     ## ",
		"    ##  ",
		"  ###   ",
		"    ##  ",
		"     ## ",
		"     ## ",
		"     ## ",
		"##   ## ",
		"##   ## ",
		" #####  ",
	},
	'4': {
		"    ##  ",
		"   ###  ",
		"   ###  ",
		"  ####  ",
		" ## ##  ",
		" ## ##  ",
		"##  ##  ",
		"##  ##  ",
		"####### ",
		"    ##  ",
		"    ##  ",
		"    ##  ",
		"    ##  ",
		"    ##  ",
	},
	'5': {
		"####### ",
		"##      ",
		"##      ",
		"##      ",
		"##      ",
		"######  ",
		"      ##",
		"      ##",
		"      ##",
		"      ##",
		"      ##",
		"      ##",
		"##   ## ",
		" #####  ",
	},
	'6': {
		"   #### ",
		"  ##    ",
		" ##     ",
		" ##     ",
		"##      ",
		"######  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		" #####  ",
	},
	'7': {
		"####### ",
		"##   ## ",
		"     ## ",
		"     ## ",
		"    ##  ",
		"    ##  ",
		"    ##  ",
		"   ##   ",
		"   ##   ",
		"   ##   ",
		"  ##    ",
		"  ##    ",
		"  ##    ",
		"  ##    ",
	},
	'8': {
		" #####  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		" #####  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		" #####  ",
	},
	'9': {
		" #####  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		" ###### ",
		"      ##",
		"      ##",
		"      ##",
		"     ## ",
		"    ##  ",
		" ###    ",
	},
	'K': {
		"##   ## ",
		"##   ## ",
		"##  ##  ",
		"## ##   ",
		"####    ",
		"###     ",
		"##      ",
		"###     ",
		"####    ",
		"## ##   ",
		"##  ##  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
	},
	'M': {
		"##   ## ",
		"####### ",
		"####### ",
		"## # ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
	},
	'B': {
		"######  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"######  ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"##   ## ",
		"######  ",
	},
	'.': {
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"  ####  ",
		"  ####  ",
		"        ",
	},
	' ': {
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
	},
}

func getHugeGlyph(ch rune) ([]string, int) {
	glyph, ok := hugeFont[ch]
	if !ok {
		glyph = hugeFont[' ']
	}
	return glyph, len(glyph[0])
}

func drawHugeText(img *image.RGBA, x, y int, text string, col color.Color) {
	px := x
	for _, ch := range text {
		glyph, width := getHugeGlyph(ch)
		for gy := 0; gy < len(glyph); gy++ {
			for gx := 0; gx < len(glyph[gy]); gx++ {
				if glyph[gy][gx] == '#' {
					img.Set(px+gx, y+gy, col)
				}
			}
		}
		if ch == '.' {
			px += 4
		} else {
			px += width - 1 // slight overlap to pack tightly
		}
	}
}

func formatSpeedHuge(bytesPerSec float64) string {
	mbps := bytesToMbps(bytesPerSec)
	if mbps >= 100 {
		return fmt.Sprintf("%.0fM", mbps)
	}
	if mbps >= 10 {
		return fmt.Sprintf("%.0fM", mbps)
	}
	if mbps > 1.0 {
		return fmt.Sprintf("%.1fM", mbps)
	}
	kbps := (bytesPerSec * 8) / 1024
	if kbps >= 100 {
		return fmt.Sprintf("%.0fK", kbps)
	}
	if kbps >= 10 {
		return fmt.Sprintf("%.0fK", kbps)
	}
	if kbps > 1.0 {
		return fmt.Sprintf("%.1fK", kbps)
	}
	return "0"
}

func alignTextHugeX(text string) int {
	w := 0
	for _, ch := range text {
		if ch == '.' {
			w += 4
		} else {
			_, width := getHugeGlyph(ch)
			w += width - 1
		}
	}
	w--
	if w < 0 {
		w = 0
	}
	if 32 > w {
		return (32 - w) / 2
	}
	return 0
}

func drawSpeedIcon(dl, ul float64) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	dlText := formatSpeedHuge(dl)
	ulText := formatSpeedHuge(ul)
	dlX, ulX := alignTextHugeX(dlText), alignTextHugeX(ulText)

	// Height is 14. 2px gap. Y=0 and Y=16. Takes up 30px vertically.
	drawHugeText(img, dlX, 0, dlText, color.RGBA{50, 255, 50, 255})
	drawHugeText(img, ulX, 17, ulText, color.RGBA{255, 100, 100, 255})

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	pngBytes := buf.Bytes()

	var out bytes.Buffer
	out.Write([]byte{0, 0, 1, 0, 1, 0, 32, 32, 0, 0})
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(32))
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(pngBytes)))
	_ = binary.Write(&out, binary.LittleEndian, uint32(22))
	out.Write(pngBytes)
	return out.Bytes()
}
