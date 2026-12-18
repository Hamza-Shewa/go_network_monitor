package tray

import (
	"bytes"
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
	'G': {
		"  ##### ",
		" ##   ##",
		"##      ",
		"##      ",
		"##      ",
		"##      ",
		"##  ####",
		"##  ####",
		"##    ##",
		"##    ##",
		"##    ##",
		"##    ##",
		" ##   ##",
		"  ##### ",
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
	'-': {
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
		" ###### ",
		" ###### ",
		"        ",
		"        ",
		"        ",
		"        ",
		"        ",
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

// formatSpeed writes a speed in at most four characters, the width of the icon.
func formatSpeed(bytesPerSec float64) string {
	value := bytesPerSec * 8 / 1000
	for _, unit := range []string{"K", "M"} {
		if text, ok := formatThreeDigits(value); ok {
			if text == "0" {
				return text
			}
			return text + unit
		}
		value /= 1000
	}
	text, ok := formatThreeDigits(value)
	if !ok {
		text = "999"
	}
	return text + "G"
}

// formatThreeDigits reports false when value needs the next larger unit. The
// limits are where rounding would add a digit.
func formatThreeDigits(value float64) (string, bool) {
	switch {
	case value < 0.95:
		return "0", true
	case value < 9.95:
		return fmt.Sprintf("%.1f", value), true
	case value < 999.5:
		return fmt.Sprintf("%.0f", value), true
	}
	return "", false
}

func textWidth(text string) int {
	w := 0
	for _, ch := range text {
		if ch == '.' {
			w += 4
		} else {
			_, width := getHugeGlyph(ch)
			w += width - 1
		}
	}
	return max(w-1, 0)
}

type iconColors struct {
	download color.RGBA
	upload   color.RGBA
}

// The taskbar can be dark or light; each set keeps the digits readable on it.
var (
	darkTaskbarColors  = iconColors{download: color.RGBA{50, 255, 50, 255}, upload: color.RGBA{255, 100, 100, 255}}
	lightTaskbarColors = iconColors{download: color.RGBA{0, 110, 0, 255}, upload: color.RGBA{190, 0, 0, 255}}
)

const iconSize = 32

// drawSpeedIcon returns a PNG with the download speed above the upload speed.
func drawSpeedIcon(download, upload string, colors iconColors) []byte {
	img := image.NewRGBA(image.Rect(0, 0, iconSize, iconSize))

	// Each line is 14 pixels high.
	drawHugeText(img, max((iconSize-textWidth(download))/2, 0), 0, download, colors.download)
	drawHugeText(img, max((iconSize-textWidth(upload))/2, 0), 17, upload, colors.upload)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img) // writing to memory cannot fail
	return buf.Bytes()
}
