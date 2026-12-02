package libcontainer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLookPath(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{empty, bin, filepath.Join(bin, "subdir")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, mode := range map[string]os.FileMode{"prog": 0o755, "data": 0o644} {
		if err := os.WriteFile(filepath.Join(bin, name), nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(bin)

	const (
		long    = time.Hour
		expired = -time.Second
	)
	// PATH of n empty directories, followed by bin.
	manyDirs := func(n int) string {
		return strings.Repeat(empty+":", n) + bin
	}

	tests := []struct {
		path, file string
		timeout    time.Duration
		want       string
		wantErr    error
	}{
		{path: bin, file: "prog", timeout: long, want: filepath.Join(bin, "prog")},
		{path: empty + ":" + bin, file: "prog", timeout: long, want: filepath.Join(bin, "prog")},
		{path: empty + ":" + bin, file: "data", timeout: long, wantErr: exec.ErrNotFound},
		{path: empty + ":" + bin, file: "subdir", timeout: long, wantErr: exec.ErrNotFound},
		{path: empty + ":" + bin, file: "nope", timeout: long, wantErr: exec.ErrNotFound},
		{path: "", file: "prog", timeout: long, wantErr: exec.ErrNotFound},
		// Relative PATH elements.
		{path: empty + "::" + bin, file: "prog", timeout: long, wantErr: exec.ErrDot},
		{path: "../bin:" + bin, file: "prog", timeout: long, wantErr: exec.ErrDot},
		{path: ".:" + bin, file: "nope", timeout: long, wantErr: exec.ErrNotFound},
		// PATH is not used for a name with a slash.
		{path: empty, file: "./prog", timeout: long, want: "./prog"},
		{path: empty, file: filepath.Join(bin, "prog"), timeout: expired, want: filepath.Join(bin, "prog")},
		{path: bin, file: "./nope", timeout: long, wantErr: os.ErrNotExist},
		// The time is up: only the first PATH element is checked.
		{path: bin + ":" + empty, file: "prog", timeout: expired, want: filepath.Join(bin, "prog")},
		{path: empty + ":" + bin, file: "prog", timeout: expired, wantErr: errLookPathTimeout},
		// Only the first maxPathDirs elements are checked.
		{path: manyDirs(maxPathDirs - 1), file: "prog", timeout: long, want: filepath.Join(bin, "prog")},
		{path: manyDirs(maxPathDirs), file: "prog", timeout: long, wantErr: exec.ErrNotFound},
	}

	for _, tc := range tests {
		t.Setenv("PATH", tc.path)
		got, err := lookPath(tc.file, tc.timeout)
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("lookPath(%q) with PATH=%q: want error %v, got %v", tc.file, tc.path, tc.wantErr, err)
			continue
		}
		if got != tc.want {
			t.Errorf("lookPath(%q) with PATH=%q: want %q, got %q", tc.file, tc.path, tc.want, got)
		}
		// When neither limit is hit, the result is that of exec.LookPath.
		if tc.timeout != long || strings.Count(tc.path, ":") >= maxPathDirs {
			continue
		}
		wantPath, wantErr := exec.LookPath(tc.file)
		if wantErr != nil {
			wantPath = ""
		}
		if got != wantPath || (err == nil) != (wantErr == nil) || (err != nil && err.Error() != wantErr.Error()) {
			t.Errorf("lookPath(%q) with PATH=%q: got (%q, %v), exec.LookPath gives (%q, %v)",
				tc.file, tc.path, got, err, wantPath, wantErr)
		}
	}
}
