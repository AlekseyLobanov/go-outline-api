package outline_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

type closeTrackingReader struct {
	io.Reader
	closed bool
}

func (r *closeTrackingReader) Close() error { r.closed = true; return nil }

func TestSignedUploads(t *testing.T) {
	const content = "some bytes"
	for _, mode := range []string{"post", "put"} {
		t.Run(mode, func(t *testing.T) {
			var uploads atomic.Int32
			storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uploads.Add(1)
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("credential reached storage")
				}
				if r.ContentLength < 0 {
					t.Error("missing Content-Length")
				}
				switch mode {
				case "put":
					if r.Method != "PUT" || r.Header.Get("Cache-Control") != "max-age=31557600" || r.ContentLength != int64(len(content)) {
						t.Errorf("signed request: %s, %v, %d", r.Method, r.Header, r.ContentLength)
					}
					data, err := io.ReadAll(r.Body)
					if err != nil || string(data) != content {
						t.Errorf("body=%s err=%v", data, err)
					}
				case "post":
					if r.Method != "POST" {
						t.Error(r.Method)
					}
					if err := r.ParseMultipartForm(65536); err != nil {
						t.Error(err)
						return
					}
					if r.FormValue("key") != "images/afile" || r.FormValue("sig") != "signed" {
						t.Error("missing signed fields")
					}
					f, h, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					defer f.Close()
					data, err := io.ReadAll(f)
					if err != nil || h.Filename != "photo.txt" || string(data) != content {
						t.Errorf("file: %s %q %v", h.Filename, data, err)
					}
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer storage.Close()
			storageClient := storage.Client()
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			storageURL, err := url.Parse(storage.URL)
			if err != nil {
				t.Fatal(err)
			}
			jar.SetCookies(storageURL, []*http.Cookie{{Name: "session", Value: "must-stay-private"}})
			storageClient.Jar = jar
			c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
				req := readRequest(t, r)
				if r.URL.Path != "/api/attachments.create" || req["documentId"] != "doc" || req["size"] != float64(len(content)) || req["contentType"] != "text/plain" {
					t.Errorf("RPC: %s %+v", r.URL, req)
				}
				ticket := map[string]any{"mode": mode, "attachment": map[string]string{"id": "att", "url": "/api/attachments.redirect?id=att", "name": "photo.txt"}}
				if mode == "put" {
					ticket["url"] = storage.URL + "/object?signature=token"
					ticket["headers"] = map[string]string{"Content-Type": "text/plain", "Content-Length": strconv.Itoa(len(content)), "Cache-Control": "max-age=31557600"}
				} else {
					ticket["uploadUrl"] = storage.URL + "/form"
					ticket["form"] = map[string]string{"key": "images/afile", "sig": "signed"}
				}
				respond(t, w, map[string]any{"data": ticket})
			}, outline.WithStorageHTTPClient(storageClient))
			r := &closeTrackingReader{Reader: strings.NewReader(content)}
			attachment, err := c.Attachments.Upload(context.Background(), outline.UploadOptions{Name: "photo.txt", DocumentID: "doc", ContentType: "text/plain", Size: int64(len(content))}, r)
			if storageClient.Jar != jar || len(jar.Cookies(storageURL)) != 1 {
				t.Error("SDK mutated caller cookie jar")
			}
			if err != nil || attachment.ID != "att" || r.closed || uploads.Load() != 1 {
				t.Fatalf("result %+v err %v closed %v count %d", attachment, err, r.closed, uploads.Load())
			}
		})
	}
}

