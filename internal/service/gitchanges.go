package service

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/leak"
	"github.com/emresimseeek/kura/internal/store"
)

// Pull requests, commits, what of them is in which release, and build results. This
// file reads and stores them. What they do to issues is in gitcode.go.

const (
	// pastCode is for how many releases from before the connection the code is read.
	// Older ones have the comparison at GitHub.
	pastCode = 20
	// firstPulls is how far back a first round looks for changed pull requests. All
	// open ones are read anyway, so this only has to cover clocks that differ.
	firstPulls = 24 * time.Hour
	// Builds are asked for again in every round, because nothing else tells that one
	// has ended, but only for what is still of interest.
	buildTime     = 3 * 24 * time.Hour
	buildReleases = 20
	buildPulls    = 200
)

// readChanges is the part of a round that is about pull requests, the branch and
// build results. It runs after readReleases, whose tags divide the commits.
//
// The issues are moved before the releases are listed, so that those which a merge
// finished are in the release that has the merge. That is the same whether the two are
// seen one by one or together.
func (s *Service) readChanges(ctx context.Context, v *gitVisit) (err error) {
	if v.addresses, err = openAddresses(ctx, s.DB.Q(), v.repo, "i.project_id", v.projectIDs()); err != nil {
		return err
	}
	if err := s.readPulls(ctx, v); err != nil {
		return err
	}
	if err := s.refreshBlockedJobsForVisit(ctx, v); err != nil {
		return err
	}
	if err := s.moveIssues(ctx, v); err != nil {
		return err
	}
	for _, pr := range v.following() {
		if err := s.listReleases(ctx, v, pr); err != nil {
			return err
		}
	}
	if err := s.readBranch(ctx, v); err != nil {
		return err
	}
	if err := s.findAddresses(ctx, v); err != nil {
		return err
	}
	if err := s.refreshBlockedJobsForVisit(ctx, v); err != nil {
		return err
	}
	if err := s.moveIssues(ctx, v); err != nil {
		return err
	}
	if err := s.changeCode(ctx, v, func(q *store.Q) error { return syncURLs(ctx, q, "repo_id = ?", v.repo.ID) }); err != nil {
		return err
	}
	if err := s.readBuilds(ctx, v); err != nil {
		return err
	}
	if err := s.readPullPaths(ctx, v); err != nil {
		return err
	}
	if err := s.handleAgentPullTransitions(ctx, v); err != nil {
		return err
	}
	if err := s.cancelQueuedJobsForMergedPulls(ctx, v); err != nil {
		return err
	}
	if err := s.notifyDeferredUnpushedAfterMerge(ctx, v.repo.ID, "", ""); err != nil {
		s.Log.Warn("failed to notify deferred unpushed commits after merge", "repo", v.repo.Name, "err", err)
	}
	if err := s.handleStackTransitions(ctx, v); err != nil {
		return err
	}
	if err := s.deleteEndedBranches(ctx, v); err != nil {
		return err
	}
	if err := s.checkAgentPulls(ctx, v); err != nil {
		return err
	}
	return s.checkDefaultBranchCI(ctx, v)
}

// changeCode runs fn in a transaction that writes what was read. It has the workspace
// first, like every change inside of one, so that whoever deletes that waits for it.
func (s *Service) changeCode(ctx context.Context, v *gitVisit, fn func(q *store.Q) error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", v.repo.WorkspaceID); err != nil {
			return err
		}
		return fn(q)
	})
}

// Pull requests

func (s *Service) readPulls(ctx context.Context, v *gitVisit) error {
	since := v.start.Add(-firstPulls)
	if v.repo.PullsUntil != nil {
		since = time.UnixMilli(*v.repo.PullsUntil)
	}
	list, etag, _, err := v.client.ChangedPulls(ctx, v.repo.Name, since, v.etags.Pulls)
	if github.KindOf(err) == github.NotChanged {
		return nil
	}
	if err != nil {
		return err
	}
	until := since
	for _, p := range list {
		if p.UpdatedAt.After(until) {
			until = p.UpdatedAt
		}
	}
	// In the order in which they changed.
	slices.Reverse(list)
	if v.renewed || v.repo.PullsUntil == nil {
		open, _, err := v.client.OpenPulls(ctx, v.repo.Name)
		if err != nil {
			return err
		}
		list = append(open, list...)
	}
	for _, p := range list {
		id, err := s.storePull(ctx, v, p)
		if err != nil {
			return err
		}
		if id != "" && !p.Fork && !p.Outside() && (p.State == github.Open || p.State == github.Draft) {
			v.pullText[p.Number] = cutRunes(leak.Scrub(p.Text), maxPullRuleText)
		}
	}
	v.etags.Pulls, v.pullsUntil = etag, until.UnixMilli()
	return nil
}

