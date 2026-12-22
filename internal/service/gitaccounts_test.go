package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

// withGitHub gives the service a GitHub of its own.
func (e *env) withGitHub() *githubtest.Fake {
	fake := githubtest.New()
	e.HTTP, e.clock = fake.Client(), fake.Now
	return fake
}

func (e *env) tokenAccount(fake *githubtest.Fake, repos ...*githubtest.Repo) GitAccount {
	e.t.Helper()
	return must(e.AddGitToken(e.t.Context(), e.owner, e.ws.ID, GitTokenInput{Token: fake.Token("ada", repos...)}))(e.t)
}

func (e *env) notices(kind string) int {
	return e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, kind)
}

// TestGitRights: names of private repositories are only for people who manage the
// workspace, and no key connects anything.
func TestGitRights(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo := fake.NewRepo("nova-works/rocket", true)
		account := e.tokenAccount(fake, repo)
		in := ProjectRepoInput{AccountID: account.ID, ExternalID: repo.ID()}
		connected := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, in))(t)

		lead := e.join("Lena Lead", "member")
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "lead"))(t)
		for who, x := range map[string]struct {
			a    Actor
			code string
		}{
			"a key":            {e.key(e.owner, "", []string{"read", "write", "delete"}), "session_required"},
			"a lead":           {lead, "forbidden"},
			"somebody outside": {e.person("Otto Outside"), "not_found"},
		} {
			_, _, start := e.StartGitApp(ctx, x.a, e.ws.ID, GitAppInput{})
			_, token := e.AddGitToken(ctx, x.a, e.ws.ID, GitTokenInput{Token: "github_pat_9"})
			_, list := e.GitAccounts(ctx, x.a, e.ws.ID)
			_, choices := e.GitRepoChoices(ctx, x.a, account.ID)
			_, preview := e.PreviewProjectRepo(ctx, x.a, e.p.ID, in)
			_, connect := e.ConnectProjectRepo(ctx, x.a, e.p.ID, in)
			_, branch := e.UpdateProjectRepo(ctx, x.a, connected.ID, ProjectRepoChange{Branch: ptr("next")})
			for what, err := range map[string]error{"starting": start, "a token": token, "the accounts": list, "the choice": choices, "the preview": preview,
				"connecting": connect, "the branch": branch, "removing": e.DeleteGitAccount(ctx, x.a, account.ID)} {
				if codeOf(err) != x.code {
					t.Errorf("%s: %s answers %q, want %q", who, what, codeOf(err), x.code)
				}
			}
		}
		// The connection itself is a matter of the project.
		must(e.UpdateProjectRepo(ctx, lead, connected.ID, ProjectRepoChange{MergedStatusID: &e.p.Statuses[0].ID}))(t)
		e.ok(e.DisconnectProjectRepo(ctx, lead, connected.ID))

		other := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Other")}))(t)
		far := must(e.CreateProject(ctx, e.owner, other.ID, ProjectInput{Name: ptr("Far"), Key: ptr("FAR")}))(t)
		_, err := e.ConnectProjectRepo(ctx, e.owner, far.ID, in)
		e.refused(err, "not_found")
	})
}

