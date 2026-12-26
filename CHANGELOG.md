# Changelog

All notable changes to Skald will be documented in this file.

## [0.5.2] - 2026-12-26

### Fixed
- **Forms keep what you typed when they come back with an error.** A taken episode number cleared the script, show notes, tags and dates of a new episode, and undid tag, host, guest and sponsor changes on an existing one. Sponsorship and show forms lost fields too. Chosen files still have to be picked again.
- If loading the current hosts, guests, sponsors or show access fails, the edit page now shows an error. It showed none selected, so saving would have cleared them.

### Changed
- Updated chi to 5.5.0. Skald did not use the function affected by CVE-2026-114437.

## [0.5.1] - 2026-12-26

### Fixed
- **Saving a form without JavaScript no longer clears its links.** Episodes lost their hosts, guests and sponsors, shows their hosts, and users their show access, also when the picker script failed to load. The pickers now fall back to checkboxes.
- Turning off someone's host flag no longer removes them as host from an episode or show the next time it is saved.

## [0.5.0] - 2026-12-26

Everyone has to log in again once after upgrading. People and sponsors not linked to any show become visible to admins only, until they are linked.

### Added
- **Backups include uploaded files.** Each backup snapshots `data/uploads/` using hard links, and restoring brings back the database and files together. Backups made before this version still restore the database only.

### Security
- **People and sponsors that aren't linked to a show are now visible only to whoever created them, and admins.** Any logged-in user could open them by ID, and editors could change or delete them. Existing unlinked ones have no recorded creator, so only admins see them until they are linked (migration 018).
- Changing your password now reliably ends every other session. A request already in progress could bring one back, and a copied cookie from the browser you made the change in kept working.
- Saving a profile while an admin changes that user's role no longer restores the old role.

### Fixed
- The People and Sponsors lists, and the dashboard's guest count, include the unlinked ones you created.

## [0.4.2] - 2026-12-26

Upgrading is recommended, especially if you have users limited to certain shows. Migration 017 runs on first start, after the usual automatic backup.

### Security
- **Editors can no longer gain access to other shows' guests and sponsors** by linking them to their own episode or show. Pickers only offer people and sponsors from the user's shows, plus ones not linked anywhere yet.
- **Sponsor order documents and episode assets are limited to their show's users** — they could be fetched by path under `/uploads/` by anyone logged in.
- A failed show-access lookup now refuses the request instead of listing every show.
- The next-episode-number hint no longer reveals episode numbers from shows you can't access.
- Changing your password now logs out your other sessions.

### Fixed
- **Uploading an asset with an existing filename no longer overwrites the first one.** Deleting one of two older assets that share a file keeps the file for the other.
- A successful restore shows a restarting page instead of "Internal Server Error".
- The timeline no longer drops episodes on the first or last day it covers when the server isn't on UTC.
- Upcoming schedules include episodes due today.
- One person can be both guest and host of an episode (migration 017).
- A rejected image or document no longer leaves a half-created episode, person or sponsorship behind.
- Changing your profile email to one already in use shows an error instead of a 500.
- The prompter keeps the screen on while scrolling (needs HTTPS or localhost).

### Documentation
- `SKALD_SECURE_COOKIES` is now in the README and compose file: plain-HTTP installs need it set to `false`.

## [0.4.1] - 2026-12-26

Security and data-safety release. Upgrading from v0.4.0 is strongly recommended.

### Security
- **Unauthenticated upload traversal fixed** — `/uploads/site/` could be escaped to read private uploads without logging in. Affects v0.4.0; upgrade.
- **Temp-file disk exhaustion fixed** — uploads over 32 MB left their temp file behind permanently, including for requests that weren't logged in. Bodies from clients that aren't logged in are now capped at 1 MB.
- Built with Go 1.27.5 (was 1.25.0) and Alpine 3.24 (was 3.20, end of life).

### Fixed
- Restoring the oldest backup at full retention no longer deletes that backup and fails.
- A migration that keeps failing under a restart policy no longer evicts the backup history.
- Restarting repeatedly no longer fills the retention window with fresh boot-time backups.
- Guest images can be removed again, and a rejected episode edit no longer deletes the existing artwork file.
- Oversized uploads are rejected with 413 instead of a misleading CSRF error.

## [0.4.0] - 2026-07-07

Security-hardening and quality release from a deep code review (see `docs/code-review-2026-07.md`).

