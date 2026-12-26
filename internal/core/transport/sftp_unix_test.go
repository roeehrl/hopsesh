//go:build !windows

package transport

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A closed SFTP session leaves no finished ssh behind: hopsesh serve opens one per machine
// every few minutes for as long as it runs.
func TestCloseSFTPLeavesNoFinishedProcess(t *testing.T) {
	server := ""
	for _, p := range []string{"/usr/libexec/sftp-server", "/usr/lib/openssh/sftp-server", "/usr/libexec/openssh/sftp-server", "/usr/lib/ssh/sftp-server"} {
		if _, err := os.Stat(p); err == nil {
			server = p
			break
		}
	}
	if server == "" {
		t.Skip("no sftp-server here")
	}
	fake := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec "+server+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := (&Conn{Dest: "studio", sshBinary: fake}).OpenSFTP(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	pid := r.cmd.Process.Pid
	_ = r.Close()
	_ = r.Close() // closing twice is harmless
	// Signal 0 reaches a finished process until its parent waited for it.
	for deadline := time.Now().Add(20 * time.Second); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("ssh (pid %d) is still there after Close", pid)
		}
	}
}