var errRelock = errors.New("code change or its links changed while locking issues")

const maxRelockAttempts = 8

func applyPullBuild(c *Change, p github.Pull, known Change) {
	switch {
	case p.Build.State != "":
		c.BuildState, c.BuildURL = &p.Build.State, optional(p.Build.URL)
	case deref(known.Head) == p.Head:
		c.BuildState, c.BuildURL = known.BuildState, known.BuildURL
	}
}

func samePullChange(known, now Change, head string) bool {
	return toJSON(known) == toJSON(now) && known.ChangedAt == now.ChangedAt && known.Branch == now.Branch && known.Base == now.Base &&
		known.Outside == now.Outside && known.Fork == now.Fork && deref(known.Head) == head
}

// storePull saves a pull request and returns its ID, or nothing when it is not shown.
func (s *Service) storePull(ctx context.Context, v *gitVisit, p github.Pull) (id string, err error) {
	base := seenChange{Text: p.Text, Change: Change{RepoID: v.repo.ID, Number: &p.Number, Title: gitLine(p.Title, 500), URL: p.URL, Author: gitLine(p.Author, 100), Bot: p.Bot,
		Outside: p.Outside(), Fork: p.Fork, Branch: p.Branch, Base: p.Base, Head: optional(p.Head), State: p.State, ChangedAt: unixMilli(p.UpdatedAt), CreatedAt: unixMilli(p.CreatedAt)}}
	if p.State == github.Merged {
		base.MergedAt = new(unixMilli(p.MergedAt))
	}
	var changedPRs []blockerPRChange
	var clearHead bool
	for attempt := range maxRelockAttempts {
		now := base
		var localID string
		var localChanged []blockerPRChange
		var localClearHead bool
		err = s.changeCode(ctx, v, func(q *store.Q) error {
			var known Change
			knownErr := q.Get(ctx, &known, `SELECT * FROM git_changes WHERE repo_id = ? AND number = ?`, v.repo.ID, p.Number)
			switch {
			case store.NotFound(knownErr):
				if !isShown(p) {
					return nil
				}
				if p.Build.State != "" {
					now.BuildState, now.BuildURL = &p.Build.State, optional(p.Build.URL)
				}
			case knownErr != nil:
				return knownErr
			default:
				localID, now.ID, now.Was = known.ID, known.ID, known.State
				if known.ChangedAt > now.ChangedAt {
					// The other list was read a moment later.
					return nil
				}
				applyPullBuild(&now.Change, p, known)
				if samePullChange(known, now.Change, p.Head) && !v.renewed {
					return nil
				}
			}
			prevID, prevState := now.ID, now.Was
			// Lock the projects and issues of the change before writing git_changes.
			plan, err := s.planChangeLinks(ctx, q, v, now)
			if err != nil {
				return err
			}
			if len(plan.project) > 0 {
				plan.requested = plan.project
				if plan.locked, err = lockNamed(ctx, q, v.repo.WorkspaceID, plan.project); err != nil {
					return err
				}
				// Read the known row again after the locks, so that a newer state is not overwritten.
				var fresh Change
				freshErr := q.Get(ctx, &fresh, `SELECT * FROM git_changes WHERE repo_id = ? AND number = ?`, v.repo.ID, p.Number)
				switch {
				case prevID == "" && freshErr == nil:
					return errRelock
				case prevID == "" && !store.NotFound(freshErr):
					return freshErr
				case prevID != "" && store.NotFound(freshErr):
					return errRelock
				case prevID != "" && freshErr != nil:
					return freshErr
				case prevID != "":
					if fresh.ID != prevID || fresh.State != prevState {
						return errRelock
					}
					known = fresh
					if known.ChangedAt > now.ChangedAt {
						return nil
					}
					now.BuildState, now.BuildURL = nil, nil
					applyPullBuild(&now.Change, p, known)
					if samePullChange(known, now.Change, p.Head) && !v.renewed {
						return nil
					}
				}
			}
			if prevID == "" {
				now.ID = store.NewID()
				if err := insertChange(ctx, q, now.Change); err != nil {
					return err
				}
				localChanged = append(localChanged, blockerPRChange{changeID: now.ID, number: p.Number, branch: p.Branch})
			} else {
				n, err := q.ExecN(ctx, `UPDATE git_changes SET title = ?, url = ?, author = ?, bot = ?, outside = ?, fork = ?, branch = ?, base = ?, head = ?, state = ?, build_state = ?, build_url = ?, merged_at = ?, changed_at = ? WHERE id = ? AND changed_at <= ?`,
					now.Title, now.URL, now.Author, now.Bot, now.Outside, now.Fork, now.Branch, now.Base, now.Head, now.State, now.BuildState, now.BuildURL, now.MergedAt, now.ChangedAt, now.ID, now.ChangedAt)
				if err != nil {
					return err
				}
				if n == 0 {
					// A newer row committed while waiting on git_changes.
					return nil
				}
				if known.State != now.State || known.Base != now.Base || known.Branch != now.Branch {
					localChanged = append(localChanged, blockerPRChange{changeID: now.ID, number: p.Number, branch: p.Branch})
					if known.Branch != "" && known.Branch != p.Branch {
						localChanged = append(localChanged, blockerPRChange{changeID: now.ID, number: p.Number, branch: known.Branch})
					}
				}
			}
			// If another writer linked a new issue before we locked git_changes, roll back
			// and lock all of its issues before writing again.
			unplanned, err := plan.hasUnplannedLink(ctx, q, v, now.ID, &p.Number)
			if err != nil {
				return err
			}
			if unplanned {
				return errRelock
			}
			localID = now.ID
			if p.State == github.Closed || p.State == github.Merged {
				if err := clearPullWorkPaths(ctx, q, v.repo.ID, now.ID, &p.Number); err != nil {
					return err
				}
			}
			if err := s.applyChangeLinks(ctx, q, v, now, plan); err != nil {
				return err
			}
			if prevID != "" {
				if err := s.signalPull(ctx, q, known, now.Change); err != nil {
					return err
				}
			}
			if p.State == github.Merged && now.Was != github.Merged {
				// What is on the branch is counted anew, whatever GitHub says about its commit, and
				// also when this round breaks off. This comes last, because those who have a project
				// or an issue ask for a look.
				localClearHead = true
				if err := forgetHead(ctx, q, v.repo.ID); err != nil {
					return err
				}
			}
			v.touchAll()
			return nil
		})
		if errors.Is(err, errRelock) && attempt < maxRelockAttempts-1 {
			continue
		}
		if err == nil {
			id, changedPRs, clearHead = localID, localChanged, localClearHead
		}
		break
	}
	if err == nil {
		if clearHead {
			v.etags.Head = ""
		}
		v.linked[p.Number] = true
		for _, ch := range changedPRs {
			v.touchBlockerPR(ch.changeID, ch.number, ch.branch)
		}
	}
	return id, err
}

