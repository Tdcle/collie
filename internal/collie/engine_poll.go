package collie

import (
	"context"
	"log"
	"sort"
	"sync"
	"time"
)

const (
	pollsPerMachine = 2
	foregroundPoll  = 125 * time.Millisecond
	normalPoll      = 500 * time.Millisecond
)

// Reserve by name through launch, handle assignment and stop. No registry
// lock is held during a network call. Commands share the same machine budget.
type engineSlots struct {
	mu       sync.Mutex
	active   map[string]bool
	machines map[string]int
	changed  chan struct{}
}

func (p *engineSlots) acquire(ctx context.Context, w Worker, wait bool) func() {
	return p.acquirePoll(ctx, w, wait, false)
}

// Two slow background polls cannot block an interactive handle. At most one
// additional poll per machine may borrow the foreground slot. All operations
// still share the same per-worker exclusion, including stop and answer.
func (p *engineSlots) acquirePoll(ctx context.Context, w Worker, wait, foreground bool) func() {
	limit := pollsPerMachine
	if foreground {
		limit++
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == nil {
		p.active = map[string]bool{}
		p.machines = map[string]int{}
		p.changed = make(chan struct{})
	}
	for p.active[w.Name] || p.machines[w.Machine] >= limit {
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

func (sp *Super) watchEngineChat(w Worker) func() {
	if w.HandleID == "" {
		return func() {}
	}
	sp.mu.Lock()
	if sp.engineViewers == nil {
		sp.engineViewers = map[string]int{}
	}
	sp.engineViewers[w.HandleID]++
	if cur := sp.st.Workers[w.Name]; cur != nil && cur.HandleID == w.HandleID && cur.Status == "working" && sp.engineViewers[w.HandleID] == 1 {
		sp.wakeEngineLocked(w.Name)
	}
	sp.mu.Unlock()
	return sync.OnceFunc(func() {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		sp.engineViewers[w.HandleID]--
		if sp.engineViewers[w.HandleID] == 0 {
			delete(sp.engineViewers, w.HandleID)
			if cur := sp.st.Workers[w.Name]; cur != nil && cur.HandleID == w.HandleID && cur.pollDelay == foregroundPoll {
				cur.pollDue = cur.pollDue.Add(normalPoll - foregroundPoll)
				cur.pollDelay = normalPoll
			}
		}
	})
}

func (sp *Super) foregroundLocked(w *Worker) bool {
	return w.Status == "working" && w.HandleID != "" && sp.engineViewers[w.HandleID] > 0
}

func (sp *Super) engineDelayLocked(w *Worker) time.Duration {
	if sp.foregroundLocked(w) {
		return foregroundPoll
	}
	if w.Status == "idle" || w.Status == "blocked" {
		return min(8*time.Second, max(normalPoll, w.pollDelay*2))
	}
	return normalPoll
}

type enginePollJob struct {
	Worker
	foreground bool
}

func (sp *Super) dueEngines(now time.Time) ([]enginePollJob, time.Duration) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var jobs []enginePollJob
	next := 250 * time.Millisecond
	for _, w := range sp.st.Workers {
		if !structuredDriver(w.Driver) || w.Ended || w.Stopped || sp.workerStoppingLocked(w) {
			continue
		}
		if delay := w.pollDue.Sub(now); delay > 0 {
			next = min(next, delay)
			continue
		}
		jobs = append(jobs, enginePollJob{*w, sp.foregroundLocked(w)})
	}
	// Earliest due first, with a stable tie break. Busy machines consume no
	// slots on other machines and keep their place for the next round.
	sort.Slice(jobs, func(i, j int) bool {
		a, b := jobs[i], jobs[j]
		if a.foreground != b.foreground {
			return a.foreground
		}
		if a.pollDue.Equal(b.pollDue) {
			return a.Name < b.Name
		}
		return a.pollDue.Before(b.pollDue)
	})
	return jobs, next
}

func (sp *Super) runEnginePolls(ctx context.Context, wake chan struct{}) {
	var wg sync.WaitGroup
	defer wg.Wait()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for ctx.Err() == nil {
		now := time.Now()
		sp.checkWatchSleepJump(now)
		jobs, next := sp.dueEngines(now)
		for _, job := range jobs {
			w := job.Worker
			release := sp.slots.acquirePoll(ctx, w, false, job.foreground)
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
					delay := sp.engineDelayLocked(cur)
					cur.pollDelay = delay
					cur.pollDue = time.Now().Add(delay)
				}
			})
		}
		timer.Reset(next)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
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
	jobs, _ := sp.dueEngines(now)
	for _, job := range jobs {
		w := job.Worker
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
