package agent

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"time"
)

// Host is a module's only way to reach a machine: this one, or another over SSH. The core
// confines it to the module's Spec: writes only under its roots (and journaled for undo),
// no reads of its Secrets, and only its Binaries run.
type Host interface {
	Facts() Facts
	FS() FS
	Exec() Exec
	Path() Path
	Locks() Locks
	Procs() Procs
	Log() *slog.Logger
}

// Facts is what the core learned about a machine in one probe.
type Facts struct {
	DesktopProtocols map[string]bool `json:"desktopProtocols,omitempty"`
	Machine          string          `json:"machine"` // the name hopsesh knows it by
	Local            bool            `json:"local"`   // this machine
	OS               string          `json:"os"`      // darwin | linux | windows
	Arch             string          `json:"arch"`
	Home             string          `json:"home"`
	// Env holds the variables the module's Spec declares (Roots[].Env, LoginEnv),
	// with pinned profile roots applied ("" when unset).
	Env map[string]string `json:"env"`
	// UserEnv preserves the declared machine environment before profile scoping.
	// Nil means Env has not been scoped. Detection can distinguish a user's
	// explicit config override from a root injected for a pinned profile.
	UserEnv map[string]string `json:"userEnv,omitempty"`
	// Binaries are the module's Spec binaries as found there.
	Binaries map[string]BinaryFact `json:"binaries"`
}

// BinaryFact is a binary found on a machine.
type BinaryFact struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"` // first line of VersionArgs output
}

// FS is a machine's filesystem, with that machine's absolute paths.
type FS interface {
	Stat(p string) (fs.FileInfo, error)
	ReadDir(p string) ([]fs.FileInfo, error)
	Open(p string) (File, error)
	// RealPath resolves symbolic links (agents key sessions by the real working directory).
	RealPath(p string) (string, error)
	// ReadFile reads a whole file, failing if it is larger than limit bytes.
	ReadFile(p string, limit int64) ([]byte, error)
	// WriteFile replaces a file atomically, creating parent folders. Journaled.
	WriteFile(p string, b []byte, perm fs.FileMode) error
	// Append adds bytes at the end of a file, creating it (and parent folders) when it does
	// not exist. Journaled: undo takes out these bytes, and refuses while anything follows
	// them unless they are Standalone.
	Append(p string, b []byte, o AppendOptions) error
	// Rename moves a file within the module's roots. Journaled.
	Rename(from, to string) error
}

// AppendOptions control FS.Append.
type AppendOptions struct {
	NewLine   bool // start on a new line if the file does not end with one
	KeepMtime bool // restore the modification time (marks must not look like activity)
	// Standalone: nothing written after these bytes builds on them (a title record, a
	// line in an index every session shares), so undo takes them out from between later
	// lines. Otherwise (a session's new turns) later lines continue from them, and undo
	// counts them as the file being used since.
	Standalone bool
}

// File is an open file with random access.
type File interface {
	io.Reader
	io.ReaderAt
	io.Closer
	Stat() (fs.FileInfo, error)
}

// Exec runs the module's Spec binaries on the machine.
type Exec interface {
	Run(ctx context.Context, argv []string, o RunOptions) (Result, error)
}

// RunOptions control Exec.Run.
type RunOptions struct {
	Dir string
	Env []string // extra KEY=value pairs
	// Unset are variables removed from the program's environment (a cloud driver's
	// Cloud.Unset).
	Unset []string
	Stdin []byte
	// HoldStdin keeps standard input open this long after Stdin is written (or until the
	// program exits, or its output contains StdinUntil), for programs that stop at the end
	// of their input before answering it.
	HoldStdin  time.Duration
	StdinUntil []byte
	// StdinReply receives complete output lines and may send the next protocol input.
	// Returning done closes stdin. It must not block or retain the supplied line.
	StdinReply func([]byte) (input []byte, done bool)
	Timeout    time.Duration
}

// Result is a finished command. A non-zero exit is not an error.
type Result struct {
	Stdout []byte
	Stderr []byte
	Code   int
}

// Path manipulates paths in the machine's own form (a Windows machine seen from a Mac
// uses backslashes and drive letters).
type Path interface {
	Join(elem ...string) string
	Base(p string) string
	Dir(p string) string
	Clean(p string) string
	IsAbs(p string) bool
	// Rel returns target relative to base, or ok=false when it is not inside it.
	Rel(base, target string) (string, bool)
	Sep() string
}

// LockState is what a lock probe found.
type LockState string

const (
	LockHeld    LockState = "held"
	LockFree    LockState = "free"
	LockUnknown LockState = "unknown"
)

// Locks probes advisory file locks without taking them.
type Locks interface {
	Probe(ctx context.Context, paths []string) (map[string]LockState, error)
	// Holders returns the processes holding each lock file (none when it is free). A machine
	// that cannot tell returns ErrUnsupported.
	Holders(ctx context.Context, paths []string) (map[string][]int, error)
}

// LockOpeners is a Locks that can name the processes that hold a lock on each lock file,
// or have it open, without taking any lock itself (/proc/locks, lsof). A probe that takes
// the lock, even for a moment, can make an agent that is opening the file just then fail
// (Antigravity's presence locks). Files nobody has open are left out. A machine that
// cannot tell returns ErrUnsupported.
type LockOpeners interface {
	Openers(ctx context.Context, paths []string) (map[string][]int, error)
}

// Procs checks and stops processes on the machine.
type Procs interface {
	Alive(ctx context.Context, pids []int) (map[int]bool, error)
	// Names returns the program name of each running process ("codex"); exited ones are
	// left out.
	Names(ctx context.Context, pids []int) (map[int]string, error)
	// Terminate asks a process to exit (SIGTERM; unsupported on Windows).
	Terminate(ctx context.Context, pid int) error
}

// ProcCommands is implemented by a Procs that can read each running process's command
// line (program path and arguments, as ps shows them); exited ones are left out. Modules
// use it to tell a shared server from a process they may stop.
type ProcCommands interface {
	Commands(ctx context.Context, pids []int) (map[int]string, error)
}
