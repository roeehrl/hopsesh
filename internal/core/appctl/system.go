package appctl

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/proc"
)

// System is the Controller for this machine: apps through osascript and open (macOS
// only), processes through signals (not on Windows).
type System struct{}

// ErrUnsupported means this machine's apps cannot be quit and opened by hopsesh.
var ErrUnsupported = errors.New("quitting and opening desktop apps is supported on macOS only")

// osaTimeout bounds one osascript or open call.
const osaTimeout = 20 * time.Second

func (System) Running(ctx context.Context, app string) (bool, error) {
	out, err := osascript(ctx, fmt.Sprintf("application %s is running", appleString(app)))
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "true", nil
}

func (System) Quit(ctx context.Context, app string) error {
	_, err := osascript(ctx, "quit app "+appleString(app))
	return err
}

func (System) Launch(ctx context.Context, app string) error {
	if runtime.GOOS != "darwin" {
		return ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, osaTimeout)
	defer cancel()
	if out, err := proc.CommandContext(ctx, "open", "-a", app).CombinedOutput(); err != nil {
		return fmt.Errorf("open -a %s: %w: %s", app, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (System) Alive(_ context.Context, pid int) bool { return alive(pid) }

func (System) Terminate(_ context.Context, pid int) error { return terminate(pid) }

func osascript(ctx context.Context, script string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, osaTimeout)
	defer cancel()
	out, err := proc.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("osascript: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// appleString quotes s as an AppleScript string.
func appleString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
