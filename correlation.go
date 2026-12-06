package outline

import (
	"context"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// Correlation header names used for API requests only.
const (
	HeaderSessionID = raw.HeaderSessionID
	HeaderRequestID = raw.HeaderRequestID
	HeaderTraceID   = raw.HeaderTraceID
)

// RequestIDs is the resolved snapshot of a logical RPC.
type RequestIDs = raw.RequestIDs

// WithSessionID sets the session for this facade and its raw client.
func WithSessionID(id string) Option {
	return func(o *options) { o.rpc = append(o.rpc, raw.WithSessionID(id)) }
}

// ContextWithSessionID overrides the session for RPCs using ctx.
func ContextWithSessionID(ctx context.Context, id string) context.Context {
	return raw.ContextWithSessionID(ctx, id)
}

// ContextWithRequestID overrides the logical request ID for RPCs using ctx.
func ContextWithRequestID(ctx context.Context, id string) context.Context {
	return raw.ContextWithRequestID(ctx, id)
}

// ContextWithTraceID groups RPCs under an explicit trace.
func ContextWithTraceID(ctx context.Context, id string) context.Context {
	return raw.ContextWithTraceID(ctx, id)
}

// RequestIDsFromContext returns the resolved snapshot inside an RPC doer or observer.
func RequestIDsFromContext(ctx context.Context) (RequestIDs, bool) {
	return raw.RequestIDsFromContext(ctx)
}

// RequestOperation returns the RPC name inside an RPC doer or observer.
func RequestOperation(ctx context.Context) (string, bool) { return raw.RequestOperation(ctx) }
