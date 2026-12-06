package resilience

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestCooldownWithoutOtherPolicies(t *testing.T) {
	for _, tc := range []struct {
		header string
		delay  time.Duration
	}{{"3", 3 * time.Second}, {"Thu, 01 Jan 2026 00:00:04 GMT", 4 * time.Second}, {"Wed, 31 Dec 2025 23:59:59 GMT", 0}, {"invalid", time.Second}, {"", time.Second}, {"3600", time.Hour}} {
		t.Run(tc.header, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Cooldown.Enabled = true
			cfg.MaxWait = 0
			c, clock := controller(t, cfg)
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
				r := response(429)
				r.Header.Set("Retry-After", tc.header)
				return r, nil
			}))
			r, err := rpc(t, w, "auth.info")
			if err != nil {
				t.Fatal(err)
			}
			r.Body.Close()
			if tc.delay > 0 {
				if _, err = rpc(t, w, "auth.info"); !errors.Is(err, ErrCooldown) {
					t.Fatal(err)
				}
				r, err = rpc(t, w, "documents.info")
				if err != nil {
					t.Fatal("other RPC limited", err)
				}
				r.Body.Close()
				clock.advance(tc.delay)
			}
			r, err = rpc(t, w, "auth.info")
			if err != nil {
				t.Fatal(err)
			}
			r.Body.Close()
		})
	}
}

func TestCooldownCleanup(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cooldown.Enabled = true
	cfg.MaxWait = 0
	c, clock := controller(t, cfg)
	durations := []string{"1", "2", "3600", "0"}
	n := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		r := response(429)
		r.Header.Set("Retry-After", durations[n])
		n++
		return r, nil
	}))
	for _, op := range []string{"auth.info", "documents.info", "collections.info"} {
		r, err := rpc(t, w, op)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	clock.advance(2 * time.Second)
	r, err := rpc(t, w, "users.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.cooldowns["auth.info"]; ok {
		t.Error("expired auth cooldown retained")
	}
	if _, ok := c.cooldowns["documents.info"]; ok {
		t.Error("expired documents cooldown retained")
	}
	if _, ok := c.cooldowns["collections.info"]; !ok {
		t.Error("active cooldown removed")
	}
}

func TestCooldownNeverShortens(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cooldown.Enabled = true
	cfg.MaxWait = 0
	c, clock := controller(t, cfg)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int64
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		call := calls.Add(1)
		if call == 1 {
			entered <- struct{}{}
			<-release
		}
		r := response(429)
		delay := "3600"
		if call == 1 {
			delay = "1"
		}
		r.Header.Set("Retry-After", delay)
		return r, nil
	}))
	// The first delegate is held while a concurrent response extends the cooldown.
	done := make(chan error, 1)
	go func() {
		r, err := rpc(t, w, "auth.info")
		if r != nil {
			r.Body.Close()
		}
		done <- err
	}()
	receive(t, entered)
	r, err := rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	close(release)
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	clock.advance(2 * time.Second)
	if _, err = rpc(t, w, "auth.info"); !errors.Is(err, ErrCooldown) {
		t.Fatal(err)
	}
}

func TestCooldownWait(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cooldown.Enabled = true
	cfg.Cooldown.Fallback = time.Millisecond
	cfg.MaxWait = time.Second
	c, _ := New(cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(429), nil }))
	r, err := rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	r, err = rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
}
