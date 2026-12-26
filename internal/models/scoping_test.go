package models

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/skaldfm/skald/internal/database"
)

// newTestDB opens a fresh temp SQLite database with the real migrations applied.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Open(filepath.Join(dir, "test.db"), dir)
	if err != nil {
		t.Fatalf("opening test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db, os.DirFS(filepath.Join("..", "..", "migrations"))); err != nil {
		t.Fatalf("migrating test db: %v", err)
	}
	return db
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	res, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// addUsers creates users 1 and 2.
func addUsers(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO users (id, email) VALUES (1, 'one@example.com'), (2, 'two@example.com')`)
}

func TestGuestAccessibleTo(t *testing.T) {
	db := newTestDB(t)
	addUsers(t, db)

	show1 := mustExec(t, db, `INSERT INTO shows (name) VALUES ('Show 1')`)
	show2 := mustExec(t, db, `INSERT INTO shows (name) VALUES ('Show 2')`)
	ep1 := mustExec(t, db, `INSERT INTO episodes (show_id, title, status) VALUES (?, 'E1', 'idea')`, show1)
	ep2 := mustExec(t, db, `INSERT INTO episodes (show_id, title, status) VALUES (?, 'E2', 'idea')`, show2)

	gLinked1 := mustExec(t, db, `INSERT INTO guests (name) VALUES ('Linked to show1')`)
	gLinked2 := mustExec(t, db, `INSERT INTO guests (name) VALUES ('Linked to show2')`)
	gOwn := mustExec(t, db, `INSERT INTO guests (name, created_by) VALUES ('Own', 1)`)
	gOthers := mustExec(t, db, `INSERT INTO guests (name, created_by) VALUES ('Someone else''s', 2)`)
	gUnknown := mustExec(t, db, `INSERT INTO guests (name) VALUES ('From before creators were recorded')`)
	gHost1 := mustExec(t, db, `INSERT INTO guests (name, is_host) VALUES ('Host of show1', 1)`)

	mustExec(t, db, `INSERT INTO episode_guests (episode_id, guest_id, role) VALUES (?, ?, 'guest')`, ep1, gLinked1)
	mustExec(t, db, `INSERT INTO episode_guests (episode_id, guest_id, role) VALUES (?, ?, 'guest')`, ep2, gLinked2)
	mustExec(t, db, `INSERT INTO show_hosts (show_id, guest_id) VALUES (?, ?)`, show1, gHost1)

	store := NewGuestStore(db)
	scope := []int64{show1} // a user who can only access show1

	cases := []struct {
		name    string
		guestID int64
		want    bool
	}{
		{"linked to in-scope show", gLinked1, true},
		{"linked only to other show", gLinked2, false},
		{"unlinked, own", gOwn, true},
		{"unlinked, someone else's", gOthers, false},
		{"unlinked, no known creator", gUnknown, false},
		{"host of in-scope show", gHost1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.AccessibleTo(tc.guestID, 1, scope)
			if err != nil {
				t.Fatalf("AccessibleTo: %v", err)
			}
			if got != tc.want {
				t.Errorf("AccessibleTo(%d, 1, %v) = %v, want %v", tc.guestID, scope, got, tc.want)
			}
		})
	}

	// A user assigned to no shows sees only their own unlinked guests.
	t.Run("no shows sees only own unlinked", func(t *testing.T) {
		empty := []int64{}
		if ok, _ := store.AccessibleTo(gLinked1, 1, empty); ok {
			t.Error("linked guest should not be accessible to a user with no shows")
		}
		if ok, _ := store.AccessibleTo(gOwn, 1, empty); !ok {
			t.Error("own unlinked guest should be accessible to a user with no shows")
		}
	})
}

func TestEpisodeNumberUniqueWithNullSeason(t *testing.T) {
	db := newTestDB(t)
	show := mustExec(t, db, `INSERT INTO shows (name) VALUES ('S')`)
	mustExec(t, db, `INSERT INTO episodes (show_id, title, status, episode_number) VALUES (?, 'A', 'idea', 5)`, show)

	// Same show, same episode number, both with NULL season — the migration 015
	// expression index must reject this (SQLite would otherwise treat NULLs as
	// distinct and allow the duplicate).
	if _, err := db.Exec(`INSERT INTO episodes (show_id, title, status, episode_number) VALUES (?, 'B', 'idea', 5)`, show); err == nil {
		t.Fatal("expected a UNIQUE violation for a duplicate episode number with NULL season")
	}

	// A different number, or a season, is still fine.
	mustExec(t, db, `INSERT INTO episodes (show_id, title, status, episode_number) VALUES (?, 'C', 'idea', 6)`, show)
	mustExec(t, db, `INSERT INTO episodes (show_id, title, status, season_number, episode_number) VALUES (?, 'D', 'idea', 1, 5)`, show)
}

func TestSetEpisodeGuestsAndHosts(t *testing.T) {
	db := newTestDB(t)
	show := mustExec(t, db, `INSERT INTO shows (name) VALUES ('Show')`)
	ep := mustExec(t, db, `INSERT INTO episodes (show_id, title, status) VALUES (?, 'E', 'idea')`, show)
	g1 := mustExec(t, db, `INSERT INTO guests (name) VALUES ('G1')`)
	g2 := mustExec(t, db, `INSERT INTO guests (name) VALUES ('G2')`)
	h1 := mustExec(t, db, `INSERT INTO guests (name, is_host) VALUES ('H1', 1)`)

	store := NewGuestStore(db)

	if err := store.SetEpisodeGuests(ep, []int64{g1, g2}); err != nil {
		t.Fatalf("SetEpisodeGuests: %v", err)
	}
	if err := store.SetEpisodeHosts(ep, []int64{h1}); err != nil {
		t.Fatalf("SetEpisodeHosts: %v", err)
	}

	assertIDs := func(label string, got []int64, want ...int64) {
		t.Helper()
		set := map[int64]bool{}
		for _, id := range got {
			set[id] = true
		}
		if len(got) != len(want) {
			t.Errorf("%s = %v, want %v", label, got, want)
			return
		}
		for _, id := range want {
			if !set[id] {
				t.Errorf("%s = %v, missing %d", label, got, id)
			}
		}
	}

	guestIDs, _ := store.GuestIDsForEpisode(ep)
	assertIDs("guests after set", guestIDs, g1, g2)
	hostIDs, _ := store.HostIDsForEpisode(ep)
	assertIDs("hosts after set", hostIDs, h1)

	// Re-setting guests must not disturb hosts.
	if err := store.SetEpisodeGuests(ep, []int64{g2}); err != nil {
		t.Fatalf("SetEpisodeGuests (replace): %v", err)
	}
	guestIDs, _ = store.GuestIDsForEpisode(ep)
	assertIDs("guests after replace", guestIDs, g2)
	hostIDs, _ = store.HostIDsForEpisode(ep)
	assertIDs("hosts unchanged after guest replace", hostIDs, h1)
}

// TestEpisodeSaveIsAtomic verifies that a failure while syncing link tables rolls
// back the whole Save — the episode row change and the earlier link edits — so
// the episode is never left partially updated.
func TestEpisodeSaveIsAtomic(t *testing.T) {
	db := newTestDB(t)
	episodes := NewEpisodeStore(db)
	guests := NewGuestStore(db)

	show := mustExec(t, db, `INSERT INTO shows (name) VALUES ('S')`)
	g := mustExec(t, db, `INSERT INTO guests (name) VALUES ('G')`)

	ep, err := episodes.Create(show, "orig title", "d", "idea")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// A valid save commits the row change and the links.
	ep.Title = "updated title"
	if err := episodes.Save(ep, EpisodeLinks{TagNames: []string{"a"}, GuestIDs: []int64{g}}); err != nil {
		t.Fatalf("Save (valid): %v", err)
	}

	// A save referencing a non-existent guest violates the FK and must fail. The
	// title change and the guest DELETE-before-INSERT must both roll back.
	ep.Title = "should not persist"
	if err := episodes.Save(ep, EpisodeLinks{GuestIDs: []int64{999999}}); err == nil {
		t.Fatal("expected Save to fail on a dangling guest_id")
	}

	reloaded, err := episodes.Get(ep.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if reloaded.Title != "updated title" {
		t.Errorf("title = %q, want %q (row change should have rolled back)", reloaded.Title, "updated title")
	}
	if ids, _ := guests.GuestIDsForEpisode(ep.ID); len(ids) != 1 || ids[0] != g {
		t.Errorf("guest links = %v, want [%d] (link edits should have rolled back)", ids, g)
	}
}

func TestSponsorshipAccessibleTo(t *testing.T) {
	db := newTestDB(t)
	addUsers(t, db)

	show1 := mustExec(t, db, `INSERT INTO shows (name) VALUES ('Show 1')`)
	show2 := mustExec(t, db, `INSERT INTO shows (name) VALUES ('Show 2')`)
	ep1 := mustExec(t, db, `INSERT INTO episodes (show_id, title, status) VALUES (?, 'E1', 'idea')`, show1)
	ep2 := mustExec(t, db, `INSERT INTO episodes (show_id, title, status) VALUES (?, 'E2', 'idea')`, show2)

	spLinked1 := mustExec(t, db, `INSERT INTO sponsorships (name) VALUES ('Sponsor of show1')`)
	spLinked2 := mustExec(t, db, `INSERT INTO sponsorships (name) VALUES ('Sponsor of show2')`)
	spOwn := mustExec(t, db, `INSERT INTO sponsorships (name, created_by) VALUES ('Own', 1)`)
	spOthers := mustExec(t, db, `INSERT INTO sponsorships (name, created_by) VALUES ('Someone else''s', 2)`)
	spUnknown := mustExec(t, db, `INSERT INTO sponsorships (name) VALUES ('From before creators were recorded')`)

	mustExec(t, db, `INSERT INTO episode_sponsorships (episode_id, sponsorship_id) VALUES (?, ?)`, ep1, spLinked1)
	mustExec(t, db, `INSERT INTO episode_sponsorships (episode_id, sponsorship_id) VALUES (?, ?)`, ep2, spLinked2)

	store := NewSponsorshipStore(db)
	scope := []int64{show1}

	cases := []struct {
		name string
		spID int64
		want bool
	}{
		{"linked to in-scope show", spLinked1, true},
		{"linked only to other show", spLinked2, false},
		{"unlinked, own", spOwn, true},
		{"unlinked, someone else's", spOthers, false},
		{"unlinked, no known creator", spUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.AccessibleTo(tc.spID, 1, scope)
			if err != nil {
				t.Fatalf("AccessibleTo: %v", err)
			}
			if got != tc.want {
				t.Errorf("AccessibleTo(%d, 1, %v) = %v, want %v", tc.spID, scope, got, tc.want)
			}
		})
	}
}

// TestAccessibleIDsMatchesAccessibleTo pins the bulk lookup to the single
// one, since the same rule is written in both queries.
func TestAccessibleIDsMatchesAccessibleTo(t *testing.T) {
	db := newTestDB(t)
	addUsers(t, db)
	var shows, eps []int64
	for range 2 {
		s := mustExec(t, db, `INSERT INTO shows (name) VALUES ('S')`)
		shows = append(shows, s)
		eps = append(eps, mustExec(t, db, `INSERT INTO episodes (show_id, title) VALUES (?, 'E')`, s))
	}
	// IDs 1-7: unlinked, first show, second show, both, second show's host, and
	// two more unlinked. The creators vary, and matter only for unlinked ones.
	for _, creator := range []any{1, 2, 1, nil, 1, 2, nil} {
		mustExec(t, db, `INSERT INTO guests (name, created_by) VALUES ('G', ?)`, creator)
		mustExec(t, db, `INSERT INTO sponsorships (name, created_by) VALUES ('Sp', ?)`, creator)
	}
	for _, l := range [][2]int64{{eps[0], 2}, {eps[1], 3}, {eps[0], 4}, {eps[1], 4}} {
		mustExec(t, db, `INSERT INTO episode_guests (episode_id, guest_id) VALUES (?, ?)`, l[0], l[1])
		mustExec(t, db, `INSERT INTO episode_sponsorships (episode_id, sponsorship_id) VALUES (?, ?)`, l[0], l[1])
	}
	mustExec(t, db, `INSERT INTO show_hosts (show_id, guest_id) VALUES (?, 5)`, shows[1])

	guests, sponsors := NewGuestStore(db), NewSponsorshipStore(db)
	for _, scope := range [][]int64{{}, {shows[0]}, {shows[1]}, shows} {
		for name, s := range map[string]struct {
			one func(int64, int64, []int64) (bool, error)
			all func(int64, []int64) (map[int64]bool, error)
		}{
			"guests":   {guests.AccessibleTo, guests.AccessibleIDs},
			"sponsors": {sponsors.AccessibleTo, sponsors.AccessibleIDs},
		} {
			for user := int64(1); user <= 2; user++ {
				all, err := s.all(user, scope)
				if err != nil {
					t.Fatal(err)
				}
				for id := int64(1); id <= 7; id++ {
					one, err := s.one(id, user, scope)
					if err != nil {
						t.Fatal(err)
					}
					if all[id] != one {
						t.Errorf("%s %d, user %d, scope %v: AccessibleIDs = %v, AccessibleTo = %v", name, id, user, scope, all[id], one)
					}
				}
			}
		}
	}
}

// TestGuestCanAlsoHost covers migration 017: one person can hold both roles, and
// links made before it survive the table rebuild.
func TestGuestCanAlsoHost(t *testing.T) {
	src := os.DirFS(filepath.Join("..", "..", "migrations"))
	before := fstest.MapFS{}
	files, err := fs.Glob(src, "*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f >= "017" {
			continue
		}
		data, err := fs.ReadFile(src, f)
		if err != nil {
			t.Fatal(err)
		}
		before[f] = &fstest.MapFile{Data: data}
	}

	dir := t.TempDir()
	db, err := database.Open(filepath.Join(dir, "test.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db, before); err != nil {
		t.Fatal(err)
	}
	show := mustExec(t, db, `INSERT INTO shows (name) VALUES ('S')`)
	ep := mustExec(t, db, `INSERT INTO episodes (show_id, title) VALUES (?, 'E')`, show)
	a := mustExec(t, db, `INSERT INTO guests (name) VALUES ('A')`)
	b := mustExec(t, db, `INSERT INTO guests (name) VALUES ('B')`)
	mustExec(t, db, `INSERT INTO episode_guests (episode_id, guest_id, role) VALUES (?, ?, 'host'), (?, ?, 'guest')`, ep, a, ep, b)

	if err := database.Migrate(db, src); err != nil {
		t.Fatalf("migration 017: %v", err)
	}
	store := NewGuestStore(db)
	check := func(when string, wantHosts, wantGuests []int64) {
		t.Helper()
		hosts, err := store.HostIDsForEpisode(ep)
		if err != nil {
			t.Fatal(err)
		}
		guests, err := store.GuestIDsForEpisode(ep)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(hosts, wantHosts) || !slices.Equal(guests, wantGuests) {
			t.Errorf("%s: hosts = %v guests = %v, want %v and %v", when, hosts, guests, wantHosts, wantGuests)
		}
	}
	check("after migrating", []int64{a}, []int64{b})

	if err := store.SetEpisodeGuests(ep, []int64{a}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetEpisodeHosts(ep, []int64{a}); err != nil {
		t.Fatal(err)
	}
	check("same person in both roles", []int64{a}, []int64{a})

	mustExec(t, db, `DELETE FROM guests WHERE id = ?`, a)
	check("after deleting the person", nil, nil)
}
