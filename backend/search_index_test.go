package main

import (
	"net/http"
	"testing"
)

// requireFTS skips a test that has nothing to say in the scanning fallback.
//
// Call it after newTestEnv: ftsEnabled is a package global that initSearch
// sets, so asking before the first environment exists reads the zero value and
// skips a test that should have run.
func requireFTS(t *testing.T) {
	t.Helper()
	if !ftsEnabled {
		t.Skip("the search index only exists with FTS5 (build with -tags sqlite_fts5)")
	}
}

// indexedCount is how many rows the index holds.
func (e *testEnv) indexedCount() int {
	e.t.Helper()
	var n int
	if err := e.DB.QueryRow(`SELECT COUNT(*) FROM notes_fts`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *testEnv) storedIndexVersion() string {
	e.t.Helper()
	v, err := metaGet(e.DB, metaSearchIndexVersion)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

// sentinel replaces one note's index row with text the note does not contain.
// Searching for it afterwards says whether the index was rebuilt: a rebuild
// takes the text from the notes table and the sentinel disappears. The row
// count is unchanged, so the agreement check still passes.
func (e *testEnv) poisonIndex(noteID int64, text string) {
	e.t.Helper()
	if _, err := e.DB.Exec(`DELETE FROM notes_fts WHERE rowid = ?`, noteID); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.DB.Exec(
		`INSERT INTO notes_fts(rowid, title, content, tags) VALUES(?,?,?,'')`,
		noteID, text, text); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) searchHits(cookie *http.Cookie, query string) int {
	e.t.Helper()
	var out struct {
		Results []searchHit `json:"results"`
	}
	e.do(http.MethodGet, "/api/notes/search?q="+query, nil, cookie).
		expect(http.StatusOK).decode(&out)
	return len(out.Results)
}

func TestIndexIsBuiltFromTheNotesTable(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-build@example.com")

	env.createNote(cookie, "Kept", "findable body", "")
	trashed := env.createNote(cookie, "Trashed", "findable body", "")
	env.do(http.MethodDelete, "/api/notes/"+itoa(trashed), nil, cookie).expect(http.StatusNoContent)

	// Throw the index away entirely, as a database from before it existed would.
	if _, err := env.DB.Exec(`DELETE FROM notes_fts`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Exec(`DELETE FROM meta WHERE key = ?`, metaSearchIndexVersion); err != nil {
		t.Fatal(err)
	}

	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}

	if got := env.indexedCount(); got != 1 {
		t.Errorf("index holds %d rows, want only the live note", got)
	}
	if got := env.searchHits(cookie, "findable"); got != 1 {
		t.Errorf("search returned %d hits, want 1", got)
	}
	if got := env.storedIndexVersion(); got != searchIndexVersion {
		t.Errorf("stored index version = %q, want %q", got, searchIndexVersion)
	}
}

// The point of the change: a start that has nothing to do does nothing.
func TestStartupLeavesACurrentIndexAlone(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-skip@example.com")

	id := env.createNote(cookie, "Note", "ordinary body", "")
	env.poisonIndex(id, "zzsentinelzz")

	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}

	if got := env.searchHits(cookie, "zzsentinelzz"); got != 1 {
		t.Error("the index was rebuilt even though it reported itself current")
	}
}

func TestStartupRebuildsWhenTheVersionMovedOn(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-version@example.com")

	id := env.createNote(cookie, "Note", "ordinary body", "")
	env.poisonIndex(id, "zzsentinelzz")
	if err := metaSet(env.DB, metaSearchIndexVersion, "an older build"); err != nil {
		t.Fatal(err)
	}

	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}

	if got := env.searchHits(cookie, "zzsentinelzz"); got != 0 {
		t.Error("a stale index version should have forced a rebuild")
	}
	if got := env.searchHits(cookie, "ordinary"); got != 1 {
		t.Errorf("after the rebuild the note is not findable (%d hits)", got)
	}
	if got := env.storedIndexVersion(); got != searchIndexVersion {
		t.Errorf("stored index version = %q, want %q", got, searchIndexVersion)
	}
}

