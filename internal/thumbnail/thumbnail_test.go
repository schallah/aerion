package thumbnail

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"golang.org/x/image/tiff"
)

var (
	red  = color.RGBA{R: 200, A: 255}
	blue = color.RGBA{B: 200, A: 255}
)

// testImage is red in its left half and blue in its right half.
func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := red
			if x >= w/2 {
				c = blue
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func encodeWith(t *testing.T, encode func(*bytes.Buffer) error) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := encode(&buf); err != nil {
		t.Fatalf("encode test image: %v", err)
	}
	return buf.Bytes()
}

func jpegBytes(t *testing.T, img image.Image) []byte {
	return encodeWith(t, func(b *bytes.Buffer) error { return jpeg.Encode(b, img, &jpeg.Options{Quality: 95}) })
}

func pngBytes(t *testing.T, img image.Image) []byte {
	return encodeWith(t, func(b *bytes.Buffer) error { return png.Encode(b, img) })
}

func tiffBytes(t *testing.T, img image.Image) []byte {
	return encodeWith(t, func(b *bytes.Buffer) error { return tiff.Encode(b, img, nil) })
}

func decodeThumb(t *testing.T, thumb []byte) (image.Image, string) {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatalf("preview is not an image: %v", err)
	}
	return img, format
}

// isColor compares loosely, because JPEG changes colors slightly.
func isColor(c color.Color, want color.RGBA) bool {
	r, _, b, _ := c.RGBA()
	return (r>>8 > 100) == (want.R > 100) && (b>>8 > 100) == (want.B > 100)
}

func TestCreateFormats(t *testing.T) {
	img := testImage(400, 200)
	webp, err := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4TBcAAAAvx8AYAAdQjyLXo/8BAEX6/18i+p8KBwA=") // 200x100
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"jpeg": jpegBytes(t, img),
		"png":  pngBytes(t, img),
		"gif":  encodeWith(t, func(b *bytes.Buffer) error { return gif.Encode(b, img, nil) }),
		"tiff": tiffBytes(t, img),
		"webp": webp,
	} {
		t.Run(name, func(t *testing.T) {
			thumb, err := Create(raw)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			got, format := decodeThumb(t, thumb)
			if format != "jpeg" {
				t.Errorf("format = %s, want jpeg for an opaque image", format)
			}
			if size := got.Bounds().Size(); size != image.Pt(160, 80) {
				t.Errorf("size = %v, want 160x80", size)
			}
		})
	}
}

func TestCreateKeepsSmallImagesAndTransparency(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 20, 10))
	img.SetNRGBA(3, 3, color.NRGBA{R: 255, A: 128})
	thumb, err := Create(pngBytes(t, img))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, format := decodeThumb(t, thumb)
	if format != "png" || got.Bounds().Size() != image.Pt(20, 10) {
		t.Errorf("got %s %v, want png 20x10", format, got.Bounds().Size())
	}
}

func TestCreateExtremeAspectRatio(t *testing.T) {
	thumb, err := Create(pngBytes(t, testImage(4000, 1)))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got, _ := decodeThumb(t, thumb); got.Bounds().Size() != image.Pt(160, 1) {
		t.Errorf("size = %v, want 160x1", got.Bounds().Size())
	}
}

// pngHeader is a PNG that claims the given size and has no image data.
func pngHeader(w, h uint32) []byte {
	chunk := append([]byte("IHDR"), make([]byte, 13)...)
	binary.BigEndian.PutUint32(chunk[4:], w)
	binary.BigEndian.PutUint32(chunk[8:], h)
	chunk[12], chunk[13] = 8, 2 // 8 bits, RGB
	out := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	out = append(out, chunk...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(chunk))
}