func TestLocalStorageAndDownloadRedirect(t *testing.T) {
	var apiCalls, storageCalls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/attachments.create", "/api/attachments.redirect":
			apiCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer token" {
				t.Error("missing API token")
			}
			if r.URL.Path == "/api/attachments.create" {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":{"mode":"post","uploadUrl":"/api/files.create","form":{"sig":"local-signature"},"attachment":{"id":"a"}}}`)
			} else {
				http.Redirect(w, r, "/api/files.get?sig=signed", http.StatusFound)
			}
		case "/api/files.create", "/api/files.get", "/data/file":
			storageCalls.Add(1)
			if auth := r.Header.Get("Authorization"); auth != "" {
				t.Errorf("storage received %q", auth)
			}
			switch r.URL.Path {
			case "/api/files.create":
				if err := r.ParseMultipartForm(1024); err != nil || r.FormValue("sig") != "local-signature" {
					t.Errorf("form: %v", err)
				}
			case "/api/files.get":
				if r.Method != "GET" || r.URL.Query().Get("sig") != "signed" {
					t.Errorf("signed GET: %s %s", r.Method, r.URL)
				}
				http.Redirect(w, r, "/data/file", http.StatusTemporaryRedirect)
			case "/data/file":
				fmt.Fprint(w, "hello")
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()
	c, err := outline.New(s.URL, outline.WithToken("token"), outline.WithHTTPClient(s.Client()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, err = c.Attachments.Upload(ctx, outline.UploadOptions{Name: "a", Size: 0}, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = c.Attachments.Download(ctx, "a", &buf)
	if err != nil || buf.String() != "hello" || apiCalls.Load() != 2 || storageCalls.Load() != 3 {
		t.Fatalf("body=%q err=%v calls=%d/%d", buf.String(), err, apiCalls.Load(), storageCalls.Load())
	}
}

func TestCrossOriginDownloadAndErrors(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("leaked API authorization")
		}
		if r.URL.Path == "/private" {
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, "data")
	}))
	defer s.Close()
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		b := readRequest(t, r)
		switch b["id"] {
		case "ok":
			w.Header().Set("Location", s.URL+"/obj")
			w.WriteHeader(302)
		case "storage-error":
			w.Header().Set("Location", s.URL+"/private")
			w.WriteHeader(302)
		case "bad-url":
			w.Header().Set("Location", "file:///etc/hosts")
			w.WriteHeader(302)
		case "no-location":
			w.WriteHeader(302)
		case "api-error":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":"not_found"}`)
		}
	})
	ctx := context.Background()
	var buf bytes.Buffer
	if err := c.Attachments.Download(ctx, "ok", &buf); err != nil || buf.String() != "data" {
		t.Fatal(buf.String(), err)
	}
	var storageErr *outline.StorageError
	if err := c.Attachments.Download(ctx, "storage-error", io.Discard); !errors.As(err, &storageErr) || storageErr.StatusCode != 403 {
		t.Fatal(err)
	}
	if err := c.Attachments.Download(ctx, "api-error", io.Discard); !errors.Is(err, outline.ErrNotFound) {
		t.Fatal(err)
	}
	for _, id := range []string{"bad-url", "no-location"} {
		if err := c.Attachments.Download(ctx, id, io.Discard); err == nil {
			t.Fatal("accepted", id)
		}
	}
	if err := c.Attachments.Download(ctx, "ok", nil); err == nil {
		t.Fatal("accepted nil destination")
	}
}

func TestRegisteredAttachmentOnTransferFailure(t *testing.T) {
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer storage.Close()
	for _, mode := range []string{"storage-failure", "wrong-size", "bad-mode", "bad-url", "bad-header"} {
		t.Run(mode, func(t *testing.T) {
			c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
				ticket := map[string]any{"attachment": map[string]string{"id": "created-id"}, "mode": "put", "url": storage.URL + "?signature=do-not-log"}
				switch mode {
				case "wrong-size":
					ticket["headers"] = map[string]string{"Content-Length": "7"}
				case "bad-mode":
					ticket["mode"] = "unknown"
				case "bad-url":
					ticket["url"] = "file:///example"
				case "bad-header":
					ticket["headers"] = map[string]string{"Authorization": "forbidden"}
				}
				respond(t, w, map[string]any{"data": ticket})
			})
			a, err := c.Attachments.Upload(context.Background(), outline.UploadOptions{Name: "x", Size: 1}, strings.NewReader("x"))
			if err == nil || a == nil || a.ID != "created-id" || strings.Contains(err.Error(), "do-not-log") {
				t.Fatalf("result %+v, error %v", a, err)
			}
		})
	}
}

type failedStorage struct{ body *closeTrackingReader }

func (s failedStorage) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: s.body}, &url.Error{Op: "Get", URL: "https://storage.test/file?secret=signed", Err: io.ErrUnexpectedEOF}
}

func TestStorageTransportFailureClosesBodyAndRedactsURL(t *testing.T) {
	body := &closeTrackingReader{Reader: strings.NewReader("partial")}
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://storage.test/file?secret=signed")
		w.WriteHeader(302)
	}, outline.WithStorageHTTPClient(failedStorage{body}))
	err := c.Attachments.Download(context.Background(), "a", io.Discard)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !body.closed || strings.Contains(err.Error(), "signed") {
		t.Fatalf("storage error: %v; closed=%v", err, body.closed)
	}
}

