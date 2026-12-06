package outline_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// These checks receive only disposable fixture IDs and create their own
// mutable resources. No OAuth authorization flow or webhook delivery is run.
func checkAdditional(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID, docID string) {
	t.Helper()
	r.check(t, "webhook_configuration_without_delivery", []string{"webhookSubscriptions.create", "webhookSubscriptions.list", "webhookSubscriptions.update", "webhookSubscriptions.delete"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		// The model supports an empty event selection; no events are delivered.
		// The target is additionally confined to the Outline container's loopback.
		const address = "http://127.0.0.1:9/sdk-test-discard"
		const renamed = "SDK renamed silent hook"
		id := f.object("webhookSubscriptions.create", params{"name": "SDK silent hook", "url": address, "events": []string{}}).ID
		got, err := c.Raw().WebhookSubscriptionsUpdate(ctx, raw.WebhookSubscriptionsUpdateRequest{Id: id, Name: renamed, Url: address, Events: []string{}})
		if err != nil || got.Body.Data == nil || got.Body.Data.Name == nil || *got.Body.Data.Name != renamed || got.Body.Data.Url == nil || *got.Body.Data.Url != address {
			t.Fatalf("update silent webhook: %v", err)
		}
		assertListed(t, f.call("webhookSubscriptions.list", params{"query": renamed}), "", id, true)
		f.call("webhookSubscriptions.delete", params{"id": id})
		assertListed(t, f.call("webhookSubscriptions.list", params{"query": renamed}), "", id, false)
	})
	r.check(t, "stream_import_tree_templatize_unpublish", []string{"documents.import", "documents.documents", "documents.templatize", "documents.unpublish", "templates.info"}, func(t *testing.T) {
		rpc := c.Raw()
		const text = "Only the streamed Markdown import contains this paragraph."
		publish := true
		// A plain Reader (no size or Seek method) exercises real chunked transfer.
		src := struct{ io.Reader }{strings.NewReader("# Streaming fixture\n\n" + text + "\n")}
		created, err := rpc.DocumentsImport(ctx, raw.DocumentsImportRequest{ParentDocumentID: docID, File: src, Filename: "SDK-import.md", ContentType: "text/markdown", Publish: &publish})
		if err != nil || created.Body.Data == nil || created.Body.Data.Id == nil {
			t.Fatalf("stream Markdown import: %v", err)
		}
		id := *created.Body.Data.Id
		d, err := c.Documents.Get(ctx, id)
		if err != nil || d.PublishedAt == nil || d.ParentDocumentID != docID || !strings.Contains(d.Markdown, text) {
			t.Fatalf("read imported document and parent: %v", err)
		}
		tree, err := rpc.DocumentsDocuments(ctx, raw.DocumentsDocumentsRequest{Id: docID})
		if err != nil || tree.Body.Data == nil || tree.Body.Data.Children == nil {
			t.Fatalf("document subtree: %v", err)
		}
		found := false
		for _, node := range *tree.Body.Data.Children {
			if node.Id != nil && *node.Id == id {
				found = true
			}
		}
		if !found {
			t.Fatal("published import missing from parent's subtree")
		}
		template := raw.DocumentsTemplatizeRequest{Id: id, Publish: true}
		template.CollectionId.Set(collID)
		copy, err := rpc.DocumentsTemplatize(ctx, template)
		if err != nil || copy.Body.Data == nil || copy.Body.Data.Id == nil || copy.Body.Data.Title == nil || *copy.Body.Data.Title != d.Title {
			t.Fatalf("template from imported document: %v", err)
		}
		templateID := *copy.Body.Data.Id
		f := rpcFixture{t, ctx, rpc}
		full := f.object("templates.info", params{"id": templateID})
		if !bytes.Contains(full.Data, []byte(text)) {
			t.Fatal("template lost imported content")
		}
		f.call("templates.delete", params{"id": templateID})
		_, err = rpc.DocumentsUnpublish(ctx, raw.DocumentsUnpublishRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		readBack, err := c.Documents.Get(ctx, id)
		if err != nil || readBack.PublishedAt != nil || !strings.Contains(readBack.Markdown, text) {
			t.Fatalf("unpublished import readback: %v", err)
		}
	})
	r.check(t, "delete_owned_attachment", []string{"attachments.create", "attachments.delete", "attachments.redirect"}, func(t *testing.T) {
		const body = "Disposable attachment"
		obj, err := c.Attachments.Upload(ctx, outline.UploadOptions{Name: "sdk-remove.txt", Size: int64(len(body)), ContentType: "text/plain", DocumentID: docID}, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := c.Attachments.Download(ctx, obj.ID, &b); err != nil || b.String() != body {
			t.Fatalf("read own fixture before deletion: %v", err)
		}
		gone, err := c.Raw().AttachmentsDelete(ctx, raw.AttachmentsDeleteRequest{Id: obj.ID})
		if err != nil || gone.Body.Success == nil || !*gone.Body.Success {
			t.Fatalf("delete attachment: %v", err)
		}
		if err := c.Attachments.Download(ctx, obj.ID, io.Discard); !errors.Is(err, outline.ErrNotFound) {
			t.Fatalf("deleted attachment must return 404: %v", err)
		}
	})
}
