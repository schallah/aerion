package thumbnail

import (
	"bytes"
	"encoding/binary"
	"image"
)

// orientationTag is the TIFF/EXIF tag that says how to turn the stored image
// for display. Phones store portrait photos sideways and rely on it.
const orientationTag = 0x0112

// orientation returns the EXIF orientation (1-8), or 1 (as stored) when there
// is none or it cannot be read.
func orientation(raw []byte, format string) int {
	switch format {
	case "jpeg":
		return tiffOrientation(exifData(raw))
	case "tiff":
		return tiffOrientation(raw)
	}
	return 1
}

// exifData returns the TIFF structure inside a JPEG's EXIF segment, or nil.
func exifData(raw []byte) []byte {
	pos := 2 // after the start-of-image marker
	for pos+4 <= len(raw) && raw[pos] == 0xFF {
		marker := raw[pos+1]
		if marker == 0xFF { // fill byte
			pos++
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // image data or end: no EXIF
			return nil
		}
		end := pos + 2 + int(binary.BigEndian.Uint16(raw[pos+2:]))
		if end < pos+4 || end > len(raw) {
			return nil
		}
		if marker == 0xE1 {
			if data, ok := bytes.CutPrefix(raw[pos+4:end], []byte("Exif\x00\x00")); ok {
				return data
			}
		}
		pos = end
	}
	return nil
}

// tiffOrientation reads the orientation from a TIFF structure.
func tiffOrientation(b []byte) int {
	if o := tiffTag(b, orientationTag); o >= 1 && o <= 8 {
		return int(o)
	}
	return 1
}

// tiffTag returns the value of a 16-bit tag in the first directory of a TIFF
// structure, or 0 if it is missing.
func tiffTag(b []byte, tag uint16) uint16 {
	if len(b) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(b[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}

	offset := int64(order.Uint32(b[4:]))
	if offset+2 > int64(len(b)) {
		return 0
	}
	count := int(order.Uint16(b[offset:]))
	entries := b[offset+2:]
	for i := 0; i < count && len(entries) >= 12; i++ {
		if order.Uint16(entries) == tag {
			return order.Uint16(entries[8:])
		}
		entries = entries[12:]
	}
	return 0
}

// orient turns and mirrors the image as the EXIF orientation asks for.
func orient(src *image.RGBA, orientation int) *image.RGBA {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if orientation >= 5 {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			var sx, sy int
			switch orientation {
			case 2: // mirrored
				sx, sy = w-1-x, y
			case 3: // upside down
				sx, sy = w-1-x, h-1-y
			case 4: // upside down, mirrored
				sx, sy = x, h-1-y
			case 5: // on its side, mirrored
				sx, sy = y, x
			case 6: // needs a quarter turn clockwise
				sx, sy = y, h-1-x
			case 7: // on its other side, mirrored
				sx, sy = w-1-y, h-1-x
			case 8: // needs a quarter turn counterclockwise
				sx, sy = w-1-y, x
			}
			dst.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return dst
}
