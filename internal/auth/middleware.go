package auth

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/alexedwards/scs/v2"
	"github.com/skaldfm/skald/internal/models"
)

// LoadUser is middleware that loads the current user from the session into the
// request context. It also enforces the first-run setup redirect.
// For non-admin users, it also loads their accessible show IDs.
func LoadUser(sm *scs.SessionManager, users *models.UserStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Check if setup is needed (no users exist)
			hasUser, err := users.HasAnyUser()
			if err == nil && !hasUser {
				path := r.URL.Path
				if !strings.HasPrefix(path, "/auth/") && !strings.HasPrefix(path, "/static/") && path != "/health" {
					http.Redirect(w, r, "/auth/setup", http.StatusFound)
					return
				}
			}

			// Load user from session
			userID := sm.GetInt64(r.Context(), sessionUserKey)
			if userID > 0 {
				user, err := users.Get(userID)
				if err == nil && user != nil && sm.GetString(r.Context(), sessionPasswordKey) != passwordID(user) {
					// Logged in before the password changed
					if err := sm.Destroy(r.Context()); err != nil {
						slog.Error("ending outdated session", "user_id", user.ID, "err", err)
					}
					user = nil
				}
				if err == nil && user != nil {
					ctx := WithUser(r.Context(), user)
					// For non-admins, load accessible show IDs
					if !IsAdmin(user) {
						showIDs, err := users.ShowIDsForUser(user.ID)
						if err != nil {
							// Must not continue: missing show IDs mean "all shows".
							slog.Error("loading show access", "user_id", user.ID, "err", err)
							http.Error(w, "Internal server error", http.StatusInternalServerError)
							return
						}
						if showIDs == nil {
							showIDs = []int64{} // empty, not nil — means "no shows"
						}
						ctx = WithShowIDs(ctx, showIDs)
					}
					r = r.WithContext(ctx)
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireAuth redirects to the login page if no user is in the context.
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFromContext(r.Context()) == nil {
			http.Redirect(w, r, "/auth/login", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireEditor returns 403 if the current user is not an admin or editor.
func RequireEditor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if !CanEdit(user) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin returns 403 if the current user is not an admin.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if user == nil || user.Role != "admin" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
