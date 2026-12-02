package sys

import (
	"syscall"
)

// ClearRlimitNofileCache clears go runtime's nofile rlimit cache, without
// changing the process RLIMIT_NOFILE. Relies on go.dev/cl/588076.
func ClearRlimitNofileCache() {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err == nil {
		// Ignore the error since we only need to clear the cache,
		// which Setrlimit does even if the syscall fails.
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
	}
}
