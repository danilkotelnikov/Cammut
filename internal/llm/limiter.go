package llm

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrBusy: the call waited for a free slot or rate window too long, or the waiting line is full.
var ErrBusy = errors.New("too many requests in flight for this role or provider")

// gate limits how many calls run at once. It is a stable object: changing the limit while old streams are still
// running adjusts the same counter, so the new limit is honoured without losing track of the old holders.
type gate struct {
	mu      sync.Mutex
	limit   int
	used    int
	waiting int
	wake    chan struct{}
}

func newGate() *gate { return &gate{wake: make(chan struct{})} }

func (g *gate) setLimit(n int) {
	g.mu.Lock()
	if n != g.limit {
		g.limit = n
		close(g.wake)
		g.wake = make(chan struct{})
	}
	g.mu.Unlock()
}

// acquire waits up to maxWait for a slot (limit 0 = unlimited). At most maxQueue callers wait at once.
func (g *gate) acquire(ctx context.Context, maxWait time.Duration, maxQueue int) (func(), error) {
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	counted := false
	for {
		g.mu.Lock()
		if g.limit == 0 || g.used < g.limit {
			g.used++
			if counted {
				g.waiting--
			}
			g.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					g.mu.Lock()
					g.used--
					close(g.wake)
					g.wake = make(chan struct{})
					g.mu.Unlock()
				})
			}, nil
		}
		if !counted {
			if g.waiting >= maxQueue {
				g.mu.Unlock()
				return nil, ErrBusy
			}
			g.waiting++
			counted = true
		}
		w := g.wake
		g.mu.Unlock()
		select {
		case <-w:
		case <-deadline.C:
			g.mu.Lock()
			g.waiting--
			g.mu.Unlock()
			return nil, ErrBusy
		case <-ctx.Done():
			g.mu.Lock()
			g.waiting--
			g.mu.Unlock()
			return nil, ctx.Err()
		}
	}
}

// window is a sliding one-minute request counter: a provider's quota is usually per minute and per account, so a
// token bucket's burst would be the wrong model. It is charged per real attempt and can be paused (Retry-After).
type window struct {
	mu    sync.Mutex
	limit int
	times []time.Time
	pause time.Time
	now   func() time.Time
}

func newWindow(now func() time.Time) *window { return &window{now: now} }

func (w *window) setLimit(n int) {
	w.mu.Lock()
	w.limit = n
	w.mu.Unlock()
}

// pauseFor blocks every caller until now+d.
func (w *window) pauseFor(d time.Duration) {
	w.mu.Lock()
	if t := w.now().Add(d); t.After(w.pause) {
		w.pause = t
	}
	w.mu.Unlock()
}

// wait blocks until one more request fits (limit 0 = unlimited), for at most maxWait.
func (w *window) wait(ctx context.Context, maxWait time.Duration, sleep func(context.Context, time.Duration) error) error {
	end := w.now().Add(maxWait)
	for spins := 0; ; spins++ {
		if spins > 1000 {
			return ErrBusy
		}
		w.mu.Lock()
		now := w.now()
		cut := now.Add(-time.Minute)
		i := 0
		for i < len(w.times) && !w.times[i].After(cut) {
			i++
		}
		w.times = w.times[i:]
		var delay time.Duration
		switch {
		case now.Before(w.pause):
			delay = w.pause.Sub(now)
		case w.limit > 0 && len(w.times) >= w.limit:
			delay = w.times[len(w.times)-w.limit].Add(time.Minute).Sub(now)
		default:
			w.times = append(w.times, now)
			w.mu.Unlock()
			return nil
		}
		w.mu.Unlock()
		if now.Add(delay).After(end) {
			return ErrBusy
		}
		if err := sleep(ctx, delay+time.Millisecond); err != nil {
			return err
		}
	}
}

func realSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
