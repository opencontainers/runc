package libcontainer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencontainers/cgroups"
	"github.com/opencontainers/runc/internal/sys"
	"github.com/opencontainers/runc/libcontainer/configs"
	"golang.org/x/sys/unix"
)

type fakeCgroupManager struct {
	cgroups.Manager
	devices, unified string
	getAllPids       func() ([]int, error)
	freezer          []cgroups.FreezerState
}

func (m *fakeCgroupManager) Exists() bool {
	return cgroups.PathExists(m.devices)
}

func (m *fakeCgroupManager) Path(controller string) string {
	if controller == "devices" {
		return m.devices
	}
	return m.unified
}

func (m *fakeCgroupManager) Freeze(state cgroups.FreezerState) error {
	m.freezer = append(m.freezer, state)
	return nil
}

func (m *fakeCgroupManager) GetAllPids() ([]int, error) {
	return m.getAllPids()
}

func (m *fakeCgroupManager) GetFreezerState() (cgroups.FreezerState, error) {
	return cgroups.Thawed, nil
}

type fakeParentProcess struct {
	parentProcess
	signals []os.Signal
}

func (*fakeParentProcess) pid() int { return os.Getpid() }

func (p *fakeParentProcess) signal(s os.Signal) error {
	p.signals = append(p.signals, s)
	return nil
}

func newSignalTestContainer(t *testing.T, mgr cgroups.Manager, init *fakeParentProcess) *Container {
	t.Helper()
	st, err := sys.Stat(init.pid())
	if err != nil {
		t.Fatal(err)
	}
	return &Container{
		config:               &configs.Config{},
		cgroupManager:        mgr,
		initProcess:          init,
		initProcessStartTime: st.StartTime,
	}
}

func removeCgroup(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
}

// A self-referential symlink makes stat fail with ELOOP even as root.
func breakCgroupLookup(t *testing.T, dir string) {
	t.Helper()
	removeCgroup(t, dir)
	if err := os.Symlink(filepath.Base(dir), dir); err != nil {
		t.Fatal(err)
	}
}

func checkSignalError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("Signal(SIGKILL) = %v, want %v", err, want)
	}
	for _, other := range []error{ErrNotRunning, ErrCgroupNotExist} {
		if !errors.Is(want, other) && errors.Is(err, other) {
			t.Errorf("Signal(SIGKILL) = %v, must not match %v", err, other)
		}
	}
}

func TestContainerSignal(t *testing.T) {
	t.Run("GetAllPids", testSignalGetAllPids)
	t.Run("cgroup.kill", testSignalCgroupKill)
	t.Run("init", testSignalInit)
}

func testSignalGetAllPids(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*testing.T, string)
		readErr error
		exited  bool
		want    error
	}{
		{"removed with live init", removeCgroup, nil, false, ErrCgroupNotExist},
		{"removed with exited init", removeCgroup, nil, true, ErrNotRunning},
		{"removed during read", removeCgroup, unix.ENODEV, false, ErrCgroupNotExist},
		{"missing cgroup.procs", nil, nil, false, os.ErrNotExist},
		{"permission denied before removal", removeCgroup, unix.EACCES, false, unix.EACCES},
		{"stat failed after read", breakCgroupLookup, unix.ENODEV, false, unix.ENODEV},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mgr := &fakeCgroupManager{devices: dir}
			mgr.getAllPids = func() ([]int, error) {
				if tc.change != nil {
					tc.change(t, dir)
				}
				if tc.readErr != nil {
					return nil, &os.PathError{Op: "read", Path: filepath.Join(dir, cgroups.CgroupProcesses), Err: tc.readErr}
				}
				return cgroups.GetAllPids(dir)
			}
			init := new(fakeParentProcess)
			c := newSignalTestContainer(t, mgr, init)
			if tc.exited {
				c.initProcessStartTime++ // Simulate PID reuse.
			}
			checkSignalError(t, c.Signal(unix.SIGKILL), tc.want)
			if want := []cgroups.FreezerState{cgroups.Frozen, cgroups.Thawed}; !slices.Equal(mgr.freezer, want) {
				t.Errorf("freezer states = %v, want %v", mgr.freezer, want)
			}
			if len(init.signals) != 0 {
				t.Errorf("init signals = %v, want none", init.signals)
			}
		})
	}
}

