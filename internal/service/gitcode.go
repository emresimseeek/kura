package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// Which issues pull requests and commits belong to. gitchanges.go reads and stores
// them, and calls planChangeLinks before writing git_changes and applyChangeLinks
// afterwards in the same transaction, so nothing gets lost between the two and lock order
// is kept. codeKeys finds the keys, gitmoves.go moves the issues, and gitview.go has the
// answers.

// seenChange is a pull request or commit as it was just read, with what is not stored.
type seenChange struct {
	Change
	// Was is the state when it was read last, or empty when it is new here.
	Was string
	// Text is searched for keys of issues and then dropped.
	Text string
}

// codeLink is a row of git_change_issues.
type codeLink struct {
	ChangeID  string  `db:"change_id"`
	IssueID   string  `db:"issue_id"`
	FoundIn   string  `db:"found_in"`
	Moves     bool    `db:"moves"`
	Moved     *string `db:"moved"`
	Due       *string `db:"due"`
	Refused   *string `db:"refused"`
	Removed   bool    `db:"removed"`
	CreatedBy *string `db:"created_by"`
	CreatedAt int64   `db:"created_at"`
	// ByKey says that only an API key brought the two together.
	ByKey bool `db:"by_key"`
}

func (l codeLink) save(ctx context.Context, q *store.Q) error {
	return q.Exec(ctx, `INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, moved, due, refused, removed, created_by, created_at, by_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (change_id, issue_id) DO UPDATE SET found_in = excluded.found_in, moves = excluded.moves, moved = excluded.moved, due = excluded.due,
			refused = excluded.refused, removed = excluded.removed, created_by = excluded.created_by, by_key = excluded.by_key`,
		l.ChangeID, l.IssueID, l.FoundIn, l.Moves, l.Moved, l.Due, l.Refused, l.Removed, l.CreatedBy, l.CreatedAt, l.ByKey)
}

// vouch makes a link that came from an API key one that a person made by hand.
func (l codeLink) vouch(ctx context.Context, q *store.Q, a Actor) error {
	if !l.ByKey || a.KeyID != "" {
		return nil
	}
	l.FoundIn, l.ByKey, l.CreatedBy = "hand", false, &a.UserID
	return l.save(ctx, q)
}

// vouches reports whether the link records a non-key address or hand link, so
// a NULL created_by on its issue_urls row means a deleted person rather than a
// row Kura created because the change named the issue.
func (l codeLink) vouches() bool {
	return !l.Removed && !l.ByKey && (l.FoundIn == "address" || l.FoundIn == "hand")
}

// persistVouchedLink keeps a deleted person's or imported row's vouch on the
// git_change_issues link when collapsing duplicate URLs leaves created_by NULL.
func persistVouchedLink(ctx context.Context, q *store.Q, l *codeLink, winner IssueURL, winnerVouched bool) error {
	if !winnerVouched || l == nil || l.Removed {
		return nil
	}
	if !l.ByKey && (winner.CreatedBy != nil || l.vouches()) {
		return nil
	}
	if l.ByKey {
		l.ByKey, l.CreatedBy = false, winner.CreatedBy
	} else {
		l.FoundIn, l.ByKey, l.CreatedBy = "hand", false, nil
	}
	return l.save(ctx, q)
}

