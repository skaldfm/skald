package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/skaldfm/skald/internal/database"
	"github.com/skaldfm/skald/internal/models"
)

// TestLoadUserFailsClosed breaks the show-access lookup and checks the request is
// refused: carrying on without show IDs would read as "admin, all shows".
func TestLoadUserFailsClosed(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(filepath.Join(dir, "test.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db, os.DirFS(filepath.Join("..", "..", "migrations"))); err != nil {
		t.Fatal(err)
	}
	users := models.NewUserStore(db)
	editor, err := users.Create("ed@example.com", "Ed", "x", "editor")
	if err != nil {
		t.Fatal(err)
	}

	sm := scs.New()
	reached := false
	h := sm.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := StartSession(r.Context(), sm, editor); err != nil {
			t.Fatal(err)
		}
		LoadUser(sm, users)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached = true
			if AccessibleShowIDs(r.Context()) == nil {
				t.Error("editor reached the handler with unrestricted access")
			}
		})).ServeHTTP(w, r)
	}))
	get := func() int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/shows", nil))
		return rec.Code
	}

	if code := get(); code != http.StatusOK || !reached {
		t.Fatalf("healthy lookup: status = %d reached = %v, want 200 true", code, reached)
	}

	reached = false
	if _, err := db.Exec(`DROP TABLE user_shows`); err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusInternalServerError || reached {
		t.Fatalf("failed lookup: status = %d reached = %v, want 500 false", code, reached)
	}
}
