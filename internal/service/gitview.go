package service

import (
	"context"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// What Kura shows of pull requests and commits.

// maxRelated bounds the code of issues that is not in the release itself.
const maxRelated = 1000

const codeSelect = `SELECT c.*, gr.name AS repo_name FROM git_changes c JOIN git_repos gr ON gr.id = c.repo_id `

// projectCode is codeSelect for those who read one project, with pr as its connection. Other
// projects can go on reading the repository after that has ended. Then a title that was
// changed since is only the number, and builds are left out, because nothing tells when they
// ended.
const projectCode = `c.id, c.repo_id, c.number, c.sha, CASE WHEN ` + codeKnown + ` THEN c.title ELSE '#' || c.number END AS title, c.url, c.author, c.bot, c.state, c.merged_at,
	CASE WHEN pr.enabled THEN c.build_state END AS build_state, CASE WHEN pr.enabled THEN c.build_url END AS build_url, gr.name AS repo_name`

const projectCodeFrom = ` FROM git_changes c JOIN git_repos gr ON gr.id = c.repo_id JOIN project_repos pr ON pr.repo_id = c.repo_id `

// codeKnown says that a change is as it was while the project was connected. A commit never
// changes.
const codeKnown = `(pr.enabled OR c.sha IS NOT NULL OR c.changed_at <= pr.known_until)`

// endConnection is what an UPDATE of project_repos sets when a connection ends.
const endConnection = endIssues + `, enabled = FALSE, known_until = (SELECT COALESCE(MAX(c.changed_at), 0) FROM git_changes c WHERE c.repo_id = project_repos.repo_id AND c.number IS NOT NULL)`

// The newest first. What was never merged goes by when it was opened.
const codeOrder = ` ORDER BY COALESCE(c.merged_at, c.created_at) DESC, c.id DESC`

// changesOf is what an issue shows. Titles of a repository are only for those who can read
// a project of it, and an issue can have moved to another one. After the connection ended, a
// pull request that went on stays only as the entry in the addresses.
func changesOf(ctx context.Context, q *store.Q, issueID string) ([]IssueCode, error) {
	out := []IssueCode{}
	return out, q.Select(ctx, &out, `SELECT `+projectCode+`, ci.found_in, ci.moves, ci.refused,
			(SELECT MIN(u.id) FROM issue_urls u WHERE u.issue_id = ci.issue_id AND u.change_id = c.id) AS url_id,
			(SELECT r.id FROM release_changes rc JOIN releases r ON r.id = rc.release_id WHERE rc.change_id = c.id AND r.project_id = i.project_id
				AND NOT EXISTS (SELECT 1 FROM git_releases g WHERE g.release_id = r.id AND g.prerelease AND g.gone_at IS NULL) ORDER BY r.released_at, r.id LIMIT 1) AS release_id`+projectCodeFrom+`JOIN git_change_issues ci ON ci.change_id = c.id JOIN issues i ON i.id = ci.issue_id
		WHERE ci.issue_id = ? AND NOT ci.removed AND pr.project_id = i.project_id AND `+codeKnown+codeOrder, issueID)
}

// readableChange loads a change for somebody who can read a project of its repository.
func (s *Service) readableChange(ctx context.Context, q *store.Q, a Actor, id string) (c CodeChange, err error) {
	if err := q.Get(ctx, &c, codeSelect+`WHERE c.id = ?`, id); err != nil {
		return c, orNotFound(err)
	}
	f := filter{args: []any{a.UserID}}
	f.add("p.id IN (SELECT project_id FROM project_repos WHERE repo_id = ?)", c.RepoID)
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM projects p `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return c, err
	}
	if n == 0 {
		return c, errNotFound
	}
	return c, nil
}

// fillChanges adds the issues that the caller can read. later returns the release that an
// issue waits for although its code is here, or nil.
func (s *Service) fillChanges(ctx context.Context, q *store.Q, a Actor, changes []CodeChange, later func(is CodeIssue) *ReleaseName) error {
	at := make(map[string]int, len(changes))
	ids := make([]string, len(changes))
	for i := range changes {
		changes[i].Issues = []CodeIssue{}
		at[changes[i].ID], ids[i] = i, changes[i].ID
	}
	for part := range slices.Chunk(ids, 500) {
		var links []struct {
			CodeIssue
			ChangeID string `db:"change_id"`
			Level    *int   `db:"level"`
			Releases string `db:"releases"`
		}
		f := filter{args: []any{a.UserID}}
		f.in("ci.change_id", part)
		f.add("NOT ci.removed AND i.deleted_at IS NULL")
		if err := q.Select(ctx, &links, `SELECT ci.change_id, ci.found_in, ci.moves, ci.refused, i.id, i.project_id, p.key || '-' || i.number AS key, i.title, i.status_id, i.resolved_at,
				CASE WHEN wm.user_id IS NULL THEN 0 ELSE `+levelSQL+` END AS level,
				(SELECT COALESCE(string_agg(x.release_id, ','), '') FROM issue_releases x WHERE x.issue_id = i.id AND x.kind = 'fixes') AS releases
			FROM git_change_issues ci JOIN issues i ON i.id = ci.issue_id JOIN projects p ON p.id = i.project_id LEFT `+projectJoins+`
			WHERE `+f.String()+` ORDER BY i.number, i.id`, f.args...); err != nil {
			return err
		}
		for _, l := range links {
			c := &changes[at[l.ChangeID]]
			if l.Level == nil || *l.Level == 0 || !a.reaches(l.ProjectID) {
				c.Hidden++
				continue
			}
			l.ReleaseIDs = []string{}
			if l.Releases != "" {
				l.ReleaseIDs = strings.Split(l.Releases, ",")
				slices.Sort(l.ReleaseIDs)
			}
			if later != nil {
				l.Later = later(l.CodeIssue)
			}
			c.Issues = append(c.Issues, l.CodeIssue)
		}
	}
	return nil
}

// ProjectCode is what was merged since the last release.
func (s *Service) ProjectCode(ctx context.Context, a Actor, projectID string) (Code, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return Code{}, err
	}
	if a.outsideConfined() {
		return Code{}, errOutsideScope
	}
	next, err := firstPlanned(ctx, q, projectID)
	if err != nil {
		return Code{}, err
	}
	if next == "" {
		out, err := s.unreleased(ctx, q, projectID)
		if err != nil {
			return out, err
		}
		return out, s.finishCode(ctx, q, a, projectID, &out)
	}
	return s.ReleaseCode(ctx, a, next)
}

// ReleaseCode is what was merged for a release.
func (s *Service) ReleaseCode(ctx context.Context, a Actor, id string) (out Code, err error) {
	q := s.DB.Q()
	r, _, err := s.release(ctx, q, a, id, canRead)
	if err != nil {
		return out, err
	}
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	if r.State == "planned" {
		next, err := firstPlanned(ctx, q, r.ProjectID)
		if err != nil {
			return out, err
		}
		if out, err = s.unreleased(ctx, q, r.ProjectID); err != nil {
			return out, err
		}
		if out.State != "none" && next != id {
			out = Code{State: "later"}
		}
	} else if out, err = listedCode(ctx, q, r); err != nil {
		return out, err
	}
	out.ReleaseID = &id
	return out, s.finishCode(ctx, q, a, r.ProjectID, &out)
}

// unreleased is the code that is on the branch and in no final release.
func (s *Service) unreleased(ctx context.Context, q *store.Q, projectID string) (Code, error) {
	out := Code{State: "none"}
	var repos []struct {
		gitRepo
		Connection string `db:"connection"`
	}
	if err := q.Select(ctx, &repos, `SELECT gr.*, pr.id AS connection FROM git_repos gr JOIN project_repos pr ON pr.repo_id = gr.id WHERE pr.project_id = ? AND pr.enabled AND pr.follows_releases`, projectID); err != nil || len(repos) == 0 {
		return out, err
	}
	repo := repos[0]
	have := repo.etags().Since[repo.Connection]
	out.State, out.Until, out.BuildState, out.BuildURL = firstNonEmpty(have.Code, "waiting"), new(repo.branch()), repo.BuildState, repo.BuildURL
	if have.Code == "" {
		return out, nil
	}
	if tag, sha := cutLast(have.From, "@"); sha != "" {
		out.Since = &tag
	}
	out.CompareURL = new(github.CompareURL(repo.Name, deref(out.Since), repo.branch()))
	return out, q.Select(ctx, &out.Changes, codeSelect+`JOIN unreleased_changes u ON u.change_id = c.id WHERE u.project_repo_id = ? AND c.state = 'merged'`+codeOrder, repo.Connection)
}

// cutLast parts a text at the last sep, because a tag can have one too.
func cutLast(text, sep string) (before, after string) {
	if i := strings.LastIndex(text, sep); i >= 0 {
		return text[:i], text[i+len(sep):]
	}
	return text, ""
}

// listedCode is what was written down when a release came out.
func listedCode(ctx context.Context, q *store.Q, r Release) (Code, error) {
	out := Code{State: "none"}
	if r.link == nil || r.link.Draft {
		return out, nil
	}
	out.State, out.Since, out.Until, out.BuildState, out.BuildURL = r.link.Code, r.link.SinceTag, &r.link.Tag, r.link.BuildState, r.link.BuildURL
	out.CompareURL = r.Git.CompareURL
	return out, q.Select(ctx, &out.Changes, `SELECT `+projectCode+projectCodeFrom+`JOIN release_changes rc ON rc.change_id = c.id
		WHERE rc.release_id = ? AND pr.project_id = ?`+codeOrder, r.ID, r.ProjectID)
}

// releaseFacts is what the hints about code need of a release.
type releaseFacts struct {
	ReleaseName
	State string `db:"state"`
	Pre   bool   `db:"pre"`
}

// finishCode adds the issues of the changes, the other code of the issues of the
// release, and the facts that people should see: what is finished without code, and what
// goes out sooner than planned.
func (s *Service) finishCode(ctx context.Context, q *store.Q, a Actor, projectID string, out *Code) error {
	out.Changes, out.Related, out.NoCode, out.ComesWith = orEmpty(out.Changes), []CodeChange{}, []string{}, []ComesWith{}
	// In the order in which they come out.
	var releases []releaseFacts
	if err := q.Select(ctx, &releases, `SELECT r.id, r.name, r.state,
			EXISTS (SELECT 1 FROM git_releases g WHERE g.release_id = r.id AND g.prerelease AND g.gone_at IS NULL) AS pre
		FROM releases r WHERE r.project_id = ? ORDER BY CASE WHEN r.release_date IS NULL THEN 1 ELSE 0 END, r.release_date, r.rank, r.id`, projectID); err != nil {
		return err
	}
	var own releaseFacts
	for _, r := range releases {
		if r.ID == deref(out.ReleaseID) {
			own = r
		}
	}
	if err := s.fillChanges(ctx, q, a, out.Changes, func(is CodeIssue) *ReleaseName {
		// A pre-release has the code of the planned one that it is for.
		if own.Pre || is.ProjectID != projectID || !is.Moves || slices.Contains(is.ReleaseIDs, own.ID) {
			return nil
		}
		return waitsFor(is.ReleaseIDs, releases)
	}); err != nil || own.ID == "" {
		return err
	}
	var related []CodeChange
	if err := q.Select(ctx, &related, `SELECT `+projectCode+projectCodeFrom+`WHERE c.state <> 'closed' AND c.id IN (SELECT ci.change_id FROM git_change_issues ci
			JOIN issue_releases x ON x.issue_id = ci.issue_id JOIN issues i ON i.id = ci.issue_id
			WHERE x.release_id = ? AND x.kind = 'fixes' AND NOT ci.removed AND i.deleted_at IS NULL)
		AND pr.project_id = ? AND `+codeKnown+codeOrder+` LIMIT ?`,
		own.ID, projectID, maxRelated+len(out.Changes)); err != nil {
		return err
	}
	here := map[string]bool{}
	for _, c := range out.Changes {
		here[c.ID] = true
	}
	for _, c := range related {
		if !here[c.ID] {
			out.Related = append(out.Related, c)
		}
	}
	if err := s.fillChanges(ctx, q, a, out.Related, nil); err != nil {
		return err
	}
	return codeHints(ctx, q, projectID, own, releases, out)
}

// waitsFor returns the first planned release among those of an issue, or nil.
func waitsFor(ids []string, releases []releaseFacts) *ReleaseName {
	for _, r := range releases {
		if r.State == "planned" && slices.Contains(ids, r.ID) {
			return &r.ReleaseName
		}
	}
	return nil
}

// releaseIssue is an issue that a release fixes.
type releaseIssue struct {
	ID   string `db:"id"`
	Done bool   `db:"done"`
}

// codeHints finds the issues of a release that have no code in it, and those whose code
// goes out with an earlier one. Both are facts and hold up nothing.
func codeHints(ctx context.Context, q *store.Q, projectID string, own releaseFacts, releases []releaseFacts, out *Code) error {
	if out.State == "none" || out.State == "waiting" {
		return nil
	}
	var issues []releaseIssue
	if err := q.Select(ctx, &issues, `SELECT i.id, i.resolved_at IS NOT NULL AS done FROM issues i JOIN issue_releases x ON x.issue_id = i.id
		WHERE x.release_id = ? AND x.kind = 'fixes' AND i.deleted_at IS NULL ORDER BY i.rank, i.id`, own.ID); err != nil {
		return err
	}
	coded, repoID := map[string]bool{}, ""
	for _, c := range out.Changes {
		repoID = c.RepoID
		for _, is := range c.Issues {
			coded[is.ID] = true
		}
	}
	elsewhere := map[string]bool{}
	for _, c := range out.Related {
		for _, is := range c.Issues {
			elsewhere[is.ID] = elsewhere[is.ID] || c.State == github.Merged && c.RepoID != repoID
		}
	}
	// An earlier release has the code, or the next one that comes out will.
	goes := map[string]ReleaseName{}
	if own.State == "planned" {
		next, err := firstPlanned(ctx, q, projectID)
		if err != nil {
			return err
		}
		var with []struct {
			IssueID    string  `db:"issue_id"`
			ReleaseID  *string `db:"release_id"`
			Unreleased bool    `db:"unreleased"`
		}
		if err := q.Select(ctx, &with, `SELECT ci.issue_id, u.change_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM issue_releases o WHERE o.issue_id = ci.issue_id AND o.release_id = ?) AS unreleased, (SELECT r.id FROM release_changes rc JOIN releases r ON r.id = rc.release_id
				WHERE rc.change_id = c.id AND r.project_id = ? AND r.id <> x.release_id
				AND NOT EXISTS (SELECT 1 FROM git_releases g WHERE g.release_id = r.id AND g.prerelease AND g.gone_at IS NULL)
				AND NOT EXISTS (SELECT 1 FROM issue_releases o WHERE o.issue_id = ci.issue_id AND o.release_id = r.id)
				ORDER BY r.released_at, r.id LIMIT 1) AS release_id
			FROM git_change_issues ci JOIN git_changes c ON c.id = ci.change_id JOIN issue_releases x ON x.issue_id = ci.issue_id
				JOIN project_repos pr ON pr.repo_id = c.repo_id AND pr.project_id = ? AND pr.enabled AND pr.follows_releases
				LEFT JOIN unreleased_changes u ON u.project_repo_id = pr.id AND u.change_id = c.id
			WHERE x.release_id = ? AND x.kind = 'fixes' AND ci.moves AND NOT ci.removed AND c.state = 'merged'
				AND (u.change_id IS NOT NULL OR EXISTS (SELECT 1 FROM release_changes rc WHERE rc.change_id = c.id))
			ORDER BY c.merged_at, c.id`, next, projectID, projectID, own.ID); err != nil {
			return err
		}
		for _, w := range with {
			id := deref(w.ReleaseID)
			if id == "" && w.Unreleased {
				id = next
			}
			if _, found := goes[w.IssueID]; found || coded[w.IssueID] || id == own.ID {
				continue
			}
			if i := slices.IndexFunc(releases, func(r releaseFacts) bool { return r.ID == id }); i >= 0 {
				goes[w.IssueID] = releases[i].ReleaseName
			}
		}
	}
	for _, is := range issues {
		if at, ok := goes[is.ID]; ok {
			out.ComesWith = append(out.ComesWith, ComesWith{IssueID: is.ID, Release: at})
		}
	}
	if out.State != "listed" || !slices.ContainsFunc(issues, func(is releaseIssue) bool { return coded[is.ID] }) {
		// In a project that writes no keys it would stand everywhere.
		return nil
	}
	for _, is := range issues {
		if _, early := goes[is.ID]; is.Done && !coded[is.ID] && !elsewhere[is.ID] && !early {
			out.NoCode = append(out.NoCode, is.ID)
		}
	}
	return nil
}
