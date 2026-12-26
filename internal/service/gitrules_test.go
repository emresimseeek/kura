package service

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
)

func TestSameVersion(t *testing.T) {
	for _, x := range []struct {
		a, b string
		same bool
	}{
		{"1.4", "v1.4.0", true},
		{" V1.4.0 ", "1.4", true},
		{"1.4.0-RC.1", "v1.4-rc.1", true},
		{"1.4.0+7", "1.4.0+7", true},
		{"1.4.0", "1.4.0-rc.1", false},
		{"1.4.0", "1.4.0+7", false},
		{"1.4", "1.40", false},
		{"1.4.1", "1.4", false},
		{"Version 1.4", "1.4", false},
		{"app-1.4.0", "1.4.0", false},
		{"nightly", "nightly", false},
		{"", "", false},
	} {
		if sameVersion(x.a, x.b) != x.same || sameVersion(x.b, x.a) != x.same {
			t.Errorf("%q and %q: want same %v", x.a, x.b, x.same)
		}
	}
}

func TestVersionTags(t *testing.T) {
	for tag, want := range map[string]bool{"v1.4": true, "1.4.0": true, "v1.4.0-rc.1": true, "v1": false, "nightly": false, "v1-rc.1": false, "2026": false, "web-1.4.0": false} {
		if isVersionTag(tag) != want {
			t.Errorf("%s: want %v", tag, want)
		}
	}
}

func TestMatchRelease(t *testing.T) {
	own := []releaseName{{"a", "1.4"}, {"b", "v1.5.0"}, {"c", "1.5"}, {"d", "Spring"}, {"e", "1.6"}}
	for _, x := range []struct {
		tag, title string
		pre        bool
		want       string
	}{
		{"v1.4.0", "", false, "a"},
		{"v1.5.0", "", false, "b"}, // The exact name wins over the version.
		{"v1.5", "", false, ""},    // Two mean the same, so neither is it.
		{"v2.0.0", "Spring", false, "d"},
		{"v2.0.0-rc.1", "Spring", true, ""},
		{"v1.6.0-rc.1", "1.6", true, ""},
		{"v3.0.0", "", false, ""},
		{"v3.0.0", "Unknown", false, ""},
	} {
		if got := matchRelease(x.tag, x.title, x.pre, own); got != x.want {
			t.Errorf("%s %q: got %q, want %q", x.tag, x.title, got, x.want)
		}
	}
}

func TestPreviewReleases(t *testing.T) {
	tags := []github.Tag{{Name: "v1.0.0"}, {Name: "v1.1.0-rc.1"}, {Name: "v1"}, {Name: "nightly"}}
	own := []releaseName{{"a", "1.0"}}
	if got := releaseSource(nil, tags); got != "tags" {
		t.Errorf("source: %s", got)
	}
	if got := releaseSource(nil, tags[2:]); got != "releases" {
		t.Errorf("source without versions: %s", got)
	}
	if got, want := previewReleases("tags", nil, tags, own), (RepoPreview{ReleaseSource: "tags", Releases: 2, Matched: 1, Added: 1, Prereleases: 1}); got != want {
		t.Errorf("tags: %+v", got)
	}
	// Both have the version 1.0, but the entry in Kura can only be one of them.
	releases := []github.Release{{Tag: "v1.0.0"}, {Tag: "1.0"}, {Tag: "v1.1.0", Draft: true}}
	if got := releaseSource(releases, tags); got != "releases" {
		t.Errorf("source with releases: %s", got)
	}
	if got, want := previewReleases("releases", releases, tags, own), (RepoPreview{ReleaseSource: "releases", Releases: 3, Matched: 1, Added: 2, Drafts: 1}); got != want {
		t.Errorf("releases: %+v", got)
	}
	if len(own) != 1 || own[0].ID != "a" {
		t.Errorf("the list of the caller changed: %v", own)
	}
}

