package server

import (
	"archive/zip"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fosskar/pathshare/internal/paths"
	"github.com/fosskar/pathshare/internal/store"
	"golang.org/x/crypto/bcrypt"
)

const authCookieName = "pathshare_auth"

type Server struct {
	Store     *store.Store
	Roots     []string
	PublicURL string
	Logger    *slog.Logger

	cookieOnce sync.Once
	cookieKey  []byte
}

func (s *Server) ensureCookieKey() []byte {
	s.cookieOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic("crypto/rand failed: " + err.Error())
		}
		s.cookieKey = key
	})
	return s.cookieKey
}

func (s *Server) cookieValue(token, passwordHash string) string {
	mac := hmac.New(sha256.New, s.ensureCookieKey())
	mac.Write([]byte(token))
	mac.Write([]byte(":"))
	mac.Write([]byte(passwordHash))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) isAuthorized(r *http.Request, link *store.Link) bool {
	if link.PasswordHash == "" {
		return true
	}
	if c, err := r.Cookie(authCookieName); err == nil {
		want := s.cookieValue(link.Token, link.PasswordHash)
		if hmac.Equal([]byte(c.Value), []byte(want)) {
			return true
		}
	}
	if _, pass, ok := r.BasicAuth(); ok {
		if bcrypt.CompareHashAndPassword([]byte(link.PasswordHash), []byte(pass)) == nil {
			return true
		}
	}
	return false
}

func (s *Server) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /s/{token}", s.handlePreview)
	mux.HandleFunc("POST /s/{token}", s.handleUnlock)
	mux.HandleFunc("GET /s/{token}/download", s.handleDownload)
	mux.HandleFunc("HEAD /s/{token}/download", s.handleDownload)
	mux.HandleFunc("GET /s/{token}/file/{relpath...}", s.handleDirFileDownload)
	mux.HandleFunc("HEAD /s/{token}/file/{relpath...}", s.handleDirFileDownload)
	mux.HandleFunc("/", http.NotFound)
	return mux
}

func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/links", s.handleCreateLink)
	mux.HandleFunc("GET /api/links", s.handleListLinks)
	mux.HandleFunc("DELETE /api/links/{token}", s.handleRevokeLink)
	mux.HandleFunc("POST /api/prune", s.handlePrune)
	return mux
}

