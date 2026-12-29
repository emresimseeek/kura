package service

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const dedupeURLsBatchSize = 500

var pullPathRe = regexp.MustCompile(`^(.*?/(?:pull|pulls|pull-requests|merge_requests)/)0*([1-9][0-9]*)(?:$|/)`)

// issueURLKey returns a comparison key so equivalent spellings of the same
// address (scheme, default port, leading www., trailing slash, GitHub pull or
// commit pages, and pull/merge request subpages such as /files) match.
func issueURLKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if at, ok := github.ParseAddress(trimmed); ok {
		repo := strings.ToLower(at.Repo)
		if at.Pull != 0 {
			return "github:" + repo + "/pull/" + strconv.FormatInt(at.Pull, 10)
		}
		return "github:" + repo + "/commit/" + at.SHA
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "raw:" + trimmed
	}
	host := strings.ToLower(u.Host)
	switch u.Scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}
	if rest, ok := strings.CutPrefix(host, "www."); ok && rest != "" {
		host = rest
	}
	path := u.Path
	if u.RawPath != "" {
		path = u.EscapedPath()
	}
	path = strings.TrimRight(path, "/")
	if m := pullPathRe.FindStringSubmatch(path); m != nil {
		return "url:" + host + m[1] + m[2]
	}
	var b strings.Builder
	b.WriteString("url:")
	b.WriteString(host)
	b.WriteString(path)
	if u.RawQuery != "" {
		b.WriteByte('?')
		b.WriteString(u.RawQuery)
	}
	if u.Fragment != "" {
		b.WriteByte('#')
		b.WriteString(u.Fragment)
	}
	return b.String()
}

func sameIssueURL(a, b string) bool {
	return issueURLKey(a) == issueURLKey(b)
}

func sameRepoAddress(repo *gitRepo, a, b github.Address) bool {
	if repo == nil || !repo.named(a.Repo) || !repo.named(b.Repo) {
		return false
	}
	if a.Pull != 0 || b.Pull != 0 {
		return a.Pull != 0 && a.Pull == b.Pull
	}
	return a.SHA != "" && b.SHA != "" && (strings.HasPrefix(a.SHA, b.SHA) || strings.HasPrefix(b.SHA, a.SHA))
}

func matchingIssueURLs(urls []IssueURL, raw string, repo *gitRepo, c *Change) []IssueURL {
	key := issueURLKey(raw)
	at, isGH := github.ParseAddress(raw)
	var out []IssueURL
	for _, u := range urls {
		if c != nil && deref(u.ChangeID) == c.ID {
			out = append(out, u)
			continue
		}
		if c != nil && u.ChangeID == nil && repo != nil {
			if other, ok := github.ParseAddress(u.URL); ok && repo.is(other, *c) {
				out = append(out, u)
				continue
			}
		}
		if isGH && repo != nil {
			if other, ok := github.ParseAddress(u.URL); ok && sameRepoAddress(repo, at, other) {
				out = append(out, u)
				continue
			}
		}
		if issueURLKey(u.URL) == key {
			out = append(out, u)
		}
	}
	return out
}

func prStateRank(state string) int {
	switch state {
	case github.Merged:
		return 3
	case github.Closed:
		return 2
	case github.Open, github.Draft:
		return 1
	default:
		return 0
	}
}

type issueURLMerge struct {
	winner  IssueURL
	drop    []string
	changed bool
}

// mergeIssueURLAuthor preserves who added the address when collapsing rows.
// A Kura-created linked row has created_by NULL and by_key FALSE, so any known
// author is taken over with its by_key flag; a person wins over an API key.
// An unlinked non-key row without an author (such as a deleted person) still
// vouches over a key row.
func mergeIssueURLAuthor(winner *IssueURL, other IssueURL) {
	switch {
	case other.CreatedBy != nil && (winner.CreatedBy == nil || winner.ByKey && !other.ByKey):
		winner.ByKey, winner.CreatedBy = other.ByKey, other.CreatedBy
	case winner.ByKey && !other.ByKey && other.ChangeID == nil:
		winner.ByKey, winner.CreatedBy = false, other.CreatedBy
	}
}

