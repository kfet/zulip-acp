package zulipproto

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

const upPath = "/user_uploads/2/ab/big.bin"

func TestDownloadUploadTo(t *testing.T) {
	// Bigger than the old 20 MB cap, which made fetch_attachment refuse it.
	const size = 21 << 20
	srv := rawServer(t, func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "bot@example.com" || p != "key" || r.URL.Path != upPath {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.CopyN(w, zeros{}, size)
	})
	var n int64
	if err := rawClient(t, srv).DownloadUploadTo(context.Background(), upPath, counter{&n}); err != nil || n != size {
		t.Fatalf("%d bytes, %v", n, err)
	}
	if err := rawClient(t, srv).DownloadUploadTo(context.Background(), upPath, failWriter{}); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("write error: %v", err)
	}
	if err := rawClient(t, srv).DownloadUploadTo(context.Background(), "/etc/passwd", io.Discard); err == nil {
		t.Fatal("not an upload path")
	}
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

type counter struct{ n *int64 }

func (c counter) Write(b []byte) (int, error) { *c.n += int64(len(b)); return len(b), nil }

// The direct URL gives no file: follow the temporary URL, without the
// bot's credentials.
func TestDownloadUploadToFallback(t *testing.T) {
	api := "ok"
	srv := rawServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _, auth := r.BasicAuth()
		switch {
		case strings.HasPrefix(r.URL.Path, "/user_uploads/temporary/"):
			if auth {
				t.Error("credentials sent to the temporary URL")
			}
			fmt.Fprint(w, "BYTES")
		case strings.HasPrefix(r.URL.Path, "/api/v1/"):
			switch api {
			case "ok":
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"result":"success","url":"/user_uploads/temporary/tok/big.bin"}`)
			case "other":
				fmt.Fprint(w, "what")
			default:
				w.WriteHeader(http.StatusBadGateway)
			}
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html>log in</html>")
		}
	})
	c := rawClient(t, srv)
	var b bytes.Buffer
	if err := c.DownloadUploadTo(context.Background(), upPath, &b); err != nil || b.String() != "BYTES" {
		t.Fatalf("%q %v", b.String(), err)
	}
	for _, api = range []string{"other", "down"} {
		b.Reset()
		if err := c.DownloadUploadTo(context.Background(), upPath, &b); err == nil || b.Len() != 0 {
			t.Fatalf("%s: a page was written: %q %v", api, b.String(), err)
		}
	}
}

func TestDownloadUploadToTruncated(t *testing.T) {
	srv := rawServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "64")
		_, _ = w.Write([]byte("short"))
	})
	if err := rawClient(t, srv).DownloadUploadTo(context.Background(), upPath, io.Discard); err == nil {
		t.Fatal("a truncated file was accepted")
	}
}

// The server hangs up before the first page is complete.
func TestDownloadUploadToHangUpAfterHead(t *testing.T) {
	srv := rawServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(maxPageBytes*4))
		_, _ = w.Write(make([]byte, maxPageBytes*2))
	})
	if err := rawClient(t, srv).DownloadUploadTo(context.Background(), upPath, io.Discard); err == nil {
		t.Fatal("a truncated file was accepted")
	}
	gone := rawClient(t, srv)
	srv.Close()
	if err := gone.DownloadUploadTo(context.Background(), upPath, io.Discard); err == nil {
		t.Fatal("no server, no error")
	}
}
