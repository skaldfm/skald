package handlers

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/skaldfm/skald/internal/auth"
	"github.com/skaldfm/skald/internal/models"
)

// asEditor turns an adminRequest into one from an editor limited to showIDs.
func asEditor(req *http.Request, showIDs ...int64) *http.Request {
	ctx := auth.WithUser(req.Context(), &models.User{ID: 2, Role: "editor"})
	return req.WithContext(auth.WithShowIDs(ctx, showIDs))
}

func countH(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	return n
}

// scopeFixture has an editor's own show and another show, each with an episode,
// where the other show has its own guest, host and sponsor.
type scopeFixture struct {
	mine, other, myEp                   int64
	otherGuest, otherHost, otherSponsor int64
	freeGuest, freeSponsor              int64 // unlinked, created by the editor
	adminGuest, adminSponsor            int64 // unlinked, created by the admin
}

func newScopeFixture(t *testing.T, db *sql.DB) scopeFixture {
	t.Helper()
	var f scopeFixture
	mustExecH(t, db, `INSERT INTO users (id, email, role) VALUES (1, 'admin@example.com', 'admin'), (2, 'editor@example.com', 'editor')`)
	f.mine = mustExecH(t, db, `INSERT INTO shows (name) VALUES ('Mine')`)
	f.other = mustExecH(t, db, `INSERT INTO shows (name) VALUES ('Other')`)
	f.myEp = mustExecH(t, db, `INSERT INTO episodes (show_id, title) VALUES (?, 'mine')`, f.mine)
	otherEp := mustExecH(t, db, `INSERT INTO episodes (show_id, title) VALUES (?, 'other')`, f.other)
	f.otherGuest = mustExecH(t, db, `INSERT INTO guests (name) VALUES ('OtherGuest')`)
	f.otherHost = mustExecH(t, db, `INSERT INTO guests (name, is_host) VALUES ('OtherHost', 1)`)
	f.otherSponsor = mustExecH(t, db, `INSERT INTO sponsorships (name) VALUES ('OtherSponsor')`)
	f.freeGuest = mustExecH(t, db, `INSERT INTO guests (name, is_host, created_by) VALUES ('FreeGuest', 1, 2)`)
	f.freeSponsor = mustExecH(t, db, `INSERT INTO sponsorships (name, created_by) VALUES ('FreeSponsor', 2)`)
	f.adminGuest = mustExecH(t, db, `INSERT INTO guests (name, is_host, created_by) VALUES ('AdminGuest', 1, 1)`)
	f.adminSponsor = mustExecH(t, db, `INSERT INTO sponsorships (name, created_by) VALUES ('AdminSponsor', 1)`)
	mustExecH(t, db, `INSERT INTO episode_guests (episode_id, guest_id) VALUES (?, ?)`, otherEp, f.otherGuest)
	mustExecH(t, db, `INSERT INTO show_hosts (show_id, guest_id) VALUES (?, ?)`, f.other, f.otherHost)
	mustExecH(t, db, `INSERT INTO episode_sponsorships (episode_id, sponsorship_id) VALUES (?, ?)`, otherEp, f.otherSponsor)
	return f
}

// TestEpisodeUpdateRejectsOutOfScopeLinks covers the escalation where linking
// another show's guest or sponsor to your own episode granted access to it.
func TestEpisodeUpdateRejectsOutOfScopeLinks(t *testing.T) {
	db := newHandlerTestDB(t)
	h := newEpisodeHandler(t, db)
	f := newScopeFixture(t, db)

	links := func() int {
		return countH(t, db, `SELECT (SELECT COUNT(*) FROM episode_guests WHERE episode_id = ?) +
			(SELECT COUNT(*) FROM episode_sponsorships WHERE episode_id = ?)`, f.myEp, f.myEp)
	}
	update := func(field string, id int64, admin bool) int {
		req := adminRequest(map[string][]string{
			"title": {"mine"}, "status": {"idea"}, "show_id": {itoa(f.mine)}, field: {itoa(id)},
		}, itoa(f.myEp))
		if !admin {
			req = asEditor(req, f.mine)
		}
		rr := httptest.NewRecorder()
		h.Update(rr, req)
		return rr.Code
	}

	for _, tc := range []struct {
		field string
		id    int64
	}{
		{"guest_ids", f.otherGuest}, {"host_ids", f.otherHost}, {"sponsorship_ids", f.otherSponsor},
		{"guest_ids", f.adminGuest}, {"sponsorship_ids", f.adminSponsor},
	} {
		if code := update(tc.field, tc.id, false); code != http.StatusForbidden || links() != 0 {
			t.Errorf("editor, %s %d: status = %d links = %d, want 403 and none", tc.field, tc.id, code, links())
		}
	}
	// Their own unlinked records are usable, or an editor couldn't add a guest they
	// just created. Admins are unrestricted.
	if code := update("guest_ids", f.freeGuest, false); code != http.StatusSeeOther || links() != 1 {
		t.Errorf("editor, unlinked guest: status = %d links = %d, want 303 and 1", code, links())
	}
	if code := update("sponsorship_ids", f.otherSponsor, true); code != http.StatusSeeOther || links() != 1 {
		t.Errorf("admin, other show's sponsor: status = %d links = %d, want 303 and 1", code, links())
	}
}