func TestGitTokens(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo := fake.NewRepo("nova-works/rocket", true)
		add := func(token string) error {
			_, err := e.AddGitToken(ctx, e.owner, e.ws.ID, GitTokenInput{Token: token})
			return err
		}
		for _, token := range []string{"ghp_0123456789abcdef", "gho_0123456789abcdef", "ghs_0123.456-789", strings.Repeat("0a", 20)} {
			e.refused(add(token), "git_token_classic")
		}
		e.refused(add("not a token"), "git_token")
		e.refused(add("github_pat_0"), "git_token")
		e.refused(add(fake.Token("ada")), "git_no_repos")

		first := fake.Token("ada", repo)
		fake.Expire(first, fake.Now().Add(20*24*time.Hour))
		old := must(e.AddGitToken(ctx, e.owner, e.ws.ID, GitTokenInput{Token: " " + first + "\n"}))(t)
		if old.Name != "nova-works" || old.State != "ok" || old.ExpiresAt == nil || old.Messages {
			t.Fatalf("the account: %+v", old)
		}
		must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, ProjectRepoInput{AccountID: old.ID, ExternalID: repo.ID()}))(t)

		watch := func(d time.Duration) {
			t.Helper()
			fake.Pass(d)
			e.ok(e.WatchGitAccounts(ctx))
			e.ok(e.WatchGitAccounts(ctx))
		}
		if watch(5 * 24 * time.Hour); e.notices(noticeGitExpires) != 0 {
			t.Error("a warning 15 days before")
		}
		if watch(2 * 24 * time.Hour); e.notices(noticeGitExpires) != 1 {
			t.Errorf("%d warnings", e.notices(noticeGitExpires))
		}
		if watch(14 * 24 * time.Hour); e.notices(noticeGitExpired) != 1 {
			t.Errorf("%d notices about the end", e.notices(noticeGitExpired))
		}
		// The reader finds the same out, and nobody hears it twice.
		e.ok(e.gitAccountFailed(ctx, old.ID, &github.Error{Kind: github.SignIn}))
		if e.notices(noticeGitExpired) != 1 {
			t.Error("one end, two notices")
		}

		fresh := e.tokenAccount(fake, repo)
		if fresh.RepoCount != 1 || e.count(`SELECT COUNT(*) FROM git_accounts`) != 1 {
			t.Errorf("a new token does not take the place of the old one: %+v", fresh)
		}
		// Losing one repository is not losing the account.
		e.ok(e.gitAccountFailed(ctx, fresh.ID, &github.Error{Kind: github.NoAccess}))
		if got := must(e.GitAccounts(ctx, e.owner, e.ws.ID))(t); len(got) != 1 || got[0].State != "ok" {
			t.Errorf("the account: %+v", got)
		}
	})
}

