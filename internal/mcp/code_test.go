package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/service"
)

func pull(number int64, title string, issues ...service.CodeIssue) service.CodeChange {
	return service.CodeChange{Change: service.Change{Number: &number, Title: title, State: "merged", BuildState: ptr("passed"), BuildURL: ptr("https://example.com/build")}, Issues: issues}
}

func TestReleaseCodeView(t *testing.T) {
	if got := releaseCodeView(service.Code{State: "none"}); got != nil {
		t.Errorf("a project without code: %+v", got)
	}

	sha := strings.Repeat("ab", 20)
	commit := service.CodeChange{Change: service.Change{SHA: &sha, Title: strings.Repeat("ç", 500), State: "merged", BuildState: ptr("failed"), BuildURL: ptr("https://example.com/build")}, Hidden: 1}
	later := service.CodeIssue{Key: "NOVA-2", Later: &service.ReleaseName{Name: "2.0"}}
	got := releaseCodeView(service.Code{State: "listed", Changes: []service.CodeChange{pull(4, "Lists", service.CodeIssue{Key: "NOVA-1"}, later), pull(3, "Alone"), commit}})
	if got.Total != 3 || got.WithoutTask != 1 || got.Note != "" || len(got.Changes) != 3 {
		t.Fatalf("the list is %+v", got)
	}
	if v := got.Changes[0]; v.From != fromGitHub || v.Number != 4 || strings.Join(v.Tasks, " ") != "NOVA-1 NOVA-2" || len(v.Later) != 1 || v.Later["NOVA-2"] != "2.0" || v.BuildURL != "" {
		t.Errorf("the pull request is %+v", v)
	}
	if v := got.Changes[2]; v.Commit != sha[:12] || utf8.RuneCountInString(v.Title) != 200 || !strings.HasSuffix(v.Title, "…") || v.Hidden != 1 || v.BuildURL == "" {
		t.Errorf("the commit is %+v", v)
	}

	many := service.Code{State: "listed"}
	for i := range maxReleaseCode + 1 {
		many.Changes = append(many.Changes, pull(int64(i+1), "One of many"))
	}
	if got := releaseCodeView(many); len(got.Changes) != maxReleaseCode || got.Total != maxReleaseCode+1 || got.LeftOut != 1 || got.WithoutTask != maxReleaseCode+1 || got.Note == "" {
		t.Errorf("%d of %d, %d without a task, %d left out, %q", len(got.Changes), got.Total, got.WithoutTask, got.LeftOut, got.Note)
	}
	// A pull request and a commit with a task go before the commits that are newer.
	bare := service.CodeChange{Change: service.Change{SHA: &sha, Title: "Typo"}}
	mixed := service.Code{State: "listed", Changes: slices.Repeat([]service.CodeChange{bare}, maxReleaseCode)}
	mixed.Changes = append(mixed.Changes, commit, pull(3, "Alone"))
	if got := releaseCodeView(mixed); got.Changes[0].Hidden != 1 || got.Changes[1].Number != 3 || got.Changes[2].Title != "Typo" || got.LeftOut != 2 || mixed.Changes[0].Title != "Typo" {
		t.Errorf("the first are %+v, %d left out", got.Changes[:3], got.LeftOut)
	}
	few := service.Code{State: "listed", Changes: many.Changes[:1], Related: many.Changes}
	if got := releaseCodeView(few); len(got.Related) != maxReleaseCode || !strings.HasPrefix(got.Note, "related has 30 of 31.") {
		t.Errorf("%d related, %q", len(got.Related), got.Note)
	}
	many.Related = many.Changes
	if got := releaseCodeView(many); !strings.HasPrefix(got.Note, "Pull requests") || !strings.Contains(got.Note, "related has") {
		t.Errorf("both are cut: %q", got.Note)
	}
	for _, state := range []string{"waiting", "cut", "unrelated", "later"} {
		if got := releaseCodeView(service.Code{State: state}); got.Note == "" || got.Changes == nil {
			t.Errorf("%s: %+v", state, got)
		}
	}
}

func TestLinkFromGitHub(t *testing.T) {
	u := service.IssueURL{ID: "1", Kind: "pull_request", Title: "Lists", State: ptr("open")}
	if v := linkView(u); v.From != "" {
		t.Errorf("one that somebody added: %+v", v)
	}
	u.ChangeID = ptr("change")
	if v := linkView(u); v.From != fromGitHub {
		t.Errorf("one that GitHub keeps: %+v", v)
	}
}

