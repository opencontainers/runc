package sys

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/cyphar/filepath-securejoin/pathrs-lite"
	"github.com/cyphar/filepath-securejoin/pathrs-lite/procfs"
)

func procfsOpenRoot(proc *procfs.Handle, subpath string, flags int) (*os.File, error) {
	handle, err := proc.OpenRoot(subpath)
	if err != nil {
		return nil, err
	}
	defer handle.Close()

	return pathrs.Reopen(handle, flags)
}

// sysctlPath converts a sysctl name to its path relative to /proc/sys.
func sysctlPath(key string) string {
	return strings.ReplaceAll(key, ".", "/")
}

// sysctlPriority tells when a sysctl has to be written relative to the other
// ones (lower values first).
//
// The order matters because writing some of the network sysctls makes the
// kernel modify other sysctls as a side effect:
//
//   - a change of net.ipv4.ip_forward (which is the same setting as
//     net.ipv4.conf.all.forwarding) resets net.ipv4.conf.all.accept_redirects,
//     and overwrites the forwarding setting of "default" and of every device;
//   - a write to some of net.ipv6.conf.all.* (disable_ipv6, forwarding,
//     addr_gen_mode, ...) overwrites the same setting of "default" and of
//     every device.
//
// So, the sysctls are written from the least to the most specific one, so
// that an explicitly requested value is not undone by a side effect of
// writing another one.
func sysctlPriority(key string) int {
	keyPath := sysctlPath(key)
	switch {
	case keyPath == "net/ipv4/ip_forward",
		keyPath == "net/ipv4/conf/all/forwarding":
		return 0
	case strings.HasPrefix(keyPath, "net/ipv4/conf/all/"),
		strings.HasPrefix(keyPath, "net/ipv6/conf/all/"):
		return 1
	case strings.HasPrefix(keyPath, "net/ipv4/conf/default/"),
		strings.HasPrefix(keyPath, "net/ipv6/conf/default/"):
		return 2
	}
	return 3
}

// sortedSysctlKeys returns the names of the given sysctls in the order they
// have to be written in. Unlike that of a map iteration, this order is always
// the same, so the same config always gives the same result.
func sortedSysctlKeys(sysctls map[string]string) []string {
	return slices.SortedFunc(maps.Keys(sysctls), func(a, b string) int {
		return cmp.Or(
			cmp.Compare(sysctlPriority(a), sysctlPriority(b)),
			cmp.Compare(a, b),
		)
	})
}

// WriteSysctls sets the given sysctls to the requested values.
//
// The sysctls are written in a fixed order, see [sysctlPriority].
func WriteSysctls(sysctls map[string]string) error {
	return writeSysctls(sysctls, false)
}

// WriteExistingSysctls is like WriteSysctls, except that a sysctl which does
// not exist is skipped rather than treated as an error.
func WriteExistingSysctls(sysctls map[string]string) error {
	return writeSysctls(sysctls, true)
}

func writeSysctls(sysctls map[string]string, skipMissing bool) error {
	// We are going to write multiple sysctls, which require writing to an
	// unmasked procfs which is not going to be cached. To avoid creating a new
	// procfs instance for each one, just allocate one handle for all of them.
	proc, err := procfs.OpenUnsafeProcRoot()
	if err != nil {
		return err
	}
	defer proc.Close()

	for _, key := range sortedSysctlKeys(sysctls) {
		value := sysctls[key]

		sysctlFile, err := procfsOpenRoot(proc, "sys/"+sysctlPath(key), unix.O_WRONLY|unix.O_TRUNC|unix.O_CLOEXEC)
		if skipMissing && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("open sysctl %s file: %w", key, err)
		}
		defer sysctlFile.Close()

		_, err = sysctlFile.WriteString(value)
		if err != nil {
			return fmt.Errorf("failed to write sysctl %s = %q: %w", key, value, err)
		}
	}
	return nil
}