// mergeIssueURLGroup collapses duplicate rows that belong to the same address.
// A row linked to git_changes wins over unlinked rows; otherwise the earliest
// row (by ID) wins. Titles, pull_request kind, furthest PR state (when
// unlinked), and who added the address (preferring a person over an API key,
// and any known author over none) are preserved.
func mergeIssueURLGroup(urls []IssueURL) issueURLMerge {
	winnerIdx := 0
	for i, u := range urls {
		if u.ChangeID != nil {
			winnerIdx = i
			break
		}
	}
	winner := urls[winnerIdx]
	before := winner
	drop := make([]string, 0, len(urls)-1)
	for i, other := range urls {
		if i == winnerIdx {
			continue
		}
		if winner.Title == "" && other.Title != "" {
			winner.Title = other.Title
		}
		if winner.ChangeID == nil && other.Kind == "pull_request" && other.State != nil {
			if winner.Kind != "pull_request" {
				winner.Kind, winner.State = "pull_request", other.State
			} else if prStateRank(deref(other.State)) > prStateRank(deref(winner.State)) {
				winner.State = other.State
			}
		}
		mergeIssueURLAuthor(&winner, other)
		drop = append(drop, other.ID)
	}
	return issueURLMerge{
		winner:  winner,
		drop:    drop,
		changed: !sameIssueURLRow(before, winner),
	}
}

func sameIssueURLRow(a, b IssueURL) bool {
	return a.Kind == b.Kind &&
		a.Title == b.Title &&
		(a.State == nil) == (b.State == nil) &&
		deref(a.State) == deref(b.State) &&
		(a.ChangeID == nil) == (b.ChangeID == nil) &&
		deref(a.ChangeID) == deref(b.ChangeID) &&
		a.ByKey == b.ByKey &&
		(a.CreatedBy == nil) == (b.CreatedBy == nil) &&
		deref(a.CreatedBy) == deref(b.CreatedBy)
}

