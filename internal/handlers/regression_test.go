package handlers

import (
	"bytes"
	"context"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/skaldfm/skald/internal/auth"
	"github.com/skaldfm/skald/internal/models"
	"github.com/skaldfm/skald/internal/views"
)

func loadViews(t *testing.T) {
	t.Helper()
	if err := views.Load(os.DirFS(filepath.Join("..", "..", "templates"))); err != nil {
		t.Fatalf("loading templates: %v", err)
	}
}

// adminFileRequest is an admin multipart POST with one file and a chi route param.
func adminFileRequest(t *testing.T, fields map[string]string, fileField, filename, content, param, value string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile(fileField, filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(param, value)
	ctx := auth.WithUser(req.Context(), &models.User{ID: 1, Role: "admin"})
	return req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
}

func TestAssetsWithSameFilename(t *testing.T) {
	db := newHandlerTestDB(t)
	dataDir := t.TempDir()
	h := NewAssetHandler(models.NewAssetStore(db), models.NewEpisodeStore(db), dataDir)
	show := mustExecH(t, db, `INSERT INTO shows (name) VALUES ('S')`)
	ep := mustExecH(t, db, `INSERT INTO episodes (show_id, title) VALUES (?, 'E')`, show)

	for _, content := range []string{"FIRST", "SECOND"} {
		rr := httptest.NewRecorder()
		h.Upload(rr, adminFileRequest(t, nil, "file", "take.wav", content, "episodeID", itoa(ep)))
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("upload: status = %d", rr.Code)
		}
	}
	download := func(id string) (int, string, string) {
		rr := httptest.NewRecorder()
		req := asRoute(adminRequest(nil, id), http.MethodGet)
		h.Download(rr, req)
		return rr.Code, rr.Body.String(), rr.Header().Get("Content-Disposition")
	}
	del := func(id string) {
		rr := httptest.NewRecorder()
		h.Delete(rr, adminRequest(nil, id))
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("delete %s: status = %d", id, rr.Code)
		}
	}

	if _, body, disp := download("1"); body != "FIRST" || !strings.Contains(disp, "take.wav") {
		t.Errorf("first asset = %q (%s), want FIRST as take.wav", body, disp)
	}
	del("2")
	if code, body, _ := download("1"); code != http.StatusOK || body != "FIRST" {
		t.Errorf("first asset after deleting second = %d %q, want 200 FIRST", code, body)
	}

	// Rows from before stored names were unique: two assets, one file.
	shared := filepath.Join("uploads", itoa(ep), "old.wav")
	mustWrite(t, filepath.Join(dataDir, shared))
	var ids []string
	for range 2 {
		ids = append(ids, itoa(mustExecH(t, db, `INSERT INTO assets (episode_id, filename, filepath) VALUES (?, 'old.wav', ?)`, ep, shared)))
	}
	del(ids[0])
	if code, _, _ := download(ids[1]); code != http.StatusOK {
		t.Errorf("shared file: status = %d after deleting the other asset, want 200", code)
	}
	del(ids[1])
	if _, err := os.Stat(filepath.Join(dataDir, shared)); !os.IsNotExist(err) {
		t.Errorf("shared file should go with its last asset, stat err = %v", err)
	}
}

// asRoute changes the request method, keeping its route params and user.
func asRoute(req *http.Request, method string) *http.Request {
	req.Method = method
	return req
}

func TestRejectedUploadCreatesNothing(t *testing.T) {
	db := newHandlerTestDB(t)
	show := mustExecH(t, db, `INSERT INTO shows (name) VALUES ('S')`)
	guests, sponsors, eps := models.NewGuestStore(db), models.NewSponsorshipStore(db), models.NewEpisodeStore(db)

	for _, tc := range []struct {
		table, field string
		create       http.HandlerFunc
	}{
		{"episodes", "artwork", newEpisodeHandler(t, db).Create},
		{"guests", "image", NewGuestHandler(guests, t.TempDir()).Create},
		{"sponsorships", "order_file", NewSponsorshipHandler(sponsors, eps, t.TempDir()).Create},
	} {
		rr := httptest.NewRecorder()
		fields := map[string]string{"title": "X", "name": "X", "show_id": itoa(show), "status": "idea"}
		tc.create(rr, adminFileRequest(t, fields, tc.field, "bad.exe", "x", "id", ""))
		if n := countH(t, db, `SELECT COUNT(*) FROM `+tc.table); rr.Code != http.StatusBadRequest || n != 0 {
			t.Errorf("%s: status = %d rows = %d, want 400 and none", tc.table, rr.Code, n)
		}
	}
}

