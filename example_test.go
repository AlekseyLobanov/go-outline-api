package outline_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// This example is compiled, not run: credentials and a document are supplied by
// the caller. Runnable programs are in the SDK's examples directory.
func ExampleDocumentsService_AppendMarkdown() {
	ctx := context.Background()
	client, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(os.Getenv("OUTLINE_TOKEN")))
	if err != nil {
		return
	}
	doc, err := client.Documents.Get(ctx, os.Getenv("OUTLINE_DOCUMENT_ID"))
	if err != nil {
		return
	}
	_, err = client.Documents.AppendMarkdown(ctx, doc.ID, "\n\nNew paragraph", outline.IfRevision(doc.Revision))
	if errors.Is(err, outline.ErrConflict) {
		// Read new state and ask the application to reconcile; do not silently
		// repeat this write using a fresh revision.
		fmt.Fprintln(os.Stderr, "document changed; reconcile the intended edit")
		return
	}
	if err != nil {
		// The write may have committed even if its response was lost.
		fmt.Fprintln(os.Stderr, "write outcome requires checking the current document")
	}
}

func ExampleDocumentsService_List() {
	ctx := context.Background()
	client, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(os.Getenv("OUTLINE_TOKEN")))
	if err != nil {
		return
	}
	for doc, err := range client.Documents.List(ctx, outline.ListDocumentsOptions{CollectionID: os.Getenv("OUTLINE_COLLECTION_ID"), PageSize: 25}) {
		if err != nil {
			return
		}
		fmt.Println(doc.ID, doc.Revision)
		break // Further pages are not requested.
	}
}

func ExampleClient_Raw() {
	ctx := context.Background()
	client, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(os.Getenv("OUTLINE_TOKEN")))
	if err != nil {
		return
	}
	stream, err := client.Raw().DocumentsExportStream(ctx, raw.DocumentsExportRequest{Id: os.Getenv("OUTLINE_DOCUMENT_ID")}, "text/markdown")
	if err != nil {
		return
	}
	defer stream.Body.Close() // The caller owns a returned stream on every path.
	// Inspect Content-Type: a document with attachments can produce a ZIP.
	mediaType, _, err := mime.ParseMediaType(stream.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/markdown" {
		return
	}
	if _, err := io.Copy(io.Discard, stream.Body); err != nil {
		fmt.Fprintln(os.Stderr, "export transfer failed")
	}
}
