package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

// Saved filters

type SavedFilter struct {
	ID          string            `db:"id" json:"id"`
	WorkspaceID string            `db:"workspace_id" json:"workspace_id"`
	ProjectID   *string           `db:"project_id" json:"project_id"`
	OwnerID     string            `db:"owner_id" json:"owner_id"`
	Name        string            `db:"name" json:"name"`
	QueryRaw    string            `db:"query" json:"-"`
	Query       map[string]string `db:"-" json:"query"`
	IsShared    bool              `db:"is_shared" json:"is_shared"`
	CreatedAt   int64             `db:"created_at" json:"-"`
	UpdatedAt   int64             `db:"updated_at" json:"-"`
}

type FilterInput struct {
	Name      *string            `json:"name,omitempty"`
	ProjectID *string            `json:"project_id,omitempty"`
	Query     *map[string]string `json:"query,omitempty" doc:"Names and values of the issue list query, plus view and group_by"`
	IsShared  *bool              `json:"is_shared,omitempty"`
}

const maxFilterQuery = 20_000

func (in FilterInput) apply(f *SavedFilter) (err error) {
	if in.Name != nil {
		if f.Name, err = line("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.ProjectID != nil {
		f.ProjectID = optional(*in.ProjectID)
	}
	if in.Query != nil {
		f.Query = *in.Query
		if f.QueryRaw = toJSON(f.Query); len(f.QueryRaw) > maxFilterQuery {
			return invalid("The filter is too large")
		}
	}
	if in.IsShared != nil {
		f.IsShared = *in.IsShared
	}
	return nil
}

func (s *Service) Filters(ctx context.Context, a Actor, workspaceID string) ([]SavedFilter, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	limited, err := s.limitedIn(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var all []SavedFilter
	if err := q.Select(ctx, &all, `SELECT * FROM saved_filters WHERE workspace_id = ? AND (owner_id IN `+oneAgent+` OR is_shared) ORDER BY LOWER(name), id`,
		workspaceID, a.UserID); err != nil {
		return nil, err
	}
	out := []SavedFilter{}
	for _, f := range all {
		if (f.ProjectID == nil && !limited) || (f.ProjectID != nil && slices.Contains(visible, *f.ProjectID)) {
			if a.outsideConfined() {
				f.Query = map[string]string{}
			} else {
				f.Query = fromJSON[map[string]string](f.QueryRaw)
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// FiltersForUse returns saved filters with their queries so the caller can
// apply one to an issue list. Jobs handling text from outside cannot read
// filter queries and receive outside_scope.
func (s *Service) FiltersForUse(ctx context.Context, a Actor, workspaceID string) ([]SavedFilter, error) {
	if a.outsideConfined() {
		return nil, fail(http.StatusForbidden, "outside_scope",
			"This job works on an issue from outside and cannot use saved filters; pass the conditions directly instead.")
	}
	return s.Filters(ctx, a, workspaceID)
}

// filterAccess checks that the caller can keep a filter for this scope. A
// shared one needs write access, and for API keys every change does.
func (s *Service) filterAccess(ctx context.Context, q *store.Q, a Actor, f SavedFilter, shared bool) (level, error) {
	need := canRead
	if shared {
		need = canWrite
	}
	if err := a.mayKeep(); err != nil {
		return none, err
	}
	if f.ProjectID == nil {
		if limited, err := s.limitedIn(ctx, q, a, f.WorkspaceID); err != nil {
			return none, err
		} else if limited {
			return none, errNotFound
		}
		role, err := s.workspaceRole(ctx, q, a, f.WorkspaceID, need)
		return workspaceLevel(role), err
	}
	acc, err := s.project(ctx, q, a, *f.ProjectID, need)
	if err == nil && acc.Project.WorkspaceID != f.WorkspaceID {
		err = errNotFound
	}
	return acc.Level, err
}

// filterChanged tells open browsers. A private filter concerns only its owner.
func (s *Service) filterChanged(ctx context.Context, q *store.Q, a Actor, f SavedFilter, wasShared bool) error {
	e := Event{WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, Kind: "filter.updated"}
	if f.IsShared || wasShared {
		return s.announce(ctx, q, a, e)
	}
	e.ActorID = &a.UserID
	s.publish(q, e.message(), map[string]bool{f.OwnerID: true})
	return nil
}

func (s *Service) CreateFilter(ctx context.Context, a Actor, workspaceID string, in FilterInput) (SavedFilter, error) {
	if a.outsideConfined() {
		return SavedFilter{}, errOutsideScope
	}
	var f SavedFilter
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
			return err
		}
		f = SavedFilter{ID: store.NewID(), WorkspaceID: workspaceID, OwnerID: a.UserID, Query: map[string]string{}, QueryRaw: "{}",
			CreatedAt: store.Now()}
		f.UpdatedAt = f.CreatedAt
		if in.Name == nil {
			return invalid("Name is required")
		}
		if err := in.apply(&f); err != nil {
			return err
		}
		if _, err := s.filterAccess(ctx, q, a, f, f.IsShared); err != nil {
			return err
		}
		if in.Query != nil {
			normalized, err := s.normalizeFilterQuery(ctx, q, a, f.WorkspaceID, f.ProjectID, *in.Query)
			if err != nil {
				return err
			}
			f.Query = normalized
			if f.QueryRaw = toJSON(f.Query); len(f.QueryRaw) > maxFilterQuery {
				return invalid("The filter is too large")
			}
		}
		if err := q.Insert(ctx, "saved_filters", "id, workspace_id, project_id, owner_id, name, query, is_shared, created_at, updated_at",
			f.ID, f.WorkspaceID, f.ProjectID, f.OwnerID, f.Name, f.QueryRaw, f.IsShared, f.CreatedAt, f.UpdatedAt); err != nil {
			return err
		}
		return s.filterChanged(ctx, q, a, f, false)
	})
	return f, err
}

// filterByID loads a filter the caller can see and returns their level in its
// scope.
func (s *Service) filterByID(ctx context.Context, q *store.Q, a Actor, id string) (SavedFilter, level, error) {
	var f SavedFilter
	if err := q.Get(ctx, &f, `SELECT * FROM saved_filters WHERE id = ?`, id); err != nil {
		return f, none, orNotFound(err)
	}
	if own, err := a.owns(ctx, q, &f.OwnerID); err != nil {
		return f, none, err
	} else if !own && !f.IsShared {
		return f, none, errNotFound
	}
	f.Query = fromJSON[map[string]string](f.QueryRaw)
	got, err := s.filterAccess(ctx, q, a, f, false)
	return f, got, err
}

func (s *Service) UpdateFilter(ctx context.Context, a Actor, id string, in FilterInput) (SavedFilter, error) {
	if a.outsideConfined() {
		return SavedFilter{}, errOutsideScope
	}
	var f SavedFilter
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var err error
		if f, _, err = s.filterByID(ctx, q, a, id); err != nil {
			return err
		}
		if own, err := a.owns(ctx, q, &f.OwnerID); err != nil {
			return err
		} else if !own {
			return errForbidden
		}
		before, wasShared := f, f.IsShared
		if err := in.apply(&f); err != nil {
			return err
		}
		if _, err := s.filterAccess(ctx, q, a, f, f.IsShared || wasShared); err != nil {
			return err
		}
		if in.Query != nil {
			normalized, err := s.normalizeFilterQuery(ctx, q, a, f.WorkspaceID, f.ProjectID, *in.Query)
			if err != nil {
				return err
			}
			f.Query = normalized
			if f.QueryRaw = toJSON(f.Query); len(f.QueryRaw) > maxFilterQuery {
				return invalid("The filter is too large")
			}
		}
		f.UpdatedAt = store.Now()
		if err := q.Exec(ctx, `UPDATE saved_filters SET project_id = ?, name = ?, query = ?, is_shared = ?, updated_at = ? WHERE id = ?`,
			f.ProjectID, f.Name, f.QueryRaw, f.IsShared, f.UpdatedAt, id); err != nil {
			return err
		}
		if wasShared && deref(f.ProjectID) != deref(before.ProjectID) {
			// Its new place may be hidden from those who saw it in the old one.
			if err := s.filterChanged(ctx, q, a, before, true); err != nil {
				return err
			}
		}
		return s.filterChanged(ctx, q, a, f, wasShared)
	})
	return f, err
}

func (s *Service) DeleteFilter(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		f, got, err := s.filterByID(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if own, err := a.owns(ctx, q, &f.OwnerID); err != nil {
			return err
		} else if !own {
			if err := a.permits(got, canManage); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `DELETE FROM saved_filters WHERE id = ?`, id); err != nil {
			return err
		}
		return s.filterChanged(ctx, q, a, f, f.IsShared)
	})
}

// Search

type SearchInput struct {
	Q               string `query:"q"`
	ProjectID       string `query:"project_id"`
	PreferProjectID string `query:"prefer_project_id"`
	Kind            string `query:"kind" enum:"issue,page,comment"`
}

type SearchHit struct {
	Kind      string  `db:"kind" json:"kind" enum:"issue,page,comment"`
	ID        string  `db:"id" json:"id"`
	Title     string  `db:"title" json:"title"`
	Key       string  `db:"key" json:"key,omitempty"`
	IssueID   *string `db:"issue_id" json:"issue_id,omitempty"`
	PageID    *string `db:"page_id" json:"page_id,omitempty"`
	ProjectID *string `db:"project_id" json:"project_id,omitempty"`
	StatusID  *string `db:"status_id" json:"status_id,omitempty"`
	// MatchKind and MatchID identify the indexed document whose body gives Passage
	// (which differs from Kind and ID when a comment folds into its issue or page).
	MatchKind string `db:"match_kind" json:"-"`
	MatchID   string `db:"match_id" json:"-"`
	// matchGroups holds the exact/prefix term groups used to mark TitleParts and
	// Passage for tolerant hits. Nil uses prefix matching on the query words.
	matchGroups []searchGroup `db:"-" json:"-"`
	// TitleParts is the title in pieces, when words of the search stand in it.
	TitleParts []TextPart `db:"-" json:"title_parts,omitempty"`
	// Passage is the sentence of the text that was found.
	Passage []TextPart `db:"-" json:"passage,omitempty"`
	// State, Confirmed and ReplacedBy are those of a page. Replaced ones come after all others.
	State      string        `db:"-" json:"state,omitempty" enum:"draft,published"`
	Confirmed  *Confirmation `db:"-" json:"confirmed,omitempty"`
	ReplacedBy *Replacement  `db:"-" json:"replaced_by,omitempty"`
}

type SearchList struct {
	Items []SearchHit `json:"items"`
	Total int         `json:"total"`
	// TotalMore is true when more than 1000 results match ("1000+").
	TotalMore bool `json:"total_more,omitempty"`
	HasMore   bool `json:"has_more"`
}

// TotalText formats Total as a decimal string, or "1000+" when capped.
func (l SearchList) TotalText() string {
	if l.TotalMore {
		return "1000+"
	}
	return strconv.Itoa(l.Total)
}

const (
	maxHits              = 50
	maxPrefixHits        = 10
	searchFastLimit      = 5000
	titleFastLimit       = 6000
	smallProjectDocLimit = 15_000
	searchWalkLimit      = 200
	searchTotalLimit     = 1000
	searchCountScan      = 5000
	tolerantThreshold    = 10
	// In a longer question every word would need a similar one in the same text.
	// That finds next to nothing and is by far the most expensive query. The
	// texts with most of the words follow anyway.
	maxFuzzyWords = 6
)

type searchBatchCounterKey struct{}

func countSearchBatch(ctx context.Context) {
	if n, ok := ctx.Value(searchBatchCounterKey{}).(*int); ok && n != nil {
		*n++
	}
}

type searchCandidate struct {
	SearchHit
	IsReplaced int   `db:"is_replaced"`
	MatchCount int   `db:"match_count"`
	Penalty    int   `db:"-"`
	TitleRank  int   `db:"title_rank"`
	IsDone     int   `db:"is_done"`
	SortAt     int64 `db:"sort_at"`
}

func setSearchTotal(res *SearchList, total int) {
	if total > searchTotalLimit {
		res.Total, res.TotalMore = searchTotalLimit, true
		return
	}
	res.Total, res.TotalMore = total, false
}

func wordHitsSQL(words []string) (string, []any) {
	if len(words) == 0 {
		return "0", nil
	}
	parts := make([]string, len(words))
	args := make([]any, len(words))
	for i, w := range words {
		parts[i] = `CASE WHEN (' ' || d.title || ' ' || d.body || ' ') LIKE ? THEN 1 ELSE 0 END`
		args[i] = "% " + w + "%"
	}
	return "(" + strings.Join(parts, " + ") + ")", args
}

func targetKeyOf(issueID, pageID *string, fallbackKind, fallbackID string) string {
	switch {
	case issueID != nil:
		return "issue:" + *issueID
	case pageID != nil:
		return "page:" + *pageID
	default:
		return fallbackKind + ":" + fallbackID
	}
}