// TestTimelineIncludesBoundaryDays checks the first and last day each zoom level
// covers, with the server on either side of UTC.
func TestTimelineIncludesBoundaryDays(t *testing.T) {
	loadViews(t)
	saved := time.Local
	defer func() { time.Local = saved }()

	for _, offset := range []int{-11, 0, 11} {
		time.Local = time.FixedZone("test", offset*3600)
		db := newHandlerTestDB(t)
		eps := models.NewEpisodeStore(db)
		h := NewTimelineHandler(eps, models.NewShowStore(db))
		show := mustExecH(t, db, `INSERT INTO shows (name) VALUES ('S')`)
		add := func(title string, date time.Time) {
			ep, err := eps.Create(show, title, "", "edited")
			if err != nil {
				t.Fatal(err)
			}
			ep.PublishDate = &date
			if err := eps.Update(ep); err != nil {
				t.Fatal(err)
			}
		}
		d := today()
		monday := d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
		add("WEEK-FIRST", monday.AddDate(0, 0, -56))
		add("WEEK-LAST", monday.AddDate(0, 0, 62))
		add("MONTH-FIRST", time.Date(d.Year(), d.Month()-3, 1, 0, 0, 0, 0, time.UTC))
		add("MONTH-LAST", time.Date(d.Year(), d.Month()+4, 0, 0, 0, 0, 0, time.UTC))

		for zoom, titles := range map[string][]string{"week": {"WEEK-FIRST", "WEEK-LAST"}, "month": {"MONTH-FIRST", "MONTH-LAST"}} {
			req := adminRequest(nil, "")
			req.Method, req.URL = http.MethodGet, &url.URL{Path: "/timeline", RawQuery: "zoom=" + zoom}
			rr := httptest.NewRecorder()
			h.Timeline(rr, req)
			for _, title := range titles {
				if !strings.Contains(rr.Body.String(), title) {
					t.Errorf("UTC%+d, %s view: %s is missing", offset, zoom, title)
				}
			}
		}
	}
}

