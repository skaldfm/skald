package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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

	private := forceDownload(http.StripPrefix("/uploads/",
		http.FileServer(noListFS{http.Dir(uploads)})))
	public := forceDownload(http.StripPrefix("/uploads/site/",
		http.FileServer(noListFS{http.Dir(filepath.Join(uploads, "site"))})))

	r := chi.NewRouter()
	r.Handle("/uploads/site/*", public)
	r.Group(func(r chi.Router) {
		// Stand-in for auth.RequireAuth.
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			})
		})
		r.Handle("/uploads/*", private)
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