func testSignalCgroupKill(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*testing.T, string)
		writeErr error
		hybrid   bool
		want     error
	}{
		{"missing cgroup.kill", nil, nil, false, nil},
		{"removed before write", removeCgroup, nil, false, ErrCgroupNotExist},
		{"removed during write", removeCgroup, unix.ENODEV, false, ErrCgroupNotExist},
		{"ENODEV while present", nil, unix.ENODEV, false, unix.ENODEV},
		{"permission denied before removal", removeCgroup, unix.EACCES, false, unix.EACCES},
		{"stat failed after write", breakCgroupLookup, unix.ENODEV, false, unix.ENODEV},
		{"stat failed after missing cgroup.kill", breakCgroupLookup, unix.ENOENT, false, nil},
		{"hybrid missing unified directory", removeCgroup, nil, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mgr := &fakeCgroupManager{devices: dir, unified: dir}
			if tc.hybrid {
				mgr.devices = t.TempDir()
			}
			var enumerated bool
			mgr.getAllPids = func() ([]int, error) {
				enumerated = true
				return nil, nil
			}
			orig := writeCgroupFile
			t.Cleanup(func() { writeCgroupFile = orig })
			writeCgroupFile = func(path, file, data string) error {
				if path != dir || file != "cgroup.kill" || data != "1" {
					t.Fatalf("writeCgroupFile(%q, %q, %q), want (%q, cgroup.kill, 1)", path, file, data, dir)
				}
				if tc.change != nil {
					tc.change(t, dir)
				}
				if tc.writeErr != nil {
					return &os.PathError{Op: "write", Path: filepath.Join(path, file), Err: tc.writeErr}
				}
				return orig(path, file, data)
			}
			init := new(fakeParentProcess)
			c := newSignalTestContainer(t, mgr, init)
			checkSignalError(t, c.Signal(unix.SIGKILL), tc.want)
			if len(init.signals) != 0 {
				t.Errorf("init signals = %v, want none", init.signals)
			}
			if want := tc.want == nil; enumerated != want {
				t.Errorf("GetAllPids called = %v, want %v", enumerated, want)
			}
			var want []cgroups.FreezerState
			if tc.want == nil {
				want = []cgroups.FreezerState{cgroups.Frozen, cgroups.Thawed}
			}
			if !slices.Equal(mgr.freezer, want) {
				t.Errorf("freezer states = %v, want %v", mgr.freezer, want)
			}
		})
	}
}

func testSignalInit(t *testing.T) {
	for _, tc := range []struct {
		name            string
		rootless        bool
		ns              configs.Namespaces
		wantEnumeration bool
	}{
		{
			name:            "rootless cgroups",
			rootless:        true,
			ns:              configs.Namespaces{{Type: configs.NEWPID, Path: "/proc/1/ns/pid"}},
			wantEnumeration: true,
		},
		{name: "private PID namespace", ns: configs.Namespaces{{Type: configs.NEWPID}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &fakeCgroupManager{devices: t.TempDir()}
			init := new(fakeParentProcess)
			c := newSignalTestContainer(t, mgr, init)
			var enumerated bool
			mgr.getAllPids = func() ([]int, error) {
				enumerated = true
				removeCgroup(t, mgr.devices)
				return cgroups.GetAllPids(mgr.devices)
			}
			c.config.RootlessCgroups = tc.rootless
			c.config.Namespaces = tc.ns
			checkSignalError(t, c.Signal(unix.SIGKILL), nil)
			if want := tc.wantEnumeration; enumerated != want {
				t.Errorf("GetAllPids called = %v, want %v", enumerated, want)
			}
			if want := []os.Signal{unix.SIGKILL}; !slices.Equal(init.signals, want) {
				t.Errorf("init signals = %v, want %v", init.signals, want)
			}
		})
	}
}
