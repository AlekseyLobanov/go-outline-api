package resilience

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func breakerConfig() Config { cfg := DefaultConfig(); cfg.Breaker.Enabled = true; return cfg }
func mustResponse(t *testing.T, w interface {
	Do(*http.Request) (*http.Response, error)
}, ctx context.Context,
) {
	t.Helper()
	r, err := w.Do(request(t, ctx))
	if err != nil {
		t.Fatal(err)
	}
	if r != nil && r.Body != nil {
		r.Body.Close()
	}
}

func TestBreakerWithoutInFlight(t *testing.T) {
	cfg := breakerConfig()
	c, _ := controller(t, cfg)
	calls := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { calls++; return response(503), nil }))
	for range 5 {
		mustResponse(t, w, t.Context())
	}
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrCircuitOpen) || calls != 5 {
		t.Fatal(err, calls)
	}
	c, _ = controller(t, cfg)
	entered := make(chan struct{}, 12)
	release := make(chan struct{})
	w = wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		entered <- struct{}{}
		<-release
		return response(200), nil
	}))
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() { defer wg.Done(); mustResponse(t, w, t.Context()) }()
	}
	for range 12 {
		receive(t, entered)
	}
	close(release)
	wg.Wait()
}

func TestBreakerStates(t *testing.T) {
	cfg := breakerConfig()
	c, clock := controller(t, cfg)
	status := 503
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(status), nil }))
	for range 5 {
		mustResponse(t, w, t.Context())
	}
	clock.advance(29 * time.Second)
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal(err)
	}
	clock.advance(time.Second)
	status = 200
	mustResponse(t, w, t.Context())
	if c.state != StateClosed {
		t.Fatal(c.state)
	}
	// A long gap resets the consecutive failure series, not a rolling window.
	status = 503
	for range 4 {
		mustResponse(t, w, t.Context())
	}
	clock.advance(31 * time.Second)
	mustResponse(t, w, t.Context())
	if c.state != StateClosed {
		t.Fatal("stale series opened circuit")
	}
	for range 4 {
		mustResponse(t, w, t.Context())
	}
	if c.state != StateOpen {
		t.Fatal(c.state)
	}
	clock.advance(30 * time.Second)
	mustResponse(t, w, t.Context())
	if c.state != StateOpen {
		t.Fatal("failed probe did not reopen")
	}
}

func TestBreakerConfiguration(t *testing.T) {
	cfg := breakerConfig()
	cfg.Breaker.FailureThreshold = 2
	cfg.Breaker.ResetAfter = 7 * time.Second
	cfg.Breaker.OpenFor = 11 * time.Second
	cfg.Breaker.MaxProbes = 2
	cfg.Breaker.SuccessThreshold = 2
	cfg.Breaker.FailureStatuses = []int{401}
	c, clock := controller(t, cfg)
	status := 401
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(status), nil }))
	mustResponse(t, w, t.Context())
	clock.advance(8 * time.Second)
	mustResponse(t, w, t.Context())
	if c.state != StateClosed {
		t.Fatal(c.state)
	}
	mustResponse(t, w, t.Context())
	if c.state != StateOpen {
		t.Fatal(c.state)
	}
	clock.advance(10 * time.Second)
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal(err)
	}
	clock.advance(time.Second)
	status = 503
	mustResponse(t, w, t.Context())
	if c.state != StateHalfOpen {
		t.Fatal(c.state)
	}
	mustResponse(t, w, t.Context())
	if c.state != StateClosed {
		t.Fatal(c.state)
	}
}

func TestBreakerClassification(t *testing.T) {
	for _, status := range []int{200, 401, 403, 404, 409, 429, 500, 502, 503, 504} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			cfg := breakerConfig()
			cfg.Breaker.FailureThreshold = 1
			c, _ := controller(t, cfg)
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(status), nil }))
			mustResponse(t, w, t.Context())
			want := StateClosed
			if status == 500 || status == 502 || status == 503 || status == 504 {
				want = StateOpen
			}
			if c.state != want {
				t.Fatal(status, c.state)
			}
		})
	}
	for _, statuses := range [][]int{nil, {}, {429, 401}} {
		cfg := breakerConfig()
		cfg.Breaker.FailureThreshold = 1
		cfg.Breaker.FailureStatuses = statuses
		c, _ := controller(t, cfg)
		w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(429), nil }))
		mustResponse(t, w, t.Context())
		if (c.state == StateOpen) != (len(statuses) > 0) {
			t.Fatal(c.state, statuses)
		}
	}
	for _, mode := range []string{"error", "nil", "nil-body", "cancel", "decode", "read"} {
		t.Run(mode, func(t *testing.T) {
			cfg := breakerConfig()
			cfg.Breaker.FailureThreshold = 1
			c, _ := controller(t, cfg)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
				switch mode {
				case "error":
					return nil, io.ErrUnexpectedEOF
				case "nil":
					return nil, nil
				case "nil-body":
					return &http.Response{StatusCode: 200}, nil
				case "cancel":
					cancel()
					return response(503), nil
				case "read":
					return &http.Response{StatusCode: 200, Body: &probeBody{readErr: io.ErrUnexpectedEOF}}, nil
				default:
					return response(200), nil
				}
			}))
			r, _ := w.Do(request(t, ctx))
			if r != nil && r.Body != nil {
				_, _ = io.ReadAll(r.Body)
				r.Body.Close()
			}
			want := StateClosed
			if mode == "error" || mode == "nil" || mode == "nil-body" {
				want = StateOpen
			}
			if c.state != want {
				t.Fatal(c.state)
			}
		})
	}
}

