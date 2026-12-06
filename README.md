# Go client for Outline

A typed Go client for Outline v1.13.0. Import `github.com/AlekseyLobanov/go-outline-api` for everyday operations, or its `raw` subpackage for all 153 operations in the pinned public specification and two document relationship operations. Both use the same HTTP client.

## Installation

Requires **Go 1.24 or newer**. In your Go module:

```sh
go get github.com/AlekseyLobanov/go-outline-api@latest
```

Import the facade as `outline`; the `raw` and optional `resilience` packages are
part of the same module. To select a specific published release, replace
`@latest` with its version.

## Quick start

Save this as `main.go` in your application. Set `OUTLINE_URL` to your Outline
instance URL and provide `OUTLINE_TOKEN` through the process environment or your
secret manager. This example only reads the authenticated identity.

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "time"

    outline "github.com/AlekseyLobanov/go-outline-api"
)

func main() {
    baseURL, token := os.Getenv("OUTLINE_URL"), os.Getenv("OUTLINE_TOKEN")
    if baseURL == "" || token == "" {
        log.Fatal("OUTLINE_URL and OUTLINE_TOKEN are required")
    }
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    client, err := outline.New(baseURL, outline.WithToken(token))
    if err != nil {
        log.Fatal("invalid Outline client configuration")
    }
    identity, err := client.Auth.Info(ctx)
    if err != nil {
        log.Fatal("auth.info failed; check configuration, permissions and server health")
    }
    fmt.Printf("user=%s workspace=%s\n", identity.User.ID, identity.Team.ID)
}
```

```sh
go run .
```

See the [runnable examples](examples/README.md) for document creation, Markdown
editing, attachments, instrumentation and logical call controls.

## API documentation

Go package reference on pkg.go.dev:

- [outline — facade](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api)
- [raw — typed RPC bindings](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api/raw)
- [resilience — optional call controls](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api/resilience)

Online reference availability depends on module publication and indexing. For
this checkout, including unpublished additions, read the local Go documentation:

```sh
go doc github.com/AlekseyLobanov/go-outline-api
go doc github.com/AlekseyLobanov/go-outline-api/raw.Client
go doc github.com/AlekseyLobanov/go-outline-api/resilience.Config
```

The sections below explain API behavior, compatibility and integration testing.
See also the [changelog](CHANGELOG.md) and [capability manifest](spec/capabilities.json).

## Features and production readiness

- **Stable v1 API and typed RPC coverage.** The facade handles common workflows;
  `raw` covers 153 pinned specification operations plus two relationship RPCs.
  Public root/raw signatures and `RequestEvent` remain compatible across v1.1.
- **Simple metrics and logger integration.** `WithObserver` supplies operation,
  status, outcome and header duration; resolved correlation IDs come from context.
  Connect the callback to your logger or metrics library without adopting an SDK
  logging backend. The [hooks example](examples/hooks/main.go) shows escaped IDs
  in error logs and Prometheus text samples without UUID metric labels. It is a
  sample integration, not a built-in metrics exporter.
- **Correlation and optional protection.** UUIDv7 session/request/trace IDs are
  automatic for API calls. Independently enable in-flight limits, global/per-RPC
  token buckets, 429 cooldown or a circuit breaker. A separate observer exposes
  admission and state events; the [resilience example](examples/resilience/main.go)
  demonstrates this against a local test server.
- **Explicit ownership and write safety.** Context deadlines and cancellation,
  typed errors with `errors.Is`/`errors.As`, revision-guarded Markdown edits and
  streamed file transfers fit application-controlled workflows. Storage transfers
  use a separate unauthenticated client without SDK correlation headers. Writes
  are not retried automatically; callers reconcile conflicts and unknown outcomes.
- **Verified behavior for the supported server.** The release checks include
  Go 1.24 and the current toolchain, race tests, reproducible generation and at
  least 70% full and handwritten coverage in every Go package. The v1.1 release
  gate passed 135 live RPC contracts on Outline v1.13.0 with persistent local
  storage; all 155 bindings have autonomous dispatch/model coverage. These are
  the concrete checks behind using the SDK in production for this server target.

**Remaining verification work:** fresh clean-server and S3 signed POST/PUT live
runs, mail/OAuth live scenarios, and verification of other Outline versions or
editions. The current profile declares [20 explicit integration exceptions](#integration-exceptions);
those methods are not all positively verified against this deployment. Signed
POST/PUT paths are tested autonomously. Retries, distributed quotas and decisions
about ambiguous writes remain application responsibilities. See
[compatibility and development](#compatibility-and-development) for the precise scope.

## Read and edit Markdown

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

Runnable programs live in [`examples/`](examples/README.md):
[`hello`](examples/hello) connects, creates one document and prints its saved
content; [`hooks`](examples/hooks) shows safe error logging and a Prometheus
text metric through the public observer; [`attachments`](examples/attachments)
streams a local file and image, links them in its own document and downloads them.
Run them from this SDK repository, with the explicit environment described in
the examples guide. They do not require the parent outline-workflow repository.

Get returns a Markdown body without the title, plus the document ID and current revision. The standard API representation is used. IfRevision sets lastRevision, including zero. Omitting IfRevision performs an unconditional replacement. Writes have one attempt. A timeout after sending a write may leave its outcome unknown. A caller that reads and edits shared notes should pass the revision from Get.

### Writing links to uploaded files

Outline v1.13.0 parses an internal attachment link as a block. In a live round trip, writing `Notes [Download](/api/attachments.redirect?id=…)` removed “Notes” from the stored paragraph. For a native attachment, place the link in its own paragraph, separated by a blank line. This form preserved both the preceding text and the linked file in the exported ZIP. The SDK sends the Markdown verbatim. See the [server parsing rule](https://github.com/outline/outline/blob/v1.13.0/shared/editor/rules/links.ts#L65-L93).

## Public interfaces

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

## Revision-guarded edits and listing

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
always pass the revision from Get. The SDK performs no read-modify-write cycle,
implicit merge, retry or rebase. Read fresh state and let the caller decide how
to handle ErrConflict.

The new edits use Outline's native editMode, sending Markdown verbatim. Append
can join the last paragraph; a leading blank line requests a new block. Prepend
can join the first paragraph; end the supplied text with a blank line for a new
block. Patch replaces the first matching occurrence in the server's serialized
Markdown, is case-sensitive, and accepts an empty replacement to delete text.
An empty find string is rejected locally. On the tested v1.13.0 server, a missing
match returns HTTP 404 not_found, even though the document exists. Read the
current Markdown before choosing a match. Unaffected code blocks are covered by
the live edit scenario; arbitrary rich editor content is not a lossless Markdown
round trip.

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

WithObserver installs a synchronous callback per Outline RPC attempt. Operation, StatusCode, Outcome and Duration describe the HTTP exchange up to receipt of the headers. Streaming transfer and JSON decode errors travel back to the caller. Observers must support concurrent calls. WithStorageHTTPClient sets the unauthenticated HTTP client for signed file transfers; configure its proxy or trusted CAs separately. The SDK handles signed destinations and does not forward the Outline bearer token to storage.

Use errors.Is with ErrConflict, ErrNotFound, ErrUnauthorized, ErrForbidden and ErrRateLimited. Use errors.As to inspect *APIError and its RetryAfter. Context cancellation remains detectable through errors.Is.

## Compatibility and development

- Server target: [Outline v1.13.0](https://github.com/outline/outline/releases/tag/v1.13.0).
- Source schema: [outline/openapi at 3ab4805](https://github.com/outline/openapi/blob/3ab480524d24d84d804b2c2d7a7241d84a01cab4/spec3.json), preserved verbatim under spec/ with its BSD-3-Clause license. The tagged server also exposes relationships.info and relationships.list.
- Some RPCs require a particular permission, feature or Outline edition. The operation list describes client coverage. The server enforces availability.
- Go 1.24 or newer. Three pinned runtime dependencies provide OpenAPI union support, explicit nullable fields and UUID generation. The generator is a development tool and is pinned independently.
- `./scripts/check.sh` runs formatting, vet, race tests and coverage. The report shows both total and handwritten statement coverage by package. Both full and handwritten coverage must be at least 70% in every package, including the examples. Operation-inventory tests exercise the generated method set.
- The pinned generator's build requires Go 1.24.3 or newer. This does not raise the SDK's Go 1.24.0 runtime minimum: build that same pinned generator with the current toolchain and set `OAPI_CODEGEN` to its binary when running the minimum-toolchain gate.
- `python3 tools/generate.py --check` verifies generated files. `python3 tools/generate.py` regenerates them. The script checks the upstream schema digest before applying version-specific corrections. Commit the resulting Go files so SDK consumers do not need Python or a generator.

SDK code is licensed under AGPL-3.0-only. The upstream OpenAPI specification retains its original notice in spec/LICENSE.


## Integration tests

Normal `go test ./...` and `./scripts/check.sh` do not contact Outline. The gate
forces integration flags off even when credentials are inherited. Local
`httptest` servers still exercise the real HTTP transport. Live checks compile
as ordinary `_test.go` files in this module and use only Go's standard testing
tools. They never read a private key file or provision a workspace.

Provide `OUTLINE_URL` and `OUTLINE_TOKEN` through the process environment. The
URL must be HTTP(S), without userinfo, query or fragment; it may end in `/api`.
There is no default instance. Tokens, APP cookies and CSRF values must not be
placed in command arguments or committed files.

```sh
# Autonomous, even if URL/token are already present.
INTEGRATION_TESTS=0 go test -mod=readonly -count=1 -race ./...

