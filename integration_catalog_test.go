package outline_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// The live matrix passes inputs through the generated request and response
// types. A test driven entirely by untyped JSON could miss a broken decoder.
func namedEnvelope(t *testing.T, ctx context.Context, c *raw.Client, op string, in params) json.RawMessage {
	t.Helper()
	normalize := func(name string) string {
		return strings.ToLower(strings.NewReplacer(".", "", "_", "").Replace(name))
	}
	rc := reflect.ValueOf(c)
	for i := 0; i < rc.NumMethod(); i++ {
		if normalize(rc.Type().Method(i).Name) != normalize(op) {
			continue
		}
		method := rc.Method(i)
		req := reflect.New(method.Type().In(1))
		input, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(input, req.Interface()); err != nil {
			t.Fatalf("generated %s input: %v", op, err)
		}
		result := method.Call([]reflect.Value{reflect.ValueOf(ctx), req.Elem()})
		if !result[1].IsNil() {
			t.Fatalf("generated %s: %v", op, result[1].Interface())
		}
		body := result[0].Elem().FieldByName("Body")
		wire, err := json.Marshal(body.Interface())
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct{ Data json.RawMessage }
		if err := json.Unmarshal(wire, &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	t.Fatalf("generated operation %s has no named method", op)
	return nil
}

func checkReadShapes(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID, docID string) {
	t.Helper()
	type probe struct {
		name       string
		input      params
		arrayField string
	}
	tests := []probe{
		{"users.list", nil, ""},
		{"documents.viewed", nil, ""},
		{"documents.search_titles", params{"query": "quasarfixture", "collectionId": collID}, ""},
		{"documents.users", params{"id": docID}, ""},
		{"documents.memberships", params{"id": docID}, "memberships"},
		{"documents.group_memberships", params{"id": docID}, "groupMemberships"},
		{"collections.memberships", params{"id": collID}, "memberships"},
		{"groupMemberships.list", nil, "groupMemberships"},
		{"webhookSubscriptions.list", nil, ""},
		{"apiKeys.list", nil, ""},
		{"documents.list", params{"collectionId": collID}, ""},
		{"documents.drafts", params{"collectionId": collID}, ""},
		{"documents.archived", nil, ""},
		{"documents.deleted", nil, ""},
		{"attachments.list", params{"documentId": docID}, ""},
		{"revisions.list", params{"documentId": docID}, ""},
		{"events.list", nil, ""},
		{"fileOperations.list", params{"type": "export"}, ""},
		{"templates.list", nil, ""},
		{"views.list", params{"documentId": docID}, ""},
		{"groups.list", nil, "groups"},
		{"pins.list", params{"collectionId": collID}, "pins"},
		{"stars.list", nil, "stars"},
		{"notifications.list", nil, "notifications"},
		{"userMemberships.list", nil, "memberships"},
		{"relationships.list", params{"documentId": docID}, "relationships"},
	}
	for _, p := range tests {
		r.check(t, p.name, []string{p.name}, func(t *testing.T) {
			if p.input == nil {
				p.input = params{}
			}
			p.input["limit"] = 2
			data := namedEnvelope(t, ctx, c.Raw(), p.name, p.input)
			if p.arrayField != "" {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(data, &obj); err != nil {
					t.Fatalf("expected object at data: %v", err)
				}
				data = obj[p.arrayField]
			}
			if len(data) == 0 || data[0] != '[' {
				t.Fatalf("expected result array at data %q", p.arrayField)
			}
		})
	}
}

func checkGroupLifecycle(t *testing.T, ctx context.Context, c *outline.Client, r *report) {
	t.Helper()
	r.check(t, "group_lifecycle", []string{"groups.create", "groups.update", "groups.info", "groups.delete"}, func(t *testing.T) {
		var group struct{ Data struct{ ID, Name string } }
		mustCall(t, ctx, c, "groups.create", params{"name": "Fixture editors " + r.runID}, &group)
		id := group.Data.ID
		if id == "" || group.Data.Name != "Fixture editors "+r.runID {
			t.Fatal("missing new group")
		}
		mustCall(t, ctx, c, "groups.update", params{"id": id, "name": "Renamed fixture group " + r.runID}, nil)
		mustCall(t, ctx, c, "groups.info", params{"id": id}, &group)
		if group.Data.Name != "Renamed fixture group "+r.runID {
			t.Fatal("group update did not persist")
		}
		mustCall(t, ctx, c, "groups.delete", params{"id": id}, nil)
		err := c.Raw().Call(ctx, "groups.info", params{"id": id}, &group)
		if !errors.Is(err, outline.ErrForbidden) && !errors.Is(err, outline.ErrNotFound) {
			t.Fatalf("deleted group is still accessible: %v", err)
		}
		var listing struct {
			Data       struct{ Groups []struct{ ID string } }
			Pagination struct{ Total int }
		}
		for offset := 0; ; offset += 25 {
			mustCall(t, ctx, c, "groups.list", params{"name": "Renamed fixture group " + r.runID, "offset": offset, "limit": 25}, &listing)
			for _, g := range listing.Data.Groups {
				if g.ID == id {
					t.Fatal("deleted group still listed")
				}
			}
			if offset+len(listing.Data.Groups) >= listing.Pagination.Total || len(listing.Data.Groups) == 0 {
				break
			}
		}
	})
}

func checkDocumentLifecycle(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID, parentID, childID string) {
	t.Helper()
	r.check(t, "current_revision", []string{"revisions.info"}, func(t *testing.T) {
		var rev struct {
			Data struct{ ID, DocumentID string }
		}
		mustCall(t, ctx, c, "revisions.info", params{"documentId": childID}, &rev)
		if rev.Data.ID == "" || rev.Data.DocumentID != childID {
			t.Fatal("wrong revision for document")
		}
	})
	r.check(t, "markdown_export", []string{"documents.export"}, func(t *testing.T) {
		var body struct{ Data string }
		mustCall(t, ctx, c, "documents.export", params{"id": childID}, &body)
		if !strings.Contains(body.Data, "Winning text.") {
			t.Fatal("expected persisted markdown in JSON export")
		}
	})
	r.check(t, "copy_move_archive_restore_trash", []string{"documents.duplicate", "documents.move", "documents.archive", "documents.restore", "documents.delete", "documents.deleted"}, func(t *testing.T) {
		var dup struct {
			Data struct{ Documents []struct{ ID, Title string } }
		}
		mustCall(t, ctx, c, "documents.duplicate", params{"id": childID, "collectionId": collID, "publish": true, "title": "Lifecycle copy"}, &dup)
		if len(dup.Data.Documents) != 1 || dup.Data.Documents[0].ID == childID || dup.Data.Documents[0].Title != "Lifecycle copy" {
			t.Fatal("unexpected duplicate")
		}
		id := dup.Data.Documents[0].ID
		ref := params{"id": id}
		mustCall(t, ctx, c, "documents.move", params{"id": id, "parentDocumentId": parentID}, nil)
		var doc struct {
			Data struct {
				ParentDocumentID string
				ArchivedAt       *string
			}
		}
		mustCall(t, ctx, c, "documents.info", ref, &doc)
		if doc.Data.ParentDocumentID != parentID {
			t.Fatal("parentDocumentId not persisted after move")
		}
		mustCall(t, ctx, c, "documents.archive", ref, &doc)
		if doc.Data.ArchivedAt == nil {
			t.Fatal("archive returned no timestamp")
		}
		doc.Data.ArchivedAt = nil
		mustCall(t, ctx, c, "documents.restore", ref, &doc)
		if doc.Data.ArchivedAt != nil {
			t.Fatal("restored document is still archived")
		}
		mustCall(t, ctx, c, "documents.delete", ref, nil)
		var trash struct{ Data []struct{ ID string } }
		mustCall(t, ctx, c, "documents.deleted", params{"collectionId": collID, "limit": 25}, &trash)
		for _, item := range trash.Data {
			if item.ID == id {
				return
			}
		}
		t.Fatal("deleted copy missing from trash")
	})
}

func checkBacklinks(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID, targetID string) {
	t.Helper()
	r.check(t, "backlink_create_list_and_lookup", []string{"relationships.list", "relationships.info"}, func(t *testing.T) {
		target, err := c.Documents.Get(ctx, targetID)
		if err != nil {
			t.Fatal(err)
		}
		source, err := c.Documents.Create(ctx, outline.CreateDocument{
			CollectionID: collID, Publish: true, Title: "Backlink source", Markdown: "[Target document](" + target.URL + ")",
		})
		if err != nil {
			t.Fatal(err)
		}
		var id string
		type relation struct{ ID, DocumentID, ReverseDocumentID, Type string }
		deadline := time.Now().Add(25 * time.Second)
		for {
			var results struct {
				Data struct{ Relationships []relation }
			}
			mustCall(t, ctx, c, "relationships.list", params{"documentId": targetID, "type": "backlink"}, &results)
			for _, x := range results.Data.Relationships {
				if x.DocumentID == targetID && x.ReverseDocumentID == source.ID {
					id = x.ID
				}
			}
			if id != "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Outline worker did not materialize backlink")
			}
			time.Sleep(250 * time.Millisecond)
		}
		var item struct {
			Data struct {
				Relationship relation
				Documents    []struct{ ID string }
			}
		}
		mustCall(t, ctx, c, "relationships.info", params{"id": id}, &item)
		x := item.Data.Relationship
		if x.ID != id || x.Type != "backlink" || x.DocumentID != targetID || x.ReverseDocumentID != source.ID || len(item.Data.Documents) != 2 {
			t.Fatal("unexpected backlink details")
		}
	})
}
