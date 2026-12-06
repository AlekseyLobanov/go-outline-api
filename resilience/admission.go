package resilience

import (
	"context"
	"io"
	"math"
	"sync"
	"time"
)

type bucket struct {
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newBucket(cfg RateConfig) *bucket {
	if !cfg.Enabled {
		return nil
	}
	return &bucket{rate: cfg.PerSecond, burst: float64(cfg.Burst), tokens: float64(cfg.Burst)}
}

func (b *bucket) delay(now time.Time) time.Duration {
	if b == nil {
		return 0
	}
	if !b.last.IsZero() {
		b.tokens = min(b.burst, b.tokens+max(0, now.Sub(b.last).Seconds())*b.rate)
	}
	b.last = now
	if b.tokens >= 1 {
		return 0
	}
	ns := math.Ceil((1 - b.tokens) / b.rate * float64(time.Second))
	if ns >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ns)
}

func (b *bucket) take() {
	if b != nil {
		b.tokens--
	}
}

type permit struct {
	epoch      uint64
	probe      bool
	finishOnce sync.Once
	stateEvent *Event
	controller *Controller
	ctx        context.Context
	op         string
	once       sync.Once
	admitted   Event
}

func (p *permit) release() {
	p.once.Do(func() {
		c := p.controller
		c.mu.Lock()
		if c.cfg.InFlight.Enabled {
			c.inFlight--
		}
		c.notify()
		e := c.event(EventReleased, p.op)
		c.mu.Unlock()
		c.emit(p.ctx, e)
	})
}

type releaseBody struct {
	io.ReadCloser
	release func()
}

func (b *releaseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.release()
	}
	return n, err
}
func (b *releaseBody) Close() error { defer b.release(); return b.ReadCloser.Close() }

// notify is called under mu; every waiter has its own timer, no worker goroutine.
func (c *Controller) notify() { close(c.changed); c.changed = make(chan struct{}) }

func (c *Controller) event(kind EventKind, op string) Event {
	return Event{Kind: kind, Operation: op, State: c.state, InFlight: c.inFlight, Pending: c.pending}
}

func (c *Controller) emit(ctx context.Context, e Event) {
	if c.cfg.Observer != nil {
		c.cfg.Observer(ctx, e)
	}
}

func (c *Controller) acquire(ctx context.Context, op string) (*permit, error) {
	start := c.clock.Now()
	deadline := start.Add(c.cfg.MaxWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	queued := false
	for {
		c.mu.Lock()
		now := c.clock.Now()
		var reason error
		if err := ctx.Err(); err != nil {
			reason = err
		} else if d, ok := ctx.Deadline(); ok && !now.Before(d) {
			reason = context.DeadlineExceeded
		}
		if reason == nil {
			reason = c.breakerRefusal(now)
		}
		c.cleanupCooldowns(now)
		cooldown := c.cooldowns[op]
		delay := max(c.global.delay(now), c.rates[op].delay(now))
		next := now.Add(delay)
		if cooldown.After(next) {
			next = cooldown
		}
		blocked := c.cfg.InFlight.Enabled && c.inFlight >= c.cfg.InFlight.Max
		ready := !blocked && !next.After(now)
		if reason == nil && ready && queued && !deadline.After(now) {
			reason = ErrAdmissionTimeout
		}
		if reason == nil && !ready {
			if cooldown.After(deadline) {
				reason = ErrCooldown
			} else if !deadline.After(now) || next.After(deadline) {
				reason = ErrAdmissionTimeout
			} else if !queued && c.pending >= c.cfg.MaxPending {
				reason = ErrQueueFull
			}
		}
		if reason != nil {
			if queued {
				c.pending--
			}
			e := c.event(EventRejected, op)
			e.Wait = now.Sub(start)
			e.Reason = reasonCode(reason)
			if next.After(now) {
				e.NextAllowedAt = next
			}
			if reason == ErrCircuitOpen && c.state == StateOpen {
				e.NextAllowedAt = c.openUntil
			}
			c.mu.Unlock()
			c.emit(ctx, e)
			return nil, &AdmissionError{Operation: op, Reason: reason, NextAllowedAt: e.NextAllowedAt}
		}
		if ready {
			if queued {
				c.pending--
			}
			c.global.take()
			c.rates[op].take()
			if c.cfg.InFlight.Enabled {
				c.inFlight++
			}
			stateEvent := c.startProbe(now, op)
			e := c.event(EventAdmitted, op)
			e.Wait = now.Sub(start)
			p := &permit{controller: c, ctx: ctx, op: op, admitted: e, epoch: c.epoch, probe: c.state == StateHalfOpen, stateEvent: stateEvent}
			c.mu.Unlock()
			return p, nil
		}
		var event Event
		first := !queued
		if first {
			queued = true
			c.pending++
			event = c.event(EventQueued, op)
		}
		changed := c.changed
		until := deadline
		if next.After(now) && next.Before(until) {
			until = next
		}
		// Arm before callbacks so fake clocks and cancellation cannot lose a wakeup.
		timer := c.clock.NewTimer(max(0, until.Sub(now)))
		c.mu.Unlock()
		func() {
			defer timer.Stop()
			if first {
				c.emit(ctx, event)
			}
			select {
			case <-ctx.Done():
			case <-changed:
			case <-timer.C():
			}
		}()
	}
}

func reasonCode(err error) string {
	switch err {
	case ErrCircuitOpen:
		return "circuit_open"
	case ErrQueueFull:
		return "queue_full"
	case ErrAdmissionTimeout:
		return "admission_timeout"
	case ErrCooldown:
		return "cooldown"
	case context.Canceled:
		return "canceled"
	case context.DeadlineExceeded:
		return "deadline_exceeded"
	default:
		return "rejected"
	}
}

func (p *permit) cancelBeforeDelegate(reason error) error {
	c := p.controller
	c.mu.Lock()
	for _, b := range []*bucket{c.global, c.rates[p.op]} {
		if b != nil {
			b.tokens = min(b.burst, b.tokens+1)
		}
	}
	c.notify()
	e := c.event(EventRejected, p.op)
	e.Reason = reasonCode(reason)
	c.mu.Unlock()
	c.emit(p.ctx, e)
	return &AdmissionError{Operation: p.op, Reason: reason}
}
