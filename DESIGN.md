# GreyNote — Design Document

## Overview

GreyNote is a self-hosted note-taking app built for simplicity and self-containment. The deployment is two Docker containers — a Go HTTP server and an nginx serving the built web client — and all persistent state lives in a single SQLite file. No external services, no message queues, no caches. Two further clients, an Electron desktop app and a native Android app, are separate front ends over the same REST API; see *Client parity*.

---

## Architecture

```
Browser
  │
  ├── GET /share/:token ──────────────────────────────► Go backend
  │                                                       (public, no auth)
  │
  └── All other requests
        │
        ▼
   nginx (port 5173)
        │
        ├── Static assets (HTML/JS/CSS) → the built bundle
        │
        └── /api/* requests ──── proxied ──────────────► Go backend (port 8080)
                                                          │
                                                          └── SQLite file (/data/notes.db)
                                                              Images dir (/data/images/)
```

nginx proxies `/api` and `/health` to the backend via Docker's internal network (`http://backend:8080`), and serves `index.html` for anything that is not a file so the app's own routes (`/notes/12`, `/share/<token>`) survive a reload. The browser only ever sees one origin (`:5173`), so cookies and CORS are straightforward.

### Why a built bundle, not the dev server

Earlier images ran `vite dev` and skipped the build step. A dev server is not a
production server: it serves the sources and their maps, exposes a file-system
endpoint for module resolution, and its host check — the thing standing between
a local server and any web page that can resolve a name to 127.0.0.1 — had been
switched off wholesale with `allowedHosts: true` so the container would answer
on whatever hostname it was reached by. The build step costs one layer at image
build time and removes all of that.

---

## Project structure

```
backend/
  main.go              — Config, main, buildRouter (complete route table)
  db.go                — Schema DDL, additive migrations, backfills, time helpers,
                         withTx, meta key/value accessors
  middleware.go        — CORSMiddleware, AuthRequired, getUserID
  admin_middleware.go  — AdminRequired
  admin_bootstrap.go   — ensureAdminUser (idempotent, runs on every startup)
  auth_handlers.go     — Login, Logout, Me, ChangePassword, DeleteAccount,
                         ListSessions, RevokeSession, admin user CRUD
  notes_handlers.go    — List, Create, Get, Update, Delete, TogglePin, Search,
                         ListVersions, GetVersion, CreateOrEnableShare,
                         DisableShare, SetSharePassword, SetShareExpiry,
                         ExportZip, Stats, GetShared
  search.go            — FTS5 index maintenance, startup rebuild decision,
                         query building, LIKE fallback
  folders.go           — folder path normalisation, tree, move/rename
  templates.go         — templates, placeholder expansion, daily notes
  images_gc.go         — reference scan + unreferenced-upload sweeper
  tags.go              — setNoteTags (join table), tag list/rename/merge/delete
  links.go             — [[wiki link]] parsing, resolution, Links handler
  trash.go             — ListTrash, RestoreNote, PurgeNote, EmptyTrash, sweeper
  import_handlers.go   — Import (.md / .zip, YAML front matter)
  images_handlers.go   — Upload, Serve
  ratelimit.go         — failed-credential limiter shared by login and shares
  sessions_gc.go       — expired-session sweeper
  *_test.go            — handler-level tests against a temporary database
  Makefile             — build/test/vet with the sqlite_fts5 tag

frontend/src/
  App.jsx              — BrowserRouter, Shell (header, command palette), routes
  auth.jsx             — AuthContext: me, loading, logout
  theme.jsx/.css       — ThemeContext: dark/light toggle; CSS custom properties
  api.js               — apiFetch: thin fetch wrapper (JSON, cookie credentials)
  wikilinks.js         — [[link]] parsing and rewriting (code-aware)
  markdown.js          — task toggling, heading extraction, slugs
  editor.js            — toolbar transforms, list continuation, indentation
  diff.js              — line diff (LCS) for version history
  drafts.js            — unsaved editor drafts: per-account keys, restore decision
  version.js           — the About line; __APP_VERSION__ is stamped in at build time
  components/
    CommandPalette.jsx — Ctrl+K overlay: fuzzy search notes, keyboard nav
    MarkdownRenderer.jsx — ReactMarkdown with copy-code button, wiki links
    Snippet.jsx        — renders search excerpts with highlighted matches
    EditorToolbar.jsx  — markdown toolbar buttons
    Outline.jsx        — heading outline / jump list
    VersionDiff.jsx    — collapsed line diff between a version and the note
  pages/
    Login.jsx          — POST /api/login
    Notes.jsx          — Note list, server-side search, tag filter, import/export
    NoteEdit.jsx       — Full editor: tags, pin, preview, images, sharing,
                         versions, links/backlinks, conflict resolution
    NewNote.jsx        — Creates a note and opens it (unresolved-link target)
    Tags.jsx           — Tag rename / merge / remove
    Templates.jsx      — Template CRUD and "use"
    Daily.jsx          — Journal browser with date navigation
    Trash.jsx          — Restore, delete forever, empty trash
    ShareView.jsx      — Public share viewer (no auth required)
    Sessions.jsx       — Active sessions list with per-session revoke
    Settings.jsx       — Change password, delete account
    Stats.jsx          — Aggregate stats + SVG bar chart + tag usage chart
    AdminUsers.jsx     — Admin user management
    *.test.js          — pure logic only (wiki links, markdown, editor, diff)

    (There is no Register page and no POST /api/register handler: accounts are
    created by an admin. Both used to exist as unreachable code.)

android/app/src/main/java/com/greynote/app/
  MainActivity.kt      — Compose entry point; hands a PendingAction to NavGraph
  PendingAction.kt     — a share or widget action, consumed once after sign-in
  Graph.kt             — service locator: the repository and the preferences
  api/
    ApiService.kt      — Retrofit interface: every endpoint the server exposes
    ApiClient.kt       — OkHttp + Retrofit factory, PersistentCookieJar
    model/             — Auth.kt, Note.kt request/response DTOs
  data/
    NotesRepository.kt — the offline store and the sync engine
    Prefs.kt           — server URL, app lock, sync-on-open, last sync
    db/                — Room: NoteEntity, NoteDao, GreyNoteDatabase
  security/AppLock.kt  — biometric / device-credential gate
  widget/              — RemoteViews quick-capture widget
  ui/
    NavGraph.kt        — login, notes, editor, note tools, and one route per
                         library screen (trash, tags, templates, stats,
                         journal, server search, sessions, users, shared link)
    screen/            — LoginScreen, NotesScreen, NoteEditScreen,
                         LibraryScreens, AccountScreens, JournalScreen,
                         ServerSearchScreen, SettingsScreen
    component/         — MarkdownText (Compose markdown rendering)
    theme/             — Color, Theme, Type
  vm/                  — Auth / Notes / NoteEdit / NoteTools / Settings /
                         Library / Journal / ServerSearch / Account view models

electron/
  main/
    main.js            — app lifecycle, window, menu, tray, quick-capture hotkey
    api.js             — the HTTP client: every endpoint, plus the session cookie
    ipc.js             — the channels the renderer may use, and the file dialogs
    store.js           — settings.json and the offline note cache in userData
  preload.js           — the only surface the renderer gets (window.greynote)
  renderer/
    app.js             — actions, state, the view switch
    lib/               — dom (h/mount), state, markdown (marked + DOMPurify)
    views/             — notes, editor, library (incl. sessions, users, shared)
  build.js             — esbuild bundle step
  test/                — unit tests plus selftest.js, which drives the real app

e2e/
  e2e_test.go          — harness (client, throwaway accounts) and the original
                         suites: auth, note lifecycle, search, tags, templates,
                         sharing, images, import/export, isolation, stats
  accounts_test.go     — admin user management, password, closure, sessions
  library_test.go      — tag catalogue, folders, templates, journal, trash,
                         versions, share disable, paging
  guards_test.go       — the route inventory, the guard matrix, CORS
  docker-compose.yml   — the server image plus the test runner, private network

scripts/               — what the Makefile runs: build-*, package-deb, e2e,
                         test-android, check-gitignore, and common.sh
```

---

## Database schema

All tables are created with `CREATE TABLE IF NOT EXISTS`. Column additions to existing tables use an `addColumnIfMissing` helper (reads `PRAGMA table_info` then `ALTER TABLE ADD COLUMN`) because SQLite does not support `ADD COLUMN IF NOT EXISTS`. Indexes are created the same way (`CREATE INDEX IF NOT EXISTS`) and cover the hot paths: notes by user, session tokens, share tokens, versions by note, and both ends of the link graph.

Two backfills run at startup and are safe to re-run because each skips rows that already have derived data: `backfillTags` populates `tags`/`note_tags` from the legacy `notes.tags` string, and `backfillLinks` indexes `[[wiki links]]` in notes written before link tracking existed.