func TestShowUpdateRejectsOutOfScopeHosts(t *testing.T) {
	db := newHandlerTestDB(t)
	h := NewShowHandler(models.NewShowStore(db), models.NewEpisodeStore(db), models.NewGuestStore(db), t.TempDir())
	f := newScopeFixture(t, db)

	for _, tc := range []struct {
		host int64
		want int
	}{{f.otherHost, http.StatusForbidden}, {f.freeGuest, http.StatusSeeOther}} {
		req := asEditor(adminRequest(map[string][]string{"name": {"Mine"}, "host_ids": {itoa(tc.host)}}, itoa(f.mine)), f.mine)
		rr := httptest.NewRecorder()
		h.Update(rr, req)
		linked := countH(t, db, `SELECT COUNT(*) FROM show_hosts WHERE show_id = ? AND guest_id = ?`, f.mine, tc.host) == 1
		if rr.Code != tc.want || linked != (tc.want == http.StatusSeeOther) {
			t.Errorf("host %d: status = %d linked = %v, want %d", tc.host, rr.Code, linked, tc.want)
		}
	}
}

func TestEpisodePickersAreScoped(t *testing.T) {
	db := newHandlerTestDB(t)
	h := newEpisodeHandler(t, db)
	f := newScopeFixture(t, db)
	ep, err := h.episodes.Get(f.myEp)
	if err != nil {
		t.Fatal(err)
	}

	data, err := h.editData(asEditor(adminRequest(nil, ""), f.mine), ep, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"GuestItems": "FreeGuest", "HostItems": "FreeGuest", "SponsorItems": "FreeSponsor"} {
		if items := data[key].([]pickerItem); len(items) != 1 || items[0].Name != want {
			t.Errorf("%s = %v, want only %s", key, items, want)
		}
	}
}

func TestSponsorOrderDownloadIsScoped(t *testing.T) {
	db := newHandlerTestDB(t)
	dataDir := t.TempDir()
	h := NewSponsorshipHandler(models.NewSponsorshipStore(db), models.NewEpisodeStore(db), dataDir)
	f := newScopeFixture(t, db)
	rel := "sponsorships/" + itoa(f.otherSponsor) + "/order.pdf"
	mustExecH(t, db, `UPDATE sponsorships SET order_file = ? WHERE id = ?`, rel, f.otherSponsor)
	mustWrite(t, filepath.Join(dataDir, "uploads", filepath.FromSlash(rel)))

	get := func(show int64) *httptest.ResponseRecorder {
		req := asEditor(adminRequest(nil, itoa(f.otherSponsor)), show)
		req.Method = http.MethodGet
		rr := httptest.NewRecorder()
		h.DownloadOrder(rr, req)
		return rr
	}
	if rr := get(f.mine); rr.Code != http.StatusNotFound {
		t.Errorf("out of scope: status = %d, want 404", rr.Code)
	}
	rr := get(f.other)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("in scope: status = %d disposition = %q, want 200 attachment", rr.Code, rr.Header().Get("Content-Disposition"))
	}
}

