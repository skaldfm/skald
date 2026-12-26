package handlers

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/skaldfm/skald/internal/auth"
	"github.com/skaldfm/skald/internal/models"
	"github.com/skaldfm/skald/internal/views"
)

type ShowHandler struct {
	store        *models.ShowStore
	episodeStore *models.EpisodeStore
	guests       *models.GuestStore
	dataDir      string
}

type seasonGroup struct {
	Season   *int
	Label    string
	Episodes []models.Episode
}

func NewShowHandler(store *models.ShowStore, episodeStore *models.EpisodeStore, guests *models.GuestStore, dataDir string) *ShowHandler {
	return &ShowHandler{store: store, episodeStore: episodeStore, guests: guests, dataDir: dataDir}
}

func (h *ShowHandler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.List)
	r.Get("/new", h.New)
	r.Post("/", h.Create)
	r.Get("/{id}", h.Show)
	r.Get("/{id}/edit", h.Edit)
	r.Post("/{id}", h.Update)
	r.Post("/{id}/delete", h.DeleteConfirm)
	return r
}

func (h *ShowHandler) List(w http.ResponseWriter, r *http.Request) {
	shows, err := accessibleShows(r, h.store)
	if err != nil {
		serverError(w, r, err)
		return
	}

	user := auth.UserFromContext(r.Context())
	data := map[string]any{
		"Shows":   shows,
		"IsAdmin": auth.IsAdmin(user),
	}
	if err := views.Render(w, r, "shows/index.html", data); err != nil {
		serverError(w, r, err)
	}
}

func (h *ShowHandler) New(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if err := views.Render(w, r, "shows/new.html", nil); err != nil {
		serverError(w, r, err)
	}
}

