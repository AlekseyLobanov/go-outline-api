package outline

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type correlationDoer func(*http.Request) (*http.Response, error)

func (f correlationDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestFacadeCorrelation(t *testing.T) {
	var first RequestIDs
	calls := 0
	ctx := ContextWithTraceID(ContextWithRequestID(ContextWithSessionID(t.Context(), "session"), "request"), "trace")
	c, err := New("https://example.test", WithSessionID("option"), WithHTTPClient(correlationDoer(func(r *http.Request) (*http.Response, error) {
		ids, ok := RequestIDsFromContext(r.Context())
		op, opOK := RequestOperation(r.Context())
		if !ok || !opOK || op != "auth.info" || ids != (RequestIDs{SessionID: "session", RequestID: "request", TraceID: "trace"}) {
			t.Fatal(ids, op)
		}
		if calls == 0 {
			first = ids
		} else if ids.SessionID != first.SessionID {
			t.Fatal("second session")
		}
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"user":{},"team":{}}}`))}, nil
	})), WithObserver(func(ctx context.Context, _ RequestEvent) {
		if _, ok := RequestIDsFromContext(ctx); !ok {
			t.Fatal("observer metadata missing")
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Auth.Info(ctx); err != nil {
		t.Fatal(err)
	}
	if err = c.Raw().Call(ctx, "auth.info", nil, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
