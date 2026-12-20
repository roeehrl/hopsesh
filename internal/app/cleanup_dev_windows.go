//go:build windows

package app

// sameDevice cannot tell volumes apart here; the path checks still apply.
func sameDevice(p, root string) (same, known bool) { return false, false }
