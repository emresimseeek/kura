package mcp

import (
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
	if got := releaseCodeView(many); len(got.Changes) != maxReleaseCode || got.Total != maxReleaseCode+1 || got.WithoutTask != maxReleaseCode+1 || got.Note == "" {
		t.Errorf("%d of %d, %d without a task, %q", len(got.Changes), got.Total, got.WithoutTask, got.Note)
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
