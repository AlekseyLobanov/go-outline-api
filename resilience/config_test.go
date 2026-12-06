package resilience

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"
)

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestConfigValidation(t *testing.T) {
	cases := []func(*Config){
		func(c *Config) { c.InFlight = InFlightConfig{true, 0} },
		func(c *Config) { c.Rate = RateConfig{true, 0, 1} },
		func(c *Config) { c.Rate = RateConfig{true, 1, 0} },
		func(c *Config) { c.Rate = RateConfig{true, math.NaN(), 1} },
		func(c *Config) { c.Rate = RateConfig{true, math.Inf(1), 1} },
		func(c *Config) { c.PerOperationRates = map[string]RateConfig{"auth.info": {true, -1, 1}} },
		func(c *Config) { c.Cooldown = CooldownConfig{true, -time.Second} },
		func(c *Config) { c.MaxPending = -1 }, func(c *Config) { c.MaxWait = -1 },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.FailureThreshold = 0 },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.ResetAfter = 0 },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.OpenFor = 0 },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.MaxProbes = 0 },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.SuccessThreshold = 0 },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.FailureStatuses = []int{99} },
		func(c *Config) { c.Breaker.Enabled = true; c.Breaker.FailureStatuses = []int{600} },
	}
	for i, mutate := range cases {
		c := DefaultConfig()
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Errorf("case %d accepted invalid config", i)
		}
	}
	cfg := Config{InFlight: InFlightConfig{Max: -1}, Rate: RateConfig{PerSecond: math.NaN()}, Cooldown: CooldownConfig{Fallback: -1}, Breaker: BreakerConfig{FailureStatuses: []int{-1}}}
	if _, err := New(cfg); err != nil {
		t.Fatal("disabled policy validated", err)
	}
	for _, statuses := range [][]int{nil, {}, {100, 429, 599}} {
		cfg := DefaultConfig()
		cfg.Breaker.Enabled = true
		cfg.Breaker.FailureStatuses = statuses
		if _, err := New(cfg); err != nil {
			t.Fatal(err)
		}
	}
}

func TestControllerPassthrough(t *testing.T) {
	c, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	want := errors.New("delegate failure")
	base := doerFunc(func(*http.Request) (*http.Response, error) { called++; return nil, want })
	wrapped, err := c.Wrap(base)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", "https://example.test", nil)
	if _, err = wrapped.Do(req); !errors.Is(err, want) || called != 1 {
		t.Fatal(err, called)
	}
	if _, err = c.Wrap(nil); err == nil {
		t.Fatal("nil doer accepted")
	}
	var h *http.Client
	if _, err = c.WrapStorage(h); err == nil {
		t.Fatal("typed nil client accepted")
	}
}

func TestControllerCopiesConfig(t *testing.T) {
	cfg := DefaultConfig()
	cfg.PerOperationRates["auth.info"] = RateConfig{true, 1, 1}
	cfg.Breaker.Enabled = true
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PerOperationRates["auth.info"] = RateConfig{true, 99, 99}
	cfg.Breaker.FailureStatuses[0] = 401
	if c.cfg.PerOperationRates["auth.info"].Burst != 1 || c.cfg.Breaker.FailureStatuses[0] != 500 {
		t.Fatal("retained caller storage")
	}
	other := DefaultConfig()
	other.Breaker.FailureStatuses[0] = 401
	if DefaultConfig().Breaker.FailureStatuses[0] != 500 {
		t.Fatal("defaults share storage")
	}
}

func TestWrapperPolicies(t *testing.T) {
	targetCalls := 0
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls++ }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("storage cookie sent")
		}
		w.Header().Set("Location", target.URL)
		w.WriteHeader(302)
	}))
	defer source.Close()
	jar, _ := cookiejar.New(nil)
	req, _ := http.NewRequestWithContext(context.Background(), "GET", source.URL, nil)
	jar.SetCookies(req.URL, []*http.Cookie{{Name: "secret", Value: "cookie"}})
	h := &http.Client{Jar: jar, Timeout: time.Second}
	c, _ := New(Config{})
	w, err := c.WrapStorage(h)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := w.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 || targetCalls != 0 || h.Jar != jar || h.CheckRedirect != nil {
		t.Fatal("mutated client or followed redirect")
	}
	w, err = c.Wrap(h)
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequestWithContext(t.Context(), "GET", target.URL, nil)
	resp, err = w.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if targetCalls != 1 {
		t.Fatal(targetCalls)
	}
}

func TestAdmissionError(t *testing.T) {
	e := &AdmissionError{Operation: "auth.info", Reason: ErrCooldown}
	if !errors.Is(e, ErrCooldown) || e.Error() == "" {
		t.Fatal(e)
	}
}

// Catch accidental default-on policies, including cooldown/CB after errors,
// and an incorrect default in-flight capacity when explicitly enabled.
func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxWait = 0
	status := 429
	c, _ := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) {
		r := response(status)
		r.Header.Set("Retry-After", "3600")
		return r, nil
	}))
	var bodies []io.ReadCloser
	for range 40 {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Fatal("default config restricts calls", err)
		}
		bodies = append(bodies, r.Body)
	}
	status = 503
	for range 40 {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Fatal("default breaker restricts calls", err)
		}
		bodies = append(bodies, r.Body)
	}
	for _, b := range bodies {
		b.Close()
	}
	cfg = DefaultConfig()
	cfg.InFlight.Enabled = true
	cfg.MaxWait = 0
	c, _ = controller(t, cfg)
	w = wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	bodies = nil
	for range 8 {
		r, err := w.Do(request(t, t.Context()))
		if err != nil {
			t.Fatal("default in-flight below eight", err)
		}
		bodies = append(bodies, r.Body)
	}
	if r, err := w.Do(request(t, t.Context())); !errors.Is(err, ErrAdmissionTimeout) {
		if r != nil {
			r.Body.Close()
		}
		t.Fatal("default in-flight exceeds eight", err)
	}
	for _, b := range bodies {
		b.Close()
	}
}
