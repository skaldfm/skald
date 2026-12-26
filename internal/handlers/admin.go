package handlers

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/skaldfm/skald/internal/auth"
	"github.com/skaldfm/skald/internal/backup"
	"github.com/skaldfm/skald/internal/models"
	"github.com/skaldfm/skald/internal/views"
)

type AdminHandler struct {
	backups  *backup.Manager
	db       *sql.DB
	users    *models.UserStore
	guests   *models.GuestStore
	shows    *models.ShowStore
	settings *models.SiteSettingsStore
	dataDir  string
}

func NewAdminHandler(backups *backup.Manager, db *sql.DB, users *models.UserStore, guests *models.GuestStore, shows *models.ShowStore, settings *models.SiteSettingsStore, dataDir string) *AdminHandler {
	return &AdminHandler{backups: backups, db: db, users: users, guests: guests, shows: shows, settings: settings, dataDir: dataDir}
}

func (h *AdminHandler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", http.RedirectHandler("/admin/users", http.StatusSeeOther).ServeHTTP)
	r.Get("/backups", h.Backups)
	r.Post("/backups", h.CreateBackup)
	r.Get("/backups/{name}", h.DownloadBackup)
	r.Post("/backups/restore", h.RestoreBackup)
	r.Get("/users", h.Users)
	r.Post("/users", h.CreateUser)
	r.Post("/users/{id}/role", h.SetRole)
	r.Get("/users/{id}/shows", h.UserShowsForm)
	r.Post("/users/{id}/shows", h.UserShowsSave)
	r.Post("/users/{id}/delete", h.DeleteUser)
	r.Get("/settings", h.Settings)
	r.Post("/settings", h.UpdateSettings)
	r.Post("/settings/remove", h.RemoveLogo)
	return r
}

func (h *AdminHandler) Backups(w http.ResponseWriter, r *http.Request) {
	backups, err := h.backups.List()
	if err != nil {
		serverError(w, r, err)
		return
	}

	data := map[string]any{
		"Backups":   backups,
		"ActiveTab": "backups",
	}
	if err := views.Render(w, r, "admin/backups.html", data); err != nil {
		serverError(w, r, err)
	}
}

func (h *AdminHandler) CreateBackup(w http.ResponseWriter, r *http.Request) {
	if _, err := h.backups.Create("manual"); err != nil {
		serverError(w, r, err)
		return
	}
	_ = h.backups.Prune()
	http.Redirect(w, r, "/admin/backups", http.StatusSeeOther)
}

func (h *AdminHandler) DownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	// Sanitize to prevent path traversal
	name = filepath.Base(name)
	if !strings.HasSuffix(name, ".db") {
		// Uploads snapshots sit next to the backups; don't list their contents.
		http.NotFound(w, r)
		return
	}
	path := h.backups.FilePath(name)

	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	http.ServeFile(w, r, path)
}