func TestIsUpcoming(t *testing.T) {
	d := today()
	for _, tc := range []struct {
		name   string
		days   int
		status string
		want   bool
	}{
		{"yesterday", -1, "edited", false},
		{"today", 0, "edited", true},
		{"today, already out", 0, "published", false},
		{"tomorrow", 1, "edited", true},
		{"tomorrow, scheduled on the host", 1, "published", true},
	} {
		date := d.AddDate(0, 0, tc.days)
		if got := isUpcoming(models.Episode{PublishDate: &date, Status: tc.status}, d); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if isUpcoming(models.Episode{}, d) {
		t.Error("an episode without a date is not upcoming")
	}
}

func TestProfileUpdate(t *testing.T) {
	loadViews(t)
	db := newHandlerTestDB(t)
	users := models.NewUserStore(db)
	hash, err := auth.HashPassword("password1")
	if err != nil {
		t.Fatal(err)
	}
	var both []*models.User
	for _, email := range []string{"me@example.com", "other@example.com"} {
		u, err := users.Create(email, "", hash, "viewer")
		if err != nil {
			t.Fatal(err)
		}
		both = append(both, u)
	}
	me := both[0]
	sm := scs.New()
	sm.Store = auth.NewSQLiteStore(db)
	sm.IdleTimeout = time.Hour // as in main: sessions are saved on every request
	h := NewAuthHandler(users, models.NewGuestStore(db), sm, false)

	// serve runs a handler behind the session and login middleware, returning the
	// response and the session token the client ends up with.
	serve := func(req *http.Request, token string, next http.HandlerFunc) (*httptest.ResponseRecorder, string) {
		req.AddCookie(&http.Cookie{Name: sm.Cookie.Name, Value: token})
		rr := httptest.NewRecorder()
		sm.LoadAndSave(auth.LoadUser(sm, users)(auth.RequireAuth(next))).ServeHTTP(rr, req)
		for _, c := range rr.Result().Cookies() {
			if c.Name == sm.Cookie.Name {
				token = c.Value
			}
		}
		return rr, token
	}
	login := func(u *models.User) string {
		ctx, err := sm.Load(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		if err := auth.StartSession(ctx, sm, u); err != nil {
			t.Fatal(err)
		}
		token, _, err := sm.Commit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	loggedIn := func(token string) bool {
		rr, _ := serve(httptest.NewRequest(http.MethodGet, "/", nil), token, func(http.ResponseWriter, *http.Request) {})
		return rr.Code == http.StatusOK
	}
	form := func(kv ...string) *http.Request {
		v := url.Values{"email": {"me@example.com"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		req := httptest.NewRequest(http.MethodPost, "/profile", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req
	}
	change := func(from, to string) *http.Request {
		return form("current_password", from, "new_password", to, "confirm_password", to)
	}

	before, elsewhere, stranger := login(me), login(me), login(both[1])

	if rr, _ := serve(form("email", "other@example.com"), before, h.ProfileUpdate); rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("email already in use: status = %d, want 422", rr.Code)
	}
	if rr, _ := serve(form("display_name", "Me"), before, h.ProfileUpdate); rr.Code != http.StatusSeeOther || !loggedIn(elsewhere) {
		t.Errorf("name change: status = %d, want 303 and other sessions kept", rr.Code)
	}

	// Change the password while requests from another session are in progress: they
	// are past the login check, and finish after the change.
	var after string
	inProgress := func(req *http.Request, during func()) *httptest.ResponseRecorder {
		rr, _ := serve(req, elsewhere, func(w http.ResponseWriter, r *http.Request) {
			during()
			h.ProfileUpdate(w, r)
		})
		return rr
	}
	inProgress(form("display_name", "Stale"), func() {
		if err := users.SetRole(me.ID, "editor"); err != nil {
			t.Fatal(err)
		}
		inner := inProgress(change("password1", "attacker1"), func() {
			var rr *httptest.ResponseRecorder
			if rr, after = serve(change("password1", "password2"), before, h.ProfileUpdate); rr.Code != http.StatusSeeOther {
				t.Fatalf("password change: status = %d, want 303", rr.Code)
			}
		})
		if inner.Code != http.StatusUnprocessableEntity {
			t.Errorf("late password change using the old one: status = %d, want 422", inner.Code)
		}
	})

	u, err := users.Get(me.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.CheckPassword(u.PasswordHash, "password2") {
		t.Error("the new password didn't stick")
	}
	if u.Role != "editor" || u.DisplayName != "Stale" {
		t.Errorf("role = %q name = %q; want the new role kept and the name saved", u.Role, u.DisplayName)
	}
	for _, tc := range []struct {
		name, token string
		want        bool
	}{
		{"this browser, new token", after, true},
		{"this browser, old token", before, false},
		{"other session", elsewhere, false},
		{"other user", stranger, true},
	} {
		if got := loggedIn(tc.token); got != tc.want {
			t.Errorf("after password change, %s: logged in = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestReplacingUploadKeepsHardLinks guards what backups rely on: replacing a file
// must not change the hard-linked copy a backup holds of the old one.
func TestReplacingUploadKeepsHardLinks(t *testing.T) {
	dir := t.TempDir()
	save := func(content string) {
		t.Helper()
		req := adminFileRequest(t, nil, "artwork", "a.png", content, "id", "1")
		if _, _, err := saveUpload(req, uploadSpec{Field: "artwork", DataDir: dir, Subdir: "episodes/1", Base: "artwork", Allowed: imageExt}); err != nil {
			t.Fatal(err)
		}
	}
	save("old")
	live, snapshot := filepath.Join(dir, "uploads", "episodes", "1", "artwork.png"), filepath.Join(dir, "snapshot.png")
	if err := os.Link(live, snapshot); err != nil {
		t.Skip("no hard links here:", err)
	}
	save("new")
	for path, want := range map[string]string{live: "new", snapshot: "old"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", filepath.Base(path), got, err, want)
		}
	}
}

// TestPickerFormsWithoutJS submits each form that has tag pickers the way a
// browser without JavaScript would: with the checkboxes as the server rendered
// them. Nothing may be lost, and unticking must still remove.
func TestPickerFormsWithoutJS(t *testing.T) {
	loadViews(t)
	db := newHandlerTestDB(t)
	f := newScopeFixture(t, db)
	guests, shows, eps, users := models.NewGuestStore(db), models.NewShowStore(db), models.NewEpisodeStore(db), models.NewUserStore(db)
	epH := newEpisodeHandler(t, db)
	showH := NewShowHandler(shows, eps, guests, t.TempDir())
	adminH := NewAdminHandler(nil, db, users, guests, shows, nil, t.TempDir())
	mustExecH(t, db, `INSERT INTO episode_guests (episode_id, guest_id, role) VALUES (?, ?, 'guest'), (?, ?, 'host')`, f.myEp, f.freeGuest, f.myEp, f.freeGuest)
	mustExecH(t, db, `INSERT INTO episode_sponsorships (episode_id, sponsorship_id) VALUES (?, ?)`, f.myEp, f.freeSponsor)
	mustExecH(t, db, `INSERT INTO show_hosts (show_id, guest_id) VALUES (?, ?)`, f.mine, f.freeGuest)
	mustExecH(t, db, `INSERT INTO user_shows (user_id, show_id) VALUES (2, ?)`, f.mine)
	// Someone who is no longer flagged as a host stays one where already linked.
	mustExecH(t, db, `UPDATE guests SET is_host = 0 WHERE id = ?`, f.freeGuest)

	ticked := regexp.MustCompile(`<input type="checkbox" name="(\w+_ids)" value="(\d+)" checked>`)
	for _, tc := range []struct {
		name       string
		form, save http.HandlerFunc
		id         int64
		fields     map[string][]string
		count      string
		want       int
	}{
		{"episode", epH.Edit, epH.Update, f.myEp, map[string][]string{"title": {"mine"}, "status": {"idea"}, "show_id": {itoa(f.mine)}},
			`SELECT (SELECT COUNT(*) FROM episode_guests WHERE episode_id = ?1) + (SELECT COUNT(*) FROM episode_sponsorships WHERE episode_id = ?1)`, 3},
		{"show", showH.Edit, showH.Update, f.mine, map[string][]string{"name": {"Mine"}},
			`SELECT COUNT(*) FROM show_hosts WHERE show_id = ?1`, 1},
		{"user access", adminH.UserShowsForm, adminH.UserShowsSave, 2, map[string][]string{},
			`SELECT COUNT(*) FROM user_shows WHERE user_id = ?1`, 1},
	} {
		page := httptest.NewRecorder()
		tc.form(page, asRoute(adminRequest(nil, itoa(tc.id)), http.MethodGet))

		submit := func(fields map[string][]string) int {
			req := adminRequest(fields, itoa(tc.id))
			_ = req.ParseMultipartForm(1 << 20) // done by middleware in the app
			rr := httptest.NewRecorder()
			tc.save(rr, req)
			if rr.Code != http.StatusSeeOther {
				t.Fatalf("%s: save status = %d: %s", tc.name, rr.Code, rr.Body)
			}
			return countH(t, db, tc.count, tc.id)
		}
		withTicked := maps.Clone(tc.fields)
		for _, m := range ticked.FindAllStringSubmatch(page.Body.String(), -1) {
			withTicked[m[1]] = append(withTicked[m[1]], m[2])
		}
		if got := submit(withTicked); got != tc.want {
			t.Errorf("%s: %d links after saving unchanged, want %d", tc.name, got, tc.want)
		}
		if got := submit(tc.fields); got != 0 {
			t.Errorf("%s: %d links after unticking everything, want 0", tc.name, got)
		}
	}
}

// TestFormsKeepInputOnError submits each form with something the server rejects
// and checks that everything typed is still there.
func TestFormsKeepInputOnError(t *testing.T) {
	loadViews(t)
	db := newHandlerTestDB(t)
	f := newScopeFixture(t, db)
	mustExecH(t, db, `UPDATE episodes SET episode_number = 7`)
	ep2 := mustExecH(t, db, `INSERT INTO episodes (show_id, title) VALUES (?, 'second')`, f.mine)
	epH := newEpisodeHandler(t, db)
	showH := NewShowHandler(models.NewShowStore(db), models.NewEpisodeStore(db), models.NewGuestStore(db), t.TempDir())
	spH := NewSponsorshipHandler(models.NewSponsorshipStore(db), models.NewEpisodeStore(db), t.TempDir())

	ticked := func(field string, id int64) string {
		return `name="` + field + `" value="` + itoa(id) + `" checked`
	}
	episode := map[string][]string{
		"title": {"TITLE"}, "show_id": {itoa(f.mine)}, "status": {"edited"}, "episode_number": {"7"},
		"publish_date": {"2027-01-02"}, "description": {"DESC"}, "script": {"SCRIPT"}, "tags": {"TAG"}, "show_notes": {"NOTES"},
		"guest_ids": {itoa(f.freeGuest)}, "host_ids": {itoa(f.adminGuest)}, "sponsorship_ids": {itoa(f.freeSponsor)},
	}
	typed := []string{"already exists", "TITLE", `value="edited" selected`, `value="7"`, `value="2027-01-02"`, "DESC", "SCRIPT", "TAG", "NOTES"}
	sponsor := map[string][]string{
		"name": {" "}, "description": {"DESC"}, "script": {"SCRIPT"}, "cpm": {"12.5"}, "average_listens": {"345"},
		"total_cost": {"678"}, "drop_date": {"2027-01-02"}, "payment_due_date": {"2027-03-04"},
	}
	sponsorTyped := []string{"Name is required", "DESC", "SCRIPT", `value="12.50"`, `value="345"`, `value="678.00"`, `value="2027-01-02"`, `value="2027-03-04"`}

	for _, tc := range []struct {
		name   string
		save   http.HandlerFunc
		id     string
		fields map[string][]string
		want   []string
	}{
		{"new episode", epH.Create, "", episode, typed},
		{"edit episode", epH.Update, itoa(ep2), episode, append(typed,
			ticked("guest_ids", f.freeGuest), ticked("host_ids", f.adminGuest), ticked("sponsorship_ids", f.freeSponsor))},
		{"new sponsorship", spH.Create, "", sponsor, sponsorTyped},
		{"edit sponsorship", spH.Update, itoa(f.freeSponsor), sponsor, sponsorTyped},
		{"edit show", showH.Update, itoa(f.mine), map[string][]string{
			"name": {" "}, "description": {"DESC"}, "website": {"https://w.test"}, "podcast_host": {"PHOST"}, "host_ids": {itoa(f.freeGuest)},
		}, []string{"Name is required", "DESC", "https://w.test", "PHOST", ticked("host_ids", f.freeGuest)}},
	} {
		rr := httptest.NewRecorder()
		tc.save(rr, adminRequest(tc.fields, tc.id))
		if rr.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422", tc.name, rr.Code)
		}
		for _, want := range tc.want {
			if !strings.Contains(rr.Body.String(), want) {
				t.Errorf("%s: %q is gone", tc.name, want)
			}
		}
	}
}

// TestEditFormsRefuseFailedLookups breaks the lookup of current links: showing the
// form with none selected would clear them on the next save.
func TestEditFormsRefuseFailedLookups(t *testing.T) {
	loadViews(t)
	for _, table := range []string{"episode_guests", "episode_sponsorships", "episode_tags", "show_hosts", "user_shows"} {
		db := newHandlerTestDB(t)
		f := newScopeFixture(t, db)
		guests, shows, users := models.NewGuestStore(db), models.NewShowStore(db), models.NewUserStore(db)
		form, id := newEpisodeHandler(t, db).Edit, f.myEp
		switch table {
		case "show_hosts":
			form, id = NewShowHandler(shows, models.NewEpisodeStore(db), guests, t.TempDir()).Edit, f.mine
		case "user_shows":
			form, id = NewAdminHandler(nil, db, users, guests, shows, nil, t.TempDir()).UserShowsForm, 2
		}
		get := func() int {
			rr := httptest.NewRecorder()
			form(rr, asRoute(adminRequest(nil, itoa(id)), http.MethodGet))
			return rr.Code
		}
		if code := get(); code != http.StatusOK {
			t.Fatalf("%s intact: status = %d, want 200", table, code)
		}
		mustExecH(t, db, `DROP TABLE `+table)
		if code := get(); code != http.StatusInternalServerError {
			t.Errorf("%s broken: status = %d, want 500", table, code)
		}
	}
}
