package thumbnail

import "syscall"

// limitWorkerOS has the kernel refuse memory beyond twice the limit, in case
// one allocation is too large for the watcher in limitWorker to catch in time.
func limitWorkerOS() {
	const limit = 2 * maxWorkerMemory
	_ = syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: limit, Max: limit})
	_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{})
}
