package outline_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func TestIntegrationEntryOptIn(t *testing.T) {
	// A removed opt-in or invalid configuration must never contact this endpoint.
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests++; w.WriteHeader(500) }))
	defer server.Close()
	for _, tc := range []struct {
		name, flag, token string
		wantFail          bool
	}{{"disabled", "0", "inherited", false}, {"invalid", "true", "inherited", true}, {"missing token", "1", "", true}} {
		t.Run(tc.name, func(t *testing.T) {
			command := exec.Command(os.Args[0], "-test.run=^TestIntegration$", "-test.v")
			for _, env := range os.Environ() {
				key, _, _ := strings.Cut(env, "=")
				if !strings.HasPrefix(key, "OUTLINE_") && !strings.HasPrefix(key, "INTEGRATION_TESTS") {
					command.Env = append(command.Env, env)
				}
			}
			command.Env = append(command.Env, "INTEGRATION_TESTS="+tc.flag, "OUTLINE_URL="+server.URL, "OUTLINE_TOKEN="+tc.token)
			output, err := command.CombinedOutput()
			if (err != nil) != tc.wantFail {
				t.Fatalf("unexpected integration exit; %s", output)
			}
		})
	}
	if requests != 0 {
		t.Fatal("disabled or invalid integration performed network requests")
	}
}

func TestIntegrationReadAllowlistAndPreflight(t *testing.T) {
	var operations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		operations = append(operations, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth.info":
			fmt.Fprint(w, `{"data":{"user":{"id":"user"},"team":{"id":"actual"}}}`)
		case "/api/collections.info":
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":"authorization_error","message":"private secret"}`)
		default:
			fmt.Fprint(w, `{"data":[]}`)
		}
	}))
	defer server.Close()
	d := newIntegrationDoer(false)
	c, err := outline.New(server.URL, outline.WithHTTPClient(d))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, op := range []string{"documents.create", "documents.update", "documents.delete", "documents.import", "documents.viewed"} {
		if err := c.Raw().Call(ctx, op, params{}, nil); err == nil {
			t.Fatalf("read-only allowed %s", op)
		}
	}
	if len(operations) != 0 {
		t.Fatal("mutating RPC reached read-only server")
	}
	if err := preflightIntegrationWrite(ctx, c, integrationConfig{workspaceID: "wrong", collectionID: "other"}); err == nil {
		t.Fatal("wrong workspace permitted")
	}
	if len(operations) != 1 || operations[0] != "/api/auth.info" {
		t.Fatal("workspace mismatch should stop before collection or mutation")
	}
	if err := preflightIntegrationWrite(ctx, c, integrationConfig{workspaceID: "actual", collectionID: "other"}); err == nil {
		t.Fatal("inaccessible collection permitted")
	}
	if len(operations) != 3 || operations[2] != "/api/collections.info" {
		t.Fatal("collection preflight was not enforced")
	}
}

func TestIntegrationFixtureTrackingAndRedaction(t *testing.T) {
	var deleted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/groups.create":
			fmt.Fprint(w, `{"data":{"id":"owned"}}`)
		case "/api/groups.delete":
			body, _ := io.ReadAll(r.Body)
			deleted = append(deleted, string(body))
			fmt.Fprint(w, `{"success":true}`)
		default:
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":"forbidden","message":"secret content"}`)
		}
	}))
	defer server.Close()
	d := newIntegrationDoer(true)
	c, err := outline.New(server.URL, outline.WithHTTPClient(d))
	if err != nil {
		t.Fatal(err)
	}
	mustCall(t, context.Background(), c, "groups.create", params{"name": "fixture"}, nil)
	err = c.Raw().Call(context.Background(), "groups.info", params{"id": "other"}, nil)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("server content leaked into test error")
	}
	d.cleanup(t, c)
	if len(deleted) != 1 || !strings.Contains(deleted[0], `"id":"owned"`) {
		t.Fatal("cleanup did not delete exactly the created resource")
	}
	d.cleanup(t, c)
	if len(deleted) != 1 {
		t.Fatal("cleanup repeated a successful deletion")
	}
}

func TestIntegrationCleanupIncludesRestoredFixtures(t *testing.T) {
	deletes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/templates.create", "/api/templates.restore":
			fmt.Fprint(w, `{"data":{"id":"owned-template"}}`)
		case "/api/templates.delete":
			deletes++
			fmt.Fprint(w, `{"success":true}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	d := newIntegrationDoer(true)
	c, err := outline.New(server.URL, outline.WithHTTPClient(d))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mustCall(t, ctx, c, "templates.create", params{}, nil)
	mustCall(t, ctx, c, "templates.delete", params{"id": "owned-template"}, nil)
	mustCall(t, ctx, c, "templates.restore", params{"id": "owned-template"}, nil)
	d.cleanup(t, c)
	if deletes != 2 {
		t.Fatal("restored fixture was skipped by cleanup")
	}
}

func TestIntegrationCleanupDiscoversPendingImport(t *testing.T) {
	listings, deletes := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/collections.list":
			listings++
			if listings == 1 {
				fmt.Fprint(w, `{"data":[],"pagination":{"offset":0,"limit":100}}`)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"foreign","name":"other"},{"id":"owned-import","name":"unique-import"}],"pagination":{"offset":0,"limit":100}}`)
		case "/api/collections.delete":
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"id":"owned-import"`) {
				t.Error("cleanup targeted foreign collection")
			}
			deletes++
			fmt.Fprint(w, `{"success":true}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	d := newIntegrationDoer(true)
	c, err := outline.New(server.URL, outline.WithHTTPClient(d))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("main polling stopped before observing async result", func(t *testing.T) {
		registerPendingImportCleanup(t, c, &report{fixtures: d}, "unique-import")
	})
	d.cleanup(t, c)
	if listings < 2 || deletes != 1 {
		t.Fatal("pending import escaped independent cleanup discovery")
	}
}
