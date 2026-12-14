package collie

import (
	"sync"
	"time"
)

const defaultKeepAwakeGrace = 60 * time.Second

type keepAwakeBackend interface {
	Acquire() error
	Release()
}

// keepAwakeController holds a host sleep-inhibitor only while active
// running/starting workers exist, releasing it after a grace period when
// idle or waiting on human approval, and always releasing on Close/exit.
type keepAwakeController struct {
	mu           sync.Mutex
	grace        time.Duration
	backend      keepAwakeBackend
	active       bool
	held         bool
	closed       bool
	releaseGen   uint64
	releaseTimer *time.Timer
}

func newKeepAwakeController(grace time.Duration, backend keepAwakeBackend) *keepAwakeController {
	if grace <= 0 {
		grace = defaultKeepAwakeGrace
	}
	if backend == nil {
		backend = newPlatformKeepAwake()
	}
	return &keepAwakeController{
		grace:   grace,
		backend: backend,
	}
}

// Sync updates whether the host should stay awake.
func (k *keepAwakeController) Sync(wantActive bool) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return
	}
	if wantActive {
		k.active = true
		k.releaseGen++
		if k.releaseTimer != nil {
			k.releaseTimer.Stop()
			k.releaseTimer = nil
		}
		if !k.held {
			if err := k.backend.Acquire(); err == nil {
				k.held = true
			}
		}
		return
	}
	k.active = false
	if !k.held || k.releaseTimer != nil {
		return
	}
	k.releaseGen++
	gen := k.releaseGen
	k.releaseTimer = time.AfterFunc(k.grace, func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.closed || k.active || k.releaseGen != gen {
			return
		}
		k.releaseTimer = nil
		if k.held {
			k.backend.Release()
			k.held = false
		}
	})
}

// Held reports whether the sleep inhibitor is currently held.
func (k *keepAwakeController) Held() bool {
	if k == nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.held
}

// Close immediately releases any held inhibitor and stops future acquisitions.
func (k *keepAwakeController) Close() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = true
	k.active = false
	k.releaseGen++
	if k.releaseTimer != nil {
		k.releaseTimer.Stop()
		k.releaseTimer = nil
	}
	if k.held {
		k.backend.Release()
		k.held = false
	}
}

// hasActiveKeepAwakeWorkers reports whether any worker is actively running or
// starting (not idle, not waiting on human approval/input, not ended/stopped).
func hasActiveKeepAwakeWorkers(workers map[string]*Worker) bool {
	for _, w := range workers {
		if w == nil || w.Ended || w.Stopped || w.ApprovalID != "" {
			continue
		}
		if w.LaunchPending {
			return true
		}
		switch w.Status {
		case "running", "working", "starting":
			return true
		}
	}
	return false
}