func applyIssueURLMerge(ctx context.Context, q *store.Q, plan issueURLMerge) error {
	if plan.changed {
		if err := q.Exec(ctx, `UPDATE issue_urls SET kind = ?, title = ?, state = ?, change_id = ?, by_key = ?, created_by = ? WHERE id = ?`,
			plan.winner.Kind, plan.winner.Title, plan.winner.State, plan.winner.ChangeID, plan.winner.ByKey, plan.winner.CreatedBy, plan.winner.ID); err != nil {
			return err
		}
	}
	for _, id := range plan.drop {
		if err := q.Exec(ctx, `DELETE FROM issue_urls WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// mergeAndSaveIssueURL merges existing matching rows, links c when the winner
// is unlinked, applies explicit incoming changes from (in, u), and persists
// the result. changed reports whether the winner row changed or duplicate rows
// were removed.
func mergeAndSaveIssueURL(ctx context.Context, q *store.Q, matches []IssueURL, in IssueURLInput, u IssueURL, c *Change) (IssueURL, bool, error) {
	plan := mergeIssueURLGroup(matches)
	before := plan.winner
	if c != nil && plan.winner.ChangeID == nil {
		plan.winner.show(*c)
	}
	if u.Title != "" {
		plan.winner.Title = u.Title
	}
	if plan.winner.ChangeID == nil && u.Kind == "pull_request" && plan.winner.Kind != "pull_request" {
		plan.winner.Kind, plan.winner.State = "pull_request", u.State
	}
	if plan.winner.Kind == "pull_request" && in.State != nil && *in.State != "" {
		plan.winner.State = in.State
	}
	mergeIssueURLAuthor(&plan.winner, u)
	if !sameIssueURLRow(before, plan.winner) {
		plan.changed = true
	}
	if err := applyIssueURLMerge(ctx, q, plan); err != nil {
		return IssueURL{}, false, err
	}
	return plan.winner, plan.changed || len(plan.drop) > 0, nil
}

// planIssueURLMerges groups already-stored rows for one issue. Rows linked to
// different git_changes entries are never merged together.
func planIssueURLMerges(urls []IssueURL, changes map[string]Change, repos map[string]gitRepo) []issueURLMerge {
	type group struct {
		change *Change
		repo   *gitRepo
		rows   []IssueURL
	}
	var linked []*group
	var unlinked []IssueURL
	for _, u := range urls {
		if u.ChangeID != nil {
			g := &group{rows: []IssueURL{u}}
			if c, ok := changes[*u.ChangeID]; ok {
				g.change = &c
				if r, ok := repos[c.RepoID]; ok {
					g.repo = &r
				}
			}
			linked = append(linked, g)
		} else {
			unlinked = append(unlinked, u)
		}
	}
	byKey := map[string]*group{}
	var keyOrder []*group
	for _, u := range unlinked {
		key := issueURLKey(u.URL)
		var target *group
		at, isGH := github.ParseAddress(u.URL)
		for _, g := range linked {
			if g.change != nil && g.repo != nil && isGH && g.repo.is(at, *g.change) {
				target = g
				break
			}
			if issueURLKey(g.rows[0].URL) == key {
				target = g
				break
			}
		}
		if target != nil {
			target.rows = append(target.rows, u)
			continue
		}
		g, ok := byKey[key]
		if !ok {
			g = &group{}
			byKey[key] = g
			keyOrder = append(keyOrder, g)
		}
		g.rows = append(g.rows, u)
	}
	var plans []issueURLMerge
	for _, g := range slices.Concat(linked, keyOrder) {
		if len(g.rows) < 2 {
			continue
		}
		plans = append(plans, mergeIssueURLGroup(g.rows))
	}
	return plans
}

// DedupeIssueURLs joins already-doubled issue_urls entries across all issues
// without losing titles, pull request states, or human vouching. It scans only
// issues with more than one row in keyset batches and locks each issue before
// updating it.
func (s *Service) DedupeIssueURLs(ctx context.Context) error {
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var issueIDs []string
		var err error
		if cursor == "" {
			err = s.DB.Q().Select(ctx, &issueIDs, `SELECT issue_id FROM issue_urls GROUP BY issue_id HAVING COUNT(*) > 1 ORDER BY issue_id LIMIT ?`, dedupeURLsBatchSize)
		} else {
			err = s.DB.Q().Select(ctx, &issueIDs, `SELECT issue_id FROM issue_urls WHERE issue_id > ? GROUP BY issue_id HAVING COUNT(*) > 1 ORDER BY issue_id LIMIT ?`, cursor, dedupeURLsBatchSize)
		}
		if err != nil {
			return err
		}
		if len(issueIDs) == 0 {
			return nil
		}
		for _, issueID := range issueIDs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := s.dedupeIssueURLsFor(ctx, issueID); err != nil {
				return err
			}
		}
		if len(issueIDs) < dedupeURLsBatchSize {
			return nil
		}
		cursor = issueIDs[len(issueIDs)-1]
	}
}

func (s *Service) dedupeIssueURLsFor(ctx context.Context, issueID string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var loc struct {
			ProjectID   string `db:"project_id"`
			WorkspaceID string `db:"workspace_id"`
		}
		err := q.Get(ctx, &loc, `SELECT i.project_id, p.workspace_id FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, issueID)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		locked, err := lockNamed(ctx, q, loc.WorkspaceID, map[string]string{issueID: loc.ProjectID})
		if err != nil || len(locked) == 0 {
			return err
		}
		urls, err := issueURLs(ctx, q, issueID)
		if err != nil || len(urls) < 2 {
			return err
		}
		var changeIDs []string
		for _, u := range urls {
			if u.ChangeID != nil && !slices.Contains(changeIDs, *u.ChangeID) {
				changeIDs = append(changeIDs, *u.ChangeID)
			}
		}
		changes := map[string]Change{}
		repos := map[string]gitRepo{}
		if len(changeIDs) > 0 {
			var cs []Change
			if err := q.SelectIn(ctx, &cs, `SELECT * FROM git_changes WHERE id IN (?)`, changeIDs); err != nil {
				return err
			}
			var repoIDs []string
			for _, c := range cs {
				changes[c.ID] = c
				if !slices.Contains(repoIDs, c.RepoID) {
					repoIDs = append(repoIDs, c.RepoID)
				}
			}
			if len(repoIDs) > 0 {
				var rs []gitRepo
				if err := q.SelectIn(ctx, &rs, `SELECT * FROM git_repos WHERE id IN (?)`, repoIDs); err != nil {
					return err
				}
				for _, r := range rs {
					if r.former, err = formerNames(ctx, q, r.ID); err != nil {
						return err
					}
					repos[r.ID] = r
				}
			}
		}
		for _, plan := range planIssueURLMerges(urls, changes, repos) {
			if err := applyIssueURLMerge(ctx, q, plan); err != nil {
				return err
			}
		}
		return nil
	})
}
