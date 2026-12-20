//go:build !windows

package app

import (
	"os"
	"syscall"
)

// sameDevice reports whether p (not followed, when a link) is on the same volume as root;
// known is false when either cannot be checked.
func sameDevice(p, root string) (same, known bool) {
	a, err := os.Lstat(p)
	if err != nil {
		return false, false
	}
	b, err := os.Stat(root)
	if err != nil {
		return false, false
	}
	sa, ok1 := a.Sys().(*syscall.Stat_t)
	sb, ok2 := b.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		return false, false
	}
	return sa.Dev == sb.Dev, true
}
