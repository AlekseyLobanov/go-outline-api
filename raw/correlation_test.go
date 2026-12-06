package raw

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestCorrelationDefaults(t *testing.T) {
	var seen []RequestIDs
	c := newClient(t, WithHTTPClient(roundTrip(func(r *http.Request) (*http.Response, error) {
		ids, ok := RequestIDsFromContext(r.Context())
		if !ok {
			t.Fatal("missing resolved IDs")
		}
		op, ok := RequestOperation(r.Context())
		if !ok || op != "auth.info" {
			t.Fatal(op, ok)
		}
		if ids.SessionID != r.Header.Get(HeaderSessionID) || ids.RequestID != r.Header.Get(HeaderRequestID) || ids.TraceID != r.Header.Get(HeaderTraceID) {
			t.Fatal("headers differ from metadata")
		}
		for _, id := range []string{ids.SessionID, ids.RequestID, ids.TraceID} {
			v, err := uuid.Parse(id)
			if err != nil || v.Version() != 7 {
				t.Fatalf("not UUIDv7: %q", id)
			}
		}
		seen = append(seen, ids)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})))
	for range 2 {
		if err := c.Call(t.Context(), "auth.info", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if seen[0].SessionID != seen[1].SessionID || seen[0].RequestID == seen[1].RequestID || seen[0].TraceID == seen[1].TraceID || seen[0].RequestID == seen[0].TraceID {
		t.Fatal(seen)
	}
	if _, ok := RequestIDsFromContext(t.Context()); ok {
		t.Fatal("caller context mutated")
	}
}

func TestCorrelationOverrides(t *testing.T) {
	for _, session := range []string{"context-session", ""} {
		t.Run(session, func(t *testing.T) {
			ctx := ContextWithTraceID(ContextWithRequestID(ContextWithSessionID(t.Context(), session), "request"), "trace")
			if _, ok := RequestIDsFromContext(ctx); ok {
				t.Fatal("override is not a resolved snapshot")
			}
			if _, ok := RequestOperation(ctx); ok {
				t.Fatal("unexpected operation")
			}
			c := newClient(t, WithSessionID("option-session"), WithHTTPClient(roundTrip(func(r *http.Request) (*http.Response, error) {
				ids, _ := RequestIDsFromContext(r.Context())
				if ids != (RequestIDs{session, "request", "trace"}) {
					t.Fatal(ids)
				}
				if v, ok := r.Header[http.CanonicalHeaderKey(HeaderSessionID)]; !ok || len(v) != 1 || v[0] != session {
					t.Fatal(r.Header)
				}
				return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
			})))
			if err := c.Call(ctx, "auth.info", nil, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
	c := newClient(t, WithSessionID(""), WithHTTPClient(roundTrip(func(r *http.Request) (*http.Response, error) {
		ids, _ := RequestIDsFromContext(r.Context())
		if ids.SessionID != "" {
			t.Fatal(ids)
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})))
	if err := c.Call(t.Context(), "auth.info", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCorrelationHookContext(t *testing.T) {
	var wire RequestIDs
	c := newClient(t, WithHTTPClient(roundTrip(func(r *http.Request) (*http.Response, error) {
		wire, _ = RequestIDsFromContext(r.Context())
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})), WithObserver(func(ctx context.Context, e RequestEvent) {
		ids, ok := RequestIDsFromContext(ctx)
		op, _ := RequestOperation(ctx)
		if !ok || ids != wire || op != e.Operation {
			t.Fatal(ids, wire, op)
		}
	}))
	if err := c.Call(t.Context(), "auth.info", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCorrelationConcurrentCalls(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	ctx := ContextWithTraceID(ContextWithSessionID(t.Context(), "session"), "trace")
	c := newClient(t, WithHTTPClient(roundTrip(func(r *http.Request) (*http.Response, error) {
		ids, _ := RequestIDsFromContext(r.Context())
		mu.Lock()
		defer mu.Unlock()
		if seen[ids.RequestID] || ids.TraceID != "trace" || ids.SessionID != "session" {
			t.Error(ids)
		}
		seen[ids.RequestID] = true
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})))
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Call(ctx, "auth.info", nil, nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

type correlationBody struct{ reads, closes int }

func (b *correlationBody) Read([]byte) (int, error) { b.reads++; return 0, io.EOF }
func (b *correlationBody) Close() error             { b.closes++; return nil }

func TestCorrelationInvalidHeader(t *testing.T) {
	for _, bad := range []string{"secret\r\nInjected: yes", "secret\x00", "secret\x7f"} {
		for _, override := range []func(context.Context, string) context.Context{ContextWithSessionID, ContextWithRequestID, ContextWithTraceID} {
			b := &correlationBody{}
			c := newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("delegate called"); return nil, nil })))
			_, err := c.Do(override(t.Context(), bad), "auth.info", b, "", "")
			if err == nil || strings.Contains(err.Error(), "secret") || b.reads != 0 || b.closes != 1 {
				t.Fatal(err, b)
			}
		}
	}
}

func TestCorrelationRequestBodyOwnership(t *testing.T) {
	want := errors.New("entropy unavailable")
	b := &correlationBody{}
	c := newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("delegate called"); return nil, nil })))
	c.newID = func() (uuid.UUID, error) { return uuid.Nil, want }
	_, err := c.Do(t.Context(), "auth.info", b, "", "")
	if !errors.Is(err, want) || b.closes != 1 || b.reads != 0 {
		t.Fatal(err, b)
	}
	_, err = newWithIDs("https://example.test", func() (uuid.UUID, error) { return uuid.Nil, want })
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
}

func TestCorrelationEmptyRequestAndTraceOverrides(t *testing.T) {
	c := newClient(t, WithHTTPClient(roundTrip(func(r *http.Request) (*http.Response, error) {
		ids, ok := RequestIDsFromContext(r.Context())
		if !ok || ids.RequestID != "" || ids.TraceID != "" {
			t.Fatal(ids)
		}
		for _, header := range []string{HeaderRequestID, HeaderTraceID} {
			v, present := r.Header[http.CanonicalHeaderKey(header)]
			if !present || len(v) != 1 || v[0] != "" {
				t.Fatal(r.Header)
			}
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})))
	ctx := ContextWithTraceID(ContextWithRequestID(t.Context(), ""), "")
	if err := c.Call(ctx, "auth.info", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCorrelationTraceGenerationFailure(t *testing.T) {
	want := errors.New("entropy unavailable")
	calls := 0
	c := newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("delegate called"); return nil, nil })))
	c.newID = func() (uuid.UUID, error) {
		calls++
		if calls == 2 {
			return uuid.Nil, want
		}
		return uuid.NewV7()
	}
	body := &correlationBody{}
	_, err := c.Do(t.Context(), "auth.info", body, "", "")
	if !errors.Is(err, want) || calls != 2 || body.closes != 1 || body.reads != 0 {
		t.Fatal(err, calls, body)
	}
}
