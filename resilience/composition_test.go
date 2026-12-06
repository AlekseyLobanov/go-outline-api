package resilience

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

func TestCustomDoerMultipleAttempts(t *testing.T) {
	physical := 0
	var requestIDs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		physical++
		requestIDs = append(requestIDs, r.Header.Get(raw.HeaderRequestID))
		w.WriteHeader(503)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.InFlight = InFlightConfig{true, 1}
	cfg.Rate = RateConfig{true, 1, 1}
	cfg.Breaker.Enabled = true
	cfg.Breaker.FailureThreshold = 2
	cfg.MaxWait = 0
	c, _ := controller(t, cfg)
	logical := 0
	w := wrap(t, c, doerFunc(func(r *http.Request) (*http.Response, error) {
		logical++
		var resp *http.Response
		for range 3 {
			if resp != nil {
				resp.Body.Close()
			}
			var err error
			resp, err = server.Client().Do(r)
			if err != nil {
				return nil, err
			}
		}
		return resp, nil
	}))
	client, err := raw.New(server.URL, raw.WithHTTPClient(w))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(t.Context(), "auth.info", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if physical != 3 || logical != 1 || c.failures != 1 || c.inFlight != 1 {
		t.Fatal(physical, logical, c.failures, c.inFlight)
	}
	for _, id := range requestIDs {
		if id == "" || id != requestIDs[0] {
			t.Fatal(requestIDs)
		}
	}
	resp.Body.Close()
	if _, err = client.Do(t.Context(), "auth.info", nil, "", ""); !errors.Is(err, ErrAdmissionTimeout) || logical != 1 {
		t.Fatal(err, logical)
	}
}

func TestIndependentPolicies(t *testing.T) {
	for _, which := range []string{"none", "inflight", "rate", "rpc-rate", "cooldown", "breaker", "all"} {
		t.Run(which, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.MaxWait = 0
			cfg.InFlight.Enabled = which == "inflight" || which == "all"
			cfg.InFlight.Max = 3
			cfg.Rate.Enabled = which == "rate" || which == "all"
			cfg.Rate.Burst = 2
			cfg.Cooldown.Enabled = which == "cooldown" || which == "all"
			cfg.Breaker.Enabled = which == "breaker" || which == "all"
			cfg.Breaker.FailureThreshold = 2
			if which == "rpc-rate" || which == "all" {
				cfg.PerOperationRates["auth.info"] = RateConfig{true, 1, 1}
			}
			c, clock := controller(t, cfg)
			w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(503), nil }))
			for range 2 {
				r, err := rpc(t, w, "auth.info")
				if err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				clock.advance(time.Second)
			}
			r, err := rpc(t, w, "auth.info")
			if cfg.Breaker.Enabled {
				if !errors.Is(err, ErrCircuitOpen) {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				if c.state != StateDisabled || c.failures != 0 {
					t.Fatal("disabled breaker tracks failures")
				}
			}
		})
	}
}

func TestSharedController(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Rate = RateConfig{true, 1, 2}
	cfg.Breaker.Enabled = true
	cfg.Breaker.FailureThreshold = 2
	cfg.MaxWait = 0
	c, _ := controller(t, cfg)
	var ids []raw.RequestIDs
	w := wrap(t, c, doerFunc(func(r *http.Request) (*http.Response, error) {
		v, _ := raw.RequestIDsFromContext(r.Context())
		ids = append(ids, v)
		return response(503), nil
	}))
	a, _ := raw.New("https://example.test", raw.WithHTTPClient(w))
	b, _ := raw.New("https://example.test", raw.WithHTTPClient(w))
	for _, client := range []*raw.Client{a, b} {
		r, err := client.Do(t.Context(), "auth.info", nil, "", "")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	if ids[0].SessionID == ids[1].SessionID || ids[0].RequestID == ids[1].RequestID {
		t.Fatal(ids)
	}
	if _, err := a.Do(t.Context(), "auth.info", nil, "", ""); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal(err)
	}
	other, _ := controller(t, cfg)
	otherW := wrap(t, other, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	r, err := rpc(t, otherW, "auth.info")
	if err != nil {
		t.Fatal("separate controller inherited state", err)
	}
	r.Body.Close()
}

func TestControllerCopiesConfigBehavior(t *testing.T) {
	cfg := breakerConfig()
	cfg.MaxWait = 0
	cfg.Breaker.FailureThreshold = 1
	cfg.PerOperationRates["auth.info"] = RateConfig{true, 1, 1}
	c, clock := controller(t, cfg)
	cfg.PerOperationRates["auth.info"] = RateConfig{true, 100, 100}
	cfg.Breaker.FailureStatuses[0] = 401
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	r, err := rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = rpc(t, w, "auth.info"); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal("caller changed bucket", err)
	}
	clock.advance(time.Second)
	w = wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(500), nil }))
	r, err = rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = rpc(t, w, "documents.info"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal("caller changed failure statuses", err)
	}
}

