package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, os.Getenv, os.Stdout, os.Stderr); err != nil {
		// Avoid printing arbitrary server messages, URLs, or document bodies.
		fmt.Fprintln(os.Stderr, "hello: failed; check URL, token, collection permissions and server health")
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string, out, logs io.Writer) error {
	for _, key := range []string{"OUTLINE_URL", "OUTLINE_TOKEN", "OUTLINE_COLLECTION_ID"} {
		if getenv(key) == "" {
			return fmt.Errorf("%s is required", key)
		}
	}
	client, err := outline.New(getenv("OUTLINE_URL"), outline.WithToken(getenv("OUTLINE_TOKEN")))
	if err != nil {
		return fmt.Errorf("configure Outline client: %w", err)
	}
	doc, err := client.Documents.Create(ctx, outline.CreateDocument{
		Title: "Go SDK hello", Markdown: "Hello from Go!",
		CollectionID: getenv("OUTLINE_COLLECTION_ID"), Publish: true,
	})
	if err != nil {
		return fmt.Errorf("create example document: %w", err)
	}
	fmt.Fprintf(logs, "Created document %s; remove it from Outline when finished.\n", doc.ID)
	saved, err := client.Documents.Get(ctx, doc.ID)
	if err != nil {
		return fmt.Errorf("read created document: %w", err)
	}
	_, err = fmt.Fprintln(out, saved.Markdown)
	return err
}
