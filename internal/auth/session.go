package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/alexedwards/scs/v2"
	"github.com/skaldfm/skald/internal/models"
)

const (
	sessionUserKey     = "user_id"
	sessionPasswordKey = "password_id"
)

// StartSession logs the user in on the current session under a new token. The
// session is tied to the user's current password: LoadUser refuses it once the
// password changes. Deleting old sessions instead isn't enough, because a request
// already in progress saves its session again when it finishes.
func StartSession(ctx context.Context, sm *scs.SessionManager, user *models.User) error {
	// A new token prevents session fixation, and cuts off copies of the old one.
	if err := sm.RenewToken(ctx); err != nil {
		return err
	}
	sm.Put(ctx, sessionUserKey, user.ID)
	sm.Put(ctx, sessionPasswordKey, passwordID(user))
	return nil
}

// passwordID identifies the user's current password without exposing its hash.
// The hash is salted, so it differs even if the same password is set again.
func passwordID(user *models.User) string {
	sum := sha256.Sum256([]byte(user.PasswordHash))
	return hex.EncodeToString(sum[:])
}
