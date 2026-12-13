package paths

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveAllowedAndSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "media")
	outside := filepath.Join(base, "secret")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	okFile := filepath.Join(allowed, "movie.mkv")
	if err := os.WriteFile(okFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outside, "keys.txt")
	if err := os.WriteFile(secretFile, []byte("topsecret"), 0o644); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(allowed, "escape.txt")
	if err := os.Symlink(secretFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	roots, err := NormalizeRoots([]string{allowed})
	if err != nil {
		t.Fatalf("NormalizeRoots: %v", err)
	}

	resolved, info, err := ResolveAllowed(okFile, roots)
	if err != nil {
		t.Fatalf("ResolveAllowed valid file: %v", err)
	}
	if info.IsDir() || resolved == "" {
		t.Fatalf("unexpected result: %q %v", resolved, info.IsDir())
	}

	if _, _, err := ResolveAllowed(secretFile, roots); err != ErrOutsideRoots {
		t.Fatalf("expected ErrOutsideRoots for outside file, got %v", err)
	}
	if _, _, err := ResolveAllowed(escapeLink, roots); err != ErrOutsideRoots {
		t.Fatalf("expected ErrOutsideRoots for symlink escape, got %v", err)
	}
}

func TestParseDuration(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"30m", 30 * time.Minute},
		{"24h", 24 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
		{"2w", 14 * 24 * time.Hour},
		{"1d12h", 36 * time.Hour},
	}
	for _, tc := range cases {
		got, err := ParseDuration(tc.in)
		if err != nil {
			t.Errorf("ParseDuration(%q) error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseDuration(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"", "0h", "-5m", "abc", "7x"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) expected error, got nil", bad)
		}
	}
}
