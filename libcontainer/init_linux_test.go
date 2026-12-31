package libcontainer

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/opencontainers/cgroups"
	"golang.org/x/sys/unix"
)

// fakeCgroupManager implements just the parts of cgroups.Manager that are
// used by signalAllProcesses.
type fakeCgroupManager struct {
	cgroups.Manager

	exists bool
	path   string
	pids   []int
	err    error

	freezer cgroups.FreezerState
}

func (m *fakeCgroupManager) Exists() bool { return m.exists }

func (m *fakeCgroupManager) Path(_ string) string { return m.path }

func (m *fakeCgroupManager) Freeze(state cgroups.FreezerState) error {
	m.freezer = state
	return nil
}

func (m *fakeCgroupManager) GetAllPids() ([]int, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.pids, nil
}

func TestSignalAllProcessesCgroupNotExist(t *testing.T) {
	m := &fakeCgroupManager{exists: false}
	if err := signalAllProcesses(m, unix.SIGKILL); !errors.Is(err, ErrCgroupNotExist) {
		t.Fatalf("expected ErrCgroupNotExist, got %v", err)
	}
}

// TestSignalAllProcessesCgroupRemovedInBetween simulates the race where the
// cgroup is removed (e.g. by systemd garbage collecting the transient scope
// as soon as the last process in it exits) after the Exists check but before
// GetAllPids.
func TestSignalAllProcessesCgroupRemovedInBetween(t *testing.T) {
	// The path does not exist, so writing cgroup.kill fails with ENOENT,
	// exactly like when the cgroup was removed concurrently.
	gone := filepath.Join(t.TempDir(), "cri-containerd-abc.scope")
	m := &fakeCgroupManager{
		exists: true,
		path:   gone,
		err:    &fs.PathError{Op: "lstat", Path: gone, Err: unix.ENOENT},
	}
	if err := signalAllProcesses(m, unix.SIGKILL); !errors.Is(err, ErrCgroupNotExist) {
		t.Fatalf("expected ErrCgroupNotExist, got %v", err)
	}
	if m.freezer != cgroups.Thawed {
		t.Fatalf("expected the cgroup to be thawed, got %q", m.freezer)
	}
}

// TestSignalAllProcessesCgroupRemovedDuringRead simulates the race where the
// cgroup is removed after cgroup.procs was opened but before it was read, in
// which case kernfs returns ENODEV rather than ENOENT.
func TestSignalAllProcessesCgroupRemovedDuringRead(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "cri-containerd-abc.scope")
	m := &fakeCgroupManager{
		exists: true,
		path:   gone,
		err:    &fs.PathError{Op: "read", Path: filepath.Join(gone, "cgroup.procs"), Err: unix.ENODEV},
	}
	if err := signalAllProcesses(m, unix.SIGKILL); !errors.Is(err, ErrCgroupNotExist) {
		t.Fatalf("expected ErrCgroupNotExist, got %v", err)
	}
	if m.freezer != cgroups.Thawed {
		t.Fatalf("expected the cgroup to be thawed, got %q", m.freezer)
	}
}

// TestSignalAllProcessesOtherError makes sure that errors which have nothing
// to do with a missing cgroup are passed through as is.
func TestSignalAllProcessesOtherError(t *testing.T) {
	permErr := &fs.PathError{Op: "open", Path: "/sys/fs/cgroup/x", Err: unix.EACCES}
	m := &fakeCgroupManager{exists: true, err: permErr}
	err := signalAllProcesses(m, unix.SIGKILL)
	if !errors.Is(err, permErr) {
		t.Fatalf("expected %v, got %v", permErr, err)
	}
	if errors.Is(err, ErrCgroupNotExist) {
		t.Fatal("unrelated error must not be reported as ErrCgroupNotExist")
	}
}

func TestSignalAllProcessesKillsPids(t *testing.T) {
	m := &fakeCgroupManager{
		exists: true,
		// A PID which cannot exist, so that kill fails with ESRCH,
		// which signalAllProcesses ignores.
		pids: []int{1 << 30},
	}
	if err := signalAllProcesses(m, unix.SIGKILL); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if m.freezer != cgroups.Thawed {
		t.Fatalf("expected the cgroup to be thawed, got %q", m.freezer)
	}
}