func (h *ShowHandler) Create(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	description := strings.TrimSpace(r.FormValue("description"))
	website := strings.TrimSpace(r.FormValue("website"))
	podcastHost := strings.TrimSpace(r.FormValue("podcast_host"))
	color := r.FormValue("color")

	if name == "" {
		data := map[string]any{
			"Error":       "Name is required",
			"Name":        name,
			"Description": description,
			"Website":     website,
			"PodcastHost": podcastHost,
			"Color":       color,
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = views.Render(w, r, "shows/new.html", data)
		return
	}

	show, err := h.store.Create(&models.Show{
		Name:        name,
		Description: description,
		Website:     website,
		PodcastHost: podcastHost,
		Color:       color,
	})
	if err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/shows/"+strconv.FormatInt(show.ID, 10), http.StatusSeeOther)
}

func (h *ShowHandler) Show(w http.ResponseWriter, r *http.Request) {
	show, err := h.getShow(w, r)
	if show == nil || err != nil {
		return
	}
	if !requireShowAccess(w, r, show.ID) {
		return
	}

	user := auth.UserFromContext(r.Context())
	episodes, err := h.episodeStore.List(models.EpisodeFilter{ShowID: show.ID})
	if err != nil {
		serverError(w, r, err)
		return
	}

	groups := groupBySeason(episodes)

	// Compute stats for the show header
	statusCounts := make(map[string]int)
	publishedCount := 0
	var nextEpisode *models.Episode
	day := today()
	for i, ep := range episodes {
		statusCounts[ep.Status]++
		if ep.Status == "published" {
			publishedCount++
		}
		if isUpcoming(ep, day) {
			if nextEpisode == nil || ep.PublishDate.Before(*nextEpisode.PublishDate) {
				nextEpisode = &episodes[i]
			}
		}
	}

	// Build ordered status segments for the pipeline bar
	type statusSegment struct {
		Status  string
		Count   int
		Percent float64
	}
	var segments []statusSegment
	total := len(episodes)
	for _, s := range models.Statuses {
		if c := statusCounts[s]; c > 0 {
			segments = append(segments, statusSegment{
				Status:  s,
				Count:   c,
				Percent: float64(c) / float64(total) * 100,
			})
		}
	}

	hosts, _ := h.guests.HostsForShow(show.ID)

	data := map[string]any{
		"Show":           show,
		"Hosts":          hosts,
		"SeasonGroups":   groups,
		"HasEpisodes":    len(episodes) > 0,
		"TotalEpisodes":  total,
		"PublishedCount": publishedCount,
		"NextEpisode":    nextEpisode,
		"Segments":       segments,
		"CanEdit":        auth.CanEdit(user),
	}
	if err := views.Render(w, r, "shows/show.html", data); err != nil {
		serverError(w, r, err)
	}
}

func (h *ShowHandler) Edit(w http.ResponseWriter, r *http.Request) {
	show, err := h.getShow(w, r)
	if show == nil || err != nil {
		return
	}
	if !requireShowEdit(w, r, show.ID) {
		return
	}

	data, err := h.editData(r, show, nil, "")
	if err != nil {
		serverError(w, r, err)
		return
	}
	if err := views.Render(w, r, "shows/edit.html", data); err != nil {
		serverError(w, r, err)
	}
}

// editData is the edit form for show. hostIDs is what was submitted, when showing
// the form again with an error; nil loads what is saved. As in the episode form,
// ignoring a failed lookup would lead to the hosts being cleared.
func (h *ShowHandler) editData(r *http.Request, show *models.Show, hostIDs []int64, errMsg string) (map[string]any, error) {
	allowed, err := accessCheck(r, h.guests.AccessibleIDs)
	if err != nil {
		return nil, err
	}
	guests, err := h.guests.List()
	if err != nil {
		return nil, err
	}
	savedHostIDs, err := h.guests.HostIDsForShow(show.ID)
	if err != nil {
		return nil, err
	}
	if hostIDs == nil {
		hostIDs = savedHostIDs
	}

	data := map[string]any{
		"Show":          show,
		"HostItems":     hostPickerItems(guests, allowed, savedHostIDs),
		"LinkedHostIDs": hostIDs,
		"IsAdmin":       auth.IsAdmin(auth.UserFromContext(r.Context())),
	}
	if errMsg != "" {
		data["Error"] = errMsg
	}
	return data, nil
}

func (h *ShowHandler) Update(w http.ResponseWriter, r *http.Request) {
	show, err := h.getShow(w, r)
	if show == nil || err != nil {
		return
	}
	if !requireShowEdit(w, r, show.ID) {
		return
	}

	// Parse multipart form (10 MB max for artwork)
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		http.Error(w, "Form too large", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	description := strings.TrimSpace(r.FormValue("description"))
	website := strings.TrimSpace(r.FormValue("website"))
	podcastHost := strings.TrimSpace(r.FormValue("podcast_host"))
	color := r.FormValue("color")

	hostIDs := parseIDs(r.Form["host_ids"])

	if name == "" {
		show.Description = description
		show.Website = website
		show.PodcastHost = podcastHost
		show.Color = color
		data, err := h.editData(r, show, hostIDs, "Name is required")
		if err != nil {
			serverError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = views.Render(w, r, "shows/edit.html", data)
		return
	}

	if !requireLinkable(w, r, h.guests.AccessibleIDs, hostIDs) {
		return
	}

	// Handle artwork upload
	artwork := show.Artwork
	relPath, uploaded, upErr := saveUpload(r, uploadSpec{
		Field: "artwork", DataDir: h.dataDir,
		Subdir: path.Join("shows", strconv.FormatInt(show.ID, 10)),
		Base:   "artwork", OldPath: show.Artwork, Allowed: imageExt,
	})
	if errors.Is(upErr, errBadUploadType) {
		http.Error(w, "Unsupported image format", http.StatusBadRequest)
		return
	}
	if upErr != nil {
		serverError(w, r, upErr)
		return
	}
	if uploaded {
		artwork = relPath
	}

	// Handle artwork removal
	if r.FormValue("remove_artwork") == "1" {
		if show.Artwork != "" {
			os.Remove(filepath.Join(h.dataDir, "uploads", show.Artwork))
		}
		artwork = ""
	}

	show.Name = name
	show.Description = description
	show.Artwork = artwork
	show.Website = website
	show.PodcastHost = podcastHost
	show.Color = color
	if err := h.store.Update(show); err != nil {
		serverError(w, r, err)
		return
	}

	// Save hosts
	if err := h.guests.SetShowHosts(show.ID, hostIDs); err != nil {
		serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/shows/"+strconv.FormatInt(show.ID, 10), http.StatusSeeOther)
}

func (h *ShowHandler) DeleteConfirm(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	show, err := h.getShow(w, r)
	if show == nil || err != nil {
		return
	}

	// Enumerate episodes before the delete: they cascade away with the show (FK
	// ON DELETE CASCADE), so this is the last chance to learn their IDs and clean
	// up their upload directories.
	episodes, _ := h.episodeStore.List(models.EpisodeFilter{ShowID: show.ID})

	if err := h.store.Delete(show.ID); err != nil {
		serverError(w, r, err)
		return
	}
	for _, ep := range episodes {
		removeEpisodeUploads(h.dataDir, ep.ID)
	}
	removeShowUploads(h.dataDir, show.ID)

	http.Redirect(w, r, "/shows", http.StatusSeeOther)
}

func (h *ShowHandler) getShow(w http.ResponseWriter, r *http.Request) (*models.Show, error) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return nil, err
	}

	show, err := h.store.Get(id)
	if err != nil {
		serverError(w, r, err)
		return nil, err
	}
	if show == nil {
		http.NotFound(w, r)
		return nil, nil
	}

	return show, nil
}

func groupBySeason(episodes []models.Episode) []seasonGroup {
	if len(episodes) == 0 {
		return nil
	}

	// Check if any episode has a season number
	hasSeasons := false
	for _, ep := range episodes {
		if ep.SeasonNumber != nil {
			hasSeasons = true
			break
		}
	}

	// No seasons at all — return a single group with no label
	if !hasSeasons {
		sorted := make([]models.Episode, len(episodes))
		copy(sorted, episodes)
		sort.Slice(sorted, func(i, j int) bool {
			ei, ej := sorted[i].EpisodeNumber, sorted[j].EpisodeNumber
			if ei != nil && ej != nil {
				return *ei < *ej
			}
			if ei != nil {
				return true
			}
			if ej != nil {
				return false
			}
			return sorted[i].Title < sorted[j].Title
		})
		return []seasonGroup{{Label: "", Episodes: sorted}}
	}

	// Group by season number
	grouped := map[int][]models.Episode{} // keyed by season number
	var unassigned []models.Episode
	seasonsSeen := map[int]bool{}

	for _, ep := range episodes {
		if ep.SeasonNumber != nil {
			s := *ep.SeasonNumber
			grouped[s] = append(grouped[s], ep)
			seasonsSeen[s] = true
		} else {
			unassigned = append(unassigned, ep)
		}
	}

	// Sort season numbers
	seasons := make([]int, 0, len(seasonsSeen))
	for s := range seasonsSeen {
		seasons = append(seasons, s)
	}
	sort.Ints(seasons)

	sortEpisodes := func(eps []models.Episode) {
		sort.Slice(eps, func(i, j int) bool {
			ei, ej := eps[i].EpisodeNumber, eps[j].EpisodeNumber
			if ei != nil && ej != nil {
				return *ei < *ej
			}
			if ei != nil {
				return true
			}
			if ej != nil {
				return false
			}
			return eps[i].Title < eps[j].Title
		})
	}

	var groups []seasonGroup
	for _, s := range seasons {
		eps := grouped[s]
		sortEpisodes(eps)
		sVal := s
		groups = append(groups, seasonGroup{
			Season:   &sVal,
			Label:    "Season " + strconv.Itoa(s),
			Episodes: eps,
		})
	}

	if len(unassigned) > 0 {
		sortEpisodes(unassigned)
		groups = append(groups, seasonGroup{
			Label:    "Unassigned",
			Episodes: unassigned,
		})
	}

	return groups
}
