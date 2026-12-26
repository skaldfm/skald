# Skald

A self-hosted podcast management tool for indie podcasters who want control over their workflow and data.

**Website:** [skald.fm](https://skald.fm) · **Docker Hub:** [skaldfm/skald](https://hub.docker.com/r/skaldfm/skald) · **License:** [AGPL-3.0](LICENSE)

## What Is This?

Most podcast tools are cloud-only, subscription-heavy, and ignore the production workflow. Skald covers the full lifecycle — from episode planning and scripting to a built-in prompter for recording — all running on your own infrastructure.

Single Go binary, SQLite database, no external dependencies. Deploy with Docker or run directly.

## Features

### Shows & Episodes
- **Multi-show support** — manage multiple podcasts in one instance
- **Full episode metadata** — title, season/episode numbers (S01E01 format with uniqueness enforcement and next-number suggestions), description, publish date, status, script, show notes
- **Episode artwork** — per-episode cover art upload with thumbnails in list views
- **Show artwork** — cover art for each podcast
- **Show details** — website URL, podcast hosting platform, color-coded identity
- **Tags** — flexible tagging system for episodes

### Production Pipeline
- **Six-stage workflow** — Idea → Research → Scripted → Recorded → Edited → Published
- **Kanban board** — drag-and-drop episodes between pipeline stages
- **Status tracking** — color-coded badges and pipeline progress bars

### Views
- **List view** — sortable, filterable episode table with search, show filter, and status filter
- **Kanban board** — visual drag-and-drop board grouped by pipeline stage
- **Calendar** — monthly grid showing episodes on their publish dates, with navigation and show filtering; episodes color-coded by show
- **Timeline** — horizontal scrollable timeline with month and week zoom levels, auto-scrolls to current period; episodes color-coded by show

### Dashboard
- Overview stats (shows, episodes, published count, guests)
- Production pipeline bar showing episode distribution across stages
- Recently updated episodes and upcoming schedule
- Per-show cards with artwork and mini pipeline bars

### Script Prompter
Built-in teleprompter for recording sessions:
- Adjustable scroll speed (1–20, quadratic curve for fine control at low speeds)
- Font size control (16–72px)
- Fullscreen and mirror mode (for reflected prompter setups)
- Markdown rendering — **bold** and _underline_ in scripts
- Font color presets (white, yellow, green, cyan)
- Background color presets (black, dark blue, dark green, dark gray)
- Center text toggle
- Controls at top of screen for tablet ergonomics
- All preferences saved to localStorage
- Keyboard shortcuts (Space, arrows, +/-, F, M)
- Tablet-friendly — works well in portrait and landscape

### People (Hosts & Guests)
- Profiles with name, email, bio, website, company, podcast
- Photo upload with avatar display
- Social links — Twitter/X, Instagram, LinkedIn, Mastodon
- **Host flag** — mark people as hosts; host pickers only show flagged people
- **Show hosts** — define default hosts per show, auto-inherited by new episodes
- **Per-episode override** — change hosts on individual episodes without affecting the show default
- Link guests to episodes with roles
- People list shows avatar thumbnails and which shows each person has appeared on
- Searchable tag-picker for linking guests and hosts to episodes

### Sponsorships
- Sponsor deal tracking with ad copy, CPM, total cost, average listens
- Drop date and payment due date
- Order document upload
- Link sponsors to episodes via searchable tag-picker
- Financial overview on sponsor detail pages

### Assets
- File attachments per episode (scripts, audio, artwork, notes)
- Upload, download, and delete

### Authentication & Users
- **Single-user auth** — bcrypt passwords with server-side sessions (SQLite-backed)
- **First-run setup** — redirects to setup wizard when no users exist; auto-creates a host Person entry
- **User roles** — first user is admin; admin-only route gating
- **Show-scoped permissions** — editors and viewers only see episodes, guests, and sponsors from their assigned shows
- **Profile settings** — update name, email, and password
- **User management** — admin page to create users, toggle roles, and delete accounts
- **Open registration** — optional self-service registration (`SKALD_OPEN_REGISTRATION=true`), disabled by default

### Admin Settings
- **Custom logo** — upload a site logo from the admin panel; replaces the default in nav bar and login page
- **robots.txt** — disallows all crawling by default for public-facing instances

### Backups
- **Automatic pre-migration backups** — safety net before any schema changes
- **Scheduled backups** — configurable interval (default daily), automatic retention/pruning (default 14)
- **Manual backups** — create and download from the admin page
- **Backup restore** — restore from any backup in the admin UI with integrity validation and automatic safety backup
- Uses SQLite `VACUUM INTO` for consistent snapshots safe with WAL mode

- **Uploads included** — each backup also snapshots `data/uploads/`, and restoring brings back both

> **Note:** Upload snapshots are hard links, so they take almost no extra space,
> but a deleted upload only frees its space once every backup holding it has been
> pruned. If `data/` is on a filesystem without hard links, or `uploads/` and
> `backups/` are on different ones, backups cover the database only; the admin page
> shows which ones include uploads.
>
> The download link gives you the database only, and backups live on the same disk
> as the live data. For disaster recovery, copy the whole `data/` directory
> elsewhere, e.g. with `restic`/`borg`. Use a tool that preserves hard links or
> deduplicates, or every snapshot is copied in full.

## Tech Stack

- **Backend:** Go with [chi](https://github.com/go-chi/chi) router
- **Frontend:** Go `html/template` + [HTMX](https://htmx.org/) + vanilla JS (tag-picker component)
- **Markdown:** [Goldmark](https://github.com/yuin/goldmark) for script/show notes rendering
- **CSS:** [Tailwind CSS](https://tailwindcss.com/) v4 with full dark mode support
- **Database:** SQLite (WAL mode) via [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) (pure Go, no CGO)
- **Deployment:** Single Docker container

## Quick Start

### Docker (recommended)

`docker compose` needs a compose file in the working directory, so grab it first:

```sh
curl -O https://raw.githubusercontent.com/skaldfm/skald/main/docker-compose.yml
docker compose up -d
```

Skald will be available at `http://localhost:7707`. Data is persisted in a Docker volume.

> **Opening Skald over plain HTTP?** If you reach it at an address like
> `http://192.168.1.10:7707`, or your browser refuses secure cookies on localhost
> (Safari does), setup and login fail with "CSRF token validation failed". Put it
> behind an HTTPS reverse proxy, or set `SKALD_SECURE_COOKIES=false`.

To run the container as a specific user/group (useful for matching volume ownership):

```yaml
environment:
  - PUID=1000
  - PGID=1000
```

### From Source

```sh
go build -o skald .
./skald
```

Configuration can be set via environment variables or an optional `.env` file in the working directory.

## Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `SKALD_PORT` | `7707` | Server port |
| `SKALD_DATA_DIR` | `./data` | Data directory (database, uploads, backups) |
| `SKALD_DB_TYPE` | `sqlite` | Database type |
| `SKALD_DB_URL` | `{DataDir}/skald.db` | Database connection string |
| `SKALD_BACKUP_INTERVAL` | `24h` | Scheduled backup frequency (Go duration) |
| `SKALD_BACKUP_RETAIN` | `14` | Number of backups to keep |
| `SKALD_SECURE_COOKIES` | `true` | Send cookies over HTTPS only. Set to `false` if you open Skald over plain `http://` |
| `SKALD_OPEN_REGISTRATION` | `false` | Allow self-service account creation |
| `SKALD_LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, `error` |
| `SKALD_LOG_FORMAT` | `text` | Log format: `text` or `json` |
| `PUID` | `1000` | User ID for the container process (Docker only) |
| `PGID` | `1000` | Group ID for the container process (Docker only) |

### Endpoints for monitoring

- `GET /health` — returns `200 ok` (pings the database); `503` if the DB is unreachable.
- `GET /metrics` — Prometheus text metrics, including `skald_last_backup_timestamp_seconds` (alert on backup age). Both endpoints are **unauthenticated** — firewall the port or restrict scraping to a private network.

## Screenshots

![Dashboard](docs/images/screenshot-dashboard.png)

![Kanban Board](docs/images/screenshot-kanban.png)

![Episode Detail](docs/images/screenshot-episode.png)

## License

AGPL-3.0 — see [LICENSE](LICENSE).
