package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type statsDTO struct {
	TotalNotes    int          `json:"totalNotes"`
	TotalWords    int          `json:"totalWords"`
	TopTags       []tagCount   `json:"topTags"`
	NotesPerMonth []monthCount `json:"notesPerMonth"`
}

func (e *testEnv) stats(cookie *http.Cookie) statsDTO {
	e.t.Helper()
	var out statsDTO
	e.do(http.MethodGet, "/api/notes/stats", nil, cookie).expect(http.StatusOK).decode(&out)
	return out
}

// tagCounts flattens the chart into a map for the assertions that do not care
// about order.
func tagCounts(stats statsDTO) map[string]int {
	out := map[string]int{}
	for _, t := range stats.TopTags {
		out[t.Tag] = t.Count
	}
	return out
}

func TestStatsCountsTagUsage(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-tags@example.com")

	env.createNote(cookie, "One", "body", "work,urgent")
	env.createNote(cookie, "Two", "body", "work")
	env.createNote(cookie, "Three", "body", "personal")

	got := tagCounts(env.stats(cookie))
	want := map[string]int{"work": 2, "urgent": 1, "personal": 1}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for tag, count := range want {
		if got[tag] != count {
			t.Errorf("%q counted %d, want %d", tag, got[tag], count)
		}
	}
}

// The statistics page and the tag manager are two views of one thing; they must
// not be able to disagree about it.
func TestStatsAgreesWithTheTagList(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-agree@example.com")

	env.createNote(cookie, "One", "body", "alpha,beta")
	env.createNote(cookie, "Two", "body", "alpha")
	id := env.createNote(cookie, "Three", "body", "beta,gamma")
	env.do(http.MethodDelete, "/api/notes/"+itoa(id), nil, cookie).expect(http.StatusNoContent)

	var listed []tagDTO
	env.do(http.MethodGet, "/api/tags", nil, cookie).expect(http.StatusOK).decode(&listed)

	fromStats := tagCounts(env.stats(cookie))
	for _, tag := range listed {
		// The tag list keeps a tag that only trashed notes carry, with a count
		// of zero; the chart leaves those out rather than drawing empty bars.
		if tag.Count == 0 {
			if _, ok := fromStats[tag.Name]; ok {
				t.Errorf("%q is used by no live note but appears in the chart", tag.Name)
			}
			continue
		}
		if fromStats[tag.Name] != tag.Count {
			t.Errorf("%q: stats says %d, the tag list says %d", tag.Name, fromStats[tag.Name], tag.Count)
		}
	}
}

func TestStatsIgnoresTrashedNotes(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-trash@example.com")

	env.createNote(cookie, "Kept", "body", "shared")
	id := env.createNote(cookie, "Gone", "body", "shared,only-here")
	env.do(http.MethodDelete, "/api/notes/"+itoa(id), nil, cookie).expect(http.StatusNoContent)

	got := tagCounts(env.stats(cookie))
	if got["shared"] != 1 {
		t.Errorf("shared counted %d, want 1 — the trashed note should not count", got["shared"])
	}
	if _, ok := got["only-here"]; ok {
		t.Error("a tag carried only by a trashed note is in the chart")
	}
}

func TestStatsTagsAreScopedToTheUser(t *testing.T) {
	env := newTestEnv(t)
	_, alice := env.user("stats-alice@example.com")
	_, bob := env.user("stats-bob@example.com")

	env.createNote(alice, "Hers", "body", "shared")
	env.createNote(bob, "His", "body", "shared")
	env.createNote(bob, "His other", "body", "shared")

	if got := tagCounts(env.stats(alice))["shared"]; got != 1 {
		t.Errorf("alice sees a count of %d, want only her own note", got)
	}
	if got := tagCounts(env.stats(bob))["shared"]; got != 2 {
		t.Errorf("bob sees a count of %d, want 2", got)
	}
}

