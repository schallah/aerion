// Package thumbnail turns untrusted images and PDFs from mail attachments into
// small preview images.
//
// The input is whatever a sender chose to attach, so everything here is
// bounded: input size, pixel count, decoding time and the number of images
// decoded at once. Only pure Go decoders are used, and callers only ever get
// a freshly encoded small PNG or JPEG, never the original bytes.
package thumbnail

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // register the decoders for the formats we accept
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	// MaxInputBytes caps the encoded size of an image we try to decode.
	MaxInputBytes = 20 * 1024 * 1024

	// maxPixels caps the decoded size. It covers photos from common cameras
	// and phones. Decoding one at the limit briefly takes about 100 MB, in
	// the worst case (a progressive JPEG) about 600 MB.
	maxPixels = 32_000_000

	// maxEdge is the longer edge of the preview. The attachment list shows it
	// in a 40px square, cropped; this leaves enough for high-DPI screens.
	maxEdge = 160

	// maxDecodeTime stops files built to keep a decoder busy, such as a
	// progressive JPEG with a huge number of scans.
	maxDecodeTime = 10 * time.Second
)

// ErrUnsupported is returned for content that is not one of the accepted
// formats, whatever its name or declared type says.
var ErrUnsupported = errors.New("thumbnail: not a supported image")

// ErrTooLarge is returned for images over the size or pixel limit.
var ErrTooLarge = errors.New("thumbnail: image too large")

var errTimeout = errors.New("thumbnail: decoding took too long")

// decoding lets only one image be decoded at a time, so a message full of
// photos cannot multiply the memory needed.
var decoding sync.Mutex

// acceptedFormats are names as reported by image.DecodeConfig. Checked
// explicitly because other packages may register further decoders.
var acceptedFormats = map[string]bool{
	"jpeg": true,
	"png":  true,
	"gif":  true,
	"webp": true,
	"tiff": true,
}

var candidateExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".gif":  true,
	".webp": true,
	".tif":  true,
	".tiff": true,
	".pdf":  true,
}

// IsCandidate reports whether an attachment claims to be something we could
// preview. It only decides if looking at the content is worthwhile; Create
// trusts nothing but the content itself.
func IsCandidate(filename, contentType string) bool {
	switch strings.ToLower(contentType) {
	case "image/jpeg", "image/jpg", "image/pjpeg", "image/png", "image/gif", "image/webp", "image/tiff", "application/pdf":
		return true
	}
	return candidateExtensions[strings.ToLower(filepath.Ext(filename))]
}

// Create returns a small preview of an image or of the first page of a PDF,
// encoded as JPEG or, when the image has transparency, as PNG.
func Create(raw []byte) (thumb []byte, err error) {
	if len(raw) > MaxInputBytes {
		return nil, ErrTooLarge
	}

	decoding.Lock()
	defer decoding.Unlock()

	// The decoders return errors for broken files, but a bug in one of them
	// must not take the whole app down.
	defer func() {
		if r := recover(); r != nil {
			thumb, err = nil, fmt.Errorf("thumbnail: decoder panicked: %v", r)
		}
	}()

	deadline := time.Now().Add(maxDecodeTime)

	cfg, format, err := image.DecodeConfig(newDeadlineReader(raw, deadline))
	if err != nil {
		if looksLikePDF(raw) {
			return createFromPDF(raw)
		}
		return nil, fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	if !acceptedFormats[format] {
		return nil, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrUnsupported
	}
	// Compare by division: the product of two hostile dimensions can overflow.
	if cfg.Width > maxPixels/cfg.Height {
		return nil, ErrTooLarge
	}

	src, _, err := image.Decode(newDeadlineReader(raw, deadline))
	if err != nil {
		return nil, fmt.Errorf("thumbnail: decode %s: %w", format, err)
	}
	if src.Bounds().Empty() {
		return nil, ErrUnsupported
	}

	small := shrink(src)
	if format == "tiff" && faxInverted(raw) {
		invert(small)
	}
	return encode(orient(small, orientation(raw, format)))
}

// faxInverted reports whether the TIFF decoder returns this image with black
// and white swapped: as of x/image v0.45 it does so for fax compression
// (Group 3 and 4) when the file says that black is zero.
func faxInverted(raw []byte) bool {
	const (
		compressionTag = 259
		photometricTag = 262
		group3, group4 = 3, 4
		blackIsZero    = 1
	)
	c := tiffTag(raw, compressionTag)
	return (c == group3 || c == group4) && tiffTag(raw, photometricTag) == blackIsZero
}

func invert(img *image.RGBA) {
	for i := 0; i+3 < len(img.Pix); i += 4 {
		for j := i; j < i+3; j++ {
			img.Pix[j] = 255 - img.Pix[j]
		}
	}
}

// shrink scales the image so its longer edge is at most maxEdge. Smaller
// images keep their size.
func shrink(src image.Image) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if longest := max(w, h); longest > maxEdge {
		w = max(1, w*maxEdge/longest)
		h = max(1, h*maxEdge/longest)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst
}

func encode(img *image.RGBA) ([]byte, error) {
	var out bytes.Buffer
	if img.Opaque() {
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 80}); err != nil {
			return nil, fmt.Errorf("thumbnail: encode jpeg: %w", err)
		}
		return out.Bytes(), nil
	}
	if err := png.Encode(&out, img); err != nil {
		return nil, fmt.Errorf("thumbnail: encode png: %w", err)
	}
	return out.Bytes(), nil
}

// deadlineReader fails once the deadline has passed, which makes a decoder
// stop at its next read.
type deadlineReader struct {
	r        *bytes.Reader
	deadline time.Time
}

func newDeadlineReader(raw []byte, deadline time.Time) io.Reader {
	return &deadlineReader{r: bytes.NewReader(raw), deadline: deadline}
}

func (d *deadlineReader) Read(p []byte) (int, error) {
	if time.Now().After(d.deadline) {
		return 0, errTimeout
	}
	return d.r.Read(p)
}
