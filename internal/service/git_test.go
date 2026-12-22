package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// connected adds the account of an app and a repository of a project to the
// database, as they are after connecting.
func (e *env) connected(app *githubtest.App, installation int64, repo *githubtest.Repo) (accountID, repoID, projectRepoID string) {
	e.t.Helper()
	accountID, repoID, projectRepoID = store.NewID(), store.NewID(), store.NewID()
	now := e.clock().UnixMilli()
	e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, app_id, app_client_id, app_slug, installation_id, secret, message_secret, messages, state_at, created_at)
		VALUES (?, ?, 'app', 1, 'nova-works', ?, ?, ?, ?, ?, ?, TRUE, ?, ?)`,
		accountID, e.ws.ID, app.ID(), app.ClientID(), app.Slug(), installation, e.sealGitKey(accountID, app.Key()), e.sealGitMessageSecret(accountID, app.Secret()), now, now)
	e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES (?, ?, ?, ?, ?, 'main', ?, ?)`,
		repoID, e.ws.ID, accountID, repo.ID(), repo.Name(), now, now)
	e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES (?, ?, ?, ?, ?)`, projectRepoID, e.p.ID, repoID, now, now)
	return accountID, repoID, projectRepoID
}

func TestGitClient(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), githubtest.New()
		e.HTTP, e.clock = fake.Client(), fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		account, _, _ := e.connected(app, app.Install(repo), repo)

		client := must(e.gitClient(ctx, account))(t)
		if got, _, err := client.Repo(ctx, repo.Name(), ""); err != nil || got.Name != repo.Name() {
			t.Fatalf("reading: %v %v", got, err)
		}
		if again := must(e.gitClient(ctx, account))(t); again != client {
			t.Error("the token of an hour is forgotten")
		}
		if got := must(e.gitMessageSecret(ctx, account))(t); got != app.Secret() {
			t.Error("the secret of messages differs")
		}
		if got := must(e.gitMessageSecret(ctx, "unknown"))(t); got != "" {
			t.Error("an unknown account has a secret")
		}
		// A secret that was put into the row of another account opens nothing.
		e.sql(`UPDATE git_accounts SET secret = ? WHERE id = ?`, e.sealGitKey("another", app.Key()), account)
		if _, err := e.gitClient(ctx, account); err == nil {
			t.Error("a foreign secret was accepted")
		}
		e.sql(`UPDATE git_accounts SET installation_id = NULL WHERE id = ?`, account)
		if _, err := e.gitClient(ctx, account); github.KindOf(err) != github.SignIn {
			t.Errorf("not installed: %v", err)
		}
	})
}

func TestGitRowsStay(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), githubtest.New()
		repo, app := fake.NewRepo("nova-works/rocket", true), fake.NewApp("nova-works")
		account, repoID, link := e.connected(app, app.Install(repo), repo)
		release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t)
		e.sql(`INSERT INTO git_releases (id, project_repo_id, release_id, external_id, tag, url, changed_at, created_at) VALUES ('r', ?, ?, 1, 'v1.0.0', 'https://github.com', 1, 1)`, link, release.ID)

		connections := must(selectProjectRepos(ctx, e.DB.Q(), `WHERE pr.project_id = ?`, e.p.ID))(t)
		if len(connections) != 1 || !connections[0].Messages || deref(connections[0].AccountKind) != "app" || connections[0].OpenedStatusGone {
			t.Errorf("connections: %+v", connections)
		}
		accounts := must(selectGitAccounts(ctx, e.DB.Q(), `WHERE ga.workspace_id = ?`, e.ws.ID))(t)
		if len(accounts) != 1 || accounts[0].RepoCount != 1 || accounts[0].URL == nil {
			t.Errorf("accounts: %+v", accounts)
		}

		e.ok(e.DeleteRelease(ctx, e.owner, release.ID))
		if e.count(`SELECT COUNT(*) FROM git_releases WHERE release_id IS NULL`) != 1 {
			t.Error("a release that was deleted here would come back")
		}
		e.sql(`DELETE FROM git_accounts WHERE id = ?`, account)
		if e.count(`SELECT COUNT(*) FROM git_repos WHERE account_id IS NULL`) != 1 {
			t.Error("what was read is gone with the account")
		}
		// The status that was chosen for a movement is deleted.
		e.sql(`UPDATE project_repos SET merged_status_id = 'deleted' WHERE repo_id = ?`, repoID)
		if connections = must(selectProjectRepos(ctx, e.DB.Q(), `WHERE pr.id = ?`, link))(t); !connections[0].MergedStatusGone || connections[0].AccountState != nil {
			t.Errorf("after deleting: %+v", connections[0])
		}
	})
}

func TestAskGitRepo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, fake := t.Context(), githubtest.New()
		repo, app := fake.NewRepo("nova-works/rocket", true), fake.NewApp("nova-works")
		_, id, _ := e.connected(app, app.Install(repo), repo)
		now := time.UnixMilli(1_700_000_000_000)
		e.clock = func() time.Time { return now }
		later := now.Add(time.Hour).UnixMilli()
		for _, x := range []struct {
			name     string
			readAt   any
			failures int
			urgent   bool
			want     int64
		}{
			{"never read", nil, 0, false, now.UnixMilli()},
			{"read long ago", now.UnixMilli() - 60_000, 0, false, now.UnixMilli()},
			{"read just now", now.UnixMilli() - 1000, 0, false, now.UnixMilli() + 9000},
			{"while it fails", now.UnixMilli() - 60_000, 2, false, later},
			{"while it fails, by a person", now.UnixMilli() - 60_000, 2, true, now.UnixMilli()},
		} {
			e.sql(`UPDATE git_repos SET read_at = ?, failures = ?, next_read_at = ?, asked_at = NULL WHERE id = ?`, x.readAt, x.failures, later, id)
			e.ok(e.askGitRepo(ctx, e.DB.Q(), id, x.urgent))
			if e.count(`SELECT COUNT(*) FROM git_repos WHERE next_read_at = ? AND asked_at = ?`, x.want, now.UnixMilli()) != 1 {
				t.Errorf("%s: the next round is at another time", x.name)
			}
		}
	})
}