### Security
- **Content-Security-Policy** — per-request nonce; all inline scripts nonce'd and every inline event handler removed in favour of delegated listeners. `script-src 'self' 'nonce-…'` (no `unsafe-inline`).
- **Stored-XSS via uploads fixed** — all user uploads are served with `Content-Disposition: attachment` so an uploaded `.html`/`.svg` can't execute on the app origin; upload file-type allowlists; `X-Content-Type-Options: nosniff`.
- **Access-control (IDOR) fixes** — asset download, episode reassignment, and guest/sponsor detail are now show-scoped; out-of-scope entities return 404.
- **Login rate-limiting** — per-IP failure throttle; `X-Forwarded-For`/`X-Real-IP` only trusted when `SKALD_TRUST_PROXY=true`.
- **Setup wizard fails closed** on a database error (no accidental second admin on a populated instance).
- **Secure by default** — `SKALD_SECURE_COOKIES` (default true), CSRF hardening, security headers (HSTS/X-Frame-Options/Referrer-Policy), idle session timeout, password length bounds, timing-equalized login.
- Optional `SKALD_METRICS_TOKEN` to require a bearer token on `/metrics`.

### Added
- **Kanban keyboard/touch move** — each card has an accessible "move to stage" select alongside drag-and-drop.
- Structured logging (`log/slog`) with `SKALD_LOG_LEVEL` / `SKALD_LOG_FORMAT`.
- Prometheus `/metrics` endpoint (uptime, request counts, last-backup age).
- Graceful shutdown with server timeouts; `/health` pings the DB; container `HEALTHCHECK`.
- Configurable upload cap (`SKALD_MAX_UPLOAD_MB`); backup interval/retention config.

### Fixed
- Episode/show deletion now removes the associated upload files from disk (was leaking orphans).
- Transactional episode save — the row and all its tag/guest/host/sponsor links commit atomically.
- Backups run `integrity_check`; restore prunes its pre-restore safety backups and restarts safely on failure.
- Internal error text no longer leaked to browsers (generic 500s).
- Prompter and kanban/calendar/timeline tablet, markdown, and progressive-enhancement fixes; a11y (aria-labels, `<noscript>` fallbacks, rune-safe avatar initials).
- Correctness: episode-number NULL-season uniqueness, data-dir-relative asset paths, ignored `Atoi`/query errors, hot-path caching, reverse-lookup indexes, admin N+1.

### Changed
- Release binaries embed templates/migrations/static and run standalone; Docker/release builds are gated on lint+test+build and use a pinned CSS build.
- Removed dead `SKALD_SECRET_KEY` config; `SKALD_DB_TYPE=postgres` now fails fast instead of silently opening SQLite.

## [0.3.0] - 2026-03-01

### Added
- **Show colors** — assign a color to each show from an 8-color palette; episodes on calendar and timeline views are tinted by their show's color for easy visual distinction
- **Show website** — URL field on shows, displayed as a clickable link on the show detail page
- **Show podcast host** — freetext field for the hosting platform (e.g. Buzzsprout, Libsyn), shown on the detail page
- **Collapsible kanban columns** — click column headers to collapse/expand pipeline stages; state persisted in localStorage

### Fixed
- Status pipeline highlight bar on show detail page now follows correctly after HTMX status changes

## [0.2.0] - 2026-03-01

