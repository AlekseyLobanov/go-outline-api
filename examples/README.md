# Runnable API client examples

These programs belong to the `go-outline-api` SDK. Run the commands below
from the SDK repository root, which is `libs/go-outline-api/` in the parent
workspace. They use only this SDK and the Go standard library.

Provide `OUTLINE_URL` and `OUTLINE_TOKEN` in the process environment using
your secret manager or shell. Do not put a token in command-line arguments
or commit it to a file. There is no default server or token. The URL must
be an HTTP(S) Outline instance or API URL without userinfo, query, or fragment.

The `hello` and `attachments` examples also require an explicit
`OUTLINE_COLLECTION_ID`. Use a collection you own on a test installation:
these programs write to Outline. The `hooks` example only reads `auth.info`.
The integration test flags do not enable or disable these commands; running
an example explicitly performs its documented requests.

## hello

```sh
go run ./examples/hello
```

[hello/main.go](hello/main.go) creates and publishes one document in the
configured collection, reads it back, and prints its saved Markdown to
stdout. Outline may normalize the original Markdown. The document is left
for inspection: stderr prints its ID so you can remove it in Outline when
finished. Repeated runs create separate documents. The command has a
30-second deadline and does not retry writes. A failed create may still have
committed; inspect your collection rather than blindly retrying.

## hooks

```sh
go run ./examples/hooks
```

[hooks/main.go](hooks/main.go) calls `Auth.Info` with `WithObserver` and writes
a safe error log to stderr when an HTTP or transport failure is observed.
It writes a sample such as this to stdout:

```text
outline_rpc_header_duration_seconds{operation="auth.info",outcome="success",status="200"} 0.012
```

This demonstrates the Prometheus text format; it is not an exporter,
aggregation service, or success counter. Use your application's metrics
library for those. The observer fires after HTTP headers arrive or a
transport error occurs. Duration excludes reading and decoding the body:
`outcome="success"` can therefore precede a decode failure. Check the returned
SDK method error as shown. Callback writes are serialized because observers
may be called concurrently. Do not log request/response bodies, tokens, or
signed URLs from hooks. The command has a 30-second deadline.

## attachments

```sh
mkdir -p ./example-downloads
go run ./examples/attachments /path/to/note.txt /path/to/photo.png ./example-downloads
```

[attachments/main.go](attachments/main.go) creates its own temporary document,
streams a local file and an image to Outline, and adds a file link and an
image link to that document using `IfRevision`. It downloads both to
`downloaded-note.txt` and `downloaded-photo.png` in the specified existing
directory. It refuses to overwrite an existing local file. The image must
have a recognizable image content type, such as PNG or JPEG.

The example closes its input and output files; the SDK closes the download
HTTP bodies. Files stream without buffering the whole source. Storage
requests use the SDK's unauthenticated storage client, separate from the
API client. Signed upload modes come from your Outline configuration; running
on local storage does not prove S3 compatibility.

On completion or error it deletes only attachments and the document created
by this invocation. `documents.delete` uses the ordinary Outline deletion
behavior; the example does not empty the workspace trash. Cleanup has its
own 30-second deadline after the two-minute main deadline, and failure makes
the command fail. Stderr prints resource IDs requiring manual cleanup. Local
downloads remain for inspection; remove them yourself when done. A failed
download can leave a partial local file, which should be removed before
rerunning. As with other SDK writes, an unknown write result cannot guarantee
that every created server resource was returned to the caller for cleanup.

## Autonomous checks

```sh
INTEGRATION_TESTS=0 go test -race -cover ./examples/...
```

Tests use local `httptest` servers and temporary files. They do not execute
`main` or contact the configured Outline instance. They verify saved-content
printing, safe hook output, file/image transfers, and cleanup after a failed
upload. All examples compile as part of the SDK's normal `go test ./...`.

## resilience (autonomous)

```sh
go run ./examples/resilience
```

[resilience/main.go](resilience/main.go) starts its own local `httptest` server.
It needs no environment variables and does not contact Outline. It demonstrates
in-flight Max=3 with CB disabled, then CB with in-flight disabled, Burst=2 as an
independent rate setting, and cancellation before admission. Repeated local 503s
open only the second controller. The SDK never retries. Close raw response bodies
to release in-flight slots, including on non-2xx responses.

Stderr contains escaped correlation IDs and safe event fields; stdout contains
metric samples without UUID labels. `hooks` now also includes escaped IDs in
its error logs, preserving the existing metric labels.
