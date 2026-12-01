package libcontainer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencontainers/runc/libcontainer/configs"

	"golang.org/x/sys/unix"
)

func TestCheckMountDestInProc(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc/sys",
			Source:      "/proc/sys",
			Device:      "bind",
			Flags:       unix.MS_BIND,
		},
	}
	dest := "/rootfs/proc/sys"
	err := checkProcMount("/rootfs", dest, m)
	if err == nil {
		t.Fatal("destination inside proc should return an error")
	}
}

func TestCheckProcMountOnProc(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc",
			Source:      "foo",
			Device:      "proc",
		},
	}
	dest := "/rootfs/proc/"
	err := checkProcMount("/rootfs", dest, m)
	if err != nil {
		t.Fatalf("procfs type mount on /proc should not return an error: %v", err)
	}
}

func TestCheckBindMountOnProc(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc",
			Source:      "/proc/self",
			Device:      "bind",
			Flags:       unix.MS_BIND,
		},
	}
	dest := "/rootfs/proc/"
	err := checkProcMount("/rootfs", dest, m)
	if err != nil {
		t.Fatalf("bind-mount of procfs on top of /proc should not return an error (for now): %v", err)
	}
}

func TestCheckTrickyMountOnProc(t *testing.T) {
	// Make a non-bind mount that looks like a bit like a bind-mount.
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc",
			Source:      "/proc",
			Device:      "overlay",
			Data:        "lowerdir=/tmp/fakeproc,upperdir=/tmp/fakeproc2,workdir=/tmp/work",
		},
	}
	dest := "/rootfs/proc/"
	err := checkProcMount("/rootfs", dest, m)
	if err == nil {
		t.Fatalf("dodgy overlayfs mount on top of /proc should return an error")
	}
}

func TestCheckTrickyBindMountOnProc(t *testing.T) {
	// Make a bind mount that looks like it might be a procfs mount.
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc",
			Source:      "/sys",
			Device:      "proc",
			Flags:       unix.MS_BIND,
		},
	}
	dest := "/rootfs/proc/"
	err := checkProcMount("/rootfs", dest, m)
	if err == nil {
		t.Fatalf("dodgy bind-mount on top of /proc should return an error")
	}
}

func TestCheckMountDestInSys(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/sys/fs/cgroup",
			Source:      "tmpfs",
			Device:      "tmpfs",
		},
	}
	dest := "/rootfs//sys/fs/cgroup"
	err := checkProcMount("/rootfs", dest, m)
	if err != nil {
		t.Fatalf("destination inside /sys should not return an error: %v", err)
	}
}

func TestCheckMountDestFalsePositive(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/sysfiles/fs/cgroup",
			Source:      "tmpfs",
			Device:      "tmpfs",
		},
	}
	dest := "/rootfs/sysfiles/fs/cgroup"
	err := checkProcMount("/rootfs", dest, m)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckMountDestNsLastPid(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc/sys/kernel/ns_last_pid",
			Source:      "lxcfs",
			Device:      "fuse.lxcfs",
		},
	}
	dest := "/rootfs/proc/sys/kernel/ns_last_pid"
	err := checkProcMount("/rootfs", dest, m)
	if err != nil {
		t.Fatalf("/proc/sys/kernel/ns_last_pid should not return an error: %v", err)
	}
}

func TestCheckCryptoFipsEnabled(t *testing.T) {
	m := mountEntry{
		Mount: &configs.Mount{
			Destination: "/proc/sys/crypto/fips_enabled",
			Source:      "tmpfs",
			Device:      "tmpfs",
		},
	}
	dest := "/rootfs/proc/sys/crypto/fips_enabled"
	err := checkProcMount("/rootfs", dest, m)
	if err != nil {
		t.Fatalf("/proc/sys/crypto/fips_enabled should not return an error: %v", err)
	}
}

func TestNeedsSetupDev(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/dev",
				Destination: "/dev",
			},
		},
	}
	if needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be false, got true")
	}
}

func TestNeedsSetupDevStrangeSource(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/devx",
				Destination: "/dev",
			},
		},
	}
	if needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be false, got true")
	}
}

func TestNeedsSetupDevStrangeDest(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/dev",
				Destination: "/devx",
			},
		},
	}
	if !needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be true, got false")
	}
}

