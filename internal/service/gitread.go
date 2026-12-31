package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// The reader. It compares what GitHub has with what Kura has and never trusts a
// message, so lost, repeated and wrongly ordered ones do no harm.

const (
	// gitRoundTime bounds a round. What it did not get to is done in the next one.
	gitRoundTime = 5 * time.Minute
	// gitLease is longer, so that a round is over before another one can begin.
	gitLease = gitRoundTime + time.Minute
	// gitListTime is how often the complete list of releases is read, which finds
	// changes of old ones.
	gitListTime = 24 * time.Hour
)

type blockerPRChange struct {
	changeID string
	number   int64
	branch   string
}

// gitVisit is one round of one repository. Its parts read first and write in short
// transactions afterwards, each of which can be repeated. What they put into etags
// and the fields below it is saved only when the whole round worked.
type gitVisit struct {
	repo   gitRepo
	client *github.Client
	start  time.Time
	// projects are the connections that are on, in the order of their IDs.
	projects []ProjectRepo
	etags    gitEtags
	// full asks for the complete list of releases, once a day.
	full bool
	// renewed says that the connections are others than in the last round, so what is
	// known already has to be looked at again for them.
	renewed bool
	// known are the connections that the last round that worked read too. What is new in
	// them came since, whatever date it has.
	known []string
	// unsettled says that GitHub may not know yet which pull request brought a commit.
	unsettled bool
	// relist says that the complete list has to be read again soon.
	relist bool
	// again says that there is more to do, so the next round follows directly.
	again bool
	// againAt schedules the next round early (Unix millis), e.g. for a grace timer.
	againAt int64
	// found says that the repository itself could be read.
	found bool

	head       string
	pullsUntil int64
	// linked are the pull requests that this round looked at.
	linked map[int64]bool
	// pullText caches scrubbed descriptions of open/draft same-repo pull requests for pull.opened.
	pullText map[int64]string
	// remark is shown to people although the round worked.
	remark string
	// addresses are those on issues that nothing was found for yet.
	addresses []codeAddress
	// since is from when on pull requests move the issues of a project.
	since map[string]int64
	// touched are the projects that open browsers should load again.
	touched map[string]bool
	// blockerPRs and blockerIssues track PR changes whose blocked issues need wait re-evaluation.
	blockerPRs    []blockerPRChange
	blockerIssues map[string]bool
}

// following are the connections whose releases follow the repository. Those that go
// by releases come first, because they say more than tags.
func (v *gitVisit) following() []ProjectRepo {
	out := slices.DeleteFunc(slices.Clone(v.projects), func(p ProjectRepo) bool { return !p.FollowsReleases })
	slices.SortStableFunc(out, func(a, b ProjectRepo) int { return strings.Compare(a.ReleaseSource, b.ReleaseSource) })
	return out
}

func (v *gitVisit) touch(projectID string) { v.touched[projectID] = true }

func (v *gitVisit) touchBlockerPR(changeID string, number int64, branch string) {
	if changeID == "" {
		return
	}
	v.blockerPRs = append(v.blockerPRs, blockerPRChange{changeID: changeID, number: number, branch: branch})
}

func (v *gitVisit) touchBlockerIssue(issueID string) {
	if issueID == "" {
		return
	}
	if v.blockerIssues == nil {
		v.blockerIssues = make(map[string]bool)
	}
	v.blockerIssues[issueID] = true
}

func (v *gitVisit) wakeAt(ms int64) {
	if ms > 0 && (v.againAt == 0 || ms < v.againAt) {
		v.againAt = ms
	}
}

func (v *gitVisit) touchAll() {
	for _, p := range v.projects {
		v.touch(p.ProjectID)
	}
}

// takesPast tells whether the releases from before are being taken over, also those
// that were deleted here.
func (p ProjectRepo) takesPast() bool { return p.Past == "waiting" || p.Past == "running" }

// connectionsKey names the connections of a round, so that a change is noticed
// whoever made it.
func connectionsKey(projects []ProjectRepo) string {
	parts := make([]string, len(projects))
	for i, p := range projects {
		parts[i] = p.connection()
	}
	return strings.Join(parts, " ")
}

func (p ProjectRepo) connection() string {
	return fmt.Sprintf("%s:%d:%t:%s", p.ID, p.EnabledAt, p.FollowsReleases, p.ReleaseSource)
}

// ReadGitRepos reads every repository that is due, one after another. It returns when
// none is left.
func (s *Service) ReadGitRepos(ctx context.Context) error {
	for ctx.Err() == nil {
		repo, err := s.takeGitRepo(ctx)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.readGitRepo(ctx, repo); err != nil {
			return err
		}
	}
	return nil
}