### `users`

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | autoincrement |
| `email` | TEXT UNIQUE NOT NULL | lowercased and trimmed on write |
| `password_hash` | TEXT NOT NULL | bcrypt, default cost |
| `is_admin` | INTEGER NOT NULL DEFAULT 0 | 1 = admin |
| `created_at` | TEXT NOT NULL | RFC3339 UTC |

### `sessions`

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `user_id` | INTEGER NOT NULL | FK → users (CASCADE) |
| `token` | TEXT UNIQUE NOT NULL | 32 random bytes, base64url |
| `expires_at` | TEXT NOT NULL | RFC3339 UTC; default TTL 7 days |
| `created_at` | TEXT NOT NULL | RFC3339 UTC |

Sessions are validated on every authenticated request: token looked up, expiry checked, expired sessions deleted on the spot.

### `notes`

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `user_id` | INTEGER NOT NULL | FK → users (CASCADE) |
| `title` | TEXT NOT NULL | |
| `content` | TEXT NOT NULL | Raw markdown |
| `tags` | TEXT NOT NULL DEFAULT '' | Denormalised cache of `note_tags` (added migration) |
| `is_pinned` | INTEGER NOT NULL DEFAULT 0 | 1 = pinned (added migration) |
| `deleted_at` | TEXT | RFC3339 UTC; NULL = live, non-NULL = in the trash (added migration) |
| `folder` | TEXT NOT NULL DEFAULT '' | Path like `Work/Projects`; empty = root (added migration) |
| `daily_date` | TEXT | `YYYY-MM-DD` when the note is a journal entry; unique per user (added migration) |
| `created_at` | TEXT NOT NULL | RFC3339 UTC, millisecond precision |
| `updated_at` | TEXT NOT NULL | RFC3339 UTC, millisecond precision; doubles as the note's version identifier |

Every query that lists, reads, searches, exports or shares a note filters on
`deleted_at IS NULL`.

### `tags` and `note_tags`

Tags are a real join table. `notes.tags` is kept in sync as a denormalised
comma-separated cache so API responses and clients need no changes.

| `tags` column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `user_id` | INTEGER NOT NULL | FK → users (CASCADE); tags are per-user |
| `name` | TEXT NOT NULL | lowercased, trimmed; UNIQUE per user |
| `created_at` | TEXT NOT NULL | RFC3339 UTC |

| `note_tags` column | Type | Notes |
|---|---|---|
| `note_id` | INTEGER NOT NULL | FK → notes (CASCADE) |
| `tag_id` | INTEGER NOT NULL | FK → tags (CASCADE) |
| `position` | INTEGER NOT NULL | preserves the order the user typed |

`setNoteTags` is the only writer: it rewrites the join rows, refreshes the
cache column, drops tags no note references any more, and reindexes the note
for search. Tag rename/merge/delete run every affected note back through it,
so there is one code path and no drift.

### `note_links`

One row per outgoing `[[wiki link]]`. Targets are stored by title and resolved
to ids separately, so a link to a note that does not exist yet survives until
that note appears.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `source_id` | INTEGER NOT NULL | FK → notes (CASCADE) |
| `target_id` | INTEGER | FK → notes (SET NULL); NULL = unresolved |
| `target_title` | TEXT NOT NULL | as written in the note; UNIQUE per source |
| `position` | INTEGER NOT NULL | order of appearance |

### `templates`

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `user_id` | INTEGER NOT NULL | FK → users (CASCADE) |
| `name` | TEXT NOT NULL | UNIQUE per user |
| `title` / `content` / `tags` / `folder` | TEXT NOT NULL | may contain `{{placeholders}}` |
| `is_daily` | INTEGER NOT NULL DEFAULT 0 | at most one per user; setting it clears the others |
| `created_at` / `updated_at` | TEXT NOT NULL | RFC3339 UTC |

### `meta`

| Column | Type | Notes |
|---|---|---|
| `key` | TEXT PRIMARY KEY | |
| `value` | TEXT NOT NULL | |

Bookkeeping that belongs to the database rather than to any user. Currently one
row, `search_index_version`, which says which build of the search index the
stored one is — see *Full-text search → What happens at startup*.

### `notes_fts`

An FTS5 virtual table (`title`, `content`, `tags`) whose `rowid` is the note id.
Maintained explicitly by `reindexNote` / `deindexNote` rather than by triggers,
because the tag cache and the trash flag both have to settle first.

### `note_versions`

Snapshot of a note's state taken just before each `UPDATE`. Used for version history.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `note_id` | INTEGER NOT NULL | FK → notes (CASCADE) |
| `title` | TEXT NOT NULL | |
| `content` | TEXT NOT NULL | |
| `tags` | TEXT NOT NULL DEFAULT '' | |
| `saved_at` | TEXT NOT NULL | Copied from `notes.updated_at` at snapshot time |

Pruned on write: after each snapshot, `pruneNoteVersions` deletes everything
beyond the newest `MAX_NOTE_VERSIONS` (50 by default; `0` keeps every version).
Reads are capped too — `GET /api/notes/:id/versions` returns at most that many,
or 200 when versions are unlimited.

### `share_links`

One row per note (UNIQUE on `note_id`). The token is generated once and never rotated; disabling sets `is_enabled=0` and re-enabling sets it back to 1.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `note_id` | INTEGER UNIQUE NOT NULL | FK → notes (CASCADE) |
| `token` | TEXT UNIQUE NOT NULL | 24 random bytes, base64url |
| `is_enabled` | INTEGER NOT NULL DEFAULT 1 | 0 = disabled |
| `created_at` | TEXT NOT NULL | RFC3339 UTC |
| `password_hash` | TEXT | bcrypt; NULL = no password (added migration) |
| `expires_at` | TEXT | RFC3339 UTC; NULL = never expires (added migration) |

---

## API reference

All routes under `/api`. Authenticated routes require a valid session cookie; unauthenticated requests get 401. Admin routes additionally require `is_admin = 1`.

### Auth

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/api/login` | — | Email + password → set session cookie |
| POST | `/api/logout` | — | Delete session, clear cookie |
| GET | `/health` | — | `ok` — for the compose healthcheck and load balancers, not for clients |
| GET | `/api/version` | — | `{version}` — stamped in at build time, `"dev"` for a plain `go build` |
| GET | `/api/me` | ✓ | Returns `{userId, email, isAdmin}` |

### Account self-service

| Method | Path | Auth | Description |
|---|---|---|---|
| PUT | `/api/account/password` | ✓ | Change password (requires current password) |
| DELETE | `/api/account` | ✓ | Delete account (password-confirmed, cascade) |

### Sessions

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/sessions` | ✓ | List all sessions; flags current one |
| DELETE | `/api/sessions/:id` | ✓ | Revoke session by id (own sessions only) |

### Notes

Route registration order matters: static segments (`/notes/export`, `/notes/stats`, `/notes/search`, `/notes/trash`, `/notes/import`) are registered before the `:id` wildcard so Gin's radix tree doesn't shadow them.

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/notes` | ✓ | List live notes (pinned first, then by `updated_at DESC`). `?tag=a,b` filters by tag (AND), `?folder=` by folder (`&recursive=1` includes subfolders, `?folder=` alone means the root), `?limit=`/`?offset=` page, `?full=1` includes bodies. Bodies are replaced by a `snippet` unless `full=1`; the unpaged total comes back in `X-Total-Count` |
| POST | `/api/notes` | ✓ | Create note; returns `{id}` |
| GET | `/api/notes/export` | ✓ | Download all notes as `notes-export.zip` (front-matter markdown) |
| GET | `/api/notes/search` | ✓ | `?q=` ranked full-text search; `?limit=` defaults to 50 and anything above 200 falls back to it. Returns `{results, indexed}` |
| GET | `/api/notes/stats` | ✓ | Aggregate stats (counts, words, tags, monthly) |
| GET | `/api/notes/trash` | ✓ | List trashed notes with `deletedAt` and `purgeAt` |
| DELETE | `/api/notes/trash` | ✓ | Empty the trash; returns `{purged}` |
| POST | `/api/notes/import` | ✓ | Import a `.md` file or `.zip` archive; returns `{imported, skipped}` |
| GET | `/api/notes/:id` | ✓ | Get note (includes share info) |
| PUT | `/api/notes/:id` | ✓ | Update note. Honours `If-Match` (or `baseUpdatedAt` in the body): `409` if the note changed since. Snapshots the old state to `note_versions`, then returns `{updatedAt}` |
| DELETE | `/api/notes/:id` | ✓ | Move note to the trash (soft delete) |
| POST | `/api/notes/:id/restore` | ✓ | Restore a trashed note |
| DELETE | `/api/notes/:id/purge` | ✓ | Permanently delete a trashed note |
| GET | `/api/notes/:id/links` | ✓ | `{outgoing, backlinks}` for the note |
| GET | `/api/notes/daily` | ✓ | `?date=YYYY-MM-DD` — the journal entry for a day, 404 if there is none |
| POST | `/api/notes/daily` | ✓ | Open today's journal entry, creating it from the daily template if needed |
| GET | `/api/notes/daily/list` | ✓ | Days that already have an entry, newest first |
| POST | `/api/notes/:id/pin` | ✓ | Toggle `is_pinned` |
| GET | `/api/notes/:id/versions` | ✓ | List versions, newest first; capped by `MAX_NOTE_VERSIONS` (50 by default, 200 when unlimited) |
| GET | `/api/notes/:id/versions/:vid` | ✓ | Get a specific version (full content) |
| POST | `/api/notes/:id/share` | ✓ | Enable share link (creates if new); optional `{expiresAt}` body |
| POST | `/api/notes/:id/share/disable` | ✓ | Disable share link (token preserved) |
| PUT | `/api/notes/:id/share/password` | ✓ | Set/clear share link password |
| PUT | `/api/notes/:id/share/expiry` | ✓ | Set/clear share link expiry date |

### Tags

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/tags` | ✓ | All of the user's tags with live-note counts |
| PUT | `/api/tags/:name` | ✓ | Rename a tag (`{name}`); merges if the target already exists |
| POST | `/api/tags/merge` | ✓ | `{from: [...], into}` — fold several tags into one |
| DELETE | `/api/tags/:name` | ✓ | Strip a tag from every note that carries it |

