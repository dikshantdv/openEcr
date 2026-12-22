package settings

import (
	"context"
	"sync"
	"time"
)

// Scheduler runs periodic jobs whose interval comes from the live settings.
// A settings change takes effect at once: the next run is recomputed from the last one.
type Scheduler struct {
	mu   sync.Mutex
	jobs map[string]*scheduled
}

type scheduled struct {
	live    *Live
	plan    Plan
	last    time.Time // start of the loop, then the end of each run
	running bool
}

// Plan returns whether the job is on and how often it runs.
type Plan func(*Values) (on bool, every time.Duration)

// Next is when the named job runs next under the current settings; zero when it is off.
func (s *Scheduler) Next(name string) time.Time {
	s.mu.Lock()
	j := s.jobs[name]
	s.mu.Unlock()
	if j == nil {
		return time.Time{}
	}
	return j.next(time.Now())
}

func (j *scheduled) next(now time.Time) time.Time {
	on, every := j.plan(j.live.Get())
	if !on || every <= 0 || j.running {
		return time.Time{}
	}
	if t := j.last.Add(every); t.After(now) {
		return t
	}
	return now
}

// Loop runs fn on the plan's schedule until ctx ends. The first run is one interval after start.
func (s *Scheduler) Loop(ctx context.Context, name string, live *Live, plan Plan, fn func()) {
	j := &scheduled{live: live, plan: plan, last: time.Now()}
	s.mu.Lock()
	if s.jobs == nil {
		s.jobs = map[string]*scheduled{}
	}
	s.jobs[name] = j
	s.mu.Unlock()
	for {
		changed := live.Changed()
		s.mu.Lock()
		next := j.next(time.Now())
		s.mu.Unlock()
		var fire <-chan time.Time
		var timer *time.Timer
		if !next.IsZero() {
			timer = time.NewTimer(time.Until(next))
			fire = timer.C
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-changed:
			if timer != nil {
				timer.Stop()
			}
		case <-fire:
			s.mu.Lock()
			j.running = true
			s.mu.Unlock()
			fn()
			s.mu.Lock()
			j.running, j.last = false, time.Now()
			s.mu.Unlock()
		}
	}
}
