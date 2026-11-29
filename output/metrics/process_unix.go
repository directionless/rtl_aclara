//go:build unix

package metrics

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// cpuSeconds returns the user and system CPU time this process has used.
func cpuSeconds() (float64, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	tv := func(t syscall.Timeval) float64 { return float64(t.Sec) + float64(t.Usec)/1e6 }
	return tv(ru.Utime) + tv(ru.Stime), true
}

// residentBytes returns the resident memory size. It reads /proc, so it
// only answers on Linux.
func residentBytes() (float64, bool) {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(b))
	if len(fields) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseFloat(fields[1], 64)
	if err != nil {
		return 0, false
	}
	return pages * float64(os.Getpagesize()), true
}

// openFileDescriptors counts this process's open file descriptors. It reads
// /proc, so it only answers on Linux.
func openFileDescriptors() (float64, bool) {
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, false
	}
	// Like client_golang, this counts the descriptor ReadDir had open on the
	// directory itself.
	return float64(len(fds)), true
}

// maxFileDescriptors returns the soft limit on open file descriptors.
func maxFileDescriptors() (float64, bool) {
	var rl syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rl); err != nil {
		return 0, false
	}
	return float64(rl.Cur), true
}