All three mutations return `{notesUpdated}`.

### Folders

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/folders` | ✓ | The folder tree with direct and nested note counts |
| PUT | `/api/folders` | ✓ | `{from, to}` — rename or move a folder and everything under it |
| DELETE | `/api/folders?path=` | ✓ | Remove a folder; its notes (and its subfolders' notes) move to the root |

### Templates

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/templates` | ✓ | List templates |
| POST | `/api/templates` | ✓ | Create one; a duplicate name is a 400 |
| PUT | `/api/templates/:id` | ✓ | Update |
| DELETE | `/api/templates/:id` | ✓ | Delete (notes made from it are untouched) |
| POST | `/api/templates/:id/apply` | ✓ | `{title?, date?}` — create a note from the template |

### Sharing (public)

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/share/:token` | — | Fetch shared note. Returns 401 `{requiresPassword: true}` if password needed; 403 if wrong password (via `X-Share-Password` header); 410 if expired; 404 if disabled/missing |

### Images

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/api/images` | ✓ | Upload image (multipart `file` field); returns `{url}` |
| GET | `/api/images/:filename` | — | Serve stored image (public, so shared notes can embed them) |

### Admin

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/api/admin/users` | ✓ admin | List all users |
| POST | `/api/admin/users` | ✓ admin | Create user |
| PUT | `/api/admin/users/:id/admin` | ✓ admin | Set/clear admin flag |
| DELETE | `/api/admin/users/:id` | ✓ admin | Delete user (cascade) |


---

## Client parity

The web, desktop and Android clients are separate front ends over the same API.
The table below is the audit: where a client reaches an endpoint, and how.

Every endpoint is reachable from every client, with two exceptions, both noted
in the table and explained under it: `/health`, which exists for orchestrators
(the compose healthcheck, a load balancer) rather than for people, and
`GET /api/images/:filename`, which only the web client fetches — the other two
upload images but cannot yet display them inline.

| Endpoint | Web | Desktop | Android |
|---|---|---|---|
| `GET /api/version` | Settings → About | Settings → About | Settings → About |
| `POST /api/login` | Login | Login | Login |
| `POST /api/logout` | Menu | Settings | Menu |
| `GET /api/me` | On load | On load | On load |
| `PUT /api/account/password` | Settings | Settings | Settings |
| `DELETE /api/account` | Settings → Danger zone | Settings → Close account | Settings → Close account |
| `GET /api/sessions` | Sessions page | Sessions view | Settings → Signed-in devices |
| `DELETE /api/sessions/:id` | Sessions page | Sessions view | Settings → Signed-in devices |
| `GET /api/admin/users` | Admin page | Users view | Settings → Users |
| `POST /api/admin/users` | Admin page | Users view | Settings → Users |
| `PUT /api/admin/users/:id/admin` | Admin page | Users view | Settings → Users |
| `DELETE /api/admin/users/:id` | Admin page | Users view | Settings → Users |
| `GET /api/notes` | Note list | Note list | Sync (offline-first) |
| `POST /api/notes` | Editor | Editor | Sync (push) |
| `GET /api/notes/:id` | Editor | Editor | Sync (pull) |
| `PUT /api/notes/:id` | Editor | Editor | Sync (push, `If-Match`) |
| `DELETE /api/notes/:id` | Note list | Editor | Note list (via sync) |
| `POST /api/notes/:id/pin` | Note list | Editor | Note list and editor |
| `GET /api/notes/search` | Search box | Search box | Menu → Search the server |
| `GET /api/notes/stats` | Stats page | Statistics view | Statistics screen |
| `GET /api/notes/export` | Note list | Settings (save dialog) | Settings (document picker) |
| `POST /api/notes/import` | Note list | Settings (file dialog) | Settings (file picker) |
| `GET /api/notes/trash` | Trash page | Trash view | Trash screen |
| `POST /api/notes/:id/restore` | Trash page | Trash view | Trash screen |
| `DELETE /api/notes/:id/purge` | Trash page | Trash view | Trash screen |
| `DELETE /api/notes/trash` | Trash page | Trash view | Trash screen |
| `GET /api/notes/:id/links` | Editor | Editor | Note tools |
| `GET /api/notes/:id/versions` | Editor | Editor | Note tools |
| `GET /api/notes/:id/versions/:vid` | Editor | Editor | Note tools |
| `GET /api/notes/daily` | Journal page | Journal view | Journal screen |
| `POST /api/notes/daily` | Journal page | Journal view | Menu and Journal screen |
| `GET /api/notes/daily/list` | Journal page | Journal view | Journal screen |
| `GET /api/templates` | Templates page | Templates view | Templates screen |
| `POST /api/templates` | Templates page | Templates view | Templates screen |
| `PUT /api/templates/:id` | Templates page | Templates view | Templates screen |
| `DELETE /api/templates/:id` | Templates page | Templates view | Templates screen |
| `POST /api/templates/:id/apply` | Templates page | Templates view | Templates screen |
| `GET /api/tags` | Tags page | Tags view | Tags screen |
| `PUT /api/tags/:name` | Tags page | Tags view | Tags screen |
| `POST /api/tags/merge` | Tags page | Tags view | Tags screen |
| `DELETE /api/tags/:name` | Tags page | Tags view | Tags screen |
| `GET /api/folders` | Sidebar | Sidebar | Tags & folders screen |
| `PUT /api/folders` | Sidebar | Tags & folders view | Tags & folders screen |
| `DELETE /api/folders` | Sidebar | Tags & folders view | Tags & folders screen |
| `POST /api/notes/:id/share` | Editor | Editor | Note tools |
| `POST /api/notes/:id/share/disable` | Editor | Editor | Note tools |
| `PUT /api/notes/:id/share/password` | Editor | Editor | Note tools |
| `PUT /api/notes/:id/share/expiry` | Editor | Editor | Note tools (7/30 days, never) |
| `GET /api/share/:token` | Share page | Shared link view | Shared link screen |
| `POST /api/images` | Editor (paste) | Editor (file or clipboard) | Editor (picker) |
| `GET /api/images/:filename` | Markdown preview | — (see below) | — (see below) |
| `GET /health` | — (orchestrators only) | — | — |

### Where the clients deliberately differ

- **Android searches locally first.** The note list filters the device's own
  Room copy so it works with no connection; `GET /api/notes/search` is a
  separate screen for when the server's ranking and match snippets are wanted.
- **Android writes through the local database.** Creating, editing, pinning and
  trashing a note touch Room first; `NotesRepository.sync()` is what reaches
  `POST/PUT /api/notes`. The endpoints are used, but a save is not an HTTP call.
- **The desktop client owns HTTP in the main process.** The renderer is
  sandboxed, so every endpoint above is reached through a preload channel
  (`window.greynote.*`) rather than `fetch`. File dialogs and the clipboard
  belong to the main process too, which is why the desktop uploads an image from
  a file or the clipboard rather than from a paste event.
- **Only the web client renders `/share/:token` as a page**, because a share
  link is a URL someone opens in a browser. The desktop and Android clients
  instead take a pasted link and read the note through the same endpoint.

### Known gap: inline images outside the browser

All three clients upload images, and all three write the same
`![](/api/images/<file>)` markdown, but only the web client displays it. The web
app is served from the same origin as the API, so the relative URL resolves; the
other two would each need work:

- **Desktop** — the renderer is a local page, so a relative `/api/images/…` URL
  points at nothing, and its CSP (`img-src 'self' data:`) would refuse a remote
  one. Displaying uploads means rewriting the URL against the configured server
  and widening that CSP to exactly that origin.
- **Android** — `MarkdownText` builds Markwon without an image plugin, so there
  is no loader to fetch anything; it needs `markwon-image` (or Coil) plus the
  same absolute-URL rewriting.

Neither client is broken by this: an uploaded image is stored, shared and
visible in a browser, and the markdown round-trips. It is a display gap, and the
table says so rather than implying parity that is not there.

---

## Authentication

### Login flow

1. Client POSTs `{email, password}` to `/api/login`
2. Server checks the caller's rate-limit budget — 429 with `Retry-After` if it is spent, *before* the bcrypt comparison, since that comparison is the expensive part a flood of guesses is really spending
3. Server verifies bcrypt hash. An address with no account is compared against a decoy hash rather than refused early, so the reply costs the same either way and does not reveal which addresses have accounts
4. A failure charges the budget; a success clears it
5. Server generates a 32-byte random token (base64url), inserts a `sessions` row with `expires_at = now + SESSION_TTL_HOURS`
6. Server sets an `HttpOnly, SameSite=Lax` cookie (`Secure` if `COOKIE_SECURE=1`)
7. All subsequent requests carry the cookie automatically

### Per-request validation (`AuthRequired` middleware)

1. Read token from cookie — 401 if missing
2. Query `sessions` by token — 401 if not found
3. Compare `expires_at` to `time.Now().UTC()` — 401 and delete row if expired
4. Set `userID` in Gin context; handler calls `getUserID(c)`

### Password storage

bcrypt at default cost (10 rounds). No plaintext passwords are ever stored or logged.

### Rate limiting (`ratelimit.go`)

One in-process `failureLimiter` is shared by `/api/login` and the share-link
password check. It counts *failures*, not requests: a correct password costs
nothing and clears the key, so a person who mistypes twice is never slowed.
After `LOGIN_RATE_LIMIT` failures inside `LOGIN_RATE_WINDOW_MINUTES` the key is
refused until that window ends.

Two keys are in play. `cred:<client ip>` is the caller's budget, shared between
sign-in and share passwords because both are a password guess at this server.
`share:<token>` is the link's own, because a share token is meant to be handed
around — guesses at one note arrive from many addresses, and an address-only
limit would let a spread-out guess through. A share-password check draws on
both; whichever is spent first refuses the request.

The window runs from the first failure of a run rather than the most recent, so
a slow drip of guesses cannot keep pushing the deadline out of reach. The map is
capped at `maxLimiterKeys` entries and swept on a ticker, so a spray from a wide
address range cannot grow it without end.

In-process and per-instance on purpose: GreyNote is one binary over one SQLite
file, and a shared store would be the only part of the deployment needing
coordination.

**What "one caller" means.** Gin believes `X-Forwarded-For` from any peer by
default, which would let a caller mint a fresh budget per guess just by varying
a header. `buildRouter` calls `SetTrustedProxies(cfg.TrustedProxies)`, empty by
default, so the client address is the socket's own unless a deployment names the
networks it sits behind. The compose file sets `TRUSTED_PROXIES` to Docker's
bridge range, because the web client reaches the backend through the nginx
container and every visitor would otherwise share one budget.

Gin reads the forwarded list right to left and returns the first address outside
the trusted set, falling back to the leftmost. That last part is the sharp edge:
where everything to the right of a visitor-supplied address is trusted — a
request reaching nginx from the Docker host, for instance — the value the
visitor wrote is the one that comes back. `frontend/nginx.conf` therefore sets
`X-Forwarded-For` to `$remote_addr` instead of appending to it, so nothing a
visitor sends is ever in the list. README → *Rate limiting and client addresses*
has the trade-off in full.

### Admin bootstrap

`ensureAdminUser` runs synchronously before the HTTP server starts. If `ADMIN_EMAIL` / `ADMIN_PASSWORD` are both set:
- If the email already exists → promotes to admin (`UPDATE users SET is_admin=1`)
- If the email doesn't exist → creates user with `is_admin=1`
- If only one var is set → fatal error at startup

---

## Notes feature design

### Versioning

Every `PUT /api/notes/:id` first reads the current `{title, content, tags, updated_at}` and inserts a row into `note_versions` using the old `updated_at` as `saved_at`. Only then does it overwrite the note. This means:

- The version history shows what the note looked like **before** each save
- The first version is created on the second save (nothing to snapshot on creation)
- History cannot grow without bound: the same request prunes everything beyond
  the newest `MAX_NOTE_VERSIONS` (50 by default, `0` to keep every version)

### Tags

Tags live in a `tags` + `note_tags` join table, scoped per user. `notes.tags`
remains as a denormalised comma-separated cache so every existing client (web,
Android, share view) keeps working unchanged, and so a note's tags come back in
one row without a join.

Normalisation happens in one place (`normalizeTags`): trim, strip a leading
`#`, lowercase, de-duplicate, preserve the order the user typed. Rename, merge
and delete are expressed as a mapping over each affected note's tag list, then
written back through `setNoteTags` — the same path a normal save takes.