func TestBreakerNeutralTransportErrors(t *testing.T) {
	for _, mode := range []string{"error", "nil", "nil-body"} {
		t.Run(mode, func(t *testing.T) {
			cfg := breakerConfig()
			cfg.Breaker.FailureThreshold = 1
			cfg.Breaker.CountTransportErrors = false
			cfg.Breaker.MaxProbes = 1
			cfg.Breaker.SuccessThreshold = 2
			c, clock := controller(t, cfg)
			step := 0
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
				step++
				if step == 1 {
					return response(503), nil
				}
				if step == 3 {
					switch mode {
					case "error":
						return nil, io.ErrUnexpectedEOF
					case "nil":
						return nil, nil
					default:
						return &http.Response{StatusCode: 200}, nil
					}
				}
				return response(200), nil
			}))
			mustResponse(t, w, t.Context())
			clock.advance(30 * time.Second)
			mustResponse(t, w, t.Context())
			if c.state != StateHalfOpen || c.successes != 1 {
				t.Fatal(c.state, c.successes)
			}
			_, _ = w.Do(request(t, t.Context()))
			if c.state != StateHalfOpen || c.successes != 1 {
				t.Fatal("neutral reset successes", c.state, c.successes)
			}
			mustResponse(t, w, t.Context())
			if c.state != StateClosed {
				t.Fatal("probe permit leaked", c.state)
			}
		})
	}
	cfg := breakerConfig()
	cfg.Breaker.FailureThreshold = 2
	cfg.Breaker.CountTransportErrors = false
	c, _ := controller(t, cfg)
	step := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		step++
		if step == 2 {
			return nil, io.ErrUnexpectedEOF
		}
		return response(503), nil
	}))
	mustResponse(t, w, t.Context())
	_, _ = w.Do(request(t, t.Context()))
	mustResponse(t, w, t.Context())
	if c.state != StateOpen {
		t.Fatal("neutral outcome reset closed series")
	}
}

func TestBreakerProbeBodyLifetime(t *testing.T) {
	cfg := breakerConfig()
	cfg.InFlight = InFlightConfig{true, 3}
	cfg.Breaker.FailureThreshold = 1
	cfg.Breaker.SuccessThreshold = 2
	c, clock := controller(t, cfg)
	step := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		step++
		if step == 1 {
			return response(503), nil
		}
		return response(200), nil
	}))
	mustResponse(t, w, t.Context())
	clock.advance(30 * time.Second)
	first, err := w.Do(request(t, t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Body.Close()
	second, err := w.Do(request(t, t.Context()))
	if err != nil {
		t.Fatal("held response body retained probe permit", err)
	}
	defer second.Body.Close()
	if c.state != StateClosed || c.inFlight != 2 {
		t.Fatal(c.state, c.inFlight)
	}
}

func TestBreakerEpochAndProbeRace(t *testing.T) {
	cfg := breakerConfig()
	cfg.Breaker.FailureThreshold = 1
	cfg.Breaker.MaxProbes = 2
	cfg.Breaker.SuccessThreshold = 2
	c, clock := controller(t, cfg)
	var calls atomic.Int64
	entered := make(chan int64, 8)
	releaseOld := make(chan struct{})
	releaseProbe := make(chan struct{})
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		n := calls.Add(1)
		entered <- n
		if n == 1 {
			<-releaseOld
			return response(503), nil
		}
		if n == 2 {
			return response(503), nil
		}
		<-releaseProbe
		return response(200), nil
	}))
	done := make(chan struct{}, 3)
	go func() { mustResponse(t, w, t.Context()); done <- struct{}{} }()
	receive(t, entered)
	mustResponse(t, w, t.Context())
	receive(t, entered)
	clock.advance(30 * time.Second)
	for range 2 {
		go func() { mustResponse(t, w, t.Context()); done <- struct{}{} }()
		receive(t, entered)
	}
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal("probe race exceeded limit", err)
	}
	close(releaseProbe)
	receive(t, done)
	receive(t, done)
	if c.state != StateClosed {
		t.Fatal(c.state)
	}
	close(releaseOld)
	receive(t, done)
	if c.state != StateClosed {
		t.Fatal("old generation reopened circuit")
	}
}