// A chart that reorders itself between refreshes looks like the data moved.
func TestStatsTopTagsAreOrderedAndStable(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-order@example.com")

	// "beta" twice, the rest once each, so most of the list is tied.
	env.createNote(cookie, "One", "body", "beta,delta")
	env.createNote(cookie, "Two", "body", "beta,alpha")
	env.createNote(cookie, "Three", "body", "charlie")

	first := env.stats(cookie).TopTags
	if len(first) != 4 {
		t.Fatalf("got %d tags, want 4", len(first))
	}
	if first[0].Tag != "beta" || first[0].Count != 2 {
		t.Errorf("most-used tag is %+v, want beta with 2", first[0])
	}
	// The ties come back in name order.
	for i, want := range []string{"beta", "alpha", "charlie", "delta"} {
		if first[i].Tag != want {
			t.Fatalf("position %d is %q, want %q (full list: %+v)", i, first[i].Tag, want, first)
		}
	}

	for i := 0; i < 5; i++ {
		again := env.stats(cookie).TopTags
		for j := range first {
			if again[j] != first[j] {
				t.Fatalf("the chart reordered between calls: %+v then %+v", first, again)
			}
		}
	}
}

func TestStatsCapsTheTagChart(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-cap@example.com")

	tags := make([]string, 0, statsMaxTags+5)
	for i := 0; i < statsMaxTags+5; i++ {
		tags = append(tags, fmt.Sprintf("tag-%02d", i))
	}
	for _, tag := range tags {
		env.createNote(cookie, "Note "+tag, "body", tag)
	}

	top := env.stats(cookie).TopTags
	if len(top) != statsMaxTags {
		t.Fatalf("chart has %d bars, want the cap of %d", len(top), statsMaxTags)
	}
	// All counts are 1, so the cap falls on the name order.
	if top[0].Tag != "tag-00" || top[statsMaxTags-1].Tag != fmt.Sprintf("tag-%02d", statsMaxTags-1) {
		t.Errorf("the cap cut an arbitrary set: first %q, last %q", top[0].Tag, top[statsMaxTags-1].Tag)
	}
}

// note_tags is where a note's tags live; notes.tags is a copy kept for the API.
// Where the two disagree — a database written by an older build — the chart
// must follow the one the tag manager follows.
func TestStatsFollowsTheJoinTableNotTheCopy(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-drift@example.com")

	id := env.createNote(cookie, "Note", "body", "real")
	if _, err := env.DB.Exec(`UPDATE notes SET tags = 'invented' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}

	got := tagCounts(env.stats(cookie))
	if got["real"] != 1 {
		t.Errorf("the tag on the note is counted %d times, want 1", got["real"])
	}
	if _, ok := got["invented"]; ok {
		t.Error("the chart counted a tag from the denormalised copy")
	}
}

func TestStatsWithoutTagsReportsAnEmptyChart(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-empty@example.com")

	env.createNote(cookie, "Untagged", "a few words here", "")

	stats := env.stats(cookie)
	if stats.TotalNotes != 1 {
		t.Errorf("totalNotes = %d, want 1", stats.TotalNotes)
	}
	if stats.TotalWords != 4 {
		t.Errorf("totalWords = %d, want 4", stats.TotalWords)
	}
	if len(stats.TopTags) != 0 {
		t.Errorf("topTags = %+v, want empty", stats.TopTags)
	}
	// An empty list, never null: the chart iterates it.
	body := env.do(http.MethodGet, "/api/notes/stats", nil, cookie).expect(http.StatusOK).Body
	if !strings.Contains(string(body), `"topTags":[]`) {
		t.Errorf("topTags should serialise as [], got %s", body)
	}
}

// Renaming or merging tags goes through note_tags, so the chart follows along.
func TestStatsFollowsATagRename(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.user("stats-rename@example.com")

	env.createNote(cookie, "One", "body", "old")
	env.createNote(cookie, "Two", "body", "old")

	env.do(http.MethodPut, "/api/tags/old", gin.H{"name": "new"}, cookie).expect(http.StatusOK)

	got := tagCounts(env.stats(cookie))
	if got["new"] != 2 {
		t.Errorf("new tag counted %d, want 2", got["new"])
	}
	if _, ok := got["old"]; ok {
		t.Error("the old tag name is still in the chart")
	}
}