// An index written by an older build could be short of rows. Counting catches
// that without comparing the tables row by row.
func TestStartupHealsAnIndexMissingRows(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-missing@example.com")

	env.createNote(cookie, "First", "alpha body", "")
	id := env.createNote(cookie, "Second", "beta body", "")
	if _, err := env.DB.Exec(`DELETE FROM notes_fts WHERE rowid = ?`, id); err != nil {
		t.Fatal(err)
	}

	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}

	if got := env.searchHits(cookie, "beta"); got != 1 {
		t.Errorf("the missing note is still not indexed (%d hits)", got)
	}
}

// And it could hold rows for notes that are gone, which is how a purged note's
// text used to survive its deletion.
func TestStartupHealsAnIndexHoldingRowsForMissingNotes(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-extra@example.com")

	env.createNote(cookie, "Only note", "alpha body", "")
	if _, err := env.DB.Exec(
		`INSERT INTO notes_fts(rowid, title, content, tags) VALUES(9999,'Ghost','zzghostzz','')`,
	); err != nil {
		t.Fatal(err)
	}

	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}

	if got := env.indexedCount(); got != 1 {
		t.Errorf("index holds %d rows, want 1", got)
	}
	if got := env.searchHits(cookie, "zzghostzz"); got != 0 {
		t.Error("text from a note that no longer exists is still indexed")
	}
}

// Trashing and restoring go through the index on their own; a restart must not
// be what makes them take effect.
func TestIndexFollowsTrashAndRestoreWithoutARestart(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-trash@example.com")

	id := env.createNote(cookie, "Note", "zzfindablezz", "")
	env.do(http.MethodDelete, "/api/notes/"+itoa(id), nil, cookie).expect(http.StatusNoContent)
	if got := env.searchHits(cookie, "zzfindablezz"); got != 0 {
		t.Error("a trashed note is still findable")
	}

	env.do(http.MethodPost, "/api/notes/"+itoa(id)+"/restore", nil, cookie).expect(http.StatusNoContent)
	if got := env.searchHits(cookie, "zzfindablezz"); got != 1 {
		t.Error("a restored note is not findable again")
	}

	// And a restart agrees with what the running server already did.
	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}
	if got := env.searchHits(cookie, "zzfindablezz"); got != 1 {
		t.Error("the restart disagreed with the running server")
	}
}

func TestIndexSurvivesARestartAfterAnImport(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-import@example.com")

	archive := zipArchive(t, map[string]string{
		"one.md": "---\ntitle: One\n---\n\nzzimportedzz alpha",
		"two.md": "---\ntitle: Two\n---\n\nzzimportedzz beta",
	})
	env.upload("/api/notes/import", "notes.zip", archive, cookie).expect(http.StatusOK)

	if got := env.searchHits(cookie, "zzimportedzz"); got != 2 {
		t.Fatalf("imported notes are not findable (%d hits)", got)
	}
	if err := initSearch(env.DB); err != nil {
		t.Fatal(err)
	}
	if got := env.searchHits(cookie, "zzimportedzz"); got != 2 {
		t.Errorf("after a restart only %d of 2 imported notes are findable", got)
	}
}

// Without FTS5 there is no index to version, and nothing should be recorded as
// though there were.
func TestWithoutFTSNothingIsRecorded(t *testing.T) {
	env := newTestEnv(t)

	original := ftsEnabled
	ftsEnabled = false
	defer func() { ftsEnabled = original }()

	if _, err := env.DB.Exec(`DELETE FROM meta WHERE key = ?`, metaSearchIndexVersion); err != nil {
		t.Fatal(err)
	}
	// Scanning search still answers, which is the fallback's whole job.
	_, cookie := env.user("no-fts@example.com")
	env.createNote(cookie, "Note", "zzscannedzz body", "")
	if got := env.searchHits(cookie, "zzscannedzz"); got != 1 {
		t.Errorf("the scanning fallback returned %d hits, want 1", got)
	}
}

