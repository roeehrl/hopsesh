package observe

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestFilesNotifiesForWritesAndMissingRootCreation(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "new", "sessions")
	events := make(chan struct{}, 100)
	f, err := NewFiles(100, func() {
		select {
		case events <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.SetRoots([]string{root}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("missing root creation was not observed")
	}
	if err := f.SetRoots([]string{root}); err != nil {
		t.Fatal(err)
	}
	for len(events) > 0 {
		<-events
	}
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("transcript creation was not observed")
	}
	if err := f.SetRoots(nil); err != nil {
		t.Fatal(err)
	}
	if len(f.w.WatchList()) != 0 {
		t.Fatal("obsolete watches retained")
	}
}

func TestFilesBoundedAndSymlinksNotFollowed(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"a", "b", "c"} {
		if err := os.Mkdir(filepath.Join(base, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	f, err := NewFiles(2, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.SetRoots([]string{base}); err == nil {
		t.Fatal("expected explicit watch coverage failure")
	}
	if len(f.w.WatchList()) > 2 {
		t.Fatal("unbounded directory watches")
	}
	if err := f.SetRoots([]string{"relative"}); err == nil {
		t.Fatal("relative watch root accepted")
	}
	target := t.TempDir()
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := f.SetRoots([]string{link}); err != nil {
		t.Fatal(err)
	}
	if len(f.w.WatchList()) != 0 {
		t.Fatal("followed a directory symlink")
	}
}

func TestExactFileWatchIgnoresSiblingQueuesAndObservesAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	events := make(chan struct{}, 100)
	f, err := NewFiles(10, func() { events <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.SetRoots([]string{target}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "delivery-ciphertext"), []byte("opaque"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
		t.Fatal("sibling queue woke observation")
	case <-time.After(100 * time.Millisecond):
	}
	tmp := filepath.Join(dir, ".replacement")
	if err = os.WriteFile(tmp, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, target); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("atomic replacement was not observed")
	}
}

func TestFilesSkipArtifactSubdirs(t *testing.T) {
	root := t.TempDir()
	keepDir := filepath.Join(root, "sessions")
	for _, d := range []string{
		keepDir,
		filepath.Join(keepDir, "tool-results", "step1"),
		filepath.Join(keepDir, "model-calls", "req1"),
		filepath.Join(keepDir, "workflows", "run1"),
		filepath.Join(keepDir, "subagents", "agent1"),
		filepath.Join(keepDir, "memory", "notes"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f, err := NewFiles(50, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.SetRoots([]string{root}); err != nil {
		t.Fatal(err)
	}
	var hasSessions bool
	for _, w := range f.w.WatchList() {
		base := filepath.Base(w)
		if base == "tool-results" || base == "model-calls" || base == "workflows" || base == "subagents" || base == "memory" || base == "step1" || base == "req1" || base == "run1" || base == "agent1" || base == "notes" {
			t.Fatalf("unexpected artifact dir watched: %s", w)
		}
		if w == keepDir || filepath.Base(w) == "sessions" {
			hasSessions = true
		}
	}
	if !hasSessions {
		t.Fatalf("expected %s to be watched, got %v", keepDir, f.w.WatchList())
	}
}

// A folder someone saved inside an agent's project folder held 22,000 build files: each
// cost an open file on macOS, and each scan walked them.
func TestFilesDoNotFollowAFolderOfThousandsOfFiles(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "projects", "a")
	junk := filepath.Join(project, "saved-copy", "build", "out")
	if err := os.MkdirAll(junk, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 3000 {
		if err := os.WriteFile(filepath.Join(junk, fmt.Sprintf("%d.o", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan struct{}, 100)
	f, err := NewFiles(4096, func() { events <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.SetRoots([]string{filepath.Join(root, "projects", agent.WatchChildren)}); err != nil {
		t.Fatal(err)
	}
	if got := f.w.WatchList(); len(got) != 2 {
		t.Fatalf("watches %v, want the projects folder and the project", got)
	}
	if err := os.WriteFile(filepath.Join(project, "session.jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("a new session was not observed")
	}
}

// Where each file in a watched folder costs an open file, the files count against the
// limit, and the folders in use now come first.
func TestFilesLimitCountsFilesAndPrefersRecentFolders(t *testing.T) {
	root := t.TempDir()
	for name, files := range map[string]int{"old": 50, "new": 50} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for i := range files {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "old"), past, past); err != nil {
		t.Fatal(err)
	}
	f, err := NewFiles(60, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.perFile = true
	if err := f.SetRoots([]string{root}); err == nil {
		t.Fatal("a folder left out was not reported")
	}
	got := f.w.WatchList()
	if !slices.Contains(got, filepath.Join(root, "new")) || slices.Contains(got, filepath.Join(root, "old")) {
		t.Fatalf("watches %v", got)
	}
}