func (s *Server) LinkURL(token string) string {
	return strings.TrimRight(s.PublicURL, "/") + "/s/" + token
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func (s *Server) renderPage(w http.ResponseWriter, status int, data pageData) {
	setSecurityHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	w.WriteHeader(status)
	if err := previewTmpl.Execute(w, data); err != nil {
		s.Logger.Error("render preview template", "err", err)
	}
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	now := time.Now().UTC()
	link, err := s.Store.GetLink(token)
	if err != nil || !link.IsActive(now) {
		http.NotFound(w, r)
		return
	}

	if !s.isAuthorized(r, link) {
		s.renderPage(w, http.StatusOK, pageData{
			Token:  link.Token,
			Locked: true,
		})
		return
	}

	resolved, info, err := paths.ResolveAllowed(link.Path, s.Roots)
	if err != nil {
		s.Logger.Warn("shared path no longer accessible", "token", token, "err", err)
		http.NotFound(w, r)
		return
	}

	data := pageData{
		Token:       link.Token,
		Name:        info.Name(),
		IsDir:       info.IsDir(),
		ExpiresIn:   FormatExpiry(link.ExpiresAt, now),
		ExpiresAt:   formatExpiresAt(link.ExpiresAt),
		DownloadURL: "/s/" + link.Token + "/download",
	}
	if link.MaxDownloads > 0 {
		remaining := max(link.MaxDownloads-link.Downloads, 0)
		data.Downloads = fmt.Sprintf("%d remaining (of %d)", remaining, link.MaxDownloads)
	}
	if info.IsDir() {
		files, total := s.listDirEntries(resolved, link.Token)
		data.Files = files
		data.FileCount = len(files)
		data.Size = formatBytes(total)
	} else {
		data.Size = formatBytes(info.Size())
	}

	s.renderPage(w, http.StatusOK, data)
}

func (s *Server) handleUnlock(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	now := time.Now().UTC()
	link, err := s.Store.GetLink(token)
	if err != nil || !link.IsActive(now) {
		http.NotFound(w, r)
		return
	}
	if link.PasswordHash == "" {
		http.Redirect(w, r, "/s/"+link.Token, http.StatusSeeOther)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	pass := r.FormValue("password")
	if bcrypt.CompareHashAndPassword([]byte(link.PasswordHash), []byte(pass)) != nil {
		s.renderPage(w, http.StatusUnauthorized, pageData{
			Token:         link.Token,
			Locked:        true,
			WrongPassword: true,
		})
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    s.cookieValue(link.Token, link.PasswordHash),
		Path:     "/s/" + link.Token,
		HttpOnly: true,
		Secure:   strings.HasPrefix(s.PublicURL, "https://"),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   3600,
	})
	http.Redirect(w, r, "/s/"+link.Token, http.StatusSeeOther)
}

func (s *Server) authorizeLink(w http.ResponseWriter, r *http.Request, token string, now time.Time) (*store.Link, bool) {
	if token == "" {
		http.NotFound(w, r)
		return nil, false
	}
	link, err := s.Store.GetLink(token)
	if err != nil || !link.IsActive(now) {
		http.NotFound(w, r)
		return nil, false
	}
	if !s.isAuthorized(r, link) {
		w.Header().Set("WWW-Authenticate", `Basic realm="pathshare"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	return link, true
}

// count only GET requests starting at byte 0 so HTTP Range resumes do not burn max_downloads
func (s *Server) consumeIfInitialGET(w http.ResponseWriter, r *http.Request, token string, now time.Time) bool {
	if r.Method == http.MethodGet && isInitialRange(r.Header.Get("Range")) {
		if err := s.Store.ConsumeDownload(token, now); err != nil {
			http.NotFound(w, r)
			return false
		}
	}
	return true
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	token := r.PathValue("token")
	link, ok := s.authorizeLink(w, r, token, now)
	if !ok {
		return
	}

	resolved, info, err := paths.ResolveAllowed(link.Path, s.Roots)
	if err != nil {
		s.Logger.Warn("shared path no longer accessible", "token", token, "err", err)
		http.NotFound(w, r)
		return
	}

	setSecurityHeaders(w)
	if !s.consumeIfInitialGET(w, r, token, now) {
		return
	}

	if info.IsDir() {
		s.serveDirZip(w, r, resolved, info.Name())
		return
	}
	s.serveFile(w, r, resolved, info)
}

func (s *Server) handleDirFileDownload(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	token := r.PathValue("token")
	rel := r.PathValue("relpath")
	if rel == "" {
		http.NotFound(w, r)
		return
	}
	link, ok := s.authorizeLink(w, r, token, now)
	if !ok {
		return
	}
	if !link.IsDir {
		http.NotFound(w, r)
		return
	}

	dirResolved, dirInfo, err := paths.ResolveAllowed(link.Path, s.Roots)
	if err != nil || !dirInfo.IsDir() {
		http.NotFound(w, r)
		return
	}

	candidate := filepath.Join(dirResolved, filepath.FromSlash(rel))
	// target must stay inside both the shared directory and configured roots
	resolved, info, err := paths.ResolveAllowed(candidate, []string{dirResolved})
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if _, _, err := paths.ResolveAllowed(resolved, s.Roots); err != nil {
		http.NotFound(w, r)
		return
	}

	setSecurityHeaders(w)
	if !s.consumeIfInitialGET(w, r, token, now) {
		return
	}
	s.serveFile(w, r, resolved, info)
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, resolved string, info os.FileInfo) {
	f, err := os.Open(resolved)
	if err != nil {
		s.Logger.Error("open file", "path", resolved, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer f.Close()

	if disp := mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func isInitialRange(rangeHeader string) bool {
	return rangeHeader == "" || strings.HasPrefix(rangeHeader, "bytes=0-")
}

func (s *Server) serveDirZip(w http.ResponseWriter, r *http.Request, dirPath, baseName string) {
	if disp := mime.FormatMediaType("attachment", map[string]string{"filename": baseName + ".zip"}); disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}
	w.Header().Set("Content-Type", "application/zip")

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	zw := zip.NewWriter(w)
	defer zw.Close()

	err := filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		resolved, info, err := paths.ResolveAllowed(p, s.Roots)
		if err != nil {
			s.Logger.Warn("skipping disallowed entry in zip", "path", p, "err", err)
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dirPath, p)
		if err != nil {
			return err
		}

		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(filepath.Join(baseName, rel))
		// store uncompressed: media archives stream at wire speed without CPU re-compression
		hdr.Method = zip.Store

		entryWriter, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(resolved)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(entryWriter, f)
		_ = f.Close()
		return copyErr
	})
	if err != nil {
		s.Logger.Warn("zip stream interrupted", "dir", dirPath, "err", err)
	}
}

type CreateLinkRequest struct {
	Path         string `json:"path"`
	TTL          string `json:"ttl"`
	MaxDownloads int    `json:"max_downloads"`
	Password     string `json:"password,omitempty"`
	Note         string `json:"note,omitempty"`
}

type LinkResponse struct {
	*store.Link
	URL string `json:"url"`
}

func (s *Server) handleCreateLink(w http.ResponseWriter, r *http.Request) {
	var req CreateLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.Path == "" {
		writeJSONError(w, http.StatusBadRequest, "path is required")
		return
	}
	if req.TTL == "" {
		req.TTL = "24h"
	}
	ttl, err := paths.ParseDuration(req.TTL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.MaxDownloads < 0 {
		writeJSONError(w, http.StatusBadRequest, "max_downloads cannot be negative")
		return
	}

	resolved, info, err := paths.ResolveAllowed(req.Path, s.Roots)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, paths.ErrOutsideRoots) {
			status = http.StatusForbidden
		} else if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}

	var passHash string
	if req.Password != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "hash password failed")
			return
		}
		passHash = string(h)
	}

	link, err := s.Store.CreateLink(store.CreateParams{
		Path:         resolved,
		IsDir:        info.IsDir(),
		TTL:          ttl,
		MaxDownloads: req.MaxDownloads,
		PasswordHash: passHash,
		Note:         req.Note,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.Logger.Info("created share link", "token", link.Token, "path", link.Path, "expires_at", link.ExpiresAt)
	writeJSON(w, http.StatusCreated, LinkResponse{
		Link: link,
		URL:  s.LinkURL(link.Token),
	})
}

func (s *Server) handleListLinks(w http.ResponseWriter, r *http.Request) {
	includeAll := r.URL.Query().Get("all") == "1" || r.URL.Query().Get("all") == "true"
	links, err := s.Store.ListLinks(includeAll)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := make([]LinkResponse, 0, len(links))
	for _, l := range links {
		resp = append(resp, LinkResponse{
			Link: l,
			URL:  s.LinkURL(l.Token),
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRevokeLink(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	revoked, err := s.Store.RevokeLink(token)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, store.ErrAmbiguous) {
			status = http.StatusConflict
		}
		writeJSONError(w, status, err.Error())
		return
	}
	s.Logger.Info("revoked share link", "token", revoked)
	writeJSON(w, http.StatusOK, map[string]string{"revoked": revoked})
}

func (s *Server) handlePrune(w http.ResponseWriter, _ *http.Request) {
	n, err := s.Store.Prune(time.Now().UTC())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"pruned": n})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func FormatExpiry(expiresAt time.Time, now time.Time) string {
	d := expiresAt.Sub(now)
	if d <= 0 {
		return "expired"
	}
	if d >= 24*time.Hour {
		days := int(d / (24 * time.Hour))
		hours := int((d % (24 * time.Hour)) / time.Hour)
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if d >= time.Hour {
		hours := int(d / time.Hour)
		mins := int((d % time.Hour) / time.Minute)
		return fmt.Sprintf("%dh%dm", hours, mins)
	}
	return fmt.Sprintf("%dm", int(d/time.Minute))
}