// loadLink returns the link of a change to an issue, or nil. It can be a removed one.
func loadLink(ctx context.Context, q *store.Q, changeID, issueID string) (*codeLink, error) {
	var l codeLink
	err := q.Get(ctx, &l, `SELECT * FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, changeID, issueID)
	if store.NotFound(err) {
		return nil, nil
	}
	return &l, err
}

// reached is the movement that c would have caused by now.
func (c Change) reached() *string {
	switch c.State {
	case github.Merged:
		return new(moveMerged)
	case github.Open:
		return new(moveOpened)
	}
	return nil
}

// linkOf is what a link is after the change was read. old is the one that there was, or
// nil. was is the state of the change when it was read last; for a link that is new it
// does not matter, so that it makes no difference when the issue was named. branch is
// the one that is read, and since when pull requests move the issues.
func linkOf(old *codeLink, issueID string, c Change, foundIn string, moves bool, was, branch string, since int64) codeLink {
	l := codeLink{ChangeID: c.ID, IssueID: issueID, FoundIn: foundIn, Moves: moves, CreatedAt: store.Now()}
	if old != nil {
		l = *old
		l.Moves = moves
		if old.FoundIn == "hand" {
			// Somebody said so, whatever the code names.
			l.Moves = true
		} else {
			l.FoundIn = foundIn
		}
	}
	if old == nil || !old.Moves {
		was = ""
	}
	if !l.Moves {
		l.Due = nil
	} else if c.Number != nil {
		if m := movementOf(was, c.pull(), branch, since); m != "" && deref(l.Moved) != m && deref(l.Moved) != moveMerged {
			l.Due = &m
		}
	}
	return l
}

// pull is what movementOf needs of a stored pull request. One from outside is only
// stored once it is merged.
func (c Change) pull() github.Pull {
	var at int64
	if c.MergedAt != nil {
		at = *c.MergedAt
	}
	return github.Pull{State: c.State, Base: c.Base, CreatedAt: time.UnixMilli(c.CreatedAt), MergedAt: time.UnixMilli(at)}
}

func sameLink(a *codeLink, b codeLink) bool { return a != nil && toJSON(*a) == toJSON(b) }

// Reading

// namedIssue is an issue with the project that it is in.
type namedIssue struct {
	ID        string `db:"id"`
	ProjectID string `db:"project_id"`
}

// issuesOfKeys finds the issues that keys name in these projects, by key. Former keys of
// projects and of issues count too.
func issuesOfKeys(ctx context.Context, q *store.Q, projects []string, keys []foundKey) (map[string]namedIssue, error) {
	out := map[string]namedIssue{}
	if len(keys) == 0 || len(projects) == 0 {
		return out, nil
	}
	var names []struct {
		ProjectID string `db:"project_id"`
		Key       string `db:"key"`
	}
	var own, former filter
	own.in("id", projects)
	former.in("project_id", projects)
	if err := q.Select(ctx, &names, `SELECT id AS project_id, key FROM projects WHERE `+own.String()+` UNION ALL SELECT project_id, key FROM project_keys WHERE `+former.String(),
		append(own.args, former.args...)...); err != nil {
		return nil, err
	}
	for _, k := range keys {
		project, number, ok := splitKey(k.Key)
		if !ok {
			continue
		}
		for _, n := range names {
			if n.Key != project {
				continue
			}
			var found []namedIssue
			if err := q.Select(ctx, &found, `SELECT id, project_id FROM issues WHERE project_id = ? AND number = ?
				UNION SELECT i.id, i.project_id FROM issue_keys k JOIN issues i ON i.id = k.issue_id WHERE k.project_id = ? AND k.number = ?`,
				n.ProjectID, number, n.ProjectID, number); err != nil {
				return nil, err
			}
			if len(found) > 0 {
				out[k.Key] = found[0]
			}
		}
	}
	return out, nil
}

// codeAddress is an address on an issue that somebody added, and that no change is
// behind yet.
type codeAddress struct {
	ID        string `db:"id"`
	IssueID   string `db:"issue_id"`
	ProjectID string `db:"project_id"`
	URL       string `db:"url"`
	CreatedAt int64  `db:"created_at"`
	at        github.Address
}

// is tells whether an address leads to a change of this repository.
func (r gitRepo) is(at github.Address, c Change) bool {
	return r.named(at.Repo) &&
		(c.Number != nil && at.Pull == *c.Number || c.SHA != nil && at.SHA != "" && strings.HasPrefix(*c.SHA, at.SHA))
}

// openAddresses lists the addresses of a repository that nothing was found for yet.
func openAddresses(ctx context.Context, q *store.Q, repo gitRepo, where string, ids []string) ([]codeAddress, error) {
	var rows []codeAddress
	var f filter
	f.in(where, ids)
	err := q.Select(ctx, &rows, `SELECT u.id, u.issue_id, i.project_id, u.url, u.created_at FROM issue_urls u JOIN issues i ON i.id = u.issue_id
		WHERE u.change_id IS NULL AND lower(u.url) LIKE '%github.com%' AND `+f.String()+` ORDER BY u.id`, f.args...)
	out := rows[:0]
	for _, u := range rows {
		if at, ok := github.ParseAddress(u.URL); ok && repo.named(at.Repo) {
			u.at = at
			out = append(out, u)
		}
	}
	return out, err
}

func (v *gitVisit) projectIDs() []string {
	out := make([]string, len(v.projects))
	for i, p := range v.projects {
		out[i] = p.ProjectID
	}
	return out
}

func (v *gitVisit) connection(projectID string) *ProjectRepo {
	if i := slices.IndexFunc(v.projects, func(p ProjectRepo) bool { return p.ProjectID == projectID }); i >= 0 {
		return &v.projects[i]
	}
	return nil
}

type changeWish struct {
	foundIn string
	moves   bool
}

type changeLinkPlan struct {
	late        bool
	wanted      map[string]changeWish
	project     map[string]string
	requested   map[string]string
	locked      map[string]string
	agentLinked map[string]bool
}

func changeIssueLinks(ctx context.Context, q *store.Q, v *gitVisit, changeID string, number *int64) (project map[string]string, agentLinked map[string]bool, err error) {
	project = map[string]string{}
	agentLinked = map[string]bool{}
	if changeID != "" {
		var linked []namedIssue
		if err := q.Select(ctx, &linked, `SELECT i.id, i.project_id FROM git_change_issues ci JOIN issues i ON i.id = ci.issue_id WHERE ci.change_id = ?`, changeID); err != nil {
			return nil, nil, err
		}
		for _, is := range linked {
			project[is.ID] = is.ProjectID
		}
	}
	if number != nil {
		var apIssues []namedIssue
		if err := q.Select(ctx, &apIssues, `SELECT i.id, i.project_id FROM agent_pulls ap JOIN issues i ON i.id = ap.issue_id WHERE ap.repo_id = ? AND ap.pr_number = ?`, v.repo.ID, *number); err != nil {
			return nil, nil, err
		}
		for _, is := range apIssues {
			project[is.ID] = is.ProjectID
			agentLinked[is.ID] = true
		}
	}
	return project, agentLinked, nil
}

// planChangeLinks finds the candidate issues of a change before git_changes is written,
// so the caller can lock them first via lockNamed.
func (s *Service) planChangeLinks(ctx context.Context, q *store.Q, v *gitVisit, c seenChange) (changeLinkPlan, error) {
	// Whoever merges a pull request from outside accepts what it says then. Its author can
	// go on writing in it, and nobody looks at that any more.
	plan := changeLinkPlan{
		late:    c.Outside && c.Was == github.Merged,
		wanted:  map[string]changeWish{},
		project: map[string]string{},
	}
	var keys []foundKey
	if !plan.late || v.renewed {
		keys = codeKeys(c.Title, c.Branch, c.Text)
	}
	named, err := issuesOfKeys(ctx, q, v.projectIDs(), keys)
	if err != nil {
		return plan, err
	}
	for _, k := range keys {
		if is, ok := named[k.Key]; ok {
			// Two keys can mean one issue, a former one and that of today.
			w, twice := plan.wanted[is.ID]
			if !twice {
				w.foundIn = k.FoundIn
			}
			w.moves = w.moves || k.Moves
			plan.wanted[is.ID], plan.project[is.ID] = w, is.ProjectID
		}
	}
	for _, u := range v.addresses {
		if v.repo.is(u.at, c.Change) {
			plan.project[u.IssueID] = u.ProjectID
		}
	}
	linked, agentLinked, err := changeIssueLinks(ctx, q, v, c.ID, c.Number)
	if err != nil {
		return plan, err
	}
	maps.Copy(plan.project, linked)
	plan.agentLinked = agentLinked
	return plan, nil
}

func (p changeLinkPlan) hasUnplannedLink(ctx context.Context, q *store.Q, v *gitVisit, changeID string, number *int64) (bool, error) {
	linked, _, err := changeIssueLinks(ctx, q, v, changeID, number)
	if err != nil {
		return false, err
	}
	for id := range linked {
		if _, ok := p.requested[id]; !ok {
			return true, nil
		}
	}
	return false, nil
}

// applyChangeLinks writes the issue links of a change after its issues have been locked
// via lockNamed and git_changes has been stored. It never takes new issue locks.
func (s *Service) applyChangeLinks(ctx context.Context, q *store.Q, v *gitVisit, c seenChange, plan changeLinkPlan) error {
	if len(plan.locked) == 0 {
		return nil
	}
	for _, id := range slices.Sorted(maps.Keys(plan.locked)) {
		// An issue that moved to a project without this repository keeps what it has.
		pr := v.connection(plan.locked[id])
		if pr == nil {
			continue
		}
		old, err := loadLink(ctx, q, c.ID, id)
		if err != nil {
			return err
		}
		if old != nil && old.Removed {
			continue
		}
		urls, err := urlsOf(ctx, q, v.repo, id, c.Change)
		if err != nil {
			return err
		}
		since, err := v.movesSince(ctx, q, *pr)
		if err != nil {
			return err
		}
		w, found := plan.wanted[id]
		named := found && w.moves
		switch {
		case !plan.late:
		case old != nil:
			w, found = changeWish{old.FoundIn, old.Moves}, true
		case *c.MergedAt >= since:
			// A project that was connected after the merge has not seen it yet.
			found = false
		}
		if !found && slices.ContainsFunc(urls, func(u IssueURL) bool {
			return u.ChangeID == nil || u.CreatedBy != nil || old != nil && old.FoundIn == "address"
		}) {
			w, found = changeWish{"address", true}, true
		}
		if !found && old != nil && old.FoundIn == "hand" {
			w, found = changeWish{"hand", true}, true
		}
		if !found && plan.agentLinked[id] {
			in := "branch"
			if old != nil && old.FoundIn != "" {
				in = old.FoundIn
			}
			w, found = changeWish{in, true}, true
		}
		if !found {
			if old == nil {
				continue
			}
			// Its key is no longer named.
			if err := s.dropLink(ctx, q, *old, urls); err != nil {
				return err
			}
			if c.Number != nil {
				v.touchBlockerIssue(id)
			}
			v.touch(pr.ProjectID)
			continue
		}
		l := linkOf(old, id, c.Change, w.foundIn, w.moves, c.Was, v.repo.branch(), since)
		switch {
		case named:
			// The code says it itself.
			l.ByKey = false
		case l.FoundIn == "address" && (!plan.late || old == nil):
			// The account of who added it can be gone.
			l.ByKey = !slices.ContainsFunc(urls, func(u IssueURL) bool {
				return !u.ByKey && (u.ChangeID == nil || u.CreatedBy != nil || old != nil && !old.ByKey)
			})
		}
		if !sameLink(old, l) {
			if err := l.save(ctx, q); err != nil {
				return err
			}
			if c.Number != nil {
				v.touchBlockerIssue(id)
			}
			v.touch(pr.ProjectID)
		}
		told := len(urls) > 0 || old != nil
		if err := showURL(ctx, q, id, c.Change, urls); err != nil {
			return err
		}
		if at := c.CreatedAt; !told && at >= pr.EnabledAt {
			if err := s.linkTold(ctx, q, *pr, v.repo.WorkspaceID, id, c.URL); err != nil {
				return err
			}
		}
	}
	return syncURLs(ctx, q, "id = ?", c.ID)
}

// linkTold writes into the history of an issue that Kura found code for it.
func (s *Service) linkTold(ctx context.Context, q *store.Q, pr ProjectRepo, workspaceID, issueID, url string) error {
	if err := q.Exec(ctx, `UPDATE issues SET updated_at = ? WHERE id = ?`, store.Now(), issueID); err != nil {
		return err
	}
	return s.record(ctx, q, systemActor, issueEvent(Project{ID: pr.ProjectID, WorkspaceID: workspaceID}, issueID, "issue.updated").changed("urls", nil, &url))
}

// lockNamed locks issues in the order that ARCHITECTURE.md has, and returns the project
// that each is in now. One that moved in between is left out and comes with the next look
// at the change.
func lockNamed(ctx context.Context, q *store.Q, workspaceID string, project map[string]string) (map[string]string, error) {
	if err := lockWork(ctx, q, workspaceID, slices.Collect(maps.Values(project))...); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(project)) {
		if err := q.Lock(ctx, "issues", id); err != nil {
			return nil, err
		}
		now, err := projectOf(ctx, q, "issues", id)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if now == project[id] {
			out[id] = now
		}
	}
	return out, nil
}

// urlsOf returns the addresses of an issue that lead to a change: the one that is linked
// to it, and those that somebody added before the change was known.
func urlsOf(ctx context.Context, q *store.Q, repo gitRepo, issueID string, c Change) (out []IssueURL, err error) {
	all, err := issueURLs(ctx, q, issueID)
	for _, u := range all {
		at, ok := github.ParseAddress(u.URL)
		if deref(u.ChangeID) == c.ID || u.ChangeID == nil && ok && repo.is(at, c) {
			out = append(out, u)
		}
	}
	return out, err
}

// showURL gives a pull request its entry in the addresses of an issue, or makes the one
// that somebody added that entry, collapsing any duplicate unlinked rows without losing
// their title or human vouching. A commit gets none, but keeps one that was added.
func showURL(ctx context.Context, q *store.Q, issueID string, c Change, urls []IssueURL) error {
	if len(urls) == 0 {
		if c.Number == nil {
			return nil
		}
		// In the order in which they were opened, however late they are found.
		u := IssueURL{ID: store.IDAt(c.CreatedAt) + store.NewID()[13:], IssueID: issueID, Kind: "pull_request", URL: c.URL, CreatedAt: store.Now()}
		u.show(c)
		return insertIssueURL(ctx, q, u)
	}
	var link *codeLink
	linkLoaded := false
	if slices.ContainsFunc(urls, func(u IssueURL) bool { return u.ChangeID != nil && u.CreatedBy == nil && !u.ByKey }) {
		var err error
		if link, err = loadLink(ctx, q, c.ID, issueID); err != nil {
			return err
		}
		linkLoaded = true
	}
	plan := mergeIssueURLGroup(urls, link != nil && link.vouches())
	if plan.winner.ChangeID == nil {
		plan.winner.show(c)
		plan.changed = true
	}
	if err := applyIssueURLMerge(ctx, q, plan); err != nil {
		return err
	}
	if plan.winnerVouched && plan.winner.CreatedBy == nil && len(plan.drop) > 0 {
		if !linkLoaded {
			var err error
			if link, err = loadLink(ctx, q, c.ID, issueID); err != nil {
				return err
			}
		}
		return persistVouchedLink(ctx, q, link, plan.winner, plan.winnerVouched)
	}
	return nil
}

// maxURLTitle is how long the title of an address can be.
const maxURLTitle = 300

// show makes u the entry of a change.
func (u *IssueURL) show(c Change) {
	u.ChangeID = &c.ID
	if c.Number != nil {
		u.Kind, u.State = "pull_request", &c.State
		u.Title = firstNonEmpty(gitLine(c.Title, maxURLTitle), u.Title)
		return
	}
	u.Kind, u.State = "link", nil
	u.Title = firstNonEmpty(u.Title, gitLine(c.Title, maxURLTitle))
}

// syncURLs gives the entries of pull requests the title and state that these have. where
// chooses among git_changes. Somebody can have sent another state meanwhile. In a project
// that is not connected to the repository, or no longer, they stay as they are.
func syncURLs(ctx context.Context, q *store.Q, where string, args ...any) error {
	var rows []struct {
		ID    string `db:"id"`
		Title string `db:"title"`
		State string `db:"state"`
		Shown string `db:"shown"`
		Was   string `db:"was"`
	}
	if err := q.Select(ctx, &rows, `SELECT u.id, c.title, c.state, u.title AS shown, u.state AS was FROM issue_urls u JOIN git_changes c ON c.id = u.change_id
		JOIN issues i ON i.id = u.issue_id JOIN project_repos pr ON pr.repo_id = c.repo_id AND pr.project_id = i.project_id AND pr.enabled
		WHERE u.kind = 'pull_request' AND c.number IS NOT NULL AND c.`+where+` ORDER BY u.id`, args...); err != nil {
		return err
	}
	for _, r := range rows {
		if title := gitLine(r.Title, maxURLTitle); title != r.Shown || r.State != r.Was {
			if err := q.Exec(ctx, `UPDATE issue_urls SET title = ?, state = ? WHERE id = ?`, title, r.State, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropLink forgets a link that is no longer said anywhere, with the entry that Kura made
// for it.
func (s *Service) dropLink(ctx context.Context, q *store.Q, l codeLink, urls []IssueURL) error {
	if err := q.Exec(ctx, `DELETE FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, l.ChangeID, l.IssueID); err != nil {
		return err
	}
	for _, u := range urls {
		if err := q.Exec(ctx, `DELETE FROM issue_urls WHERE id = ?`, u.ID); err != nil {
			return err
		}
	}
	return nil
}

