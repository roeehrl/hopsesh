package observe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Files provides bounded directory notifications. What it bounds is what the system
// charges: one watch for a directory, and on macOS and the BSDs (kqueue) also one open file
// for every file in it, so a folder of build output there would cost thousands. It never follows directory
// symlinks, reads file contents, or creates a missing watched root. Reconciliation
// remains necessary for network filesystems, overflow and watcher resource limits.
type Files struct {
	changed  func(string)
	mu       sync.Mutex
	w        *fsnotify.Watcher
	roots    []string
	notify   func()
	limit    int // watches held at once (cost)
	perFile  bool
	problems chan error
	done     chan struct{}
}

func NewFiles(limit int, notify func()) (*Files, error) {
	if limit <= 0 || notify == nil {
		return nil, errors.New("invalid directory watcher options")
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	f := &Files{w: w, limit: limit, perFile: opensEveryFile, notify: notify, problems: make(chan error, 1), done: make(chan struct{})}
	go f.run()
	return f, nil
}

// SetChanged installs an optional cache invalidation callback.
func (f *Files) SetChanged(changed func(string)) { f.mu.Lock(); f.changed = changed; f.mu.Unlock() }

func (f *Files) Problems() <-chan error { return f.problems }
func (f *Files) Close() error           { err := f.w.Close(); <-f.done; return err }

func within(root, p string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

func (f *Files) relevant(p string) bool {
	for _, root := range f.roots {
		if within(root, p) || within(p, root) {
			return true
		}
	}
	return false
}

func (f *Files) report(err error) {
	select {
	case f.problems <- err:
	default:
	}
}

// opensEveryFile is whether watching a directory opens each file in it (kqueue).
var opensEveryFile = slices.Contains([]string{"darwin", "freebsd", "netbsd", "openbsd", "dragonfly"}, runtime.GOOS)

// candidate is a directory SetRoots may watch.
type candidate struct {
	path     string
	cost     int
	modified time.Time
}

// choose keeps the directories the limit has room for, the most recently changed first:
// those are where sessions are being written.
func (f *Files) choose(all map[string]candidate) (map[string]bool, error) {
	list := make([]candidate, 0, len(all))
	for _, c := range all {
		list = append(list, c)
	}
	slices.SortFunc(list, func(a, b candidate) int {
		if c := b.modified.Compare(a.modified); c != 0 {
			return c
		}
		return strings.Compare(a.path, b.path)
	})
	wanted, left, skipped := map[string]bool{}, f.limit, 0
	for _, c := range list {
		if c.cost > left {
			skipped++
			continue
		}
		left -= c.cost
		wanted[c.path] = true
	}
	if skipped > 0 {
		return wanted, fmt.Errorf("directory watch limit %d reached (%d directories not watched); reconciliation remains active", f.limit, skipped)
	}
	return wanted, nil
}

func (f *Files) candidate(path string) candidate {
	c := candidate{path: path, cost: 1}
	if info, err := os.Lstat(path); err == nil {
		c.modified = info.ModTime()
	}
	if f.perFile {
		if d, err := os.Open(path); err == nil {
			names, _ := d.Readdirnames(f.limit + 1) // more than the limit never fits
			d.Close()
			c.cost += len(names)
		}
	}
	return c
}

// SetRoots watches roots with every folder below them; a root that ends in agent.WatchChildren
// is its folder and the folders directly in it, and nothing deeper. It discovers new subdirectories after a notification or reconciliation,
// and removes obsolete watches. Missing roots watch their closest existing parent
// so installation/first-session creation is observed without polling the home tree.
func (f *Files) SetRoots(roots []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cleaned := []string{}
	shallow := map[string]bool{}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			return fmt.Errorf("watch root must be absolute: %q", root)
		}
		root = filepath.Clean(root)
		if filepath.Base(root) == agent.WatchChildren {
			root = filepath.Dir(root)
			shallow[root] = true
		}
		cleaned = append(cleaned, root)
	}
	f.roots = cleaned
	found := map[string]candidate{}
	add := func(path string) {
		if _, ok := found[path]; !ok {
			found[path] = f.candidate(path)
		}
	}
	var problems []error
	for _, root := range f.roots {
		info, err := os.Lstat(root)
		if errors.Is(err, fs.ErrNotExist) {
			parent := filepath.Dir(root)
			for {
				if st, e := os.Lstat(parent); e == nil && st.IsDir() {
					add(parent)
					break
				}
				next := filepath.Dir(parent)
				if next == parent {
					break
				}
				parent = next
			}
			continue
		}
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if info.Mode().IsRegular() {
			add(filepath.Dir(root))
			continue
		}
		if !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				problems = append(problems, err)
				return fs.SkipDir
			}
			if !d.IsDir() {
				return nil
			}
			if path != root {
				switch d.Name() {
				case "tool-results", "model-calls", "workflows", "subagents", "memory":
					return fs.SkipDir
				}
			}
			add(path)
			if shallow[root] && path != root {
				return fs.SkipDir
			}
			return nil
		})
		if err != nil {
			problems = append(problems, err)
		}
	}
	wanted, err := f.choose(found)
	if err != nil {
		problems = append(problems, err)
	}
	watched := map[string]bool{}
	for _, path := range f.w.WatchList() {
		watched[path] = true
		if !wanted[path] {
			if err := f.w.Remove(path); err != nil && !errors.Is(err, fsnotify.ErrNonExistentWatch) {
				problems = append(problems, err)
			}
		}
	}
	for path := range wanted {
		if !watched[path] {
			if err := f.w.Add(path); err != nil {
				problems = append(problems, err)
			}
		}
	}
	return errors.Join(problems...)
}

func (f *Files) run() {
	defer close(f.done)
	defer close(f.problems)
	for {
		select {
		case event, ok := <-f.w.Events:
			if !ok {
				return
			}
			if !event.Has(fsnotify.Write | fsnotify.Create | fsnotify.Remove | fsnotify.Rename) {
				continue
			}
			f.mu.Lock()
			relevant := f.relevant(event.Name)
			changed := f.changed
			f.mu.Unlock()
			if relevant {
				if changed != nil {
					changed(event.Name)
				}
				f.notify()
			}
		case err, ok := <-f.w.Errors:
			if !ok {
				return
			}
			f.report(err)
			f.notify()
		}
	}
}
