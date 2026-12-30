package github_test

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return v
	}
}

func kind(t *testing.T, err error, want github.Kind) {
	t.Helper()
	if got := github.KindOf(err); got != want {
		t.Fatalf("got the kind %q (%v), want %q", got, err, want)
	}
}

// installed connects an app to everything that its owner has.
func installed(t *testing.T, f *githubtest.Fake, a *githubtest.App) *github.Client {
	t.Helper()
	app := must(f.API().App(a.ID(), a.ClientID(), a.Key()))(t)
	found := must(app.Installations(t.Context()))(t)
	if len(found) != 1 {
		t.Fatalf("%d installations", len(found))
	}
	return app.Client(found[0].ID)
}

func TestSigned(t *testing.T) {
	// The example in the documentation of GitHub.
	const secret, body = "It's a Secret to Everybody", "Hello, World!"
	const right = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
	if !github.Signed(secret, []byte(body), right) {
		t.Error("the right signature was refused")
	}
	for name, ok := range map[string]bool{
		"another body":       github.Signed(secret, []byte(body+" "), right),
		"another secret":     github.Signed("x", []byte(body), right),
		"none":               github.Signed(secret, []byte(body), ""),
		"without its prefix": github.Signed(secret, []byte(body), strings.TrimPrefix(right, "sha256=")),
		"an empty secret":    github.Signed("", []byte(body), github.Sign("", []byte(body))),
	} {
		if ok {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestParseAddress(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for raw, want := range map[string]github.Address{
		"https://github.com/nova-works/rocket/pull/12":                {Repo: "nova-works/rocket", Pull: 12},
		" https://github.com/nova-works/rocket/pull/12/files?w=1#x ":  {Repo: "nova-works/rocket", Pull: 12},
		"https://github.com/nova-works/rocket/pull/12/commits/" + sha: {Repo: "nova-works/rocket", Pull: 12},
		"https://www.github.com/nova-works/rocket.go/commit/" + sha:   {Repo: "nova-works/rocket.go", SHA: sha},
		"https://github.com:443/nova-works/rocket/pull/12/":           {Repo: "nova-works/rocket", Pull: 12},
		"http://www.github.com:80/nova-works/rocket/pull/12/files":    {Repo: "nova-works/rocket", Pull: 12},
		"https://github.com:80/nova-works/rocket/pull/12":             {},
		"http://github.com:443/nova-works/rocket/pull/12":             {},
		"https://github.com/nova-works/rocket/issues/12":              {},
		"https://github.com/nova-works/rocket/pull/0":                 {},
		"https://github.com/nova-works/rocket/commit/main":            {},
		"https://github.com/nova-works/../pull/12":                    {},
		"https://github.com.example.com/nova-works/rocket/pull/12":    {},
		"https://github.com@example.com/nova-works/rocket/pull/12":    {},
		"https://user@github.com/nova-works/rocket/pull/12":           {},
		"javascript://github.com/nova-works/rocket/pull/12":           {},
		"https://github.com/nova-works%2Fx/rocket/pull/12":            {},
		"https://github.com/nova-works/rocket/pull/99999999999999999": {},
	} {
		if got, ok := github.ParseAddress(raw); got != want || ok != (want != github.Address{}) {
			t.Errorf("%q: got %+v, %v", raw, got, ok)
		}
	}
}

func TestAddressNames(t *testing.T) {
	sha, number := "0123456789abcdef0123456789abcdef01234567", int64(12)
	pull, commit := github.Address{Repo: "Nova-Works/rocket", Pull: 12}, github.Address{Repo: "nova-works/rocket", SHA: sha[:7]}
	for _, tt := range []struct {
		at   github.Address
		repo string
		pull *int64
		sha  *string
		want bool
	}{
		{pull, "nova-works/rocket", &number, nil, true},
		{pull, "nova-works/other", &number, nil, false},
		{pull, "nova-works/rocket", nil, &sha, false},
		{commit, "nova-works/rocket", nil, &sha, true},
		{commit, "nova-works/rocket", &number, nil, false},
	} {
		if got := tt.at.Names(tt.repo, tt.pull, tt.sha); got != tt.want {
			t.Errorf("%+v names %s %v %v: %v", tt.at, tt.repo, tt.pull, tt.sha, got)
		}
	}
}

func TestReleaseForm(t *testing.T) {
	f := github.ReleaseForm{Tag: "v1.4.0", Title: "Spring & more", Target: "main", Notes: "## New\n\n- One"}
	got, whole := f.URL("nova-works/rocket")
	if want := "https://github.com/nova-works/rocket/releases/new?body=%23%23+New%0A%0A-+One&tag=v1.4.0&target=main&title=Spring+%26+more"; got != want || !whole {
		t.Errorf("got %s, %v", got, whole)
	}
	f.Notes = strings.Repeat("long ", 2000)
	if got, whole = f.URL("nova-works/rocket"); whole || strings.Contains(got, "body=") {
		t.Errorf("long notes are in the address, %v", whole)
	}
}

func TestOutside(t *testing.T) {
	for _, tt := range []struct {
		fork        bool
		association string
		want        bool
	}{
		{false, "CONTRIBUTOR", false}, {true, "OWNER", false}, {true, "MEMBER", false}, {true, "COLLABORATOR", false},
		{true, "CONTRIBUTOR", true}, {true, "NONE", true}, {true, "", true},
	} {
		if got := (github.Pull{Fork: tt.fork, Association: tt.association}).Outside(); got != tt.want {
			t.Errorf("%+v: got %v", tt, got)
		}
	}
}

func TestCreateApp(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	code, a := f.Code("nova-works", github.Manifest(github.ManifestInput{Name: "Kura Nova", URL: "https://kura.example.com", EventsURL: "https://kura.example.com/e"}))
	made := must(f.API().Convert(ctx, code))(t)
	if made.Slug != "kura-nova" || made.Secret != a.Secret() || made.Owner.Login != "nova-works" {
		t.Errorf("got the app %q of %q", made.Slug, made.Owner.Login)
	}
	_, err := f.API().Convert(ctx, code)
	kind(t, err, github.Gone)

	app := must(f.API().App(made.ID, made.ClientID, made.Key))(t)
	if list := must(app.Installations(ctx))(t); len(list) != 0 {
		t.Fatalf("%d installations before there is one", len(list))
	}
	id := a.Install(repo)
	c := app.Client(id)
	if list := must(c.Repos(ctx))(t); len(list) != 1 || list[0].Name != "nova-works/rocket" || !list[0].Private {
		t.Fatalf("got %+v", list)
	}

	// Another key does not open it, and no app of another number.
	kind(t, func() error {
		other := must(f.API().App(made.ID+1, "", made.Key))(t)
		_, err := other.Installations(ctx)
		return err
	}(), github.SignIn)

	a.Pause(true)
	_, err = c.Repos(ctx)
	kind(t, err, github.NoAccess)
	if !must(app.Installation(ctx, id))(t).Paused() {
		t.Error("the installation is not paused")
	}
	a.Pause(false)
	a.Uninstall()
	f.Pass(2 * time.Hour)
	_, err = c.Repos(ctx)
	kind(t, err, github.SignIn)
}

func TestInstallationToken(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	f.NewRepo("nova-works/rocket", true)
	c := installed(t, f, f.NewApp("nova-works"))
	made := func() int {
		n := 0
		for _, call := range f.Calls() {
			if strings.HasSuffix(call, "/access_tokens") {
				n++
			}
		}
		return n
	}
	must(c.Repos(ctx))(t)
	must(c.Repos(ctx))(t)
	if n := made(); n != 1 {
		t.Errorf("%d tokens for two calls", n)
	}
	f.Pass(56 * time.Minute)
	must(c.Repos(ctx))(t)
	if n := made(); n != 1 {
		t.Errorf("%d tokens when the old one was ending", n)
	}
	f.RevokeInstalled()
	must(c.Repos(ctx))(t)
	if n := made(); n != 1 {
		t.Errorf("%d tokens after the old one was revoked", n)
	}
}

func TestReleases(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	f.PageSize(2)
	repo := f.NewRepo("nova-works/rocket", true)
	for _, tag := range []string{"v1.0.0", "v1.1.0", "v1.2.0"} {
		repo.Release(githubtest.Release{Tag: tag, Title: tag, Notes: "Notes of " + tag})
	}
	repo.Release(githubtest.Release{Tag: "v1.3.0", Draft: true})
	c := installed(t, f, f.NewApp("nova-works"))
	tags := func(list []github.Release) (out []string) {
		for _, r := range list {
			out = append(out, r.Tag)
		}
		return out
	}

	list, etag, complete, err := c.Releases(ctx, "nova-works/rocket", "", false)
	if err != nil || complete || !slices.Equal(tags(list), []string{"v1.2.0", "v1.1.0"}) {
		t.Fatalf("the first page: %v, %v, %v", tags(list), complete, err)
	}
	if list[0].Notes != "Notes of v1.2.0" || list[0].PublishedAt.IsZero() {
		t.Errorf("got %+v", list[0])
	}
	list, _, complete, err = c.Releases(ctx, "nova-works/rocket", "", true)
	if err != nil || !complete || !slices.Equal(tags(list), []string{"v1.2.0", "v1.1.0", "v1.0.0"}) {
		t.Fatalf("all: %v, %v, %v", tags(list), complete, err)
	}
	_, _, _, err = c.Releases(ctx, "nova-works/rocket", etag, false)
	kind(t, err, github.NotChanged)
	f.ShowDrafts(true)
	list, _, _, err = c.Releases(ctx, "nova-works/rocket", etag, false)
	if err != nil || !list[0].Draft {
		t.Fatalf("with drafts: %v, %v", tags(list), err)
	}
}

func TestTags(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", false)
	sha := repo.Tag("v1.0.0", "main")
	c := f.API().Token(f.Token("ada", repo))
	list, etag, complete, err := c.Tags(ctx, "nova-works/rocket", "")
	if err != nil || !complete || !slices.Equal(list, []github.Tag{{Name: "v1.0.0", SHA: sha}}) {
		t.Fatalf("got %v, %v, %v", list, complete, err)
	}
	_, _, _, err = c.Tags(ctx, "nova-works/rocket", etag)
	kind(t, err, github.NotChanged)
	times := must(c.TagTimes(ctx, "nova-works/rocket", []string{"v1.0.0", "v9"}))(t)
	if len(times) != 1 || times["v1.0.0"].IsZero() {
		t.Errorf("got the times %v", times)
	}
	// Of several pages an etag would hide changes on the later ones.
	repo.Tag("v1.1.0", "main")
	f.PageSize(1)
	if _, etag, _, err = c.Tags(ctx, "nova-works/rocket", ""); etag != "" || err != nil {
		t.Errorf("got the etag %q, %v", etag, err)
	}
}

func TestPulls(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	f.PageSize(2)
	repo := f.NewRepo("nova-works/rocket", true)
	first := repo.Open(githubtest.Pull{Title: "First", Branch: "first", Draft: true})
	second := repo.Open(githubtest.Pull{Title: "Second", Text: "closes NOVA-2", Branch: "second"})
	third := repo.Open(githubtest.Pull{Title: "Third", Branch: "third", Author: "renewer[bot]"})
	fourth := repo.Open(githubtest.Pull{Title: "Fourth", Branch: "main", Fork: true, Association: "NONE", Author: "stranger"})
	seen := f.Now()
	f.Pass(time.Second)
	repo.Close(first)
	repo.Merge(second, "squash")
	repo.Build("third", "PENDING")
	c := installed(t, f, f.NewApp("nova-works"))

	list, etag, complete, err := c.ChangedPulls(ctx, "nova-works/rocket", seen.Add(time.Second), "")
	if err != nil || !complete || len(list) != 2 || list[0].Number != second || list[1].Number != first {
		t.Fatalf("changed: %+v, %v, %v", list, complete, err)
	}
	if list[0].State != github.Merged || list[0].Base != "main" || list[0].Text != "closes NOVA-2" || list[1].State != github.Closed {
		t.Errorf("got %+v", list)
	}
	_, _, _, err = c.ChangedPulls(ctx, "nova-works/rocket", seen, etag)
	kind(t, err, github.NotChanged)

	open, complete, err := c.OpenPulls(ctx, "nova-works/rocket")
	if err != nil || !complete || len(open) != 2 || !open[0].Bot || open[0].Author != "renewer" || open[0].Outside() || !open[1].Outside() {
		t.Fatalf("open: %+v, %v, %v", open, complete, err)
	}

	got := must(c.Pulls(ctx, "nova-works/rocket", []int64{second, 99, third, fourth}))(t)
	if len(got) != 3 || got[0].State != github.Merged || got[1].Build.State != "running" || !got[1].Bot || !got[2].Fork {
		t.Errorf("by number: %+v", got)
	}
}

func TestCompare(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	f.PageSize(2)
	repo := f.NewRepo("nova-works/rocket", true)
	repo.Tag("v1.0.0", "main")
	direct := repo.Commit("main", "tim", "Fix the pump\n\nrefs NOVA-3")
	merged := repo.Open(githubtest.Pull{Title: "Faster start", Branch: "nova-7-start", Commits: []string{"One", "Two"}})
	repo.Merge(merged, "merge")
	c := installed(t, f, f.NewApp("nova-works"))

	got := must(c.Compare(ctx, "nova-works/rocket", "v1.0.0", "main", github.MaxChanges))(t)
	if len(got.Commits) != 4 || got.Total != 4 || got.More || got.Unrelated {
		t.Fatalf("got %+v", got)
	}
	if c := got.Commits[0]; c.SHA != direct || c.Title != "Fix the pump" || c.Text != "refs NOVA-3" || c.Author != "tim" || len(c.Pulls) != 0 {
		t.Errorf("the direct commit: %+v", c)
	}
	if c := got.Commits[3]; !c.Merge || !slices.Equal(c.Pulls, []github.PullRef{{Number: merged, Merged: true, Base: "main"}}) {
		t.Errorf("the merge: %+v", c)
	}
	if cut := must(c.Compare(ctx, "nova-works/rocket", "v1.0.0", "main", 3))(t); len(cut.Commits) != 3 || !cut.More || cut.Total != 4 {
		t.Errorf("cut: %d of %d, %v", len(cut.Commits), cut.Total, cut.More)
	}
	if all := must(c.History(ctx, "nova-works/rocket", "refs/heads/main", github.MaxChanges))(t); len(all.Commits) != 5 || all.Head != got.Head {
		t.Errorf("the history has %d commits", len(all.Commits))
	}

	repo.Orphan("other")
	repo.Tag("v2.0.0", "other")
	for _, base := range []string{"v2.0.0", "v0.0.1"} {
		if got := must(c.Compare(ctx, "nova-works/rocket", base, "main", 10))(t); !got.Unrelated || len(got.Commits) != 0 {
			t.Errorf("from %s: %+v", base, got)
		}
	}
}

func TestBuilds(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	repo.Tag("v1.0.0", "main")
	repo.Build("main", "SUCCESS")
	other := repo.Commit("main", "ada", "Break it")
	repo.Build("main", "ERROR")
	asked := []string{"refs/tags/v1.0.0", other, "refs/tags/v9"}
	got := must(installed(t, f, f.NewApp("nova-works")).Builds(ctx, "nova-works/rocket", asked))(t)
	if len(got) != 2 || got["refs/tags/v1.0.0"].State != "passed" || got[other].State != "failed" || got[other].URL == "" {
		t.Errorf("got %+v", got)
	}
	f.Calls()
	person := f.API().Token(f.Token("ada", repo))
	if got := must(person.Builds(ctx, "nova-works/rocket", asked))(t); len(got) != 0 || len(f.Calls()) != 0 {
		t.Errorf("a token got %+v", got)
	}
}

func TestRenamed(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	c := f.API().Token(f.Token("ada", repo))
	repo.Rename("star-works/rocket-two")
	got, _, err := c.Repo(ctx, "nova-works/rocket", "")
	if err != nil || got.ID != repo.ID() || got.Name != "star-works/rocket-two" {
		t.Fatalf("got %+v, %v", got, err)
	}
	repo.Delete()
	_, _, err = c.Repo(ctx, "star-works/rocket-two", "")
	kind(t, err, github.Gone)
	_, _, err = c.Repo(ctx, "star-works/../user", "")
	kind(t, err, github.Refused)
}

func TestFailures(t *testing.T) {
	f, ctx := githubtest.New(), t.Context()
	repo := f.NewRepo("nova-works/rocket", true)
	token := f.Token("ada", repo)
	c := f.API().Token(token)
	for _, status := range []int{0, 500, 502, 503} {
		f.Fail(status)
		_, err := c.Me(ctx)
		kind(t, err, github.Down)
		if strings.Contains(err.Error(), "api.github.com") || strings.Contains(err.Error(), token) {
			t.Errorf("the error tells too much: %v", err)
		}
	}
	must(c.Me(ctx))(t)

	// After a limit nothing is asked until it is over, also not by a query.
	f.Limit(10 * time.Minute)
	_, err := c.Me(ctx)
	kind(t, err, github.Limited)
	if until := github.UntilOf(err); !until.Equal(f.Now().Add(10 * time.Minute)) {
		t.Errorf("wait until %v", until)
	}
	f.Calls()
	_, err = c.Me(ctx)
	kind(t, err, github.Limited)
	if calls := f.Calls(); len(calls) != 0 {
		t.Errorf("it went on asking: %v", calls)
	}
	_, err = c.Compare(ctx, "nova-works/rocket", "v1", "main", 10)
	kind(t, err, github.Limited)
	f.Pass(11 * time.Minute)
	must(c.Me(ctx))(t)

	end := f.Now().Add(time.Hour).Truncate(time.Second)
	f.Expire(token, end)
	must(c.Me(ctx))(t)
	if !c.Expires().Equal(end) {
		t.Errorf("it ends %v, want %v", c.Expires(), end)
	}
	f.Pass(2 * time.Hour)
	_, err = c.Me(ctx)
	kind(t, err, github.SignIn)
}

// A token must never follow a redirect to another host.
func TestRedirects(t *testing.T) {
	var asked []string
	api := github.API{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
		asked = append(asked, r.URL.Host)
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://example.com/user"}}, Body: http.NoBody, Request: r}
	})}}
	_, err := api.Token("secret").Me(t.Context())
	kind(t, err, github.Refused)
	if !slices.Equal(asked, []string{"api.github.com"}) {
		t.Errorf("asked %v", asked)
	}
}

