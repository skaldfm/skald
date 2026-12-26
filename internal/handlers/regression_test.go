package handlers

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
	var ids []int64
	for _, email := range []string{"me@example.com", "other@example.com"} {
		u, err := users.Create(email, "", hash, "viewer")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, u.ID)
	}
	sm := scs.New()
	h := NewAuthHandler(users, models.NewGuestStore(db), sm, false)

	login := func(userID int64) string {
		ctx, err := sm.Load(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		sm.Put(ctx, "user_id", userID)
		token, _, err := sm.Commit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	alive := func(token string) bool {
		_, found, err := sm.Store.Find(token)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	current, elsewhere, stranger := login(ids[0]), login(ids[0]), login(ids[1])

	update := func(form url.Values) int {
		user, err := users.Get(ids[0])
		if err != nil {
			t.Fatal(err)
		}
		ctx, err := sm.Load(context.Background(), current)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/profile", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		h.ProfileUpdate(rr, req.WithContext(auth.WithUser(ctx, user)))
		return rr.Code
	}

	if code := update(url.Values{"email": {"other@example.com"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("email already in use: status = %d, want 422", code)
	}
	if code := update(url.Values{"email": {"me@example.com"}, "display_name": {"Me"}}); code != http.StatusSeeOther || !alive(elsewhere) {
		t.Errorf("name change: status = %d, other session alive = %v, want 303 true", code, alive(elsewhere))
	}
	code := update(url.Values{"email": {"me@example.com"}, "current_password": {"password1"},
		"new_password": {"password2"}, "confirm_password": {"password2"}})
	if code != http.StatusSeeOther {
		t.Fatalf("password change: status = %d, want 303", code)
	}
	if !alive(current) || alive(elsewhere) || !alive(stranger) {
		t.Errorf("after password change: current = %v, elsewhere = %v, other user = %v; want true false true",
			alive(current), alive(elsewhere), alive(stranger))
	}
}