# Live read-only checks. Missing URL or token is a failure, not a skip.
INTEGRATION_TESTS=1 go test -mod=readonly -count=1 -race -v \
    -run '^TestIntegration$' ./...

# Your explicitly provisioned test workspace and dedicated collection.
# OUTLINE_TEST_WORKSPACE_ID and OUTLINE_TEST_COLLECTION_ID must already be set.
INTEGRATION_TESTS=1 INTEGRATION_TESTS_WRITE=1 \
    go test -mod=readonly -count=1 -race -json -timeout=8m \
    -run '^TestIntegration$' . > integration-events.json
```

| Variable | Contract |
|---|---|
| `INTEGRATION_TESTS` | Empty/`0` skips before client creation and requests. `1` enables reads. Other values fail without network requests. |
| `OUTLINE_URL`, `OUTLINE_TOKEN` | Required when enabled; errors name the variable without echoing its value. |
| `OUTLINE_DOCUMENT_ID` | Optional read-only fixture. Without it, document comparison/tree/search/revision scenarios skip explicitly. Use an immutable published fixture with a saved revision for complete release evidence. |
| `INTEGRATION_TESTS_WRITE` | Empty/`0` disables writes; `1` permits owned fixture creation and cleanup. The main flag must also be `1`. Invalid values fail when integration is enabled. |
| `OUTLINE_TEST_WORKSPACE_ID` | Required for writes and checked against `Auth.Info.Team.ID` before any mutation. It must identify your own test installation. |
| `OUTLINE_TEST_COLLECTION_ID` | Required dedicated test collection; availability is checked before any mutation. The runner does not rename/delete this supplied collection. It creates its own collections for lifecycle tests and deletes only returned fixture IDs. |
| `INTEGRATION_TESTS_DISPOSABLE` | Empty/`0` is the current release profile. `1` requires writes plus a separately provisioned disposable workspace; enables workspace export. Never use it to bypass the workspace check or point it at a shared persistent workspace. Empty-trash and identity-wide logout scenarios remain excluded from this release profile. |
| `OUTLINE_TEST_MEMBER_TOKEN` | Optional externally provisioned secondary identity in the same workspace, different from the runner. It must be disposable and have no existing notifications: `update_all` affects that recipient's entire notification list. The provisioner owns removing the identity afterwards. |
| `OUTLINE_TEST_APP_COOKIE`, `OUTLINE_TEST_APP_CSRF` | Optional complete APP-session fixture, provided together. Used only for creating/verifying/revoking its own new API key. Cookie mode exercises the server's CSRF protection. |
| `OUTLINE_TEST_APP_TOKEN` | Alternative APP session bearer, mutually exclusive with cookie/CSRF. This is a session token, not a normal API key; bearer transport does not exercise cookie CSRF protection. |
| `OUTLINE_TEST_STORAGE_ORIGIN` | Optional trusted origin for signed export downloads when it differs from the Outline origin. Credentials are not sent to storage and redirects are not followed. |

Read-only requests use an explicit RPC allowlist, including `auth.info`,
collection/document listing and document/tree/search/revision reads. A rejected
authentication stops subsequent checks. Empty collections or missing optional
fixtures produce named skips, not proof that document operations work. Matching
Markdown is asserted only when the two reads have the same revision; a concurrent
change is reported as a skip. `documents.viewed` is not allowed in this profile.

The full write suite requires a test administrator with the relevant API scopes;
read-only diagnostics do not require administrator privileges. Writes create
unique fixtures, test persisted state, stale/concurrent revisions,
Markdown edits, upload/download bytes, saved revisions and asynchronous
import/export results. The supplied collection is preserved. Cleanup uses only
IDs returned by this run, with an independent bounded context; a cleanup error
fails the test. A lost write response is simulated only after a real server reply
and checked with another client, without retrying the write. Read-only runs have
a two-minute context, writes six minutes, and each RPC a 30-second HTTP timeout.
Use `-count=1`; do not run mutating suites concurrently against one installation.

Missing optional identity/APP fixtures produce explicit skips. They are required
for a complete current release-profile report. A green diagnostic `go test` with
skips does not constitute that report. Fixture creation, SMTP/OAuth configuration
and server orchestration belong to the external test installation. No public SDK
test depends on a parent repository, Docker socket or private bootstrap helper.

### Integration exceptions

The v1 server target is Outline **v1.13.0**. Both the root and `/raw` import paths
are stable public Go contracts; raw fields and nullable states are part of that
promise. Fixing an upstream schema mistake after v1 does not permit silently
breaking a public signature in a patch release. Other server versions require
separate verification.

The current **persistent-dev-local** release gate accounts for all **155** RPCs
in [`spec/capabilities.json`](spec/capabilities.json). It requires positive live
scenarios for **135** contracts and records **20** explicit exceptions:

- Mail/OAuth: `users.notificationsSubscribe`, `users.notificationsUnsubscribe`,
  `users.resendInvite`, all `oauthClients.*` and `oauthAuthentications.*` have no
  integration tests in the agreed v1 scope. This does not classify them as
  unsupported. Autonomous dispatch/model tests still cover their SDK bindings.
- `documents.empty_trash`, `collections.export_all`, `auth.delete` require
  separate disposable infrastructure and are excluded from the current shared
  persistent-workspace gate. Logout revokes all credentials of its identity.
- Five `dataAttributes.*` operations and `documents.answerQuestion` are absent
  from the inspected public v1.13.0 API/plugin source trees and match the local
  unknown-route control. This is a deployment exception, not a statement about
  private editions/plugins. See [pinned sources and limitations](spec/README.md).

Clean local, S3 signed POST and S3 signed PUT jobs are deferred because the
Docker host is unavailable. Historical S3 evidence is not credited to the current
SDK commit. Autonomous signed POST/PUT tests remain mandatory. The current gate
uses the existing dev compose local storage and does not claim clean-server or
fresh S3 verification. Unsupported configurations, deferred scope and actual
positive verification are recorded separately.

`scripts/readiness.py` summarizes one root-package `go test -json` run. It ignores
Output text, records metadata/digests, and distinguishes executed pass/fail/skip
from missing events. A filtered or skipped test cannot count as passed; a failure
dominates a successful repeat. Generate evidence for the exact clean SDK commit:

```sh
python3 scripts/readiness.py integration-events.json \
    --sdk-sha "$(git rev-parse HEAD)" \
    --outline-version 1.13.0 \
    --outline-image docker.io/outlinewiki/outline:1.13.0 \
    --storage-profile persistent-dev-local \
    --output integration-readiness.json --require-complete
```

The image argument must identify the image actually used by the provisioner; use
its digest when available. Run this on a clean tested tree: the SHA argument is
metadata, not a verification that uncommitted files match it. Do not combine
historical runs or storage profiles. The trusted manual CI job saves the real Go
JSON event stream; normal PR jobs never receive live credentials.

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

From this module, `make check` runs the full autonomous `scripts/check.sh` gate;
`make tidy` and `make tidy-check` operate only on this module's dependency graph.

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

Import `github.com/AlekseyLobanov/go-outline-api/resilience` alongside the SDK.
For breaker-only control, start with a fresh `DefaultConfig` and set only
`cfg.Breaker.Enabled = true`. In-flight, global rate, per-RPC rates, cooldown and
breaker each enable independently; `Config{}` passes calls through without limits.
See [the runnable local demonstration](examples/resilience/main.go).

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
No SDK execution timeout is added: configure the user HTTP client or context.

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
cannot observe those attempts or promise physical RPS. The SDK has no retries,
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
