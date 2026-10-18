package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// setFolder puts an existing note in a folder.
func (e *testEnv) setFolder(cookie *http.Cookie, id int64, folder string) {
	e.t.Helper()
	n := e.getNote(cookie, id)
	e.do(http.MethodPut, fmt.Sprintf("/api/notes/%d", id), gin.H{
		"title": n.Title, "content": n.Content, "tags": n.Tags, "folder": folder,
	}, cookie).expect(http.StatusOK)
}

// A folder name is user text. "_" and "%" are LIKE wildcards, so a rename that
// builds its pattern from the name unescaped drags unrelated folders with it.
func TestFolderRenameIgnoresLikeWildcards(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("folders-like@example.com")

	target := env.createNote(cookie, "in the underscore folder", "body", "")
	bystander := env.createNote(cookie, "in a lookalike folder", "body", "")
	env.setFolder(cookie, target, "Q1_notes/deep")
	env.setFolder(cookie, bystander, "Q1Xnotes/deep")

	env.do(http.MethodPut, "/api/folders", gin.H{"from": "Q1_notes", "to": "Archive"}, cookie).
		expect(http.StatusOK)

	if got := env.getNote(cookie, target).Folder; got != "Archive/deep" {
		t.Errorf("renamed note folder = %q, want Archive/deep", got)
	}
	if got := env.getNote(cookie, bystander).Folder; got != "Q1Xnotes/deep" {
		t.Errorf("bystander folder = %q, want it untouched", got)
	}
}

func TestFolderDeleteIgnoresLikeWildcards(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("folders-like-delete@example.com")

	target := env.createNote(cookie, "percent folder", "body", "")
	bystander := env.createNote(cookie, "lookalike folder", "body", "")
	env.setFolder(cookie, target, "50%/deep")
	env.setFolder(cookie, bystander, "50off/deep")

	env.do(http.MethodDelete, "/api/folders?path=50%25", nil, cookie).expect(http.StatusOK)

	if got := env.getNote(cookie, target).Folder; got != "" {
		t.Errorf("deleted-folder note = %q, want root", got)
	}
	if got := env.getNote(cookie, bystander).Folder; got != "50off/deep" {
		t.Errorf("bystander folder = %q, want it untouched", got)
	}
}

func TestRecursiveFolderFilterIgnoresLikeWildcards(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("folders-like-filter@example.com")

	inside := env.createNote(cookie, "inside", "body", "")
	outside := env.createNote(cookie, "outside", "body", "")
	env.setFolder(cookie, inside, "a_b/deep")
	env.setFolder(cookie, outside, "axb/deep")

	notes := env.listNotes(cookie, "?folder=a_b&recursive=1")
	if len(notes) != 1 || notes[0].ID != inside {
		t.Fatalf("recursive filter returned %d notes, want only the one inside a_b", len(notes))
	}
}

// Paging without a tiebreaker can return one note twice and never show another
// when several share an updated_at.
func TestListPagingIsStableAcrossEqualTimestamps(t *testing.T) {
	env := newTestEnv(t)
	userID, cookie := env.user("paging@example.com")

	// Written straight to the database so every note carries the same stamp.
	stamp := nowRFC3339()
	for i := 0; i < 10; i++ {
		if _, err := env.DB.Exec(
			`INSERT INTO notes(user_id, title, content, tags, folder, is_pinned, created_at, updated_at)
			 VALUES(?,?,'','','',0,?,?)`,
			userID, fmt.Sprintf("note %02d", i), stamp, stamp,
		); err != nil {
			t.Fatal(err)
		}
	}

	seen := map[int64]bool{}
	for offset := 0; offset < 10; offset += 3 {
		for _, n := range env.listNotes(cookie, fmt.Sprintf("?limit=3&offset=%d", offset)) {
			if seen[n.ID] {
				t.Fatalf("note %d came back on two pages", n.ID)
			}
			seen[n.ID] = true
		}
	}
	if len(seen) != 10 {
		t.Fatalf("paged over %d of 10 notes", len(seen))
	}
}

func TestChangePasswordRevokesOtherSessions(t *testing.T) {
	env := newTestEnv(t)
	userID, cookie := env.user("rotate@example.com")

	// A second device for the same account.
	token, err := randomTokenURLSafe(32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Exec(
		`INSERT INTO sessions(user_id, token, expires_at, created_at) VALUES(?,?,?,?)`,
		userID, token, formatRFC3339(time.Now().Add(time.Hour)), nowRFC3339(),
	); err != nil {
		t.Fatal(err)
	}
	other := &http.Cookie{Name: env.Cfg.CookieName, Value: token}
	env.do(http.MethodGet, "/api/me", nil, other).expect(http.StatusOK)

	env.do(http.MethodPut, "/api/account/password", gin.H{
		"currentPassword": "password123", "newPassword": "a-longer-one",
	}, cookie).expect(http.StatusNoContent)

	env.do(http.MethodGet, "/api/me", nil, other).expect(http.StatusUnauthorized)
	env.do(http.MethodGet, "/api/me", nil, cookie).expect(http.StatusOK)
}

func TestExpiredSessionsAreHiddenAndSwept(t *testing.T) {
	env := newTestEnv(t)
	userID, cookie := env.user("sessions@example.com")

	if _, err := env.DB.Exec(
		`INSERT INTO sessions(user_id, token, expires_at, created_at) VALUES(?,?,?,?)`,
		userID, "stale-token", formatRFC3339(time.Now().Add(-time.Hour)), nowRFC3339(),
	); err != nil {
		t.Fatal(err)
	}

	var listed []struct {
		ID int64 `json:"id"`
	}
	env.do(http.MethodGet, "/api/sessions", nil, cookie).expect(http.StatusOK).decode(&listed)
	if len(listed) != 1 {
		t.Fatalf("listed %d sessions, want only the live one", len(listed))
	}

	if _, err := purgeExpiredSessions(env.DB); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := env.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token = 'stale-token'`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Error("the sweeper left an expired session behind")
	}
}

func TestServeRejectsNamesItNeverIssued(t *testing.T) {
	env := newTestEnv(t)
	for _, name := range []string{".", "..", "notes.db", "a/b"} {
		res := env.do(http.MethodGet, "/api/images/"+name, nil, nil)
		if res.Code != http.StatusNotFound {
			t.Errorf("GET /api/images/%s = %d, want 404", name, res.Code)
		}
	}
}

// A title longer than the filename cap must not be cut inside a character.
func TestSanitizeFilenameCutsOnRuneBoundaries(t *testing.T) {
	long := ""
	for i := 0; i < 120; i++ {
		long += "é"
	}
	out := sanitizeFilename(long)
	if len([]rune(out)) != 100 {
		t.Fatalf("kept %d runes, want 100", len([]rune(out)))
	}
	for i, r := range out {
		if r == '�' {
			t.Fatalf("invalid UTF-8 at byte %d of %q", i, out)
		}
	}
}