// takeGitRepo takes the lease of the next repository that is due. Its end is also
// what tells this round from any other one.
func (s *Service) takeGitRepo(ctx context.Context) (repo gitRepo, err error) {
	now := s.clock()
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		query := `SELECT gr.id FROM git_repos gr WHERE gr.next_read_at <= ? AND (gr.locked_until IS NULL OR gr.locked_until <= ?) AND gr.account_id IS NOT NULL
			AND EXISTS (SELECT 1 FROM project_repos pr JOIN projects p ON p.id = pr.project_id WHERE pr.repo_id = gr.id AND pr.enabled AND p.archived_at IS NULL)
			ORDER BY gr.next_read_at, gr.id LIMIT 1`
		if q.Dialect == store.Postgres {
			query += " FOR NO KEY UPDATE OF gr SKIP LOCKED"
		}
		var id string
		if err := q.Get(ctx, &id, query, now.UnixMilli(), now.UnixMilli()); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE git_repos SET locked_until = ? WHERE id = ?`, now.Add(gitLease).UnixMilli(), id); err != nil {
			return err
		}
		return q.Get(ctx, &repo, `SELECT * FROM git_repos WHERE id = ?`, id)
	})
	return repo, err
}

func (s *Service) readGitRepo(ctx context.Context, repo gitRepo) error {
	v := &gitVisit{repo: repo, etags: repo.etags(), start: s.clock(), linked: map[int64]bool{}, pullText: map[int64]string{}, touched: map[string]bool{}, since: map[string]int64{}}
	timed, cancel := context.WithTimeout(ctx, gitRoundTime)
	defer cancel()
	failure := s.visitGitRepo(timed, v)
	if failure != nil && timed.Err() != nil {
		// A database says this in its own words.
		failure = timed.Err()
	}
	// What was done is written down even when the server is stopping.
	saving := context.WithoutCancel(ctx)
	if ctx.Err() != nil {
		return s.DB.Q().Exec(saving, `UPDATE git_repos SET locked_until = NULL WHERE id = ? AND locked_until = ?`, repo.ID, repo.LockedUntil)
	}
	if err := s.finishGitRound(saving, v, failure); err != nil {
		return err
	}
	switch kind := github.KindOf(failure); {
	case failure == nil:
		return s.gitAccountWorks(saving, *repo.AccountID)
	case kind == github.SignIn || kind == github.NoAccess:
		return s.gitAccountFailed(saving, *repo.AccountID, failure)
	case kind == 0 && !errors.Is(failure, context.DeadlineExceeded) && !errors.Is(failure, errNotFound):
		s.Log.Error("reading a repository failed", "id", repo.ID, "err", failure)
	}
	return nil
}

// visitGitRepo is the round itself.
func (s *Service) visitGitRepo(ctx context.Context, v *gitVisit) (err error) {
	if v.projects, err = selectProjectRepos(ctx, s.DB.Q(), `JOIN projects p ON p.id = pr.project_id WHERE pr.repo_id = ? AND pr.enabled AND p.archived_at IS NULL ORDER BY pr.id`, v.repo.ID); err != nil {
		return err
	}
	if v.client, err = s.gitClient(ctx, *v.repo.AccountID); err != nil {
		return err
	}
	if err := s.findGitRepo(ctx, v); err != nil {
		return err
	}
	if v.repo.former, err = formerNames(ctx, s.DB.Q(), v.repo.ID); err != nil {
		return err
	}
	v.found = true
	v.known = strings.Fields(v.etags.Asked)
	if asked := connectionsKey(v.projects); asked != v.etags.Asked {
		v.renewed = true
		v.etags = gitEtags{Repo: v.etags.Repo, Asked: asked}
	}
	if branch := v.repo.branch(); branch != v.etags.Branch {
		v.etags.Branch, v.etags.Head, v.etags.Since = branch, "", nil
	}
	v.full = v.renewed || v.repo.ListedAt == nil || v.start.Sub(time.UnixMilli(*v.repo.ListedAt)) >= gitListTime || slices.ContainsFunc(v.projects, ProjectRepo.takesPast)
	if err := s.readReleases(ctx, v); err != nil {
		return err
	}
	if err := s.readChanges(ctx, v); err != nil {
		return err
	}
	return s.readIssues(ctx, v)
}

// findGitRepo makes sure that the name still means the same repository, and learns
// the new one after it was renamed or moved to another owner.
func (s *Service) findGitRepo(ctx context.Context, v *gitVisit) error {
	found, etag, err := v.client.Repo(ctx, v.repo.Name, v.etags.Repo)
	taken := false
	switch kind := github.KindOf(err); {
	case kind == github.NotChanged:
		return nil
	case err != nil && kind != github.Gone:
		return err
	case err != nil || found.ID != v.repo.ExternalID:
		// Somebody else has the name by now, or nobody.
		taken = err == nil
		all, err := v.client.Repos(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(r github.Repo) bool { return r.ID == v.repo.ExternalID })
		if i < 0 {
			return &github.Error{Kind: github.Gone, Message: "the repository is not there or not shown"}
		}
		found, etag = all[i], ""
	}
	v.etags.Repo = etag
	if found.Name == v.repo.Name && found.Private == v.repo.Private && found.DefaultBranch == v.repo.DefaultBranch {
		return nil
	}
	was := v.repo
	v.repo.Name, v.repo.Private, v.repo.DefaultBranch = found.Name, found.Private, found.DefaultBranch
	return s.changeCode(ctx, v, func(q *store.Q) error {
		if err := renameGitRepo(ctx, q, was, found.Name); err != nil {
			return err
		}
		if taken {
			if err := takeRepoName(ctx, q, was.WorkspaceID, was.Name); err != nil {
				return err
			}
		}
		return q.Exec(ctx, `UPDATE git_repos SET private = ?, default_branch = ? WHERE id = ?`, found.Private, found.DefaultBranch, v.repo.ID)
	})
}

// finishGitRound saves how far a round came and when the next one is. After a failure
// everything stays as it was, so the next one asks for the same again.
func (s *Service) finishGitRound(ctx context.Context, v *gitVisit, failure error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "git_repos", v.repo.ID); err != nil {
			return err
		}
		var is gitRepo
		if err := q.Get(ctx, &is, `SELECT * FROM git_repos WHERE id = ?`, v.repo.ID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if is.LockedUntil == nil || *is.LockedUntil != *v.repo.LockedUntil {
			return nil
		}
		now := s.clock()
		if failure != nil {
			is.Failures++
			if is.FailingSince == nil {
				is.FailingSince = new(now.UnixMilli())
				v.touchAll()
			}
			kind := github.KindOf(failure)
			if kind == github.NoAccess || kind == github.Gone && !v.found {
				is.State = "no_access"
			}
			next := nextRound(failure, is.Failures, now)
			if kind == github.Gone && v.found {
				// Only a part is missing, which can come back soon.
				next = nextRound(errNotFound, is.Failures, now)
			}
			is.LastError, is.NextReadAt = shorten(gitFailure(failure)), next.UnixMilli()
		} else {
			if is.FailingSince != nil || is.State != "ok" || is.LastError != v.remark {
				v.touchAll()
			}
			is.Failures, is.FailingSince, is.State, is.LastError = 0, nil, "ok", v.remark
			is.EtagsRaw, is.ReadAt = toJSON(v.etags), new(v.start.UnixMilli())
			if v.full {
				is.ListedAt = is.ReadAt
			}
			if v.relist {
				is.ListedAt = nil
			}
			if v.head != "" {
				is.Head = &v.head
			}
			if v.pullsUntil != 0 {
				is.PullsUntil = &v.pullsUntil
			}
			next := nextRound(nil, 0, now)
			if v.unsettled {
				next = now.Add(gitSettles)
			}
			if is.AskedAt != nil && *is.AskedAt > v.start.Add(-gitLag).UnixMilli() {
				// It may be about something that was read already, or that the lists did not
				// have yet.
				next = now.Add(gitPause)
			}
			if v.againAt > 0 && v.againAt < next.UnixMilli() {
				next = time.UnixMilli(max(v.againAt, now.UnixMilli()))
			}
			if v.again {
				next = now
			}
			is.NextReadAt = next.UnixMilli()
		}
		if err := q.Exec(ctx, `UPDATE git_repos SET state = ?, etags = ?, head = ?, pulls_until = ?, read_at = ?, listed_at = ?, next_read_at = ?, locked_until = NULL,
			failures = ?, failing_since = ?, last_error = ? WHERE id = ?`, is.State, is.EtagsRaw, is.Head, is.PullsUntil, is.ReadAt, is.ListedAt, is.NextReadAt,
			is.Failures, is.FailingSince, is.LastError, is.ID); err != nil {
			return err
		}
		return s.announceRound(ctx, q, v)
	})
}

// announceRound has open browsers load the projects again in which something changed.
func (s *Service) announceRound(ctx context.Context, q *store.Q, v *gitVisit) error {
	for _, p := range v.projects {
		if !v.touched[p.ProjectID] {
			continue
		}
		delete(v.touched, p.ProjectID)
		if err := s.announce(ctx, q, systemActor, projectEvent(Project{ID: p.ProjectID, WorkspaceID: v.repo.WorkspaceID}, "repository.read")); err != nil {
			return err
		}
	}
	return nil
}

// gitFailure is what people are told about a failed round.
func gitFailure(err error) string {
	switch {
	case github.KindOf(err) != 0:
		return err.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "Reading took too long. It goes on in the next round"
	}
	return "Kura could not save what it read"
}
