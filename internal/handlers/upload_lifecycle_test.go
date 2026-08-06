package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/skaldfm/skald/internal/models"
)

// TestEpisodeUpdateKeepsArtworkWhenValidationFails covers the ordering bug where
// the artwork upload/removal block ran before validation: a rejected edit
// unlinked the file and then returned without saving, so the stored path pointed
// at nothing. The file and the stored path must both survive a 422.
func TestEpisodeUpdateKeepsArtworkWhenValidationFails(t *testing.T) {
	db := newHandlerTestDB(t)
	dataDir := t.TempDir()
	h := NewEpisodeHandler(
		models.NewEpisodeStore(db), models.NewShowStore(db), models.NewAssetStore(db),
		models.NewGuestStore(db), models.NewTagStore(db), models.NewSponsorshipStore(db),
		dataDir,
	)

	show := mustExecH(t, db, `INSERT INTO shows (name) VALUES ('S')`)
	ep := mustExecH(t, db, `INSERT INTO episodes (show_id, title, status) VALUES (?, 'orig', 'idea')`, show)
	rel := "episodes/" + itoa(ep) + "/artwork.png"
	mustExecH(t, db, `UPDATE episodes SET artwork = ? WHERE id = ?`, rel, ep)
	abs := filepath.Join(dataDir, "uploads", "episodes", itoa(ep), "artwork.png")
	mustWrite(t, abs)

	// Blank title fails validation; remove_artwork would have deleted the file.
	req := adminRequest(map[string][]string{
		"title":          {""},
		"status":         {"idea"},
		"show_id":        {itoa(show)},
		"remove_artwork": {"1"},
	}, itoa(ep))
	rr := httptest.NewRecorder()

	h.Update(rr, req)

	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rr.Code)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Errorf("artwork file was deleted by a rejected edit: %v", err)
	}
	var stored string
	if err := db.QueryRow(`SELECT artwork FROM episodes WHERE id = ?`, ep).Scan(&stored); err != nil {
		t.Fatalf("reloading episode: %v", err)
	}
	if stored != rel {
		t.Errorf("stored artwork = %q, want %q unchanged", stored, rel)
	}
}

// TestGuestUpdateRemovesImage covers the re-read bug that made image removal
// impossible: the handler unlinked the file, then reloaded the row and copied
// the still-stored path back over the cleared value, leaving the DB pointing at
// a file it had just deleted.
func TestGuestUpdateRemovesImage(t *testing.T) {
	db := newHandlerTestDB(t)
	dataDir := t.TempDir()
	h := NewGuestHandler(models.NewGuestStore(db), dataDir)

	guest := mustExecH(t, db, `INSERT INTO guests (name) VALUES ('G')`)
	rel := "guests/" + itoa(guest) + "/image.png"
	mustExecH(t, db, `UPDATE guests SET image = ? WHERE id = ?`, rel, guest)
	abs := filepath.Join(dataDir, "uploads", "guests", itoa(guest), "image.png")
	mustWrite(t, abs)

	req := adminRequest(map[string][]string{
		"name":         {"G"},
		"remove_image": {"1"},
	}, itoa(guest))
	rr := httptest.NewRecorder()

	h.Update(rr, req)

	if rr.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", rr.Code, rr.Body.String())
	}
	var stored string
	if err := db.QueryRow(`SELECT image FROM guests WHERE id = ?`, guest).Scan(&stored); err != nil {
		t.Fatalf("reloading guest: %v", err)
	}
	if stored != "" {
		t.Errorf("stored image = %q, want empty after removal", stored)
	}
	if _, err := os.Stat(abs); !os.IsNotExist(err) {
		t.Errorf("image file should have been removed, stat err = %v", err)
	}
}
