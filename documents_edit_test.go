package outline_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func TestMarkdownEditModes(t *testing.T) {
	for _, mode := range []string{"append", "prepend", "patch"} {
		t.Run(mode, func(t *testing.T) {
			const text = "\n## Заголовок\n\n```go\nx := 1\n```\n  \n"
			calls := 0
			c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				body := readRequest(t, r)
				if r.URL.Path != "/api/documents.update" || body["editMode"] != mode || body["text"] != text || body["lastRevision"] != float64(0) {
					t.Errorf("unexpected edit request: %#v", body)
				}
				if mode == "patch" && body["findText"] != "old" {
					t.Error("missing findText")
				}
				if mode != "patch" {
					if _, ok := body["findText"]; ok {
						t.Error("unexpected findText")
					}
				}
				fmt.Fprint(w, `{"data":{"id":"d","text":"stored","revision":1}}`)
			})
			edit := func(opts ...outline.UpdateOption) (*outline.Document, error) {
				switch mode {
				case "append":
					return c.Documents.AppendMarkdown(context.Background(), "d", text, opts...)
				case "prepend":
					return c.Documents.PrependMarkdown(context.Background(), "d", text, opts...)
				default:
					return c.Documents.PatchMarkdown(context.Background(), "d", "old", text, opts...)
				}
			}
			for _, opts := range [][]outline.UpdateOption{nil, {nil}, {outline.IfRevision(-1)}} {
				if _, err := edit(opts...); err == nil {
					t.Error("expected invalid/missing revision error")
				}
			}
			if calls != 0 {
				t.Fatal("invalid edit reached server")
			}
			d, err := edit(outline.IfRevision(0))
			if err != nil || d.Revision != 1 || d.Markdown != "stored" || calls != 1 {
				t.Fatalf("edit: %+v %v, calls %d", d, err, calls)
			}
		})
	}
}

func TestPatchRejectsEmptyFindAndPropagatesConflict(t *testing.T) {
	calls := 0
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(409)
		fmt.Fprint(w, `{"error":"document_conflict"}`)
	})
	if _, err := c.Documents.PatchMarkdown(context.Background(), "d", "", "", outline.IfRevision(0)); err == nil {
		t.Fatal("empty find accepted")
	}
	if calls != 0 {
		t.Fatal("invalid patch reached server")
	}
	_, err := c.Documents.AppendMarkdown(context.Background(), "d", "more", outline.IfRevision(2))
	if !errors.Is(err, outline.ErrConflict) || calls != 1 {
		t.Fatalf("conflict/retry: %v %d", err, calls)
	}
}

func TestDocumentsListPreservesFiltersAndStops(t *testing.T) {
	calls := 0
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		if body["collectionId"] != "c" || body["parentDocumentId"] != "p" || body["limit"] != float64(1) || body["offset"] != float64(calls) {
			t.Errorf("page: %#v", body)
		}
		calls++
		fmt.Fprintf(w, `{"data":[{"id":"d%d","text":"body","revision":0}],"pagination":{"limit":1,"offset":%d,"total":3}}`, calls, calls-1)
	})
	opts := outline.ListDocumentsOptions{CollectionID: "c", ParentDocumentID: "p", PageSize: 1}
	for d, err := range c.Documents.List(context.Background(), opts) {
		if err != nil || d.Markdown != "body" {
			t.Fatalf("list: %+v %v", d, err)
		}
		if calls == 2 {
			break
		}
	}
	if calls != 2 {
		t.Fatalf("fetches: %d", calls)
	}
	if _, err := c.Documents.ListPage(context.Background(), opts, outline.PageRequest{Offset: -1}); err == nil {
		t.Fatal("negative offset accepted")
	}
}

// A server can commit a write and lose the connection before sending headers.
// This must remain a transport error, with no automatic second write.
func TestCommittedWriteWithLostResponse(t *testing.T) {
	for _, mode := range []string{"replace", "append", "prepend", "patch"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			var stored atomic.Value
			stored.Store("initial")
			c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
				body := readRequest(t, r)
				if r.URL.Path == "/api/documents.update" {
					writes.Add(1)
					stored.Store(body["text"].(string))
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				respond(t, w, map[string]any{"data": map[string]any{"id": "d", "text": stored.Load(), "revision": writes.Load()}})
			})
			ctx := context.Background()
			var err error
			switch mode {
			case "replace":
				_, err = c.Documents.ReplaceMarkdown(ctx, "d", "committed", outline.IfRevision(0))
			case "append":
				_, err = c.Documents.AppendMarkdown(ctx, "d", "committed", outline.IfRevision(0))
			case "prepend":
				_, err = c.Documents.PrependMarkdown(ctx, "d", "committed", outline.IfRevision(0))
			default:
				_, err = c.Documents.PatchMarkdown(ctx, "d", "initial", "committed", outline.IfRevision(0))
			}
			var apiErr *outline.APIError
			if err == nil || errors.As(err, &apiErr) || writes.Load() != 1 {
				t.Fatalf("lost response: %v, writes %d", err, writes.Load())
			}
			actual, err := c.Documents.Get(ctx, "d")
			if err != nil || actual.Markdown != "committed" || actual.Revision != 1 {
				t.Fatalf("reconciliation: %+v %v", actual, err)
			}
		})
	}
}
