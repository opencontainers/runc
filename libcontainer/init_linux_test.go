package libcontainer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencontainers/cgroups"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"golang.org/x/sys/unix"
)

// fakeCgroupManager implements the parts of cgroups.Manager
// which are used by signalAllProcesses.
type fakeCgroupManager struct {
	cgroups.Manager
	// exists is what subsequent calls to Exists return
	// (the last element is used once the slice is exhausted).
	exists  []bool
	path    string // Returned by Path("").
	pids    []int  // Returned by GetAllPids.
	pidsErr error  // Returned by GetAllPids.
	freezer []cgroups.FreezerState
}

func (m *fakeCgroupManager) Exists() bool {
	ret := m.exists[0]
	if len(m.exists) > 1 {
		m.exists = m.exists[1:]
	}
	return ret
}

func (m *fakeCgroupManager) Path(string) string {
	return m.path
}

func (m *fakeCgroupManager) Freeze(state cgroups.FreezerState) error {
	m.freezer = append(m.freezer, state)
	return nil
}

func (m *fakeCgroupManager) GetAllPids() ([]int, error) {
	return m.pids, m.pidsErr
}

func TestSignalAllProcesses(t *testing.T) {
	var (
		present    = []bool{true}
		removed    = []bool{true, false}
		frozenThaw = []cgroups.FreezerState{cgroups.Frozen, cgroups.Thawed}
		procsErr   = func(err error) error {
			return &os.PathError{Op: "read", Path: "/sys/fs/cgroup/x/cgroup.procs", Err: err}
		}
	)

	// A cgroup directory with no cgroup.kill, as in kernel < v5.14.
	noKill := t.TempDir()
	// A cgroup directory which was removed.
	gone := filepath.Join(t.TempDir(), "gone")

	// Catch the warnings, as there should not be any.
	logs := new(logrustest.Hook)
	oldHooks := logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
	t.Cleanup(func() { logrus.StandardLogger().ReplaceHooks(oldHooks) })
	logrus.AddHook(logs)

	for _, tc := range []struct {
		name        string
		exists      []bool
		path        string
		pids        []int
		pidsErr     error
		wantErr     error
		wantFreezer []cgroups.FreezerState
	}{
		{
			name:    "no cgroup",
			exists:  []bool{false},
			path:    gone,
			wantErr: ErrCgroupNotExist,
		},
		{
			name:    "cgroup removed before cgroup.kill",
			exists:  removed,
			path:    gone,
			wantErr: ErrCgroupNotExist,
		},
		{
			name:        "no cgroup.kill",
			exists:      present,
			path:        noKill,
			wantFreezer: frozenThaw,
		},
		{
			name:        "cgroup v1",
			exists:      present,
			wantFreezer: frozenThaw,
		},
		{
			// A PID greater than the maximum possible pid_max,
			// so kill returns ESRCH, which is to be ignored.
			name:        "process is gone",
			exists:      present,
			pids:        []int{1 << 30},
			wantFreezer: frozenThaw,
		},
		{
			name:        "cgroup removed before GetAllPids",
			exists:      removed,
			pidsErr:     procsErr(unix.ENOENT),
			wantErr:     ErrCgroupNotExist,
			wantFreezer: frozenThaw,
		},
		{
			name:        "cgroup removed during GetAllPids",
			exists:      removed,
			pidsErr:     procsErr(unix.ENODEV),
			wantErr:     ErrCgroupNotExist,
			wantFreezer: frozenThaw,
		},
		{
			name:        "cgroup removed after cgroup.kill fallback",
			exists:      []bool{true, true, false},
			path:        noKill,
			pidsErr:     procsErr(unix.ENOENT),
			wantErr:     ErrCgroupNotExist,
			wantFreezer: frozenThaw,
		},
		{
			name:        "ENOENT with cgroup present",
			exists:      present,
			pidsErr:     procsErr(unix.ENOENT),
			wantErr:     unix.ENOENT,
			wantFreezer: frozenThaw,
		},
		{
			name:        "other error with cgroup removed",
			exists:      removed,
			pidsErr:     procsErr(unix.EACCES),
			wantErr:     unix.EACCES,
			wantFreezer: frozenThaw,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &fakeCgroupManager{
				exists:  slices.Clone(tc.exists),
				path:    tc.path,
				pids:    tc.pids,
				pidsErr: tc.pidsErr,
			}
			logs.Reset()
			err := signalAllProcesses(m, unix.SIGKILL)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("got error %v, want %v", err, tc.wantErr)
			}
			if !errors.Is(tc.wantErr, ErrCgroupNotExist) && errors.Is(err, ErrCgroupNotExist) {
				t.Errorf("got error %v, want no ErrCgroupNotExist", err)
			}
			if !slices.Equal(m.freezer, tc.wantFreezer) {
				t.Errorf("got freezer states %v, want %v", m.freezer, tc.wantFreezer)
			}
			for _, e := range logs.AllEntries() {
				t.Errorf("unexpected log entry: %s: %s", e.Level, e.Message)
			}
		})
	}
}