// What a job with outside text wrote is data in the answers too.
func TestOutsideNotesAndTitlesAreFenced(t *testing.T) {
	const fence = "UNTRUSTED EXTERNAL DATA"
	note := handoverView(nil, nil, service.Handover{Done: "Read me", Outside: true})
	if !note.Outside || !strings.Contains(note.Done, fence) || note.NotDone != "" {
		t.Errorf("the note is %+v", note)
	}
	if plain := handoverView(nil, nil, service.Handover{Done: "Read me"}); plain.Outside || plain.Done != "Read me" {
		t.Errorf("an ordinary note: %+v", plain)
	}
	x := service.Question{Body: "Read me", Explanation: "Do this", Options: []string{"Run it"}, State: "open", Outside: true}
	if v := questionView(nil, x); !strings.Contains(v.Question, fence) || !strings.Contains(v.Explanation, fence) || !strings.Contains(v.Options[0], fence) || x.Options[0] != "Run it" {
		t.Errorf("the question is %+v", v)
	}
	if v := planView(nil, x); !strings.Contains(v.Plan, fence) {
		t.Errorf("the plan is %+v", v)
	}
	r := service.UserReport{OpenQuestion: "Read me", OpenQuestions: []service.ReportQuestion{{Body: "Read me", Outside: true}}}
	if v := fencedReport(r); !strings.Contains(v.OpenQuestion, fence) || !strings.Contains(v.OpenQuestions[0].Body, fence) || r.OpenQuestions[0].Body != "Read me" {
		t.Errorf("the report is %+v", v)
	}
	u := service.IssueURL{ID: "1", Kind: "pull_request", Title: "Read me", ChangeID: ptr("change"), TitleOutside: true}
	if v := linkView(u); !strings.Contains(v.Title, fence) {
		t.Errorf("the link is %+v", v)
	}
}

// Nobody waits for a look that does not come.
func TestSaysWhetherGitHubIsRead(t *testing.T) {
	repo := func(state string, account *string) []service.ProjectRepo {
		return []service.ProjectRepo{{Name: "nova-works/rocket", State: state, AccountState: account, FollowsReleases: true}}
	}
	for _, x := range []struct {
		name  string
		repos []service.ProjectRepo
		read  bool
	}{
		{"works", repo("ok", ptr("ok")), true},
		{"account disconnected", repo("ok", nil), false},
		{"token expired", repo("ok", ptr("expired")), false},
		{"no access to this one", repo("no_access", ptr("ok")), false},
	} {
		c := &call{repoList: map[string][]service.ProjectRepo{"p": x.repos}}
		linking := must(c.linkingCode(t.Context(), "p"))(t)
		link := unseen(x.repos, "Nova-Works/rocket")
		answer := must(c.published(t.Context(), service.PublishedRelease{Release: service.Release{ProjectID: "p"}}, ""))(t).(changedRelease)
		for what, text := range map[string]string{"linking_code": linking, "add_task_link": link, "publish_release": answer.Note} {
			if text == "" || strings.Contains(text, "cannot") == x.read {
				t.Errorf("%s: %s says %q", x.name, what, text)
			}
		}
	}
	if got := unseen(repo("ok", ptr("ok")), "nova-works/other"); got != "" {
		t.Errorf("another repository: %q", got)
	}
	if got := must((&call{repoList: map[string][]service.ProjectRepo{"p": {}}}).linkingCode(t.Context(), "p"))(t); got != "" {
		t.Errorf("no repository: %q", got)
	}
}

func TestPublishedKeepsDateOfGitHub(t *testing.T) {
	c := &call{}
	r := service.PublishedRelease{Release: service.Release{ReleaseDate: ptr("2026-04-02"), Git: &service.ReleaseGit{Tag: "v1.2.0"}}}
	for date, noted := range map[string]bool{"": false, "2026-04-02": false, "2026-01-01": true} {
		out := must(c.published(t.Context(), r, date))(t).(changedRelease)
		if strings.Contains(out.Note, "release_date") != noted || out.OnGitHub != nil {
			t.Errorf("asked for %q: %s", date, must(json.Marshal(out))(t))
		}
	}
}

func TestMarked(t *testing.T) {
	if got := marked([]service.TextPart{{Text: "**Big** [this](https://x.y/"}, {Text: "lamp", Match: true}, {Text: ")"}}); got != `\*\*Big\*\* [this](https://x.y/**lamp**)` {
		t.Error(got)
	}
}
