package outline_test

import (
	"context"
	"errors"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

func integrationFailure(message string) error { return errors.New(message) }

func checkReadIntegration(t *testing.T, ctx context.Context, c *outline.Client, cfg integrationConfig) {
	t.Helper()
	if !t.Run("identity", func(t *testing.T) {
		info, err := c.Auth.Info(ctx)
		if err != nil || info == nil || info.User.ID == "" || info.Team.ID == "" {
			t.Fatal("authentication did not return user and workspace")
		}
	}) {
		return
	}
	var collectionID string
	t.Run("collections", func(t *testing.T) {
		page, err := c.Collections.ListPage(ctx, outline.PageRequest{Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 0 {
			t.Skip("workspace has no visible collections")
		}
		for _, item := range page.Items {
			if item.ID == "" {
				t.Fatal("collection missing id")
			}
		}
		collectionID = page.Items[0].ID
		found := false
		for item, err := range c.Collections.List(ctx) {
			if err != nil {
				t.Fatal(err)
			}
			if item.ID == collectionID {
				found = true
			}
			break
		}
		if !found {
			t.Fatal("first collection differs across stable first pages")
		}
	})
	t.Run("documents", func(t *testing.T) {
		if collectionID == "" {
			t.Skip("no visible collection")
		}
		opts := outline.ListDocumentsOptions{CollectionID: collectionID, PageSize: 2}
		page, err := c.Documents.ListPage(ctx, opts, outline.PageRequest{Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 0 {
			t.Skip("collection has no visible documents")
		}
		for _, doc := range page.Items {
			if doc.ID == "" || doc.CollectionID != collectionID || doc.Revision < 0 {
				t.Fatal("document identity or revision invalid")
			}
		}
		for doc, err := range c.Documents.List(ctx, opts) {
			if err != nil {
				t.Fatal(err)
			}
			if doc.ID == "" || doc.Revision < 0 {
				t.Fatal("iterator document invalid")
			}
			break
		}
	})
	t.Run("document", func(t *testing.T) {
		if cfg.documentID == "" {
			t.Skip("OUTLINE_DOCUMENT_ID not configured")
		}
		doc, err := c.Documents.Get(ctx, cfg.documentID)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := c.Raw().DocumentsInfo(ctx, raw.DocumentsInfoRequest{Id: &cfg.documentID})
		if err != nil || wire.Body.Data == nil || wire.Body.Data.Id == nil || wire.Body.Data.Revision == nil || wire.Body.Data.Text == nil || doc.ID != *wire.Body.Data.Id {
			t.Fatal("facade and raw document identity differ")
		}
		if doc.Revision != *wire.Body.Data.Revision {
			t.Skip("concurrent_change: document revision changed between reads")
		}
		if doc.Markdown != *wire.Body.Data.Text {
			t.Fatal("same revision produced different Markdown")
		}
		t.Run("tree", func(t *testing.T) {
			if doc.CollectionID == "" {
				t.Skip("document has no collection")
			}
			_, err := c.Collections.Tree(ctx, doc.CollectionID)
			if err != nil {
				t.Fatal(err)
			}
		})
		t.Run("search", func(t *testing.T) {
			if doc.Title == "" {
				t.Skip("document has no searchable title")
			}
			page, err := c.Documents.SearchPage(ctx, outline.SearchOptions{Query: doc.Title, CollectionID: doc.CollectionID}, outline.PageRequest{Limit: 2})
			if err != nil || page == nil {
				t.Fatal("search result invalid")
			}
		})
		t.Run("revisions", func(t *testing.T) {
			list, err := c.Raw().RevisionsList(ctx, raw.RevisionsListRequest{DocumentId: doc.ID})
			if err != nil || list.Body.Data == nil {
				t.Fatal("revision list invalid")
			}
			if len(*list.Body.Data) == 0 {
				t.Skip("document has no saved revisions")
			}
			for _, rev := range *list.Body.Data {
				if rev.Id == nil || *rev.Id == "" {
					t.Fatal("revision identity invalid")
				}
			}
		})
	})
}
