package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPersistReloadPasswordOmissionAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "links.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	link, err := st.CreateLink(CreateParams{
		Path:         "/tank/media/film.mkv",
		TTL:          time.Hour,
		MaxDownloads: 2,
		PasswordHash: "bcrypt-hash",
		Note:         "brother",
	})
	if err != nil {
		t.Fatal(err)
	}
	// API JSON encoding of Link must never leak PasswordHash
	apiBytes, err := json.Marshal(link)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(apiBytes), "bcrypt-hash") {
		t.Fatalf("API JSON leaked password hash: %s", apiBytes)
	}

	// Reopen from disk and verify PasswordHash + download counter persisted
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := st2.GetLink(link.Token)
	if err != nil || reloaded.PasswordHash != "bcrypt-hash" || !reloaded.HasPassword {
		t.Fatalf("reloaded = %+v, err = %v", reloaded, err)
	}
	if err := st2.ConsumeDownload(link.Token, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.RevokeLink(link.Token[:6]); err != nil {
		t.Fatal(err)
	}
	pruned, err := st2.Prune(time.Now().UTC())
	if err != nil || pruned != 1 {
		t.Fatalf("pruned = %d, err = %v", pruned, err)
	}
}
