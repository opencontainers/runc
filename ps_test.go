package main

import (
	"strings"
	"testing"
)

func TestFilterPsOutput(t *testing.T) {
	// Longer than the default buffer of bufio.Reader and bufio.Scanner.
	long := strings.Repeat("x", 200_000)

	testCases := []struct {
		name, in, out string
		pids          []int
		wantErr       bool
	}{
		{
			name: "filter",
			in: "UID   PID  PPID CMD\n" +
				"root    1     0 init\n" +
				"1000   20     1 " + long + "\n" +
				"root   21     1 sleep 1\n" +
				"\n" +
				"root   22    21 sh",
			pids: []int{21, 22},
			out: "UID   PID  PPID CMD\n" +
				"root   21     1 sleep 1\n" +
				"root   22    21 sh\n",
		},
		{
			name: "long line kept",
			in:   "PID CMD\n7 " + long + "\n8 sh\n",
			pids: []int{7},
			out:  "PID CMD\n7 " + long + "\n",
		},
		{
			name: "title only",
			in:   "  PID TTY\n",
			pids: []int{1},
			out:  "  PID TTY\n",
		},
		{name: "empty", in: "", wantErr: true},
		{name: "no PID column", in: "UID CMD\nroot sh\n", wantErr: true},
		{name: "bad pid", in: "UID PID\nroot sh\n", wantErr: true},
		{name: "short line", in: "UID PID\nroot\n", wantErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			err := filterPsOutput(&out, strings.NewReader(tc.in), tc.pids)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.out {
				t.Errorf("unexpected output: got %d bytes, want %d bytes", out.Len(), len(tc.out))
			}
		})
	}
}
