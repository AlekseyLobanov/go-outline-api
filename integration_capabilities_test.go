package outline_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// checkCapabilities verifies previously unexercised methods against resources
// created by this run. An absent-id 403 is not evidence of an edition restriction.
func checkCapabilities(t *testing.T, ctx context.Context, c *outline.Client, r *report, _, docID string) {
	t.Helper()
	r.check(t, "insights_owned_document", []string{"documents.insights"}, func(t *testing.T) {
		var enabled struct {
			Data struct {
				ID              string
				InsightsEnabled bool
			}
		}
		mustCall(t, ctx, c, "documents.update", params{"id": docID, "insightsEnabled": true}, &enabled)
		if enabled.Data.ID != docID || !enabled.Data.InsightsEnabled {
			t.Fatal("owned document did not enable insights")
		}
		result, err := c.Raw().DocumentsInsights(ctx, raw.DocumentsInsightsRequest{Id: docID})
		if err != nil || result.Body.Data == nil {
			t.Fatal("read owned document insights: expected a decoded array")
		}
		// Fresh documents need not have aggregated statistics yet. The method
		// promises the available insight rows, not immediate worker completion.
	})
}

// checkIdentityCapabilities accepts externally provisioned test identities. It
// never bootstraps a user, obtains a production credential, or sends email.
func checkIdentityCapabilities(t *testing.T, ctx context.Context, c *outline.Client, r *report, _, docID string) {
	t.Helper()
	r.check(t, "recipient_notification_lifecycle", []string{"notifications.update", "notifications.update_all"}, func(t *testing.T) {
		member, memberID := integrationMember(t, ctx, c)
		type notification struct {
			ID, UserID, DocumentID string
			ViewedAt               *time.Time
		}
		list := func() []notification {
			t.Helper()
			var result struct {
				Data       struct{ Notifications []notification }
				Pagination struct{ Total int }
			}
			mustCall(t, ctx, member, "notifications.list", params{"limit": 100}, &result)
			if result.Data.Notifications == nil || result.Pagination.Total > len(result.Data.Notifications) {
				t.Fatal("notification fixture exceeds bounded listing")
			}
			return result.Data.Notifications
		}
		// update_all affects every notification owned by the recipient. Require an
		// empty disposable recipient so unrelated notifications cannot be changed.
		if len(list()) != 0 {
			t.Fatal("OUTLINE_TEST_MEMBER_TOKEN recipient must have no existing notifications for update_all")
		}
		private := integrationPrivateCollection(t, ctx, c)
		doc, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK owned notification", Markdown: "Notification fixture", CollectionID: private, Publish: true})
		if err != nil {
			t.Fatal("create notification fixture")
		}
		mustCall(t, ctx, c, "documents.add_user", params{"id": doc.ID, "userId": memberID, "permission": "read"}, nil)
		waitCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		var id string
		for id == "" {
			for _, n := range list() {
				if n.DocumentID != doc.ID || n.UserID != memberID {
					t.Fatal("unexpected recipient notification; refusing update_all")
				}
				id = n.ID
			}
			if id == "" {
				select {
				case <-waitCtx.Done():
					t.Fatal("owned recipient notification was not created before deadline")
				case <-time.After(200 * time.Millisecond):
				}
			}
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		var result struct{ Data notification }
		mustCall(t, ctx, member, "notifications.update", params{"id": id, "viewedAt": now}, &result)
		if result.Data.ID != id || result.Data.UserID != memberID || result.Data.ViewedAt == nil {
			t.Fatal("mark owned notification read")
		}
		check := func(read bool) {
			t.Helper()
			found := false
			for _, n := range list() {
				if n.DocumentID != doc.ID || n.UserID != memberID {
					t.Fatal("refusing to alter unrelated recipient notifications")
				}
				if n.ID == id {
					found = true
					if (n.ViewedAt != nil) != read {
						t.Fatal("notification read/unread state did not persist")
					}
				}
			}
			if !found {
				t.Fatal("owned notification disappeared")
			}
		}
		check(true)
		var all struct {
			Success bool
			Data    struct{ Total int }
		}
		mustCall(t, ctx, member, "notifications.update_all", params{"viewedAt": nil}, &all)
		if !all.Success || all.Data.Total < 1 {
			t.Fatal("update_all did not change owned recipient notification")
		}
		check(false)
	})
	r.check(t, "access_request_lifecycle", []string{"accessRequests.create", "accessRequests.info", "accessRequests.approve", "accessRequests.dismiss"}, func(t *testing.T) {
		member, memberID := integrationMember(t, ctx, c)
		private := integrationPrivateCollection(t, ctx, c)
		for _, action := range []string{"approve", "dismiss"} {
			d, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK owned access request", Markdown: "Private access fixture", CollectionID: private, Publish: true})
			if err != nil {
				t.Fatal("create owned access-request document")
			}
			if _, err := member.Documents.Get(ctx, d.ID); !errors.Is(err, outline.ErrForbidden) && !errors.Is(err, outline.ErrNotFound) {
				t.Fatal("secondary identity already has access to closed fixture")
			}
			var created struct {
				Data struct{ ID, UserID, DocumentID, Status string }
			}
			mustCall(t, ctx, member, "accessRequests.create", params{"documentId": d.ID}, &created)
			id := created.Data.ID
			if id == "" || created.Data.UserID != memberID || created.Data.DocumentID != d.ID || created.Data.Status != "pending" {
				t.Fatal("access request ownership/status mismatch")
			}
			var info struct{ Data struct{ ID, Status string } }
			mustCall(t, ctx, member, "accessRequests.info", params{"id": id}, &info)
			if info.Data.ID != id || info.Data.Status != "pending" {
				t.Fatal("pending access request did not persist")
			}
			input := params{"id": id}
			if action == "approve" {
				input["permission"] = "read"
			}
			mustCall(t, ctx, c, "accessRequests."+action, input, nil)
			mustCall(t, ctx, member, "accessRequests.info", params{"id": id}, &info)
			expected := "approved"
			if action == "dismiss" {
				expected = "dismissed"
			}
			if info.Data.ID != id || info.Data.Status != expected {
				t.Fatal("access-request decision did not persist")
			}
			doc, err := member.Documents.Get(ctx, d.ID)
			if action == "approve" {
				if err != nil || doc == nil || doc.ID != d.ID || doc.Markdown != d.Markdown {
					t.Fatal("approved access did not expose unchanged fixture")
				}
			} else if !errors.Is(err, outline.ErrForbidden) && !errors.Is(err, outline.ErrNotFound) {
				t.Fatal("dismissed request granted document access")
			}
		}
	})
	r.check(t, "own_membership_settings", []string{"userMemberships.update"}, func(t *testing.T) {
		member, memberID := integrationMember(t, ctx, c)
		mustCall(t, ctx, c, "documents.add_user", params{"id": docID, "userId": memberID, "permission": "read_write"}, nil)
		type membership struct{ ID, UserID, DocumentID, Index string }
		list := func() []membership {
			t.Helper()
			var result struct {
				Data struct{ Memberships []membership }
			}
			mustCall(t, ctx, member, "documents.memberships", params{"id": docID, "limit": 100}, &result)
			return result.Data.Memberships
		}
		var id string
		for _, item := range list() {
			if item.UserID == memberID && item.DocumentID == docID {
				id = item.ID
				break
			}
		}
		if id == "" {
			t.Fatal("missing current user's direct fixture membership")
		}
		const index = "a1"
		updated, err := member.Raw().UserMembershipsUpdate(ctx, raw.UserMembershipsUpdateRequest{Id: id, Index: index})
		if err != nil || updated.Body.Data == nil || updated.Body.Data.Id == nil || *updated.Body.Data.Id != id {
			t.Fatal("update owned membership index")
		}
		if value, err := updated.Body.Data.Index.Get(); err != nil || value != index {
			t.Fatal("updated owned membership index missing from response")
		}
		for _, item := range list() {
			if item.ID == id {
				if item.UserID != memberID || item.DocumentID != docID || item.Index != index {
					t.Fatal("owned membership update did not persist")
				}
				return
			}
		}
		t.Fatal("updated owned membership disappeared")
	})
	r.check(t, "api_key_lifecycle", []string{"apiKeys.create", "apiKeys.delete"}, func(t *testing.T) {
		app := integrationApp(t)
		who, err := app.Auth.Info(ctx)
		runner, runnerErr := c.Auth.Info(ctx)
		if err != nil || runnerErr != nil || who == nil || runner == nil || who.Team.ID != runner.Team.ID {
			t.Fatal("APP fixture must authenticate in runner workspace")
		}
		var created struct{ Data struct{ ID, Value string } }
		mustCall(t, ctx, app, "apiKeys.create", params{"name": "SDK disposable key"}, &created)
		if created.Data.ID == "" {
			t.Fatal("created API key has no ID")
		}
		id := created.Data.ID
		removed := false
		t.Cleanup(func() {
			if removed {
				return
			}
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := app.Raw().Call(cleanupCtx, "apiKeys.delete", params{"id": id}, nil); err != nil {
				t.Error("cleanup own APP-created API key failed")
			}
		})
		if created.Data.Value == "" {
			t.Fatal("new API key has no usable value")
		}
		key, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(created.Data.Value), outline.WithHTTPClient(newIntegrationDoer(true)))
		if err != nil {
			t.Fatal("construct client for own API key")
		}
		identity, err := key.Auth.Info(ctx)
		if err != nil || identity == nil || identity.User.ID != who.User.ID {
			t.Fatal("own API key does not identify APP owner")
		}
		mustCall(t, ctx, app, "apiKeys.delete", params{"id": id}, nil)
		removed = true
		if _, err := key.Auth.Info(ctx); !errors.Is(err, outline.ErrUnauthorized) {
			t.Fatal("deleted API key still authenticates")
		}
		if _, err := c.Auth.Info(ctx); err != nil {
			t.Fatal("primary runner stopped authenticating after owned-key deletion")
		}
	})
}