func TestCreateTooLarge(t *testing.T) {
	for name, raw := range map[string][]byte{
		"pixels":          pngHeader(8000, 4001),
		"one long edge":   pngHeader(1<<31-1, 1),
		"overflowing":     pngHeader(1<<31-1, 1<<31-1),
		"file size limit": append(pngBytes(t, testImage(4, 4)), make([]byte, MaxInputBytes)...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Create(raw); err == nil {
				t.Fatal("no error for an image over the limit")
			} else if name != "overflowing" && !errors.Is(err, ErrTooLarge) {
				// The PNG decoder itself refuses dimensions that overflow
				t.Errorf("err = %v, want ErrTooLarge", err)
			}
		})
	}

	// At the limit the size check passes, and only the missing data fails
	if _, err := Create(pngHeader(8000, 4000)); err == nil || errors.Is(err, ErrTooLarge) {
		t.Errorf("at the limit: err = %v, want a decode error", err)
	}
}

func TestCreateBroken(t *testing.T) {
	img := testImage(300, 300)
	full := map[string][]byte{"jpeg": jpegBytes(t, img), "png": pngBytes(t, img), "tiff": tiffBytes(t, img)}
	for name, raw := range full {
		if _, err := Create(raw[:len(raw)/2]); err == nil {
			t.Errorf("%s cut in half: no error", name)
		}
	}

	// TIFF with a compression the decoder does not know (7 = JPEG)
	entry := []byte{0x03, 0x01, 3, 0, 1, 0, 0, 0, 1, 0}
	at := bytes.Index(full["tiff"], entry)
	if at < 0 {
		t.Fatal("compression entry not found in test TIFF")
	}
	unsupported := bytes.Clone(full["tiff"])
	unsupported[at+8] = 7
	if _, err := Create(unsupported); err == nil {
		t.Error("unsupported TIFF compression: no error")
	}
}

