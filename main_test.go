package main

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
)

// TestUploadsForceDownload proves the /uploads server neutralizes stored-XSS:
// an uploaded file that keeps its extension (here .html) is served with
// Content-Disposition: attachment so a browser downloads it instead of running
// it as script on the app's origin.
func TestUploadsForceDownload(t *testing.T) {
	dir := t.TempDir()
	uploads := filepath.Join(dir, "uploads", "12")
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uploads, "evil.html"),
		[]byte("<script>alert(1)</script>"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := forceDownload(http.StripPrefix("/uploads/",
		http.FileServer(noListFS{http.Dir(filepath.Join(dir, "uploads"))})))

	req := httptest.NewRequest(http.MethodGet, "/uploads/12/evil.html", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("Content-Disposition = %q, want %q", got, "attachment")
	}
}

// TestPublicSiteUploadsCannotEscape wires the two upload routes through chi the
// way main() does, because the flaw this guards against only exists at the
// router level: chi matches the literal "/uploads/site/" prefix and picks the
// public (unauthenticated) route before http.FileServer normalizes the path, so
// a shared file server rooted at uploads/ served private files to anyone. The
// earlier tests exercise forceDownload directly and cannot catch it.
func TestPublicSiteUploadsCannotEscape(t *testing.T) {
	dir := t.TempDir()
	uploads := filepath.Join(dir, "uploads")
	for _, sub := range []string{"site", "42"} {
		if err := os.MkdirAll(filepath.Join(uploads, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(uploads, "site", "logo.png"), []byte("PUBLIC"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uploads, "42", "secret.pdf"), []byte("PRIVATE"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	mountUploads(r, uploads, "site")
	r.Group(func(r chi.Router) {
		// Stand-in for auth.RequireAuth.
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			})
		})
		mountUploads(r, uploads, "episodes", "shows", "guests")
	})

	// The public logo must still be reachable without auth.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/uploads/site/logo.png", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "PUBLIC" {
		t.Fatalf("public logo: status = %d body = %q, want 200 %q", rec.Code, rec.Body.String(), "PUBLIC")
	}

	// Every traversal shape must fail to reach the private tree. The %2e / %2f
	// forms matter because browsers do not normalize them before sending.
	traversals := []string{
		"/uploads/site/../42/secret.pdf",
		"/uploads/site/%2e%2e/42/secret.pdf",
		"/uploads/site/..%2f42%2fsecret.pdf",
		"/uploads/site/%2e%2e%2f42%2fsecret.pdf",
		"/uploads/site/....//42/secret.pdf",
	}
	for _, path := range traversals {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		r.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			t.Errorf("%s: status = 200 body = %q, want non-200 (private file leaked)", path, rec.Body.String())
		}
		if rec.Body.String() == "PRIVATE" {
			t.Errorf("%s: leaked private file contents", path)
		}
	}
}

// TestUploadsServeArtworkOnly checks that episode assets and sponsor order
// documents can't be fetched by path once past RequireAuth, traversal included.
func TestUploadsServeArtworkOnly(t *testing.T) {
	uploads := t.TempDir()
	for _, f := range []string{"episodes/1/artwork.png", "sponsorships/1/order.pdf", "1/take.wav"} {
		p := filepath.Join(uploads, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("DATA"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	mountUploads(r, uploads, "episodes", "shows", "guests")

	for path, want := range map[string]int{
		"/uploads/episodes/1/artwork.png":                         http.StatusOK,
		"/uploads/sponsorships/1/order.pdf":                       http.StatusNotFound,
		"/uploads/1/take.wav":                                     http.StatusNotFound,
		"/uploads/episodes/%2e%2e/sponsorships/1/order.pdf":       http.StatusNotFound,
		"/uploads/episodes/%2e%2e%2fsponsorships%2f1%2forder.pdf": http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s: status = %d, want %d", path, rec.Code, want)
		}
	}
}

// TestUploadsNoDirectoryListing confirms the tree can't be enumerated.
func TestUploadsNoDirectoryListing(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "uploads", "12"), 0o755); err != nil {
		t.Fatal(err)
	}

	srv := forceDownload(http.StripPrefix("/uploads/",
		http.FileServer(noListFS{http.Dir(filepath.Join(dir, "uploads"))})))

	req := httptest.NewRequest(http.MethodGet, "/uploads/12/", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("directory listing status = %d, want 404", rec.Code)
	}
}

// TestMultipartTempFilesRemoved sends uploads big enough to spool to disk through
// a real server and the same middleware order as main(). A real server matters:
// the leak came from net/http cleaning up only its own copy of the request.
func TestMultipartTempFilesRemoved(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	sm := scs.New()
	var spooled int
	r := chi.NewRouter()
	r.Use(sm.LoadAndSave)
	r.Use(func(next http.Handler) http.Handler { // stand-in for a logged-in session
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-User") != "" {
				sm.Put(r.Context(), "user_id", int64(1))
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Use(maxBodyBytes(sm, 64<<20))
	r.Use(multipartForm)
	r.Post("/", func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), http.ServerContextKey, nil))
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		files, _ := os.ReadDir(tmp)
		spooled = len(files)
		n, _ := io.Copy(io.Discard, f)
		if n != 40<<20 {
			http.Error(w, "short file", http.StatusBadRequest)
		}
	})
	srv := httptest.NewServer(r)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "big.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(make([]byte, 40<<20)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	post := func(user string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Test-User", user)
		// Ask before sending, so a rejection arrives as a response rather than a
		// connection reset halfway through the body.
		req.Header.Set("Expect", "100-continue")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}

	okStatus := post("1")
	anonStatus := post("")
	srv.Close() // waits for the handlers, and so their cleanup, to finish

	if okStatus != http.StatusOK {
		t.Errorf("logged-in upload: status = %d, want 200", okStatus)
	}
	if spooled == 0 {
		t.Error("upload never spooled to disk, so the test proves nothing")
	}
	if anonStatus != http.StatusRequestEntityTooLarge {
		t.Errorf("anonymous upload: status = %d, want 413", anonStatus)
	}
	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("%d temp files left behind, want 0", len(left))
	}
}
