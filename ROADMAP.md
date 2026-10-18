# GreyNote — open findings and ideas

Written after a full read of the backend, the three clients and the deployment.
The defects that were fixed in that pass are not repeated here; this is what is
left and what would be worth building next.

---

## Open findings

Ordered by how much they can cost someone, not by effort. Six entries have
since been implemented and are no longer listed: rate limiting for login and
share passwords (DESIGN.md → *Rate limiting*), the two draft-cache defects —
drafts shared between accounts on one browser, and drafts discarded when the
device clock ran behind the server (`frontend/src/drafts.js`) — the stale note
cache left behind when a client is pointed at a different server (DESIGN.md →
*Changing the server*), the row-by-row search-index rebuild at startup
(DESIGN.md → *What happens at startup*), and the statistics page counting tags
from the denormalised copy instead of the join table (DESIGN.md → *Tags*).

### 1. `/api/images/:filename` is unauthenticated by design, and that is worth stating

Images are served publicly so they render inside a shared note. The file names
are 16 random bytes, so they are not enumerable, but an image uploaded to a
private note is readable by anyone who has ever seen its URL, forever — there is
no way to revoke it. That is a defensible trade for a self-hosted app, but it is
not written down anywhere a user would find it.

---

## Features worth building

### Tier 1 — the gaps a daily user hits first

**Full-text search over the trash and over version history.**
Search covers live notes only. The one time someone really needs search is when
they know they wrote something and cannot find it — which is exactly when it is
in the trash or in a version they replaced. A `?include=trash,versions` on the
search endpoint, with the result saying which it came from.

**Saved searches / smart folders.**
Tag filters and folder filters already compose in the URL. Letting a user name a
combination (`tag=work AND folder=Projects`, or a search string) and pin it to
the sidebar turns that into an organising tool rather than a one-shot filter.

**Note templates applied to an existing note.**
`POST /api/templates/:id/apply` only creates a new note. Inserting a template at
the cursor of a note already open is the more common gesture — a meeting-notes
skeleton appended to today's journal, a checklist dropped into a project note.

**Attachments, not just images.**
The upload endpoint takes images and rejects everything else. A note that cannot
hold the PDF it is about sends the user back to a file manager. The same storage,
GC and reference-counting already written for images generalises; what it needs
is a content-type allow-list, a download name and a `[label](url)` insert
instead of `![](url)`.

**Export in one archive with the folder tree.**
The export now carries the folder in front matter, but the zip is still flat with
`(1)`-suffixed duplicates. Writing `Work/Projects/Note.md` into the archive makes
the export openable directly in Obsidian or a plain editor — and makes the
backup self-describing.

### Tier 2 — multi-device and collaboration

**Per-note sharing with another account, not just a public link.**
The share link is all-or-nothing and anonymous. A self-hosted instance with a
handful of accounts wants "share this note with bob@", read-only or editable,
appearing in Bob's list with the owner named. The `share_links` table already
carries the per-note grant; this is a second kind of row next to it.

**A sync endpoint that takes a cursor.**
Every client currently pulls the whole library and diffs it locally — which is
what made the paging bug a data-loss bug. `GET /api/notes/changes?since=<stamp>`
returning creates, updates and tombstones would make sync incremental, remove
the full-list scan from every Android sync, and make "deleted on the server"
something the server *says* rather than something the client infers.

That needs tombstones: a purge currently removes the row outright, so there is
nothing left to tell a client the note is gone.

**Offline editing in the web client.**
The Android client edits offline and reconciles; the web client needs the network
for everything but the autosaved draft. A service worker plus IndexedDB would
bring it to parity, and the conflict handling (`If-Match`, the 409 payload) is
already built and tested.

### Tier 3 — the things that make it feel finished

**A graph view of the wiki links.**
`note_links` already holds the resolved graph with backlinks. A force-directed
view over `/api/notes/:id/links` extended to two hops is a small amount of code
on top of data that is already maintained on every save.

**Encrypted notes.**
A per-note passphrase, encrypted client-side, so the server stores ciphertext.
It breaks search and preview for those notes — which is the honest trade and
worth stating in the UI rather than designing around.

**Webhooks or an outbound feed.**
A self-hosted notes server is a natural source of events: note created, daily
entry opened, tag added. One configurable URL posted to on change makes GreyNote
scriptable without an API poller.

**A read-only public "digest" view.**
A share link publishes one note. Publishing a *folder* or a *tag* as a small
static index — a blog, a wiki, a handbook — is the same machinery with a
listing page on top, and the markdown renderer is already written three times
over.

**Keyboard-first command palette actions.**
`Ctrl+K` searches notes. Extending it to actions — "move to folder", "add tag",
"open template", "toggle pin" — is what turns it from a jump list into the way
the app is driven.

### Infrastructure

**CI.** There is a `Makefile` that runs every suite and a hermetic Docker e2e,
and nothing that runs them. A GitHub Actions workflow calling `make test` and
`make e2e` on push is an afternoon and catches the class of regression this
review found by hand.

**A desktop e2e in CI.** `npm run selftest` drives the real Electron window but
needs a display; `xvfb-run` makes it a CI job.

**Backups.** The whole state is one SQLite file plus an images directory, which
is the app's best property and is currently undocumented. A `greynote backup`
subcommand doing `VACUUM INTO` plus a tar of the images would make that property
usable.
