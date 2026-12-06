package outline

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// HTTPDoer is implemented by *http.Client. Custom implementations must honor
// context cancellation and leave API redirects to the caller.
type HTTPDoer = raw.HTTPDoer

// RequestEvent describes one logical call of the installed API HTTPDoer.
type RequestEvent = raw.RequestEvent

// APIError is a structured Outline error and can be extracted with errors.As.
type APIError = raw.APIError

// Common classes of Outline errors, suitable for errors.Is.
var (
	ErrNotFound     = raw.ErrNotFound
	ErrConflict     = raw.ErrConflict
	ErrRateLimited  = raw.ErrRateLimited
	ErrUnauthorized = raw.ErrUnauthorized
	ErrForbidden    = raw.ErrForbidden
)

type options struct {
	rpc     []raw.Option
	storage HTTPDoer
}

// Option configures a Client.
type Option func(*options)

// WithToken sets a Bearer token for Outline API calls.
func WithToken(token string) Option {
	return func(o *options) { o.rpc = append(o.rpc, raw.WithToken(token)) }
}

// WithHTTPClient sets the HTTP client for Outline RPCs. A Resty client can
// share its underlying *http.Client; Resty request middleware runs only when
// invoking Resty itself.
func WithHTTPClient(doer HTTPDoer) Option {
	return func(o *options) { o.rpc = append(o.rpc, raw.WithHTTPClient(doer)) }
}

// WithObserver registers a synchronous callback for logical API HTTPDoer calls.
// The observer must be safe to call concurrently.
func WithObserver(observer func(context.Context, RequestEvent)) Option {
	return func(o *options) { o.rpc = append(o.rpc, raw.WithObserver(observer)) }
}

// WithStorageHTTPClient sets the client for signed storage URLs. Supply an
// unauthenticated client with the necessary proxy or TLS settings. The default
// uses the standard transport and has no cookie jar or default credentials.
// For custom doers, redirects must be returned to the caller.
func WithStorageHTTPClient(doer HTTPDoer) Option {
	return func(o *options) { o.storage = doer }
}

// Client shares one RPC configuration across its services. It may be reused
// concurrently when the injected HTTP clients and observer are concurrency-safe.
type Client struct {
	Auth        AuthService
	Collections CollectionsService
	Documents   DocumentsService
	Attachments AttachmentsService
	rpc         *raw.Client
}

// New accepts the URL of an Outline instance or its /api endpoint.
func New(baseURL string, opts ...Option) (*Client, error) {
	cfg := options{storage: &http.Client{}}
	for _, opt := range opts {
		if opt == nil {
			return nil, errors.New("outline: nil option")
		}
		opt(&cfg)
	}
	if h, ok := cfg.storage.(*http.Client); cfg.storage == nil || (ok && h == nil) {
		return nil, errors.New("outline: nil storage HTTP client")
	}
	rpc, err := raw.New(baseURL, cfg.rpc...)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("outline: parse instance URL: %w", err)
	}
	return &Client{
		rpc:         rpc,
		Auth:        AuthService{rpc: rpc},
		Collections: CollectionsService{rpc: rpc},
		Documents:   DocumentsService{rpc: rpc},
		Attachments: AttachmentsService{rpc: rpc, base: base, storage: storageClient(cfg.storage)},
	}, nil
}

// Raw returns the low-level API client using this client's configuration.
func (c *Client) Raw() *raw.Client { return c.rpc }

// User identifies the authenticated user.
type User struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Team identifies the workspace of the authenticated user.
type Team struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// AuthInfo contains the identity available to the supplied credentials.
type AuthInfo struct {
	User User `json:"user"`
	Team Team `json:"team"`
}

// AuthService retrieves information about the current credentials.
type AuthService struct{ rpc *raw.Client }

// Info performs auth.info.
func (s AuthService) Info(ctx context.Context) (*AuthInfo, error) {
	return dataCall[AuthInfo](ctx, s.rpc, "auth.info", struct{}{})
}

func dataCall[T any](ctx context.Context, rpc *raw.Client, op string, in any) (*T, error) {
	var result struct {
		Data *T `json:"data"`
	}
	if err := rpc.Call(ctx, op, in, &result); err != nil {
		return nil, err
	}
	if result.Data == nil {
		return nil, fmt.Errorf("outline: %s returned no data", op)
	}
	return result.Data, nil
}