Filtering by tag is a server-side `EXISTS` per tag, so `?tag=work,urgent` means
"has both".

Anything that *counts* tags counts from the join table, not from the cache
beside it. `GET /api/tags` and the tag chart in `GET /api/notes/stats` are two
views of one question, and the statistics page used to answer it by splitting
`notes.tags` in Go — a second implementation that could only ever agree with
the first by coincidence. Both now group over `note_tags`.

The chart's order is part of its correctness: counts descending, then name, so
tied tags do not reshuffle between refreshes and the cut at `statsMaxTags` is
settled rather than whichever twenty a map happened to yield. Tags carried only
by trashed notes are left out of the chart; `GET /api/tags` still lists them,
with a count of zero, because the tag manager is where you go to clean them up.

### Pinning

`is_pinned` is a single integer column. The list query orders by `is_pinned DESC, updated_at DESC`, so pinned notes always appear first without any client-side sorting.

### List payloads

`GET /api/notes` used to return every note's whole body, so opening the list
downloaded the entire corpus. It now sends a `snippet` (the first 200 characters,
flattened) and an empty `content`; `?full=1` restores the old behaviour and is
what the Android client uses to fill its offline cache. Paging is `?limit` and
`?offset` with the unpaged count in `X-Total-Count`, which keeps the response a
plain array — older clients that ignore both keep working.

The order is `is_pinned DESC, updated_at DESC, id DESC`. The id is not
decoration: paging is a sequence of separate queries, and notes sharing an
`updated_at` — a whole imported archive, say — have no defined order without a
unique tiebreaker, so a page boundary can return one note twice and never show
another. The web list would show a duplicate; the Android sync, which treats a
note the listing did not mention as deleted on the server, would remove it from
the device. It now also refuses to run that sweep unless the rows it collected
match `X-Total-Count`.

### Folders

A folder is a path string on the note row rather than a table: moving a note is
one UPDATE, and the model matches how markdown vaults are organised.
`normalizeFolder` collapses separators, trims each segment, drops `.`/`..` and
caps depth and length, so a path can never escape into something surprising.

The tree in `GET /api/folders` is derived from the distinct paths in use, with
parents synthesised (`Work` exists as soon as `Work/Projects` does) and two
counts per folder: notes directly inside it, and everything nested below.
Renaming a folder rewrites the subtree in a single statement; deleting one moves
its notes to the root instead of leaving half-paths behind.

### Templates and the journal

A template holds a title, body, tags and folder, any of which may contain
`{{date}}`, `{{time}}`, `{{datetime}}`, `{{weekday}}`, `{{month}}`, `{{year}}` or
`{{title}}`. Expansion takes the date from the client, because the server runs in
UTC and "today" is a question only the user's device can answer.

`notes.daily_date` marks a journal entry, with a unique index per user, so
`POST /api/notes/daily` is get-or-create rather than create-another. Trashing a
journal entry clears `daily_date`: the day becomes free again, and restoring the
old note later cannot collide with the new one.

### Version retention

Every save still snapshots the previous state, but `pruneNoteVersions` then drops
everything beyond `MAX_NOTE_VERSIONS` (default 50, `0` for unlimited). Without
this a note kept a full copy of itself per save forever.

### Image garbage collection

`sweepOrphanImages` lists the uploads directory, scans every note, note version
and template body for `/api/images/<file>` references, and removes the files
nothing points at. Two rules keep it from eating live data: images referenced by
trashed notes or by history are kept, and a file younger than
`IMAGE_GC_GRACE_HOURS` (default 7 days) is never touched — an image is uploaded
before the note that embeds it is saved, and a draft may reference one for a
while. It runs at startup and every 12 hours.