func integrationMember(t *testing.T, ctx context.Context, c *outline.Client) (*outline.Client, string) {
	t.Helper()
	token := os.Getenv("OUTLINE_TEST_MEMBER_TOKEN")
	if token == "" {
		t.Skip("requires externally provisioned OUTLINE_TEST_MEMBER_TOKEN")
	}
	member, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(token), outline.WithHTTPClient(newIntegrationDoer(true)))
	if err != nil {
		t.Fatal("invalid secondary test identity configuration")
	}
	who, err := member.Auth.Info(ctx)
	runner, runnerErr := c.Auth.Info(ctx)
	if err != nil || runnerErr != nil || who == nil || runner == nil || who.User.ID == runner.User.ID || who.Team.ID != runner.Team.ID {
		t.Fatal("secondary test identity must differ from runner and share its workspace")
	}
	return member, who.User.ID
}

func integrationPrivateCollection(t *testing.T, ctx context.Context, c *outline.Client) string {
	t.Helper()
	var created struct {
		Data struct {
			ID         string
			Permission *string
		}
	}
	mustCall(t, ctx, c, "collections.create", params{"name": "SDK owned private capabilities", "permission": nil, "sharing": false}, &created)
	if created.Data.ID == "" || created.Data.Permission != nil {
		t.Fatal("fixture collection is not private")
	}
	return created.Data.ID
}

