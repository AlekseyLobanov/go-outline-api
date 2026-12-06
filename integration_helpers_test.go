package outline_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

type integrationConfig struct {
	enabled, write, disposable                         bool
	base, token, documentID, workspaceID, collectionID string
}

func loadIntegrationConfig(getenv func(string) string) (integrationConfig, error) {
	var cfg integrationConfig
	flag := getenv("INTEGRATION_TESTS")
	if flag == "" || flag == "0" {
		return cfg, nil
	}
	if flag != "1" {
		return cfg, errors.New("invalid INTEGRATION_TESTS")
	}
	cfg.enabled = true
	cfg.base = getenv("OUTLINE_URL")
	cfg.token = getenv("OUTLINE_TOKEN")
	u, err := url.Parse(cfg.base)
	if err != nil || u == nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return integrationConfig{}, errors.New("invalid or missing OUTLINE_URL")
	}
	if strings.TrimSpace(cfg.token) == "" {
		return integrationConfig{}, errors.New("missing OUTLINE_TOKEN")
	}
	for _, item := range []struct {
		name string
		out  *bool
	}{{"INTEGRATION_TESTS_WRITE", &cfg.write}, {"INTEGRATION_TESTS_DISPOSABLE", &cfg.disposable}} {
		switch getenv(item.name) {
		case "", "0":
		case "1":
			*item.out = true
		default:
			return integrationConfig{}, fmt.Errorf("invalid %s", item.name)
		}
	}
	if cfg.disposable && !cfg.write {
		return integrationConfig{}, errors.New("INTEGRATION_TESTS_DISPOSABLE requires INTEGRATION_TESTS_WRITE")
	}
	cfg.documentID = getenv("OUTLINE_DOCUMENT_ID")
	cfg.workspaceID = getenv("OUTLINE_TEST_WORKSPACE_ID")
	cfg.collectionID = getenv("OUTLINE_TEST_COLLECTION_ID")
	if cfg.write {
		for _, item := range []struct{ name, value string }{{"OUTLINE_TEST_WORKSPACE_ID", cfg.workspaceID}, {"OUTLINE_TEST_COLLECTION_ID", cfg.collectionID}} {
			if strings.TrimSpace(item.value) == "" {
				return integrationConfig{}, fmt.Errorf("missing %s", item.name)
			}
		}
	}
	return cfg, nil
}

type params = map[string]any

// report preserves the source scenarios' grouping, not their old bool-based
// coverage accounting. Only actual go test -json events establish execution.
type report struct {
	disposable bool
	fixtures   *integrationDoer
	runID      string
}

func (r *report) check(t *testing.T, name string, _ []string, fn func(*testing.T)) bool {
	t.Helper()
	complete := false
	passed := t.Run(name, func(t *testing.T) { fn(t); complete = true })
	return passed && complete
}

func mustCall(t *testing.T, ctx context.Context, c *outline.Client, op string, in params, out any) {
	t.Helper()
	if err := c.Raw().Call(ctx, op, in, out); err != nil {
		t.Fatalf("%s: %v", op, err)
	}
}

// Only these RPCs may be reached by the read-only profile. Some operations
// that look like reads (e.g. documents.viewed) have side effects.
var integrationReadRPC = map[string]bool{
	"auth.info": true, "collections.list": true, "collections.info": true, "collections.documents": true,
	"documents.list": true, "documents.info": true, "documents.search": true, "revisions.list": true,
}

type (
	ownedResource   struct{ op, id string }
	integrationDoer struct {
		client  *http.Client
		write   bool
		mu      sync.Mutex
		owned   []ownedResource
		removed map[ownedResource]bool
	}
)

func newIntegrationDoer(write bool) *integrationDoer {
	return &integrationDoer{client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, write: write, removed: map[ownedResource]bool{}}
}

