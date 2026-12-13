package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var (
	ErrOutsideRoots = errors.New("path is outside allowed roots")
	ErrNoRoots      = errors.New("no allowed roots configured")
)

// NormalizeRoots resolves symlinks and cleans each configured root directory
func NormalizeRoots(roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, ErrNoRoots
	}
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			return nil, fmt.Errorf("resolve root %q: %w", r, err)
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, fmt.Errorf("eval symlinks for root %q: %w", r, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, fmt.Errorf("stat root %q: %w", r, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("root %q is not a directory", r)
		}
		out = append(out, filepath.Clean(resolved))
	}
	if len(out) == 0 {
		return nil, ErrNoRoots
	}
	return out, nil
}

// ResolveAllowed resolves symlinks on target and verifies containment inside roots
func ResolveAllowed(target string, roots []string) (string, os.FileInfo, error) {
	if len(roots) == 0 {
		return "", nil, ErrNoRoots
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", nil, fmt.Errorf("abs path: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", nil, err
	}
	resolved = filepath.Clean(resolved)

	allowed := false
	for _, root := range roots {
		if isWithin(resolved, root) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", nil, ErrOutsideRoots
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return "", nil, fmt.Errorf("unsupported file type for %q", resolved)
	}
	return resolved, info, nil
}

func isWithin(path, root string) bool {
	if path == root || root == string(filepath.Separator) {
		return true
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}

// ParseDuration parses Go durations plus day ("d") and week ("w") units
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty duration")
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return 0, errors.New("duration must be positive")
		}
		return d, nil
	}

	var total time.Duration
	rest := s
	for len(rest) > 0 {
		i := 0
		for i < len(rest) && ((rest[i] >= '0' && rest[i] <= '9') || rest[i] == '.') {
			i++
		}
		if i == 0 || i == len(rest) {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		numStr := rest[:i]
		j := i
		for j < len(rest) && (rest[j] < '0' || rest[j] > '9') {
			j++
		}
		unit := rest[i:j]
		rest = rest[j:]

		switch unit {
		case "d":
			n, err := strconv.ParseFloat(numStr, 64)
			if err != nil {
				return 0, fmt.Errorf("invalid duration %q: %w", s, err)
			}
			total += time.Duration(n * float64(24*time.Hour))
		case "w":
			n, err := strconv.ParseFloat(numStr, 64)
			if err != nil {
				return 0, fmt.Errorf("invalid duration %q: %w", s, err)
			}
			total += time.Duration(n * float64(7*24*time.Hour))
		default:
			part, err := time.ParseDuration(numStr + unit)
			if err != nil {
				return 0, fmt.Errorf("invalid duration %q: %w", s, err)
			}
			total += part
		}
	}
	if total <= 0 {
		return 0, errors.New("duration must be positive")
	}
	return total, nil
}
