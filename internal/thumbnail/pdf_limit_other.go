//go:build !linux

package thumbnail

// limitWorkerOS does nothing here: limitWorker's own watcher has to do.
func limitWorkerOS() {}
