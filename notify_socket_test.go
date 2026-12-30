package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestNotifyHost tests how runc reports container readiness to the host (usually systemd).
func TestNotifyHost(t *testing.T) {
	addr := net.UnixAddr{
		Name: t.TempDir() + "/testsocket",
		Net:  "unixgram",
	}

	server, err := net.ListenUnixgram("unixgram", &addr)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client, err := net.DialUnix("unixgram", nil, &addr)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// run notifyHost in a separate goroutine
	notifyHostChan := make(chan error)
	go func() {
		notifyHostChan <- notifyHost(client, []byte("READY=42"), 1337)
	}()

	// mock a host process listening for runc's notifications
	expectRead(t, server, "READY=42\n")
	expectRead(t, server, "MAINPID=1337\n")
	expectBarrier(t, server, notifyHostChan)
}

// TestReadyLine tests how the READY state is found in a container's notification.
func TestReadyLine(t *testing.T) {
	for _, tc := range []struct {
		msg, expected string
	}{
		{"READY=1", "READY=1"},
		{"READY=1\nSTATUS=started\n", "READY=1"},
		{"STATUS=started\nREADY=1\nMAINPID=1\n", "READY=1"},
		{"STATUS=started\nREADY=", "READY="},
		{"READY=1\nREADY=2\n", "READY=1"},
		// Not READY.
		{"", ""},
		{"STATUS=starting\n", ""},
		{"STATUS=READY=1\nNOTREADY=1\n", ""},
		{strings.Repeat("\n", 4096), ""},
	} {
		if line := readyLine([]byte(tc.msg)); string(line) != tc.expected {
			t.Errorf("readyLine(%q): expected %q, got %q", tc.msg, tc.expected, line)
		}
	}
}

// TestNotifySocketRun tests which of the container's datagrams are relayed to the host.
func TestNotifySocketRun(t *testing.T) {
	dir := t.TempDir()
	hostAddr := net.UnixAddr{Name: dir + "/host.sock", Net: "unixgram"}
	host, err := net.ListenUnixgram("unixgram", &hostAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	s := &notifySocket{host: hostAddr.Name, socketPath: dir + "/notify.sock"}
	if err := s.bindSocket(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	container, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: s.socketPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer container.Close()

	runChan := make(chan error)
	go func() {
		runChan <- s.run(os.Getpid())
	}()

	for _, msg := range []string{
		// Not READY, must be ignored.
		strings.Repeat("\n", 4096),
		"STATUS=starting\n",
		// Only the READY line must be relayed.
		"STATUS=started\nREADY=1\nMAINPID=1\n",
	} {
		if _, err := container.Write([]byte(msg)); err != nil {
			t.Fatal(err)
		}
	}

	expectRead(t, host, "READY=1\n")
	expectRead(t, host, "MAINPID="+strconv.Itoa(os.Getpid())+"\n")
	expectBarrier(t, host, runChan)
}

func expectRead(t *testing.T, r io.Reader, expected string) {
	var buf [1024]byte
	n, err := r.Read(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf[:n], []byte(expected)) {
		t.Fatalf("Expected to read '%s' but runc sent '%s' instead", expected, buf[:n])
	}
}

func expectBarrier(t *testing.T, conn *net.UnixConn, notifyHostChan <-chan error) {
	var msg, oob [1024]byte
	n, oobn, _, _, err := conn.ReadMsgUnix(msg[:], oob[:])
	if err != nil {
		t.Fatal("Failed to receive BARRIER message", err)
	}
	if !bytes.Equal(msg[:n], []byte("BARRIER=1")) {
		t.Fatalf("Expected to receive 'BARRIER=1' but got '%s' instead.", msg[:n])
	}

	fd := mustExtractFd(t, oob[:oobn])

	// Test whether notifyHost actually honors the barrier
	timer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-timer.C:
		// this is the expected case
		break
	case err := <-notifyHostChan:
		t.Fatalf("runc has terminated before barrier was lifted (err: %v)", err)
	}

	// Lift the barrier
	err = unix.Close(fd)
	if err != nil {
		t.Fatal(err)
	}

	// Expect notifyHost to terminate now
	err = <-notifyHostChan
	if err != nil {
		t.Fatal("notifyHost function returned with error", err)
	}
}

func mustExtractFd(t *testing.T, buf []byte) int {
	cmsgs, err := unix.ParseSocketControlMessage(buf)
	if err != nil {
		t.Fatal("Failed to parse control message", err)
	}

	fd := 0
	seenScmRights := false
	for _, cmsg := range cmsgs {
		if cmsg.Header.Type != unix.SCM_RIGHTS {
			continue
		}
		if seenScmRights {
			t.Fatal("Expected to see exactly one SCM_RIGHTS message, but got a second one")
		}
		seenScmRights = true
		fds, err := unix.ParseUnixRights(&cmsg)
		if err != nil {
			t.Fatal("Failed to parse SCM_RIGHTS message", err)
		}
		if len(fds) != 1 {
			t.Fatal("Expected to read exactly one file descriptor, but got", len(fds))
		}
		fd = fds[0]
	}
	if !seenScmRights {
		t.Fatal("Control messages didn't contain an SCM_RIGHTS message")
	}

	return fd
}
