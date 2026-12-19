//go:build !windows

package host

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A process holding a flock is found as the holder, and named.
func TestLockHoldersAndNames(t *testing.T) {
	p := filepath.Join(t.TempDir(), "thread.lock")
	cmd := exec.Command("perl", "-e", `use Fcntl qw(:flock); open(my $f, ">", $ARGV[0]) or die; flock($f, LOCK_EX) or die; print "locked\n"; $| = 1; sleep 30`, p)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip("perl is not available")
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if line, _ := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "locked") {
		t.Fatal("the lock was not taken")
	}
	ctx := context.Background()
	var l localLocks
	if st, _ := l.Probe(ctx, []string{p}); st[p] != agent.LockHeld {
		t.Fatal("probe should see the lock")
	}
	h, err := l.Holders(ctx, []string{p})
	if err != nil {
		t.Fatal(err)
	}
	if len(h[p]) != 1 || h[p][0] != cmd.Process.Pid {
		t.Fatalf("holders %v, want %d", h, cmd.Process.Pid)
	}
	names, err := localProcs{}.Names(ctx, h[p])
	if err != nil || names[cmd.Process.Pid] != "perl" {
		t.Fatalf("names %v %v", names, err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	time.Sleep(100 * time.Millisecond)
	if h, _ := l.Holders(ctx, []string{p}); len(h[p]) != 0 {
		t.Fatalf("a released lock has no holders: %v", h)
	}
}

// Openers finds the process holding a flock without a probe of its own: a file nobody
// has open, and a missing one, are left out.
func TestLockOpeners(t *testing.T) {
	dir := t.TempDir()
	p, idle, missing := filepath.Join(dir, "held.lock"), filepath.Join(dir, "idle.lock"), filepath.Join(dir, "missing.lock")
	if err := os.WriteFile(idle, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("perl", "-e", `use Fcntl qw(:flock); open(my $f, ">", $ARGV[0]) or die; flock($f, LOCK_EX) or die; print "locked\n"; $| = 1; sleep 30`, p)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip("perl is not available")
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if line, _ := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "locked") {
		t.Fatal("the lock was not taken")
	}
	var l agent.Locks = localLocks{}
	o, ok := l.(agent.LockOpeners)
	if !ok {
		t.Fatal("this machine's locks name no openers")
	}
	got, err := o.Openers(context.Background(), []string{p, idle, missing})
	if errors.Is(err, agent.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[p]) != 1 || got[p][0] != cmd.Process.Pid {
		t.Fatalf("openers %v, want %s held by %d", got, p, cmd.Process.Pid)
	}
}

func TestParseProcLocks(t *testing.T) {
	in := "1: FLOCK  ADVISORY  WRITE 4242 08:02:131 0 EOF\n1: -> FLOCK  ADVISORY  WRITE 5555 08:02:131 0 EOF\n2: POSIX  ADVISORY  READ 7 00:15:99 0 EOF\n"
	got := parseProcLocks(bufio.NewScanner(strings.NewReader(in)), 131)
	if len(got) != 1 || got[0] != 4242 {
		t.Fatalf("got %v", got)
	}
}

func TestParseLsofWritePIDs(t *testing.T) {
	in := strings.Join([]string{
		"p2870",
		"au",
		"p84016",
		"ar",
		"p9999",
		"aw",
		"p1234",
		"aw",
	}, "\n")
	got := parseLsofWritePIDs(in)
	if len(got) != 3 || got[0] != 2870 || got[1] != 9999 || got[2] != 1234 {
		t.Fatalf("got %v, want [2870 9999 1234]", got)
	}
}

func TestParseLsofOpeners(t *testing.T) {
	pathByReal := map[string]string{
		"/private/var/tmp/a.lock": "/var/tmp/a.lock",
		"/var/tmp/a.lock":         "/var/tmp/a.lock",
		"/tmp/b.lock":             "/tmp/b.lock",
		"/tmp/c.lock":             "/tmp/c.lock",
	}
	in := strings.Join([]string{
		"p101",
		"au",
		"n/private/var/tmp/a.lock",
		"au",
		"n/private/var/tmp/a.lock",
		"ar",
		"n/tmp/b.lock",
		"p202",
		"aw",
		"n/tmp/b.lock",
		"ar",
		"n/tmp/c.lock",
		"p303",
		"aw",
		"n/tmp/unknown.lock",
	}, "\n")
	got := parseLsofOpeners(in, pathByReal)
	if len(got) != 2 {
		t.Fatalf("got %v, want 2 held files", got)
	}
	if len(got["/var/tmp/a.lock"]) != 1 || got["/var/tmp/a.lock"][0] != 101 {
		t.Fatalf("a.lock: got %v, want [101]", got["/var/tmp/a.lock"])
	}
	if len(got["/tmp/b.lock"]) != 1 || got["/tmp/b.lock"][0] != 202 {
		t.Fatalf("b.lock: got %v, want [202]", got["/tmp/b.lock"])
	}
}

func TestLockOpenersIgnoresReadOnlyWatcherFD(t *testing.T) {
	dir := t.TempDir()
	watched := filepath.Join(dir, "watched.lock")
	f, err := os.Create(watched)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	// Another process holding only a read-only descriptor (no write/flock) must not
	// be reported as an active session lock holder on macOS lsof.
	cmd := exec.Command("perl", "-e", `open(my $f, "<", $ARGV[0]) or die; print "opened\n"; $| = 1; sleep 30`, watched)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip("perl is not available")
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if line, _ := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "opened") {
		t.Fatal("failed to open read-only descriptor")
	}
	var l agent.Locks = localLocks{}
	o, ok := l.(agent.LockOpeners)
	if !ok {
		t.Fatal("this machine's locks name no openers")
	}
	got, err := o.Openers(context.Background(), []string{watched})
	if errors.Is(err, agent.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("read-only descriptor reported as opener: %v", got)
	}
}
