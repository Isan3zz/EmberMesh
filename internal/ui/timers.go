package ui

import (
	"sync"
	"time"

	vapp "github.com/vivaui/viva/app"
)

// timerManager coordinates cancelable UI timers with a generation guard so stopAll()
// cleanly drops both unfired timers and callbacks already queued onto postUI, while
// remaining reusable for subsequent timers.
type timerManager struct {
	mu     sync.Mutex
	nextID uint64
	gen    uint64
	timers map[uint64]func()
}

func (tm *timerManager) postAfter(d time.Duration, vivaApp *vapp.Application, postUI func(func()), fn func()) func() {
	if fn == nil {
		return func() {}
	}

	var (
		id      uint64
		gen     uint64
		rawStop func()
		stopped bool
	)

	tm.mu.Lock()
	tm.nextID++
	id = tm.nextID
	gen = tm.gen
	if tm.timers == nil {
		tm.timers = make(map[uint64]func())
	}
	tm.timers[id] = func() {}
	tm.mu.Unlock()

	cancel := func() {
		tm.mu.Lock()
		if stopped {
			tm.mu.Unlock()
			return
		}
		stopped = true
		stopFn := rawStop
		delete(tm.timers, id)
		tm.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
	}

	shouldRun := func() bool {
		tm.mu.Lock()
		defer tm.mu.Unlock()
		if stopped || tm.gen != gen {
			delete(tm.timers, id)
			return false
		}
		stopped = true
		delete(tm.timers, id)
		return true
	}

	var createdStop func()
	if vivaApp != nil {
		createdStop = vivaApp.PostAfter(d, func() {
			if !shouldRun() {
				return
			}
			fn()
		})
	} else {
		t := time.AfterFunc(d, func() {
			tm.mu.Lock()
			cancelled := stopped || tm.gen != gen
			if cancelled {
				delete(tm.timers, id)
			}
			tm.mu.Unlock()
			if cancelled {
				return
			}
			run := func() {
				if !shouldRun() {
					return
				}
				fn()
			}
			if postUI != nil {
				postUI(run)
			} else {
				run()
			}
		})
		createdStop = func() { t.Stop() }
	}

	tm.mu.Lock()
	if stopped || tm.gen != gen {
		delete(tm.timers, id)
		tm.mu.Unlock()
		if createdStop != nil {
			createdStop()
		}
		return func() {}
	}
	rawStop = createdStop
	tm.timers[id] = cancel
	tm.mu.Unlock()

	return cancel
}

func (tm *timerManager) stopAll() {
	tm.mu.Lock()
	tm.gen++
	stops := make([]func(), 0, len(tm.timers))
	for id, stop := range tm.timers {
		if stop != nil {
			stops = append(stops, stop)
		}
		delete(tm.timers, id)
	}
	tm.mu.Unlock()

	for _, stop := range stops {
		stop()
	}
}

func (tm *timerManager) activeCount() int {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return len(tm.timers)
}
