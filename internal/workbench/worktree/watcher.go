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
	mu           sync.Mutex
	watcher      *fsnotify.Watcher
	cancel       context.CancelFunc
	watchedDirs  map[string]struct{}
	watched      int
	maxDirs      int
	pollInterval time.Duration
	degraded     bool
}

// StartDirWatcher starts recursive watching on rootDir, invoking onChanged after debounce.
func StartDirWatcher(rootDir string, debounce time.Duration, onChanged func()) (*DirWatcher, error) {
	return startDirWatcherWithLimits(rootDir, debounce, maxWatchedDirs, fallbackPollInterval, onChanged)
}

func startDirWatcherWithLimits(rootDir string, debounce time.Duration, maxDirs int, pollInterval time.Duration, onChanged func()) (*DirWatcher, error) {
	if debounce <= 0 {
		debounce = defaultWatcherDebounce
	}
	if maxDirs <= 0 {
		maxDirs = maxWatchedDirs
	}
	if pollInterval <= 0 {
		pollInterval = fallbackPollInterval
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	dw := &DirWatcher{
		watcher:      w,
		cancel:       cancel,
		watchedDirs:  make(map[string]struct{}),
		maxDirs:      maxDirs,
		pollInterval: pollInterval,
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
		clean := filepath.Clean(path)
		d.mu.Lock()
		if _, exists := d.watchedDirs[clean]; exists {
			d.mu.Unlock()
			return nil
		}
		if d.watched >= d.maxDirs {
			d.degraded = true
			d.mu.Unlock()
			return filepath.SkipAll
		}
		d.mu.Unlock()

		if err := d.watcher.Add(clean); err == nil {
			d.mu.Lock()
			if _, exists := d.watchedDirs[clean]; !exists {
				d.watchedDirs[clean] = struct{}{}
				d.watched = len(d.watchedDirs)
			}
			d.mu.Unlock()
		}
		return nil
	})
}

func (d *DirWatcher) forgetTree(path string) {
	clean := filepath.Clean(path)
	prefix := clean + string(filepath.Separator)
	var toRemove []string
	d.mu.Lock()
	for p := range d.watchedDirs {
		if p == clean || strings.HasPrefix(p, prefix) {
			delete(d.watchedDirs, p)
			toRemove = append(toRemove, p)
		}
	}
	d.watched = len(d.watchedDirs)
	d.mu.Unlock()

	for _, p := range toRemove {
		_ = d.watcher.Remove(p)
	}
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
	ensureFallbackPoll := func() {
		if pollTicker != nil {
			return
		}
		d.mu.Lock()
		isDegraded := d.degraded
		interval := d.pollInterval
		d.mu.Unlock()
		if isDegraded {
			if interval <= 0 {
				interval = fallbackPollInterval
			}
			pollTicker = time.NewTicker(interval)
			pollC = pollTicker.C
		}
	}
	ensureFallbackPoll()

	defer func() {
		if pollTicker != nil {
			pollTicker.Stop()
		}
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
					ensureFallbackPoll()
				}
			}
			if ev.Op.Has(fsnotify.Remove) || ev.Op.Has(fsnotify.Rename) {
				d.forgetTree(ev.Name)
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
