package handlers

import (
	"net/http"
	"slices"

	"github.com/skaldfm/skald/internal/auth"
	"github.com/skaldfm/skald/internal/models"
)

// accessibleShows returns shows filtered by user access (admin gets all).
func accessibleShows(r *http.Request, showStore *models.ShowStore) ([]models.Show, error) {
	ids := auth.AccessibleShowIDs(r.Context())
	if ids == nil {
		return showStore.List()
	}
	return showStore.ListByIDs(ids)
}

// scopeEpisodeFilter adds ShowIDs restriction for non-admins.
func scopeEpisodeFilter(r *http.Request, filter models.EpisodeFilter) models.EpisodeFilter {
	ids := auth.AccessibleShowIDs(r.Context())
	if ids != nil {
		filter.ShowIDs = ids
	}
	return filter
}

// requireShowAccess writes 403 and returns false if user can't view the show.
func requireShowAccess(w http.ResponseWriter, r *http.Request, showID int64) bool {
	if !auth.CanAccessShow(r.Context(), showID) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// requireShowEdit writes 403 and returns false if user can't edit the show.
func requireShowEdit(w http.ResponseWriter, r *http.Request, showID int64) bool {
	user := auth.UserFromContext(r.Context())
	if !auth.CanEdit(user) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return false
	}
	if !auth.CanAccessShow(r.Context(), showID) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// accessCheck returns a predicate for which IDs the user may see and link. list
// is a store's AccessibleIDs method; admins skip it and may use everything.
//
// Linking a guest or sponsorship to an episode is what grants a show's users
// access to it, so both the pickers and the submitted IDs must be checked —
// otherwise linking someone else's record is a way to gain access to it.
func accessCheck(r *http.Request, list func(int64, []int64) (map[int64]bool, error)) (func(int64) bool, error) {
	showIDs := auth.AccessibleShowIDs(r.Context())
	if showIDs == nil {
		return func(int64) bool { return true }, nil
	}
	allowed, err := list(auth.UserFromContext(r.Context()).ID, showIDs)
	if err != nil {
		return nil, err
	}
	return func(id int64) bool { return allowed[id] }, nil
}

// accessibleGuests returns the guests the user may see (admin gets all).
func accessibleGuests(r *http.Request, store *models.GuestStore) ([]models.Guest, error) {
	allowed, err := accessCheck(r, store.AccessibleIDs)
	if err != nil {
		return nil, err
	}
	guests, err := store.List()
	return slices.DeleteFunc(guests, func(g models.Guest) bool { return !allowed(g.ID) }), err
}

// accessibleSponsorships returns the sponsorships the user may see (admin gets all).
func accessibleSponsorships(r *http.Request, store *models.SponsorshipStore) ([]models.Sponsorship, error) {
	allowed, err := accessCheck(r, store.AccessibleIDs)
	if err != nil {
		return nil, err
	}
	sponsorships, err := store.List()
	return slices.DeleteFunc(sponsorships, func(sp models.Sponsorship) bool { return !allowed(sp.ID) }), err
}

// requireLinkable writes an error and returns false unless the user may link
// every one of ids.
func requireLinkable(w http.ResponseWriter, r *http.Request, list func(int64, []int64) (map[int64]bool, error), ids []int64) bool {
	allowed, err := accessCheck(r, list)
	if err != nil {
		serverError(w, r, err)
		return false
	}
	for _, id := range ids {
		if !allowed(id) {
			http.Error(w, "Forbidden: a selected person or sponsor belongs to a show you can't access", http.StatusForbidden)
			return false
		}
	}
	return true
}

// guestPickerItems converts guests to picker entries, keeping only allowed ones.
func guestPickerItems(guests []models.Guest, allowed func(int64) bool) []pickerItem {
	items := make([]pickerItem, 0, len(guests))
	for _, g := range guests {
		if allowed(g.ID) {
			items = append(items, pickerItem{ID: g.ID, Name: g.Name})
		}
	}
	return items
}

// hostPickerItems is guestPickerItems for hosts: people flagged as hosts, plus any
// already linked. Leaving those out would drop them on the next save.
func hostPickerItems(guests []models.Guest, allowed func(int64) bool, linked []int64) []pickerItem {
	var hosts []models.Guest
	for _, g := range guests {
		if g.IsHost || slices.Contains(linked, g.ID) {
			hosts = append(hosts, g)
		}
	}
	return guestPickerItems(hosts, allowed)
}