// forgetHead has the next round count anew what is on the branch.
func forgetHead(ctx context.Context, q *store.Q, repoID string) error {
	if err := q.Lock(ctx, "git_repos", repoID); err != nil {
		return err
	}
	var repo gitRepo
	if err := q.Get(ctx, &repo, `SELECT * FROM git_repos WHERE id = ?`, repoID); err != nil {
		return err
	}
	etags := repo.etags()
	if etags.Head == "" {
		return nil
	}
	etags.Head = ""
	return q.Exec(ctx, `UPDATE git_repos SET etags = ? WHERE id = ?`, toJSON(etags), repoID)
}

func insertChange(ctx context.Context, q *store.Q, c Change) error {
	return q.Insert(ctx, "git_changes", "id, repo_id, number, sha, title, url, author, bot, outside, fork, branch, base, head, state, build_state, build_url, merged_at, changed_at, created_at",
		c.ID, c.RepoID, c.Number, c.SHA, c.Title, c.URL, c.Author, c.Bot, c.Outside, c.Fork, c.Branch, c.Base, c.Head, c.State, c.BuildState, c.BuildURL, c.MergedAt, c.ChangedAt, c.CreatedAt)
}

// Commits

// pullOf is the merged pull request that brought a commit to a branch, or 0. One into
// that branch goes before one that was merged into another one first.
func pullOf(c github.Commit, branch string) int64 {
	var number int64
	for _, p := range c.Pulls {
		if p.Merged && (number == 0 || p.Base == branch) {
			number = p.Number
			if p.Base == branch {
				break
			}
		}
	}
	return number
}

