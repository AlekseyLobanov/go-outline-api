package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Catch a missing image link, lost download bytes, accidentally authenticated
// storage request, overwrite of local files, or leaked temporary resources.
func TestRunTransfersFilesAndCleansUp(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		failUpload, sameBasename, existing bool
	}{
		{name: "normal"},
		{name: "upload failure", failUpload: true},
		{name: "same basename", sameBasename: true},
		{name: "existing destination", existing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			filePath, imagePath := filepath.Join(dir, "note.txt"), filepath.Join(dir, "photo.png")
			if tc.sameBasename {
				imageDir := filepath.Join(dir, "images")
				if err := os.Mkdir(imageDir, 0o700); err != nil {
					t.Fatal(err)
				}
				imagePath = filepath.Join(imageDir, filepath.Base(filePath))
			}
			fileContent := []byte("example bytes ✓")
			imageContent := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 16)...)
			if err := os.WriteFile(filePath, fileContent, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(imagePath, imageContent, 0o600); err != nil {
				t.Fatal(err)
			}
			outputDir := filepath.Join(dir, "downloads")
			if err := os.Mkdir(outputDir, 0o700); err != nil {
				t.Fatal(err)
			}
			existingPath := filepath.Join(outputDir, "downloaded-file-"+filepath.Base(filePath))
			if tc.existing {
				if err := os.WriteFile(existingPath, []byte("keep existing"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			uploaded := map[string][]byte{}
			deleted := map[string]bool{}
			creates := 0
			updated := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var in map[string]any
				if strings.HasPrefix(r.URL.Path, "/api/") {
					if r.Header.Get("Authorization") != "Bearer test-token" {
						t.Error("missing API credentials")
					}
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
						t.Error(err)
					}
				} else if r.Header.Get("Authorization") != "" {
					t.Error("API credential reached storage")
				}
				switch r.URL.Path {
				case "/api/documents.create":
					if in["collectionId"] != "test-collection" {
						t.Error(in)
					}
					fmt.Fprint(w, `{"data":{"id":"example-doc","text":"","revision":1}}`)
				case "/api/attachments.create":
					creates++
					if in["documentId"] != "example-doc" {
						t.Error(in)
					}
					fmt.Fprintf(w, `{"data":{"mode":"put","url":"/objects/%d","attachment":{"id":"%d","url":"/api/attachments.redirect?id=%d"}}}`, creates, creates, creates)
				case "/api/documents.update":
					updated = true
					body, _ := in["text"].(string)
					if !strings.Contains(body, "[File](/api/attachments.redirect?id=1)") || !strings.Contains(body, "![Image](/api/attachments.redirect?id=2)") || in["lastRevision"] != float64(1) {
						t.Error(in)
					}
					fmt.Fprint(w, `{"data":{"id":"example-doc","text":"links","revision":2}}`)
				case "/api/attachments.redirect":
					http.Redirect(w, r, "/objects/"+in["id"].(string), 302)
				case "/api/attachments.delete":
					deleted[in["id"].(string)] = true
					fmt.Fprint(w, `{"success":true}`)
				case "/api/documents.delete":
					deleted[in["id"].(string)] = true
					fmt.Fprint(w, `{"success":true}`)
				default:
					id := strings.TrimPrefix(r.URL.Path, "/objects/")
					if r.Method == http.MethodPut {
						if tc.failUpload {
							w.WriteHeader(500)
							return
						}
						var err error
						uploaded[id], err = io.ReadAll(r.Body)
						if err != nil {
							t.Error(err)
						}
						w.WriteHeader(204)
					} else {
						w.Write(uploaded[id])
					}
				}
			}))
			defer server.Close()
			env := map[string]string{"OUTLINE_URL": server.URL, "OUTLINE_TOKEN": "test-token", "OUTLINE_COLLECTION_ID": "test-collection"}
			var out, logs bytes.Buffer
			err := run(context.Background(), func(k string) string { return env[k] }, []string{filePath, imagePath, outputDir}, &out, &logs)
			if (err != nil) != (tc.failUpload || tc.existing) {
				t.Fatalf("error %v", err)
			}
			if !deleted["example-doc"] || !deleted["1"] {
				t.Errorf("cleanup %+v", deleted)
			}
			if tc.failUpload {
				if creates != 1 || updated {
					t.Error("continued after failed upload")
				}
				return
			}
			if !updated || !deleted["2"] {
				t.Errorf("updated=%v cleanup=%v", updated, deleted)
			}
			if tc.existing {
				got, err := os.ReadFile(existingPath)
				if err != nil || string(got) != "keep existing" {
					t.Fatalf("existing file changed: %q, %v", got, err)
				}
				return
			}
			for name, want := range map[string][]byte{"file-" + filepath.Base(filePath): fileContent, "image-" + filepath.Base(imagePath): imageContent} {
				got, err := os.ReadFile(filepath.Join(outputDir, "downloaded-"+name))
				if err != nil || !bytes.Equal(got, want) {
					t.Errorf("download %s: %q, %v", name, got, err)
				}
			}
		})
	}
}

func TestRunRequiresExplicitConfigurationAndPaths(t *testing.T) {
	if err := run(context.Background(), func(string) string { return "" }, []string{"file", "image", "dir"}, io.Discard, io.Discard); err == nil {
		t.Fatal("missing configuration accepted")
	}
	if err := run(context.Background(), func(string) string { return "configured" }, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("missing paths accepted")
	}
}

func TestUploadRejectsMissingNonRegularAndNonImageInputs(t *testing.T) {
	dir := t.TempDir()
	textPath := filepath.Join(dir, "not-an-image.txt")
	if err := os.WriteFile(textPath, []byte("plain text"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "missing"), dir, textPath} {
		attachment, err := uploadFile(context.Background(), nil, "doc", path, true)
		if err == nil || attachment != nil {
			t.Errorf("input %s: attachment=%v err=%v", path, attachment, err)
		}
	}
}