### Added
- **Backup restore** — restore from any backup directly in the admin UI; validates backup integrity, creates a safety "pre-restore" backup, atomically replaces the database, and restarts the application
- **Episode number hints** — new episode form auto-suggests the next available episode number when selecting a show or season, with a hint showing which numbers are taken
- **Show-scoped guests & sponsors** — non-admin users only see guests and sponsors linked to episodes in their assigned shows; episode edit pickers remain global for discoverability
- **Admin settings page** — new Settings tab in admin panel at `/admin/settings`
- **Custom logo upload** — admins can upload a site logo that replaces the default in nav bar and login page; remove button to revert to default
- **robots.txt** — disallows all crawling for public-facing instances
- **PUID/PGID support** — Docker container supports custom user/group IDs via `PUID`/`PGID` environment variables (defaults to 1000:1000)
- **Role-based access control** — three roles: admin (full access), editor (edit assigned shows), viewer (read-only assigned shows); show-scoped permissions via `user_shows` join table
- **Show assignment admin** — admin page at `/admin/users/{id}/shows` to assign shows to editors/viewers via tag-picker
- **Authentication** — multi-user auth with bcrypt passwords and server-side sessions (SQLite-backed), first-run setup wizard, login/logout
- **User roles** — first user gets `admin` role; admin-only route gating with `RequireAdmin` middleware
- **Profile settings** — logged-in users can update name, email, and password at `/profile`
- **User management** — admin page at `/admin/users` to list users, create users, set role (admin/editor/viewer), and delete accounts (with self-protection guards)
- **Open registration** — optional self-service account creation via `SKALD_OPEN_REGISTRATION=true`, disabled by default; new registrations get viewer role
- **Admin sub-navigation** — tabbed nav across admin pages (Users, Backups, Settings), Users as default landing tab
- **Show hosts** — define default hosts per show, auto-inherited by new episodes, with per-episode override
- **Sponsorships** — sponsor deal tracking with ad copy, CPM, total cost, average listens, order document upload, episode linking via tag-picker
- **Guest enhancements** — photo upload, social links (Twitter/X, Instagram, LinkedIn, Mastodon), company/podcast fields
- **Episode artwork** — per-episode cover art upload with thumbnails in list views
- **Calendar view** — monthly grid showing episodes on their publish dates, with navigation and show filtering
- **Timeline view** — horizontal scrollable timeline with month and week zoom levels
- **Dashboard** — overview stats, production pipeline bar, recent episodes, upcoming schedule, per-show cards
- **Backups** — automatic pre-migration backups, scheduled backups with configurable interval/retention, manual backup/download from admin page
- **Searchable tag-picker** — reusable component for linking guests, hosts, and sponsors to episodes/shows
- **People section** — renamed "Guests" to "People" throughout the UI to better reflect that hosts live there too
- **Host flag** — `is_host` boolean on people; host pickers (show edit, episode edit) now only show people flagged as hosts
- **`.env` file support** — optional `.env` file via godotenv for configuration

### Changed
- Prompter: quadratic speed curve for finer control at low speeds, font color/background presets, center text toggle, top-positioned controls for tablet ergonomics, localStorage persistence for all preferences
- **UI modernization** — status badges now have proper dark-mode colors, auth pages use consistent indigo palette, active nav link highlighting, mobile nav wraps instead of overflowing, self-hosted HTMX (no CDN), inline styles replaced with Tailwind classes, loading indicators on status changes and form submits, kanban drop animation, tag-picker keyboard navigation and ARIA accessibility, input borders fixed on auth/profile forms

### Fixed
- Kanban drag-and-drop was silently failing — missing CSRF token in the fetch POST
- Episode number uniqueness enforcement (per show+season)

## [0.1.0] - 2026-02-08

Initial working version.

### Infrastructure
- Project scaffolding: Go module, directory structure, Makefile
- Configuration loading from environment variables
- SQLite database with WAL mode, foreign keys, and busy timeout
- Migration runner with version tracking
- Initial database schema: shows, episodes, guests, assets, tags with linking tables
- Chi router with logging and recovery middleware
- Static file serving and health check endpoint (`/health`)
- Cross-compilation targets for linux/darwin/windows (amd64 + arm64)
- Template system with layout/component/page composition
- Base HTML layout with Tailwind CSS and HTMX
- Responsive navigation bar (desktop + mobile)
- Dark mode with toggle, localStorage persistence, system preference detection
- Docker multi-stage build and docker-compose.yml
- GitHub Actions CI (lint + build)

### Features
- **Shows** — full CRUD (list, create, view, edit, delete) with artwork upload
- **Episodes** — full CRUD with status pipeline
  - Filterable list view by show, status, and search text
  - Status pipeline UI with clickable status buttons
  - HTMX-powered inline status updates
  - Script editor (monospace) and show notes fields
  - Season/episode numbering (S1E3 format)
- **Kanban board** — drag-and-drop episodes between pipeline stages
  - Visual column layout for each status
  - HTML5 drag-and-drop with async status updates
  - Filterable by show
- **Guests** — full CRUD with episode linking
  - Contact details (email, bio, website)
  - Linked episodes with roles displayed on guest detail page
- **Assets** — file upload/download/delete per episode
  - Multipart upload (32MB limit)
  - Asset type categorization (script, audio, artwork, notes, other)
  - File size display with human-readable formatting
- **Tags** — comma-separated tagging on episodes
  - Auto-created on first use
  - Displayed as badges on episode detail page
- **Script prompter** (teleprompter)
  - Auto-scrolling with adjustable speed (0.5–10 px/frame)
  - Play/pause, font size control (16–72px)
  - Fullscreen mode, mirror mode (for reflected setups)
  - Center-line reading guide
  - Auto-hiding controls during playback
  - Keyboard shortcuts (space, arrows, f, m)
  - Touch-friendly for tablet use