// storeRange saves what a range of commits is made of, which is the merged pull
// requests and the commits that came without one, and returns the IDs. Commits that
// only join branches are nothing of their own.
//
// settled is false when some of the commits can still turn out to be part of a pull
// request. Those that are new then stay out, because a wrong one would keep its issues,
// and the next round comes soon.
func (s *Service) storeRange(ctx context.Context, v *gitVisit, commits []github.Commit) (ids []string, settled bool, err error) {
	if settled = isSettled(commits, v.repo.branch(), v.start); !settled {
		v.unsettled = true
	}
	numbers, seen := []int64{}, map[int64]bool{}
	var alone []github.Commit
	for _, c := range commits {
		switch n := pullOf(c, v.repo.branch()); {
		case n != 0 && !seen[n]:
			seen[n] = true
			numbers = append(numbers, n)
		case n == 0 && !c.Merge:
			alone = append(alone, c)
		}
	}
	var known []Change
	if err := s.DB.Q().Select(ctx, &known, `SELECT * FROM git_changes WHERE repo_id = ? AND state = 'merged'`, v.repo.ID); err != nil {
		return nil, false, err
	}
	byNumber, bySHA := map[int64]string{}, map[string]string{}
	for _, c := range known {
		if c.Number != nil {
			byNumber[*c.Number] = c.ID
		} else {
			bySHA[*c.SHA] = c.ID
		}
	}
	// With another connection the texts are searched again, and they are not stored.
	missing := slices.DeleteFunc(slices.Clone(numbers), func(n int64) bool { return byNumber[n] != "" && (!v.renewed || v.linked[n]) })
	pulls, err := v.client.Pulls(ctx, v.repo.Name, missing)
	if err != nil {
		return nil, false, err
	}
	for _, p := range pulls {
		id, err := s.storePull(ctx, v, p)
		if err != nil {
			return nil, false, err
		}
		byNumber[p.Number] = id
	}
	for _, n := range numbers {
		if id := byNumber[n]; id != "" {
			ids = append(ids, id)
		}
	}
	for _, c := range alone {
		id := bySHA[c.SHA]
		if id == "" && !settled {
			continue
		}
		if id == "" || v.renewed {
			if id, err = s.storeCommit(ctx, v, c); err != nil {
				return nil, false, err
			}
		}
		ids = append(ids, id)
	}
	return ids, settled, nil
}

func (s *Service) storeCommit(ctx context.Context, v *gitVisit, c github.Commit) (id string, err error) {
	at := unixMilli(c.At)
	base := seenChange{Text: c.Text, Change: Change{RepoID: v.repo.ID, SHA: &c.SHA, Title: gitLine(c.Title, 500), URL: c.URL, Author: gitLine(c.Author, 100), Bot: c.Bot,
		State: github.Merged, MergedAt: &at, ChangedAt: at, CreatedAt: at}}
	for attempt := range maxRelockAttempts {
		now := base
		var localID string
		err = s.changeCode(ctx, v, func(q *store.Q) error {
			var known Change
			knownErr := q.Get(ctx, &known, `SELECT * FROM git_changes WHERE repo_id = ? AND sha = ?`, v.repo.ID, c.SHA)
			if knownErr == nil {
				// A commit never changes.
				now.Change, now.Was = known, known.State
			} else if !store.NotFound(knownErr) {
				return knownErr
			}
			prevID := now.ID
			plan, err := s.planChangeLinks(ctx, q, v, now)
			if err != nil {
				return err
			}
			if len(plan.project) > 0 {
				plan.requested = plan.project
				if plan.locked, err = lockNamed(ctx, q, v.repo.WorkspaceID, plan.project); err != nil {
					return err
				}
				var fresh Change
				freshErr := q.Get(ctx, &fresh, `SELECT * FROM git_changes WHERE repo_id = ? AND sha = ?`, v.repo.ID, c.SHA)
				switch {
				case prevID == "" && freshErr == nil:
					return errRelock
				case prevID == "" && !store.NotFound(freshErr):
					return freshErr
				case prevID != "" && store.NotFound(freshErr):
					return errRelock
				case prevID != "" && freshErr != nil:
					return freshErr
				case prevID != "" && fresh.ID != prevID:
					return errRelock
				}
			}
			if prevID == "" {
				now.ID = store.NewID()
				if err := insertChange(ctx, q, now.Change); err != nil {
					return err
				}
			}
			unplanned, err := plan.hasUnplannedLink(ctx, q, v, now.ID, nil)
			if err != nil {
				return err
			}
			if unplanned {
				return errRelock
			}
			localID = now.ID
			return s.applyChangeLinks(ctx, q, v, now, plan)
		})
		if errors.Is(err, errRelock) && attempt < maxRelockAttempts-1 {
			continue
		}
		if err == nil {
			id = localID
		}
		break
	}
	return id, err
}

