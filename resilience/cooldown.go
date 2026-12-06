package resilience

import (
	"math"
	"net/http"
	"strconv"
	"time"
)

// cooldownResult is called under the admission mutex and never reads Body.
func (c *Controller) cooldownResult(op string, resp *http.Response, now time.Time) *Event {
	if !c.cfg.Cooldown.Enabled || resp.StatusCode != http.StatusTooManyRequests {
		return nil
	}
	delay := retryAfter(resp.Header.Get("Retry-After"), now, c.cfg.Cooldown.Fallback)
	next := now.Add(delay)
	if next.After(now) && next.After(c.cooldowns[op]) {
		c.cooldowns[op] = next
		if c.nextCleanup.IsZero() || next.Before(c.nextCleanup) {
			c.nextCleanup = next
		}
		c.notify()
	}
	e := c.event(EventCooldownSet, op)
	e.NextAllowedAt = c.cooldowns[op]
	return &e
}

func retryAfter(value string, now time.Time, fallback time.Duration) time.Duration {
	if n, err := strconv.ParseUint(value, 10, 64); err == nil {
		if n > uint64(math.MaxInt64/int64(time.Second)) {
			return time.Duration(math.MaxInt64)
		}
		return time.Duration(n) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(0, date.Sub(now))
	}
	return fallback
}

func (c *Controller) cleanupCooldowns(now time.Time) {
	if c.nextCleanup.IsZero() || now.Before(c.nextCleanup) {
		return
	}
	c.nextCleanup = time.Time{}
	for op, until := range c.cooldowns {
		if !until.After(now) {
			delete(c.cooldowns, op)
		} else if c.nextCleanup.IsZero() || until.Before(c.nextCleanup) {
			c.nextCleanup = until
		}
	}
}