// Addresses that people and agents add

// findAddresses looks for what stands behind the addresses that were added since the last
// round that worked. Later ones that are found by themselves are for linkChange.
func (s *Service) findAddresses(ctx context.Context, v *gitVisit) error {
	var numbers []int64
	var shas []string
	from := int64(0)
	if v.repo.ReadAt != nil && !v.renewed {
		// The clocks of two servers can differ a little.
		from = *v.repo.ReadAt - 60_000
	}
	recent := slices.DeleteFunc(slices.Clone(v.addresses), func(u codeAddress) bool { return u.CreatedAt < from })
	rest := recent[:0]
	for _, u := range recent {
		c, err := changeAt(ctx, s.DB.Q(), v.repo.ID, u.at)
		switch {
		case err != nil:
			return err
		case c != nil:
			if err := s.linkAddress(ctx, v, u, *c); err != nil {
				return err
			}
			continue
		case u.at.Pull != 0:
			numbers = append(numbers, u.at.Pull)
		default:
			shas = append(shas, u.at.SHA)
		}
		rest = append(rest, u)
	}
	// The address of a commit can mean the pull request that it belongs to.
	partOf := map[string]int64{}
	if len(shas) > 0 {
		commits, err := v.client.Commits(ctx, v.repo.Name, slices.Compact(slices.Sorted(slices.Values(shas))))
		if err != nil {
			return err
		}
		for _, c := range commits {
			n := pullOf(c, v.repo.branch())
			if n == 0 && len(c.Pulls) == 1 {
				n = c.Pulls[0].Number
			}
			if n != 0 {
				partOf[c.SHA] = n
				numbers = append(numbers, n)
			}
		}
	}
	if len(numbers) == 0 {
		return nil
	}
	pulls, err := v.client.Pulls(ctx, v.repo.Name, slices.Compact(slices.Sorted(slices.Values(numbers))))
	if err != nil {
		return err
	}
	for _, p := range pulls {
		id, err := s.storePull(ctx, v, p)
		if err != nil {
			return err
		}
		for _, u := range rest {
			if u.at.SHA == "" || id == "" {
				continue
			}
			for sha, n := range partOf {
				if n == p.Number && strings.HasPrefix(sha, u.at.SHA) {
					if err := s.linkAddress(ctx, v, u, Change{ID: id}); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// changeAt returns the stored change that an address leads to, or nil.
func changeAt(ctx context.Context, q *store.Q, repoID string, at github.Address) (*Change, error) {
	var found []Change
	var err error
	if at.Pull != 0 {
		err = q.Select(ctx, &found, `SELECT * FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, at.Pull)
	} else {
		// Every ID that begins like this is between the two.
		err = q.Select(ctx, &found, `SELECT * FROM git_changes WHERE repo_id = ? AND sha >= ? AND sha < ? ORDER BY sha LIMIT 2`, repoID, at.SHA, at.SHA+"g")
	}
	if err != nil || len(found) != 1 {
		return nil, err
	}
	return &found[0], nil
}

// linkAddress links the change behind an address that somebody added.
func (s *Service) linkAddress(ctx context.Context, v *gitVisit, u codeAddress, c Change) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		at, err := lockNamed(ctx, q, v.repo.WorkspaceID, map[string]string{u.IssueID: u.ProjectID})
		if err != nil || len(at) == 0 {
			return err
		}
		if err := q.Get(ctx, &c, `SELECT * FROM git_changes WHERE id = ?`, c.ID); err != nil {
			return orMissing(err)
		}
		var is IssueURL
		if err := q.Get(ctx, &is, `SELECT * FROM issue_urls WHERE id = ? AND change_id IS NULL`, u.ID); err != nil {
			return orMissing(err)
		}
		old, err := loadLink(ctx, q, c.ID, u.IssueID)
		if err != nil || old != nil && old.Removed {
			return err
		}
		pr := v.connection(u.ProjectID)
		since, err := v.movesSince(ctx, q, *pr)
		if err != nil {
			return err
		}
		v.touch(u.ProjectID)
		urls, err := urlsOf(ctx, q, v.repo, u.IssueID, c)
		if err != nil {
			return err
		}
		if old == nil {
			l := linkOf(nil, u.IssueID, c, "address", true, "", v.repo.branch(), since)
			l.ByKey = is.ByKey && !slices.ContainsFunc(urls, func(o IssueURL) bool {
				return !o.ByKey && (o.ChangeID == nil || o.CreatedBy != nil)
			})
			if err := l.save(ctx, q); err != nil {
				return err
			}
			if c.Number != nil {
				v.touchBlockerIssue(u.IssueID)
			}
		}
		if len(urls) == 0 {
			return showURL(ctx, q, u.IssueID, c, []IssueURL{is})
		}
		return showURL(ctx, q, u.IssueID, c, urls)
	})
}

// recognize looks whether an address that somebody adds to an issue leads to code of a
// connected repository, and links that. The issue is locked. It returns the repository
// (with former names) and, when already read, the matching change. What is not known yet
// is looked for in the next round, which comes soon.
func (s *Service) recognize(ctx context.Context, q *store.Q, a Actor, is Issue, u *IssueURL) (*gitRepo, *Change, error) {
	at, ok := github.ParseAddress(u.URL)
	if !ok {
		return nil, nil, nil
	}
	name := strings.ToLower(at.Repo)
	connected, err := selectProjectRepos(ctx, q, `WHERE pr.project_id = ? AND pr.enabled AND (lower(gr.name) = ?
		OR EXISTS (SELECT 1 FROM git_repo_names n WHERE n.repo_id = gr.id AND n.name = ?)) ORDER BY CASE WHEN lower(gr.name) = ? THEN 0 ELSE 1 END`, is.ProjectID, name, name, name)
	if err != nil || len(connected) == 0 {
		return nil, nil, err
	}
	pr := connected[0]
	var repo gitRepo
	if err := q.Get(ctx, &repo, `SELECT * FROM git_repos WHERE id = ?`, pr.RepoID); err != nil {
		return nil, nil, err
	}
	if repo.former, err = formerNames(ctx, q, repo.ID); err != nil {
		return nil, nil, err
	}
	if at.Pull != 0 && u.Kind != "pull_request" {
		u.Kind, u.State = "pull_request", new(github.Open)
	} else if at.Pull == 0 {
		u.Kind, u.State = "link", nil
	}
	c, err := changeAt(ctx, q, pr.RepoID, at)
	if err != nil {
		return &repo, nil, err
	}
	if err := s.askGitRepo(ctx, q, pr.RepoID, false); err != nil || c == nil {
		return &repo, nil, err
	}
	old, err := loadLink(ctx, q, c.ID, is.ID)
	if err != nil {
		return &repo, c, err
	}
	if old == nil || old.Removed {
		l, err := linkNow(ctx, q, pr, *c, is.ID, "address", a)
		if err != nil {
			return &repo, c, err
		}
		if err := l.save(ctx, q); err != nil {
			return &repo, c, err
		}
		if c.Number != nil {
			if err := s.refreshBlockedJobs(ctx, q, is.ID); err != nil {
				return &repo, c, err
			}
		}
	} else if err := old.vouch(ctx, q, a); err != nil {
		return &repo, c, err
	}
	return &repo, c, nil
}

// linkNow is a link that somebody makes. An address stands for a pull request that names
// the issue, so it moves it. By hand people sort what has happened already, so that only
// counts from now on.
func linkNow(ctx context.Context, q *store.Q, pr ProjectRepo, c Change, issueID, foundIn string, a Actor) (codeLink, error) {
	since, err := movesSince(ctx, q, pr)
	if err != nil {
		return codeLink{}, err
	}
	l := linkOf(nil, issueID, c, foundIn, true, "", firstNonEmpty(deref(pr.Branch), pr.DefaultBranch), since)
	l.CreatedBy, l.ByKey = &a.UserID, a.KeyID != ""
	if foundIn == "hand" {
		l.Due, l.Moved = nil, c.reached()
	}
	return l, nil
}

// By hand

var errOtherRepo = fail(409, "not_connected", "The repository of this change is not connected to the project of the issue")

// LinkChange links code to an issue by hand. Repeating it changes nothing.
func (s *Service) LinkChange(ctx context.Context, a Actor, id, issue string) (out CodeChange, err error) {
	var refreshIssueID string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, issue, canWrite)
		if err != nil {
			return err
		}
		c, err := s.readableChange(ctx, q, a, id)
		if err != nil {
			return err
		}
		connected, err := selectProjectRepos(ctx, q, `WHERE pr.project_id = ? AND pr.repo_id = ? AND pr.enabled`, is.ProjectID, c.RepoID)
		if err != nil {
			return err
		}
		if len(connected) == 0 {
			return errOtherRepo
		}
		old, err := loadLink(ctx, q, id, is.ID)
		if err != nil {
			return err
		}
		if old == nil || old.Removed {
			l, err := linkNow(ctx, q, connected[0], c.Change, is.ID, "hand", a)
			if err != nil {
				return err
			}
			if err := l.save(ctx, q); err != nil {
				return err
			}
			if c.Number != nil {
				refreshIssueID = is.ID
			}
			var repo gitRepo
			if err := q.Get(ctx, &repo, `SELECT * FROM git_repos WHERE id = ?`, c.RepoID); err != nil {
				return err
			}
			if repo.former, err = formerNames(ctx, q, repo.ID); err != nil {
				return err
			}
			urls, err := urlsOf(ctx, q, repo, is.ID, c.Change)
			if err != nil {
				return err
			}
			if err := showURL(ctx, q, is.ID, c.Change, urls); err != nil {
				return err
			}
			if err := s.urlsChanged(ctx, q, a, acc.Project, &is, nil, &c.URL); err != nil {
				return err
			}
		} else if err := old.vouch(ctx, q, a); err != nil {
			return err
		}
		rows := []CodeChange{c}
		err = s.fillChanges(ctx, q, a, rows, nil)
		out = rows[0]
		return err
	})
	if err == nil && refreshIssueID != "" {
		if rErr := s.refreshBlockedJobsForIssuesTx(ctx, []string{refreshIssueID}); rErr != nil {
			return out, rErr
		}
	}
	return out, err
}

// UnlinkChange takes code away from an issue. What the code names does not bring it back.
func (s *Service) UnlinkChange(ctx context.Context, a Actor, id, issue string) error {
	var refreshIssueID string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, issue, canWrite)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		l, err := loadLink(ctx, q, id, is.ID)
		if err != nil {
			return err
		}
		if l == nil || l.Removed {
			return errNotFound
		}
		var ch struct {
			URL    string `db:"url"`
			Number *int64 `db:"number"`
		}
		if err := q.Get(ctx, &ch, `SELECT url, number FROM git_changes WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		if err := removeLink(ctx, q, id, is.ID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM issue_urls WHERE issue_id = ? AND change_id = ?`, is.ID, id); err != nil {
			return err
		}
		if ch.Number != nil {
			refreshIssueID = is.ID
		}
		return s.urlsChanged(ctx, q, a, acc.Project, &is, &ch.URL, nil)
	})
	if err == nil && refreshIssueID != "" {
		return s.refreshBlockedJobsForIssuesTx(ctx, []string{refreshIssueID})
	}
	return err
}

// removeLink keeps a link away for good.
func removeLink(ctx context.Context, q *store.Q, changeID, issueID string) error {
	return q.Exec(ctx, `UPDATE git_change_issues SET removed = TRUE, due = NULL, refused = NULL WHERE change_id = ? AND issue_id = ?`, changeID, issueID)
}

// Releases

// codeListed is called when the code of a release that came out was written to
// release_changes, for the first time or because its tag was moved. The project is
// locked. The finished issues in it join the release when they are in none. One that
// joined a planned release by itself comes over, because now it is known where it went.
// quiet is for releases from before the connection.
func (s *Service) codeListed(ctx context.Context, q *store.Q, p Project, r gitRelease, quiet bool) error {
	if r.Prerelease || r.ReleaseID == nil {
		return nil
	}
	id := *r.ReleaseID
	var f filter
	f.add("i.resolved_at IS NOT NULL AND i.archived_at IS NULL")
	f.add(`EXISTS (SELECT 1 FROM release_changes rc JOIN git_change_issues ci ON ci.change_id = rc.change_id
		WHERE rc.release_id = ? AND ci.issue_id = i.id AND ci.moves AND NOT ci.removed)`, id)
	f.add(`NOT EXISTS (SELECT 1 FROM issue_releases x JOIN releases o ON o.id = x.release_id
		WHERE x.issue_id = i.id AND NOT (x.automatic AND o.state = 'planned'))`)
	ids, err := lockIssues(ctx, q, p, f)
	if err != nil || len(ids) == 0 {
		return err
	}
	events, err := changeReleases(ctx, q, p, ids, func() error {
		if err := joinRelease(ctx, q, id, ids); err != nil {
			return err
		}
		return eachPart(ids, func(f filter) error {
			f.add("automatic AND release_id <> ?", id)
			return q.Exec(ctx, `DELETE FROM issue_releases WHERE `+f.String(), f.args...)
		})
	})
	if err != nil || len(events) == 0 {
		return err
	}
	if events, err = redraftNotes(ctx, q, p, id, events); err != nil || quiet {
		return err
	}
	return s.record(ctx, q, systemActor, events...)
}

// redraftNotes makes the notes of a release anew that Kura made before its issues were
// known, and adds that to events.
func redraftNotes(ctx context.Context, q *store.Q, p Project, id string, events []Event) ([]Event, error) {
	own, err := loadRelease(ctx, q, id)
	if err != nil || own.NotesFrom != "draft" && (own.NotesFrom != "own" || strings.TrimSpace(own.Notes) != "") {
		return events, err
	}
	notes, err := draftNotes(ctx, q, id)
	if err != nil || notes == "" || notes == own.Notes {
		return events, err
	}
	return append(events, releaseEvent(p, id, "release.updated").changed("notes", nil, nil)),
		q.Exec(ctx, `UPDATE releases SET notes = ?, notes_from = 'draft' WHERE id = ?`, notes, id)
}

// askAboutChange has the repository of a change read soon.
func (s *Service) askAboutChange(ctx context.Context, q *store.Q, changeID string) error {
	var repoID string
	if err := q.Get(ctx, &repoID, `SELECT repo_id FROM git_changes WHERE id = ?`, changeID); err != nil {
		return orMissing(err)
	}
	return s.askGitRepo(ctx, q, repoID, false)
}