type attachmentDoer func(*http.Request) (*http.Response, error)

func (f attachmentDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }

type attachmentReadFailure struct{ err error }

func (r attachmentReadFailure) Read([]byte) (int, error) { return 0, r.err }

type attachmentWriteFailure struct{ err error }

func (w attachmentWriteFailure) Write([]byte) (int, error) { return 0, w.err }

func TestAttachmentTransferPreservesIOErrorsAndOwnership(t *testing.T) {
	sentinel := errors.New("test transfer failure")
	for _, mode := range []string{"post", "put"} {
		t.Run("upload-"+mode, func(t *testing.T) {
			transfers := 0
			c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"data":{"mode":%q,"url":"https://storage.test/o?signature=secret","uploadUrl":"https://storage.test/o?signature=secret","attachment":{"id":"registered"}}}`, mode)
			}, outline.WithStorageHTTPClient(attachmentDoer(func(r *http.Request) (*http.Response, error) {
				transfers++
				_, err := io.Copy(io.Discard, r.Body)
				return nil, &url.Error{Op: r.Method, URL: r.URL.String(), Err: err}
			})))
			source := &closeTrackingReader{Reader: attachmentReadFailure{sentinel}}
			a, err := c.Attachments.Upload(t.Context(), outline.UploadOptions{Name: "x", Size: 1}, source)
			if !errors.Is(err, sentinel) || a == nil || a.ID != "registered" || transfers != 1 || source.closed || strings.Contains(err.Error(), "secret") {
				t.Fatalf("upload: attachment=%+v error=%v calls=%d closed=%v", a, err, transfers, source.closed)
			}
		})
	}
	t.Run("download-writer", func(t *testing.T) {
		body := &closeTrackingReader{Reader: strings.NewReader("file")}
		c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://storage.test/o?signature=secret")
			w.WriteHeader(http.StatusFound)
		}, outline.WithStorageHTTPClient(attachmentDoer(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		})))
		if err := c.Attachments.Download(t.Context(), "a", attachmentWriteFailure{sentinel}); !errors.Is(err, sentinel) || !body.closed {
			t.Fatalf("download error=%v closed=%v", err, body.closed)
		}
	})
}

func TestAttachmentRejectsUnsafeStorageURLs(t *testing.T) {
	for _, target := range []string{"http://storage.test/o", "https://user:password@storage.test/o", "https://storage.test/o#fragment", "file:///tmp/o"} {
		t.Run(target, func(t *testing.T) {
			transfers := 0
			c, err := outline.New("https://outline.test", outline.WithHTTPClient(attachmentDoer(func(*http.Request) (*http.Response, error) {
				resp := &http.Response{StatusCode: http.StatusFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}
				resp.Header.Set("Location", target)
				return resp, nil
			})), outline.WithStorageHTTPClient(attachmentDoer(func(*http.Request) (*http.Response, error) {
				transfers++
				return nil, errors.New("unsafe storage request reached transport")
			})))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Attachments.Download(t.Context(), "a", io.Discard); err == nil || transfers != 0 || strings.Contains(err.Error(), "password") {
				t.Fatalf("unsafe URL error=%v transfers=%d", err, transfers)
			}
		})
	}
}

func TestAttachmentInvalidInputAndCancellationMakeNoRequests(t *testing.T) {
	calls := atomic.Int32{}
	c := rpcServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	for _, options := range []outline.UploadOptions{{Name: "x", Size: -1}, {Name: ""}, {Name: "bad\r\nname"}} {
		if _, err := c.Attachments.Upload(t.Context(), options, strings.NewReader("x")); err == nil {
			t.Fatalf("invalid upload accepted: %+v", options)
		}
	}
	if _, err := c.Attachments.Upload(t.Context(), outline.UploadOptions{Name: "x"}, nil); err == nil {
		t.Fatal("nil upload reader accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Attachments.Upload(ctx, outline.UploadOptions{Name: "x", Size: 1}, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("upload cancellation: %v", err)
	}
	if err := c.Attachments.Download(ctx, "a", io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("download cancellation: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid or canceled transfers made %d API requests", calls.Load())
	}
}
