package raw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// HTTPDoer executes an HTTP request. Custom implementations must not forward
// credentials across origins and must expose redirects to callers.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// RequestEvent is emitted after headers arrive or a transport call fails.
// Duration excludes reading the response body. Callbacks may run concurrently.
type RequestEvent struct {
	Operation  string
	Duration   time.Duration
	StatusCode int
	Outcome    string
}

type Client struct {
	base       string
	token      string
	http       HTTPDoer
	observer   func(context.Context, RequestEvent)
	session    string
	sessionSet bool
	newID      func() (uuid.UUID, error)
}

type Option func(*Client)

func WithToken(token string) Option    { return func(c *Client) { c.token = token } }
func WithHTTPClient(h HTTPDoer) Option { return func(c *Client) { c.http = h } }
func WithObserver(f func(context.Context, RequestEvent)) Option {
	return func(c *Client) { c.observer = f }
}

// New accepts the instance URL or its API root, including a deployment prefix.
func New(baseURL string, options ...Option) (*Client, error) {
	return newWithIDs(baseURL, uuid.NewV7, options...)
}

func newWithIDs(baseURL string, newID func() (uuid.UUID, error), options ...Option) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("outline: expected an HTTP(S) instance or API URL without credentials, query or fragment")
	}
	base := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(base, "/api") {
		base += "/api"
	}
	c := &Client{base: base, http: http.DefaultClient, newID: newID}
	for _, opt := range options {
		if opt != nil {
			opt(c)
		}
	}
	if c.http == nil {
		return nil, errors.New("outline: a nil HTTP client was supplied")
	}
	if h, ok := c.http.(*http.Client); ok {
		if h == nil {
			return nil, errors.New("outline: a nil HTTP client was supplied")
		}
		// The application owns h; never mutate its redirect policy. Returning
		// the original redirect avoids adding credentials to a storage request.
		singleHop := *h
		singleHop.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c.http = &singleHop
	}
	if !c.sessionSet {
		id, err := c.newID()
		if err != nil {
			return nil, fmt.Errorf("outline: generate session ID: %w", err)
		}
		c.session = id.String()
	}
	if !validCorrelationValue(c.session) {
		return nil, errors.New("outline: invalid Session-Id header value")
	}
	return c, nil
}

var operationPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*\.[A-Za-z][A-Za-z0-9_]*$`)

// Do sends one RPC and returns the raw response. The caller owns Body even
// for non-2xx statuses. Restricting operation to an RPC name prevents an
// absolute or relative URL from changing where the token is sent.
func (c *Client) Do(ctx context.Context, operation string, body io.Reader, contentType, accept string) (*http.Response, error) {
	if !operationPattern.MatchString(operation) {
		return nil, fmt.Errorf("outline: invalid operation %q", operation)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+operation, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	correlated, err := c.correlate(req, operation)
	if err != nil { // No next layer owns the request on correlation failure.
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	req = correlated
	ctx = req.Context()
	start := time.Now()
	resp, err := c.http.Do(req)
	if err == nil && (resp == nil || resp.Body == nil) {
		err = errors.New("outline: transport returned an incomplete response")
	}
	if c.observer != nil {
		e := RequestEvent{Operation: operation, Duration: time.Since(start), Outcome: "transport_error"}
		if resp != nil {
			e.StatusCode = resp.StatusCode
			if err == nil {
				e.Outcome = "success"
				if resp.StatusCode >= 400 {
					e.Outcome = "http_error"
				}
			}
		}
		c.observer(ctx, e)
	}
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil, fmt.Errorf("outline %s: %w", operation, err)
	}
	return resp, nil
}

var (
	ErrNotFound     = errors.New("outline: not found")
	ErrConflict     = errors.New("outline: conflict")
	ErrRateLimited  = errors.New("outline: rate limited")
	ErrUnauthorized = errors.New("outline: unauthenticated")
	ErrForbidden    = errors.New("outline: forbidden")
)

type APIError struct {
	Operation  string
	StatusCode int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("outline %s: HTTP %d %s: %s", e.Operation, e.StatusCode, e.Code, e.Message)
}

func (e *APIError) Is(target error) bool {
	switch e.StatusCode {
	case 401:
		return target == ErrUnauthorized
	case 403:
		return target == ErrForbidden
	case 404:
		return target == ErrNotFound
	case 409:
		return target == ErrConflict
	case 429:
		return target == ErrRateLimited
	default:
		return false
	}
}

// DecodeError consumes and closes a failed HTTP response. Unstructured error
// bodies from proxies are never copied into errors or instrumentation.
func DecodeError(operation string, resp *http.Response) error {
	defer resp.Body.Close()
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload)
	e := &APIError{Operation: operation, StatusCode: resp.StatusCode, Code: payload.Error, Message: payload.Message}
	s := resp.Header.Get("Retry-After")
	if n, err := strconv.ParseUint(s, 10, 32); err == nil {
		e.RetryAfter = time.Duration(n) * time.Second
	} else if t, err := http.ParseTime(s); err == nil {
		e.RetryAfter = max(time.Duration(0), time.Until(t))
	}
	return e
}

// Response retains the successful body and HTTP metadata. The underlying
// HTTP body has already been closed.
type Response[T any] struct {
	StatusCode int
	Header     http.Header
	Body       T
	// RawJSON includes additive or edition-specific fields absent from the Go model.
	RawJSON json.RawMessage
}

func (c *Client) decode(ctx context.Context, operation string, body io.Reader, contentType string, out any, capture *bytes.Buffer) (*http.Response, error) {
	resp, err := c.Do(ctx, operation, body, contentType, "application/json")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, DecodeError(operation, resp)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode != http.StatusNoContent {
		var reader io.Reader = resp.Body
		if capture != nil {
			reader = io.TeeReader(reader, capture)
		}
		decoder := json.NewDecoder(reader)
		if err := decoder.Decode(out); err != nil {
			return nil, fmt.Errorf("outline %s: decode response: %w", operation, err)
		}
		if capture != nil {
			capture.Truncate(int(decoder.InputOffset()))
		}
	}
	return resp, nil
}

func (c *Client) jsonCall(ctx context.Context, operation string, in, out any, capture *bytes.Buffer) (*http.Response, error) {
	encoded, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("outline %s: encode request: %w", operation, err)
	}
	if in == nil {
		encoded = []byte("{}")
	}
	return c.decode(ctx, operation, bytes.NewReader(encoded), "application/json", out, capture)
}

// Call executes a JSON RPC, decoding the whole response envelope into out.
// Use Do for binary or streaming responses. Both methods perform one attempt.
func (c *Client) Call(ctx context.Context, operation string, in, out any) error {
	_, err := c.jsonCall(ctx, operation, in, out, nil)
	return err
}

func invoke[T any](ctx context.Context, c *Client, operation string, in any) (*Response[T], error) {
	var body T
	var capture bytes.Buffer
	httpResponse, err := c.jsonCall(ctx, operation, in, &body, &capture)
	if err != nil {
		return nil, err
	}
	return &Response[T]{StatusCode: httpResponse.StatusCode, Header: httpResponse.Header, Body: body, RawJSON: capture.Bytes()}, nil
}
