package outline_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func rpcServer(t *testing.T, handler http.HandlerFunc, opts ...outline.Option) *outline.Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		if r.Method != http.MethodPost {
			t.Errorf("RPC method = %q", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	c, err := outline.New(s.URL+"/api", append([]outline.Option{outline.WithToken("test-token"), outline.WithHTTPClient(s.Client())}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func readRequest(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return body
}

func respond(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func TestReadUpdateAndStaleRevision(t *testing.T) {
	var revision atomic.Int32
	var stored atomic.Value
	stored.Store("initial")
	var unconditional, events atomic.Int32
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		switch r.URL.Path {
		case "/api/documents.info":
			if body["id"] != "slug" {
				t.Errorf("get ID = %v", body["id"])
			}
		case "/api/documents.update":
			if v, ok := body["lastRevision"]; ok {
				if v != float64(revision.Load()) {
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"ok":false,"status":409,"error":"document_conflict","message":"Document changed"}`)
					return
				}
			} else {
				unconditional.Add(1)
			}
			if _, ok := body["text"]; !ok {
				t.Error("text omitted")
			}
			stored.Store(body["text"])
			revision.Add(1)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		respond(t, w, map[string]any{"data": map[string]any{"id": "doc-id", "title": "A", "text": stored.Load(), "revision": revision.Load()}})
	}, outline.WithObserver(func(context.Context, outline.RequestEvent) { events.Add(1) }))
	ctx := context.Background()
	doc, err := c.Documents.Get(ctx, "slug")
	if err != nil || doc.Markdown != "initial" || doc.Revision != 0 {
		t.Fatalf("get: %+v, %v", doc, err)
	}
	fresh, err := c.Documents.ReplaceMarkdown(ctx, doc.ID, "", outline.IfRevision(doc.Revision))
	if err != nil || fresh.Markdown != "" || fresh.Revision != 1 {
		t.Fatalf("clear: %+v, %v", fresh, err)
	}
	_, err = c.Documents.ReplaceMarkdown(ctx, doc.ID, "stale", outline.IfRevision(doc.Revision))
	var apiErr *outline.APIError
	if !errors.Is(err, outline.ErrConflict) || !errors.As(err, &apiErr) || apiErr.StatusCode != 409 || apiErr.Code != "document_conflict" {
		t.Fatalf("conflict: %+v", err)
	}
	fresh, err = c.Documents.Get(ctx, "slug")
	if err != nil || fresh.Markdown != "" {
		t.Fatalf("stale write altered document: %+v %v", fresh, err)
	}
	_, err = c.Documents.ReplaceMarkdown(ctx, doc.ID, "unconditional")
	if err != nil || unconditional.Load() != 1 || events.Load() != 5 {
		t.Fatalf("unconditional %d, events %d, error %v", unconditional.Load(), events.Load(), err)
	}
	if _, err := c.Documents.ReplaceMarkdown(ctx, doc.ID, "abc", outline.IfRevision(-1)); err == nil {
		t.Fatal("negative revision accepted")
	}
	if _, err := c.Documents.ReplaceMarkdown(ctx, doc.ID, "abc", nil); err == nil {
		t.Fatal("nil option accepted")
	}
}

func TestCreateIdentityTreeAndCollections(t *testing.T) {
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		switch r.URL.Path {
		case "/api/auth.info":
			fmt.Fprint(w, `{"data":{"team":{"id":"team","name":"Workspace"},"user":{"id":"u","name":"Alice"}}}`)
		case "/api/collections.documents":
			if body["id"] != "coll" {
				t.Errorf("tree input: %v", body)
			}
			fmt.Fprint(w, `{"data":[{"id":"root","title":"Root","children":[{"id":"child"}]}]}`)
		case "/api/collections.list":
			fmt.Fprint(w, `{"data":[{"id":"coll","name":"Docs"}],"pagination":{"offset":0,"limit":25,"total":1,"nextPath":"unused"}}`)
		case "/api/documents.create":
			if body["text"] != "# Hello" || body["parentDocumentId"] != "parent" || body["collectionId"] != "coll" {
				t.Errorf("create: %v", body)
			}
			var at any
			if body["publish"] == true {
				at = "2026-01-01T00:00:00Z"
			}
			respond(t, w, map[string]any{"data": map[string]any{"id": "doc", "publishedAt": at, "revision": 1, "text": "# Hello"}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	ctx := context.Background()
	if c.Raw() == nil {
		t.Fatal("missing raw client")
	}
	identity, err := c.Auth.Info(ctx)
	if err != nil || identity.Team.ID != "team" || identity.User.Name != "Alice" {
		t.Fatalf("auth %+v, %v", identity, err)
	}
	tree, err := c.Collections.Tree(ctx, "coll")
	if err != nil || len(tree) != 1 || len(tree[0].Children) != 1 || tree[0].Children[0].ID != "child" {
		t.Fatalf("tree %+v %v", tree, err)
	}
	var ids []string
	for coll, err := range c.Collections.List(ctx) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, coll.ID)
	}
	if !reflect.DeepEqual(ids, []string{"coll"}) {
		t.Fatal(ids)
	}
	for _, publish := range []bool{false, true} {
		d, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "Doc", Markdown: "# Hello", ParentDocumentID: "parent", CollectionID: "coll", Publish: publish})
		if err != nil || (d.PublishedAt != nil) != publish {
			t.Fatalf("publish=%v doc=%v err=%v", publish, d, err)
		}
	}
}

func TestSearchPreservesFiltersAndPagination(t *testing.T) {
	const pageSize = 2
	var calls atomic.Int32
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := readRequest(t, r)
		calls.Add(1)
		if body["query"] != "needle" || body["collectionId"] != "collection" || body["limit"] != float64(pageSize) {
			t.Errorf("request %+v", body)
		}
		offset := int(body["offset"].(float64))
		var items []map[string]any
		for i := offset; i < offset+pageSize && i < 4; i++ {
			items = append(items, map[string]any{"context": "match", "ranking": 0.5, "document": map[string]any{"id": fmt.Sprint(i), "text": "", "revision": 0}})
		}
		respond(t, w, map[string]any{"data": items, "pagination": map[string]any{"offset": offset, "limit": pageSize, "total": 4, "nextPath": "unusable"}})
	})
	ctx := context.Background()
	opts := outline.SearchOptions{Query: "needle", CollectionID: "collection", PageSize: pageSize}
	var ids []string
	for hit, err := range c.Documents.Search(ctx, opts) {
		if err != nil {
			t.Fatal(err)
		}
		if hit.Context != "match" || hit.Ranking != 0.5 {
			t.Fatalf("hit: %+v", hit)
		}
		ids = append(ids, hit.Document.ID)
	}
	if !reflect.DeepEqual(ids, []string{"0", "1", "2", "3"}) || calls.Load() != 2 {
		t.Fatalf("hits %v requests %d", ids, calls.Load())
	}
	for _, err := range c.Documents.Search(ctx, opts) {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if calls.Load() != 3 {
		t.Fatalf("early break sent extra page: %d", calls.Load())
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for _, err := range c.Documents.Search(stopped, opts) {
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("canceled request was sent")
	}
}

func TestPaginationErrorsAndAbsentTotal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      string
		second    bool
		wantItems int
		wantError bool
	}{
		{"short", `{"data":[{"document":{"id":"doc","text":"","revision":0}}],"pagination":{"offset":0,"limit":2,"nextPath":"always"}}`, false, 1, false},
		{"empty", `{"data":[],"pagination":{"offset":0,"limit":2,"nextPath":"always"}}`, false, 0, false},
		{"missing-data", `{"pagination":{"offset":0,"limit":2}}`, false, 0, true},
		{"bad-offset", `{"data":[],"pagination":{"offset":5,"limit":2}}`, false, 0, true},
		{"page-two-fails", `{"data":[{"document":{"id":"a","text":"","revision":0}},{"document":{"id":"b","text":"","revision":0}}],"pagination":{"offset":0,"limit":2}}`, true, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(503)
					fmt.Fprint(w, `{"error":"unavailable"}`)
					return
				}
				fmt.Fprint(w, tc.data)
			})
			items, errs := 0, 0
			for _, err := range c.Documents.Search(context.Background(), outline.SearchOptions{PageSize: 2}) {
				if err != nil {
					errs++
				} else {
					items++
				}
			}
			if items != tc.wantItems || (errs == 1) != tc.wantError || (calls.Load() == 2) != tc.second {
				t.Fatalf("items %d errors %d calls %d", items, errs, calls.Load())
			}
		})
	}
}

func TestErrorsAndInvalidOptions(t *testing.T) {
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "documents.info") {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"status":404,"error":"not_found"}`)
			return
		}
		fmt.Fprint(w, `{}`)
	})
	if _, err := c.Documents.Get(context.Background(), "missing"); !errors.Is(err, outline.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := c.Auth.Info(context.Background()); err == nil {
		t.Fatal("missing data accepted")
	}
	if _, err := c.Collections.Tree(context.Background(), "x"); err == nil {
		t.Fatal("missing tree accepted")
	}
	if _, err := c.Collections.ListPage(context.Background(), outline.PageRequest{Offset: -1}); err == nil {
		t.Fatal("negative offset accepted")
	}
	if _, err := outline.New("missing-host"); err == nil {
		t.Fatal("invalid base URL accepted")
	}
	if _, err := outline.New("https://example.org", nil); err == nil {
		t.Fatal("nil option accepted")
	}
	if _, err := outline.New("https://example.org", outline.WithStorageHTTPClient(nil)); err == nil {
		t.Fatal("nil storage client accepted")
	}
}

// This example does not make a network request.
func ExampleNew() {
	client, err := outline.New("https://wiki.example.org",
		outline.WithToken(os.Getenv("OUTLINE_TOKEN")),
		outline.WithHTTPClient(&http.Client{}),
	)
	if err != nil {
		panic(err)
	}
	fmt.Println(client.Raw() != nil)
	// Output: true
}

func TestConcurrentConditionalEdits(t *testing.T) {
	var lock sync.Mutex
	revision, markdown := 7, "initial"
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		in := readRequest(t, r)
		lock.Lock()
		defer lock.Unlock()
		if r.URL.Path == "/api/documents.update" {
			if got, ok := in["lastRevision"].(float64); !ok || int(got) != revision {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"status":409,"error":"document_conflict"}`)
				return
			}
			revision++
			markdown = in["text"].(string)
		}
		respond(t, w, map[string]any{"data": map[string]any{"id": "x", "revision": revision, "text": markdown}})
	})
	ctx := context.Background()
	original, err := c.Documents.Get(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		value string
		err   error
	}
	start, done := make(chan struct{}), make(chan result, 2)
	for _, value := range []string{"first", "second"} {
		go func() {
			<-start
			_, err := c.Documents.ReplaceMarkdown(ctx, "x", value, outline.IfRevision(original.Revision))
			done <- result{value, err}
		}()
	}
	close(start)
	winner := ""
	stale := 0
	for range 2 {
		r := <-done
		switch {
		case r.err == nil:
			winner = r.value
		case errors.Is(r.err, outline.ErrConflict):
			stale++
		default:
			t.Fatal(r.err)
		}
	}
	actual, err := c.Documents.Get(ctx, "x")
	if err != nil || winner == "" || stale != 1 || actual.Markdown != winner || actual.Revision != original.Revision+1 {
		t.Fatalf("winner %q, stale %d, stored %+v, error %v", winner, stale, actual, err)
	}
}

func TestUnexpectedDocumentRepresentation(t *testing.T) {
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"document":{"id":"x","data":{"type":"doc"},"revision":2}}}`)
	})
	_, err := c.Documents.Get(context.Background(), "x")
	if err == nil {
		t.Fatal("missing Markdown representation was accepted")
	}
}

func ExampleWithObserver() {
	observer := func(ctx context.Context, event outline.RequestEvent) {
		slog.InfoContext(ctx, "outline request",
			"operation", event.Operation,
			"status", event.StatusCode,
			"duration", event.Duration,
			"outcome", event.Outcome,
		)
	}
	_, err := outline.New("https://wiki.example.org", outline.WithObserver(observer))
	fmt.Println(err)
	// Output: <nil>
}
