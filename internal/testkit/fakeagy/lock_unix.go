//go:build !windows

package fakeagy

import (
	"os"
	"syscall"
)

// lockExclusive takes an exclusive flock on f, as agy does on a presence lock.
func lockExclusive(f *os.File) (release func(), err error) {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }, nil
}
