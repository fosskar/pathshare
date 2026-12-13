package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fosskar/pathshare/internal/paths"
	"github.com/fosskar/pathshare/internal/store"
)

func setupTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	base := t.TempDir()
	mediaDir := filepath.Join(base, "media")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	roots, err := paths.NormalizeRoots([]string{mediaDir})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(base, "links.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := &Server{
		Store:     st,
		Roots:     roots,
		PublicURL: "https://share.example.com",
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return srv, mediaDir, outsideDir
}

func createLink(t *testing.T, admin http.Handler, req CreateLinkRequest) LinkResponse {
	t.Helper()
	b, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/links", bytes.NewReader(b))
	admin.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("create link status=%d body=%s", w.Code, w.Body.String())
	}
	var resp LinkResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPreviewAndFileDownloadRangeAndMaxDownloads(t *testing.T) {
	srv, mediaDir, _ := setupTestServer(t)
	filePath := filepath.Join(mediaDir, "clip.bin")
	content := []byte("0123456789abcdef")
	if err := os.WriteFile(filePath, content, 0o644); err != nil {
		t.Fatal(err)
	}

	admin := srv.AdminHandler()
	pub := srv.PublicHandler()

	link := createLink(t, admin, CreateLinkRequest{
		Path:         filePath,
		TTL:          "1h",
		MaxDownloads: 1,
	})

	// Preview page shows filename and does NOT consume a download.
	w := httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "clip.bin") {
		t.Fatalf("preview status=%d body=%q", w.Code, w.Body.String())
	}

	// HEAD must not consume a download.
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/s/"+link.Token+"/download", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("HEAD status=%d", w.Code)
	}

	// Non-zero Range (resume) must not consume a download.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil)
	req.Header.Set("Range", "bytes=4-7")
	pub.ServeHTTP(w, req)
	if w.Code != http.StatusPartialContent || w.Body.String() != "4567" {
		t.Fatalf("Range status=%d body=%q", w.Code, w.Body.String())
	}

	// Full GET consumes the single allowed download.
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil))
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), content) {
		t.Fatalf("GET status=%d body=%q", w.Code, w.Body.String())
	}

	// Second full GET must return 404 (exhausted).
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after exhaustion, got %d", w.Code)
	}
}

func TestPasswordProtectedPreviewCookieBasicAuthAndRevoke(t *testing.T) {
	srv, mediaDir, _ := setupTestServer(t)
	filePath := filepath.Join(mediaDir, "book.epub")
	if err := os.WriteFile(filePath, []byte("epubdata"), 0o644); err != nil {
		t.Fatal(err)
	}

	admin := srv.AdminHandler()
	pub := srv.PublicHandler()

	link := createLink(t, admin, CreateLinkRequest{
		Path:     filePath,
		TTL:      "1h",
		Password: "secret-pass",
	})

	// Locked preview does not leak filename.
	w := httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token, nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "book.epub") {
		t.Fatalf("locked preview leaked filename or bad status=%d", w.Code)
	}

	// Unlock via POST sets cookie and redirects.
	form := url.Values{"password": {"secret-pass"}}
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/s/"+link.Token, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pub.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("unlock status=%d", w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected auth cookie")
	}

	// Download with cookie succeeds.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil)
	req.AddCookie(cookies[0])
	pub.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "epubdata" {
		t.Fatalf("cookie download status=%d body=%q", w.Code, w.Body.String())
	}

	// Download without auth -> 401.
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// Basic auth also works for curl.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil)
	req.SetBasicAuth("", "secret-pass")
	pub.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "epubdata" {
		t.Fatalf("basic auth status=%d body=%q", w.Code, w.Body.String())
	}

	// Revoke by 8-char prefix -> subsequent GET returns 404.
	w = httptest.NewRecorder()
	admin.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/links/"+link.Token[:8], nil))
	if w.Code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil)
	req.SetBasicAuth("", "secret-pass")
	pub.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoke, got %d", w.Code)
	}
}

func TestDirectoryPreviewZipAndPerFileDownload(t *testing.T) {
	srv, mediaDir, outsideDir := setupTestServer(t)
	albumDir := filepath.Join(mediaDir, "album")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "01.mp3"), []byte("track1"), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(albumDir, "leak.txt")); err != nil {
		t.Fatal(err)
	}

	admin := srv.AdminHandler()
	pub := srv.PublicHandler()

	link := createLink(t, admin, CreateLinkRequest{
		Path: albumDir,
		TTL:  "1h",
	})

	// Preview lists 01.mp3 and omits the escaping symlink.
	w := httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "01.mp3") || strings.Contains(w.Body.String(), "leak.txt") {
		t.Fatalf("dir preview unexpected: status=%d body=%q", w.Code, w.Body.String())
	}

	// Individual file download works and blocks symlink escape.
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/file/01.mp3", nil))
	if w.Code != http.StatusOK || w.Body.String() != "track1" {
		t.Fatalf("per-file download status=%d body=%q", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/file/leak.txt", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for escaping symlink, got %d", w.Code)
	}

	// Zip download contains only 01.mp3.
	w = httptest.NewRecorder()
	pub.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/s/"+link.Token+"/download", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("dir zip status=%d", w.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("invalid zip: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "album/01.mp3" {
		t.Fatalf("unexpected zip entries: %+v", zr.File)
	}
}
