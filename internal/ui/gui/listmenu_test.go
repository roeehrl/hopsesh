package gui

import (
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
)

// The View menu is told with the app's lock free: its items change on the main thread,
// which waits for the lock while the app quits, so holding it there hangs the app.
func TestListMenuIsToldWithoutTheLock(t *testing.T) {
	home(t)
	a := NewApp(all.Registry())
	defer a.Shutdown()
	old := listMenu
	t.Cleanup(func() { listMenu = old })
	told := 0
	SetListMenu(func(string, string, bool) {
		told++
		if !a.mu.TryLock() {
			t.Error("the menu changes while the app's lock is held")
			return
		}
		a.mu.Unlock()
	})
	list := a.Bootstrap().List
	a.Info()
	if err := a.SaveList(list); err != nil {
		t.Fatal(err)
	}
	if told != 3 {
		t.Errorf("the menu was told %d times, not 3", told)
	}
}