func (h *AdminHandler) RestoreBackup(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	if name == "" {
		http.Error(w, "Backup name is required", http.StatusBadRequest)
		return
	}

	restart, err := h.backups.Restore(name, func() {
		// Meta refresh rather than a script, which the CSP would block.
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="3;url=/admin/backups"><title>Restoring...</title><link rel="stylesheet" href="/static/css/style.css"></head>
<body class="bg-gray-900 text-gray-100 flex items-center justify-center min-h-screen">
<div class="text-center"><h1 class="text-2xl font-bold mb-4">Restoring Database</h1>
<p class="text-gray-400">The application is restarting. Please wait...</p>
</div></body></html>`))
	})
	if err != nil {
		slog.Error("restore failed", "err", err)
		if !restart {
			// DB was never closed; the app is still healthy, just report failure.
			http.Error(w, "Restore failed. Check the server logs for details.", http.StatusInternalServerError)
			return
		}
	}

	// The DB is closed, so exit and let the supervisor restart us: against the
	// restored database, or the intact original (exiting non-zero) if the swap
	// failed. The delay lets the response above reach the browser.
	code := 0
	if err != nil {
		code = 1
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		os.Exit(code)
	}()
}

func (h *AdminHandler) Users(w http.ResponseWriter, r *http.Request) {
	users, err := h.users.List()
	if err != nil {
		serverError(w, r, err)
		return
	}

	// Load show assignments for all users in one query (avoids a per-user N+1).
	userShows, err := h.users.AllUserShows()
	if err != nil {
		serverError(w, r, err)
		return
	}
	allShows, _ := h.shows.List()
	showNames := make(map[int64]string)
	for _, s := range allShows {
		showNames[s.ID] = s.Name
	}

	data := map[string]any{
		"Users":     users,
		"UserShows": userShows,
		"ShowNames": showNames,
		"ActiveTab": "users",
	}
	if err := views.Render(w, r, "admin/users.html", data); err != nil {
		serverError(w, r, err)
	}
}

func (h *AdminHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.FormValue("email"))
	displayName := strings.TrimSpace(r.FormValue("display_name"))
	password := r.FormValue("password")
	role := r.FormValue("role")

	if email == "" || password == "" {
		http.Error(w, "Email and password are required", http.StatusBadRequest)
		return
	}
	if msg := passwordProblem(password); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	if role != "admin" && role != "editor" {
		role = "viewer"
	}

	existing, _ := h.users.GetByEmail(email)
	if existing != nil {
		http.Error(w, "A user with that email already exists", http.StatusConflict)
		return
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		serverError(w, r, err)
		return
	}

	user, err := h.users.Create(email, displayName, hash, role)
	if err != nil {
		serverError(w, r, err)
		return
	}

	_, _ = h.guests.Create(&models.Guest{
		Name:  displayName,
		Email: email,
	}, user.ID) // their own entry, so they can see it too

	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (h *AdminHandler) SetRole(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid user ID", http.StatusBadRequest)
		return
	}

	current := auth.UserFromContext(r.Context())
	if current.ID == id {
		http.Error(w, "Cannot change your own role", http.StatusBadRequest)
		return
	}

	user, err := h.users.Get(id)
	if err != nil || user == nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}

	role := r.FormValue("role")
	if role != "admin" && role != "editor" && role != "viewer" {
		http.Error(w, "Invalid role", http.StatusBadRequest)
		return
	}

	if err := h.users.SetRole(id, role); err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (h *AdminHandler) UserShowsForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid user ID", http.StatusBadRequest)
		return
	}

	user, err := h.users.Get(id)
	if err != nil || user == nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}

	allShows, err := h.shows.List()
	if err != nil {
		serverError(w, r, err)
		return
	}

	assignedIDs, err := h.users.ShowIDsForUser(id)
	if err != nil {
		// Showing none as assigned would clear them on the next save
		serverError(w, r, err)
		return
	}
	showItems := make([]pickerItem, len(allShows))
	for i, s := range allShows {
		showItems[i] = pickerItem{ID: s.ID, Name: s.Name}
	}

	data := map[string]any{
		"User":        user,
		"ShowItems":   showItems,
		"AssignedIDs": assignedIDs,
		"ActiveTab":   "users",
	}
	if err := views.Render(w, r, "admin/user_shows.html", data); err != nil {
		serverError(w, r, err)
	}
}

func (h *AdminHandler) UserShowsSave(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid user ID", http.StatusBadRequest)
		return
	}

	user, err := h.users.Get(id)
	if err != nil || user == nil {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}

	var showIDs []int64
	for _, s := range r.Form["show_ids"] {
		if sid, err := strconv.ParseInt(s, 10, 64); err == nil {
			showIDs = append(showIDs, sid)
		}
	}

	if err := h.users.SetUserShows(id, showIDs); err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (h *AdminHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid user ID", http.StatusBadRequest)
		return
	}

	current := auth.UserFromContext(r.Context())
	if current.ID == id {
		http.Error(w, "Cannot delete yourself", http.StatusBadRequest)
		return
	}

	if err := h.users.Delete(id); err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (h *AdminHandler) Settings(w http.ResponseWriter, r *http.Request) {
	ss, err := h.settings.Get()
	if err != nil {
		serverError(w, r, err)
		return
	}

	data := map[string]any{
		"ActiveTab":     "settings",
		"HasCustomLogo": ss.LogoPath != "",
	}
	if err := views.Render(w, r, "admin/settings.html", data); err != nil {
		serverError(w, r, err)
	}
}

func (h *AdminHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		http.Error(w, "File too large", http.StatusBadRequest)
		return
	}

	oldLogo := ""
	if ss, _ := h.settings.Get(); ss != nil {
		oldLogo = ss.LogoPath
	}

	relPath, uploaded, err := saveUpload(r, uploadSpec{
		Field: "logo", DataDir: h.dataDir,
		Subdir: "site", Base: "logo", OldPath: oldLogo, Allowed: imageExt,
	})
	if errors.Is(err, errBadUploadType) {
		http.Error(w, "Unsupported image format", http.StatusBadRequest)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !uploaded {
		// No file submitted — nothing to change.
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}

	if err := h.settings.Update(relPath); err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

func (h *AdminHandler) RemoveLogo(w http.ResponseWriter, r *http.Request) {
	ss, err := h.settings.Get()
	if err != nil {
		serverError(w, r, err)
		return
	}

	if ss.LogoPath != "" {
		oldFile := filepath.Join(h.dataDir, "uploads", ss.LogoPath)
		_ = os.Remove(oldFile)
	}

	if err := h.settings.Update(""); err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}
