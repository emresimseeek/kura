package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestSameWord(t *testing.T) {
	for _, tc := range []struct {
		one, two string
		want     bool
	}{
		{"page", "pages", true},
		{"reporting", "report", true},
		{"filter", "filtre", true},
		{"color", "colour", true},
		{"giriş", "girişi", true},
		{"bildirimler", "bildirimi", true},
		{"SAYFA", "sayfaları", true},
		{"ışık", "ışıklar", true},
		{"map", "maps", false},
		{"commit", "comment", false},
		{"note", "notification", false},
		{"board", "bored", false},
		{"v13", "v14", false},
	} {
		one, two := store.Normalize(tc.one), store.Normalize(tc.two)
		if sameWord(one, two) != tc.want || sameWord(two, one) != tc.want {
			t.Errorf("%s and %s: want %v", tc.one, tc.two, tc.want)
		}
	}
}

func TestClosest(t *testing.T) {
	for _, tc := range []struct {
		name, title string
		others      []string
		want        []string
	}{
		{"the same in another order", "Login page is blank", []string{"Blank page after login", "Login works with a phone"}, []string{"Blank page after login"}},
		{"other forms of Turkish words", "Giriş sayfası açılmıyor", []string{"Girişte sayfa boş kalıyor", "Sayfa numarası yanlış"}, []string{"Girişte sayfa boş kalıyor"}},
		{"the closest first, three at most", "Export board as image",
			[]string{"Export the board", "Export board as an image", "Board export: image is cut off", "Image export of the board"},
			[]string{"Image export of the board", "Export board as an image", "Board export: image is cut off"}},
		{"words that say nothing do not count", "The state of the wiki", []string{"The colour of the button", "Bir gün"}, nil},
		{"one word of many", "Rename the settings button in the sidebar", []string{"Sidebar flickers on small screens"}, nil},
		{"a rare word in long titles", "Kubernetes deployment guide", []string{"Kubernetes is down"}, nil},
		{"one rare word", "Kubernetes deployment", []string{"Kubernetes is down"}, []string{"Kubernetes is down"}},
		{"one word that many have", "Search broken", []string{"Search slow", "Search ugly", "Search empty", "Search twice"}, nil},
		{"another version", "Release 1.4 notes", []string{"Release 1.3 notes"}, nil},
		{"one title without a number", "Error 500 on login", []string{"Login shows an error"}, []string{"Login shows an error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var found []similarCandidate
			for i, title := range tc.others {
				found = append(found, similarCandidate{SimilarIssue: SimilarIssue{Title: title}, Number: int64(i), Words: store.Normalize(title)})
			}
			var got []string
			for _, c := range closest(titleWords(store.Normalize(tc.title)), 40, found) {
				got = append(got, c.Title)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// Tasks that are planned one after the other have one form and are still not the same,
// however few others there are. Only what says the same is found among them.
func TestTasksOfOneForm(t *testing.T) {
	series := [][]string{
		{"Fix the login page", "Fix the settings page", "Fix the profile page", "Fix the billing page", "Fix the cart page"},
		{"Add tests for orders", "Add tests for payments", "Add tests for search"},
		{"Write the release notes", "Write the privacy notes"},
		{"Show the number of comments", "Show the number of files"},
		{"Sipariş sayfasında filtre ekle", "Müşteri sayfasında filtre ekle", "Ürün sayfasında filtre ekle"},
	}
	for _, titles := range series {
		for _, more := range []int{0, 60} {
			var found []similarCandidate
			for i, title := range titles {
				words := titleWords(store.Normalize(title))
				// Three words without a verb say too much where nothing else has them.
				if got := closest(words, len(found)+more, found); len(got) > 0 && (more == 0 || !strings.Contains(title, "filtre")) {
					t.Errorf("%q among %d others: %q", title, len(found)+more, got[0].Title)
				}
				found = append(found, similarCandidate{SimilarIssue: SimilarIssue{Title: title}, Number: int64(i), Words: store.Normalize(title)})
			}
			again := titles[0] + " again"
			if got := closest(titleWords(store.Normalize(again)), len(found)+more, found); len(got) == 0 || got[0].Title != titles[0] {
				t.Errorf("%q among %d others finds %+v", again, len(found)+more, got)
			}
		}
	}
}

func TestSimilarIssues(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		similar := func(a Actor, title string, except ...string) (keys []string) {
			t.Helper()
			for _, s := range must(e.SimilarIssues(ctx, a, e.p.ID, title, except...))(t) {
				keys = append(keys, s.Key)
			}
			return keys
		}
		same := func(got []string, want ...string) {
			t.Helper()
			if !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		}
		first := e.issue("IŞIKLI bildirimler açılmıyor", IssueInput{})
		e.issue("Something else", IssueInput{Description: ptr("isikli bildirimler")})
		must(e.AddComment(ctx, e.owner, first.ID, "", "Seen again.", ""))(t)
		same(similar(e.owner, "ışıklı bildirim geç geliyor"), "NOVA-1")
		same(similar(e.owner, "ışıklı bildirim geç geliyor", first.ID))
		same(similar(e.owner, ""))
		same(similar(e.owner, `" OR title:* & | ! ( ) '`))

		// Only what is open counts.
		done := e.issue("Dark theme for the board", IssueInput{StatusID: ptr(e.p.status("Done"))})
		archived := e.issue("Dark theme of the board", IssueInput{Archived: ptr(true)})
		must(e.UpdateIssue(ctx, e.owner, archived.ID, IssueInput{Archived: ptr(true)}))(t)
		trashed := e.issue("Dark theme on the board", IssueInput{})
		e.ok(e.DeleteIssue(ctx, e.owner, trashed.ID, false))
		same(similar(e.owner, "Board: dark theme"))
		must(e.UpdateIssue(ctx, e.owner, done.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		same(similar(e.owner, "Board: dark theme"), done.Key)

		// Another project says nothing about its issues, and nobody without access learns of any.
		other := e.project("Other", "OTHR")
		must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Board with a dark theme")}))(t)
		same(similar(e.owner, "Board: dark theme"), done.Key)
		_, err := e.SimilarIssues(ctx, e.join("Liam", "member", other.ID), e.p.ID, "Board: dark theme")
		e.refused(err, "not_found")
		_, err = e.SimilarIssues(ctx, e.key(e.owner, "", []string{"read"}, other.ID), e.p.ID, "Board: dark theme")
		e.refused(err, "not_found")
	})
}

func TestCloseDuplicate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		open := func(id string) bool { return must(e.Issue(ctx, e.owner, id))(t).ResolvedAt == nil }
		one, two := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{Recurrence: ptr("1w")})

		link := must(e.CloseDuplicate(ctx, e.owner, two.Key, "duplicates", one.Key))(t)
		if link.Kind != "duplicates" || link.Issue.ID != one.ID || open(two.ID) || !open(one.ID) {
			t.Errorf("the link is %+v, one open %v, two open %v", link, open(one.ID), open(two.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM issues`); n != 2 {
			t.Errorf("%d issues, the duplicate was repeated", n)
		}
		_, err := e.CloseDuplicate(ctx, e.owner, two.Key, "duplicates", one.Key)
		e.refused(err, "exists")
		_, err = e.CloseDuplicate(ctx, e.owner, one.Key, "duplicates", two.Key)
		e.refused(err, "exists")
		_, err = e.CloseDuplicate(ctx, e.owner, one.Key, "duplicates", one.Key)
		e.refused(err, "invalid")
		if !open(one.ID) {
			t.Error("a refused link finished the issue")
		}

		// Seen from the other side, and with a link that was there before.
		three := e.issue("Three", IssueInput{})
		before := must(e.LinkIssue(ctx, e.owner, three.ID, "duplicates", one.ID))(t)
		link = must(e.CloseDuplicate(ctx, e.owner, one.ID, "duplicated_by", three.ID))(t)
		if link.ID != before.ID || link.Kind != "duplicated_by" || link.Issue.ID != three.ID || open(three.ID) || !open(one.ID) {
			t.Errorf("the link is %+v, want %s", link, before.ID)
		}

		// The duplicate has to be writable, the other one readable.
		other := e.project("Other", "OTHR")
		away := must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Away")}))(t)
		four := e.issue("Four", IssueInput{})
		_, err = e.CloseDuplicate(ctx, e.join("Liam", "member", e.p.ID), four.ID, "duplicates", away.ID)
		e.refused(err, "not_found")
		_, err = e.CloseDuplicate(ctx, e.join("Vera", "viewer"), four.ID, "duplicates", away.ID)
		e.refused(err, "forbidden")

		// A key cannot finish an issue as a duplicate and then take away that it is one.
		key, five := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete}), e.issue("Five", IssueInput{})
		link = must(e.CloseDuplicate(ctx, key, five.ID, "duplicates", one.ID))(t)
		e.refused(e.UnlinkIssues(ctx, key, link.ID), "wrong_state")
		e.refused(e.DeleteIssue(ctx, key, one.ID, false), "wrong_state")
		if e.load(one.ID).DeletedAt != nil {
			t.Error("a refusal left a trace")
		}
		must(e.UpdateIssue(ctx, key, five.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		must(e.UpdateIssue(ctx, key, five.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		e.ok(e.UnlinkIssues(ctx, key, link.ID))
		e.ok(e.UnlinkIssues(ctx, e.owner, must(e.CloseDuplicate(ctx, key, e.issue("Six", IssueInput{}).ID, "duplicates", one.ID))(t).ID))

		// When the rules keep it open, there is no link either.
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{{ToStatusID: e.p.status("In Progress")}}))(t)
		_, err = e.CloseDuplicate(ctx, e.owner, four.ID, "duplicates", away.ID)
		e.refused(err, "transition")
		if links := must(e.Issue(ctx, e.owner, four.ID))(t).Links; len(links) > 0 || !open(four.ID) {
			t.Errorf("%d links, open %v", len(links), open(four.ID))
		}
	})
}

// A duplicate is finished because the work goes on elsewhere, so there has to be an elsewhere.
func TestCloseDuplicateGoesOnSomewhere(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		a, b, c := e.issue("A", IssueInput{}), e.issue("B", IssueInput{}), e.issue("C", IssueInput{})
		must(e.CloseDuplicate(ctx, e.owner, a.ID, "duplicates", b.ID))(t)
		must(e.CloseDuplicate(ctx, e.owner, b.ID, "duplicates", c.ID))(t)
		e.refused(skip(e.CloseDuplicate(ctx, e.owner, c.ID, "duplicates", a.ID)), "duplicate_circle")
		if is := e.load(c.ID); is.ResolvedAt != nil || len(is.Links) != 1 {
			t.Errorf("the last one is done %v, with %d links", is.ResolvedAt != nil, len(is.Links))
		}
		// Once one of them is open again, the work goes on there.
		must(e.UpdateIssue(ctx, e.owner, b.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		must(e.CloseDuplicate(ctx, e.owner, c.ID, "duplicates", a.ID))(t)
		e.refused(skip(e.CloseDuplicate(ctx, e.owner, b.ID, "duplicates", c.ID)), "duplicate_circle")

		x, y := e.issue("X", IssueInput{}), e.issue("Y", IssueInput{})
		must(e.LinkIssue(ctx, e.owner, x.ID, "duplicates", y.ID))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, y.ID, false))
		e.refused(skip(e.CloseDuplicate(ctx, e.owner, x.ID, "duplicates", y.ID)), "deleted")
		if e.load(x.ID).ResolvedAt != nil {
			t.Error("it is finished as a duplicate of one in the trash")
		}
	})
}

// What a project asks for before work ends belongs to the issue where it goes on.
func TestDuplicateNeedsNoDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		one, two := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		e.askDates(true, 5)
		key := e.key(e.owner, "", nil)
		_, err := e.UpdateIssue(ctx, key, two.ID, IssueInput{StatusID: ptr(e.p.status("Done"))})
		e.refused(err, "standard_unmet")
		must(e.CloseDuplicate(ctx, key, two.ID, "duplicates", one.ID))(t)
		if must(e.Issue(ctx, e.owner, two.ID))(t).ResolvedAt == nil {
			t.Error("the duplicate is still open")
		}
	})
}

// The index is asked for less than a whole project, whatever the title is.
func TestSimilarStarts(t *testing.T) {
	got := fmt.Sprint(similarStarts(titleWords(store.Normalize("The API lost kullanıcı ayarları in 2.0 v13"))))
	if want := "[api lost* kulla* ayar* 2 0 v13]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
