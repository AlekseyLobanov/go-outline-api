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
	cfg     Config
	mu      sync.Mutex
	changed chan struct{}
	clock   clock
}

// New copies and validates cfg. It starts no background operations.
func New(cfg Config) (*Controller, error) {
	copied, err := copyConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Controller{cfg: copied, changed: make(chan struct{}), clock: systemClock{}}, nil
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

func (w *wrapper) Do(req *http.Request) (*http.Response, error) { return w.base.Do(req) }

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
