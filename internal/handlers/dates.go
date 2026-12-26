package handlers

import (
	"time"

	"github.com/skaldfm/skald/internal/models"
)

// today returns the server's current calendar date as midnight UTC, which is how
// publish dates are stored. Comparing them against local-time instants instead
// puts episodes on the wrong side of a day boundary.
func today() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// isUpcoming reports whether an episode is due on or after day, leaving out one
// due that day that has already been published.
func isUpcoming(ep models.Episode, day time.Time) bool {
	if ep.PublishDate == nil || ep.PublishDate.Before(day) {
		return false
	}
	return ep.PublishDate.After(day) || ep.Status != "published"
}
