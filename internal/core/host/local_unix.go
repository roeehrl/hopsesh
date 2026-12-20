//go:build !windows

package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/roeehrl/hopsesh/internal/core/proc"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func processExists(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// terminate sends SIGTERM, which lets an agent finish writing its session and exit.
func terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// probeLock tries to take a shared lock without blocking and releases it at once: a
// writer holding an exclusive lock makes it fail. The file is opened read-only and never
// created.
func probeLock(p string) agent.LockState {
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.LockFree
		}
		return agent.LockUnknown
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return agent.LockHeld
		}
		return agent.LockUnknown
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return agent.LockFree
}

// lockHolders finds the processes holding a lock on p: from /proc/locks on Linux (by the
// file's inode), from lsof elsewhere (the processes that have it open).
func lockHolders(ctx context.Context, p string) ([]int, error) {
	if runtime.GOOS == "linux" {
		fi, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return nil, errors.New("no inode for " + p)
		}
		f, err := os.Open("/proc/locks")
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return parseProcLocks(bufio.NewScanner(f), st.Ino), nil
	}
	out, err := proc.CommandContext(ctx, "lsof", "-F", "pa", "--", p).Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) { // 1: nobody has it open
		return nil, err
	}
	return parseLsofWritePIDs(string(out)), nil
}

// parseLsofWritePIDs extracts unique process IDs from `lsof -F pa` output that hold a
// write or read-write descriptor (`aw`/`au`), ignoring read-only descriptors (`ar`, such
// as macOS kqueue/fsnotify O_EVTONLY watches).
func parseLsofWritePIDs(out string) []int {
	var (
		pids []int
		seen = map[int]bool{}
		cur  int
	)
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err == nil && pid > 0 {
				cur = pid
			} else {
				cur = 0
			}
		case 'a':
			if cur <= 0 || seen[cur] {
				continue
			}
			mode := line[1:]
			if strings.ContainsAny(mode, "wu") {
				seen[cur] = true
				pids = append(pids, cur)
			}
		}
	}
	return pids
}

// lockOpeners finds the processes holding a lock on each file (/proc/locks on Linux) or
// having it open (batched lsof elsewhere), without taking any lock. Missing files, and
// files nobody has open, are left out; a machine without lsof cannot tell (ErrUnsupported).
func lockOpeners(ctx context.Context, paths []string) (map[string][]int, error) {
	if runtime.GOOS == "linux" {
		out := map[string][]int{}
		targets := map[devIno]string{}
		for _, p := range paths {
			fi, err := os.Stat(p)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, err
			}
			pids, err := lockHolders(ctx, p)
			if err != nil {
				return nil, err
			}
			if len(pids) > 0 {
				out[p] = pids
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				targets[devIno{dev: uint64(st.Dev), ino: uint64(st.Ino)}] = p
			}
		}
		if len(targets) > 0 {
			addLinuxWriteOpeners(targets, out)
		}
		return out, nil
	}
	var existing []string
	pathByKey := make(map[string]string)
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		existing = append(existing, p)
		pathByKey[p] = p
		if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
			pathByKey[real] = p
		}
	}
	out := map[string][]int{}
	const chunkSize = 200
	for start := 0; start < len(existing); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + chunkSize
		if end > len(existing) {
			end = len(existing)
		}
		args := append([]string{"-F", "pna", "--"}, existing[start:end]...)
		raw, err := proc.CommandContext(ctx, "lsof", args...).Output()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%w: lsof is not installed", agent.ErrUnsupported)
		}
		var ee *exec.ExitError
		if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) { // 1: nobody has any of them open
			return nil, err
		}
		for orig, pids := range parseLsofOpeners(string(raw), pathByKey) {
			out[orig] = pids
		}
	}
	return out, nil
}

