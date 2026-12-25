package routing

import (
	"sync"
	"time"
)

// IdleTracker fires onIdle when no entry or forward data streams have been open
// for timeout duration (starting at creation or when the last data stream closes).
// Control sessions, heartbeats, and discovery probes do NOT reset this tracker.
type IdleTracker struct {
	timeout time.Duration
	onIdle  func()

	mu            sync.Mutex
	activeStreams int
	timer         *time.Timer
	stopped       bool
}

// NewIdleTracker creates and starts an IdleTracker.
func NewIdleTracker(timeout time.Duration, onIdle func()) *IdleTracker {
	t := &IdleTracker{
		timeout: timeout,
		onIdle:  onIdle,
	}
	if timeout > 0 && onIdle != nil {
		t.timer = time.AfterFunc(timeout, t.fire)
	}
	return t
}

func (t *IdleTracker) fire() {
	t.mu.Lock()
	if t.stopped || t.activeStreams > 0 {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	cb := t.onIdle
	t.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// OnStreamOpen records a new open data stream and pauses the idle timer.
func (t *IdleTracker) OnStreamOpen() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return
	}
	t.activeStreams++
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
}

// OnStreamClose records a closed data stream and restarts the idle timer when none remain.
func (t *IdleTracker) OnStreamClose() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return
	}
	if t.activeStreams > 0 {
		t.activeStreams--
	}
	if t.activeStreams == 0 && t.timeout > 0 && t.onIdle != nil {
		if t.timer != nil {
			t.timer.Stop()
		}
		t.timer = time.AfterFunc(t.timeout, t.fire)
	}
}

// Stop cancels the idle timer permanently.
func (t *IdleTracker) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
}
