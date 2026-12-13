package cli

import (
	"slices"
	"testing"
)

func TestReorderFlagsBeforeAndAfterPath(t *testing.T) {
	takesVal := map[string]bool{"ttl": true, "max-downloads": true, "note": true, "socket": true}
	got := reorderFlags([]string{"/tank/media/film.mkv", "--ttl", "48h", "--password", "--max-downloads=2"}, takesVal)
	want := []string{"--ttl", "48h", "--password", "--max-downloads=2", "/tank/media/film.mkv"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// double-dash stops flag parsing so files named like subcommands work via pathshare -- serve
	gotDash := reorderFlags([]string{"--ttl", "1h", "--", "serve"}, takesVal)
	wantDash := []string{"--ttl", "1h", "serve"}
	if !slices.Equal(gotDash, wantDash) {
		t.Fatalf("got %v, want %v", gotDash, wantDash)
	}
}