func compareWithinTarget(a, b searchCandidate) int {
	return cmp.Or(
		cmp.Compare(b.MatchCount, a.MatchCount),
		cmp.Compare(a.Penalty, b.Penalty),
		cmp.Compare(a.TitleRank, b.TitleRank),
		cmp.Compare(a.IsDone, b.IsDone),
		cmp.Compare(b.SortAt, a.SortAt),
		cmp.Compare(b.MatchID, a.MatchID),
	)
}

func compareSearchCandidates(a, b searchCandidate) int {
	return cmp.Or(
		cmp.Compare(a.IsReplaced, b.IsReplaced),
		cmp.Compare(b.MatchCount, a.MatchCount),
		cmp.Compare(a.Penalty, b.Penalty),
		cmp.Compare(a.TitleRank, b.TitleRank),
		cmp.Compare(a.IsDone, b.IsDone),
		cmp.Compare(b.SortAt, a.SortAt),
		cmp.Compare(b.ID, a.ID),
	)
}

func dedupCandidates(groups ...[]searchCandidate) []searchCandidate {
	byTarget := make(map[string]searchCandidate)
	for _, g := range groups {
		for _, c := range g {
			k := targetKeyOf(c.IssueID, c.PageID, c.Kind, c.ID)
			if prev, ok := byTarget[k]; !ok || compareWithinTarget(c, prev) < 0 {
				byTarget[k] = c
			}
		}
	}
	out := slices.Collect(maps.Values(byTarget))
	slices.SortFunc(out, compareSearchCandidates)
	return out
}

type targetSet struct {
	issues map[string]struct{}
	pages  map[string]struct{}
}

func newTargetSet() *targetSet {
	return &targetSet{issues: map[string]struct{}{}, pages: map[string]struct{}{}}
}

func (ts *targetSet) add(issueID, pageID *string) {
	if issueID != nil {
		ts.issues[*issueID] = struct{}{}
	} else if pageID != nil {
		ts.pages[*pageID] = struct{}{}
	}
}

func (ts *targetSet) addIssue(id string) { ts.issues[id] = struct{}{} }

func (ts *targetSet) apply(f *filter) {
	if ts == nil {
		return
	}
	if len(ts.issues) > 0 {
		var notIn filter
		notIn.in("d.issue_id", slices.Collect(maps.Keys(ts.issues)))
		f.add("NOT (d.issue_id IS NOT NULL AND "+notIn.String()+")", notIn.args...)
	}
	if len(ts.pages) > 0 {
		var notIn filter
		notIn.in("d.page_id", slices.Collect(maps.Keys(ts.pages)))
		f.add("NOT (d.page_id IS NOT NULL AND "+notIn.String()+")", notIn.args...)
	}
}

func countDistinctTargetsInto(ctx context.Context, q *store.Q, rightJoins, join, match string, matchArg any, userID string, scope filter, limit int, streamFirst bool, seen map[string]struct{}) (int, error) {
	if limit <= 0 {
		return len(seen), nil
	}
	if seen == nil {
		seen = make(map[string]struct{}, min(limit, 256))
	}
	if len(seen) >= limit {
		return len(seen), nil
	}
	baseArgs := slices.Concat([]any{userID, matchArg}, scope.args)
	if streamFirst {
		// On PostgreSQL, asking for 5000 rows pushes the planner toward bitmap
		// intersections on dense single-project queries; a small buffer above
		// limit usually reaches enough distinct targets on the first pass.
		streamLimit := searchCountScan
		if q.Dialect == store.Postgres {
			streamLimit = min(max(limit+limit/10+50, 200), searchCountScan)
		}
		rowsRead := 0
		query := `SELECT d.issue_id, d.page_id FROM search_documents d ` + rightJoins + ` ` + join + `
			WHERE ` + match + ` AND (` + scope.String() + `) LIMIT ?`
		err := q.ScanRows(ctx, query, func(scan func(dest ...any) error) (bool, error) {
			rowsRead++
			var issueID, pageID *string
			if err := scan(&issueID, &pageID); err != nil {
				return false, err
			}
			if issueID != nil {
				seen["i:"+*issueID] = struct{}{}
			} else if pageID != nil {
				seen["p:"+*pageID] = struct{}{}
			}
			return len(seen) < limit, nil
		}, append(slices.Clone(baseArgs), streamLimit)...)
		if err != nil {
			return 0, err
		}
		if len(seen) >= limit || rowsRead < streamLimit {
			return len(seen), nil
		}
	}
	var pairs []struct {
		IssueID *string `db:"issue_id"`
		PageID  *string `db:"page_id"`
	}
	query := `SELECT d.issue_id, d.page_id FROM search_documents d ` + rightJoins + ` ` + join + `
		WHERE ` + match + ` AND (` + scope.String() + `)
		GROUP BY d.issue_id, d.page_id
		LIMIT ?`
	if err := q.Select(ctx, &pairs, query, append(slices.Clone(baseArgs), limit)...); err != nil {
		return 0, err
	}
	for _, p := range pairs {
		if p.IssueID != nil {
			seen["i:"+*p.IssueID] = struct{}{}
		} else if p.PageID != nil {
			seen["p:"+*p.PageID] = struct{}{}
		}
	}
	return len(seen), nil
}

// draftVisible hides drafts of pages pg from people who cannot edit the wiki.
const draftVisible = `pg.state = 'published' OR ` + levelSQL + ` >= 2`

// Search finds issues, pages and comments the caller can read, by the words
// they start with. Issues whose key or number matches come first, followed by
// up to 10 issues whose number begins with the digits. With project_id alone,
// only that project and its wiki are searched; prefer_project_id puts that
// project first and includes other readable non-archived projects for numbers
// and keys while keeping text hits limited to project_id.
func (s *Service) Search(ctx context.Context, a Actor, workspaceID string, in SearchInput) ([]SearchHit, error) {
	list, err := s.searchPage(ctx, a, workspaceID, in, maxHits, 0, false)
	return list.Items, err
}

// SearchPage is Search with limit, offset and Total. HasMore is true when another hit follows.
func (s *Service) SearchPage(ctx context.Context, a Actor, workspaceID string, in SearchInput, limit, offset int) (SearchList, error) {
	return s.searchPage(ctx, a, workspaceID, in, limit, offset, true)
}

func (s *Service) searchByNumber(ctx context.Context, q *store.Q, a Actor, workspaceID string, visible, readable []string, preferProjectID, raw string) ([]SearchHit, error) {
	project, number, ok := parseSearchKey(raw)
	if !ok || len(visible) == 0 {
		return nil, nil
	}
	matchProjects := visible
	if project != "" {
		// Resolve a typed key across all projects the caller may read (including
		// archived ones) so former keys of moved issues still work; visible still
		// restricts which project the returned issue lives in now.
		var current, former filter
		current.in("id", readable)
		current.add("key = ?", project)
		former.in("project_id", readable)
		former.add("workspace_id = ? AND key = ?", workspaceID, project)
		matchProjects = nil
		if err := q.Select(ctx, &matchProjects, `SELECT id FROM projects WHERE `+current.String()+`
			UNION SELECT project_id FROM project_keys WHERE `+former.String(), append(current.args, former.args...)...); err != nil {
			return nil, err
		}
		if len(matchProjects) == 0 {
			return nil, nil
		}
	}
	exact, err := s.issuesMatchingRanges(ctx, q, a, visible, matchProjects, preferProjectID, [][2]int64{{number, number}}, nil, 0)
	if err != nil {
		return nil, err
	}
	exclude := make([]string, len(exact))
	for i, h := range exact {
		exclude[i] = h.ID
	}
	var prefix []SearchHit
	if ranges := numberPrefixRanges(number); len(ranges) > 0 {
		prefix, err = s.issuesMatchingRanges(ctx, q, a, visible, matchProjects, preferProjectID, ranges, exclude, maxPrefixHits)
		if err != nil {
			return nil, err
		}
	}
	return append(exact, prefix...), nil
}

func (s *Service) issuesMatchingRanges(ctx context.Context, q *store.Q, a Actor, visible, matchProjects []string, preferProjectID string, ranges [][2]int64, exclude []string, cap int) ([]SearchHit, error) {
	addRangeCond := func(f *filter) {
		if len(ranges) == 1 && ranges[0][0] == ranges[0][1] {
			f.add("number = ?", ranges[0][0])
			return
		}
		parts := make([]string, len(ranges))
		args := make([]any, 0, len(ranges)*2)
		for i, r := range ranges {
			parts[i] = "(number >= ? AND number <= ?)"
			args = append(args, r[0], r[1])
		}
		f.add(strings.Join(parts, " OR "), args...)
	}
	var m1, m2 filter
	m1.in("project_id", matchProjects)
	addRangeCond(&m1)
	m2.in("project_id", matchProjects)
	addRangeCond(&m2)

	var outer filter
	outer.add("i.deleted_at IS NULL")
	outer.in("i.project_id", visible)
	if err := s.outsideIssueFilter(ctx, q, a, &outer, "i.id"); err != nil {
		return nil, err
	}
	if len(exclude) > 0 {
		var notIn filter
		notIn.in("i.id", exclude)
		outer.add("NOT ("+notIn.String()+")", notIn.args...)
	}
	args := slices.Concat(m1.args, m2.args, outer.args)
	order := "m.former, i.created_at DESC, i.id DESC"
	if preferProjectID != "" {
		order = "m.former, CASE WHEN i.project_id = ? THEN 0 ELSE 1 END, i.created_at DESC, i.id DESC"
		args = append(args, preferProjectID)
	}
	limitSQL := ""
	if cap > 0 {
		limitSQL = " LIMIT ?"
		args = append(args, cap)
	}
	var hits []SearchHit
	if err := q.Select(ctx, &hits, `SELECT i.id, i.title,
		p.key || '-' || i.number AS key, i.id AS issue_id, i.project_id, i.status_id
		FROM issues i
		JOIN projects p ON p.id = i.project_id
		JOIN (
			SELECT id, MIN(former) AS former FROM (
				SELECT id, 0 AS former FROM issues WHERE `+m1.String()+`
				UNION ALL
				SELECT issue_id AS id, 1 AS former FROM issue_keys WHERE `+m2.String()+`
			) matched
			GROUP BY id
		) m ON m.id = i.id
		WHERE `+outer.String()+`
		ORDER BY `+order+limitSQL, args...); err != nil {
		return nil, err
	}
	for i := range hits {
		hits[i].Kind = "issue"
	}
	return hits, nil
}

func (s *Service) searchPage(ctx context.Context, a Actor, workspaceID string, in SearchInput, limit, offset int, wantTotal bool) (SearchList, error) {
	if limit <= 0 {
		limit = maxHits
	}
	limit, offset = min(limit, 200), max(offset, 0)
	res := SearchList{Items: []SearchHit{}}
	err := s.DB.ReadTx(ctx, func(q *store.Q) error {
		if err := q.ForceCustomPlan(ctx); err != nil {
			return err
		}
		return s.searchPageInTx(ctx, q, a, workspaceID, in, limit, offset, wantTotal, &res)
	})
	return res, err
}

