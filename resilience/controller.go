package resilience

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// Controller owns a single explicitly selected group of limits and failures.
// Share it only across calls that should share quotas and availability state.
// Use separate controllers for API and storage traffic.
type Controller struct {
	state                       State
	epoch                       uint64
	failures, successes, probes uint32
	lastFailure, openUntil      time.Time
	inFlight, pending           int
	global                      *bucket
	rates                       map[string]*bucket
	cooldowns                   map[string]time.Time
	nextCleanup                 time.Time
	cfg                         Config
	mu                          sync.Mutex
	changed                     chan struct{}
	clock                       clock
}

// New copies and validates cfg. It starts no background operations.
func New(cfg Config) (*Controller, error) {
	copied, err := copyConfig(cfg)
	if err != nil {
		return nil, err
	}
	c := &Controller{cfg: copied, changed: make(chan struct{}), clock: systemClock{}, rates: make(map[string]*bucket)}
	c.state = StateDisabled
	if copied.Breaker.Enabled {
		c.state = StateClosed
	}
	c.global = newBucket(copied.Rate)
	for op, rate := range copied.PerOperationRates {
		if b := newBucket(rate); b != nil {
			c.rates[op] = b
		}
	}
	if copied.Cooldown.Enabled {
		c.cooldowns = make(map[string]time.Time)
	}
	return c, nil
}

// Wrap decorates a logical API doer. A concrete http.Client is copied and its
// automatic redirects disabled; custom doers must enforce this themselves.
func (c *Controller) Wrap(base raw.HTTPDoer) (raw.HTTPDoer, error) { return c.wrap(base, false) }

// WrapStorage decorates a storage doer using the fixed storage operation group.
// It adds no headers; concrete http.Client cookies and redirects are disabled.
func (c *Controller) WrapStorage(base raw.HTTPDoer) (raw.HTTPDoer, error) { return c.wrap(base, true) }

func (c *Controller) wrap(base raw.HTTPDoer, storage bool) (raw.HTTPDoer, error) {
	if base == nil {
		return nil, errors.New("outline resilience: nil HTTP doer")
	}
	if client, ok := base.(*http.Client); ok {
		if client == nil {
			return nil, errors.New("outline resilience: nil HTTP client")
		}
		clone := *client
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if storage {
			clone.Jar = nil
		}
		base = &clone
	}
	return &wrapper{controller: c, base: base, storage: storage}, nil
}

type wrapper struct {
	controller *Controller
	base       raw.HTTPDoer
	storage    bool
}

func (w *wrapper) Do(req *http.Request) (resp *http.Response, err error) {
	op := "storage"
	if !w.storage {
		var ok bool
		op, ok = raw.RequestOperation(req.Context())
		if !ok {
			op = "unknown"
		}
	}
	p, err := w.controller.acquire(req.Context(), op)
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	handedOff := false
	delegated := false
	defer func() {
		if !delegated && req.Body != nil {
			_ = req.Body.Close()
		}
		if !handedOff {
			p.finish(nil, nil, true)
			p.release()
		}
	}()
	if p.stateEvent != nil {
		w.controller.emit(req.Context(), *p.stateEvent)
	}
	w.controller.emit(req.Context(), p.admitted)
	if err := req.Context().Err(); err != nil {
		return nil, p.cancelBeforeDelegate(err)
	}
	delegated = true
	resp, err = w.base.Do(req)
	p.finish(resp, err, false)
	if err == nil && resp != nil && resp.Body != nil {
		resp.Body = &releaseBody{ReadCloser: resp.Body, release: p.release}
		handedOff = true
	}
	return resp, err
}

type clock interface {
	Now() time.Time
	NewTimer(time.Duration) timer
}
type timer interface {
	C() <-chan time.Time
	Stop() bool
}
type systemClock struct{}

func (systemClock) Now() time.Time                 { return time.Now() }
func (systemClock) NewTimer(d time.Duration) timer { return systemTimer{time.NewTimer(d)} }

type systemTimer struct{ *time.Timer }

func (t systemTimer) C() <-chan time.Time { return t.Timer.C }