### Full-text search

`notes_fts` is an FTS5 table over title, content and tags. A query is split on
anything that is not a letter or digit (so punctuation can never be read as FTS
syntax), lowercased, and rendered as a prefix AND query: `foo bar` becomes
`"foo"* "bar"*`. Ranking is `bm25` with the title weighted 10× and tags 5×.
Excerpts come from `snippet()`.

Matches are wrapped in `\x01`/`\x02` control characters rather than HTML, so a
snippet can never inject markup; the frontend's `Snippet` component turns them
into `<mark>` elements.

The `sqlite_fts5` build tag is required for FTS5 in go-sqlite3. If the virtual
table cannot be created, `ftsEnabled` stays false and search falls back to a
LIKE scan with an equivalent hand-built snippet — same JSON, same highlighting,
no ranking. Every write path (`create`, `update`, `setNoteTags`, trash,
restore, purge, import) calls `reindexNote`/`deindexNote` inside the same
transaction as the write itself, so the index never drifts from the table while
the server is running.

#### What happens at startup

`initSearch` runs before the server accepts anything, so what it does there is
time nobody can use the app.

It asks one question: can the stored index be used as it is? Two things have to
hold. `meta.search_index_version` must match `searchIndexVersion` in the code —
a changed tokenizer or a new indexed column makes what is stored the wrong
shape however complete it looks, and bumping that constant is how a change like
that reaches existing databases. And the index must agree with the notes table
on how many live notes there are, which is what catches an index left short by
an older build or by a crash between two writes.

If both hold, startup touches nothing. Otherwise it rebuilds, in one
transaction and two statements:

```sql
DELETE FROM notes_fts;
INSERT INTO notes_fts(rowid, title, content, tags)
SELECT id, title, content, tags FROM notes WHERE deleted_at IS NULL;
```

The version row is written in that same transaction, so a rebuild that dies
half-way leaves the database marked as needing one rather than claiming to be
current with half an index.

This used to be a row-by-row affair: an anti-join to find notes missing from
the index, then `reindexNote` for each one — three statements and its own
transaction per note. On a library of 20,000 notes, filling an empty index took
**3.0 s**; it now takes **35 ms**. The no-op restart, which was two anti-join
queries over both tables, went from 11 ms to 2 ms — small either way, but it
was growing with the library and it ran before the first request.

Comparing counts rather than rows is deliberately coarse: it notices rows
missing or left over, not a row whose text is stale. Stale text would mean a
write that updated the note but not its index, which the shared transaction
rules out.

### Trash

`DELETE /api/notes/:id` sets `deleted_at` instead of deleting the row, and
removes the note from the search index. Restoring clears the flag and reindexes;
purging deletes the row for real (cascading `note_tags`, `note_links`,
`note_versions` and `share_links`) and then prunes orphan tags and re-resolves
the link graph.

`startTrashSweeper` purges notes older than `TRASH_RETENTION_DAYS` at startup
and every six hours after that. A retention of `0` disables purging entirely.

### Links and backlinks

`[[Target]]` and `[[Target|label]]` are parsed out of the note body — with code
fences and inline code stripped first, so documentation about the syntax does
not create phantom links — and stored as `note_links` rows keyed by title.

Resolution is a single UPDATE that re-points every link owned by the user at the
note whose title it names (case-insensitive, own notes only). It runs after any
create, update, trash, restore or purge, which is what makes a link light up the
moment its target is created and go dark when the target is renamed or trashed.

The same parsing rules are implemented on the frontend (`wikilinks.js`) to
rewrite `[[...]]` into markdown links before rendering: resolved links point at
`/notes/:id`, unresolved ones at `/new?title=...`, which creates the note.

### Optimistic concurrency

`notes.updated_at` doubles as the note's version. A client sends the version it
loaded as `If-Match` (or `baseUpdatedAt` in the body, for clients that cannot
set headers); if it no longer matches, the server answers `409` with the current
note in `current` and writes nothing — not even a version snapshot. A request
with no version information keeps the old last-write-wins behaviour, so older
clients are not locked out.

Timestamps are RFC3339 with millisecond precision, and `nextVersionStamp`
guarantees a save's new stamp differs from the previous one, so two saves in the
same millisecond can still be told apart.

The check is part of the write, not a step before it: the base version goes into
the `UPDATE`'s own `WHERE` clause, so when two saves race, SQLite serialises
them and the loser matches no rows. That whole save — the note row, the version
snapshot, the tags, the links and the search-index row — runs in one
transaction, which is what stops a half-applied save: a note whose text was
written but whose index row was not would stay findable under its old wording.
A `WHERE` that matched nothing rolls the transaction back and becomes the 409.

Running those derived writes together matters for a second reason. Refreshing a
note's index row is a delete followed by an insert; each statement is atomic,
the pair is not, and two saves of one note on two pooled connections used to
interleave them — the second insert colliding with the row the first had just
put back, and the save failing with a database error. The DSN therefore also
sets `_txlock=immediate`, so a transaction takes the write lock when it opens
rather than when it first writes: SQLite cannot make a read-then-write
transaction wait, and would fail it outright instead of queueing it.

### Import

`POST /api/notes/import` accepts one `.md`/`.markdown`/`.txt` file or a `.zip`
of them (20 MB per upload, 2 MB per entry, and 64 MB / 5000 notes per archive
once decompressed — a small archive can otherwise expand into an enormous one). Each file is parsed as optional YAML
front matter (`title`, `tags` as a list or comma string, `folder`, `pinned`,
`created`/`created_at`, `updated`/`updated_at`) plus a body. The title falls back to a
leading `# heading` — which is then dropped from the body — and then to the file
name.

The whole import runs in one transaction. A note whose title and body already
exist is skipped rather than duplicated, so re-importing an archive is a no-op.
Entries GreyNote will not take are reported back as skips, up to a cap: an
archive of a million junk files should not turn into a million-line response.
Tags and links are indexed as the notes are inserted, and the link graph is
resolved once at the end.

Export writes the matching format: YAML front matter followed by the body, so
export → import round-trips titles, tags, folders, pin state and timestamps.

### Editing

The editor stays a plain textarea over plain markdown; the additions are text
transforms rather than a rich-text layer, and they live in `editor.js` as pure
functions so they can be tested without a DOM:

- the toolbar wraps or unwraps the selection (`**bold**`), prefixes lines
  (headings, quotes, lists) or inserts a skeleton with the useful part selected;
- Enter inside a list repeats the marker, increments an ordered one, starts new
  task items unchecked, and clears the marker when the item was left empty;
- Tab and Shift+Tab indent and outdent the selected lines.

Task checkboxes in the preview are clickable. react-markdown gives the list item
its source position but not the checkbox inside it, so the item passes its line
number down through a context and a click rewrites exactly that line
(`toggleTaskAtLine`) and saves immediately — a checkbox that needs a separate
save does not feel like a checkbox.

The outline reads headings straight from the markdown (skipping code fences) and
jumps either the preview scroll position or the textarea caret.

Version history renders a line diff (LCS in `diff.js`) between the chosen version
and the note as it stands now, collapsing long unchanged runs, so "what would
restoring this actually change?" is answerable at a glance.

Math is `remark-math` + `rehype-katex`; mermaid diagrams render from
```` ```mermaid ```` fences and the library is imported dynamically, so the 700 kB
of mermaid only loads for a note that actually contains a diagram.

### Auto-save draft

The editor debounces writes to `localStorage` at 2 seconds after any change.
`frontend/src/drafts.js` owns the storage and the decision; the editor just
calls it. Drafts are cleared on a successful save, on an explicit discard, when
the note is trashed, and — all of them, whichever account wrote them — on
sign-out.

**Key: `greynote-draft-{userId}-{noteId}`.** localStorage belongs to the origin
rather than to the session, so a key of the note id alone meant the draft one
person left on note 7 was offered to whoever signed in next and opened *their*
note 7 — a different note with the same number.

**The draft records the note version it was taken from**, not the time it was
written. `draftStatus(draft, note)` compares that recorded `baseUpdatedAt`
against the note's current `updatedAt` and returns one of three answers:

| Answer | When | What the editor does |
|---|---|---|
| `none` | no draft, or nothing in it the note does not already say | loads the note, clears the draft |
| `restore` | the draft was taken from the note as it still stands | offers it; restoring keeps the current version |
| `diverged` | the note has changed elsewhere since the draft was taken | offers it, saying so; restoring keeps the version the draft was based on |

Restoring a diverged draft deliberately holds the *stale* `updatedAt`, so the
first save meets the ordinary `If-Match` check, comes back 409, and the user
gets the conflict panel with both copies — rather than silently overwriting
whatever the other device wrote.

The earlier test was `draft.updatedAt > note.updatedAt`, comparing a stamp the
browser wrote against one the server wrote. That asks whose clock is further
ahead: a laptop a few minutes slow lost the comparison, and its drafts were
deleted without ever being offered.

### Bulk export (ZIP)

`ExportZip` streams the response directly — it creates a `zip.Writer` wrapping `gin.Context.Writer` and writes notes one by one without buffering the full ZIP in memory. Filenames are sanitised (path-separator characters replaced with `_`, max 100 runes — counted in runes, because cutting at a byte offset can land inside a character and leave invalid UTF-8 in the archive) and de-duplicated with `(N)` suffixes. Each file carries YAML front matter; `yamlScalar` quotes values that plain YAML would misread.

The front matter carries `title`, `tags`, `folder`, `pinned`, `created` and
`updated`, and the importer reads all six back. `folder` is there because an
export that drops it cannot restore the vault it came from: the notes return,
flattened into the root, and the organisation is gone.

---

## Sharing system

### Token lifecycle

```
Note created
    │
    ▼
