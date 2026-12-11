package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := run(ctx, os.Getenv, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "attachments: failed; check configuration, input files, permissions and cleanup messages")
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string, args []string, out, logs io.Writer) (err error) {
	if len(args) != 3 {
		return errors.New("usage: attachments FILE IMAGE EXISTING_DOWNLOAD_DIR")
	}
	for _, key := range []string{"OUTLINE_URL", "OUTLINE_TOKEN", "OUTLINE_COLLECTION_ID"} {
		if getenv(key) == "" {
			return fmt.Errorf("%s is required", key)
		}
	}
	client, err := outline.New(getenv("OUTLINE_URL"), outline.WithToken(getenv("OUTLINE_TOKEN")))
	if err != nil {
		return fmt.Errorf("configure Outline client: %w", err)
	}
	doc, err := client.Documents.Create(ctx, outline.CreateDocument{Title: "Go SDK attachments", CollectionID: getenv("OUTLINE_COLLECTION_ID"), Publish: true})
	if err != nil {
		return fmt.Errorf("create example document: %w", err)
	}
	fmt.Fprintf(logs, "Created temporary document %s\n", doc.ID)
	var attachments []*outline.Attachment
	defer func() {
		// Cleanup owns only IDs returned by this invocation. Its fresh deadline
		// also permits cleanup when the main request context has been canceled.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		for _, attachment := range attachments {
			if _, cleanupErr := client.Raw().AttachmentsDelete(cleanupCtx, raw.AttachmentsDeleteRequest{Id: attachment.ID}); cleanupErr != nil {
				fmt.Fprintf(logs, "Cleanup failed for attachment %s; remove it manually\n", attachment.ID)
				err = errors.Join(err, fmt.Errorf("delete example attachment: %w", cleanupErr))
			}
		}
		if _, cleanupErr := client.Raw().DocumentsDelete(cleanupCtx, raw.DocumentsDeleteRequest{Id: doc.ID}); cleanupErr != nil {
			fmt.Fprintf(logs, "Cleanup failed for document %s; remove it manually\n", doc.ID)
			err = errors.Join(err, fmt.Errorf("delete example document: %w", cleanupErr))
		}
	}()
	for index, path := range args[:2] {
		attachment, uploadErr := uploadFile(ctx, client, doc.ID, path, index == 1)
		// Upload can return a registered attachment together with a storage error.
		if attachment != nil {
			attachments = append(attachments, attachment)
		}
		if uploadErr != nil {
			return fmt.Errorf("upload example input %d: %w", index+1, uploadErr)
		}
	}
	markdown := fmt.Sprintf("[File](%s)\n\n![Image](%s)", attachments[0].URL, attachments[1].URL)
	if _, err = client.Documents.ReplaceMarkdown(ctx, doc.ID, markdown, outline.IfRevision(doc.Revision)); err != nil {
		return fmt.Errorf("link example attachments: %w", err)
	}
	for index, attachment := range attachments {
		role := "file"
		if index == 1 {
			role = "image"
		}
		destination := filepath.Join(args[2], "downloaded-"+role+"-"+filepath.Base(args[index]))
		// Existing local files are never overwritten by the example.
		file, openErr := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if openErr != nil {
			return fmt.Errorf("create download destination: %w", openErr)
		}
		downloadErr := client.Attachments.Download(ctx, attachment.ID, file)
		closeErr := file.Close() // Download closes HTTP response bodies, not our file.
		if err = errors.Join(downloadErr, closeErr); err != nil {
			return fmt.Errorf("download example attachment: %w", err)
		}
		fmt.Fprintf(out, "Downloaded %s\n", destination)
	}
	return nil
}

func uploadFile(ctx context.Context, client *outline.Client, documentID, path string, image bool) (*outline.Attachment, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open input: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat input: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("input must be a regular file")
	}
	// Sniff a bounded prefix, then stream it and the remainder without buffering
	// the whole file. Upload receives the exact source byte count.
	prefix := make([]byte, 512)
	n, err := io.ReadFull(file, prefix)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("inspect input: %w", err)
	}
	contentType := http.DetectContentType(prefix[:n])
	if image && !strings.HasPrefix(contentType, "image/") {
		return nil, errors.New("IMAGE must contain a recognized image")
	}
	return client.Attachments.Upload(ctx, outline.UploadOptions{Name: filepath.Base(path), ContentType: contentType, Size: info.Size(), DocumentID: documentID}, io.MultiReader(bytes.NewReader(prefix[:n]), file))
}