func TestWeighRelease(t *testing.T) {
	at := func(n int64) time.Time { return time.UnixMilli(n) }
	draft := &gitRelease{Draft: true, ChangedAt: 100}
	gone := &gitRelease{Draft: true, ChangedAt: 100, GoneAt: new(int64(120))}
	public := &gitRelease{ChangedAt: 100}
	for _, x := range []struct {
		name   string
		known  *gitRelease
		now    github.Release
		listed bool
		want   verdict
	}{
		{"new in a list", nil, github.Release{UpdatedAt: at(1)}, true, takeIt},
		{"a list is right also with an older time", public, github.Release{UpdatedAt: at(50)}, true, takeIt},
		{"taken back", public, github.Release{Draft: true, UpdatedAt: at(200)}, true, markGone},
		{"published, by message", draft, github.Release{UpdatedAt: at(200)}, false, ignoreIt},
		{"new draft, by message", nil, github.Release{Draft: true, UpdatedAt: at(100)}, false, takeIt},
		{"newer draft", draft, github.Release{Draft: true, UpdatedAt: at(200)}, false, takeIt},
		{"older draft", draft, github.Release{Draft: true, UpdatedAt: at(50)}, false, ignoreIt},
		{"draft after publishing", public, github.Release{Draft: true, UpdatedAt: at(200)}, false, ignoreIt},
		{"edited after deleted", gone, github.Release{Draft: true, UpdatedAt: at(100)}, false, ignoreIt},
	} {
		if got := weighRelease(x.known, x.now, x.listed); got != x.want {
			t.Errorf("%s: got %s, want %s", x.name, got, x.want)
		}
	}
}

func TestMissingReleases(t *testing.T) {
	known := []gitRelease{{ID: "a", ExternalID: new(int64(1))}, {ID: "b", ExternalID: new(int64(2))}, {ID: "draft", ExternalID: new(int64(3)), Draft: true},
		{ID: "gone", ExternalID: new(int64(4)), GoneAt: new(int64(9))}, {ID: "tag"}}
	list := []github.Release{{ID: 1}}
	if got := missingReleases(known, list, false); got != nil {
		t.Errorf("a part of the list proves nothing: %v", got)
	}
	if got := missingReleases(known, list, true); !slices.Equal(got, []string{"b"}) {
		t.Errorf("drafts are not shown: %v", got)
	}
	if got := missingReleases(known, append(list, github.Release{ID: 7, Draft: true}), true); !slices.Equal(got, []string{"b", "draft"}) {
		t.Errorf("drafts are shown: %v", got)
	}
}

func TestSettleRelease(t *testing.T) {
	const out = int64(1_700_000_000_000) // 2023-11-14
	public := gitRelease{PublishedAt: new(out), PublishedDay: new("2023-11-14"), Notes: "Theirs\r\nmore"}
	planned := Release{State: "planned", NotesFrom: "own", ReleaseDate: new("2030-01-01")}

	got := settleRelease(planned, public)
	if got.State != "released" || *got.ReleasedAt != out || *got.ReleaseDate != "2023-11-14" || got.Notes != "Theirs\nmore" || got.NotesFrom != "github" || got.OtherNotes {
		t.Errorf("publishing ships: %+v", got)
	}
	got = settleRelease(planned, gitRelease{Draft: true, Notes: "Theirs"})
	if got.State != "planned" || *got.ReleaseDate != "2030-01-01" || got.ReleasedAt != nil || got.Notes != "Theirs" {
		t.Errorf("a draft ships nothing: %+v", got)
	}
	if got = settleRelease(Release{State: "released", ReleasedAt: new(int64(5))}, gitRelease{Draft: true}); got.State != "released" || *got.ReleasedAt != 5 {
		t.Errorf("nothing goes back: %+v", got)
	}
	if got = settleRelease(Release{State: "archived"}, public); got.State != "archived" {
		t.Errorf("an archived one stays: %+v", got)
	}
	for _, x := range []struct {
		name, from, own, theirs string
		notes, now              string
		other                   bool
	}{
		{"written here", "own", "Mine", "Theirs", "Mine", "own", true},
		{"written here, none there", "own", "Mine", " ", "Mine", "own", false},
		{"the same on both sides", "own", "Mine\n", "Mine", "Mine\n", "own", false},
		{"empty here", "own", " ", "Theirs", "Theirs", "github", false},
		{"put together by Kura", "draft", "List", "Theirs", "Theirs", "github", false},
		{"put together by Kura, none there", "draft", "List", "", "List", "draft", false},
		{"edited there", "github", "Before", "After", "After", "github", false},
		{"emptied there", "github", "Before", "", "", "github", false},
	} {
		got := settleRelease(Release{Notes: x.own, NotesFrom: x.from}, gitRelease{Notes: x.theirs})
		if got.Notes != x.notes || got.NotesFrom != x.now || got.OtherNotes != x.other {
			t.Errorf("%s: %+v", x.name, got)
		}
	}
}

