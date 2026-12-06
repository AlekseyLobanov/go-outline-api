package raw

import (
	"context"
	"fmt"
	"net/http"
)

// SDK correlation headers are not authentication or W3C traceparent headers.
const (
	HeaderSessionID = "Session-Id"
	HeaderRequestID = "X-Request-Id"
	HeaderTraceID   = "Trace-Id"
)

// RequestIDs is the immutable correlation snapshot of a logical RPC.
type RequestIDs struct{ SessionID, RequestID, TraceID string }

type correlationKey uint8

const (
	sessionKey correlationKey = iota
	requestKey
	traceKey
	resolvedKey
	operationKey
)

// WithSessionID overrides the automatically generated client session, including with an empty string.
func WithSessionID(id string) Option { return func(c *Client) { c.session = id; c.sessionSet = true } }

// ContextWithSessionID overrides the session for RPCs using ctx.
func ContextWithSessionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionKey, id)
}

// ContextWithRequestID overrides the logical request ID for RPCs using ctx.
func ContextWithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestKey, id)
}

// ContextWithTraceID groups RPCs using ctx under an explicit trace ID.
func ContextWithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceKey, id)
}

// RequestIDsFromContext returns a resolved snapshot inside an RPC doer or observer.
// Setting an override alone does not create a resolved snapshot.
func RequestIDsFromContext(ctx context.Context) (RequestIDs, bool) {
	v, ok := ctx.Value(resolvedKey).(RequestIDs)
	return v, ok
}

// RequestOperation returns the RPC name inside an RPC doer or observer.
func RequestOperation(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(operationKey).(string)
	return v, ok
}

func validCorrelationValue(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] < 32 && s[i] != '\t') || s[i] == 127 {
			return false
		}
	}
	return true
}

func (c *Client) correlate(req *http.Request, operation string) (*http.Request, error) {
	ctx := req.Context()
	ids := RequestIDs{SessionID: c.session}
	for _, field := range []struct {
		key    correlationKey
		header string
		value  *string
	}{
		{sessionKey, HeaderSessionID, &ids.SessionID}, {requestKey, HeaderRequestID, &ids.RequestID}, {traceKey, HeaderTraceID, &ids.TraceID},
	} {
		if value, ok := ctx.Value(field.key).(string); ok {
			*field.value = value
		} else if field.key != sessionKey {
			id, err := c.newID()
			if err != nil {
				return nil, fmt.Errorf("outline: generate %s: %w", field.header, err)
			}
			*field.value = id.String()
		}
		if !validCorrelationValue(*field.value) {
			return nil, fmt.Errorf("outline: invalid %s header value", field.header)
		}
		req.Header.Set(field.header, *field.value)
	}
	ctx = context.WithValue(ctx, resolvedKey, ids)
	ctx = context.WithValue(ctx, operationKey, operation)
	return req.WithContext(ctx), nil
}