type integrationAppDoer struct {
	base         *integrationDoer
	cookie, csrf string
}

func (d integrationAppDoer) Do(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header.Set("Cookie", d.cookie)
	copy.Header.Set("X-CSRF-Token", d.csrf)
	return d.base.Do(copy)
}

func integrationApp(t *testing.T) *outline.Client {
	t.Helper()
	token, cookie, csrf := os.Getenv("OUTLINE_TEST_APP_TOKEN"), os.Getenv("OUTLINE_TEST_APP_COOKIE"), os.Getenv("OUTLINE_TEST_APP_CSRF")
	if token == "" && cookie == "" && csrf == "" {
		t.Skip("requires externally provisioned APP fixture")
	}
	if token != "" && (cookie != "" || csrf != "") {
		t.Fatal("APP fixture must choose bearer or cookie/CSRF authentication")
	}
	var doer interface {
		Do(*http.Request) (*http.Response, error)
	} = newIntegrationDoer(true)
	if token == "" {
		if cookie == "" || csrf == "" {
			t.Fatal("OUTLINE_TEST_APP_COOKIE and OUTLINE_TEST_APP_CSRF are both required")
		}
		doer = integrationAppDoer{base: newIntegrationDoer(true), cookie: cookie, csrf: csrf}
	}
	app, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(token), outline.WithHTTPClient(doer))
	if err != nil {
		t.Fatal("invalid APP fixture configuration")
	}
	return app
}