func TestBefore(t *testing.T) {
	all := []shipped{
		{"v1.4.0", 400, false}, {"v1.3.1", 500, false}, {"v1.3.0", 300, false}, {"v1.4.0-rc.2", 390, true}, {"v1.4.0-rc.10", 395, true},
		{"v1.4.0-rc.1", 380, true}, {"v1.10.0", 600, false}, {"spring", 100, false}, {"summer", 200, false},
	}
	for tag, want := range map[string]string{
		"v1.3.0": "", "v1.3.1": "v1.3.0", "v1.4.0": "v1.3.1", "v1.10.0": "v1.4.0",
		"v1.4.0-rc.1": "v1.3.1", "v1.4.0-rc.2": "v1.4.0-rc.1", "v1.4.0-rc.10": "v1.4.0-rc.2",
		"spring": "", "summer": "spring",
	} {
		i := slices.IndexFunc(all, func(o shipped) bool { return o.Tag == tag })
		if got := before(all[i], all); got != want {
			t.Errorf("before %s: got %q, want %q", tag, got, want)
		}
	}
	if got := lastFinal(all); got != "v1.10.0" {
		t.Errorf("last: %s", got)
	}
	if got := lastFinal(all[7:]); got != "summer" {
		t.Errorf("last without versions: %s", got)
	}
	if got := lastFinal([]shipped{{"v2.0.0-rc.1", 1, true}}); got != "" {
		t.Errorf("a pre-release is not the last one: %s", got)
	}
}

func TestCodeKeys(t *testing.T) {
	for _, x := range []struct {
		name, title, branch, text string
		want                      []foundKey
	}{
		{"title", "NOVA-12: fix, and (STAR-3)", "", "", []foundKey{{"NOVA-12", "title", true}, {"STAR-3", "title", true}}},
		{"title in lower case", "nova-12: fix", "", "", nil},
		{"part of a word", "XNOVA-12x NOVA-12a çNOVA-12 NOVA_NOVA-0 A-1", "", "", nil},
		{"branch", "Fix", "tina/nova-12-fix_STAR-3", "", []foundKey{{"NOVA-12", "branch", true}, {"STAR-3", "branch", true}}},
		{"title and branch", "NOVA-12 fix", "nova-12-fix", "", []foundKey{{"NOVA-12", "title", true}}},
		{"text without a word", "Fix", "", "See NOVA-12", nil},
		{"text", "Fix", "", "Closes NOVA-1, NOVA-2 and NOVA-3\nfixes: NOVA-4. Refs NOVA-5", []foundKey{
			{"NOVA-5", "text", false}, {"NOVA-1", "text", true}, {"NOVA-2", "text", true}, {"NOVA-3", "text", true}, {"NOVA-4", "text", true}}},
		{"part of another word", "Fix", "", "encloses NOVA-1", nil},
		{"the word on another line", "Fix", "", "closes\nNOVA-1", nil},
		{"refs takes the movement away", "NOVA-1 begin", "nova-1", "refs NOVA-1", []foundKey{{"NOVA-1", "title", false}}},
		{"closes beats refs", "Fix", "", "closes NOVA-1, refs NOVA-1", []foundKey{{"NOVA-1", "text", true}}},
		{"hint of a template", "Fix", "", "<!-- closes NOVA-1 -->\n`closes NOVA-2`\n```\ncloses NOVA-3\n```\ncloses NOVA-4", []foundKey{{"NOVA-4", "text", true}}},
		{"revert", `Revert "NOVA-1 fix"`, "revert-7-nova-1", "Closes NOVA-2", []foundKey{{"NOVA-1", "title", false}, {"REVERT-7", "branch", false}, {"NOVA-2", "text", false}}},
	} {
		if got := codeKeys(x.title, x.branch, x.text); !reflect.DeepEqual(got, x.want) {
			t.Errorf("%s: got %v, want %v", x.name, got, x.want)
		}
	}
	if got := codeKeys(strings.Repeat("NOVA-1 ", 3)+"NOVA-2", "", ""); len(got) != 2 {
		t.Errorf("each counts once: %v", got)
	}
	for _, br := range []string{
		"kura/a1b2c3d4e5f6",
		"kura/a1b2c3d4e5f6-2",
		"kura/123456ab1234-12",
		neutralIssueBranch("01a2af9e-b3c4-79d5-8a0c-b8d2a90b8ad8"),
		neutralIssueBranch("01a2af9e-b3c4-79d5-8a0c-b8d2a90b8ad8") + "-3",
	} {
		if got := codeKeys("", br, ""); len(got) != 0 {
			t.Errorf("neutral branch %q must yield no key, got %v", br, got)
		}
	}
}