type roundTrip func(r *http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func TestMessages(t *testing.T) {
	f := githubtest.New()
	repo := f.NewRepo("nova-works/rocket", true)
	a := f.NewApp("nova-works")
	f.Messages()
	repo.Release(githubtest.Release{Tag: "v1.0.0", Notes: "Soon", Draft: true})
	list := f.Messages()
	if len(list) != 1 || !github.Signed(a.Secret(), list[0].Body, list[0].Signature) {
		t.Fatalf("got %d messages", len(list))
	}
	m := must(github.ParseMessage(list[0].Event, list[0].Body))(t)
	if m.Repo != repo.ID() || m.Installation == 0 || m.Release == nil || !m.Release.Draft || m.Release.Notes != "Soon" || m.AboutAccount() {
		t.Errorf("got %+v", m)
	}
	_, err := github.ParseMessage("push", []byte("{"))
	kind(t, err, github.Refused)
}

func TestFailureMessageDetailsAndRedaction(t *testing.T) {
	reqTok := "ghs_" + "requestTokValue12345"
	otherTok := "ghp_" + "otherTokValue98765"
	patTok := "github_pat_" + "0123456789abcdef012345"
	cases := []struct {
		name string
		body string
		want string
		forb []string
	}{
		{
			name: "object message",
			body: `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"No commits between main and feature"}]}`,
			want: "Validation Failed: No commits between main and feature",
		},
		{
			name: "field and code",
			body: `{"message":"Validation Failed","errors":[{"resource":"PullRequest","field":"base","code":"invalid"}]}`,
			want: "Validation Failed: PullRequest.base invalid",
		},
		{
			name: "string array",
			body: `{"message":"Validation Failed","errors":["branch missing","head empty"]}`,
			want: "Validation Failed: branch missing; head empty",
		},
		{
			name: "unexpected errors shape keeps message",
			body: `{"errors":{"nested":true},"message":"Validation Failed"}`,
			want: "Validation Failed",
		},
		{
			name: "redacts tokens and urls",
			body: `{"message":"Validation Failed","errors":[{"message":"Bad token ` + reqTok + ` ` + otherTok + ` ` + patTok + ` Bearer abcdef123456 at https://private.example.invalid/repo?k=1 and file:///etc/passwd"}]}`,
			want: "Validation Failed: Bad token [redacted] [redacted] [redacted] Bearer [redacted] at [url] and [url]",
			forb: []string{reqTok, otherTok, patTok, "abcdef123456", "private.example.invalid", "/etc/passwd"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := github.API{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
				return &http.Response{
					StatusCode: http.StatusUnprocessableEntity,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tc.body)),
					Request:    r,
				}
			})}}
			_, err := api.Token(reqTok).CreatePull(t.Context(), "nova-works/rocket", github.CreatePullInput{
				Title: "T", Head: "feat", Base: "main",
			})
			kind(t, err, github.Refused)
			if !strings.HasSuffix(err.Error(), ": "+tc.want) {
				t.Fatalf("got %q, want suffix %q", err.Error(), ": "+tc.want)
			}
			for _, bad := range tc.forb {
				if strings.Contains(err.Error(), bad) {
					t.Fatalf("error leaked %q: %q", bad, err.Error())
				}
			}
		})
	}
}
