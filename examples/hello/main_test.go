package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Catch a create without the configured collection, a missing reread, and
// printing the original body instead of the server's saved Markdown.
func TestRunCreatesAndReadsDocument(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing API credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/documents.create":
			var in map[string]any
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if in["collectionId"] != "test-collection" || in["publish"] != true || in["text"] != "Hello from Go!" {
				t.Errorf("create input: %+v", in)
			}
			fmt.Fprint(w, `{"data":{"id":"example-doc","text":"Hello from Go!","revision":1}}`)
		case "/api/documents.info":
			fmt.Fprint(w, `{"data":{"id":"example-doc","text":"Saved Markdown ✓","revision":1}}`)
		default:
			t.Errorf("unexpected operation %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	env := map[string]string{"OUTLINE_URL": server.URL, "OUTLINE_TOKEN": "test-token", "OUTLINE_COLLECTION_ID": "test-collection"}
	var out, logs bytes.Buffer
	if err := run(context.Background(), func(k string) string { return env[k] }, &out, &logs); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Saved Markdown ✓\n" {
		t.Errorf("stdout %q", out.String())
	}
	if !strings.Contains(logs.String(), "example-doc") {
		t.Errorf("missing cleanup identifier: %q", logs.String())
	}
	if len(calls) != 2 {
		t.Errorf("calls: %v", calls)
	}
}

func TestRunRejectsMissingConfiguration(t *testing.T) {
	for _, missing := range []string{"OUTLINE_URL", "OUTLINE_TOKEN", "OUTLINE_COLLECTION_ID"} {
		t.Run(missing, func(t *testing.T) {
			err := run(context.Background(), func(k string) string {
				if k == missing {
					return ""
				}
				return "unused"
			}, &bytes.Buffer{}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

// Catch a swallowed create/read error and an accidental retry after a failed
// write. The original error remains available to the caller via errors.Is/As.
func TestRunStopsOnRPCFailure(t *testing.T) {
	for _, operation := range []string{"documents.create", "documents.info"} {
		t.Run(operation, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/"+operation {
					w.WriteHeader(403)
					fmt.Fprint(w, `{"error":"forbidden"}`)
					return
				}
				fmt.Fprint(w, `{"data":{"id":"example-doc","text":"body","revision":1}}`)
			}))
			defer server.Close()
			var out bytes.Buffer
			err := run(context.Background(), func(k string) string {
				if k == "OUTLINE_URL" {
					return server.URL
				}
				return "configured"
			}, &out, &bytes.Buffer{})
			if err == nil || out.Len() != 0 {
				t.Fatalf("err=%v stdout=%q", err, out.String())
			}
			want := 1
			if operation == "documents.info" {
				want = 2
			}
			if calls != want {
				t.Errorf("calls=%d want=%d", calls, want)
			}
		})
	}
}

func TestRunRejectsInvalidURL(t *testing.T) {
	if err := run(context.Background(), func(string) string { return "invalid" }, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("invalid URL accepted")
	}
}
