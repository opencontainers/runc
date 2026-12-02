package system

import (
	"syscall"
)

// ClearRlimitNofileCache clears go runtime's nofile rlimit cache.
// Relies on go.dev/cl/588076.
//
// Note this also sets the process RLIMIT_NOFILE to lim, so to keep the
// limit unchanged, pass the current one (as returned by Getrlimit).
func ClearRlimitNofileCache(lim *syscall.Rlimit) {
	// Ignore the return values since we only need to clean the cache.
	_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, lim)
}