func TestNeedsSetupDevStrangeSourceDest(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/devx",
				Destination: "/devx",
			},
		},
	}
	if !needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be true, got false")
	}
}

func testCopyDir(t *testing.T, src, dst string) error {
	t.Helper()
	srcDir, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer srcDir.Close()
	dstDir, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer dstDir.Close()
	return copyDir(srcDir, dstDir)
}

func TestCopyDir(t *testing.T) {
	src, dst, outside := t.TempDir(), t.TempDir(), t.TempDir()

	// Modes are set explicitly so that they do not depend on umask.
	if err := os.MkdirAll(filepath.Join(src, "dir/subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(filepath.Join(src, "dir"), unix.S_ISVTX|0o777); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(filepath.Join(src, "dir/subdir"), 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "dir/file"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(filepath.Join(src, "dir/file"), unix.S_ISUID|0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(src, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(filepath.Join(src, "fifo"), 0o622); err != nil {
		t.Fatal(err)
	}
	// Symlinks must be copied as they are, and never be followed.
	if err := os.WriteFile(filepath.Join(outside, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/target", filepath.Join(src, "dir/badlink")); err != nil {
		t.Fatal(err)
	}

	if err := testCopyDir(t, src, dst); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"dir", "dir/subdir", "dir/file", "fifo", "dirlink", "dir/badlink"} {
		var want, got unix.Stat_t
		if err := unix.Lstat(filepath.Join(src, name), &want); err != nil {
			t.Fatal(err)
		}
		if err := unix.Lstat(filepath.Join(dst, name), &got); err != nil {
			t.Fatal(err)
		}
		if got.Mode != want.Mode || got.Uid != want.Uid || got.Gid != want.Gid {
			t.Errorf("%s: got mode %#o uid %d gid %d, want mode %#o uid %d gid %d",
				name, got.Mode, got.Uid, got.Gid, want.Mode, want.Uid, want.Gid)
		}
		if want.Mode&unix.S_IFMT != unix.S_IFLNK {
			continue
		}
		wantTarget, err := os.Readlink(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		gotTarget, err := os.Readlink(filepath.Join(dst, name))
		if err != nil {
			t.Fatal(err)
		}
		if gotTarget != wantTarget {
			t.Errorf("%s: got symlink to %q, want %q", name, gotTarget, wantTarget)
		}
	}
	data, err := os.ReadFile(filepath.Join(dst, "dir/file"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "data" {
		t.Errorf("dir/file: got content %q, want %q", data, "data")
	}
}

// A directory that is modified while it is being listed can return the same
// name twice, as a symlink the first time and as something else the second.
// Emulate that by having the symlink in the destination before the copy.
func TestCopyDirDestinationSymlink(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mkSrc func(path string) error
	}{
		{"file", func(path string) error { return os.WriteFile(path, []byte("container"), 0o644) }},
		{"dir", func(path string) error { return os.MkdirAll(filepath.Join(path, "subdir"), 0o755) }},
		{"fifo", func(path string) error { return unix.Mkfifo(path, 0o644) }},
		{"symlink", func(path string) error { return os.Symlink("elsewhere", path) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst, outside := t.TempDir(), t.TempDir(), t.TempDir()

			hostFile := filepath.Join(outside, "file")
			if err := os.WriteFile(hostFile, []byte("host"), 0o600); err != nil {
				t.Fatal(err)
			}
			target := hostFile
			if tc.name == "dir" {
				target = outside
			}
			if err := os.Symlink(target, filepath.Join(dst, "entry")); err != nil {
				t.Fatal(err)
			}
			if err := tc.mkSrc(filepath.Join(src, "entry")); err != nil {
				t.Fatal(err)
			}

			if err := testCopyDir(t, src, dst); !errors.Is(err, os.ErrExist) {
				t.Errorf("got error %v, want %v", err, os.ErrExist)
			}

			fi, err := os.Stat(hostFile)
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Errorf("mode of the symlink target was changed to %#o", perm)
			}
			data, err := os.ReadFile(hostFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != "host" {
				t.Errorf("symlink target was overwritten with %q", data)
			}
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Errorf("copy created files outside of the destination: %v", entries)
			}
		})
	}
}
