package resilience

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newManualClock() *manualClock {
	return &manualClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *manualClock) Now() time.Time                 { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *manualClock) NewTimer(d time.Duration) timer { return systemClock{}.NewTimer(d) }
func (c *manualClock) advance(d time.Duration)        { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func controller(t *testing.T, cfg Config) (*Controller, *manualClock) {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clock := newManualClock()
	c.clock = clock
	return c, clock
}

func wrap(t *testing.T, c *Controller, base raw.HTTPDoer) raw.HTTPDoer {
	t.Helper()
	w, err := c.Wrap(base)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func request(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, "POST", "https://example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func rpc(t *testing.T, w raw.HTTPDoer, op string) (*http.Response, error) {
	t.Helper()
	c, err := raw.New("https://example.test", raw.WithHTTPClient(w))
	if err != nil {
		t.Fatal(err)
	}
	return c.Do(t.Context(), op, nil, "", "")
}

func response(status int) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("body"))}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test event")
		var zero T
		return zero
	}
}

func TestInFlightWithoutBreaker(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 3}
	queued := make(chan Event, 8)
	cfg.Observer = func(_ context.Context, e Event) {
		if e.Kind == EventQueued {
			queued <- e
		}
	}
	c, _ := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(503), nil }))
	var bodies []io.ReadCloser
	for range 3 {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, r.Body)
	}
	result := make(chan *http.Response, 1)
	go func() {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Error(err)
		}
		result <- r
	}()
	receive(t, queued)
	bodies[0].Close()
	fourth := receive(t, result)
	if fourth == nil {
		t.Fatal("waiter failed")
	}
	fourth.Body.Close()
	for _, b := range bodies {
		b.Close()
	}
	for range 7 {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Fatal("disabled breaker limited calls", err)
		}
		r.Body.Close()
	}
}

type probeBody struct {
	reads, closes int
	readErr       error
}

func (b *probeBody) Read([]byte) (int, error) {
	b.reads++
	if b.readErr != nil {
		return 0, b.readErr
	}
	return 0, io.EOF
}
func (b *probeBody) Close() error { b.closes++; return nil }

func TestInFlightBodyOwnership(t *testing.T) {
	for _, mode := range []string{"close", "eof", "error", "transport", "nil", "nil-body", "panic"} {
		t.Run(mode, func(t *testing.T) {
			cfg := Config{InFlight: InFlightConfig{true, 1}}
			c, _ := controller(t, cfg)
			n := 0
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
				n++
				if n > 1 {
					return response(200), nil
				}
				switch mode {
				case "panic":
					panic("delegate panic")
				case "transport":
					return response(200), io.ErrUnexpectedEOF
				case "nil":
					return nil, nil
				case "nil-body":
					return &http.Response{StatusCode: 200}, nil
				}
				b := &probeBody{}
				if mode == "error" {
					b.readErr = io.ErrUnexpectedEOF
				}
				return &http.Response{StatusCode: 200, Body: b}, nil
			}))
			func() {
				defer func() {
					if v := recover(); v != nil && mode != "panic" {
						panic(v)
					}
				}()
				r, err := w.Do(request(t, t.Context()))
				if err == nil && r != nil && r.Body != nil {
					if mode != "close" {
						_, _ = r.Body.Read(make([]byte, 1))
					}
					r.Body.Close()
					r.Body.Close()
				}
			}()
			r, err := w.Do(request(t, t.Context()))
			if err != nil {
				t.Fatal("permit leaked", err)
			}
			r.Body.Close()
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.inFlight != 0 {
				t.Fatal("double release", c.inFlight)
			}
		})
	}
}

func TestAdmissionCancellation(t *testing.T) {
	for _, byDeadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "deadline"}[byDeadline], func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.InFlight = InFlightConfig{true, 1}
			queued := make(chan Event, 1)
			cfg.Observer = func(_ context.Context, e Event) {
				if e.Kind == EventQueued {
					queued <- e
				}
			}
			c, _ := New(cfg)
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
			r, _ := w.Do(request(t, t.Context()))
			defer r.Body.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if byDeadline {
				var deadlineCancel context.CancelFunc
				ctx, deadlineCancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
				defer deadlineCancel()
			}
			done := make(chan error, 1)
			go func() { _, err := w.Do(request(t, ctx)); done <- err }()
			receive(t, queued)
			if !byDeadline {
				cancel()
			}
			want := context.Canceled
			if byDeadline {
				want = context.DeadlineExceeded
			}
			if err := receive(t, done); !errors.Is(err, want) {
				t.Fatal(err)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.pending != 0 {
				t.Fatal("pending leaked")
			}
		})
	}
}

func TestAdmissionErrorPrecedence(t *testing.T) {
	cfg := Config{InFlight: InFlightConfig{true, 1}}
	c, _ := controller(t, cfg)
	calls := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { calls++; return response(200), nil }))
	r, err := w.Do(request(t, t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if _, err = w.Do(request(t, t.Context())); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal("queue capacity took priority", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = w.Do(request(t, ctx)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	cfg = DefaultConfig()
	cfg.Cooldown.Enabled = true
	cfg.MaxPending = 0
	c, _ = controller(t, cfg)
	w = wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		r := response(429)
		r.Header.Set("Retry-After", "3600")
		return r, nil
	}))
	r, err = rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = rpc(t, w, "auth.info"); !errors.Is(err, ErrCooldown) {
		t.Fatal("full queue took priority", err)
	}
}