// meta is ordinary bookkeeping; it should behave like it.
func TestMetaRoundTrips(t *testing.T) {
	env := newTestEnv(t)

	got, err := metaGet(env.DB, "never-set")
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Errorf("an unset key read back as %q", got)
	}

	if err := metaSet(env.DB, "k", "first"); err != nil {
		t.Fatal(err)
	}
	if err := metaSet(env.DB, "k", "second"); err != nil {
		t.Fatal(err)
	}
	got, err = metaGet(env.DB, "k")
	if err != nil {
		t.Fatal(err)
	}
	if got != "second" {
		t.Errorf("value = %q, want the second write", got)
	}
}

// A rebuild is one transaction, so a database that was mid-rebuild when the
// process died comes back either fully indexed or not marked as indexed at all
// — never marked current while half full.
func TestRebuildIsAllOrNothing(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, cookie := env.user("index-atomic@example.com")
	for i := 0; i < 5; i++ {
		env.createNote(cookie, "Note", "zzbodyzz", "")
	}

	if _, err := env.DB.Exec(`DELETE FROM meta WHERE key = ?`, metaSearchIndexVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Exec(`DELETE FROM notes_fts`); err != nil {
		t.Fatal(err)
	}
	if err := rebuildSearchIndex(env.DB); err != nil {
		t.Fatal(err)
	}

	if got := env.indexedCount(); got != 5 {
		t.Errorf("index holds %d rows, want 5", got)
	}
	if env.storedIndexVersion() != searchIndexVersion {
		t.Error("a finished rebuild did not record the version")
	}
	if got := env.searchHits(cookie, "zzbodyzz"); got != 5 {
		t.Errorf("search returned %d hits, want 5", got)
	}
}

// The agreement check must not mistake another user's notes for missing rows.
func TestIndexCountsEveryUser(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)
	_, alice := env.user("index-alice@example.com")
	_, bob := env.user("index-bob@example.com")

	env.createNote(alice, "Hers", "zzsharedwordzz", "")
	env.createNote(bob, "His", "zzsharedwordzz", "")

	current, err := searchIndexIsCurrent(env.DB)
	if err != nil {
		t.Fatal(err)
	}
	if !current {
		t.Fatal("a freshly written index reports itself out of date")
	}

	if got := env.searchHits(alice, "zzsharedwordzz"); got != 1 {
		t.Errorf("alice sees %d hits, want only her own", got)
	}
	if got := env.searchHits(bob, "zzsharedwordzz"); got != 1 {
		t.Errorf("bob sees %d hits, want only his own", got)
	}
}

// Admin deletion drops a user's notes from the index; the count check must
// agree with that rather than calling the index broken on the next start.
func TestIndexAgreesAfterAUserIsDeleted(t *testing.T) {
	env := newTestEnv(t)
	requireFTS(t)

	adminID, admin := env.user("index-admin@example.com")
	if _, err := env.DB.Exec(`UPDATE users SET is_admin = 1 WHERE id = ?`, adminID); err != nil {
		t.Fatal(err)
	}
	victimID, victim := env.user("index-victim@example.com")
	env.createNote(victim, "Theirs", "zzgonesoonzz", "")
	env.createNote(admin, "Mine", "zzkeptzz", "")

	env.do(http.MethodDelete, "/api/admin/users/"+itoa(victimID), nil, admin).
		expect(http.StatusNoContent)

	current, err := searchIndexIsCurrent(env.DB)
	if err != nil {
		t.Fatal(err)
	}
	if !current {
		t.Error("the index was left out of step by a user deletion")
	}
	if got := env.searchHits(admin, "zzkeptzz"); got != 1 {
		t.Errorf("the surviving note is not findable (%d hits)", got)
	}
}
