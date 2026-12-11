package outline_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func TestSearchMarkdownDocumentContract(t *testing.T) {
	for _, iterator := range []bool{false, true} {
		for _, tc := range []struct {
			name, document, url string
			invalid             bool
		}{
			{"path wins", `{"id":"doc","urlId":"slug","path":"/doc/path","url":"/doc/fallback","title":"Title","text":"body","revision":7,"collectionId":"coll","parentDocumentId":"parent","publishedAt":"2026-12-01T12:00:00Z"}`, "/doc/path", false},
			{"path only", `{"id":"doc","path":"/doc/path","text":"","revision":0}`, "/doc/path", false},
			{"url fallback", `{"id":"doc","url":"/doc/fallback","text":"","revision":0}`, "/doc/fallback", false},
			{"empty path fallback", `{"id":"doc","path":"","url":"/doc/fallback","text":"","revision":0}`, "/doc/fallback", false},
			{"no URL", `{"id":"doc","text":"","revision":0}`, "", false},
			{"missing id", `{"text":"body","revision":1}`, "", true},
			{"missing text", `{"id":"doc","revision":1}`, "", true},
			{"missing revision", `{"id":"doc","text":"body"}`, "", true},
			{"null id", `{"id":null,"text":"body","revision":1}`, "", true},
			{"null text", `{"id":"doc","text":null,"revision":1}`, "", true},
			{"null revision", `{"id":"doc","text":"body","revision":null}`, "", true},
			{"null document", `null`, "", true},
			{"wrong document type", `[]`, "", true},
		} {
			t.Run(fmt.Sprintf("iterator=%v/%s", iterator, tc.name), func(t *testing.T) {
				calls := 0
				c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
					calls++
					if r.URL.Path != "/api/documents.search" {
						t.Errorf("unexpected RPC %s", r.URL.Path)
					}
					fmt.Fprintf(w, `{"data":[{"document":%s,"context":"snippet","ranking":0.75}],"pagination":{"offset":0,"limit":2,"total":1}}`, tc.document)
				})
				var hits []outline.SearchHit
				var gotErr error
				if iterator {
					errors := 0
					for hit, err := range c.Documents.Search(context.Background(), outline.SearchOptions{Query: "needle", PageSize: 2}) {
						if err != nil {
							gotErr = err
							errors++
						} else {
							hits = append(hits, hit)
						}
					}
					if errors > 1 {
						t.Fatalf("iterator emitted %d errors", errors)
					}
				} else {
					page, err := c.Documents.SearchPage(context.Background(), outline.SearchOptions{Query: "needle"}, outline.PageRequest{Limit: 2})
					gotErr = err
					if page != nil {
						hits = page.Items
						if page.Offset != 0 || page.Limit != 2 || page.Total == nil || *page.Total != 1 {
							t.Fatalf("pagination lost: %+v", page)
						}
					}
				}
				if calls != 1 {
					t.Fatalf("got %d requests, want one", calls)
				}
				if tc.invalid {
					if gotErr == nil || len(hits) != 0 {
						t.Fatalf("invalid document accepted: hits=%+v err=%v", hits, gotErr)
					}
					return
				}
				if gotErr != nil || len(hits) != 1 {
					t.Fatalf("hits=%+v err=%v", hits, gotErr)
				}
				hit := hits[0]
				if hit.Context != "snippet" || hit.Ranking != 0.75 || hit.Document.ID != "doc" || hit.Document.URL != tc.url {
					t.Fatalf("search hit lost fields: %+v", hit)
				}
				want := outline.Document{ID: "doc", URL: tc.url}
				if tc.name == "path wins" {
					at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
					want = outline.Document{ID: "doc", URLID: "slug", URL: tc.url, Title: "Title", Markdown: "body", Revision: 7, CollectionID: "coll", ParentDocumentID: "parent", PublishedAt: &at}
				}
				if !reflect.DeepEqual(hit.Document, want) {
					t.Fatalf("document=%+v want=%+v", hit.Document, want)
				}
			})
		}
	}
}
