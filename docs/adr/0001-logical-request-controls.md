# 0001: Correlation and controls belong to logical HTTP calls

Status: accepted for v1.1.

The raw client resolves UUIDv7 session/request/trace IDs before passing an API
request to the configured HTTPDoer. The facade shares that raw client; storage
transfers use a separate unauthenticated doer and receive no SDK ID headers.
Context overrides preserve empty strings. HTTP-invalid ID values fail locally.
Resolved metadata is supplied to existing observers without changing RequestEvent.

The optional resilience controller wraps the user's HTTPDoer. It owns explicitly
shared admission and breaker state, without global limiters or background workers.
One admission is one Do invocation: retries, hedging and redirects inside a custom
doer are invisible. The SDK provides no retry policy or request body replay.
In-flight ownership lasts through response body EOF/Close/error; breaker probes
finish at Do return. A layer rejecting a request before delegation closes its
request body without reading it. Configuration is copied and immutable after New.

API and storage use separate controllers. Storage grouping is always `storage`;
URLs, bearer tokens and signed query parameters never become state keys/events.