func TestAdmissionRequestBodyOwnership(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		cfg := Config{InFlight: InFlightConfig{true, 1}}
		c, _ := controller(t, cfg)
		calls := 0
		w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { calls++; return response(200), nil }))
		r, _ := w.Do(request(t, t.Context()))
		defer r.Body.Close()
		ctx := t.Context()
		if canceled {
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			cancel()
		}
		body := &probeBody{}
		req := request(t, ctx)
		req.Body = body
		if _, err := w.Do(req); err == nil {
			t.Fatal("admitted")
		}
		if body.closes != 1 || body.reads != 0 || calls != 1 {
			t.Fatal(body, calls)
		}
	}
}

func TestLogicalRateBuckets(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxWait = 0
	cfg.Rate.Enabled = true
	c, clock := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	for range 2 {
		r, err := rpc(t, w, "auth.info")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	if _, err := rpc(t, w, "documents.info"); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal(err)
	}
	clock.advance(200 * time.Millisecond)
	r, err := rpc(t, w, "documents.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	cfg.Rate.Enabled = false
	cfg.PerOperationRates["auth.info"] = RateConfig{true, 10.0 / 3600, 2}
	c, clock = controller(t, cfg)
	w = wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	for range 2 {
		r, err = rpc(t, w, "auth.info")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	if _, err = rpc(t, w, "auth.info"); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal(err)
	}
	r, err = rpc(t, w, "documents.info")
	if err != nil {
		t.Fatal("RPC bucket affected other operation", err)
	}
	r.Body.Close()
	for range 9 {
		clock.advance(6 * time.Minute)
		r, err = rpc(t, w, "auth.info")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
}

func TestAdmissionDoesNotReserveWhileWaiting(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	cfg.Rate = RateConfig{true, 1, 1}
	cfg.MaxWait = 2 * time.Second
	queued := make(chan Event, 1)
	var c *Controller
	cfg.Observer = func(_ context.Context, e Event) {
		c.mu.Lock()
		c.mu.Unlock()
		if e.Kind == EventQueued {
			queued <- e
		}
	}
	c, _ = New(cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	r, _ := w.Do(request(t, t.Context()))
	r.Body.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := w.Do(request(t, ctx)); done <- err }()
	receive(t, queued)
	c.mu.Lock()
	if c.inFlight != 0 {
		t.Error("rate waiter reserved slot")
	}
	c.mu.Unlock()
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAdmissionQueueAndTimeout(t *testing.T) {
	for _, count := range []int{0, 32} {
		cfg := DefaultConfig()
		cfg.InFlight = InFlightConfig{true, 1}
		cfg.MaxPending = count
		queued := make(chan Event, 32)
		cfg.Observer = func(_ context.Context, e Event) {
			if e.Kind == EventQueued {
				queued <- e
			}
		}
		c, _ := New(cfg)
		w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
		r, _ := w.Do(request(t, t.Context()))
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 32)
		for range count {
			go func() { _, err := w.Do(request(t, ctx)); done <- err }()
			receive(t, queued)
		}
		if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrQueueFull) {
			t.Fatal(err)
		}
		cancel()
		for range count {
			if err := receive(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
		r.Body.Close()
	}
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	cfg.MaxWait = 10 * time.Millisecond
	c, _ := New(cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	r, _ := w.Do(request(t, t.Context()))
	defer r.Body.Close()
	if _, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal(err)
	}
}

func TestAdmissionCancellationBeforeDelegateRefundsTokens(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Rate = RateConfig{true, 1, 1}
	cfg.MaxWait = 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg.Observer = func(ctx context.Context, e Event) {
		if e.Kind == EventAdmitted && ctx.Err() == nil {
			cancel()
		}
	}
	c, _ := controller(t, cfg)
	calls := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { calls++; return response(200), nil }))
	body := &probeBody{}
	r := request(t, ctx)
	r.Body = body
	if _, err := w.Do(r); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if calls != 0 || body.closes != 1 || body.reads != 0 {
		t.Fatal(calls, body)
	}
	// The observer's cancellation belongs only to the first context.
	resp, err := w.Do(request(t, t.Context()))
	if err != nil {
		t.Fatal("token consumed before delegation", err)
	}
	resp.Body.Close()
}

func TestAdmissionRequestBodyOwnershipAfterQueue(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	queued := make(chan Event, 1)
	cfg.Observer = func(_ context.Context, e Event) {
		if e.Kind == EventQueued {
			queued <- e
		}
	}
	c, _ := New(cfg)
	calls := 0
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { calls++; return response(200), nil }))
	held, _ := w.Do(request(t, t.Context()))
	defer held.Body.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := &probeBody{}
	done := make(chan error, 1)
	go func() {
		client, _ := raw.New("https://example.test", raw.WithHTTPClient(w))
		_, err := client.Do(ctx, "auth.info", body, "", "")
		done <- err
	}()
	receive(t, queued)
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if body.reads != 0 || body.closes != 1 || calls != 1 {
		t.Fatal(body, calls)
	}
}

func TestRateWaitRefills(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Rate = RateConfig{true, 200, 1}
	c, _ := New(cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	for range 2 {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
}

func TestAdmissionBudgetIncludesDelayedWakeup(t *testing.T) {
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	var held *http.Response
	var clock *manualClock
	cfg.Observer = func(_ context.Context, e Event) {
		if e.Kind == EventQueued {
			clock.advance(6 * time.Second)
			held.Body.Close()
		}
	}
	c, testClock := controller(t, cfg)
	clock = testClock
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	held, _ = w.Do(request(t, t.Context()))
	if r, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrAdmissionTimeout) {
		if r != nil {
			r.Body.Close()
		}
		t.Fatalf("late admission after wait budget: %v", err)
	}
}
