# Using the Outline Go client

Start with the high-level services for documents, collections and attachments. Use `client.Raw()` for individual RPCs, streaming exports and advanced filters. Both APIs share a transport.

[High-level API](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api) · [Raw RPC bindings](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api/raw) · [Call controls](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api/resilience)

## Services, search and raw RPCs

| Service | Operations |
|---|---|
| Auth | `Info(ctx)` returns the authenticated user and workspace. |
| Collections | `List(ctx)` and `ListPage(ctx, page)` return visible collections. `Tree(ctx, id)` returns the nested document structure with one RPC. |
| Documents | `Get`, `Create`, `List`, `ListPage`, `ReplaceMarkdown`, `AppendMarkdown`, `PrependMarkdown`, `PatchMarkdown`, `Search`, `SearchPage`. A zero CreateDocument.Publish creates a draft. Create a child with ParentDocumentID. |
| Attachments | `Upload(ctx, UploadOptions, io.Reader)` and `Download(ctx, id, io.Writer)`. Upload supports signed PUT and multipart POST. The caller supplies the byte length. If registration succeeds but transfer fails, the returned attachment may be available for cleanup. |
| Raw | `client.Raw()` or `raw.New(...)`, named methods, JSON envelopes, export streams and multipart document import. `raw.Operations()` lists the supported RPCs. |

```go
for hit, err := range client.Documents.Search(ctx, outline.SearchOptions{
    Query: "migration", PageSize: 25,
}) {
    if err != nil { return err }
    fmt.Println(hit.Document.Title, hit.Context)
    if hit.Document.ID == wantedID { break }
}
```

The iterator preserves filters on later pages. A break prevents the next fetch. Use SearchPage and PageRequest to fetch exactly one batch. Offset pagination sees the server's current data on each request.

Search hits use the same Markdown document contract as Get and ListPage:
`id`, `text` and `revision` must be present. Empty text and revision zero are
valid; an incomplete document returns an error. Document URLs prefer the
server's `path`, falling back to `url`. Context and ranking remain unchanged.

```go
res, err := client.Raw().DocumentsInfo(ctx, raw.DocumentsInfoRequest{Id: &id})
if err != nil { return err }
fmt.Println(res.StatusCode, res.Body.Data)

file, err := client.Raw().DocumentsExportStream(
    ctx, raw.DocumentsExportRequest{Id: id}, "text/markdown",
)
if err != nil { return err }
defer file.Body.Close()
_, err = io.Copy(dst, file.Body)
return err
```

The export media type can change to a ZIP when the server includes attachments. Inspect Content-Type. For nested export, StartDocumentsExport returns a FileOperation. DocumentsImport accepts an io.Reader. On successful named JSON calls, RawJSON also retains response fields the typed model does not describe. A typed JSON method converts a non-success status to *APIError. Raw Do exposes the unprocessed HTTP response including its status and transfers ownership of Body.Close to the caller.

## Editing Markdown

`Get` returns the document ID, current revision and Markdown body without the title. Pass the revision to a subsequent edit of shared content.

```go
import (
    "context"
    "errors"
    "fmt"

    outline "github.com/AlekseyLobanov/go-outline-api"
)

func edit(ctx context.Context, url, token, id, text string) error {
    c, err := outline.New(url, outline.WithToken(token))
    if err != nil { return err }
    doc, err := c.Documents.Get(ctx, id)
    if err != nil { return err }
    _, err = c.Documents.ReplaceMarkdown(ctx, doc.ID, text, outline.IfRevision(doc.Revision))
    if errors.Is(err, outline.ErrConflict) {
        return fmt.Errorf("document changed since revision %d: %w", doc.Revision, err)
    }
    return err
}
```

### Links to uploaded files

Outline v1.13.0 parses an internal attachment link as a block. Place each native attachment link in its own paragraph, with a blank line separating it from surrounding text. The client sends the Markdown verbatim.

## Revision checks and pagination

```go
for doc, err := range client.Documents.List(ctx, outline.ListDocumentsOptions{
    CollectionID: collectionID, ParentDocumentID: parentID, PageSize: 25,
}) {
    if err != nil { return err }
    fmt.Println(doc.ID, doc.Title, doc.Revision)
}

doc, err := client.Documents.Get(ctx, id)
if err != nil { return err }
doc, err = client.Documents.AppendMarkdown(ctx, id, "\n\nNew paragraph",
    outline.IfRevision(doc.Revision))
if err != nil { return err }
doc, err = client.Documents.PrependMarkdown(ctx, id, "Introduction\n\n",
    outline.IfRevision(doc.Revision))
if err != nil { return err }
_, err = client.Documents.PatchMarkdown(ctx, id, "New paragraph", "Revised paragraph",
    outline.IfRevision(doc.Revision))
return err
```

`ListPage(ctx, options, PageRequest)` fetches one batch. List and ListPage use
Outline's default document visibility/status rules. Use Raw().DocumentsList for
advanced filters and sorting. Iteration preserves filters and stops fetching on
break, error or cancellation. Offset pagination is not a consistent snapshot:
concurrent inserts, deletes or sorting changes can skip or repeat items.