func TestMovementOf(t *testing.T) {
	at := func(n int64) time.Time { return time.UnixMilli(n) }
	pull := func(state string, created, merged int64) github.Pull {
		p := github.Pull{State: state, Base: "main", CreatedAt: at(created)}
		if merged > 0 {
			p.MergedAt = at(merged)
		}
		return p
	}
	fork := func(p github.Pull) github.Pull { p.Fork = true; return p }
	elsewhere := pull(github.Merged, 110, 120)
	elsewhere.Base = "next"
	for _, x := range []struct {
		name, was string
		now       github.Pull
		want      string
	}{
		{"opened", "", pull(github.Open, 110, 0), moveOpened},
		{"opened before connecting", "", pull(github.Open, 90, 0), ""},
		{"draft", "", pull(github.Draft, 110, 0), ""},
		{"draft becomes ready", github.Draft, pull(github.Open, 90, 0), moveOpened},
		{"seen again", github.Open, pull(github.Open, 110, 0), ""},
		{"opened again", github.Closed, pull(github.Open, 110, 0), ""},
		{"closed", github.Open, pull(github.Closed, 110, 0), ""},
		{"merged", github.Open, pull(github.Merged, 90, 120), moveMerged},
		{"merged between two rounds", "", pull(github.Merged, 110, 120), moveMerged},
		{"merged before connecting", "", pull(github.Merged, 80, 90), ""},
		{"merged, seen again", github.Merged, pull(github.Merged, 110, 120), ""},
		{"merged somewhere else", github.Open, elsewhere, ""},
		{"opened by a stranger", "", fork(pull(github.Open, 110, 0)), ""},
		{"of a stranger, merged", "", fork(pull(github.Merged, 110, 120)), moveMerged},
	} {
		if got := movementOf(x.was, x.now, "main", 100); got != x.want {
			t.Errorf("%s: got %q, want %q", x.name, got, x.want)
		}
	}
}

func TestMovesForward(t *testing.T) {
	todo, doing, review, done := Status{Category: "todo", Rank: "z"}, Status{Category: "in_progress", Rank: "b"}, Status{Category: "in_progress", Rank: "c"}, Status{Category: "done", Rank: "a"}
	for _, x := range []struct {
		name     string
		from, to Status
		want     bool
	}{
		{"next category", todo, doing, true}, {"same category", doing, review, true}, {"last category", review, done, true},
		{"back in the same category", review, doing, false}, {"back from done", done, review, false}, {"already there", doing, doing, false},
	} {
		if movesForward(x.from, x.to) != x.want {
			t.Errorf("%s: want %v", x.name, x.want)
		}
	}
}

