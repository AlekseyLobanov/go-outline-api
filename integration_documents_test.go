package outline_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

func checkReadiness(t *testing.T, ctx context.Context, c *outline.Client, r *report, collectionID string) {
	t.Helper()
	checkOwnedTransfers(t, ctx, c, r, collectionID)
	r.check(t, "facade_edit_modes_and_race", []string{"documents.list", "documents.update", "documents.info"}, func(t *testing.T) {
		d, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK edit modes", Markdown: "Original Original\n\nUnicode Привет\n\n- first\n- second\n\n[link](https://example.invalid)\n\n```go\nx := 1\n```\n", CollectionID: collectionID, Publish: true})
		if err != nil {
			t.Fatal(err)
		}
		first, err := c.Documents.AppendMarkdown(ctx, d.ID, "\n\nTail", outline.IfRevision(d.Revision))
		if err != nil {
			t.Fatal(err)
		}
		second, err := c.Documents.PrependMarkdown(ctx, d.ID, "Head\n\n", outline.IfRevision(first.Revision))
		if err != nil {
			t.Fatal(err)
		}
		patched, err := c.Documents.PatchMarkdown(ctx, d.ID, "Original", "Changed", outline.IfRevision(second.Revision))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(patched.Markdown, "Head") || !strings.Contains(patched.Markdown, "Changed Original") || !strings.Contains(patched.Markdown, "x := 1") || !strings.HasSuffix(strings.TrimSpace(patched.Markdown), "Tail") {
			t.Fatal("edit modes lost unaffected Markdown")
		}
		// Compare with the server-normalized baseline, not the input syntax:
		// Outline serializes unordered lists with its own bullet style.
		_, untouched, ok := strings.Cut(d.Markdown, "\n\n")
		if !ok || !strings.Contains(patched.Markdown, strings.TrimSpace(untouched)) {
			t.Fatal("local patch changed untouched server-normalized Markdown")
		}
		removed, err := c.Documents.PatchMarkdown(ctx, d.ID, "Changed", "", outline.IfRevision(patched.Revision))
		if err != nil || strings.Contains(removed.Markdown, "Changed") || !strings.Contains(removed.Markdown, "Original") {
			t.Fatal("empty patch did not delete just the first exact target")
		}
		patched = removed
		// v1.13.0 reports a missing patch match as 404 not_found.
		_, err = c.Documents.PatchMarkdown(ctx, d.ID, "absent fixture text", "", outline.IfRevision(patched.Revision))
		var apiErr *outline.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 || apiErr.Code != "not_found" {
			t.Fatalf("missing patch target: %v", err)
		}
		after, err := c.Documents.Get(ctx, d.ID)
		if err != nil || after.Markdown != patched.Markdown || after.Revision != patched.Revision {
			t.Fatal("failed patch mutated document")
		}
		found := false
		for item, err := range c.Documents.List(ctx, outline.ListDocumentsOptions{CollectionID: collectionID, PageSize: 1}) {
			if err != nil {
				t.Fatal(err)
			}
			if item.ID == d.ID {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("facade listing lost created document")
		}
		type result struct {
			doc *outline.Document
			err error
		}
		start, done := make(chan struct{}), make(chan result, 2)
		for _, text := range []string{"\n\nRace A", "\n\nRace B"} {
			go func() {
				<-start
				v, e := c.Documents.AppendMarkdown(ctx, d.ID, text, outline.IfRevision(after.Revision))
				done <- result{v, e}
			}()
		}
		close(start)
		var winner *outline.Document
		conflicts := 0
		for range 2 {
			v := <-done
			switch {
			case v.err == nil:
				winner = v.doc
			case errors.Is(v.err, outline.ErrConflict):
				conflicts++
			default:
				t.Fatal(v.err)
			}
		}
		actual, err := c.Documents.Get(ctx, d.ID)
		if err != nil || winner == nil || conflicts != 1 || actual.Revision != winner.Revision || actual.Markdown != winner.Markdown {
			t.Fatalf("concurrent write invariant: conflicts=%d err=%v", conflicts, err)
		}
	})
	r.check(t, "saved_revision_lifecycle", []string{"revisions.list", "revisions.info", "revisions.update", "revisions.export", "revisions.delete"}, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		const marker = "Revision snapshot body"
		d, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK saved revision", Markdown: marker, CollectionID: collectionID, Publish: true})
		if err != nil {
			t.Fatal(err)
		}
		var id string
		for id == "" {
			list, err := c.Raw().RevisionsList(ctx, raw.RevisionsListRequest{DocumentId: d.ID})
			if err != nil || list.Body.Data == nil {
				t.Fatalf("revision list: %v", err)
			}
			for _, rev := range *list.Body.Data {
				if rev.Id != nil {
					id = *rev.Id
					break
				}
			}
			if id == "" {
				select {
				case <-ctx.Done():
					t.Fatal("persisted revision was not created")
				case <-time.After(200 * time.Millisecond):
				}
			}
		}
		req := raw.RevisionsUpdateRequest{Id: id}
		req.Name.Set("SDK snapshot")
		renamed, err := c.Raw().RevisionsUpdate(ctx, req)
		if err != nil || renamed.Body.Data == nil {
			t.Fatalf("name revision: %v", err)
		}
		if name, e := renamed.Body.Data.Name.Get(); e != nil || name != "SDK snapshot" {
			t.Fatal("revision name lost")
		}
		req.Name.SetNull()
		cleared, err := c.Raw().RevisionsUpdate(ctx, req)
		if err != nil || cleared.Body.Data == nil || !cleared.Body.Data.Name.IsNull() {
			t.Fatalf("clear revision name: %v", err)
		}
		info, err := c.Raw().RevisionsInfo(ctx, raw.RevisionsInfoRequest{Id: &id})
		if err != nil || info.Body.Data == nil || info.Body.Data.Text == nil || !strings.Contains(*info.Body.Data.Text, marker) || !info.Body.Data.Name.IsNull() {
			t.Fatalf("read saved revision: %v", err)
		}
		exported, err := c.Raw().RevisionsExport(ctx, raw.RevisionsExportRequest{Id: id})
		if err != nil || exported.Body.Data == nil || !strings.Contains(*exported.Body.Data, marker) {
			t.Fatalf("JSON revision export: %v", err)
		}
		stream, err := c.Raw().RevisionsExportStream(ctx, raw.RevisionsExportRequest{Id: id}, "text/markdown")
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(io.LimitReader(stream.Body, 1<<20))
		stream.Body.Close()
		if readErr != nil || !strings.Contains(stream.Header.Get("Content-Type"), "text/markdown") || !strings.Contains(string(data), marker) {
			t.Fatalf("stream revision export: %v", readErr)
		}
		deleted, err := c.Raw().RevisionsDelete(ctx, raw.RevisionsDeleteRequest{Id: id})
		if err != nil || deleted.Body.Success == nil || !*deleted.Body.Success {
			t.Fatalf("delete saved revision: %v", err)
		}
		_, err = c.Raw().RevisionsInfo(ctx, raw.RevisionsInfoRequest{Id: &id})
		if !errors.Is(err, outline.ErrNotFound) {
			t.Fatalf("deleted revision lookup: %v", err)
		}
		current, err := c.Documents.Get(ctx, d.ID)
		if err != nil || !strings.Contains(current.Markdown, marker) {
			t.Fatal("revision deletion changed current document")
		}
	})
	r.check(t, "collection_zip_import", []string{"collections.import", "attachments.create", "collections.list", "documents.list"}, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		// Use the fixture collection UUID to distinguish concurrent background jobs.
		name := "SDK-import-" + collectionID
		const marker = "ZIP import preserves **Markdown** and Unicode: Привет"
		var archive bytes.Buffer
		zw := zip.NewWriter(&archive)
		entry, err := zw.Create(name + "/Note.md")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(entry, "# Note\n\n"+marker+"\n\n[Imported asset](assets/fixture.txt)\n"); err != nil {
			t.Fatal(err)
		}
		const assetBytes = "ZIP imported attachment bytes Привет\n"
		asset, err := zw.Create(name + "/assets/fixture.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(asset, assetBytes); err != nil {
			t.Fatal(err)
		}
		if err = zw.Close(); err != nil {
			t.Fatal(err)
		}
		obj, err := c.Attachments.Upload(ctx, outline.UploadOptions{Name: name + ".zip", ContentType: "application/zip", Size: int64(archive.Len())}, bytes.NewReader(archive.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		pendingImportID := registerPendingImportCleanup(t, c, r, name)
		format := raw.CollectionsImportRequestFormatOutlineMarkdown
		imported, err := c.Raw().CollectionsImport(ctx, raw.CollectionsImportRequest{AttachmentId: obj.ID, Format: &format})
		if err != nil || imported.Body.Success == nil || !*imported.Body.Success {
			t.Fatalf("import acknowledgement: %v", err)
		}
		for {
			for coll, err := range c.Collections.List(ctx) {
				if err != nil {
					t.Fatal(err)
				}
				if coll.Name != name {
					continue
				}
				r.fixtures.remember("collections.delete", coll.ID)
				*pendingImportID = coll.ID
				for doc, err := range c.Documents.List(ctx, outline.ListDocumentsOptions{CollectionID: coll.ID}) {
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(doc.Markdown, marker) {
						match := regexp.MustCompile(`/api/attachments.redirect\?id=([a-f0-9-]+)`).FindStringSubmatch(doc.Markdown)
						if len(match) != 2 {
							t.Fatal("imported Markdown asset link did not resolve to an attachment")
						}
						var data bytes.Buffer
						if err := c.Attachments.Download(ctx, match[1], &data); err != nil || data.String() != assetBytes {
							t.Fatal("ZIP imported attachment bytes differ")
						}
						tree, err := c.Collections.Tree(ctx, coll.ID)
						if err != nil {
							t.Fatal("imported collection tree unavailable")
						}
						for _, node := range tree {
							if node.ID == doc.ID {
								return
							}
						}
						t.Fatal("imported document missing from collection tree")
					}
				}
			}
			select {
			case <-ctx.Done():
				t.Fatal("imported Markdown not found before deadline")
			case <-time.After(300 * time.Millisecond):
			}
		}
	})
	r.check(t, "workspace_export_zip", []string{"collections.export_all", "fileOperations.info", "fileOperations.redirect", "fileOperations.delete"}, func(t *testing.T) {
		if !r.disposable {
			t.Skip("requires disposable workspace; excluded from persistent-dev v1 profile")
		}
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		marker := "Workspace export marker " + collectionID
		_, err := c.Documents.Create(ctx, outline.CreateDocument{Title: marker, Markdown: marker, CollectionID: collectionID, Publish: true})
		if err != nil {
			t.Fatal(err)
		}
		format, include := raw.CollectionsExportAllRequestFormatOutlineMarkdown, false
		start, err := c.Raw().CollectionsExportAll(ctx, raw.CollectionsExportAllRequest{Format: &format, IncludeAttachments: &include})
		if err != nil || start.Body.Data == nil || start.Body.Data.FileOperation == nil || start.Body.Data.FileOperation.Id == nil {
			t.Fatalf("workspace export: %v", err)
		}
		id := *start.Body.Data.FileOperation.Id
		data := downloadExport(t, ctx, c, id)
		z, err := zip.OpenReader(data)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		found := false
		for _, entry := range z.File {
			if !strings.HasSuffix(entry.Name, ".md") {
				continue
			}
			src, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(io.LimitReader(src, (1<<20)+1))
			src.Close()
			if err != nil || len(body) > 1<<20 {
				t.Fatal("ZIP entry exceeds explicit 1 MiB test limit or could not be read")
			}
			if bytes.Contains(body, []byte(marker)) {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("workspace ZIP omitted own document")
		}
		deleted, err := c.Raw().FileOperationsDelete(ctx, raw.FileOperationsDeleteRequest{Id: id})
		if err != nil || deleted.Body.Success == nil || !*deleted.Body.Success {
			t.Fatalf("remove workspace export: %v", err)
		}
	})
}

func checkOwnedTransfers(t *testing.T, ctx context.Context, c *outline.Client, r *report, collectionID string) {
	t.Helper()
	r.check(t, "move_owned_collection", []string{"collections.move", "collections.info"}, func(t *testing.T) {
		moved, err := c.Raw().CollectionsMove(ctx, raw.CollectionsMoveRequest{Id: collectionID, Index: "a1"})
		if err != nil || moved.Body.Data == nil || moved.Body.Data.Index == nil || *moved.Body.Data.Index == "" {
			t.Fatalf("move collection: %v", err)
		}
		read, err := c.Raw().CollectionsInfo(ctx, raw.CollectionsInfoRequest{Id: collectionID})
		if err != nil || read.Body.Data == nil {
			t.Fatalf("persisted collection index: %v", err)
		}
		if index, e := read.Body.Data.Index.Get(); e != nil || index != *moved.Body.Data.Index {
			t.Fatal("collection index was not persisted")
		}
	})
	r.check(t, "attachment_from_data_url", []string{"attachments.createFromUrl", "attachments.redirect", "attachments.delete"}, func(t *testing.T) {
		// The documented URL accepts data URLs; no external service is contacted.
		d, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK URL attachment", CollectionID: collectionID})
		if err != nil {
			t.Fatal(err)
		}
		const content = "URL attachment bytes"
		source := "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(content))
		preset := raw.AttachmentPresetDocumentAttachment
		obj, err := c.Raw().AttachmentsCreateFromUrl(ctx, raw.AttachmentsCreateFromUrlRequest{Url: source, DocumentId: &d.ID, Preset: &preset})
		if err != nil || obj.Body.Data == nil || obj.Body.Data.Id == nil {
			t.Fatalf("attachment from data URL: %v", err)
		}
		var downloaded bytes.Buffer
		if err := c.Attachments.Download(ctx, *obj.Body.Data.Id, &downloaded); err != nil || downloaded.String() != content {
			t.Fatalf("URL attachment bytes: %v", err)
		}
		deleted, err := c.Raw().AttachmentsDelete(ctx, raw.AttachmentsDeleteRequest{Id: *obj.Body.Data.Id})
		if err != nil || deleted.Body.Success == nil || !*deleted.Body.Success {
			t.Fatalf("delete URL attachment: %v", err)
		}
	})
}
