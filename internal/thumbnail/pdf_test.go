package thumbnail

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"
)

// workerEnv makes the child process misbehave, to test that the parent copes.
const workerEnv = "AERION_TEST_PDF_WORKER"

// TestMain lets the test binary act as the PDF child process, as main does.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == workerArg {
		switch os.Getenv(workerEnv) {
		case "hang":
			os.Exit(worker(os.Stdin, os.Stdout, func([]byte) ([]byte, error) {
				for { //nolint:staticcheck // busy on purpose
				}
			}))
		case "memory":
			os.Exit(worker(os.Stdin, os.Stdout, func([]byte) ([]byte, error) {
				var kept [][]byte
				for {
					kept = append(kept, bytes.Repeat([]byte{1}, 1<<20))
					if len(kept) > 4096 {
						return []byte("the limit did not work"), nil
					}
				}
			}))
		case "one large allocation":
			os.Exit(worker(os.Stdin, os.Stdout, func([]byte) ([]byte, error) {
				return bytes.Repeat([]byte{1}, 4<<30)[:10], nil
			}))
		case "panic":
			os.Exit(worker(os.Stdin, os.Stdout, func([]byte) ([]byte, error) { panic("broken") }))
		case "output":
			os.Exit(worker(os.Stdin, os.Stdout, func([]byte) ([]byte, error) { return make([]byte, maxWorkerOutput+1), nil }))
		}
		RunWorker()
	}
	os.Exit(m.Run())
}

// buildPDF writes the objects, numbered from 1, as a PDF file.
func buildPDF(objects ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objects))
	for i, o := range objects {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, o := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return b.Bytes()
}

func stream(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

// twoPagePDF has an A4 page, red above and blue below, and an all blue one.
func twoPagePDF() []byte {
	return buildPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 595 842] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 5 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>",
		stream("", "0.8 0 0 rg 0 421 595 421 re f 0 0 0.8 rg 0 0 595 421 re f"),
		stream("", "0 0 0.8 rg 0 0 595 842 re f"),
	)
}

// onePagePDF has one page with the given size, contents and extra objects,
// which are numbered from 5 and available as resources.
func onePagePDF(mediaBox, contents, resources string, extra ...string) []byte {
	return buildPDF(append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox " + mediaBox + " /Contents 4 0 R /Resources << " + resources + " >> >>",
		stream("", contents),
	}, extra...)...)
}

func TestCreatePDF(t *testing.T) {
	plain := twoPagePDF()
	for name, raw := range map[string][]byte{
		"plain":                 plain,
		"junk before the start": append([]byte("\r\n\r\njunk\n"), plain...),
	} {
		t.Run(name, func(t *testing.T) {
			thumb, err := Create(raw)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			img, format := decodeThumb(t, thumb)
			size := img.Bounds().Size()
			if format != "jpeg" || size.Y != 160 || size.X < 112 || size.X > 114 {
				t.Errorf("got %s %v, want jpeg 113x160", format, size)
			}
			if !isColor(img.At(50, 30), red) || !isColor(img.At(50, 130), blue) {
				t.Error("preview does not show the first page")
			}
		})
	}
}

// TestCreatePDFStandardFont: text in a font that is not part of the file must
// show, without any access to the fonts of this computer.
func TestCreatePDFStandardFont(t *testing.T) {
	thumb, err := Create(onePagePDF("[0 0 200 200]", "BT /F 150 Tf 30 40 Td (H) Tj ET",
		"/Font << /F << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >>"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	img, _ := decodeThumb(t, thumb)
	dark := 0
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if r, _, _, _ := img.At(x, y).RGBA(); r>>8 < 80 {
				dark++
			}
		}
	}
	if corner, _, _, _ := img.At(2, 2).RGBA(); dark < 500 || corner>>8 < 200 {
		t.Errorf("%d dark pixels, corner %d, want black text on a white page", dark, corner>>8)
	}
}

func TestCreatePDFPassword(t *testing.T) {
	read := func(name string) []byte {
		raw, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := Create(read("password.pdf")); !errors.Is(err, ErrPassword) {
		t.Errorf("needs a password: err = %v, want ErrPassword", err)
	}
	// Opens without a password, only forbids copying and so on
	thumb, err := Create(read("no-copying.pdf"))
	if err != nil {
		t.Fatalf("only restricted: %v", err)
	}
	if img, _ := decodeThumb(t, thumb); !isColor(img.At(80, 80), red) {
		t.Error("only restricted: content is not decrypted")
	}
}

func TestCreatePDFBroken(t *testing.T) {
	for name, raw := range map[string][]byte{
		"only the marker": []byte("%PDF-1.7\n"),
		"garbage":         append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte{0xA5, 0x00, 0x3C}, 5000)...),
		"no pages":        buildPDF("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [] /Count 0 >>"),
	} {
		if _, err := Create(raw); err == nil {
			t.Errorf("%s: no error", name)
		} else if errors.Is(err, ErrWorker) || errors.Is(err, ErrPassword) {
			t.Errorf("%s: %v, want a broken file", name, err)
		}
	}
	if _, err := Create(append(twoPagePDF(), make([]byte, MaxInputBytes)...)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: err = %v, want ErrTooLarge", err)
	}
}

func setWorkerTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	before := workerTimeout
	workerTimeout = d
	t.Cleanup(func() { workerTimeout = before })
}

// TestPDFWorkerIsContained: whatever happens in the child process, the caller
// gets an error, and soon.
func TestPDFWorkerIsContained(t *testing.T) {
	for _, behavior := range []string{"hang", "memory", "one large allocation", "panic", "output"} {
		t.Run(behavior, func(t *testing.T) {
			if behavior == "hang" {
				setWorkerTimeout(t, 500*time.Millisecond)
			}
			t.Setenv(workerEnv, behavior)
			start := time.Now()
			_, err := Create(twoPagePDF())
			if err == nil {
				t.Fatal("no error")
			}
			if errors.Is(err, errTimeout) != (behavior == "hang") || errors.Is(err, ErrWorker) || errors.Is(err, ErrPassword) {
				t.Errorf("err = %v", err)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}

	// And the next one works again
	t.Setenv(workerEnv, "")
	if _, err := Create(twoPagePDF()); err != nil {
		t.Errorf("after the failures: %v", err)
	}
}

func TestPDFWorkerCannotStart(t *testing.T) {
	before := executable
	executable = func() (string, error) { return "/does/not/exist", nil }
	t.Cleanup(func() { executable = before })
	if _, err := Create(twoPagePDF()); !errors.Is(err, ErrWorker) {
		t.Errorf("err = %v, want ErrWorker", err)
	}
}

// TestCreateHostilePDF feeds small files that ask for a lot. Drawing them or
// giving up are both fine, as long as it ends in time.
func TestCreateHostilePDF(t *testing.T) {
	setWorkerTimeout(t, time.Second)

	// Each form draws the next one ten times: 10^9 rectangles
	var forms []string
	for i := range 9 {
		next := fmt.Sprintf("/Resources << /XObject << /X %d 0 R >> >>", 6+i)
		contents := strings.Repeat("/X Do ", 10)
		if i == 8 {
			next, contents = "", "0 0 100 100 re f"
		}
		forms = append(forms, stream("/Type /XObject /Subtype /Form /BBox [0 0 100 100] "+next, contents))
	}

	var bomb bytes.Buffer
	z := zlib.NewWriter(&bomb)
	zeros := make([]byte, 1<<20)
	for range 1024 {
		_, _ = z.Write(zeros)
	}
	_ = z.Close()
	imageOf := func(w, h int) string {
		return stream(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /BitsPerComponent 8 /ColorSpace /DeviceGray /Filter /FlateDecode", w, h), bomb.String())
	}

	for name, raw := range map[string][]byte{
		"nested forms":  onePagePDF("[0 0 100 100]", "/X Do", "/XObject << /X 5 0 R >>", forms...),
		"image bomb":    onePagePDF("[0 0 100 100]", "100 0 0 100 0 0 cm /X Do", "/XObject << /X 5 0 R >>", imageOf(32768, 32768)),
		"huge image":    onePagePDF("[0 0 100 100]", "100 0 0 100 0 0 cm /X Do", "/XObject << /X 5 0 R >>", imageOf(1<<30, 1<<30)),
		"huge page":     onePagePDF("[0 0 1e30 1e30]", "0 0 100 100 re f", ""),
		"flat page":     onePagePDF("[0 0 1000000 0.001]", "0 0 100 100 re f", ""),
		"endless pages": buildPDF("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [2 0 R] /Count 9 >>"),
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			thumb, err := Create(raw)
			t.Logf("%v, err = %v", time.Since(start).Round(time.Millisecond), err)
			if errors.Is(err, ErrWorker) {
				t.Error("child process did not start")
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %v", took)
			}
			if err == nil {
				if img, _ := decodeThumb(t, thumb); !img.Bounds().In(image.Rect(0, 0, maxEdge, maxEdge)) {
					t.Errorf("preview is %v", img.Bounds())
				}
			}
		})
	}
}