func (s *Service) searchPageInTx(ctx context.Context, q *store.Q, a Actor, workspaceID string, in SearchInput, limit, offset int, wantTotal bool, res *SearchList) error {
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return err
	}
	isLimited, err := s.limitedIn(ctx, q, a, workspaceID)
	if err != nil {
		return err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return err
	}
	if in.ProjectID != "" && !slices.Contains(visible, in.ProjectID) {
		return errNotFound
	}
	if in.PreferProjectID != "" && !slices.Contains(visible, in.PreferProjectID) {
		return errNotFound
	}
	var archived []string
	if in.ProjectID == "" || in.PreferProjectID != "" {
		if err := q.Select(ctx, &archived, `SELECT id FROM projects WHERE workspace_id = ? AND archived_at IS NOT NULL`, workspaceID); err != nil {
			return err
		}
	}
	var projects int
	if err := q.Get(ctx, &projects, `SELECT COUNT(*) FROM projects WHERE workspace_id = ?`, workspaceID); err != nil {
		return err
	}
	nonArchived := slices.DeleteFunc(slices.Clone(visible), func(id string) bool { return slices.Contains(archived, id) })
	textVisible := nonArchived
	if in.ProjectID != "" {
		textVisible = []string{in.ProjectID}
	}
	keyVisible := textVisible
	if in.PreferProjectID != "" {
		keyVisible = nonArchived
		if in.ProjectID != "" && !slices.Contains(keyVisible, in.ProjectID) {
			keyVisible = append(keyVisible, in.ProjectID)
		}
	}

	var keyHits []SearchHit
	var keyIDs []string
	_, _, isKeyQuery := parseSearchKey(in.Q)
	if in.Kind == "" || in.Kind == "issue" {
		keyHits, err = s.searchByNumber(ctx, q, a, workspaceID, keyVisible, visible, in.PreferProjectID, in.Q)
		if err != nil {
			return err
		}
		if len(keyHits) > 0 {
			keyIDs = make([]string, len(keyHits))
			for i, h := range keyHits {
				keyIDs[i] = h.ID
			}
		}
	}

	out := []SearchHit{}
	if offset < len(keyHits) {
		out = append(out, keyHits[offset:min(len(keyHits), offset+limit)]...)
	}
	byKey := len(out)
	keyMore := offset+byKey < len(keyHits)

	words := store.SearchWords(in.Q)
	if len(words) == 0 {
		res.Items = out
		setSearchTotal(res, len(keyHits))
		res.HasMore = keyMore
		return nil
	}

	// Placing rightJoins before join keeps the placeholder order identical on
	// SQLite (match in WHERE) and PostgreSQL (tsquery in CROSS JOIN).
	// On PostgreSQL, LATERAL (... OFFSET 0) keeps the planner from building a
	// hash join over all pages or collapsing the OR rights filter estimate by
	// ~36x and abandoning the (project_id, sort_at DESC) index scan.
	rightJoins := `LEFT JOIN issues i ON i.id = d.issue_id
		LEFT JOIN pages pg ON pg.id = d.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN projects p ON p.id = sp.project_id
		LEFT JOIN workspace_members wm ON wm.workspace_id = sp.workspace_id AND wm.user_id = ?`
	pageProjCol := "sp.project_id"
	if q.Dialect == store.Postgres {
		rightJoins = `LEFT JOIN LATERAL (SELECT i.id, i.title, i.number, i.project_id, i.status_id, i.deleted_at FROM issues i WHERE i.id = d.issue_id OFFSET 0) i ON true
		LEFT JOIN LATERAL (SELECT pg.id, pg.title, pg.state, pg.replaced_by, pg.deleted_at, sp.project_id, sp.workspace_id
			FROM pages pg LEFT JOIN spaces sp ON sp.id = pg.space_id WHERE pg.id = d.page_id OFFSET 0) pg ON true
		LEFT JOIN LATERAL (SELECT p.id, p.visibility FROM projects p WHERE p.id = pg.project_id OFFSET 0) p ON true
		LEFT JOIN LATERAL (SELECT wm.workspace_id, wm.user_id, wm.role, wm.limited FROM workspace_members wm WHERE wm.workspace_id = pg.workspace_id AND wm.user_id = ? OFFSET 0) wm ON true`
		pageProjCol = "pg.project_id"
	}
	candidateJoins := rightJoins + `
		LEFT JOIN statuses st ON st.id = i.status_id
		LEFT JOIN projects ip ON ip.id = i.project_id`

	var kindCond string
	switch in.Kind {
	case "issue":
		kindCond = "d.issue_id IS NOT NULL"
	case "page":
		kindCond = "d.page_id IS NOT NULL"
	case "comment":
		kindCond = "d.kind = 'comment'"
	}
	kindExpr := `CASE WHEN d.issue_id IS NOT NULL THEN 'issue' ELSE 'page' END AS kind, COALESCE(d.issue_id, d.page_id) AS id`
	if in.Kind == "comment" {
		kindExpr = `d.kind AS kind, d.id AS id`
	}

	exec := searchExec{
		s:            s,
		a:            a,
		workspaceID:  workspaceID,
		in:           in,
		textVisible:  textVisible,
		visibleCount: len(visible),
		projects:     projects,
		kindCond:     kindCond,
		kindExpr:     kindExpr,
		rightJoins:   rightJoins,
		candJoins:    candidateJoins,
		pageProjCol:  pageProjCol,
		isLimited:    isLimited,
	}
	if q.Dialect == store.Postgres {
		singleProject := in.ProjectID
		if singleProject == "" && isLimited && len(textVisible) == 1 {
			singleProject = textVisible[0]
		}
		if singleProject != "" {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM (SELECT 1 FROM search_documents WHERE project_id = ? LIMIT ?) p`, singleProject, smallProjectDocLimit+1); err != nil {
				return err
			}
			exec.smallProject = n <= smallProjectDocLimit
		}
	}

	excluded := newTargetSet()
	if in.Kind != "comment" {
		for _, id := range keyIDs {
			excluded.addIssue(id)
		}
	}

	exactGroups := prefixGroups(words)
	exactTerms := groupsToStoreTerms(exactGroups)
	sqlOffset, want := max(offset-len(keyHits), 0), limit-byKey
	exactNeed := searchTotalLimit + 1 - len(keyHits)
	exactCountNeed := exactNeed
	if !wantTotal {
		exactCountNeed = max(tolerantThreshold-len(keyHits), 0)
	}

	exactBatch, err := exec.runBatch(ctx, q, exactTerms, exactTerms, nil, excluded, sqlOffset, want, false, exactCountNeed, wantTotal || (!isKeyQuery && len(keyHits) < tolerantThreshold))
	if err != nil {
		return err
	}

	// Determine whether exact results already reach the tolerant threshold.
	// Key and number queries (such as "NOVA-213") never fall back to tolerant
	// prefix/typo/OR matching, which would split the key into unrelated terms.
	skipTolerant := isKeyQuery ||
		len(keyHits) >= tolerantThreshold ||
		(exactBatch.counted && len(keyHits)+exactBatch.total >= tolerantThreshold) ||
		(!exactBatch.counted && len(keyHits)+sqlOffset+len(exactBatch.hits) >= tolerantThreshold)

	if skipTolerant {
		if keyMore {
			res.HasMore = true
		} else {
			res.HasMore = exactBatch.hasMore
			for _, c := range exactBatch.hits {
				out = append(out, c.SearchHit)
			}
		}
		if wantTotal {
			if exactBatch.counted {
				setSearchTotal(res, len(keyHits)+exactBatch.total)
			} else {
				n, err := exec.countBatch(ctx, q, exactTerms, excluded, exactNeed, !exactBatch.fastPath, nil)
				if err != nil {
					return err
				}
				setSearchTotal(res, len(keyHits)+n)
			}
		}
		if err := s.showStates(ctx, q, a, out[byKey:]); err != nil {
			return err
		}
		if err := showFound(ctx, q, out[byKey:], words); err != nil {
			return err
		}
		res.Items = out
		return nil
	}

	// Fewer than 10 exact results exist: collect all exact targets so tolerant
	// results never repeat one, then append tolerant tiers strictly below them.
	if !exactBatch.counted {
		n, err := exec.countBatch(ctx, q, exactTerms, excluded, max(exactNeed, tolerantThreshold-len(keyHits)), !exactBatch.fastPath, nil)
		if err != nil {
			return err
		}
		exactBatch.total, exactBatch.counted = n, true
	}
	exactCount := len(keyHits) + exactBatch.total
	if exactBatch.total > 0 {
		if sqlOffset == 0 && len(exactBatch.hits) == exactBatch.total {
			for _, c := range exactBatch.hits {
				excluded.add(c.IssueID, c.PageID)
			}
		} else {
			targets, err := exec.fetchTargets(ctx, q, exactTerms, excluded, tolerantThreshold)
			if err != nil {
				return err
			}
			for _, t := range targets {
				excluded.add(t.IssueID, t.PageID)
			}
		}
	}

	if !keyMore {
		for _, c := range exactBatch.hits {
			out = append(out, c.SearchHit)
		}
	}
	pageHasMore := keyMore
	if !keyMore {
		pageHasMore = exactBatch.hasMore
	}
	tolOffset := max(offset-exactCount, 0)
	tolWant := limit - len(out)
	totalSoFar := exactCount
	candidatesSoFar := exactCount

	snap, err := q.SyncSearchWords(ctx)
	if err != nil {
		return err
	}
	tiers := buildTolerantTiers(words, snap)
	for _, tier := range tiers {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !wantTotal && tolWant == 0 && pageHasMore {
			break
		}
		if totalSoFar > searchTotalLimit && candidatesSoFar >= searchWalkLimit {
			break
		}
		need := searchTotalLimit + 1 - totalSoFar
		tr, err := exec.runTolerantTier(ctx, q, tier, words, excluded, tolOffset, tolWant, need, wantTotal || totalSoFar <= searchTotalLimit)
		if err != nil {
			return err
		}
		if len(tr.pageHits) > 0 {
			out = append(out, tr.pageHits...)
			tolWant -= len(tr.pageHits)
			tolOffset = 0
		} else {
			tolOffset = max(tolOffset-tr.available, 0)
		}
		if tr.hasMore {
			pageHasMore = true
		}
		candidatesSoFar += tr.available
		totalSoFar += tr.total
		if tr.walkFull && totalSoFar > searchTotalLimit {
			candidatesSoFar = max(candidatesSoFar, searchWalkLimit)
		}
		for _, t := range tr.excludeTargets {
			excluded.add(t.IssueID, t.PageID)
		}
	}

	res.HasMore = pageHasMore
	if wantTotal {
		setSearchTotal(res, totalSoFar)
	}
	if err := s.showStates(ctx, q, a, out[byKey:]); err != nil {
		return err
	}
	if err := showFound(ctx, q, out[byKey:], words); err != nil {
		return err
	}
	res.Items = out
	return nil
}

type targetPair struct {
	IssueID *string `db:"issue_id"`
	PageID  *string `db:"page_id"`
}

type searchExec struct {
	s            *Service
	a            Actor
	workspaceID  string
	in           SearchInput
	textVisible  []string
	visibleCount int
	projects     int
	kindCond     string
	kindExpr     string
	rightJoins   string
	candJoins    string
	pageProjCol  string
	isLimited    bool
	smallProject bool
}

type probeDoc struct {
	Kind    string  `db:"kind"`
	ID      string  `db:"id"`
	IssueID *string `db:"issue_id"`
	PageID  *string `db:"page_id"`
	SortAt  int64   `db:"sort_at"`
}

func docKeysFilter(docs []probeDoc) filter {
	var issues, pages, comments []string
	for _, d := range docs {
		switch d.Kind {
		case "issue":
			issues = append(issues, d.ID)
		case "page":
			pages = append(pages, d.ID)
		case "comment":
			comments = append(comments, d.ID)
		}
	}
	// Always emit all three kinds with array parameters so the SQL text stays
	// constant and does not churn pg_prepared_statements / the statement cache.
	return filter{
		parts: []string{`((d.kind = 'issue' AND d.id = ANY(?::text[])) OR (d.kind = 'page' AND d.id = ANY(?::text[])) OR (d.kind = 'comment' AND d.id = ANY(?::text[])))`},
		args:  []any{pgTextArray(issues), pgTextArray(pages), pgTextArray(comments)},
	}
}

func pgTextArray(values []string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		for j := range len(v) {
			c := v[j]
			if c == '\\' || c == '"' {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func (e searchExec) countProbeTargets(ctx context.Context, q *store.Q, docs []probeDoc, scope filter, limit int) (int, error) {
	if limit <= 0 || len(docs) == 0 {
		return 0, nil
	}
	unique := make([]probeDoc, 0, min(len(docs), limit+150))
	seen := make(map[string]struct{}, min(len(docs), limit+150))
	for _, d := range docs {
		var key string
		if d.IssueID != nil {
			key = "i:" + *d.IssueID
		} else if d.PageID != nil {
			key = "p:" + *d.PageID
		} else {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, d)
	}
	readable := 0
	for off := 0; off < len(unique) && readable < limit; {
		batch := min(max(limit-readable+150, 200), len(unique)-off)
		pk := docKeysFilter(unique[off : off+batch])
		off += batch
		var pairs []targetPair
		args := slices.Concat([]any{e.a.UserID}, pk.args, scope.args)
		if err := q.Select(ctx, &pairs, `SELECT d.issue_id, d.page_id
			FROM search_documents d `+e.rightJoins+`
			WHERE `+pk.String()+` AND (`+scope.String()+`)`, args...); err != nil {
			return 0, err
		}
		readable += len(pairs)
	}
	return min(readable, limit), nil
}

func (e searchExec) pickTopCandidates(ctx context.Context, q *store.Q, docs []probeDoc, selectCols string, selectArgs []any, scope filter, want int) ([]searchCandidate, bool, error) {
	if want <= 0 || len(docs) == 0 {
		return nil, true, nil
	}
	out := make([]searchCandidate, 0, min(want, len(docs)))
	chunk := max(want+50, 250)
	for off := 0; off < len(docs) && len(out) < want; {
		end := min(off+chunk, len(docs))
		pk := docKeysFilter(docs[off:end])
		off = end
		chunk = min(chunk*2, 2000)
		var rows []searchCandidate
		args := slices.Concat(selectArgs, []any{e.a.UserID}, pk.args, scope.args)
		if err := q.Select(ctx, &rows, `SELECT `+selectCols+`
			FROM search_documents d `+e.candJoins+`
			WHERE `+pk.String()+` AND (`+scope.String()+`)
			ORDER BY d.sort_at DESC, d.id DESC`, args...); err != nil {
			return nil, false, err
		}
		need := want - len(out)
		if len(rows) > need {
			rows = rows[:need]
		}
		out = append(out, rows...)
	}
	return out, len(out) == want, nil
}

func (e searchExec) buildScope(ctx context.Context, q *store.Q, excluded *targetSet, includeRights bool) (filter, error) {
	var f filter
	f.add("d.workspace_id = ?", e.workspaceID)
	if e.in.ProjectID != "" {
		// Lets PostgreSQL use (project_id, sort_at DESC); i.project_id and
		// sp.project_id below remain the authoritative rights check.
		f.add("d.project_id = ?", e.in.ProjectID)
	}
	if e.kindCond != "" {
		f.add(e.kindCond)
	}
	excluded.apply(&f)
	if e.in.ProjectID == "" && e.isLimited {
		f.in("d.project_id", e.textVisible)
	} else if e.in.ProjectID == "" && e.visibleCount < e.projects {
		// Without this the walk reads the documents of all projects to find
		// those of the few that the caller sees. Who sees all is better off
		// without it: PostgreSQL would join two indexes for nothing.
		var few filter
		few.in("d.project_id", e.textVisible)
		f.add("d.project_id IS NULL OR "+few.String(), few.args...)
	}
	if !includeRights {
		return f, nil
	}
	// The project is read from the issue or page itself, which may have moved
	// since it was indexed.
	var issues filter
	issues.in("i.project_id", e.textVisible)
	if err := e.s.outsideIssueFilter(ctx, q, e.a, &issues, "i.id"); err != nil {
		return filter{}, err
	}
	var pages filter
	pages.add("pg.deleted_at IS NULL")
	pages.add(pageVisible)
	if e.in.ProjectID != "" || e.isLimited {
		pages.in(e.pageProjCol, e.textVisible)
	} else {
		var shared filter
		shared.in(e.pageProjCol, e.textVisible)
		pages.add(e.pageProjCol+" IS NULL OR "+shared.String(), shared.args...)
	}
	if err := e.s.outsidePageFilter(ctx, q, e.a, &pages, "pg.id"); err != nil {
		return filter{}, err
	}
	f.add("((i.id IS NOT NULL AND i.deleted_at IS NULL AND "+issues.String()+") OR (pg.id IS NOT NULL AND "+pages.String()+"))",
		append(issues.args, pages.args...)...)
	return f, nil
}

type batchResult struct {
	fastPath  bool
	walkFull  bool
	truncated bool
	hits      []searchCandidate
	all       []searchCandidate
	hasMore   bool
	total     int
	counted   bool
}

func (e searchExec) runBatch(ctx context.Context, q *store.Q, matchGroups [][]store.SearchTerm, rankGroups [][]store.SearchTerm, orWords []string, excluded *targetSet, sqlOffset, want int, collectAll bool, countNeed int, wantCount bool) (batchResult, error) {
	countSearchBatch(ctx)
	var out batchResult
	join, match, arg, ok := q.MatchTermsClause(matchGroups)
	if !ok {
		return out, nil
	}
	probeScope, err := e.buildScope(ctx, q, excluded, false)
	if err != nil {
		return out, err
	}
	titleExpr, titleArgs := q.TitleRankExpr(rankGroups)
	matchCountExpr, matchCountArgs := wordHitsSQL(orWords)
	selectCols := e.kindExpr + `,
		COALESCE(i.title, pg.title) AS title,
		COALESCE(ip.key || '-' || i.number, '') AS key,
		d.issue_id, d.page_id,
		COALESCE(i.project_id, ` + e.pageProjCol + `) AS project_id,
		i.status_id,
		d.kind AS match_kind, d.id AS match_id,
		CASE WHEN pg.replaced_by IS NOT NULL AND ` + replacedSQL + ` THEN 1 ELSE 0 END AS is_replaced,
		` + matchCountExpr + ` AS match_count,
		` + titleExpr + ` AS title_rank,
		CASE WHEN i.id IS NOT NULL AND st.category = 'done' THEN 1 ELSE 0 END AS is_done,
		d.sort_at AS sort_at`
	selectArgs := slices.Concat(matchCountArgs, titleArgs)

	// Decide between ranking all matches and walking newest+titles without
	// evaluating caller rights, since nobody sees this probe count.
	// On PostgreSQL, return the probed keys so fast-path ranking and counting
	// reuse them without scanning the GIN index again.
	var probeRows []probeDoc
	probeCount := 0
	if q.Dialect == store.Postgres {
		probeMatch, probeOrder := match, ""
		if e.smallProject {
			// Scanning a small project's date index avoids building a workspace-wide
			// GIN bitmap just to intersect it with a few thousand rows.
			probeMatch = "COALESCE(" + match + ", false)"
			probeOrder = " ORDER BY d.sort_at DESC"
		}
		if err := q.Select(ctx, &probeRows, `SELECT d.kind, d.id, d.issue_id, d.page_id, d.sort_at
			FROM search_documents d `+join+`
			WHERE `+probeMatch+` AND (`+probeScope.String()+`)`+probeOrder+`
			LIMIT ?`, slices.Concat([]any{arg}, probeScope.args, []any{searchFastLimit + 1})...); err != nil {
			return out, err
		}
		probeCount = len(probeRows)
	} else {
		if err := q.Get(ctx, &probeCount, `SELECT COUNT(*) FROM (
			SELECT 1 FROM search_documents d `+join+`
			WHERE `+match+` AND (`+probeScope.String()+`)
			LIMIT ?
		) probe`, slices.Concat([]any{arg}, probeScope.args, []any{searchFastLimit + 1})...); err != nil {
			return out, err
		}
	}
	out.fastPath = probeCount <= searchFastLimit
	if probeCount == 0 {
		out.counted = true
		return out, nil
	}

	scope, err := e.buildScope(ctx, q, excluded, true)
	if err != nil {
		return out, err
	}

	if out.fastPath {
		matchJoin, matchWhere, matchWhereArgs := join, match, []any{arg}
		if q.Dialect == store.Postgres {
			pk := docKeysFilter(probeRows)
			matchJoin, matchWhere, matchWhereArgs = "", pk.String(), pk.args
		}
		if collectAll {
			fetchLimit := max(countNeed, searchWalkLimit)
			var rows []searchCandidate
			query := `WITH matched AS (
				SELECT ` + selectCols + `,
					ROW_NUMBER() OVER (
						PARTITION BY d.issue_id, d.page_id
						ORDER BY ` + matchCountExpr + ` DESC, ` + titleExpr + `, CASE WHEN i.id IS NOT NULL AND st.category = 'done' THEN 1 ELSE 0 END, d.sort_at DESC, d.id DESC
					) AS rn
				FROM search_documents d ` + e.candJoins + ` ` + matchJoin + `
				WHERE ` + matchWhere + ` AND (` + scope.String() + `)
			)
			SELECT kind, id, title, key, issue_id, page_id, project_id, status_id, match_kind, match_id, is_replaced, match_count, title_rank, is_done, sort_at
			FROM matched
			WHERE rn = 1
			ORDER BY is_replaced, match_count DESC, title_rank, is_done, sort_at DESC, id DESC
			LIMIT ?`
			args := slices.Concat(selectArgs, selectArgs, []any{e.a.UserID}, matchWhereArgs, scope.args, []any{fetchLimit + 1})
			if err := q.Select(ctx, &rows, query, args...); err != nil {
				return out, err
			}
			if len(rows) > fetchLimit {
				out.truncated = true
				rows = rows[:fetchLimit]
			}
			out.all = rows
			if !out.truncated {
				out.total, out.counted = len(rows), true
			}
			return out, nil
		}
		if want > 0 {
			var rows []searchCandidate
			query := `WITH matched AS (
				SELECT ` + selectCols + `,
					ROW_NUMBER() OVER (
						PARTITION BY d.issue_id, d.page_id
						ORDER BY ` + matchCountExpr + ` DESC, ` + titleExpr + `, CASE WHEN i.id IS NOT NULL AND st.category = 'done' THEN 1 ELSE 0 END, d.sort_at DESC, d.id DESC
					) AS rn
				FROM search_documents d ` + e.candJoins + ` ` + matchJoin + `
				WHERE ` + matchWhere + ` AND (` + scope.String() + `)
			)
			SELECT kind, id, title, key, issue_id, page_id, project_id, status_id, match_kind, match_id, is_replaced, match_count, title_rank, is_done, sort_at
			FROM matched
			WHERE rn = 1
			ORDER BY is_replaced, match_count DESC, title_rank, is_done, sort_at DESC, id DESC
			LIMIT ? OFFSET ?`
			args := slices.Concat(selectArgs, selectArgs, []any{e.a.UserID}, matchWhereArgs, scope.args, []any{want + 1, sqlOffset})
			if err := q.Select(ctx, &rows, query, args...); err != nil {
				return out, err
			}
			if len(rows) > want {
				out.hasMore, rows = true, rows[:want]
			}
			out.hits = rows
			if !out.hasMore && (sqlOffset == 0 || len(rows) > 0) {
				out.total, out.counted = sqlOffset+len(rows), true
			}
		}
		if !out.counted && wantCount && countNeed > 0 {
			var n int
			if q.Dialect == store.Postgres {
				n, err = e.countProbeTargets(ctx, q, probeRows, scope, countNeed)
			} else {
				n, err = countDistinctTargetsInto(ctx, q, e.rightJoins, join, match, arg, e.a.UserID, scope, countNeed, false, nil)
			}
			if err != nil {
				return out, err
			}
			out.total, out.counted = n, true
			if want == 0 && n > sqlOffset {
				out.hasMore = true
			}
		}
		return out, nil
	}

	// Walk search_fts.rowid DESC on SQLite so FTS5 scans backward without a
	// temp B-tree, and d.sort_at DESC alone on PostgreSQL so the index stops
	// early without sorting all matches; dedupCandidates breaks ties in Go.
	walkOrder := `d.sort_at DESC`
	if q.Dialect == store.SQLite {
		walkOrder = `search_fts.rowid DESC`
	}
	var newest []searchCandidate
	haveNewest := false
	if q.Dialect == store.Postgres && e.smallProject {
		var full bool
		newest, full, err = e.pickTopCandidates(ctx, q, probeRows, selectCols, selectArgs, scope, searchWalkLimit)
		if err != nil {
			return out, err
		}
		if full {
			out.walkFull, haveNewest = true, true
		}
	}
	if !haveNewest {
		newestQuery := `SELECT ` + selectCols + `
			FROM search_documents d ` + e.candJoins + ` ` + join + `
			WHERE ` + match + ` AND (` + scope.String() + `)
			ORDER BY ` + walkOrder + `
			LIMIT ?`
		newestArgs := slices.Concat(selectArgs, []any{e.a.UserID, arg}, scope.args, []any{searchWalkLimit})
		if err := q.Select(ctx, &newest, newestQuery, newestArgs...); err != nil {
			return out, err
		}
		out.walkFull = len(newest) == searchWalkLimit
	}

	var titled []searchCandidate
	if e.in.Kind != "comment" {
		if tJoin, tMatch, tArgs, tOK := q.TitleTermsClause(matchGroups); tOK {
			titleOrder := walkOrder
			haveTitled := false
			if q.Dialect == store.Postgres {
				// PostgreSQL guesses that every beginning of a word stands in 2 of
				// 100 titles and walks along the date. For a rare word that reads
				// hundreds of thousands of documents. Returning the probed keys up to
				// titleFastLimit avoids re-scanning the title index when few match.
				tProbeMatch, tProbeOrder := tMatch, ""
				if e.smallProject {
					tProbeMatch = "COALESCE((" + tMatch + "), false)"
					tProbeOrder = " ORDER BY d.sort_at DESC"
				}
				var titleRows []probeDoc
				if err := q.Select(ctx, &titleRows, `SELECT d.kind, d.id, d.issue_id, d.page_id, d.sort_at
					FROM search_documents d `+tJoin+`
					WHERE `+tProbeMatch+` AND d.kind <> 'comment' AND (`+probeScope.String()+`)`+tProbeOrder+`
					LIMIT ?`, slices.Concat(tArgs, probeScope.args, []any{titleFastLimit + 1})...); err != nil {
					return out, err
				}
				if len(titleRows) <= titleFastLimit {
					if !e.smallProject {
						slices.SortFunc(titleRows, func(a, b probeDoc) int {
							return cmp.Or(cmp.Compare(b.SortAt, a.SortAt), cmp.Compare(b.ID, a.ID))
						})
					}
					titled, _, err = e.pickTopCandidates(ctx, q, titleRows, selectCols, selectArgs, scope, searchWalkLimit)
					if err != nil {
						return out, err
					}
					haveTitled = true
				}
			}
			if !haveTitled {
				titleQuery := `SELECT ` + selectCols + `
					FROM search_documents d ` + e.candJoins + ` ` + tJoin + `
					WHERE ` + tMatch + ` AND d.kind <> 'comment' AND (` + scope.String() + `)
					ORDER BY ` + titleOrder + `
					LIMIT ?`
				titledArgs := slices.Concat(selectArgs, []any{e.a.UserID}, tArgs, scope.args, []any{searchWalkLimit})
				if err := q.Select(ctx, &titled, titleQuery, titledArgs...); err != nil {
					return out, err
				}
			}
		}
	}
	out.all = dedupCandidates(newest, titled)
	if sqlOffset < len(out.all) {
		end := min(len(out.all), sqlOffset+want)
		out.hits = out.all[sqlOffset:end]
		out.hasMore = end < len(out.all)
	}
	if !out.walkFull {
		out.total, out.counted = len(out.all), true
	} else if wantCount && countNeed > 0 {
		if len(out.all) >= countNeed {
			out.total, out.counted = countNeed, true
		} else {
			n := 0
			if q.Dialect == store.Postgres {
				if n, err = e.countProbeTargets(ctx, q, probeRows, scope, countNeed); err != nil {
					return out, err
				}
			}
			if n < countNeed {
				n, err = countDistinctTargetsInto(ctx, q, e.rightJoins, join, match, arg, e.a.UserID, scope, countNeed, true, nil)
				if err != nil {
					return out, err
				}
			}
			out.total, out.counted = n, true
		}
	}
	return out, nil
}

func (e searchExec) countBatch(ctx context.Context, q *store.Q, matchGroups [][]store.SearchTerm, excluded *targetSet, limit int, streamFirst bool, seen map[string]struct{}) (int, error) {
	join, match, arg, ok := q.MatchTermsClause(matchGroups)
	if !ok {
		return len(seen), nil
	}
	scope, err := e.buildScope(ctx, q, excluded, true)
	if err != nil {
		return 0, err
	}
	return countDistinctTargetsInto(ctx, q, e.rightJoins, join, match, arg, e.a.UserID, scope, limit, streamFirst, seen)
}

func (e searchExec) fetchTargets(ctx context.Context, q *store.Q, matchGroups [][]store.SearchTerm, excluded *targetSet, limit int) ([]targetPair, error) {
	join, match, arg, ok := q.MatchTermsClause(matchGroups)
	if !ok || limit <= 0 {
		return nil, nil
	}
	scope, err := e.buildScope(ctx, q, excluded, true)
	if err != nil {
		return nil, err
	}
	var pairs []targetPair
	args := slices.Concat([]any{e.a.UserID, arg}, scope.args, []any{limit})
	if err := q.Select(ctx, &pairs, `SELECT d.issue_id, d.page_id
		FROM search_documents d `+e.rightJoins+` `+join+`
		WHERE `+match+` AND (`+scope.String()+`)
		GROUP BY d.issue_id, d.page_id
		LIMIT ?`, args...); err != nil {
		return nil, err
	}
	return pairs, nil
}

type tolerantTier struct {
	matchGroups [][]store.SearchTerm
	rankGroups  [][]store.SearchTerm
	markGroups  []searchGroup
	orWords     []string
	prefixes    [][]string // populated when penaltySort is true
	penaltySort bool
}

func groupsToStoreTerms(groups []searchGroup) [][]store.SearchTerm {
	out := make([][]store.SearchTerm, len(groups))
	for i, g := range groups {
		out[i] = []store.SearchTerm(g)
	}
	return out
}

func storeTermsToGroups(terms [][]store.SearchTerm) []searchGroup {
	out := make([]searchGroup, len(terms))
	for i, g := range terms {
		out[i] = searchGroup(g)
	}
	return out
}

func buildTolerantTiers(words []string, snap *store.WordSnapshot) []tolerantTier {
	if len(words) == 0 {
		return nil
	}
	var tiers []tolerantTier
	prefixes := make([][]string, len(words))
	hasPrefix := false
	for i, w := range words {
		prefixes[i] = snap.PrefixMatches(w)
		if len(prefixes[i]) > 0 {
			hasPrefix = true
		}
	}

	// Tier 1: known words that are strict beginnings of typed words (>=4 letters), longest first.
	if hasPrefix {
		if len(words) == 1 {
			for _, p := range prefixes[0] {
				mg := [][]store.SearchTerm{{{Word: p, Prefix: false}}}
				tiers = append(tiers, tolerantTier{
					matchGroups: mg,
					rankGroups:  mg,
					markGroups:  storeTermsToGroups(mg),
				})
			}
		} else {
			groups := make([][]store.SearchTerm, len(words))
			for i, w := range words {
				g := make([]store.SearchTerm, 0, 1+len(prefixes[i]))
				g = append(g, store.SearchTerm{Word: w, Prefix: true})
				for _, p := range prefixes[i] {
					g = append(g, store.SearchTerm{Word: p, Prefix: false})
				}
				groups[i] = g
			}
			tiers = append(tiers, tolerantTier{
				matchGroups: groups,
				rankGroups:  groups,
				markGroups:  storeTermsToGroups(groups),
				prefixes:    prefixes,
				penaltySort: true,
			})
		}
	}

	// Tier 2: edit distance 1 (4..7 letters) then 2 (8+ letters), one query per tier.
	d1 := make([][]string, len(words))
	d2 := make([][]string, len(words))
	hasD1, hasD2 := false, false
	for i, w := range words {
		if len(words) > maxFuzzyWords {
			break
		}
		var skip map[string]struct{}
		if len(prefixes[i]) > 0 {
			skip = make(map[string]struct{}, len(prefixes[i]))
			for _, p := range prefixes[i] {
				skip[p] = struct{}{}
			}
		}
		d1[i], d2[i] = snap.FuzzyMatches(w, skip)
		if len(d1[i]) > 0 {
			hasD1 = true
		}
		if len(d2[i]) > 0 {
			hasD2 = true
		}
	}

	addFuzzyTier := func(includeD2 bool) {
		if len(words) == 1 {
			cands := d1[0]
			if includeD2 {
				cands = d2[0]
			}
			if len(cands) == 0 {
				return
			}
			terms := make([]store.SearchTerm, len(cands))
			for i, c := range cands {
				terms[i] = store.SearchTerm{Word: c, Prefix: false}
			}
			mg := [][]store.SearchTerm{terms}
			tiers = append(tiers, tolerantTier{
				matchGroups: mg,
				rankGroups:  mg,
				markGroups:  storeTermsToGroups(mg),
			})
			return
		}
		groups := make([][]store.SearchTerm, len(words))
		for i, w := range words {
			g := make([]store.SearchTerm, 0, 1+len(prefixes[i])+len(d1[i])+len(d2[i]))
			g = append(g, store.SearchTerm{Word: w, Prefix: true})
			for _, p := range prefixes[i] {
				g = append(g, store.SearchTerm{Word: p, Prefix: false})
			}
			for _, c := range d1[i] {
				g = append(g, store.SearchTerm{Word: c, Prefix: false})
			}
			if includeD2 {
				for _, c := range d2[i] {
					g = append(g, store.SearchTerm{Word: c, Prefix: false})
				}
			}
			groups[i] = g
		}
		tiers = append(tiers, tolerantTier{
			matchGroups: groups,
			rankGroups:  groups,
			markGroups:  storeTermsToGroups(groups),
		})
	}
	if hasD1 {
		addFuzzyTier(false)
	}
	if hasD2 {
		addFuzzyTier(true)
	}

	// Tier 3: OR instead of AND, more matched words first.
	if len(words) >= 2 {
		orGroup := make([]store.SearchTerm, len(words))
		for i, w := range words {
			orGroup[i] = store.SearchTerm{Word: w, Prefix: true}
		}
		rankGroups := prefixGroups(words)
		tiers = append(tiers, tolerantTier{
			matchGroups: [][]store.SearchTerm{orGroup},
			rankGroups:  groupsToStoreTerms(rankGroups),
			markGroups:  rankGroups,
			orWords:     words,
		})
	}
	return tiers
}

type tierOutcome struct {
	pageHits       []SearchHit
	hasMore        bool
	available      int
	total          int
	walkFull       bool
	excludeTargets []targetPair
}

func (e searchExec) runTolerantTier(ctx context.Context, q *store.Q, tier tolerantTier, words []string, excluded *targetSet, sqlOffset, want, need int, wantCount bool) (tierOutcome, error) {
	var out tierOutcome
	if !tier.penaltySort {
		res, err := e.runBatch(ctx, q, tier.matchGroups, tier.rankGroups, tier.orWords, excluded, sqlOffset, want, false, need, wantCount)
		if err != nil {
			return out, err
		}
		out.hasMore = res.hasMore
		out.walkFull = res.walkFull
		out.total = res.total
		out.pageHits = make([]SearchHit, len(res.hits))
		for i, c := range res.hits {
			h := c.SearchHit
			h.matchGroups = tier.markGroups
			out.pageHits[i] = h
		}
		if res.fastPath {
			out.available = res.total
			if !res.counted {
				out.available = sqlOffset + len(res.hits)
			}
			if res.total > 0 && res.total < need {
				if sqlOffset == 0 && len(res.hits) == res.total {
					for _, c := range res.hits {
						out.excludeTargets = append(out.excludeTargets, targetPair{IssueID: c.IssueID, PageID: c.PageID})
					}
				} else {
					targets, err := e.fetchTargets(ctx, q, tier.matchGroups, excluded, res.total)
					if err != nil {
						return out, err
					}
					out.excludeTargets = targets
				}
			}
		} else {
			out.available = len(res.all)
			if res.total < need && len(res.all) < res.total {
				targets, err := e.fetchTargets(ctx, q, tier.matchGroups, excluded, res.total)
				if err != nil {
					return out, err
				}
				out.excludeTargets = targets
			} else {
				for _, c := range res.all {
					out.excludeTargets = append(out.excludeTargets, targetPair{IssueID: c.IssueID, PageID: c.PageID})
				}
			}
		}
		return out, nil
	}

	// Multi-word prefix tier: single query, then rank longest matched prefixes first.
	res, err := e.runBatch(ctx, q, tier.matchGroups, tier.rankGroups, tier.orWords, excluded, 0, 0, true, need, false)
	if err != nil {
		return out, err
	}
	if len(res.all) == 0 {
		return out, nil
	}
	if len(res.all) > 1 {
		if err := scorePrefixPenalties(ctx, q, res.all, words, tier.prefixes); err != nil {
			return out, err
		}
	}
	deduped := dedupCandidates(res.all)
	out.walkFull = res.walkFull
	out.available = len(deduped)
	if sqlOffset < len(deduped) {
		end := min(len(deduped), sqlOffset+want)
		out.pageHits = make([]SearchHit, end-sqlOffset)
		for i := sqlOffset; i < end; i++ {
			h := deduped[i].SearchHit
			h.matchGroups = tier.markGroups
			out.pageHits[i-sqlOffset] = h
		}
		out.hasMore = end < len(deduped)
	}
	if !res.truncated && !res.walkFull {
		out.total = len(deduped)
	} else if wantCount && need > 0 {
		if len(deduped) >= need {
			out.total = need
		} else {
			n, err := e.countBatch(ctx, q, tier.matchGroups, excluded, need, res.walkFull, nil)
			if err != nil {
				return out, err
			}
			out.total = min(n, need)
		}
	} else {
		out.total = min(len(deduped), need)
	}
	if out.total > 0 && out.total < need {
		if len(deduped) < out.total {
			targets, err := e.fetchTargets(ctx, q, tier.matchGroups, excluded, out.total)
			if err != nil {
				return out, err
			}
			out.excludeTargets = targets
		} else {
			for _, c := range deduped {
				out.excludeTargets = append(out.excludeTargets, targetPair{IssueID: c.IssueID, PageID: c.PageID})
			}
		}
	}
	return out, nil
}

func scorePrefixPenalties(ctx context.Context, q *store.Q, cands []searchCandidate, words []string, prefixes [][]string) error {
	needScore := false
	for _, p := range prefixes {
		if len(p) > 0 {
			needScore = true
			break
		}
	}
	if !needScore {
		return nil
	}
	var conds []string
	var args []any
	seenDoc := map[string]bool{}
	for _, c := range cands {
		key := c.MatchKind + ":" + c.MatchID
		if seenDoc[key] {
			continue
		}
		seenDoc[key] = true
		conds = append(conds, "(kind = ? AND id = ?)")
		args = append(args, c.MatchKind, c.MatchID)
	}
	if len(conds) == 0 {
		return nil
	}
	var docs []struct {
		Kind  string `db:"kind"`
		ID    string `db:"id"`
		Title string `db:"title"`
		Body  string `db:"body"`
	}
	if err := q.Select(ctx, &docs, `SELECT kind, id, title, body FROM search_documents WHERE `+strings.Join(conds, " OR "), args...); err != nil {
		return err
	}
	penalties := make(map[string]int, len(docs))
	for _, d := range docs {
		text := " " + d.Title + " " + d.Body + " "
		totalPenalty := 0
		for i, w := range words {
			if strings.Contains(text, " "+w) {
				continue
			}
			wLen := len([]rune(w))
			best := wLen
			for _, p := range prefixes[i] {
				if strings.Contains(text, " "+p+" ") {
					if pen := wLen - len([]rune(p)); pen < best {
						best = pen
					}
					break
				}
			}
			totalPenalty += best
		}
		penalties[d.Kind+":"+d.ID] = totalPenalty
	}
	for i := range cands {
		cands[i].Penalty = penalties[cands[i].MatchKind+":"+cands[i].MatchID]
	}
	return nil
}

// showStates adds to the pages among the hits whether they are drafts, confirmed or replaced.
func (s *Service) showStates(ctx context.Context, q *store.Q, a Actor, hits []SearchHit) error {
	at := map[string]*SearchHit{}
	for i, h := range hits {
		if h.Kind == "page" {
			at[h.ID] = &hits[i]
		}
	}
	if len(at) == 0 {
		return nil
	}
	var pages []PageNode
	if err := q.SelectIn(ctx, &pages, `SELECT `+nodeColumns+` FROM pages pg WHERE pg.id IN (?)`, slices.Collect(maps.Keys(at))); err != nil {
		return err
	}
	if err := s.pageStates(ctx, q, a, nodesOf(pages)...); err != nil {
		return err
	}
	for _, p := range pages {
		h := at[p.ID]
		h.State, h.Confirmed, h.ReplacedBy = p.State, p.Confirmed, p.ReplacedBy
	}
	return nil
}

// showFound adds to each hit where the words stand in its title and text. The
// index has only normalized words, so the texts are read as they were written.
func showFound(ctx context.Context, q *store.Q, hits []SearchHit, words []string) error {
	if len(hits) == 0 {
		return nil
	}
	ids := map[string][]string{}
	for _, h := range hits {
		kind, id := h.Kind, h.ID
		if h.MatchKind != "" {
			kind, id = h.MatchKind, h.MatchID
		}
		ids[kind] = append(ids[kind], id)
	}
	var issues, pages, comments filter
	issues.in("id", ids["issue"])
	pages.in("pg.id", ids["page"])
	comments.in("id", ids["comment"])
	var rows []struct {
		ID   string `db:"id"`
		Kind string `db:"kind"`
		Body string `db:"body"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, 'markdown' AS kind, description AS body FROM issues WHERE `+issues.String()+`
		UNION ALL SELECT pg.id, `+pageKindSQL+`, pg.body FROM pages pg WHERE `+pages.String()+`
		UNION ALL SELECT id, 'markdown' AS kind, body FROM comments WHERE `+comments.String(),
		slices.Concat(issues.args, pages.args, comments.args)...); err != nil {
		return err
	}
	texts := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.Kind == pageKindHTML {
			texts[r.ID] = HTMLText(r.Body)
		} else {
			texts[r.ID] = r.Body
		}
	}
	defaultGroups := prefixGroups(words)
	for i := range hits {
		h, least := &hits[i], 1
		matchKind, matchID := h.Kind, h.ID
		if h.MatchKind != "" {
			matchKind, matchID = h.MatchKind, h.MatchID
		}
		groups := defaultGroups
		if len(h.matchGroups) > 0 {
			groups = h.matchGroups
		}
		// The title of a comment is that of its issue or page, where nothing was looked for.
		if h.Kind != "comment" {
			found := findGroups(h.Title, groups)
			if len(found) > 0 {
				h.TitleParts = markWords(h.Title, 0, len(h.Title), found)
			}
			// A title with all the words says enough. Some of them in the text add nothing.
			if matchKind != "comment" && distinct(found) == len(groups) {
				least = len(groups)
			}
		}
		h.Passage = passageGroups(texts[matchID], groups, least)
	}
	return nil
}

// Notifications

// Person is what people see of each other.
type Person struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind" enum:"human,agent"`
	Name         string  `json:"name"`
	OwnerName    *string `json:"owner_name" doc:"Name of the owner of an agent. null for people and when missing"`
	AvatarFileID *string `json:"avatar_file_id"`
	Program      *string `json:"program"`
	AgentType    *string `json:"agent_type" enum:"runner,program" doc:"runner works on a runner, program connects with a key. null for people"`
}

// PersonName returns "Name · Owner" for an agent with an owner, and the bare
// name otherwise.
func PersonName(kind, name string, ownerName *string) string {
	if kind == "agent" && ownerName != nil && *ownerName != "" {
		return name + " · " + *ownerName
	}
	return name
}

// DisplayName formats a person for display.
func (p Person) DisplayName() string {
	return PersonName(p.Kind, p.Name, p.OwnerName)
}

// NormalizePersonRef folds case and spaces around middle dots so
// "Name · Owner" matches regardless of spacing or letter case.
func NormalizePersonRef(ref string) string {
	parts := strings.Split(ref, "·")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.ToLower(strings.Join(parts, " · "))
}

type Notification struct {
	ID    string  `json:"id"`
	Event Event   `json:"event"`
	Actor *Person `json:"actor"`
	Title string  `json:"title"`
	Key   string  `json:"key,omitempty"`
	// CurrentProjectID is the project the notification currently belongs to ("" when none).
	CurrentProjectID string `db:"current_project_id" json:"-"`
	ReadAt           *int64 `json:"read_at"`
	CreatedAt        int64  `json:"created_at"`
	// Details belong to a notice about the installation. Its event has a kind
	// and a time, but no workspace.
	Details map[string]any `json:"details,omitempty"`
	// Note and StatusID belong to a reminder, whose event has the kind reminder and
	// neither an ID in the history nor somebody who did it. No key gets one.
	Note          *string `json:"note,omitempty"`
	StatusID      *string `json:"status_id,omitempty" doc:"What the issue of a reminder is now"`
	QuestionID    *string `json:"question_id,omitempty"`
	QuestionState *string `json:"question_state,omitempty"`
	QuestionBody  *string `json:"question_body,omitempty"`
	// QuestionOutside says that a job on text from outside asked the question.
	QuestionOutside bool    `json:"question_outside,omitempty"`
	ClosedReason    *string `json:"closed_reason,omitempty"`
	Approved        *bool   `json:"approved,omitempty"`
	CommentID       *string `db:"-" json:"comment_id,omitempty"`
	CommentBody     *string `db:"-" json:"comment_body,omitempty"`
	CommentDeleted  bool    `db:"-" json:"comment_deleted,omitempty"`
	CommentEditedAt *int64  `db:"-" json:"comment_edited_at,omitempty"`
	CommentOutside  bool    `db:"-" json:"comment_outside,omitempty"`
	AutomationID    *string `db:"-" json:"automation_id,omitempty"`
}

type NotificationList struct {
	Unread            int            `json:"unread"`
	UnreadByWorkspace map[string]int `json:"unread_by_workspace"`
	UnreadSystem      int            `json:"unread_system"`
	Items             []Notification `json:"items"`
	More              bool           `json:"-"`
}

type NotificationQuery struct {
	Unread        bool     `query:"unread" doc:"Only unread ones"`
	WorkspaceID   string   `query:"workspace_id"`
	ProjectID     string   `query:"project_id" doc:"Only entries currently in this project"`
	IncludeSystem bool     `query:"include_system" doc:"With workspace_id, also include notices that belong to no workspace"`
	Kind          []string `query:"kind" doc:"assigned, mentioned, commented, status, due, question.answered, question.corrected, question.plan_decided, question.asked_back, question.noted, question.closed or agent.messaged"`
	Before        string   `query:"before" doc:"The ID of the last item received"`
	Limit         int      `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
}

type unreadCount struct {
	WorkspaceID string `db:"workspace_id"`
	ProjectID   string `db:"project_id"`
	N           int    `db:"n"`
}

// notificationEvents tells the events behind each kind of notification, as
// notify sorts them.
var notificationEvents = map[string]string{
	"assigned":              "e.field = 'assignee_id' OR e.kind IN ('agent.approval_needed', 'agent.quiet', 'agent.asked', 'agent.passed_question', 'agent.passed_plan', 'agent.job_failed', 'agent.ci_exhausted', 'agent.unpushed_after_merge', 'agent.message_undelivered', 'agent.comment_unread', 'agent.proposal_created', 'agent.brain_pending', 'issue.planned', 'issue.review_needed', 'issue.merge_refused', 'release.tag_announced', 'release.tag_stopped', 'release.tag_cancelled', 'release.tag_workflow_blocked', 'release.tag_run_failed', 'release.tag_refused', 'automation.created', 'automation.changed', 'automation.on', 'automation.off', 'automation.stopped', 'automation.notice')",
	"mentioned":             "e.kind = 'mentioned'",
	"commented":             "e.kind = 'comment.created'",
	"status":                "e.field = 'status_id' OR e.kind IN ('issue.children_done', 'repository.moved')",
	"due":                   "e.kind IN ('issue.due', 'issue.overdue')",
	"question.answered":     "e.kind = 'question.answered'",
	"question.corrected":    "e.kind = 'question.corrected'",
	"question.plan_decided": "e.kind = 'question.plan_decided'",
	"question.asked_back":   "e.kind = 'question.asked_back'",
	"question.noted":        "e.kind = 'question.noted'",
	"question.closed":       "e.kind = 'question.closed'",
	"agent.messaged":        "e.kind = 'agent.messaged'",
}

var notificationEventKinds = strings.Join(slices.Sorted(maps.Keys(notificationEvents)), ", ")

const (
	standaloneQuestionEventKinds = `'agent.asked', 'agent.answered', 'agent.passed_question', 'agent.withdrew', 'question.answered', 'question.corrected', 'question.asked_back', 'question.noted', 'question.closed'`
	releaseTagEventKinds         = `'release.tag_announced', 'release.tag_stopped', 'release.tag_cancelled', 'release.tag_workflow_blocked', 'release.tag_run_failed', 'release.tag_refused'`
	automationEventKinds         = `'automation.created', 'automation.changed', 'automation.on', 'automation.off', 'automation.stopped', 'automation.notice'`
	projectEventKinds            = `'repository.moved', 'agent.proposal_created', ` + automationEventKinds + `, ` + releaseTagEventKinds
	projectQuietMatch            = `(e.kind = 'agent.quiet' AND e.issue_id IS NULL)`
	notificationProjectID        = `CASE WHEN e.kind IN (` + projectEventKinds + `) OR ` + projectQuietMatch + ` OR (e.issue_id IS NULL AND e.page_id IS NULL AND e.kind IN (` + standaloneQuestionEventKinds + `)) THEN e.project_id ELSE COALESCE(i.project_id, sp.project_id) END`

	notificationJoins = `FROM notifications n
		JOIN events e ON e.id = n.event_id
		JOIN workspace_members wm ON wm.workspace_id = e.workspace_id AND wm.user_id = n.user_id
		LEFT JOIN issues i ON i.id = e.issue_id
		LEFT JOIN pages pg ON pg.id = e.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN projects p ON p.id = ` + notificationProjectID + `
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id
		LEFT JOIN users u ON u.id = CASE WHEN ` + projectQuietMatch + ` THEN e.new_value ELSE e.actor_id END
		LEFT JOIN users o ON u.kind = 'agent' AND o.id = u.owner_id`

	// notificationSubject names the issue or page, or the project when it is about that.
	notificationSubject = `COALESCE(i.title, pg.title, p.name) AS title,
		COALESCE(p.key || '-' || i.number, CASE WHEN e.kind IN (` + projectEventKinds + `) OR ` + projectQuietMatch + ` THEN p.key END, '') AS subject_key`

	// subjectVisible is true for an issue or page that the receiver can read.
	subjectVisible = "(i.id IS NOT NULL AND " + levelSQL + " > 0) OR (pg.id IS NOT NULL AND (" + pageVisible + ") AND (" + draftVisible + "))"
)

var (
	standaloneQuestionMatch = `e.issue_id IS NULL AND e.page_id IS NULL AND e.kind IN (` + standaloneQuestionEventKinds + `) AND EXISTS (
		SELECT 1 FROM questions qx
		LEFT JOIN users qau ON qau.id = qx.asked_by
		LEFT JOIN users qam ON qam.id = qau.program_of
		JOIN users me ON me.id = n.user_id
		LEFT JOIN users mem ON mem.id = me.program_of
		WHERE qx.id = e.new_value AND qx.issue_id IS NULL AND qx.project_id = e.project_id
		AND (COALESCE(me.owner_id, mem.owner_id, me.id) = COALESCE(qau.owner_id, qam.owner_id, qx.asked_by) OR ` + questionMatchesReceiverSQL("qx", "COALESCE(me.owner_id, mem.owner_id, me.id)") + `)
	)`

	// notificationVisible is true for what the receiver can read.
	notificationVisible = subjectVisible + " OR (e.kind IN (" + projectEventKinds + ") AND " + levelSQL + " > 0) OR (" + projectQuietMatch + " AND " + levelSQL + " > 0) OR (" + levelSQL + " > 0 AND " + standaloneQuestionMatch + ")"
)

// sharedLevelSQL matches levelSQL when there is no project (such as a shared wiki page).
const sharedLevelSQL = `(SELECT MIN(CASE
	WHEN lm.user_id IS NULL THEN 0
	WHEN lm.role IN ('owner', 'admin') THEN 3
	WHEN lm.limited THEN 0
	WHEN lm.role = 'viewer' THEN 1
	ELSE 2 END)
	FROM users la JOIN users lu ON lu.id IN (COALESCE(la.program_of, la.id), la.owner_id)
	LEFT JOIN workspace_members lm ON lm.workspace_id = wm.workspace_id AND lm.user_id = lu.id
	WHERE la.id = wm.user_id)`

// Notifications lists the caller's inbox, newest first. What they can no longer
// read is left out and not counted.
func (s *Service) Notifications(ctx context.Context, a Actor, in NotificationQuery) (NotificationList, error) {
	out := NotificationList{Items: []Notification{}, UnreadByWorkspace: map[string]int{}}
	if a.UserID == "" {
		return out, errSignIn
	}
	if !a.allows(ScopeRead) {
		return out, errForbidden
	}
	q := s.DB.Q()
	var f filter
	f.add("n.user_id = ?", a.UserID)
	f.add(notificationVisible)
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	if in.WorkspaceID != "" {
		f.add("e.workspace_id = ?", in.WorkspaceID)
	}
	if in.ProjectID != "" {
		f.add("p.id = ?", in.ProjectID)
	}
	if a.outsideConfined() {
		var oi, op filter
		if err := s.outsideIssueFilter(ctx, q, a, &oi, "i.id"); err != nil {
			return out, err
		}
		if err := s.outsidePageFilter(ctx, q, a, &op, "pg.id"); err != nil {
			return out, err
		}
		f.add(oi.String()+" OR "+op.String(), append(oi.args, op.args...)...)
	}
	var cf filter
	cf.add("n.read_at IS NULL")
	cf.add("n.user_id = ?", a.UserID)
	if a.limited() {
		cf.in("plvl.id", a.Projects)
	}
	if a.outsideConfined() {
		var oi, op filter
		if err := s.outsideIssueFilter(ctx, q, a, &oi, "i.id"); err != nil {
			return out, err
		}
		if err := s.outsidePageFilter(ctx, q, a, &op, "pg.id"); err != nil {
			return out, err
		}
		cf.add(oi.String()+" OR "+op.String(), append(oi.args, op.args...)...)
	}
	countSQL := `WITH plvl AS (
		SELECT p.id, ` + levelSQL + ` AS l
		FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
	), wlvl AS (
		SELECT wm.workspace_id, ` + sharedLevelSQL + ` AS l
		FROM workspace_members wm WHERE wm.user_id = ?
	)
	SELECT e.workspace_id, COALESCE(plvl.id, '') AS project_id, COUNT(*) AS n FROM notifications n
		JOIN events e ON e.id = n.event_id
		JOIN wlvl ON wlvl.workspace_id = e.workspace_id
		LEFT JOIN issues i ON i.id = e.issue_id
		LEFT JOIN pages pg ON pg.id = e.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN plvl ON plvl.id = ` + notificationProjectID + `
		WHERE ` + cf.String() + ` AND (
			(i.id IS NOT NULL AND plvl.l > 0)
			OR (pg.id IS NOT NULL AND COALESCE(plvl.l, wlvl.l) >= CASE WHEN pg.state = 'draft' THEN 2 ELSE 1 END AND (pg.state = 'published' OR COALESCE(plvl.l, wlvl.l) >= 2))
			OR (e.kind IN (` + projectEventKinds + `) AND plvl.l > 0)
			OR (` + projectQuietMatch + ` AND plvl.l > 0)
			OR (plvl.l > 0 AND ` + standaloneQuestionMatch + `)
		)
		GROUP BY e.workspace_id, COALESCE(plvl.id, '')`
	var counts []unreadCount
	if err := q.Select(ctx, &counts, countSQL, append([]any{a.UserID, a.UserID}, cf.args...)...); err != nil {
		return out, err
	}
	var projectUnread int
	for _, c := range counts {
		if c.N > 0 {
			out.UnreadByWorkspace[c.WorkspaceID] += c.N
			if in.ProjectID != "" && c.ProjectID == in.ProjectID && (in.WorkspaceID == "" || c.WorkspaceID == in.WorkspaceID) {
				projectUnread += c.N
			}
		}
	}
	// Installation notices are for administrators; personal runner notices are for every human in a browser.
	// Report notices are visible to their recipient in a browser or through a non-confined API key.
	isAdmin := a.admin() == nil
	canSeeSystem := a.Person() == nil
	canSeeReports := !canSeeSystem && !a.outsideConfined() && a.UserID != "" && a.allows(ScopeRead)
	if canSeeSystem || canSeeReports {
		query := `SELECT COUNT(*) FROM system_notices WHERE read_at IS NULL AND user_id = ?`
		switch {
		case canSeeReports:
			query += ` AND kind LIKE 'report.%'`
		case !isAdmin:
			query += ` AND (kind LIKE 'runner.%' OR kind LIKE 'report.%')`
		}
		if err := q.Get(ctx, &out.UnreadSystem, query, a.UserID); err != nil {
			return out, err
		}
	}
	// Reminders are private, so no key gets them, not even one of the person.
	private := a.Person() == nil
	if private {
		rem, err := unreadReminders(ctx, q, a.UserID)
		if err != nil {
			return out, err
		}
		for _, c := range rem {
			if c.N > 0 {
				out.UnreadByWorkspace[c.WorkspaceID] += c.N
				if in.ProjectID != "" && c.ProjectID == in.ProjectID && (in.WorkspaceID == "" || c.WorkspaceID == in.WorkspaceID) {
					projectUnread += c.N
				}
			}
		}
	}
	notices := (canSeeSystem || canSeeReports) && in.ProjectID == "" && (in.WorkspaceID == "" || in.IncludeSystem)
	switch {
	case in.ProjectID != "":
		out.Unread = projectUnread
	case in.WorkspaceID == "":
		for _, n := range out.UnreadByWorkspace {
			out.Unread += n
		}
		out.Unread += out.UnreadSystem
	default:
		out.Unread = out.UnreadByWorkspace[in.WorkspaceID]
		if notices {
			out.Unread += out.UnreadSystem
		}
	}
	if in.Unread {
		f.add("n.read_at IS NULL")
	}
	if len(in.Kind) > 0 {
		kinds := make([]string, len(in.Kind))
		for i, k := range in.Kind {
			sql, ok := notificationEvents[k]
			if !ok {
				return out, invalid("Unknown kind " + QuoteName(k) + ". Valid: " + notificationEventKinds)
			}
			kinds[i] = "(" + sql + ")"
		}
		f.add(strings.Join(kinds, " OR "))
	}
	if in.Before != "" {
		f.add("n.id < ?", in.Before)
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	in.Limit = min(in.Limit, 200)
	look := in
	look.Limit = in.Limit + 1
	var rows []struct {
		Event
		NotificationID   string  `db:"notification_id"`
		CurrentProjectID string  `db:"current_project_id"`
		StoredCommentID  string  `db:"notification_comment_id"`
		StoredTopic      string  `db:"notification_topic"`
		ReadAt           *int64  `db:"read_at"`
		NotifiedAt       int64   `db:"notified_at"`
		Title            string  `db:"title"`
		Key              string  `db:"subject_key"`
		ActorKind        *string `db:"actor_kind"`
		ActorName        *string `db:"actor_name"`
		ActorOwnerName   *string `db:"actor_owner_name"`
		ActorAvatar      *string `db:"actor_avatar"`
		ActorProgram     *string `db:"actor_program"`
	}
	if err := q.Select(ctx, &rows, `SELECT e.id, e.workspace_id, e.project_id, e.issue_id, e.page_id, e.actor_id, e.via, e.kind, e.field,
		e.old_value, e.new_value, e.created_at, n.id AS notification_id, COALESCE(p.id, '') AS current_project_id,
		COALESCE(n.comment_id, '') AS notification_comment_id, COALESCE(n.topic, '') AS notification_topic,
		n.read_at, n.created_at AS notified_at,
		`+notificationSubject+`,
		u.kind AS actor_kind, u.name AS actor_name, CASE WHEN u.kind = 'agent' THEN o.name END AS actor_owner_name, u.avatar_file_id AS actor_avatar, u.program AS actor_program `+notificationJoins+
		` WHERE `+f.String()+` ORDER BY n.id DESC LIMIT ?`, append(f.args, look.Limit)...); err != nil {
		return out, err
	}
	commentRefs := make([]notificationCommentRef, 0, len(rows))
	for _, r := range rows {
		item := Notification{ID: r.NotificationID, Event: r.Event, Title: r.Title, Key: r.Key, CurrentProjectID: r.CurrentProjectID, ReadAt: r.ReadAt, CreatedAt: r.NotifiedAt}
		actorID := r.ActorID
		if r.Event.Kind == "agent.quiet" && r.Event.IssueID == nil && r.Event.NewValue != nil {
			actorID = r.Event.NewValue
		}
		if actorID != nil && r.ActorName != nil {
			item.Actor = &Person{ID: *actorID, Kind: deref(r.ActorKind), Name: *r.ActorName, OwnerName: r.ActorOwnerName, AvatarFileID: r.ActorAvatar, Program: r.ActorProgram}
		}
		out.Items = append(out.Items, item)
		commentRefs = append(commentRefs, notificationCommentRef{CommentID: r.StoredCommentID, Topic: r.StoredTopic})
	}
	if err := attachNotificationQuestions(ctx, q, out.Items); err != nil {
		return out, err
	}
	if err := attachNotificationComments(ctx, q, out.Items, commentRefs); err != nil {
		return out, err
	}
	if err := attachNotificationAutomations(ctx, q, out.Items); err != nil {
		return out, err
	}
	if len(in.Kind) > 0 {
		if len(out.Items) > in.Limit {
			out.More, out.Items = true, out.Items[:in.Limit]
		}
		return out, nil
	}
	found := len(out.Items)
	if notices {
		about, err := systemNotices(ctx, q, a.UserID, canSeeSystem && isAdmin, canSeeReports, look)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, about...)
	}
	if private {
		told, err := toldReminders(ctx, q, a.UserID, look)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, told...)
	}
	if len(out.Items) != found {
		slices.SortFunc(out.Items, func(x, y Notification) int { return strings.Compare(y.ID, x.ID) })
	}
	if len(out.Items) > in.Limit {
		out.More, out.Items = true, out.Items[:in.Limit]
	}
	return out, nil
}

func isQuestionNotificationEvent(kind string) bool {
	return oneOf(kind, "agent.asked", "agent.passed_question", "agent.passed_plan",
		"question.answered", "question.corrected", "question.plan_decided", "question.asked_back", "question.noted", "question.closed")
}

func attachNotificationQuestions(ctx context.Context, q *store.Q, items []Notification) error {
	var ids []string
	for _, it := range items {
		if isQuestionNotificationEvent(it.Event.Kind) && it.Event.NewValue != nil && *it.Event.NewValue != "" {
			ids = append(ids, *it.Event.NewValue)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	type qRow struct {
		ID           string  `db:"id"`
		State        string  `db:"state"`
		Body         string  `db:"body"`
		ClosedReason *string `db:"closed_reason"`
		Approved     *bool   `db:"approved"`
		Outside      bool    `db:"outside_job"`
	}
	var rows []qRow
	if err := q.SelectIn(ctx, &rows, `SELECT id, state, body, closed_reason, approved, outside_job FROM questions WHERE id IN (?)`, uniqueNonEmpty(ids)); err != nil {
		return err
	}
	byID := make(map[string]qRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	for i := range items {
		if !isQuestionNotificationEvent(items[i].Event.Kind) || items[i].Event.NewValue == nil {
			continue
		}
		qid := *items[i].Event.NewValue
		r, ok := byID[qid]
		if !ok {
			continue
		}
		id, state, body := r.ID, r.State, r.Body
		items[i].QuestionID, items[i].QuestionState, items[i].QuestionBody = &id, &state, &body
		items[i].QuestionOutside = r.Outside
		items[i].ClosedReason = r.ClosedReason
		items[i].Approved = r.Approved
	}
	return nil
}

func attachNotificationAutomations(ctx context.Context, q *store.Q, items []Notification) error {
	var ids []string
	for _, it := range items {
		if strings.HasPrefix(it.Event.Kind, "automation.") && it.Event.ID != "" {
			ids = append(ids, it.Event.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []struct {
		EventID string `db:"event_id"`
		RuleID  string `db:"rule_id"`
	}
	if err := q.SelectIn(ctx, &rows, `SELECT event_id, rule_id FROM automation_events WHERE event_id IN (?)`, uniqueNonEmpty(ids)); err != nil {
		return err
	}
	byID := make(map[string]string, len(rows))
	for _, r := range rows {
		byID[r.EventID] = r.RuleID
	}
	for i := range items {
		if ruleID, ok := byID[items[i].Event.ID]; ok && strings.HasPrefix(items[i].Event.Kind, "automation.") {
			items[i].AutomationID = optional(ruleID)
		}
	}
	return nil
}

const maxNotificationCommentRunes = 200

type notificationCommentRef struct {
	CommentID string
	Topic     string
}

func notificationCommentID(ev Event, ref notificationCommentRef) string {
	if ref.CommentID != "" {
		return ref.CommentID
	}
	switch ev.Kind {
	case "comment.created":
		return deref(ev.NewValue)
	case "mentioned":
		parts := strings.SplitN(ref.Topic, ":", 4)
		if len(parts) >= 3 && parts[0] == "mentioned" && parts[2] != "" {
			return parts[2]
		}
	}
	return ""
}

func notificationExcerpt(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	n, cut := 0, -1
	for i := range s {
		if n == maxRunes-1 {
			cut = i
		} else if n == maxRunes {
			return strings.TrimSpace(s[:cut]) + "…"
		}
		n++
	}
	return s
}

func attachNotificationComments(ctx context.Context, q *store.Q, items []Notification, refs []notificationCommentRef) error {
	var ids []string
	cids := make([]string, len(refs))
	for i, ref := range refs {
		if cid := notificationCommentID(items[i].Event, ref); cid != "" {
			cids[i] = cid
			ids = append(ids, cid)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	type cRow struct {
		ID         string  `db:"id"`
		IssueID    *string `db:"issue_id"`
		PageID     *string `db:"page_id"`
		AuthorID   *string `db:"author_id"`
		Body       string  `db:"body"`
		EditedAt   *int64  `db:"edited_at"`
		JobOutside bool    `db:"job_outside"`
	}
	var rows []cRow
	if err := q.SelectIn(ctx, &rows, `SELECT c.id, c.issue_id, c.page_id, c.author_id, c.body, c.edited_at,
		(COALESCE(j.outside_issue, FALSE) OR COALESCE(j.brain_outside, FALSE)) AS job_outside
		FROM comments c
		LEFT JOIN agent_jobs j ON j.id = c.job_id
		WHERE c.id IN (?)`, uniqueNonEmpty(ids)); err != nil {
		return err
	}
	byID := make(map[string]cRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	for i, cid := range cids {
		if cid == "" {
			continue
		}
		r, ok := byID[cid]
		if !ok {
			id := cid
			items[i].CommentID = &id
			items[i].CommentDeleted = true
			continue
		}
		sameIssue := items[i].Event.IssueID != nil && r.IssueID != nil && *items[i].Event.IssueID == *r.IssueID
		samePage := items[i].Event.PageID != nil && r.PageID != nil && *items[i].Event.PageID == *r.PageID
		if !sameIssue && !samePage {
			continue
		}
		id := cid
		items[i].CommentID = &id
		if r.AuthorID == nil && r.Body == "" {
			items[i].CommentDeleted = true
			continue
		}
		excerpt := notificationExcerpt(r.Body, maxNotificationCommentRunes)
		items[i].CommentBody = &excerpt
		items[i].CommentEditedAt = r.EditedAt
		items[i].CommentOutside = r.JobOutside
	}
	return nil
}

// noticeTitles say what a notice is about that belongs to no issue or page. The web app
// has its own in every language.
var noticeTitles = map[string]string{
	noticeBackupFailed: "The nightly backup needs attention",
	noticeBackupGood:   "The nightly backup is good again",
	noticeGitExpires:   "A GitHub token expires soon",
	noticeGitExpired:   "A GitHub token has expired",
	noticeGitNoAccess:  "Kura has no access to GitHub any more",
	noticeGitPaused:    "The GitHub app is paused",

	noticeVersionSecurity:      "A new version repairs a security fault",
	noticeAutoUpdateInstalled:  "Automatic update installed",
	noticeAutoUpdateRolledBack: "Automatic update was rolled back",
	noticeAutoUpdateFailed:     "Automatic update failed",
	noticeAutoUpdateBadSig:     "Release signature check failed",
	noticeAutoUpdateOverdue:    "The update service on the server does not answer",
	noticeRunnerSignedOut:      "A program on a runner is signed out",
	noticeRunnerAway:           "A runner has not been seen for 15 minutes",
	noticeRunnerDiskLow:        "Disk space is low on a runner",
	noticeRunnerUnpushed:       "Work on a runner has not been pushed",
	noticeBrainPending:         "A brain change waits for approval",
	noticeRunnerLimit:          "An agent waits at its limit",
	noticeReportTakenUp:        "Your report was taken up",
	noticeReportQuestion:       "There is a question about your report",
	noticeReportDeclined:       "Your report was declined",
	noticeReportReopened:       "Your report is being looked at again",
	noticeReportReleased:       "Your report was released",
}

func (n SystemNotice) notification() Notification {
	return Notification{ID: n.ID, Event: Event{ID: n.ID, Via: systemActor.Via, Kind: n.Kind, CreatedAt: n.CreatedAt}, Title: noticeTitles[n.Kind],
		ReadAt: n.ReadAt, CreatedAt: n.CreatedAt, Details: n.Details}
}

func systemNotices(ctx context.Context, q *store.Q, userID string, includeInstall, reportsOnly bool, in NotificationQuery) ([]Notification, error) {
	var f filter
	f.add("user_id = ?", userID)
	switch {
	case reportsOnly:
		f.add("kind LIKE 'report.%'")
	case !includeInstall:
		f.add("(kind LIKE 'runner.%' OR kind LIKE 'report.%')")
	}
	if in.Unread {
		f.add("read_at IS NULL")
	}
	if in.Before != "" {
		f.add("id < ?", in.Before)
	}
	var rows []SystemNotice
	if err := q.Select(ctx, &rows, `SELECT * FROM system_notices WHERE `+f.String()+` ORDER BY id DESC LIMIT ?`, append(f.args, in.Limit)...); err != nil {
		return nil, err
	}
	out := make([]Notification, len(rows))
	for i, n := range rows {
		n.Details = fromJSON[map[string]any](n.DetailsRaw)
		delete(n.Details, "notice_id")
		out[i] = n.notification()
	}
	return out, nil
}

// addNotice puts a notice that belongs to no issue or page into the inbox of a person.
func (s *Service) addNotice(ctx context.Context, q *store.Q, userID, kind string, details map[string]any) error {
	if err := q.Insert(ctx, "system_notices", "id, user_id, kind, details, created_at", store.NewID(), userID, kind, toJSON(details), store.Now()); err != nil {
		return err
	}
	q.AfterCommit(func() { s.inboxChanged(userID) })
	return nil
}

func (s *Service) inboxChanged(userID string) {
	s.Live.Publish(live.Message{Kind: "notification"}, func(id string) bool { return id == userID })
}

// changeNotifications runs a statement on some or all of the caller's
// notifications, notices and reminders that have come, and tells their other windows. The statement has
// %s for the table. When agentOK is true, an agent key may change only its own visible notifications.
func (s *Service) changeNotifications(ctx context.Context, a Actor, statement string, f filter, ids []string, all, agentOK bool) error {
	if a.UserID == "" {
		return errSignIn
	}
	tables := []string{"notifications", "system_notices", "reminders"}
	switch {
	case !agentOK, a.KeyID == "":
		if err := a.Person(); err != nil {
			return err
		}
	case a.Kind != "agent":
		// A person's API key never changes a person's inbox.
		if !a.allows(ScopeWrite) {
			return errForbidden
		}
		return errSession
	default:
		if err := a.mayKeep(); err != nil {
			return err
		}
		// Agents reach only their own visible notifications, never notices, reminders,
		// or those of another program name below the same agent.
		tables = []string{"notifications"}
	}
	if len(ids) > 1000 {
		return invalid("Too many notifications at once")
	}
	var rf filter
	agentReports := agentOK && a.KeyID != "" && a.Kind == "agent" && !a.outsideConfined()
	if agentReports {
		rf.args = slices.Clone(f.args)
		rf.parts = slices.Clone(f.parts)
		if !all {
			rf.in("id", ids)
		}
		rf.add("user_id = ?", a.UserID)
		rf.add("kind LIKE 'report.%'")
	}
	if !all {
		f.in("id", ids)
	}
	f.add("user_id = ?", a.UserID)
	if a.KeyID != "" {
		var vis filter
		vis.add("n.user_id = ?", a.UserID)
		vis.add(notificationVisible)
		if a.limited() {
			vis.in("p.id", a.Projects)
		}
		if a.outsideConfined() {
			q := s.DB.Q()
			var oi, op filter
			if err := s.outsideIssueFilter(ctx, q, a, &oi, "i.id"); err != nil {
				return err
			}
			if err := s.outsidePageFilter(ctx, q, a, &op, "pg.id"); err != nil {
				return err
			}
			vis.add(oi.String()+" OR "+op.String(), slices.Concat(oi.args, op.args)...)
		}
		f.add("id IN (SELECT n.id "+notificationJoins+" WHERE "+vis.String()+")", vis.args...)
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		for _, table := range tables {
			where := f.String()
			if table == "reminders" {
				// Those still to come are not in the inbox.
				where += " AND told_at IS NOT NULL"
			}
			if err := q.Exec(ctx, fmt.Sprintf(statement, table)+" WHERE "+where, f.args...); err != nil {
				return err
			}
		}
		if agentReports {
			if err := q.Exec(ctx, fmt.Sprintf(statement, "system_notices")+" WHERE "+rf.String(), rf.args...); err != nil {
				return err
			}
		}
		q.AfterCommit(func() { s.inboxChanged(a.UserID) })
		return nil
	})
}

// MarkNotifications marks notifications as read, or as unread. An agent key may do this
// for its own visible notifications only.
func (s *Service) MarkNotifications(ctx context.Context, a Actor, ids []string, all, read bool) error {
	var f filter
	statement := "UPDATE %s SET read_at = NULL"
	if read {
		// The statement's own value comes before those of the conditions.
		statement = "UPDATE %s SET read_at = COALESCE(read_at, ?)"
		f.args = []any{store.Now()}
	}
	return s.changeNotifications(ctx, a, statement, f, ids, all, true)
}

// DeleteNotifications removes the given notifications, those already read, or
// all of them.
func (s *Service) DeleteNotifications(ctx context.Context, a Actor, ids []string, read, all bool) error {
	var f filter
	if read {
		f.add("read_at IS NOT NULL")
	}
	return s.changeNotifications(ctx, a, "DELETE FROM %s", f, ids, all || read, false)
}

// Trash

type Trash struct {
	Issues []TrashedIssue `json:"issues"`
	Pages  []TrashedPage  `json:"pages"`
}

// TrashedIssue stands for the subtasks that went to the trash with it as well.
type TrashedIssue struct {
	Issue
	Count int `json:"count" doc:"How many issues went together, this one included"`
}

// TrashedPage stands for the pages below that went to the trash with it as well.
type TrashedPage struct {
	PageNode
	Count int `json:"count" doc:"How many pages went together, this one included"`
}

// together finds for each item the one it went to the trash with: the topmost
// of its parents that has the same time. The result has one entry for each of
// those, with their number. What the caller cannot read is not in items, so the
// parts of it stand on their own.
func together[T any](items []T, node func(T) (id, parent string, deletedAt int64)) (tops []T, counts []int) {
	type place struct {
		parent string
		at     int64
	}
	places := map[string]place{}
	for _, item := range items {
		id, parent, at := node(item)
		places[id] = place{parent, at}
	}
	number := map[string]int{}
	for id := range places {
		top := id
		for {
			up, ok := places[places[top].parent]
			if !ok || up.at != places[top].at {
				break
			}
			top = places[top].parent
		}
		number[top]++
	}
	for _, item := range items {
		if id, _, _ := node(item); number[id] > 0 {
			tops, counts = append(tops, item), append(counts, number[id])
		}
	}
	return tops, counts
}

// Trash lists what the caller can read among the removed issues and pages, last
// removed first. What went together is one entry, as it comes back together.
func (s *Service) Trash(ctx context.Context, a Actor, workspaceID string) (Trash, error) {
	out := Trash{Issues: []TrashedIssue{}, Pages: []TrashedPage{}}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return out, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return out, err
	}
	var issues filter
	issues.in("i.project_id", visible)
	issues.add("i.deleted_at IS NOT NULL")
	if err := s.outsideIssueFilter(ctx, q, a, &issues, "i.id"); err != nil {
		return out, err
	}
	found, err := selectIssues(ctx, q, "WHERE "+issues.String()+" ORDER BY i.deleted_at DESC, i.id", issues.args...)
	if err != nil {
		return out, err
	}
	// Only subtasks go with their parent. The children of an epic went on their own.
	var subtaskTypes []string
	if err := q.Select(ctx, &subtaskTypes, `SELECT t.id FROM issue_types t JOIN projects p ON p.id = t.project_id
		WHERE t.level = 'subtask' AND p.workspace_id = ?`, workspaceID); err != nil {
		return out, err
	}
	top, counts := together(found, func(is Issue) (string, string, int64) {
		parent := ""
		if slices.Contains(subtaskTypes, is.TypeID) {
			parent = deref(is.ParentID)
		}
		return is.ID, parent, *is.DeletedAt
	})
	if err := s.forCaller(ctx, q, a, top); err != nil {
		return out, err
	}
	for i, is := range top {
		out.Issues = append(out.Issues, TrashedIssue{is, counts[i]})
	}
	pages := filter{args: []any{a.UserID}}
	pages.add("sp.workspace_id = ?", workspaceID)
	pages.add("pg.deleted_at IS NOT NULL")
	pages.add(pageVisible)
	pages.add(draftVisible)
	if a.limited() {
		pages.in("sp.project_id", a.Projects)
	}
	if err := s.outsidePageFilter(ctx, q, a, &pages, "pg.id"); err != nil {
		return out, err
	}
	var nodes []PageNode
	if err := q.Select(ctx, &nodes, `SELECT `+nodeColumns+` FROM pages pg `+pageJoins+` WHERE `+pages.String()+` ORDER BY pg.deleted_at DESC, pg.id`, pages.args...); err != nil {
		return out, err
	}
	if err := s.pageStates(ctx, q, a, nodesOf(nodes)...); err != nil {
		return out, err
	}
	topPages, counts := together(nodes, func(p PageNode) (string, string, int64) { return p.ID, deref(p.ParentID), *p.DeletedAt })
	for i, p := range topPages {
		out.Pages = append(out.Pages, TrashedPage{p, counts[i]})
	}
	return out, nil
}