func TestNextNumberIsScoped(t *testing.T) {
	db := newHandlerTestDB(t)
	h := newEpisodeHandler(t, db)
	f := newScopeFixture(t, db)
	mustExecH(t, db, `UPDATE episodes SET episode_number = 7`)

	get := func(showID int64, admin bool) (int, string) {
		req := adminRequest(nil, "")
		if !admin {
			req = asEditor(req, f.mine)
		}
		req.Method = http.MethodGet
		req.URL.RawQuery = "show_id=" + itoa(showID)
		rr := httptest.NewRecorder()
		h.NextNumber(rr, req)
		return rr.Code, rr.Body.String()
	}

	if code, body := get(f.other, false); code != http.StatusForbidden || strings.Contains(body, "7") {
		t.Errorf("editor, other show = %d %q, want 403 without numbers", code, body)
	}
	if code, body := get(f.mine, false); code != http.StatusOK || !strings.Contains(body, "taken: 7") {
		t.Errorf("editor, own show = %d %q, want 200 with 7 taken", code, body)
	}
	if code, _ := get(f.other, true); code != http.StatusOK {
		t.Errorf("admin = %d, want 200", code)
	}
}

// TestUnlinkedVisibleToCreatorOnly goes through create and view: a new guest or
// sponsor belongs to whoever made it until it is linked to a show.
func TestUnlinkedVisibleToCreatorOnly(t *testing.T) {
	loadViews(t)
	db := newHandlerTestDB(t)
	f := newScopeFixture(t, db)
	mustExecH(t, db, `INSERT INTO users (id, email, role) VALUES (3, 'colleague@example.com', 'editor')`)
	guests := NewGuestHandler(models.NewGuestStore(db), t.TempDir())
	sponsors := NewSponsorshipHandler(models.NewSponsorshipStore(db), models.NewEpisodeStore(db), t.TempDir())

	for name, h := range map[string]struct {
		create, show, list http.HandlerFunc
		link               string
	}{
		"guest":   {guests.Create, guests.Show, guests.List, `INSERT INTO episode_guests (episode_id, guest_id) VALUES (?, ?)`},
		"sponsor": {sponsors.Create, sponsors.Show, sponsors.List, `INSERT INTO episode_sponsorships (episode_id, sponsorship_id) VALUES (?, ?)`},
	} {
		req := asEditor(adminFileRequest(t, map[string]string{"name": "New"}, "unused", "x", "x", "id", ""), f.mine)
		rr := httptest.NewRecorder()
		h.create(rr, req)
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("create %s: status = %d", name, rr.Code)
		}
		loc := rr.Header().Get("Location")
		id := loc[strings.LastIndex(loc, "/")+1:]

		// view returns the status of the record's page, and checks that the list
		// agrees with it.
		view := func(user int64, shows ...int64) int {
			t.Helper()
			req := asRoute(adminRequest(nil, id), http.MethodGet)
			if user != 1 {
				ctx := auth.WithUser(req.Context(), &models.User{ID: user, Role: "editor"})
				req = req.WithContext(auth.WithShowIDs(ctx, shows))
			}
			rr := httptest.NewRecorder()
			h.show(rr, req)
			list := httptest.NewRecorder()
			h.list(list, req)
			if listed := strings.Contains(list.Body.String(), `href="`+loc+`"`); listed != (rr.Code == http.StatusOK) {
				t.Errorf("%s, user %d: listed = %v but its page gives %d", name, user, listed, rr.Code)
			}
			return rr.Code
		}
		if own, colleague, admin := view(2, f.mine), view(3, f.mine), view(1); own != 200 || colleague != 404 || admin != 200 {
			t.Errorf("unlinked %s: creator %d, colleague %d, admin %d; want 200 404 200", name, own, colleague, admin)
		}
		mustExecH(t, db, h.link, f.myEp, id)
		if colleague, outsider := view(3, f.mine), view(3, f.other); colleague != 200 || outsider != 404 {
			t.Errorf("linked %s: same show %d, other show %d; want 200 404", name, colleague, outsider)
		}
	}
}

func TestHostPickerItems(t *testing.T) {
	guests := []models.Guest{
		{ID: 1, Name: "Host", IsHost: true},
		{ID: 2, Name: "Former host, linked"},
		{ID: 3, Name: "Guest"},
		{ID: 4, Name: "Host out of scope", IsHost: true},
	}
	items := hostPickerItems(guests, func(id int64) bool { return id != 4 }, []int64{2})
	if len(items) != 2 || items[0].ID != 1 || items[1].ID != 2 {
		t.Errorf("got %v, want the host and the linked former host", items)
	}
}
