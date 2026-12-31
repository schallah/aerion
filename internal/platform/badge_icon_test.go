package platform

import (
	"bytes"
	"image/png"
	"testing"
)

func TestRenderBadgeDot(t *testing.T) {
	for _, size := range []int{16, 24, 32} {
		data, err := renderBadgeDot(size)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
			t.Fatalf("size %d: got %v", size, b)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Errorf("size %d: corner is not transparent", size)
		}
		if _, _, _, a := img.At(size/2, size/2).RGBA(); a != 0xFFFF {
			t.Errorf("size %d: center is not opaque", size)
		}
	}
}
