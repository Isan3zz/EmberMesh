package worktree

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"embermesh/internal/workbench/procutil"
)

const (
	defaultWatcherDebounce = 250 * time.Millisecond
	maxWatchedDirs         = 2000
	fallbackPollInterval   = 3 * time.Second
)

var ignoredWatchDirs = map[string]struct{}{
	".git":                 {},
	"node_modules":         {},
	"dist":                 {},
	"build":                {},
	"target":               {},
	"vendor":               {},
	".embermesh-worktrees": {},
	".next":                {},
	".nuxt":                {},
	"__pycache__":          {},
}

func execGitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	procutil.HideWindow(cmd)
	return cmd
}

// DirWatcher watches the active thread's worktree recursively using fsnotify + WalkDir
// with a 250ms trailing debounce, skipping build/VCS noise directories and falling back to
// lightweight polling if a massive repo exceeds maxWatchedDirs.
type DirWatcher struct {
	mu       sync.Mutex
	watcher  *fsnotify.Watcher
	cancel   context.CancelFunc
	watched  int
	degraded bool
}

// StartDirWatcher starts recursive watching on rootDir, invoking onChanged after debounce.
func StartDirWatcher(rootDir string, debounce time.Duration, onChanged func()) (*DirWatcher, error) {
	if debounce <= 0 {
		debounce = defaultWatcherDebounce
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	dw := &DirWatcher{
		watcher: w,
		cancel:  cancel,
	}

	dw.addTree(rootDir)
	go dw.loop(ctx, rootDir, debounce, onChanged)
	return dw, nil
}

func (d *DirWatcher) addTree(root string) {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// Skip unreadable or vanished subdirectories without aborting the walk.
			return nil //nolint:nilerr
		}
		if !entry.IsDir() {
			return nil
		}
		if path != root {
			if _, skip := ignoredWatchDirs[entry.Name()]; skip {
				return filepath.SkipDir
			}
		}
		d.mu.Lock()
		if d.watched >= maxWatchedDirs {
			d.degraded = true
			d.mu.Unlock()
			return filepath.SkipAll
		}
		d.mu.Unlock()

		if err := d.watcher.Add(path); err == nil {
			d.mu.Lock()
			d.watched++
			d.mu.Unlock()
		}
		return nil
	})
}

func (d *DirWatcher) loop(ctx context.Context, rootDir string, debounce time.Duration, onChanged func()) {
	var timer *time.Timer
	var timerC <-chan time.Time

	resetTimer := func() {
		if timer == nil {
			timer = time.NewTimer(debounce)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(debounce)
		}
		timerC = timer.C
	}

	var pollTicker *time.Ticker
	var pollC <-chan time.Time
	d.mu.Lock()
	isDegraded := d.degraded
	d.mu.Unlock()
	if isDegraded {
		pollTicker = time.NewTicker(fallbackPollInterval)
		pollC = pollTicker.C
		defer pollTicker.Stop()
	}

	defer func() {
		if timer != nil {
			timer.Stop()
		}
		_ = d.watcher.Close()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-d.watcher.Events:
			if !ok {
				return
			}
			if shouldIgnoreRelPath(rootDir, ev.Name) {
				continue
			}
			if ev.Op.Has(fsnotify.Create) {
				if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
					d.addTree(ev.Name)
				}
			}
			resetTimer()
		case _, ok := <-d.watcher.Errors:
			if !ok {
				return
			}
		case <-timerC:
			timerC = nil
			if onChanged != nil {
				onChanged()
			}
		case <-pollC:
			if onChanged != nil {
				onChanged()
			}
		}
	}
}

// Close stops watching and releases all OS file descriptors.
func (d *DirWatcher) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	cancel := d.cancel
	d.cancel = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func shouldIgnoreRelPath(rootDir, fullPath string) bool {
	rel, err := filepath.Rel(rootDir, fullPath)
	if err != nil {
		return false
	}
	norm := filepath.ToSlash(rel)
	for _, seg := range strings.Split(norm, "/") {
		if _, skip := ignoredWatchDirs[seg]; skip {
			return true
		}
	}
	return false
}
