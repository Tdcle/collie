package collie

import (
	"context"
	"log"
	"sort"
	"sync"
	"time"
)

const pollsPerMachine = 2

// Reserve by name through launch, handle assignment and stop. No registry
// lock is held during a network call. Commands share the same machine budget.
type engineSlots struct {
	mu       sync.Mutex
	active   map[string]bool
	machines map[string]int
	changed  chan struct{}
}

func (p *engineSlots) acquire(ctx context.Context, w Worker, wait bool) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == nil {
		p.active = map[string]bool{}
		p.machines = map[string]int{}
		p.changed = make(chan struct{})
	}
	for p.active[w.Name] || p.machines[w.Machine] >= pollsPerMachine {
		if !wait {
			return nil
		}
		ready := p.changed
		p.mu.Unlock()
		select {
		case <-ready:
		case <-ctx.Done():
		}
		p.mu.Lock()
		if ctx.Err() != nil {
			return nil
		}
	}
	p.active[w.Name] = true
	p.machines[w.Machine]++
	return func() {
		p.mu.Lock()
		delete(p.active, w.Name)
		p.machines[w.Machine]--
		close(p.changed)
		p.changed = make(chan struct{})
		p.mu.Unlock()
	}
}

func (sp *Super) wakeEngineLocked(name string) {
	if w := sp.st.Workers[name]; w != nil && structuredDriver(w.Driver) {
		w.pollDue = time.Time{}
		w.pollDelay = 0
		w.pollVersion++
		select {
		case sp.engineWake <- struct{}{}:
		default:
		}
	}
}

func (sp *Super) dueEngines(now time.Time) []Worker {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var jobs []Worker
	for _, w := range sp.st.Workers {
		if structuredDriver(w.Driver) && !w.Ended && !w.Stopped && !sp.workerStoppingLocked(w) && !w.pollDue.After(now) {
			jobs = append(jobs, *w)
		}
	}
	// Earliest due first, with a stable tie break. Busy machines consume no
	// slots on other machines and keep their place for the next round.
	sort.Slice(jobs, func(i, j int) bool {
		a, b := jobs[i], jobs[j]
		if a.pollDue.Equal(b.pollDue) {
			return a.Name < b.Name
		}
		return a.pollDue.Before(b.pollDue)
	})
	return jobs
}

func (sp *Super) runEnginePolls(ctx context.Context, wake chan struct{}) {
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		now := time.Now()
		sp.checkWatchSleepJump(now)
		for _, w := range sp.dueEngines(now) {
			release := sp.slots.acquire(ctx, w, false)
			if release == nil {
				continue
			}
			wg.Go(func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("engine poll: %v", r)
					}
					release()
					select {
					case wake <- struct{}{}:
					default:
					}
				}()
				sp.deliveryGate.RLock()
				defer sp.deliveryGate.RUnlock()
				if ctx.Err() != nil {
					return
				}
				sp.pollOne(ctx, w)
				sp.mu.Lock()
				defer sp.mu.Unlock()
				cur := sp.st.Workers[w.Name]
				if cur != nil && cur.Generation == w.Generation && cur.AttemptID == w.AttemptID && cur.pollVersion == w.pollVersion {
					delay := 500 * time.Millisecond
					if cur.Status == "idle" || cur.Status == "blocked" {
						delay = min(8*time.Second, max(delay, cur.pollDelay*2))
					}
					cur.pollDelay = delay
					cur.pollDue = time.Now().Add(delay)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-wake:
		}
	}
}

// A standalone tick (no resident scheduler) drains one round synchronously.
func (sp *Super) pollEngines(ctx context.Context) {
	sp.mu.Lock()
	running := sp.engineWake != nil
	sp.mu.Unlock()
	if running {
		return
	}
	now := time.Now()
	sp.checkWatchSleepJump(now)
	var wg sync.WaitGroup
	for _, w := range sp.dueEngines(now) {
		wg.Go(func() {
			release := sp.slots.acquire(ctx, w, true)
			if release != nil {
				defer release()
				sp.pollOne(ctx, w)
			}
		})
	}
	wg.Wait()
}
func (sp *Super) pollOne(ctx context.Context, w Worker) {
	if w.Machine != "" {
		if _, err := sp.s.fleet.machine(w.Machine); err != nil {
			sp.watchUnavailable(w, nil)
			return
		}
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := sp.pollEngine(c, w); err != nil && ctx.Err() == nil {
		if !w.LaunchPending {
			sp.watchUnavailable(w, sp.probeQuiet(ctx, w))
		}
		log.Printf("engine %s: %v", w.Name, err)
	}
}
