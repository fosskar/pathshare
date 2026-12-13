package store

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound  = errors.New("link not found")
	ErrAmbiguous = errors.New("token prefix matches multiple links")
	ErrExhausted = errors.New("link download limit reached")
)

type Link struct {
	Token        string     `json:"token"`
	Path         string     `json:"path"`
	IsDir        bool       `json:"is_dir"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	MaxDownloads int        `json:"max_downloads"`
	Downloads    int        `json:"downloads"`
	PasswordHash string     `json:"-"`
	HasPassword  bool       `json:"has_password"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	Note         string     `json:"note,omitempty"`
}

func (l *Link) IsActive(now time.Time) bool {
	if l.RevokedAt != nil {
		return false
	}
	if !l.ExpiresAt.After(now) {
		return false
	}
	if l.MaxDownloads > 0 && l.Downloads >= l.MaxDownloads {
		return false
	}
	return true
}

// diskRecord persists PasswordHash on disk while Link omits it from API JSON
type diskRecord struct {
	Token        string     `json:"token"`
	Path         string     `json:"path"`
	IsDir        bool       `json:"is_dir"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	MaxDownloads int        `json:"max_downloads"`
	Downloads    int        `json:"downloads"`
	PasswordHash string     `json:"password_hash,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	Note         string     `json:"note,omitempty"`
}

func (r diskRecord) toLink() *Link {
	var rev *time.Time
	if r.RevokedAt != nil {
		t := *r.RevokedAt
		rev = &t
	}
	return &Link{
		Token:        r.Token,
		Path:         r.Path,
		IsDir:        r.IsDir,
		CreatedAt:    r.CreatedAt,
		ExpiresAt:    r.ExpiresAt,
		MaxDownloads: r.MaxDownloads,
		Downloads:    r.Downloads,
		PasswordHash: r.PasswordHash,
		HasPassword:  r.PasswordHash != "",
		RevokedAt:    rev,
		Note:         r.Note,
	}
}

type Store struct {
	mu    sync.Mutex
	path  string
	links map[string]diskRecord
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("mkdir state dir: %w", err)
	}
	s := &Store{
		path:  path,
		links: make(map[string]diskRecord),
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || len(raw) == 0 {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read state file: %w", err)
	}
	var records []diskRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("decode state file %s: %w", path, err)
	}
	for _, r := range records {
		s.links[r.Token] = r
	}
	return s, nil
}

func (s *Store) Close() error { return nil }

func (s *Store) saveLocked() error {
	records := make([]diskRecord, 0, len(s.links))
	for _, r := range s.links {
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b diskRecord) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Token, b.Token)
	})
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".links-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp state: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp state: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename state file: %w", err)
	}
	return nil
}

func generateToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

type CreateParams struct {
	Path         string
	IsDir        bool
	TTL          time.Duration
	MaxDownloads int
	PasswordHash string
	Note         string
}

func (s *Store) CreateLink(p CreateParams) (*Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var token string
	for {
		tok, err := generateToken()
		if err != nil {
			return nil, fmt.Errorf("generate token: %w", err)
		}
		if _, exists := s.links[tok]; !exists {
			token = tok
			break
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	rec := diskRecord{
		Token:        token,
		Path:         p.Path,
		IsDir:        p.IsDir,
		CreatedAt:    now,
		ExpiresAt:    now.Add(p.TTL),
		MaxDownloads: p.MaxDownloads,
		PasswordHash: p.PasswordHash,
		Note:         p.Note,
	}
	s.links[token] = rec
	if err := s.saveLocked(); err != nil {
		delete(s.links, token)
		return nil, err
	}
	return rec.toLink(), nil
}

func (s *Store) GetLink(token string) (*Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.links[token]
	if !ok {
		return nil, ErrNotFound
	}
	return rec.toLink(), nil
}

func (s *Store) ConsumeDownload(token string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.links[token]
	if !ok || !rec.toLink().IsActive(now) {
		return ErrExhausted
	}
	rec.Downloads++
	s.links[token] = rec
	if err := s.saveLocked(); err != nil {
		rec.Downloads--
		s.links[token] = rec
		return err
	}
	return nil
}

func (s *Store) ListLinks(includeAll bool) ([]*Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	out := make([]*Link, 0, len(s.links))
	for _, rec := range s.links {
		l := rec.toLink()
		if includeAll || l.IsActive(now) {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b *Link) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Token, b.Token)
	})
	return out, nil
}

func (s *Store) RevokeLink(tokenOrPrefix string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var match string
	if _, exact := s.links[tokenOrPrefix]; exact {
		match = tokenOrPrefix
	} else {
		var matches []string
		for tok := range s.links {
			if strings.HasPrefix(tok, tokenOrPrefix) {
				matches = append(matches, tok)
			}
		}
		if len(matches) == 0 {
			return "", ErrNotFound
		}
		if len(matches) > 1 {
			return "", ErrAmbiguous
		}
		match = matches[0]
	}

	rec := s.links[match]
	if rec.RevokedAt == nil {
		now := time.Now().UTC().Truncate(time.Second)
		rec.RevokedAt = &now
		prev := s.links[match]
		s.links[match] = rec
		if err := s.saveLocked(); err != nil {
			s.links[match] = prev
			return "", err
		}
	}
	return match, nil
}

func (s *Store) Prune(now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var removed []diskRecord
	for tok, rec := range s.links {
		if !rec.toLink().IsActive(now) {
			removed = append(removed, rec)
			delete(s.links, tok)
		}
	}
	if len(removed) == 0 {
		return 0, nil
	}
	if err := s.saveLocked(); err != nil {
		for _, rec := range removed {
			s.links[rec.Token] = rec
		}
		return 0, err
	}
	return int64(len(removed)), nil
}