AppendMarkdown, PrependMarkdown and PatchMarkdown require IfRevision, including
revision zero. Missing or negative revisions fail locally. ReplaceMarkdown keeps
its existing unconditional behavior when IfRevision is omitted. For shared edits,
always pass the revision from Get. The client performs no read-modify-write cycle,
implicit merge, retry or rebase. Read fresh state and let the caller decide how
to handle ErrConflict.

The new edits use Outline's native editMode, sending Markdown verbatim. Append
can join the last paragraph; a leading blank line requests a new block. Prepend
can join the first paragraph; end the supplied text with a blank line for a new
block. Patch replaces the first matching occurrence in the server's serialized
Markdown, is case-sensitive, and accepts an empty replacement to delete text.
An empty find string is rejected locally. On the tested v1.13.0 server, a missing
match returns HTTP 404 not_found, even though the document exists. Read the
current Markdown before choosing a match. Outline may normalize rich editor content when converting it to Markdown.

After a timeout, connection loss or response decoding failure, a write may have
committed. Do not retry append/prepend/patch blindly. Read the document again and
compare its revision and normalized contents with the intended change. A changed
revision alone does not identify which writer committed. If intervening edits
make the result unclear, surface it for caller reconciliation. The same applies
to an upload: registration or bytes may have persisted even when the response was
lost. Errors preserve context cancellation and underlying transport causes.

In raw bindings, RevisionsExport returns `Data *string` for JSON exports;
RevisionsExportStream negotiates a file. CollectionsImport returns `Success *bool`, acknowledging a background import rather than returning a FileOperation.
Callers must separately verify imported collections and documents. These types
correct the upstream schema's incompatible response envelopes.

## HTTP and instrumentation

Pass a *http.Client to WithHTTPClient, or implement Do(*http.Request) (*http.Response, error). The client also accepts a base URL ending in /api. Supply an application timeout or a context deadline. For a shared proxy, TLS transport or connection pool with Resty, pass GetClient() from v2 or Client() from v3. Calls through the underlying net/http client execute transport wrappers. Resty's high-level request/response middleware runs only when executing a Resty request.

WithObserver installs a synchronous callback per Outline RPC attempt. Operation, StatusCode, Outcome and Duration describe the HTTP exchange up to receipt of the headers. Streaming transfer and JSON decode errors travel back to the caller. Observers must support concurrent calls. WithStorageHTTPClient sets the unauthenticated HTTP client for signed file transfers; configure its proxy or trusted CAs separately. The client handles signed destinations and does not forward the Outline bearer token to storage.

Use errors.Is with ErrConflict, ErrNotFound, ErrUnauthorized, ErrForbidden and ErrRateLimited. Use errors.As to inspect *APIError and its RetryAfter. Context cancellation remains detectable through errors.Is.

## API correlation

API requests automatically carry UUIDv7 `Session-Id`, `X-Request-Id` and `Trace-Id`.
A session belongs to one raw client, including all services of its facade. Request
and automatic trace IDs are generated independently for each logical RPC. Use
`WithSessionID` or `ContextWithSessionID`, `ContextWithRequestID` and
`ContextWithTraceID` for explicit overrides (including empty strings). Overrides
need not be UUIDs; invalid HTTP header values are rejected without echoing them.
`RequestIDsFromContext` and `RequestOperation` expose resolved metadata inside the
HTTPDoer and observer. ID headers are never added to signed storage requests.
These are correlation headers, not authentication tokens or W3C traceparent.

## Optional logical call controls

```go
cfg := resilience.DefaultConfig() // every policy is disabled
cfg.InFlight.Enabled = true
cfg.InFlight.Max = 3
controller, err := resilience.New(cfg)
if err != nil { /* handle configuration error */ }
doer, err := controller.Wrap(&http.Client{Timeout: 30 * time.Second})
if err != nil { /* handle transport configuration error */ }
client, err := outline.New(instanceURL, outline.WithHTTPClient(doer))
if err != nil { /* handle client configuration error */ }
_ = client
```

Import `github.com/AlekseyLobanov/go-outline-api/resilience` alongside the client.
For breaker-only control, start with a fresh `DefaultConfig` and set only
`cfg.Breaker.Enabled = true`. In-flight, global rate, per-RPC rates, cooldown and
breaker each enable independently; `Config{}` passes calls through without limits.
See [the runnable local demonstration](../examples/resilience/main.go).

| Setting | DefaultConfig value (policies disabled) |
|---|---|
| `InFlight.Max` | 8 |
| `Rate.PerSecond`, `Rate.Burst` | 5, 2 (bucket starts full) |
| `PerOperationRates` | Fresh empty map, independent `Enabled` for each RPC |
| `MaxPending`, `MaxWait` | 32 waiters, 5 seconds total admission budget |
| `Cooldown.Fallback` | 1 second |
| `Breaker.FailureThreshold`, `Breaker.ResetAfter` | 5 failures, 30 seconds between failures |
| `Breaker.OpenFor` | 30 seconds |
| `Breaker.MaxProbes`, `Breaker.SuccessThreshold` | 1 concurrent probe, 1 non-failing probe response |
| `Breaker.FailureStatuses` | Fresh slice: 500, 502, 503, 504 |
| `Breaker.CountTransportErrors` | true; caller cancellation is always neutral |
| `Observer` | nil; no automatic logging or metrics |

