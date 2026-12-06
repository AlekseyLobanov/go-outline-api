# Go client for Outline

A typed Go client for Outline v1.13.0. Import `github.com/AlekseyLobanov/go-outline-api` for everyday operations, or its `raw` subpackage for all 153 operations in the pinned public specification and two document relationship operations. Both use the same HTTP client.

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
- Go 1.24 or newer. Two direct runtime dependencies provide OpenAPI union support and explicit nullable fields. The generator is a development tool and is pinned independently.
- `./scripts/check.sh` runs formatting, vet, race tests and coverage. The report shows both total and handwritten statement coverage by package. The minimum for handwritten code is 70%. Operation-inventory tests exercise the generated method set.
- `python3 tools/generate.py --check` verifies generated files. `python3 tools/generate.py` regenerates them. The script checks the upstream schema digest before applying version-specific corrections. Commit the resulting Go files so SDK consumers do not need Python or a generator.

SDK code is licensed under AGPL-3.0-only. The upstream OpenAPI specification retains its original notice in spec/LICENSE.