func TestProjectRepos(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, other := fake.NewRepo("nova-works/rocket", true), fake.NewRepo("nova-works/engine", false)
		repo.Commit("main", "ada", "Begin")
		repo.Branch("next", "main")
		repo.Release(githubtest.Release{Tag: "v1.0.0"})
		repo.Release(githubtest.Release{Tag: "v1.1.0-rc.1", Prerelease: true})
		must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t)
		e.join("Mia Member", "member")
		account := e.tokenAccount(fake, repo, other)
		in := ProjectRepoInput{AccountID: account.ID, ExternalID: repo.ID(), FollowsReleases: true, TakePast: true}

		preview := must(e.PreviewProjectRepo(ctx, e.owner, e.p.ID, in))(t)
		if preview.ReleaseSource != "releases" || preview.Releases != 2 || preview.Matched != 1 || preview.Added != 1 || preview.Prereleases != 1 || !preview.WiderReaders || preview.OpenedStatusID == nil {
			t.Errorf("the preview: %+v", preview)
		}
		wrong := in
		wrong.OpenedStatusID = ptr("elsewhere")
		_, err := e.ConnectProjectRepo(ctx, e.owner, e.p.ID, wrong)
		e.refused(err, "invalid")
		wrong = in
		wrong.Branch = ptr("missing")
		_, err = e.ConnectProjectRepo(ctx, e.owner, e.p.ID, wrong)
		e.refused(err, "git_branch")

		got := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, in))(t)
		if got.Past != "waiting" || got.ReleaseSource != "releases" || got.Name != "nova-works/rocket" || deref(got.AccountKind) != "token" {
			t.Errorf("connected: %+v", got)
		}
		_, err = e.ConnectProjectRepo(ctx, e.owner, e.p.ID, in)
		e.refused(err, "exists")
		second := ProjectRepoInput{AccountID: account.ID, ExternalID: other.ID(), FollowsReleases: true}
		_, err = e.ConnectProjectRepo(ctx, e.owner, e.p.ID, second)
		e.refused(err, "git_releases_taken")
		second.FollowsReleases = false
		beside := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, second))(t)
		_, err = e.UpdateProjectRepo(ctx, e.owner, beside.ID, ProjectRepoChange{FollowsReleases: ptr(true)})
		e.refused(err, "git_releases_taken")

		e.sql(`UPDATE git_repos SET etags = '{"head":"x"}', head = 'abc', listed_at = 1`)
		if got = must(e.UpdateProjectRepo(ctx, e.owner, got.ID, ProjectRepoChange{Branch: ptr("next")}))(t); deref(got.Branch) != "next" {
			t.Errorf("the branch: %+v", got)
		}
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND etags = '{}' AND head IS NULL AND listed_at IS NULL`, got.RepoID) != 1 {
			t.Error("another branch is read as if it were the same")
		}

		e.ok(e.DisconnectProjectRepo(ctx, e.owner, got.ID))
		if list := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t); len(list) != 1 || list[0].ID != beside.ID {
			t.Errorf("after disconnecting: %+v", list)
		}
		if again := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, in))(t); again.ID != got.ID {
			t.Error("what was read before is not found again")
		}

		e.ok(e.DeleteGitAccount(ctx, e.owner, account.ID))
		if list := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t); len(list) != 2 || list[0].AccountState != nil {
			t.Errorf("without an account: %+v", list)
		}
		_, err = e.ReadProjectRepo(ctx, e.owner, got.ID)
		e.refused(err, "git_account_gone")
		// A new account that can read them brings both back.
		e.tokenAccount(fake, repo, other)
		if list := must(e.ProjectRepos(ctx, e.owner, e.p.ID))(t); deref(list[0].AccountState) != "ok" || deref(list[1].AccountState) != "ok" {
			t.Errorf("with a new account: %+v", list)
		}
		if e.count(`SELECT COUNT(*) FROM audit_log WHERE details LIKE '%github_pat%'`) != 0 {
			t.Error("the audit log has a token")
		}
	})
}

// What came out before somebody followed the releases is the past, also when the
// repository was connected long before.
func TestFollowReleasesLater(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo := fake.NewRepo("nova-works/rocket", true)
		account := e.tokenAccount(fake, repo)
		link := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, ProjectRepoInput{AccountID: account.ID, ExternalID: repo.ID()}))(t)
		names := func() string {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			var names []string
			for _, r := range must(e.Releases(ctx, e.owner, e.p.ID))(t) {
				names = append(names, r.Name)
			}
			return strings.Join(names, " ")
		}
		fake.Pass(time.Hour)
		repo.Release(githubtest.Release{Tag: "v1.0.0"})
		fake.Pass(time.Hour)
		must(e.UpdateProjectRepo(ctx, e.owner, link.ID, ProjectRepoChange{FollowsReleases: ptr(true)}))(t)
		if got := names(); got != "" {
			t.Errorf("from before: %s", got)
		}
		repo.Release(githubtest.Release{Tag: "v1.1.0"})
		if got := names(); got != "v1.1.0" {
			t.Errorf("from now on: %q", got)
		}
	})
}

// A token that is chosen for another project does not take a repository from an app that
// reads it well.
func TestTokenLeavesRepoToApp(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, app := fake.NewRepo("nova-works/rocket", true), fake.NewApp("nova-works")
		first, repoID, _ := e.connected(app, app.Install(repo), repo)
		account := e.tokenAccount(fake, repo)
		reader := func() string { return e.oneText(`SELECT account_id FROM git_repos WHERE id = ?`, repoID) }
		connect := func(p ProjectDetail) {
			must(e.ConnectProjectRepo(ctx, e.owner, p.ID, ProjectRepoInput{AccountID: account.ID, ExternalID: repo.ID()}))(t)
		}
		if connect(e.project("Second", "SEC")); reader() != first {
			t.Error("the token took the repository from the app")
		}
		e.sql(`UPDATE git_repos SET state = 'no_access'`)
		if connect(e.project("Third", "THI")); reader() != account.ID {
			t.Error("the app keeps a repository that it cannot read")
		}

		// Nobody tells a token how a build ended.
		e.sql(`UPDATE git_repos SET build_state = 'running', build_url = 'https://github.com', next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE build_state IS NULL AND build_url IS NULL AND failures = 0`) != 1 {
			t.Error("a build runs for ever")
		}
	})
}

func TestReceiveGitMessage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), e.withGitHub()
		repo, app := fake.NewRepo("nova-works/rocket", true), fake.NewApp("nova-works")
		account, repoID, _ := e.connected(app, app.Install(repo), repo)
		fake.Messages()
		repo.Commit("main", "ada", "Work")
		sent := fake.Messages()
		if len(sent) == 0 {
			t.Fatal("no message")
		}
		m := sent[0]
		receive := func(account, event, signature string, body []byte) error {
			after, err := e.ReceiveGitMessage(ctx, "192.0.2.7", account, event, signature, body)
			if err == nil && after != nil {
				err = after(ctx)
			}
			return err
		}
		asked := func() int {
			return e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND asked_at IS NOT NULL AND last_message_at IS NOT NULL`, repoID)
		}
		changed := []byte(strings.Replace(string(m.Body), "{", "{ ", 1))
		for name, err := range map[string]error{
			"changed":           receive(account, m.Event, m.Signature, changed),
			"not signed":        receive(account, m.Event, "", m.Body),
			"signed by another": receive(account, m.Event, github.Sign("other", m.Body), m.Body),
			"unknown account":   receive("nothing", m.Event, m.Signature, m.Body),
		} {
			if codeOf(err) != "unauthenticated" || asked() != 0 {
				t.Errorf("%s: %v", name, err)
			}
		}
		e.ok(receive(account, m.Event, m.Signature, m.Body))
		if asked() != 1 {
			t.Error("a message does not ask for a look")
		}
		// Twice, or of a kind that nobody wants, does no harm.
		e.ok(receive(account, m.Event, m.Signature, m.Body))
		e.ok(receive(account, "star", github.Sign(app.Secret(), []byte("not JSON")), []byte("not JSON")))

		state := func() (out string) {
			e.ok(e.DB.Q().Get(ctx, &out, `SELECT state FROM git_accounts WHERE id = ?`, account))
			return out
		}
		e.sql(`UPDATE git_accounts SET external_id = ?`, ownerIDs(e, account)[0])
		for _, x := range []struct {
			change func()
			want   string
		}{
			{func() { app.Pause(true) }, "paused"},
			{func() { app.Pause(false) }, "ok"},
			{app.Uninstall, "no_access"},
			{func() { app.Install(repo) }, "ok"},
		} {
			x.change()
			for _, m := range fake.Messages() {
				// Repeated and late: what counts is what GitHub says now.
				e.ok(receive(account, m.Event, m.Signature, m.Body))
				e.ok(receive(account, m.Event, m.Signature, m.Body))
			}
			if got := state(); got != x.want {
				t.Errorf("the account is %s, want %s", got, x.want)
			}
		}
		if e.notices(noticeGitPaused) != 1 || e.notices(noticeGitNoAccess) != 1 {
			t.Error("not one notice for each trouble")
		}
	})
}

// ownerIDs asks where the app of an account is installed. The helper connected does not
// know the number of the owner.
func ownerIDs(e *env, account string) (ids []int64) {
	e.t.Helper()
	app := must(e.gitApp(e.t.Context(), account))(e.t)
	for _, at := range must(app.Installations(e.t.Context()))(e.t) {
		ids = append(ids, at.Account.ID)
	}
	return ids
}