// parseLsofOpeners parses `lsof -F pna` output for multiple files, tracking p<pid>,
// a<mode>, and n<path> per file descriptor and recording unique PIDs only for write or
// read-write descriptors (mode containing `w` or `u`).
func parseLsofOpeners(out string, pathByReal map[string]string) map[string][]int {
	res := map[string][]int{}
	seen := map[string]map[int]bool{}
	var (
		curPID   int
		curWrite bool
		haveMode bool
	)
	flush := func(rawPath string) {
		if curPID <= 0 || !haveMode || !curWrite {
			return
		}
		orig, ok := pathByReal[rawPath]
		if !ok {
			return
		}
		s := seen[orig]
		if s == nil {
			s = map[int]bool{}
			seen[orig] = s
		}
		if !s[curPID] {
			s[curPID] = true
			res[orig] = append(res[orig], curPID)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err == nil && pid > 0 {
				curPID = pid
			} else {
				curPID = 0
			}
			curWrite = false
			haveMode = false
		case 'f':
			curWrite = false
			haveMode = false
		case 'a':
			haveMode = true
			curWrite = strings.ContainsAny(line[1:], "wu")
		case 'n':
			flush(line[1:])
			curWrite = false
			haveMode = false
		}
	}
	return res
}

// parseProcLocks reads /proc/locks lines ("1: FLOCK ADVISORY WRITE 4242 08:02:131 0 EOF")
// for locks on the inode; waiters ("1: -> FLOCK …") are not holders.
func parseProcLocks(sc *bufio.Scanner, ino uint64) []int {
	var pids []int
	suffix := ":" + strconv.FormatUint(ino, 10)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 || f[1] == "->" || !strings.HasSuffix(f[5], suffix) {
			continue
		}
		if pid, err := strconv.Atoi(f[4]); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

type devIno struct{ dev, ino uint64 }

// addLinuxWriteOpeners scans /proc/<pid>/fd and /proc/<pid>/fdinfo/<fd> for processes
// holding any target inode open for writing (O_WRONLY or O_RDWR, i.e. flags & 3 != 0).
// /proc/locks misses SQLite daemons holding session.sqlite open between transactions.
func addLinuxWriteOpeners(targets map[devIno]string, out map[string][]int) {
	procEntries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, pe := range procEntries {
		if !pe.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(pe.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fdDir := filepath.Join("/proc", pe.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fe := range fds {
			fi, err := os.Stat(filepath.Join(fdDir, fe.Name()))
			if err != nil {
				continue
			}
			st, ok := fi.Sys().(*syscall.Stat_t)
			if !ok {
				continue
			}
			p, match := targets[devIno{dev: uint64(st.Dev), ino: uint64(st.Ino)}]
			if !match {
				continue
			}
			info, err := os.ReadFile(filepath.Join("/proc", pe.Name(), "fdinfo", fe.Name()))
			if err != nil {
				continue
			}
			if !fdInfoWritable(string(info)) {
				continue
			}
			dup := false
			for _, existing := range out[p] {
				if existing == pid {
					dup = true
					break
				}
			}
			if !dup {
				out[p] = append(out[p], pid)
			}
		}
	}
}

func fdInfoWritable(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if val, ok := strings.CutPrefix(line, "flags:"); ok {
			flags, err := strconv.ParseUint(strings.TrimSpace(val), 8, 64)
			return err == nil && flags&3 != 0
		}
	}
	return false
}

// processNames asks ps for each process's program name.
func processNames(ctx context.Context, pids []int) (map[int]string, error) {
	out := map[int]string{}
	if len(pids) == 0 {
		return out, nil
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	b, err := proc.CommandContext(ctx, "ps", "-o", "pid=,comm=", "-p", strings.Join(ids, ",")).Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) { // 1: none of them exist
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		pid, comm, ok := strings.Cut(strings.TrimSpace(line), " ")
		if n, err := strconv.Atoi(pid); ok && err == nil {
			out[n] = filepath.Base(strings.TrimSpace(comm))
		}
	}
	return out, nil
}

// processCommands asks ps for each process's command line.
func processCommands(ctx context.Context, pids []int) (map[int]string, error) {
	out := map[int]string{}
	if len(pids) == 0 {
		return out, nil
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	b, err := proc.CommandContext(ctx, "ps", "-o", "pid=,command=", "-p", strings.Join(ids, ",")).Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return nil, err
	}
	return parseCommands(string(b)), nil
}

// shortPath: only Windows has short names.
func shortPath(string) string { return "" }