func (d *integrationDoer) Do(req *http.Request) (*http.Response, error) {
	op := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
	if !d.write && !integrationReadRPC[op] {
		return nil, errors.New("integration read-only RPC rejected")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil, errors.New("integration HTTP exchange failed")
	}
	if resp.StatusCode >= 400 {
		// API messages can echo input text. Keep only the machine code and status.
		var body struct {
			Code string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		resp.Body.Close()
		data, _ := json.Marshal(map[string]any{"error": body.Code, "message": "integration request rejected", "status": resp.StatusCode})
		resp.Body = io.NopCloser(bytes.NewReader(data))
		resp.ContentLength = int64(len(data))
		return resp, nil
	}
	if !d.write || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		return resp, nil
	}
	// Test fixtures are bounded; production streams are untouched by this wrapper.
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	resp.Body.Close()
	if readErr != nil || len(data) > 4<<20 {
		return nil, errors.New("integration JSON response exceeds fixture limit or could not be read")
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	var body struct {
		Data    json.RawMessage
		Success bool
	}
	if json.Unmarshal(data, &body) == nil {
		if deleteOp, ok := integrationCreatedRPC[op]; ok {
			var object struct {
				ID               string
				Documents, Users []struct{ ID string }
				FileOperation    *struct{ ID string }
			}
			if json.Unmarshal(body.Data, &object) == nil {
				d.remember(deleteOp, object.ID)
				for _, v := range object.Documents {
					d.remember(deleteOp, v.ID)
				}
				for _, v := range object.Users {
					d.remember(deleteOp, v.ID)
				}
				if object.FileOperation != nil {
					d.remember("fileOperations.delete", object.FileOperation.ID)
				}
			}
		}
		if strings.HasSuffix(op, ".delete") || strings.HasSuffix(op, ".restore") || op == "shares.revoke" {
			if req.GetBody != nil {
				b, e := req.GetBody()
				if e == nil {
					var input struct{ ID string }
					_ = json.NewDecoder(b).Decode(&input)
					b.Close()
					d.mu.Lock()
					deleteOp := op
					removed := true
					if strings.HasSuffix(op, ".restore") {
						deleteOp = strings.TrimSuffix(op, ".restore") + ".delete"
						removed = false
					}
					d.removed[ownedResource{deleteOp, input.ID}] = removed
					d.mu.Unlock()
				}
			}
		}
	}
	return resp, nil
}

var integrationCreatedRPC = map[string]string{
	"collections.create": "collections.delete", "collections.duplicate": "collections.delete",
	"documents.create": "documents.delete", "documents.import": "documents.delete", "documents.duplicate": "documents.delete", "documents.templatize": "templates.delete",
	"groups.create": "groups.delete", "users.invite": "users.delete", "comments.create": "comments.delete",
	"stars.create": "stars.delete", "pins.create": "pins.delete", "subscriptions.create": "subscriptions.delete",
	"templates.create": "templates.delete", "templates.duplicate": "templates.delete", "shares.create": "shares.revoke",
	"oauthClients.create": "oauthClients.delete", "webhookSubscriptions.create": "webhookSubscriptions.delete",
	"attachments.create": "attachments.delete", "attachments.createFromUrl": "attachments.delete",
	"collections.export": "fileOperations.delete", "collections.export_all": "fileOperations.delete",
}

func (d *integrationDoer) remember(op, id string) {
	if id == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.owned = append(d.owned, ownedResource{op, id})
}

func (d *integrationDoer) cleanup(t *testing.T, c *outline.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	d.mu.Lock()
	items := append([]ownedResource(nil), d.owned...)
	d.mu.Unlock()
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		d.mu.Lock()
		gone := d.removed[item]
		d.mu.Unlock()
		if gone {
			continue
		}
		err := c.Raw().Call(ctx, item.op, params{"id": item.id}, nil)
		if err != nil && !errors.Is(err, outline.ErrNotFound) {
			t.Errorf("cleanup %s fixture %s failed", item.op, item.id)
		}
	}
}

// Register before dispatch: an acknowledged import can finish after the main
// polling context has expired. Discover only this invocation's unique name.
func registerPendingImportCleanup(t *testing.T, c *outline.Client, r *report, name string) *string {
	knownID := new(string)
	t.Cleanup(func() {
		if *knownID != "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for {
			for coll, err := range c.Collections.List(ctx) {
				if err != nil {
					t.Errorf("cleanup discovery failed for import %s", name)
					return
				}
				if coll.Name == name {
					r.fixtures.remember("collections.delete", coll.ID)
					return
				}
			}
			select {
			case <-ctx.Done():
				t.Errorf("cleanup could not resolve pending import %s", name)
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
	return knownID
}