func TestGlobalAndOperationBucketsReserveTogether(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxWait = 0
	cfg.Rate = RateConfig{true, 1, 2}
	cfg.PerOperationRates["auth.info"] = RateConfig{true, 1, 1}
	c, clock := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	r, err := rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = rpc(t, w, "auth.info"); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal(err)
	}
	r, err = rpc(t, w, "documents.info")
	if err != nil {
		t.Fatal("RPC denial spent global token", err)
	}
	r.Body.Close()
	if _, err = rpc(t, w, "documents.info"); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal(err)
	}
	clock.advance(time.Second)
	r, err = rpc(t, w, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
}

func TestHalfOpenRateWaitDoesNotReserveProbe(t *testing.T) {
	cfg := breakerConfig()
	cfg.Breaker.FailureThreshold = 1
	cfg.Rate = RateConfig{true, 1, 1}
	cfg.MaxWait = 2 * time.Second
	queued := make(chan Event, 1)
	cfg.Observer = func(_ context.Context, e Event) {
		if e.Kind == EventQueued {
			queued <- e
		}
	}
	c, clock := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(503), nil }))
	mustResponse(t, w, t.Context())
	clock.advance(30 * time.Second)
	// Replenished tokens can still be spent by another configured operation before its probe.
	c.mu.Lock()
	c.global.tokens = 0
	c.global.last = clock.Now()
	c.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := w.Do(request(t, ctx)); done <- err }()
	receive(t, queued)
	c.mu.Lock()
	if c.probes != 0 || c.inFlight != 0 {
		t.Error("rate waiter reserved permits")
	}
	c.mu.Unlock()
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestStorageAlwaysUsesStorageGroup(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxWait = 0
	cfg.PerOperationRates["storage"] = RateConfig{true, 1, 1}
	var mu sync.Mutex
	var operations []string
	cfg.Observer = func(_ context.Context, e Event) {
		mu.Lock()
		defer mu.Unlock()
		operations = append(operations, e.Operation)
	}
	c, _ := controller(t, cfg)
	storage, err := c.WrapStorage(doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	if err != nil {
		t.Fatal(err)
	}
	r, err := rpc(t, storage, "auth.info")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = rpc(t, storage, "documents.info"); !errors.Is(err, ErrAdmissionTimeout) {
		t.Fatal("raw metadata bypassed storage bucket", err)
	}
	for _, op := range operations {
		if op != "storage" {
			t.Fatal(fmt.Sprint(operations))
		}
	}
}

func TestDecodeFailureDoesNotCountAsBreakerFailure(t *testing.T) {
	cfg := breakerConfig()
	cfg.Breaker.FailureThreshold = 1
	c, _ := controller(t, cfg)
	w := wrap(t, c, doerFunc(func(*http.Request) (*http.Response, error) { return response(200), nil }))
	client, err := raw.New("https://example.test", raw.WithHTTPClient(w))
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := client.Call(t.Context(), "auth.info", nil, &out); err == nil {
		t.Fatal("invalid JSON was accepted")
	}
	// Availability was established at headers; decode must not open the breaker.
	r, err := client.Do(t.Context(), "auth.info", nil, "", "")
	if err != nil {
		t.Fatal("decode failure opened circuit", err)
	}
	r.Body.Close()
}
