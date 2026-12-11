package outline_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func checkWriteIntegration(t *testing.T, ctx context.Context, c *outline.Client, r *report) {
	runID := time.Now().UTC().Format("20060102T150405.000000000")
	var collection struct{ Data struct{ ID, Name string } }
	if !r.check(t, "create_collection", []string{"collections.create"}, func(t *testing.T) {
		mustCall(t, ctx, c, "collections.create", params{"name": "SDK integration " + runID}, &collection)
		if collection.Data.ID == "" || collection.Data.Name != "SDK integration "+runID {
			t.Fatal("missing created collection")
		}
	}) {
		return
	}
	collID := collection.Data.ID
	r.check(t, "collection_list", []string{"collections.list"}, func(t *testing.T) {
		for item, err := range c.Collections.List(ctx) {
			if err != nil {
				t.Fatal(err)
			}
			if item.ID == collID {
				return
			}
		}
		t.Fatal("created collection absent from listing")
	})
	draft, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "Unpublished fixture", Markdown: "draft text", CollectionID: collID})
	if err != nil {
		t.Fatal(err)
	}
	r.check(t, "draft", []string{"documents.create", "documents.info"}, func(t *testing.T) {
		var info struct {
			Data struct {
				ID          string
				PublishedAt *string
				Text        string
			}
		}
		mustCall(t, ctx, c, "documents.info", params{"id": draft.ID}, &info)
		if info.Data.ID != draft.ID || info.Data.PublishedAt != nil || strings.TrimSpace(info.Data.Text) != "draft text" {
			t.Fatal("draft wire shape or default publication changed")
		}
	})
	const keyword = "quasarfixture"
	parent, err := c.Documents.Create(ctx, outline.CreateDocument{Title: keyword + " parent", Markdown: "Parent body.", CollectionID: collID, Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	child, err := c.Documents.Create(ctx, outline.CreateDocument{Title: keyword + " child", Markdown: "Child body.", ParentDocumentID: parent.ID, Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	r.check(t, "tree", []string{"collections.documents"}, func(t *testing.T) {
		tree, err := c.Collections.Tree(ctx, collID)
		if err != nil {
			t.Fatal(err)
		}
		for _, node := range tree {
			if node.ID != parent.ID {
				continue
			}
			for _, sub := range node.Children {
				if sub.ID == child.ID {
					return
				}
			}
		}
		t.Fatal("published child missing under created parent")
	})
	r.check(t, "compare_and_swap", []string{"documents.info", "documents.update"}, func(t *testing.T) {
		before, err := c.Documents.Get(ctx, child.ID)
		if err != nil {
			t.Fatal(err)
		}
		changed, err := c.Documents.ReplaceMarkdown(ctx, child.ID, "Winning text.", outline.IfRevision(before.Revision))
		if err != nil || changed == nil || changed.Revision <= before.Revision {
			t.Fatalf("first write did not advance revision: %v", err)
		}
		_, err = c.Documents.ReplaceMarkdown(ctx, child.ID, "Stale text.", outline.IfRevision(before.Revision))
		var apiErr *outline.APIError
		if !errors.Is(err, outline.ErrConflict) || !errors.As(err, &apiErr) || apiErr.StatusCode != 409 || apiErr.Code != "document_conflict" {
			t.Fatalf("stale write: expected 409 document_conflict, got %v", err)
		}
		after, err := c.Documents.Get(ctx, child.ID)
		if err != nil || after.Revision != changed.Revision || strings.TrimSpace(after.Markdown) != "Winning text." {
			t.Fatalf("stale write changed document or revision: %v", err)
		}
	})
	r.check(t, "search_pages", []string{"documents.search"}, func(t *testing.T) {
		opts := outline.SearchOptions{Query: keyword, CollectionID: collID, PageSize: 1}
		// Search indexing may finish asynchronously. Only retry the read.
		deadline := time.Now().Add(40 * time.Second)
		for {
			found := map[string]bool{}
			for hit, err := range c.Documents.Search(ctx, opts) {
				if err != nil {
					t.Fatal(err)
				}
				if found[hit.Document.ID] {
					t.Fatal("duplicate hit on distinct pages")
				}
				full, err := c.Documents.Get(ctx, hit.Document.ID)
				if err != nil || hit.Document.URL == "" || hit.Document.URL != full.URL || hit.Document.Markdown != full.Markdown || hit.Document.Revision != full.Revision {
					t.Fatal("search and Get returned different Markdown document fields")
				}
				found[hit.Document.ID] = true
			}
			if found[parent.ID] && found[child.ID] && len(found) == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected both published fixture documents across pages; got %d", len(found))
			}
			time.Sleep(time.Second)
		}
		first, err := c.Documents.SearchPage(ctx, opts, outline.PageRequest{Offset: 0, Limit: 1})
		if err != nil || len(first.Items) != 1 {
			t.Fatalf("explicit first page: %v", err)
		}
		second, err := c.Documents.SearchPage(ctx, opts, outline.PageRequest{Offset: 1, Limit: 1})
		if err != nil || len(second.Items) != 1 || first.Items[0].Document.ID == second.Items[0].Document.ID {
			t.Fatalf("explicit second page: %v", err)
		}
	})
	r.check(t, "attachment_round_trip", []string{"attachments.create", "attachments.redirect"}, func(t *testing.T) {
		data := []byte("SDK fixture\n")
		a, err := c.Attachments.Upload(ctx, outline.UploadOptions{Name: "note.txt", ContentType: "text/plain", DocumentID: child.ID, Size: int64(len(data))}, bytes.NewReader(data))
		if err != nil || a == nil || a.ID == "" {
			t.Fatalf("upload attachment: %v", err)
		}
		var out bytes.Buffer
		if err := c.Attachments.Download(ctx, a.ID, &out); err != nil || !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("download attachment bytes: %v", err)
		}
	})
	checkReadShapes(t, ctx, c, r, collID, child.ID)
	checkGroupLifecycle(t, ctx, c, r)
	checkDocumentLifecycle(t, ctx, c, r, collID, parent.ID, child.ID)
	checkBacklinks(t, ctx, c, r, collID, parent.ID)
	checkExtra(t, ctx, c, r, collID, child.ID)
	checkCollectionLifecycle(t, ctx, c, r)
	checkAdminFixture(t, ctx, c, r, collID, child.ID)
	checkReadiness(t, ctx, c, r, collID)
	checkCapabilities(t, ctx, c, r, collID, child.ID)
	checkIdentityCapabilities(t, ctx, c, r, collID, child.ID)
	checkUnknownWriteResult(t, ctx, c, r, collID)
}