func TestBreakerOpenWakesQueue(t *testing.T) {
	cfg := breakerConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	cfg.Breaker.FailureThreshold = 1
	cfg.Rate = RateConfig{true, 100, 2}
	queued := make(chan struct{}, 1)
	cfg.Observer = func(_ context.Context, e Event) {
		if e.Kind == EventQueued {
			queued <- struct{}{}
		}
	}
	c, _ := controller(t, cfg)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	calls := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		calls++
		entered <- struct{}{}
		<-release
		return response(503), nil
	}))
	first := make(chan struct{})
	go func() { mustResponse(t, w, t.Context()); close(first) }()
	receive(t, entered)
	done := make(chan error, 1)
	go func() { _, err := w.Do(request(t, t.Context())); done <- err }()
	receive(t, queued)
	close(release)
	receive(t, first)
	if err := receive(t, done); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal(err)
	}
	if calls != 1 || c.global.tokens != 1 {
		t.Fatal("queued request consumed tokens or delegated", calls, c.global.tokens)
	}
}

func TestBreakerCompletionOrder(t *testing.T) {
	cfg := breakerConfig()
	cfg.Breaker.FailureThreshold = 2
	c, _ := controller(t, cfg)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int64
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			<-release
			return response(200), nil
		}
		return response(503), nil
	}))
	done := make(chan struct{})
	go func() { mustResponse(t, w, t.Context()); close(done) }()
	receive(t, entered)
	mustResponse(t, w, t.Context())
	close(release)
	receive(t, done)
	mustResponse(t, w, t.Context())
	if c.state != StateClosed {
		t.Fatal("series used start order")
	}
	mustResponse(t, w, t.Context())
	if c.state != StateOpen {
		t.Fatal(c.state)
	}
}

func TestBreakerNeutralCanceledAndPanickingProbe(t *testing.T) {
	for _, mode := range []string{"cancel", "panic"} {
		t.Run(mode, func(t *testing.T) {
			cfg := breakerConfig()
			cfg.Breaker.FailureThreshold = 1
			cfg.InFlight = InFlightConfig{true, 1}
			c, clock := controller(t, cfg)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			step := 0
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
				step++
				if step == 1 {
					return response(503), nil
				}
				if step == 2 {
					if mode == "panic" {
						panic("probe panic")
					}
					cancel()
					return response(503), nil
				}
				return response(200), nil
			}))
			mustResponse(t, w, t.Context())
			clock.advance(30 * time.Second)
			func() {
				defer func() {
					if v := recover(); v != nil && mode != "panic" {
						panic(v)
					}
				}()
				mustResponse(t, w, ctx)
			}()
			if c.state != StateHalfOpen || c.probes != 0 || c.inFlight != 0 {
				t.Fatal(c.state, c.probes, c.inFlight)
			}
			mustResponse(t, w, t.Context())
			if c.state != StateClosed {
				t.Fatal(c.state)
			}
		})
	}
}

func TestAdmissionDelayedWakeupKeepsCooldownPriority(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	cfg.Cooldown.Enabled = true
	var c *Controller
	var clock *manualClock
	var held *http.Response
	cfg.Observer = func(_ context.Context, e Event) {
		if e.Kind == EventQueued {
			clock.advance(6 * time.Second)
			r := response(429)
			r.Header.Set("Retry-After", "3600")
			c.mu.Lock()
			c.cooldownResult("unknown", r, clock.Now())
			c.mu.Unlock()
			r.Body.Close()
			held.Body.Close()
		}
	}
	c, clock = controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	held, _ = w.Do(request(t, t.Context()))
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrCooldown) {
		t.Fatal("cooldown lost precedence", err)
	}
}

func TestBreakerNeutralOutcomeDoesNotDisableCooldown(t *testing.T) {
	cfg := breakerConfig()
	cfg.Cooldown.Enabled = true
	cfg.Breaker.CountTransportErrors = false
	cfg.MaxWait = 0
	c, _ := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"3600"}}}, nil
	}))
	_, _ = w.Do(request(t, t.Context()))
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrCooldown) {
		t.Fatal("neutral breaker outcome suppressed independent cooldown", err)
	}
}