// Releases

// shippedRows are the versions that a release or the branch can be counted from. One
// that is gone still counts while its tag is there.
func shippedRows(rows []gitRelease, wanted func(g gitRelease) bool) (out []shipped) {
	for _, g := range rows {
		if !g.Draft && g.PublishedAt != nil && g.SHA != nil && wanted(g) {
			out = append(out, shipped{g.Tag, *g.PublishedAt, g.Prerelease})
		}
	}
	return out
}

// sinceTag is what the code of a release is counted from. What came out later does not
// count, so that the answer is the same for a server that saw them one by one and for
// one that was off meanwhile. Releases from before the connection are always seen
// together.
func sinceTag(g gitRelease, rows []gitRelease, connected int64) string {
	mine := shipped{g.Tag, *g.PublishedAt, g.Prerelease}
	return before(mine, shippedRows(rows, func(o gitRelease) bool {
		return *o.PublishedAt <= mine.At || *o.PublishedAt < connected && mine.At < connected
	}))
}

// listReleases writes down what is in each release that came out and was not listed
// yet. The oldest comes first, so that an issue with code in several of them joins the
// one that brought it out, as it does when each is seen by itself.
func (s *Service) listReleases(ctx context.Context, v *gitVisit, pr ProjectRepo) error {
	all, err := s.gitReleases(ctx, pr.ID)
	if err != nil {
		return err
	}
	rows := slices.DeleteFunc(slices.Clone(all), func(g gitRelease) bool { return !g.out() || g.SHA == nil })
	slices.SortStableFunc(rows, func(a, b gitRelease) int { return cmp.Compare(a.at(), b.at()) })
	past := 0
	for _, g := range rows {
		if g.at() < pr.EnabledAt {
			past++
		}
	}
	for i, g := range rows {
		if g.Code != "waiting" {
			continue
		}
		quiet := i < past
		since := sinceTag(g, all, pr.EnabledAt)
		if g.ReleaseID == nil || i < past-pastCode {
			if err := s.saveList(ctx, v, pr, g, since, "none", nil, quiet); err != nil {
				return err
			}
			continue
		}
		found, err := s.readRange(ctx, v, since, g.Tag, "refs/tags/"+g.Tag)
		if err != nil {
			return err
		}
		code := "listed"
		switch {
		case found.Unrelated:
			code = "unrelated"
		case found.More:
			code = "cut"
		}
		ids, settled, err := s.storeRange(ctx, v, found.Commits)
		if err != nil {
			return err
		}
		if !settled {
			// What is written down now stays. The later ones wait too, because of the order.
			return nil
		}
		if err := s.moveIssues(ctx, v); err != nil {
			return err
		}
		if err := s.saveList(ctx, v, pr, g, since, code, ids, quiet); err != nil {
			return err
		}
	}
	return nil
}

// readRange reads the commits after a tag, or all of them when there is none before.
// head is a branch or tag, and revision its whole name.
func (s *Service) readRange(ctx context.Context, v *gitVisit, since, head, revision string) (github.Range, error) {
	if since == "" {
		return v.client.History(ctx, v.repo.Name, revision, github.MaxChanges)
	}
	return v.client.Compare(ctx, v.repo.Name, since, head, github.MaxChanges)
}