Exported `Default*` constants are initial values, not hard limits. Change config
fields before `New`; it copies maps/slices and does not support hot reconfiguration.
Enabled limits must be positive, rates finite, wait budgets nonnegative. Values
of disabled policies are ignored. `MaxPending=0` forbids queueing; `MaxWait=0`
refuses unavailable admission immediately. Neither prevents an immediate free call.
No client execution timeout is added: configure the user HTTP client or context.

Admission checks context, then breaker, then availability and wait budget, and
finally queue capacity. A cooldown beyond the budget yields `ErrCooldown` even
with a full queue; another impossible wait yields `ErrAdmissionTimeout`. A call
that can wait but has no queue space yields `ErrQueueFull`. Open or exhausted
half-open breaker permits yield `ErrCircuitOpen`. Inspect `*AdmissionError` with
`errors.As`; its `Reason` unwraps for `errors.Is`, including context errors.
`NextAllowedAt` is provided when timing is known. A layer refusing a request
before delegation closes its request body once without reading it.

Global and per-RPC token buckets reserve tokens together with slots immediately
before delegation. Waiting for rate/cooldown holds neither an in-flight nor probe
slot; cancellation before delegation refunds tokens. Queue order is not strictly
FIFO. A rate of `10.0/3600` replenishes ten tokens per hour on average: Burst=2
allows two calls immediately plus nine in the next 54 minutes. It does **not**
enforce at most ten calls in any sliding hour. Strict hourly quotas require a
separate algorithm; other processes are not coordinated by this controller.

Cooldown applies after HTTP 429 to subsequent calls of that RPC. It parses
Retry-After seconds or HTTP dates without consuming the body, uses Fallback for
missing/invalid headers, never shortens an existing cooldown, and does not truncate
it to MaxWait. Expired records for all RPC names are removed lazily on subsequent
controller activity; no background goroutine or ticker is started.

The breaker counts consecutive failing final Do results in completion order;
a non-failing HTTP response resets the series, and a gap greater than ResetAfter
starts a new series at one. FailureStatuses fully replaces defaults: adding 429
or 401 makes that code a failure; an empty/nil slice counts no HTTP codes. With
CountTransportErrors=false, transport errors, nil responses and missing bodies
are neutral in Closed and HalfOpen. Caller cancellation is always neutral.
Neutral probes release their permits and retain accumulated successes.

After OpenFor, the next admitted call enters HalfOpen. At most MaxProbes run
concurrently. SuccessThreshold non-failing HTTP responses close the breaker;
a failing probe reopens it. A 401/429 outside FailureStatuses can therefore count
as availability recovery, while still being an application error. Probe permits
end when Do returns, independently of response Body. Old-generation results
cannot change the new breaker state. Body read and JSON decode errors do not
enter breaker statistics.

In-flight ownership lasts until response EOF, Close or terminal read error.
Raw/stream callers must close response bodies, including non-2xx bodies; JSON
methods do so internally. Delegate failures, incomplete responses and panics
release acquired permits; panics propagate. A stream held open still occupies
an in-flight slot even after its breaker probe has completed.

One admission calls the delegate exactly once. User-owned retry, hedging and
redirect loops may make multiple physical requests with the same IDs; controllers
cannot observe those attempts or promise physical RPS. The client has no retries,
backoff, body replay, attempt-ID or safe-to-retry classifier.

Sharing a controller between clients explicitly shares limits, cooldown and CB,
while their sessions stay separate. Use separate controllers for different servers,
auth quotas and API versus storage. `WrapStorage` always groups under `storage`,
even with raw metadata; it never derives keys from signed URLs. Concrete
`*http.Client` values are copied with redirects disabled; storage also drops the
cookie jar. A custom doer must enforce credential/redirect safety internally.

Resilience observers receive `queued`, `admitted`, `rejected`, `released`,
`state_changed` and `cooldown_set` snapshots with safe operation/state/reason fields.
They are synchronous, may run concurrently, and run outside controller locks.
Read IDs from the callback context; escape user overrides when logging and never
use UUIDs as metric labels. Existing `WithObserver` still observes the installed
HTTPDoer's final result up to headers, including local wrapper refusals; its
Duration includes admission wait. Use resilience events to distinguish no-send
refusals and wait time. `RequestEvent` fields and existing signatures are unchanged.

## Compatibility

The client targets Outline v1.13.0. RPC availability depends on the server edition, enabled features and caller permissions. The [capability manifest](../spec/capabilities.json) lists the bindings. See the [schema notes](../spec/README.md) for the pinned upstream specification and corrections.

The client uses the [AGPL-3.0-only license](../LICENSE). The upstream specification retains its [BSD-3-Clause license](../spec/LICENSE).
