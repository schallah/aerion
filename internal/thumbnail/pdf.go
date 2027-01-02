package thumbnail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"time"

	"github.com/gen2brain/folio/pdf"
)

// PDF pages are rendered in a child process: this same program, started with
// workerArg, reading the PDF from stdin and writing the preview to stdout. A
// PDF is far more complex than an image, and there is no way to stop a
// renderer that runs wild inside our own process. The child can be killed,
// its memory is limited, and all of it is given back when it ends.

const (
	workerArg = "--render-pdf-preview"

	// maxWorkerMemory is what the child may use before it gives up.
	maxWorkerMemory = 256 * 1024 * 1024

	maxWorkerOutput = 1024 * 1024

	// exitPassword is the child's exit code for ErrPassword.
	exitPassword = 10
)

// workerTimeout is how long rendering may take; ordinary pages need a few
// hundredths of a second. A variable for the tests.
var workerTimeout = 5 * time.Second

// executable finds this program. A variable for the tests.
var executable = os.Executable

// ErrWorker is returned when the child process could not be started. It says
// nothing about the PDF, so trying again later makes sense.
var ErrWorker = errors.New("thumbnail: cannot start PDF renderer")

// ErrPassword is returned for a PDF that needs a password to open. Files that
// only restrict printing or copying open without one and get a preview.
var ErrPassword = errors.New("thumbnail: PDF needs a password")

// RunWorker renders a PDF and exits if this process was started for that, and
// returns otherwise. main calls it before anything else, so the child never
// touches windows, settings or the database.
func RunWorker() {
	if len(os.Args) == 2 && os.Args[1] == workerArg {
		os.Exit(worker(os.Stdin, os.Stdout, renderFirstPage))
	}
}

func worker(in io.Reader, out io.Writer, render func([]byte) ([]byte, error)) int {
	limitWorker()
	raw, err := io.ReadAll(io.LimitReader(in, MaxInputBytes+1))
	if err != nil || len(raw) > MaxInputBytes {
		return 1
	}
	thumb, err := render(raw)
	if errors.Is(err, ErrPassword) {
		return exitPassword
	}
	if err != nil {
		return 1
	}
	if _, err := out.Write(thumb); err != nil {
		return 1
	}
	return 0
}

// limitWorker makes this process end itself when it takes too much time or
// memory. The time limit is a second line: normally the parent kills the
// child, but the parent may be gone.
func limitWorker() {
	runtime.GOMAXPROCS(2) // one to render, one to keep watch
	debug.SetMemoryLimit(maxWorkerMemory / 2)
	limitWorkerOS()

	time.AfterFunc(workerTimeout+time.Second, func() { os.Exit(1) })
	go func() {
		samples := []metrics.Sample{
			{Name: "/memory/classes/total:bytes"},
			{Name: "/memory/classes/heap/released:bytes"},
		}
		for {
			metrics.Read(samples)
			if samples[0].Value.Uint64()-samples[1].Value.Uint64() > maxWorkerMemory {
				os.Exit(1)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

// renderFirstPage draws the first page, directly at preview size.
func renderFirstPage(raw []byte) ([]byte, error) {
	doc, err := pdf.Load(raw, "")
	if errors.Is(err, pdf.ErrPassword) {
		return nil, ErrPassword
	}
	if err != nil {
		return nil, fmt.Errorf("thumbnail: open PDF: %w", err)
	}
	defer doc.Close()
	// The standard fonts are built in. Without this, missing CJK fonts would
	// be looked up among the fonts installed on this computer.
	doc.SetSystemFonts(false)

	page, err := doc.Page(0)
	if err != nil {
		return nil, fmt.Errorf("thumbnail: first page: %w", err)
	}
	const pointsPerInch = 72
	size := page.DeviceBounds(pointsPerInch)
	longest := float64(max(size.X1-size.X0, size.Y1-size.Y0))
	if !(longest > 0) { // also catches NaN
		return nil, ErrUnsupported
	}
	img, err := page.ImageDPI(pointsPerInch * maxEdge / longest)
	if err != nil {
		return nil, fmt.Errorf("thumbnail: render PDF: %w", err)
	}
	return encode(shrink(img))
}

// looksLikePDF checks for the PDF marker, which readers accept anywhere in
// the first kilobyte.
func looksLikePDF(raw []byte) bool {
	return bytes.Contains(raw[:min(len(raw), 1024)], []byte("%PDF-"))
}

// createFromPDF has a child process render the first page.
func createFromPDF(raw []byte) ([]byte, error) {
	exe, err := executable()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWorker, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()

	out := &limitedWriter{max: maxWorkerOutput}
	cmd := exec.CommandContext(ctx, exe, workerArg)
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWorker, err)
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil, errTimeout
	}
	if cmd.ProcessState.ExitCode() == exitPassword {
		return nil, ErrPassword
	}
	if err != nil {
		return nil, fmt.Errorf("thumbnail: PDF renderer: %w", err)
	}
	if out.buf.Len() == 0 {
		return nil, ErrUnsupported
	}
	return out.buf.Bytes(), nil
}

// limitedWriter refuses to grow beyond max. It does not embed the buffer,
// whose ReadFrom would bypass the limit.
type limitedWriter struct {
	buf bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		return 0, errors.New("thumbnail: output too large")
	}
	return w.buf.Write(p)
}