func (s *Service) saveList(ctx context.Context, v *gitVisit, pr ProjectRepo, g gitRelease, since, code string, ids []string, quiet bool) error {
	return s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		// The release can have been deleted here or changed there meanwhile. Then the
		// next round lists it.
		n, err := q.ExecN(ctx, `UPDATE git_releases SET since_tag = ?, code = ? WHERE id = ? AND code = 'waiting' AND sha = ? AND COALESCE(release_id, '') = ?`,
			optional(since), code, g.ID, *g.SHA, deref(g.ReleaseID))
		if err != nil || n == 0 || g.ReleaseID == nil {
			return nil, true, err
		}
		if err := q.Exec(ctx, `DELETE FROM release_changes WHERE release_id = ?`, *g.ReleaseID); err != nil {
			return nil, true, err
		}
		for _, id := range ids {
			if err := q.Insert(ctx, "release_changes", "release_id, change_id", *g.ReleaseID, id); err != nil {
				return nil, true, err
			}
		}
		v.touch(p.ID)
		g.SinceTag, g.Code = optional(since), code
		return nil, true, s.codeListed(ctx, q, p, g, quiet)
	})
}

// The branch

// readBranch finds what is on the branch and in no final release yet. That is counted
// anew when the branch moved, also backwards, and when another release came out.
func (s *Service) readBranch(ctx context.Context, v *gitVisit) error {
	following, etag := v.following(), v.etags.Head
	last, from := make([]string, len(following)), make([]string, len(following))
	for i, pr := range following {
		rows, err := s.gitReleases(ctx, pr.ID)
		if err != nil {
			return err
		}
		if last[i] = lastFinal(shippedRows(rows, func(gitRelease) bool { return true })); last[i] != "" {
			at := slices.IndexFunc(rows, func(g gitRelease) bool { return g.Tag == last[i] && g.SHA != nil && !g.Draft })
			from[i] = last[i] + "@" + *rows[at].SHA
		}
		if have := v.etags.Since[pr.ID]; have.Code == "" || have.From != from[i] {
			etag = ""
		}
	}
	sha, etag, err := v.client.Head(ctx, v.repo.Name, v.repo.branch(), etag)
	switch kind := github.KindOf(err); {
	case kind == github.NotChanged:
		return nil
	case kind == github.Gone:
		// The releases go on without it, so this is no reason to fail.
		v.remark, v.etags.Head = "GitHub does not show the branch "+v.repo.branch(), ""
		return nil
	case err != nil:
		return err
	}
	v.head, v.etags.Since = sha, map[string]sinceRelease{}
	type list struct {
		ids  []string
		code string
	}
	// Most projects of a repository count from the same tag.
	lists := map[string]list{}
	for i, pr := range following {
		l, ok := lists[last[i]]
		if !ok {
			found, err := s.readRange(ctx, v, last[i], v.repo.branch(), "refs/heads/"+v.repo.branch())
			if err != nil {
				return err
			}
			if found.Head != "" && found.Head != sha {
				// It moved in between. The next round looks again.
				v.head, etag = found.Head, ""
			}
			var settled bool
			if l.ids, settled, err = s.storeRange(ctx, v, found.Commits); err != nil {
				return err
			}
			if !settled {
				etag = ""
			}
			switch l.code = "listed"; {
			case found.Unrelated:
				l.code = "unrelated"
			case found.More:
				l.code = "cut"
			}
			lists[last[i]] = l
		}
		if err := s.saveUnreleased(ctx, v, pr, l.ids, sinceRelease{from[i], l.code}); err != nil {
			return err
		}
	}
	v.etags.Head = etag
	return nil
}

func (s *Service) saveUnreleased(ctx context.Context, v *gitVisit, pr ProjectRepo, ids []string, since sinceRelease) error {
	return s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		var before []string
		if err := q.Select(ctx, &before, `SELECT change_id FROM unreleased_changes WHERE project_repo_id = ?`, pr.ID); err != nil {
			return nil, true, err
		}
		had, has := map[string]bool{}, map[string]bool{}
		for _, id := range before {
			had[id] = true
		}
		for _, id := range ids {
			has[id] = true
			if had[id] {
				continue
			}
			had[id] = true
			v.touch(p.ID)
			if err := q.Insert(ctx, "unreleased_changes", "project_repo_id, change_id", pr.ID, id); err != nil {
				return nil, true, err
			}
		}
		for part := range slices.Chunk(slices.DeleteFunc(before, func(id string) bool { return has[id] }), 500) {
			v.touch(p.ID)
			var f filter
			f.add("project_repo_id = ?", pr.ID)
			f.in("change_id", part)
			if err := q.Exec(ctx, `DELETE FROM unreleased_changes WHERE `+f.String(), f.args...); err != nil {
				return nil, true, err
			}
		}
		// Without this the next round counts it again.
		v.etags.Since[pr.ID] = since
		return nil, true, nil
	})
}

