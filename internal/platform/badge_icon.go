package platform

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
)

// badgeDotColor is the fill of the unread dot.
var badgeDotColor = color.NRGBA{R: 0xE5, G: 0x39, B: 0x35, A: 0xFF}

// renderBadgeDot draws an anti-aliased dot filling a transparent size×size
// square and returns it as PNG.
func renderBadgeDot(size int) ([]byte, error) {
	const samples = 4 // per axis and pixel

	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	center := float64(size) / 2
	radius := center - 0.5
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			hits := 0
			for i := 0; i < samples*samples; i++ {
				dx := float64(x) + (float64(i%samples)+0.5)/samples - center
				dy := float64(y) + (float64(i/samples)+0.5)/samples - center
				if dx*dx+dy*dy <= radius*radius {
					hits++
				}
			}
			c := badgeDotColor
			c.A = uint8(hits * 255 / (samples * samples))
			img.SetNRGBA(x, y, c)
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
