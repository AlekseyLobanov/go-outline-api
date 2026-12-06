package resilience

import (
	"net/http"
	"slices"
	"time"
)

// All state transitions and permit reservations happen under the admission mutex.
func (c *Controller) breakerRefusal(now time.Time) error {
	if c.state == StateOpen && now.Before(c.openUntil) {
		return ErrCircuitOpen
	}
	if c.state == StateHalfOpen && c.probes >= c.cfg.Breaker.MaxProbes {
		return ErrCircuitOpen
	}
	return nil
}

func (c *Controller) transition(state State, now time.Time, op string) Event {
	c.state = state
	c.epoch++
	c.failures = 0
	c.successes = 0
	c.probes = 0
	c.lastFailure = time.Time{}
	c.openUntil = time.Time{}
	if state == StateOpen {
		c.openUntil = now.Add(c.cfg.Breaker.OpenFor)
	}
	c.notify()
	e := c.event(EventStateChanged, op)
	e.NextAllowedAt = c.openUntil
	return e
}

func (c *Controller) startProbe(now time.Time, op string) *Event {
	var e *Event
	if c.state == StateOpen {
		event := c.transition(StateHalfOpen, now, op)
		e = &event
	}
	if c.state == StateHalfOpen {
		c.probes++
	}
	return e
}

// finish also runs neutrally on panic/unwinding, so probes never depend on Body.Close.
func (p *permit) finish(resp *http.Response, err error, neutral bool) {
	p.finishOnce.Do(func() {
		completed := !neutral
		c := p.controller
		c.mu.Lock()
		now := c.clock.Now()
		var events []Event
		if c.cfg.Breaker.Enabled && p.epoch == c.epoch {
			if p.probe {
				c.probes--
				c.notify()
			}
			transport := err != nil || resp == nil || resp.Body == nil
			neutral = neutral || p.ctx.Err() != nil || (transport && !c.cfg.Breaker.CountTransportErrors)
			if !neutral {
				failed := transport || slices.Contains(c.cfg.Breaker.FailureStatuses, resp.StatusCode)
				if failed {
					if c.state == StateHalfOpen {
						events = append(events, c.transition(StateOpen, now, p.op))
					} else {
						if c.lastFailure.IsZero() || now.Sub(c.lastFailure) > c.cfg.Breaker.ResetAfter {
							c.failures = 0
						}
						c.failures++
						c.lastFailure = now
						if c.failures >= c.cfg.Breaker.FailureThreshold {
							events = append(events, c.transition(StateOpen, now, p.op))
						}
					}
				} else if c.state == StateHalfOpen {
					c.successes++
					if c.successes >= c.cfg.Breaker.SuccessThreshold {
						events = append(events, c.transition(StateClosed, now, p.op))
					}
				} else {
					c.failures = 0
					c.lastFailure = time.Time{}
				}
			}
		}
		if completed && err == nil && resp != nil {
			if e := c.cooldownResult(p.op, resp, now); e != nil {
				events = append(events, *e)
			}
		}
		c.mu.Unlock()
		for _, e := range events {
			c.emit(p.ctx, e)
		}
	})
}