func TestNextRound(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)
	for _, x := range []struct {
		name     string
		err      error
		failures int
		want     time.Duration
	}{
		{"it worked", nil, 0, 5 * time.Minute},
		{"first failure", errors.New("down"), 1, time.Minute},
		{"second", &github.Error{Kind: github.Down}, 2, 5 * time.Minute},
		{"third", &github.Error{Kind: github.Down}, 3, 15 * time.Minute},
		{"many", &github.Error{Kind: github.Down}, 40, time.Hour},
		{"limit", &github.Error{Kind: github.Limited, Until: now.Add(7 * time.Minute)}, 1, 7 * time.Minute},
		{"no access", &github.Error{Kind: github.NoAccess}, 1, time.Hour},
	} {
		if got := nextRound(x.err, x.failures, now).Sub(now); got != x.want {
			t.Errorf("%s: got %s, want %s", x.name, got, x.want)
		}
	}
}

func TestIsSettled(t *testing.T) {
	start := time.UnixMilli(1_700_000_000_000)
	commit := func(age time.Duration, merge bool, pulls ...github.PullRef) github.Commit {
		return github.Commit{At: start.Add(-age), Merge: merge, Pulls: pulls}
	}
	pull := github.PullRef{Number: 1, Merged: true, Base: "main"}
	for _, x := range []struct {
		name    string
		commits []github.Commit
		want    bool
	}{
		{"nothing", nil, true},
		{"squashed just now", []github.Commit{commit(time.Second, false)}, false},
		{"squashed and named", []github.Commit{commit(time.Second, false, pull), commit(time.Hour, false)}, true},
		{"named by one that is open", []github.Commit{commit(time.Second, false, github.PullRef{Number: 1, Base: "main"})}, false},
		{"merged just now, and the commits behind it not named", []github.Commit{commit(time.Second, true, pull), commit(time.Hour, false)}, false},
		{"merged just now, and all named", []github.Commit{commit(time.Second, true, pull), commit(time.Hour, false, pull)}, true},
		{"alone for a while", []github.Commit{commit(gitSettles, false)}, true},
		{"made during the round", []github.Commit{commit(-time.Minute, false)}, false},
		{"a date far ahead", []github.Commit{commit(-time.Hour, false)}, true},
	} {
		if got := isSettled(x.commits, "main", start); got != x.want {
			t.Errorf("%s: got %v", x.name, got)
		}
	}
}

func TestPublishedDay(t *testing.T) {
	at := func(text string) *int64 { return new(moment(t, text).UnixMilli()) }
	for _, x := range []struct{ out, zone, want string }{
		{"2027-03-01T20:59:59Z", "Europe/Istanbul", "2027-03-01"},
		{"2027-03-01T21:00:00Z", "Europe/Istanbul", "2027-03-02"},
		{"2027-03-02T04:59:59Z", "America/New_York", "2027-03-01"},
		{"2027-03-02T05:00:00Z", "America/New_York", "2027-03-02"},
	} {
		if got := publishedDay(nil, gitRelease{PublishedAt: at(x.out)}, x.zone); deref(got) != x.want {
			t.Errorf("%s in %s: got %s, want %s", x.out, x.zone, deref(got), x.want)
		}
	}

	known := gitRelease{PublishedAt: at("2027-03-01T21:30:00Z"), PublishedDay: new("2027-03-02")}
	if got := publishedDay(&known, gitRelease{PublishedAt: known.PublishedAt}, "UTC"); deref(got) != "2027-03-02" {
		t.Errorf("the day moved with the person: %s", deref(got))
	}
	if got := publishedDay(&known, gitRelease{PublishedAt: at("2027-03-05T21:30:00Z")}, "UTC"); deref(got) != "2027-03-05" {
		t.Errorf("published anew: %s", deref(got))
	}
	if got := publishedDay(&known, gitRelease{Draft: true}, "UTC"); got != nil {
		t.Errorf("a draft has a day: %s", *got)
	}

	for _, x := range []struct{ name, state, date, want string }{
		{"the day in UTC", "released", "2027-03-01", "2027-03-02"},
		{"archived since", "archived", "2027-03-01", "2027-03-02"},
		{"chosen by somebody", "released", "2027-02-01", "2027-02-01"},
		{"taken back", "planned", "2027-03-01", "2027-03-01"},
	} {
		if got := correctedDate(Release{State: x.state, ReleaseDate: &x.date}, known); deref(got) != x.want {
			t.Errorf("%s: got %s, want %s", x.name, deref(got), x.want)
		}
	}
}