// Builds

// forgetBuilds is for a repository that a token reads now and an app read before. Nobody
// will ever hear how those ended that were running.
func (s *Service) forgetBuilds(ctx context.Context, repoID string) error {
	for _, where := range []string{
		`git_repos SET build_state = NULL, build_url = NULL WHERE id = ?`,
		`git_changes SET build_state = NULL, build_url = NULL WHERE repo_id = ?`,
		`git_releases SET build_state = NULL, build_url = NULL WHERE project_repo_id IN (SELECT id FROM project_repos WHERE repo_id = ?)`,
	} {
		if err := s.DB.Q().Exec(ctx, `UPDATE `+where+` AND build_state = 'running'`, repoID); err != nil {
			return err
		}
	}
	return nil
}

// readBuilds asks for the results of the branch, of open pull requests and of the last
// releases. Nothing tells when a build ends, so it asks in every round. That is one
// call for every 50 of them.
func (s *Service) readBuilds(ctx context.Context, v *gitVisit) error {
	if !v.client.HasBuilds() {
		return s.forgetBuilds(ctx, v.repo.ID)
	}
	type target struct {
		table, id, revision string
		state, url          *string
	}
	var targets []target
	head := firstNonEmpty(v.head, deref(v.repo.Head))
	if head != "" {
		targets = append(targets, target{"git_repos", v.repo.ID, head, v.repo.BuildState, v.repo.BuildURL})
	}
	var pulls []Change
	if err := s.DB.Q().Select(ctx, &pulls, `SELECT * FROM git_changes WHERE repo_id = ? AND head IS NOT NULL AND (state IN ('open', 'draft') OR build_state = 'running')
		ORDER BY changed_at DESC, id LIMIT ?`, v.repo.ID, buildPulls); err != nil {
		return err
	}
	for _, c := range pulls {
		targets = append(targets, target{"git_changes", c.ID, *c.Head, c.BuildState, c.BuildURL})
	}
	recent := v.start.Add(-buildTime).UnixMilli()
	for _, pr := range v.following() {
		var rows []gitRelease
		if err := s.DB.Q().Select(ctx, &rows, `SELECT * FROM git_releases WHERE project_repo_id = ? AND release_id IS NOT NULL AND gone_at IS NULL AND NOT draft AND sha IS NOT NULL
			ORDER BY published_at DESC, id LIMIT ?`, pr.ID, buildReleases); err != nil {
			return err
		}
		for _, g := range rows {
			if deref(g.BuildState) == "running" || g.BuildState == nil && g.CreatedAt >= recent || g.at() >= recent {
				targets = append(targets, target{"git_releases", g.ID, *g.SHA, g.BuildState, g.BuildURL})
			}
		}
	}
	var revisions []string
	for _, t := range targets {
		if !slices.Contains(revisions, t.revision) {
			revisions = append(revisions, t.revision)
		}
	}
	builds, err := v.client.Builds(ctx, v.repo.Name, revisions)
	if err != nil {
		return err
	}
	tableOrder := func(table string) int {
		switch table {
		case "git_changes":
			return 0
		case "git_releases":
			return 1
		default:
			return 2
		}
	}
	slices.SortFunc(targets, func(a, b target) int {
		if c := cmp.Compare(tableOrder(a.table), tableOrder(b.table)); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	return s.changeCode(ctx, v, func(q *store.Q) error {
		for _, t := range targets {
			now := builds[t.revision]
			if now.State == deref(t.state) && (now.URL == deref(t.url) || now.State == "") {
				continue
			}
			v.touchAll()
			if err := q.Exec(ctx, `UPDATE `+t.table+` SET build_state = ?, build_url = ? WHERE id = ?`, optional(now.State), optional(now.URL), t.id); err != nil {
				return err
			}
			if t.table == "git_changes" && now.State == "failed" {
				i := slices.IndexFunc(pulls, func(c Change) bool { return c.ID == t.id })
				red := pulls[i]
				red.BuildState = &now.State
				if err := s.signalPull(ctx, q, pulls[i], red); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