POST /share     → new token generated (24 bytes, base64url)
                  share_link row inserted (is_enabled=1)
    │
    ├── POST /share/disable  → is_enabled=0  (token preserved)
    │
    └── POST /share          → is_enabled=1  (same token reused)
```

The token is generated once and never rotated. Disabling and re-enabling a share link restores the original URL, which is intentional — callers who bookmarked the link can use it again.

### Password protection

Password is bcrypt-hashed and stored in `share_links.password_hash`. The `GetShared` handler checks the `X-Share-Password` request header. The frontend sends this header on password-protected share views after the user submits the password form.

Response codes from `GET /api/share/:token`:
- `200` — success
- `401 {requiresPassword: true}` — password required but not provided
- `403` — wrong password
- `410` — link has an `expires_at` in the past
- `404` — link disabled, token invalid, or note deleted

### Expiry

`expires_at` is stored as RFC3339 UTC. The frontend date picker works in local dates (`YYYY-MM-DD`) and appends `T23:59:59Z` when sending to the backend, so the link remains valid through the end of the chosen calendar day in UTC. Clearing the field sends `""`, which stores NULL (no expiry).

---

## Image handling

### Upload (`POST /api/images`)

1. Wrap the body in `http.MaxBytesReader` at 5 MB plus a little for the
   multipart framing. This comes first on purpose: `header.Size` is only known
   after Go has parsed the whole upload into memory and a temp file, so checking
   that alone means the disk has already taken whatever was sent. Over the limit
   is `413`
2. Read `file` from the multipart form
3. Reject if `header.Size > 5 MB`
4. Read first 512 bytes and call `http.DetectContentType` (sniffs magic bytes, not the client-supplied `Content-Type` header)
5. Reject if not `image/*` or if detected as `image/svg+xml` (XSS risk)
6. Seek back to start (`file.Seek(0, io.SeekStart)`)
7. Generate 16-byte random filename + extension from MIME type
8. Copy through an `io.LimitReader` at the same cap and write to `IMAGES_DIR`
9. Return `{url: "/api/images/<filename>"}`

`POST /api/notes/import` is bounded the same way, at 20 MB.

### Serving (`GET /api/images/:filename`)

- Public (no auth) so images embedded in shared notes load without a session
- `filepath.Base(c.Param("filename"))` strips any directory components before joining with `IMAGES_DIR` — prevents path traversal attacks like `/api/images/../../etc/passwd`
- The result then has to match `^[A-Za-z0-9_-]{1,64}\.[A-Za-z0-9]{1,8}$`, the shape `Upload` generates. Base alone still lets through names like `.` or `..`, which resolve to a directory, and `c.File` on a directory is a listing rather than a file; anything that is not a plausible upload name is a 404 instead
- `c.File()` sets appropriate `Content-Type` and handles range requests

### Storage location

`IMAGES_DIR` defaults to `<dir of SQLITE_PATH>/images`, placing uploaded images in the same Docker volume as the database. No docker-compose changes are needed — the volume already covers both.

---

## Frontend architecture

### State management

No external state library. Each page fetches its own data on mount. Cross-cutting auth state lives in `AuthContext` (provided by `AuthProvider` in `App.jsx`); dark mode lives in `ThemeContext`. Everything else is local `useState`.

### API calls

`apiFetch(path, {method, body})` in `api.js`:
- Always passes `credentials: "include"` (required for cookie sessions cross-origin in dev)
- Sets `Content-Type: application/json` only when a body is provided
- Throws on non-2xx responses; the caller handles errors

`apiFetch` is JSON-only, so multipart uploads go through `uploadFile(path, file)` in the same module (used by the note import) or, in the editor, a raw `fetch` with a `FormData` body. `apiFetchWithMeta` is `apiFetch` plus the response headers, for the note list's `X-Total-Count`.

### Routing

React Router v7 with `BrowserRouter`. All `/share/:token` routes render `ShareView` outside the `RequireAuth` wrapper. All other app routes are behind `RequireAuth`, which redirects to `/login` while `loading=false && me=null`.

### Theming

CSS custom properties defined in `theme.css`:
```css
:root { --color-bg: #fff; --color-text: #111; ... }
[data-theme="dark"] { --color-bg: #111; ... }
```

`ThemeProvider` toggles `document.documentElement.dataset.theme` between `""` and `"dark"`, persisting the choice in `localStorage`. All component styles use `var(--color-*)` properties — no hardcoded colour values in JSX.

### Markdown rendering

`MarkdownRenderer` wraps `ReactMarkdown` with:
- `remarkGfm` for tables, strikethrough, task lists
- `rehypeHighlight` for syntax highlighting (highlight.js `github` theme)
- A custom `pre` component (`CopyablePre`) that overlays an absolute-positioned "Copy" button

The copy button uses `preRef.current.innerText` rather than traversing the React element tree, because `rehype-highlight` wraps tokens in `<span>` elements that would produce broken output if concatenated naively.

### Command palette

`CommandPalette` loads the note list once for its idle view, then hands typing
to the server: `GET /api/notes/search?q=…&limit=30`, so the palette ranks
matches the same way the notes list does rather than inventing its own rule.
Results show:
- The title, with the typed text highlighted client-side (`<mark>`)
- Tag chips
- The server's match snippet through `Snippet` (a sliced body for the idle list,
  which has no snippet to show)

Keyboard: `↑`/`↓` to move selection, `Enter` to open, `Escape` to close. Click outside to close.

---

## Desktop client

The Electron app (`electron/`) is a desktop front end for the same REST API.

### Process split

```
renderer (sandboxed, no Node, strict CSP)
    │  window.greynote.*  — the preload bridge
    ▼
main process
    ├── ApiClient   — every HTTP call, plus the session cookie
    ├── Store       — settings.json and notes-cache.json in userData
    └── Menu / Tray / globalShortcut
```

Putting the network in the main process removes the two problems a desktop
client usually has with a cookie-session API: there is no page origin to satisfy,
and the session cookie is never reachable from page JavaScript. Bridge calls
resolve to `{ ok, data }` or `{ ok: false, error, status }` so the UI can tell a
`409` conflict from an unreachable server without unwrapping exceptions across
the boundary.

### Renderer

No framework: a 40-line `h()` helper builds elements and a small store re-renders
on change. The views are plain functions of state. Markdown goes through `marked`
and is always sanitised with DOMPurify — note bodies are user content, and the
page has no business executing anything found in one.

The rules that must match the web client — `[[wiki link]]` parsing, task toggling,
heading extraction, the version diff — are imported directly from
`frontend/src/`, not copied, so the two clients cannot drift.

### Offline

`notes:list` writes the unfiltered note list to `notes-cache.json`. When the
server cannot be reached, the app shows those notes with a retry banner instead
of bouncing a signed-in user to a login screen; editing still requires the
server, which is the honest boundary for a client with no local write log.

### Views

Notes with the editor, journal, templates, tags and folders, trash, statistics,
settings — and, for the rest of the API, a shared-link reader, the session list
and the admin user list. The sidebar hides *Users* unless `/api/me` says the
account is an admin; the server enforces that regardless, so the hiding is
courtesy rather than a control.

### Desktop affordances

Native menus and accelerators, a tray icon, a global quick-capture shortcut that
works while the window is hidden, and native dialogs for "save note as", "export
all notes", "import notes" and "insert image". Commands from all three sources
funnel into one `command` channel the renderer listens on.

Two upload paths exist because the renderer is sandboxed and has no file access:
a file dialog in the main process, and `clipboard.readImage()` for the
screenshot-then-paste case. Both post multipart bodies the main-process client
builds by hand — one small function rather than a dependency for two calls.

### Self-test

`npm run selftest` launches the real app with `--selftest`, which drives the
renderer through `window.__greynote_test__` against a running backend: sign in,
create, edit, save, preview, follow a `[[wiki link]]` to the note it names,
click every link a note can hold and check none of them moved the window, tick a
checkbox, search, provoke a `409` and resolve it, visit every screen, paste an image from the clipboard and check the server
serves the link the editor wrote, set and clear a share expiry, read its own
share link back through the shared-link view, list this computer's session,
refuse a password change with the wrong current password, refuse to close the
account without one, import a markdown file, create/promote/delete a user, then
trash and purge the note and clean up. It captures a screenshot per screen and
exits non-zero on the first failed step. `GREYNOTE_OFFLINE_CHECK=1` runs a
shorter variant that asserts the cached-notes fallback with the server stopped.

The clipboard step needs a real image: `nativeImage` silently yields an empty
image for malformed PNG bytes, and an empty clipboard image is indistinguishable
from a broken one, so the test inlines a valid 2×2 PNG and asserts the "there is
no image on the clipboard" path first.

## Android client

The Android app (`android/`) is offline-first: the UI never waits on the network,
and the network never decides whether the app is usable.

### Layers

```
Compose screens ── ViewModels ── NotesRepository ─┬─ Room (source of truth)
                                                  └─ Retrofit/OkHttp (sync)
```

`Graph` is a small service locator holding the repository and preferences — one
of each, so a DI framework would be more machinery than it earns.

### Local store

`NoteEntity` mirrors a note plus the bookkeeping sync needs:

- `updatedAt` is the server's version token (sent back as `If-Match`) and is
  never touched by a local edit;
- `localUpdatedAt` is when the user last changed the note here, and drives
  ordering so an offline edit still floats to the top;
- `dirty` marks work waiting to be pushed, `pendingDelete` a trashing that has
  not reached the server;
- `conflict` plus `serverTitle`/`serverContent`/`serverUpdatedAt` hold the losing
  side of a rejected push.

A note created offline gets a negative placeholder id; the first successful push
replaces the row with one keyed on the real id.

### Sync

`sync()` pushes then pulls:

1. **Deletes** — `DELETE /api/notes/:id` for each `pendingDelete` row. A 404 is
   success: the note is gone either way.
2. **Edits** — `PUT` with `If-Match: updatedAt`. `409` stores the server's copy
   alongside the local one and flags the conflict instead of picking a winner;
   `404` means the note was deleted elsewhere, so the local row goes.
3. **Creates** — `POST`, then the row is re-keyed to the returned id.
4. **Pull** — pages `GET /api/notes?full=1` and upserts, skipping any note that
   is dirty, conflicted or pending deletion, then deletes local rows the server
   no longer has (again skipping local work).

Conflicts surface as a badge in the list and a card in the editor with both
copies; "keep mine" re-pushes against the server's newer version token, "use
theirs" discards the local edits.

Gson happily leaves a non-null Kotlin field null when the JSON omits it, so the
API models are mapped into entities through one function that reads every string
defensively. An incomplete response degrades a field, it does not crash a sync.

### Screens

Notes list (with local search, tag and folder filters), editor (tags, folder,
preview, image upload, conflict resolution), history and sharing, trash, tags and
folders, templates, journal, statistics and settings. Anything that acts on
server-side state — trash retention, tag renames across every note, share links,
statistics — calls the API directly and says plainly when it needs a connection.

The rest of the API has a screen each: **journal** (any day, plus the days that
already have an entry), **search the server** (bm25 ranking and match snippets,
kept separate from the list's offline search so it is obvious which one needs a
connection), **signed-in devices**, **users** for admins, and a **shared link**
reader. Settings also carries import and export through the system file picker,
the password change, the About line with both versions, and account closure.

Two Android-specific notes. Closing an account or revoking this device's own
session clears the cookie jar and the Room database before navigating back to
the login screen, so nothing of the old account is left on the device. And the
server picks an importer from the *file name*, so the display name is read out
of the content URI (`OpenableColumns.DISPLAY_NAME`) and sent with the bytes;
a name the server has no importer for is refused locally, with the extensions
named, rather than coming back as an opaque 400.

### Beyond the app window

- **Share sheet**: an `ACTION_SEND` `text/plain` intent becomes a new note, with
  the subject (a browser sends the page title) as its first line.
- **Widget**: a RemoteViews home-screen widget with "new note" and "today's
  journal"; two buttons do not justify a second Compose runtime in the APK.
- **App lock**: an optional biometric-or-device-credential gate on launch, which
  degrades to no lock when the device has no screen lock configured rather than
  locking the user out of their own notes.

### A session the server cannot confirm

`checkAuth` asks `/api/me` on every start, and what it does with the answer is
the difference between an offline-first app and one that only looks like it.

A refusal and an unreachable server are not the same answer. The code used to
treat them alike — one `catch` around the call, `isAuthenticated = false` either
way — so walking out of Wi-Fi range and reopening the app produced a sign-in
screen, in front of a Room database full of the user's notes, with no way
through it until the network came back. A device round found it.

`sessionProbe` reads the three cases apart:

| What came back | What it means |
|---|---|
| 2xx naming an account | signed in; the address is remembered for next time |
| any other status | the server will not have us — signed out, stored cookie discarded |
| nothing at all | could not ask; if a session cookie for this server is on hand, carry on offline |

The offline case keeps the app usable and says so, with a banner naming the
account and explaining that changes will upload later. Admin screens stay hidden
while offline: the last answer said this account was an admin, but nothing has
confirmed that since.

The banner clears on the next sync that reaches the server. That signal is
`SyncResult.ok` rather than anything in the status text — a sync with nothing to
push produces no message at all, so reading the text would leave the banner up
until the next cold start.

### Changing the server

The server address is one setting with consequences past itself, so both
offline-capable clients treat it as more than a string swap.

The cached notes belong to the server that filled them. Their ids are its ids:
a note carried across a switch would not only show the previous library, its id
would address whatever the new server numbered the same way, so the next edit
would be pushed onto an unrelated note. Both clients therefore drop their cache
when the address actually changes, compared in canonical form — a trailing
slash alone is not a different server, and acting on one would clear the cache
for nothing.

The desktop client also drops its session cookie, since cookies there are held
per client rather than per host and would otherwise be sent to whatever address
was typed next. The Android client's cookie jar is already matched per host, so
a stored session simply does not apply to the new address; it re-asks the new
server who it is and shows the sign-in screen accordingly.

Android also says, under the field, which server is live whenever what has been
typed differs from it. A refused change otherwise leaves the screen showing an
address the app is not using, with nothing to say so once the message has faded.

The Android client has local writes the desktop does not, and those exist
nowhere else — the current server never received them, and the next one has no
idea they exist. A change is refused while any are outstanding, naming the
count. Syncing clears them; signing out discards them, which is the way through
when the old server is gone for good.

## Testing

`backend/*_test.go` drives the real router (`buildRouter`) against a temporary
SQLite file, with a helper that creates a user and a session cookie, so tests
exercise middleware, routing and SQL exactly as production does — 169 tests
covering search indexing across every write path and the LIKE fallback, the
startup rebuild decision, the trash lifecycle and retention sweep, version
pruning, image garbage collection, tag rename/merge/delete and the statistics
that count them, folder trees and moves (wildcards in a folder name included),
templates and the one-per-day journal rule, link resolution, the conflict
matrix, stable list paging, the credential rate limiter and the proxy header it
keys on, session expiry and its sweeper, upload size limits, and import parsing
plus the export→import round trip.

```bash
cd backend && make test     # go test -tags sqlite_fts5 ./...
```

Run `go test ./...` without the tag to exercise the no-FTS5 fallback path.

The frontend's pure logic — wiki links, search-snippet rendering, task toggling,
heading extraction, the toolbar transforms, the version diff, the unsaved-draft
store and the About version line — is covered by 72 Vitest tests:

```bash
cd frontend && npm test
```

The desktop client's API layer is tested against a real HTTP server (cookie
capture and replay, `If-Match`, the 409 body, query building, the plain-language
network errors, the multipart uploads byte for byte, the share-password header,
and the account/session/admin routes), alongside its settings/cache store, the
share-link parser, the server-move check and the renderer's markdown and link
policy — 75 Vitest tests. The rest of its UI is covered by the driven self-test
rather than a simulated DOM:

```bash
cd electron && npm test && npm run selftest
```

The Android sync engine is the part most able to lose data, so it is tested
against a real in-memory Room database and a real HTTP stack (MockWebServer):
offline creation, push with `If-Match`, conflict capture and both resolutions,
trashing local-only versus synced notes, pull deleting only what is safe to
delete, an incomplete listing deleting nothing, and a failed sync preserving
pending work. 83 tests in total, with DAO query coverage (search, tag, folder,
ordering), share-intent parsing, the account/session/admin/sharing calls against
MockWebServer, and the small pure helpers (share-token extraction, importable
file names, expiry stamps, journal date arithmetic, snippet splitting, the
canonical server URL, the sign-in refusal messages, how a session is read
when the server cannot be reached, and the wording of a transport failure).

Retrofit validates its annotations when a call is made, not at compile time, so
`AccountApiTest` is what catches a malformed declaration: closing an account
needs a body on a `DELETE`, which Retrofit refuses on `@DELETE` and only allows
through `@HTTP(method = "DELETE", hasBody = true)`.

```bash
make test-android          # or: cd android && JAVA_HOME=… ./gradlew :app:testDebugUnitTest
```

Everything above runs from the root with `make test`; `make e2e` adds the
hermetic Docker run described below.

The Android client has also been exercised end to end on a physical tablet
(Android 16), with the device pointed at a host backend through
`adb reverse tcp:38080 tcp:38099`: sign-in, create on device, pull from server,
offline edit and offline create followed by upload on reconnect, a real 409
conflict resolved with "keep mine", trash and restore, the share sheet, both
widget shortcuts (cold and warm start), templates, tag rename, statistics,
settings and share-link creation.

## Building and packaging

`make` at the root is the only entry point anyone needs; `scripts/` holds the
implementations so each step is also runnable on its own, and CI needs no
knowledge beyond the target names.

The scripts share `scripts/common.sh`, which carries the two pieces of local
knowledge that otherwise bite:

- **JDK discovery** — this kind of machine often has no `java` on `PATH`, but does
  have Android Studio's bundled JBR.
- **Gradle discovery** — the wrapper jar is deliberately not committed, so the
  scripts fall back to a cached distribution. They pick the *lowest* cached
  stable release that satisfies `gradle-wrapper.properties` rather than the
  newest: reaching for the newest lands on a milestone build the Android plugin
  refuses.

### What is not in the repository

Three directories in the root are runtime, not source: `data/` (the compose
volume holding `notes.db` and the uploaded images), and `images/` plus
`backend/images/`, which appear when the binary runs outside Docker because
`IMAGES_DIR` defaults to a sibling of the database. All three are ignored by an
**anchored** path, and the anchoring is the whole point: `data` is also a Kotlin
package name (`com.greynote.app.data`), and an unanchored `data/` rule once
ignored the Android source package silently — git reports nothing when a rule
swallows a file, so the mistake only surfaces as a class missing from a fresh
clone.

`scripts/check-gitignore.sh` (`make check-ignore`, part of `make test`) turns
that lesson into a check. It is pure git, so it costs a second:

1. `git ls-files -i -c` — no tracked file may match an ignore rule. This is the
   check that catches the mistake the moment it is made, while the file is still
   in the index.
2. `git check-ignore` against a list of source paths, including one that does
   not exist yet, so "could I add a file here?" is answered too.
3. The same, inverted, for build and runtime output: the binary, both `.deb`
   staging trees, `node_modules`, the Gradle output, the databases and upload
   directories, the keystores and `.env`.
4. A warning for anything in the tree that is neither tracked nor ignored.

The container build contexts are narrowed the same way: `backend/.dockerignore`
and `frontend/.dockerignore` keep a locally built binary, a stray `notes.db` or
an `images/` directory out of the image. The contexts are `./backend` and
`./frontend`, so the root `data/` is never in one to begin with.

Both `.deb` packages are assembled by hand with `dpkg-deb` under `fakeroot`,
which keeps the build free of a packaging framework:

- `greynote-server` — binary, systemd unit (hardened: `ProtectSystem=strict`, a
  dedicated user, only `/var/lib/greynote` writable), and a conffile. Purging
  leaves the database in place and says so.
- `greynote-desktop` — the Electron runtime plus the app in `resources/app`, a
  launcher, a desktop entry and a generated icon. `chrome-sandbox` is packaged
  `4755 root:root`, without which Electron refuses to start on a kernel that
  disallows unprivileged user namespaces.

## End-to-end testing

`make e2e` (`scripts/e2e.sh`) runs the backend suite hermetically:

```
docker compose -f e2e/docker-compose.yml
    backend  ← built from backend/Dockerfile, /data on tmpfs, healthchecked
    tests    ← golang:1.22-alpine running e2e/ against http://backend:8080
```

Nothing is installed on the host, no port is published, the database starts
empty every run, and the stack is torn down with its volumes whether the suite
passes or fails (`KEEP_STACK=1` keeps it up for poking at). On failure the script
prints the server's log before exiting non-zero.

The suite talks to the API and nothing else — no database access, no fixtures
written behind the server's back — so it tests the same surface a client uses,
against the same image that would be deployed. It also asserts that the image was
built with FTS5, which a plain `go build` would silently drop.

### The route inventory

`e2e/guards_test.go` holds the inventory: every route `buildRouter` registers,
with whether it is public, needs a session, or needs an admin. Three things hang
off it.

1. **Counts are a tripwire.** `TestRouteInventoryIsComplete` fails when the
   number of public, authenticated or admin routes changes, so adding an
   endpoint to the server means adding it here.
2. **Guards are checked route by route.** Every authenticated route is called
   with no cookie and must answer 401; every admin route is called with a plain
   session and must answer 403. No endpoint can quietly ship unguarded.
3. **Coverage is enforced after the run.** The harness records the route each
   request hit (`recordRoute`, normalising `/api/notes/12/versions/3` back to
   `/api/notes/:id/versions/:vid`). When the suite finishes, `TestMain` fails the
   run if any inventoried route was never called. Requests made by the guard
   tests are excluded — bouncing off a 401 is not coverage of an endpoint — and
   a `-run` filter stands the gate down, since that deliberately picks a subset.

The tests that keep it honest are grouped by the surface they cover:
`e2e_test.go` (health and auth, the note lifecycle, search and filters, tags,
folders and links, templates and the journal, sharing, images and
import/export, account isolation, statistics, the version stamp),
`accounts_test.go` (admin user management, password change, account closure,
sessions), `library_test.go` (the tag catalogue, folder deletion, template
editing, journal day lookup, emptying the trash, reading a version, disabling a
share link, paging) and `guards_test.go` (the inventory, the guard matrix,
CORS).

Destructive tests — revoking a session, changing a password, closing an account,
emptying the trash — work on a throwaway account created through the admin API
(`newAccount`), so they cannot disturb the shared admin login the rest of the
suite uses, and their counts are exact rather than "at least".

## Security considerations

| Concern | Approach |
|---|---|
| Password storage | bcrypt default cost (10 rounds) |
| Session tokens | 32 bytes of `crypto/rand`, base64url — 256 bits of entropy |
| Share link tokens | 24 bytes of `crypto/rand` — 192 bits of entropy |
| Cookie flags | `HttpOnly` (no JS access), `SameSite=Lax` (CSRF mitigation), `Secure` configurable |
| CORS | Strict allowlist (`FRONTEND_ORIGIN`); credentials only to the exact origin |
| Image upload MIME | `http.DetectContentType` (magic bytes), not client `Content-Type`; SVG rejected |
| Path traversal | `filepath.Base()` strips directory components before serving images |
| Account deletion | Password re-confirmation required; all data cascade-deleted in a transaction |
| Admin gate | `AdminRequired` middleware checks `is_admin` on every admin request (not just at login) |
| SQL injection | All queries use `?` placeholders via `database/sql` |
| Search injection | Query terms are reduced to letters and digits before being handed to FTS5 |
| Snippet injection | Search matches are marked with control characters, never HTML |
| Cross-user data | Tag, link, search and trash operations are all scoped by `user_id`; link resolution never crosses users |
| Credential guessing | Failed sign-ins and share-password checks are counted per caller and per share link; refused with 429 past the budget, checked before the bcrypt comparison |
| Account enumeration | A sign-in at an unknown address is compared against a decoy hash, so the reply and its cost match a wrong password |
| Proxy headers | `X-Forwarded-For` is believed only from `TRUSTED_PROXIES`, which is empty by default |
| Request body size | `MaxBytesReader` caps image and import uploads before Go spools them to disk |

### Known limitations

- Images belonging to a purged note are not deleted from disk until the sweeper runs
- Uploaded images are served without auth — anyone with the direct URL can access them (intentional for shared-note embedding, but means images are not truly private)
- The backend container speaks plain HTTP — put a TLS-terminating proxy in front of it for anything exposed (the frontend container's nginx serves the web client and proxies `/api`, but does not terminate TLS either)
- Rate limiting is per process and held in memory, so it resets on restart and does not add up across instances
- A trusted proxy is trusted completely: if the backend port is reachable from somewhere other than that proxy, a caller there can set `X-Forwarded-For` itself