func TestCreateRejectsOtherContent(t *testing.T) {
	for name, raw := range map[string][]byte{
		"empty": nil,
		"text":  []byte("just some text"),
		"pdf":   []byte("%PDF-1.7\n1 0 obj\n"),
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><image href="http://x.test/a.png"/></svg>`),
		"bmp":   append([]byte("BM"), make([]byte, 100)...),
	} {
		if _, err := Create(raw); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", name, err)
		}
	}
}

func TestDeadlineStopsDecoding(t *testing.T) {
	r := newDeadlineReader(jpegBytes(t, testImage(50, 50)), time.Now().Add(-time.Second))
	if _, _, err := image.Decode(r); err == nil {
		t.Fatal("decoding went on after the deadline")
	}
}

func TestIsCandidate(t *testing.T) {
	for _, tc := range []struct {
		filename, contentType string
		want                  bool
	}{
		{"photo.jpg", "image/jpeg", true},
		{"photo", "image/png", true},
		{"SCAN.TIF", "application/octet-stream", true},
		{"logo.svg", "image/svg+xml", false},
		{"photo.heic", "image/heic", false},
		{"offer.pdf", "application/pdf", false},
		{"letter.docx", "application/octet-stream", false},
	} {
		if got := IsCandidate(tc.filename, tc.contentType); got != tc.want {
			t.Errorf("IsCandidate(%q, %q) = %v, want %v", tc.filename, tc.contentType, got, tc.want)
		}
	}
}

// TestCreateFaxTIFF: scans are often fax-compressed. Both ways of storing
// black and white must give dark writing on a white page.
func TestCreateFaxTIFF(t *testing.T) {
	// 64x64, top quarter black, the rest white, Group 4
	for name, encoded := range map[string]string{
		"white is zero": "SUkqABwAAAAmoHhv////+dmob////////ABABAkAAAEDAAEAAABAAAAAAQEDAAEAAABAAAAAAgEDAAEAAAABAAAAAwEDAAEAAAAEAAAABgEDAAEAAAAAAAAAEQEEAAEAAAAIAAAAFgEDAAEAAABAAAAAFwEEAAEAAAAUAAAAHAEDAAEAAAABAAAAAAAAAA==",
		"black is zero": "SUkqAB4AAAD//yageG////////////////gAgAgACQAAAQMAAQAAAEAAAAABAQMAAQAAAEAAAAACAQMAAQAAAAEAAAADAQMAAQAAAAQAAAAGAQMAAQAAAAEAAAARAQQAAQAAAAgAAAAWAQMAAQAAAEAAAAAXAQQAAQAAABUAAAAcAQMAAQAAAAEAAAAAAAAA",
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				t.Fatal(err)
			}
			thumb, err := Create(raw)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			img, _ := decodeThumb(t, thumb)
			top, _, _, _ := img.At(32, 5).RGBA()
			bottom, _, _, _ := img.At(32, 50).RGBA()
			if top>>8 > 50 || bottom>>8 < 200 {
				t.Errorf("top %d, bottom %d, want black above white", top>>8, bottom>>8)
			}
		})
	}
}

// exif returns a JPEG segment that sets the orientation.
func exif(order binary.AppendByteOrder, mark string, orientation uint16) []byte {
	b := []byte("Exif\x00\x00" + mark)
	b = order.AppendUint16(b, 42)
	b = order.AppendUint32(b, 8)
	b = order.AppendUint16(b, 1)
	b = order.AppendUint16(b, orientationTag)
	b = order.AppendUint16(b, 3)
	b = order.AppendUint32(b, 1)
	b = order.AppendUint16(b, orientation)
	b = append(b, 0, 0, 0, 0, 0, 0)
	segment := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(b)+2))
	return append(segment, b...)
}

func TestCreateAppliesOrientation(t *testing.T) {
	plain := jpegBytes(t, testImage(400, 200))
	withExif := func(segment []byte) []byte {
		out := append(bytes.Clone(plain[:2]), segment...)
		return append(out, plain[2:]...)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		size image.Point
		// where the red half (stored on the left) ends up
		redAt, blueAt image.Point
	}{
		{"none", plain, image.Pt(160, 80), image.Pt(10, 40), image.Pt(150, 40)},
		{"3 upside down", withExif(exif(binary.BigEndian, "MM", 3)), image.Pt(160, 80), image.Pt(150, 40), image.Pt(10, 40)},
		{"6 clockwise", withExif(exif(binary.LittleEndian, "II", 6)), image.Pt(80, 160), image.Pt(40, 10), image.Pt(40, 150)},
		{"8 counterclockwise", withExif(exif(binary.BigEndian, "MM", 8)), image.Pt(80, 160), image.Pt(40, 150), image.Pt(40, 10)},
		{"invalid", withExif(exif(binary.BigEndian, "MM", 99)), image.Pt(160, 80), image.Pt(10, 40), image.Pt(150, 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thumb, err := Create(tc.raw)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			got, _ := decodeThumb(t, thumb)
			if got.Bounds().Size() != tc.size {
				t.Fatalf("size = %v, want %v", got.Bounds().Size(), tc.size)
			}
			if !isColor(got.At(tc.redAt.X, tc.redAt.Y), red) || !isColor(got.At(tc.blueAt.X, tc.blueAt.Y), blue) {
				t.Errorf("image is turned the wrong way")
			}
		})
	}
}

func TestOrientMapsCorners(t *testing.T) {
	// Where the stored top-left pixel of a 3x2 image belongs for display
	want := map[int]image.Point{
		1: {X: 0, Y: 0}, 2: {X: 2, Y: 0}, 3: {X: 2, Y: 1}, 4: {X: 0, Y: 1},
		5: {X: 0, Y: 0}, 6: {X: 1, Y: 0}, 7: {X: 1, Y: 2}, 8: {X: 0, Y: 2},
	}
	for o, p := range want {
		src := image.NewRGBA(image.Rect(0, 0, 3, 2))
		src.SetRGBA(0, 0, red)
		if got := orient(src, o).RGBAAt(p.X, p.Y); got != red {
			t.Errorf("orientation %d: stored corner is not at %v", o, p)
		}
	}
}

// FuzzCreate looks for panics outside the recovered decoders' control, above
// all in the EXIF reader.
func FuzzCreate(f *testing.F) {
	f.Add([]byte("\xFF\xD8" + string(exif(binary.LittleEndian, "II", 6))))
	f.Add([]byte("II*\x00\xFF\xFF\xFF\xFF"))
	f.Fuzz(func(_ *testing.T, raw []byte) {
		orientation(raw, "jpeg")
		orientation(raw, "tiff")
		_, _ = Create(raw)
	})
}
