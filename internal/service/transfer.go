package service

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/ics"
	"github.com/emresimseeek/kura/internal/recurrence"
	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// Download is a file to send. Access has been checked when it is returned.
type Download struct {
	Name, Type string
	Write      func(io.Writer) error
}

// The JSON export. IDs only connect its rows; an import makes new ones.

type dump struct {
	Format      string        `json:"format"`
	Version     int           `json:"version"`
	Project     dumpProject   `json:"project"`
	Statuses    []Status      `json:"statuses"`
	Types       []IssueType   `json:"types"`
	Transitions []Transition  `json:"transitions"`
	Fields      []CustomField `json:"fields"`
	Labels      []dumpLabel   `json:"labels"`
	Sprints     []dumpSprint  `json:"sprints"`
	Releases    []dumpRelease `json:"releases"`
	People      []dumpPerson  `json:"people"`
	Issues      []dumpIssue   `json:"issues"`
	Links       []dumpLink    `json:"links"`
	Comments    []dumpComment `json:"comments"`
	TimeEntries []dumpTime    `json:"time_entries"`
	Handovers   []Handover    `json:"handovers"`
	Questions   []Question    `json:"questions"`
	Pages       []dumpPage    `json:"pages"`
	Templates   []dumpTmpl    `json:"templates"`
	// IssueTemplates and what they have are not in files from before there were any.
	IssueTemplates []dumpIssueTmpl `json:"issue_templates"`
	// Standards are the project's own ones.
	Standards []dumpStandard `json:"standards"`
}

type dumpStandard struct {
	TypeID string `json:"type_id"`
	Standard
}

type dumpProject struct {
	ID             string `db:"id" json:"id"`
	WorkspaceID    string `db:"workspace_id" json:"workspace_id"`
	Key            string `db:"key" json:"key"`
	Name           string `db:"name" json:"name"`
	Description    string `db:"description" json:"description"`
	Icon           string `db:"icon" json:"icon"`
	Visibility     string `db:"visibility" json:"visibility"`
	SprintsEnabled bool   `db:"sprints_enabled" json:"sprints_enabled"`
	AgentApproval  bool   `db:"agent_approval" json:"agent_approval"`
	ReleaseAuto    bool   `db:"release_auto" json:"release_auto"`
	// AgentQuietMinutes is null in files from before there was such a time.
	AgentQuietMinutes *int64 `db:"agent_quiet_minutes" json:"agent_quiet_minutes"`
	AgentTakeBack     bool   `db:"agent_take_back" json:"agent_take_back"`
	// These three are empty in files from before Kura did them by itself.
	ParentDone       string `db:"parent_done" json:"parent_done"`
	ArchiveAfterDays int64  `db:"archive_after_days" json:"archive_after_days"`
	SprintsAuto      bool   `db:"sprints_auto" json:"sprints_auto"`
	AgentText        string `db:"agent_text" json:"agent_text"`
	Standards        string `db:"standards" json:"standards"`
	// Dates is empty in files from before there was such a switch.
	Dates           string `db:"dates" json:"dates"`
	DatesSince      *int64 `db:"dates_since" json:"dates_since"`
	Rank            string `db:"rank" json:"rank"`
	NextIssueNumber int64  `db:"next_issue_number" json:"next_issue_number"`
	ArchivedAt      *int64 `db:"archived_at" json:"archived_at"`
	CreatedAt       int64  `db:"created_at" json:"created_at"`
	UpdatedAt       int64  `db:"updated_at" json:"updated_at"`
}

type dumpLabel struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"workspace_id"`
	Name        string `db:"name" json:"name"`
	Color       string `db:"color" json:"color"`
}

type dumpSprint struct {
	ID        string  `db:"id" json:"id"`
	ProjectID string  `db:"project_id" json:"project_id"`
	Name      string  `db:"name" json:"name"`
	Goal      string  `db:"goal" json:"goal"`
	State     string  `db:"state" json:"state"`
	StartDate *string `db:"start_date" json:"start_date"`
	EndDate   *string `db:"end_date" json:"end_date"`
	StartedAt *int64  `db:"started_at" json:"started_at"`
	ClosedAt  *int64  `db:"closed_at" json:"closed_at"`
	Rank      string  `db:"rank" json:"rank"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

type dumpRelease struct {
	ID          string  `db:"id" json:"id"`
	ProjectID   string  `db:"project_id" json:"project_id"`
	Name        string  `db:"name" json:"name"`
	Notes       string  `db:"notes" json:"notes"`
	State       string  `db:"state" json:"state"`
	ReleaseDate *string `db:"release_date" json:"release_date"`
	ReleasedAt  *int64  `db:"released_at" json:"released_at"`
	Rank        string  `db:"rank" json:"rank"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	// GitHub is only for whoever reads the file. An import connects nothing.
	GitHub *dumpGitHub `db:"-" json:"github,omitempty"`
}

// dumpGitHub says where a release is public.
type dumpGitHub struct {
	Tag         string `json:"tag"`
	URL         string `json:"url"`
	PublishedAt *int64 `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
}

type dumpPerson struct {
	ID    string  `db:"id" json:"id"`
	Name  string  `db:"name" json:"name"`
	Email *string `db:"email" json:"email"`
}

type dumpIssue struct {
	ID          string   `db:"id" json:"id"`
	Number      int64    `db:"number" json:"number"`
	Key         string   `db:"-" json:"key"`
	TypeID      string   `db:"type_id" json:"type_id"`
	ParentID    *string  `db:"parent_id" json:"parent_id"`
	StatusID    string   `db:"status_id" json:"status_id"`
	SprintID    *string  `db:"sprint_id" json:"sprint_id"`
	Title       string   `db:"title" json:"title"`
	Description string   `db:"description" json:"description"`
	Priority    string   `db:"priority" json:"priority"`
	AssigneeID  *string  `db:"assignee_id" json:"assignee_id"`
	ReporterID  *string  `db:"reporter_id" json:"reporter_id"`
	Imported    *string  `db:"imported_name" json:"imported_name"`
	Estimate    *float64 `db:"estimate" json:"estimate"`
	StartDate   *string  `db:"start_date" json:"start_date"`
	DueDate     *string  `db:"due_date" json:"due_date"`
	Recurrence  *string  `db:"recurrence" json:"recurrence"`
	Rank        string   `db:"rank" json:"rank"`
	Revision    int64    `db:"revision" json:"revision"`
	ResolvedAt  *int64   `db:"resolved_at" json:"resolved_at"`
	ArchivedAt  *int64   `db:"archived_at" json:"archived_at"`
	CreatedAt   int64    `db:"created_at" json:"created_at"`
	UpdatedAt   int64    `db:"updated_at" json:"updated_at"`
	// Outside says that the text is by a stranger, so that no agent chooses the copy itself.
	Outside    bool           `db:"outside" json:"outside"`
	LabelIDs   []string       `db:"-" json:"label_ids"`
	ReleaseIDs []string       `db:"-" json:"release_ids"`
	Fields     map[string]any `db:"-" json:"fields"`
	URLs       []IssueURL     `db:"-" json:"urls"`
}

type dumpLink struct {
	ID        string  `db:"id" json:"id"`
	SourceID  string  `db:"source_id" json:"source_id"`
	TargetID  string  `db:"target_id" json:"target_id"`
	Kind      string  `db:"kind" json:"kind"`
	CreatedBy *string `db:"created_by" json:"created_by"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
	// ResolvedAt is that of the source when it was finished as a duplicate of the target.
	ResolvedAt *int64 `db:"resolved_at" json:"resolved_at"`
}

type dumpComment struct {
	ID         string  `db:"id" json:"id"`
	IssueID    *string `db:"issue_id" json:"issue_id"`
	PageID     *string `db:"page_id" json:"page_id"`
	ParentID   *string `db:"parent_id" json:"parent_id"`
	AuthorID   *string `db:"author_id" json:"author_id"`
	Imported   *string `db:"imported_name" json:"imported_name"`
	Body       string  `db:"body" json:"body"`
	ResolvedAt *int64  `db:"resolved_at" json:"resolved_at"`
	EditedAt   *int64  `db:"edited_at" json:"edited_at"`
	CreatedAt  int64   `db:"created_at" json:"created_at"`
}

type dumpTime struct {
	ID        string  `db:"id" json:"id"`
	IssueID   string  `db:"issue_id" json:"issue_id"`
	UserID    *string `db:"user_id" json:"user_id"`
	Imported  *string `db:"imported_name" json:"imported_name"`
	Note      string  `db:"note" json:"note"`
	StartedAt int64   `db:"started_at" json:"started_at"`
	EndedAt   *int64  `db:"ended_at" json:"ended_at"`
	Seconds   int64   `db:"seconds" json:"seconds"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

type dumpPage struct {
	ID         string          `db:"id" json:"id"`
	ParentID   *string         `db:"parent_id" json:"parent_id"`
	Title      string          `db:"title" json:"title"`
	Icon       string          `db:"icon" json:"icon"`
	Body       string          `db:"body" json:"body"`
	State      string          `db:"state" json:"state"`
	Rank       string          `db:"rank" json:"rank"`
	Revision   int64           `db:"revision" json:"revision"`
	TemplateID *string         `db:"template_id" json:"template_id"`
	ReplacedBy *string         `db:"replaced_by" json:"replaced_by"`
	CreatedBy  *string         `db:"created_by" json:"created_by"`
	UpdatedBy  *string         `db:"updated_by" json:"updated_by"`
	ArchivedAt *int64          `db:"archived_at" json:"archived_at"`
	CreatedAt  int64           `db:"created_at" json:"created_at"`
	UpdatedAt  int64           `db:"updated_at" json:"updated_at"`
	LabelIDs   []string        `db:"-" json:"label_ids"`
	Issues     []dumpPageIssue `db:"-" json:"issues"`
	Revisions  []dumpRevision  `db:"-" json:"revisions"`
	// Confirmed is only for whoever reads the file. Nobody confirmed the page of an import.
	Confirmed         *Confirmation `db:"-" json:"confirmed"`
	ConfirmedAt       *int64        `db:"confirmed_at" json:"-"`
	ConfirmedBy       *string       `db:"confirmed_by" json:"-"`
	ConfirmedRevision *int64        `db:"confirmed_revision" json:"-"`
}

type dumpPageIssue struct {
	PageID    string `db:"page_id" json:"-"`
	IssueID   string `db:"issue_id" json:"id"`
	Origin    string `db:"origin" json:"origin"`
	CreatedAt int64  `db:"created_at" json:"created_at"`
}

type dumpRevision struct {
	PageID    string  `db:"page_id" json:"-"`
	Revision  int64   `db:"revision" json:"revision"`
	Title     string  `db:"title" json:"title"`
	Body      string  `db:"body" json:"body"`
	AuthorID  *string `db:"author_id" json:"author_id"`
	Imported  *string `db:"imported_name" json:"imported_name"`
	Note      string  `db:"note" json:"note"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

type dumpTmpl struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"workspace_id"`
	ProjectID   string `db:"project_id" json:"project_id"`
	Name        string `db:"name" json:"name"`
	Icon        string `db:"icon" json:"icon"`
	Body        string `db:"body" json:"body"`
	Rank        string `db:"rank" json:"rank"`
	CreatedAt   int64  `db:"created_at" json:"created_at"`
	UpdatedAt   int64  `db:"updated_at" json:"updated_at"`

	SectionsRaw string            `db:"required_sections" json:"-"`
	Sections    []StandardSection `db:"-" json:"sections"`
}

// dumpIssueTmpl is an issue template. Its issues are as in the table, where each thing they
// point at has its name beside it.
type dumpIssueTmpl struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Issue     templateIssue   `json:"issue"`
	SubIssues []templateIssue `json:"sub_issues"`
	IsDefault bool            `json:"is_default"`
	Rank      string          `json:"rank"`
	CreatedAt int64           `json:"created_at"`
	UpdatedAt int64           `json:"updated_at"`
}

// all are the topmost issue and those below it.
func (t *dumpIssueTmpl) all() []*templateIssue {
	out := []*templateIssue{&t.Issue}
	for i := range t.SubIssues {
		out = append(out, &t.SubIssues[i])
	}
	return out
}

// Export

// ExportProject returns a project as json, csv or markdown.
func (s *Service) ExportProject(ctx context.Context, a Actor, id, format string) (Download, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, id, canRead)
	if err != nil {
		return Download{}, err
	}
	m, err := s.membership(ctx, q, a, acc.Project.WorkspaceID)
	if err != nil {
		return Download{}, err
	}
	emails := m.seesEmails()
	// Drafts are only for people who can write.
	drafts := acc.Level >= canWrite
	name := acc.Project.Key
	switch format {
	case "json":
		d, err := s.dumpOf(ctx, q, id, emails, drafts)
		if err != nil {
			return Download{}, err
		}
		return Download{name + ".json", "application/json", func(w io.Writer) error { return json.NewEncoder(w).Encode(d) }}, nil
	case "csv":
		d, err := s.dumpOf(ctx, q, id, emails, drafts)
		if err != nil {
			return Download{}, err
		}
		return Download{name + ".csv", "text/csv; charset=utf-8", d.writeCSV}, nil
	case "markdown":
		var spaceID string
		if err := q.Get(ctx, &spaceID, `SELECT id FROM spaces WHERE project_id = ?`, id); err != nil {
			return Download{}, orNotFound(err)
		}
		return s.wikiZip(ctx, q, spaceID, name+"-wiki.zip", drafts)
	}
	return Download{}, invalid("The format must be csv, json or markdown")
}

// ExportSpace returns the pages of one wiki as a ZIP of Markdown files.
func (s *Service) ExportSpace(ctx context.Context, a Actor, id string) (Download, error) {
	q := s.DB.Q()
	sp, err := s.space(ctx, q, a, id, canRead)
	if err != nil {
		return Download{}, err
	}
	var access level
	if sp.ProjectID != nil {
		acc, err := s.project(ctx, q, a, *sp.ProjectID, canRead)
		if err != nil {
			return Download{}, err
		}
		access = acc.Level
	} else {
		role, err := s.workspaceRole(ctx, q, a, sp.WorkspaceID, canRead)
		if err != nil {
			return Download{}, err
		}
		access = workspaceLevel(role)
	}
	name := firstNonEmpty(slugify(sp.Name), "wiki")
	return s.wikiZip(ctx, q, id, name+"-wiki.zip", access >= canWrite)
}

func (s *Service) dumpOf(ctx context.Context, q *store.Q, id string, emails, drafts bool) (*dump, error) {
	d := &dump{Format: "kura", Version: 1, Statuses: []Status{}, Types: []IssueType{}, Transitions: []Transition{}, Labels: []dumpLabel{},
		Sprints: []dumpSprint{}, Releases: []dumpRelease{}, People: []dumpPerson{}, Issues: []dumpIssue{}, Links: []dumpLink{},
		Comments: []dumpComment{}, TimeEntries: []dumpTime{}, Handovers: []Handover{}, Pages: []dumpPage{}, Templates: []dumpTmpl{}, IssueTemplates: []dumpIssueTmpl{}, Standards: []dumpStandard{}}
	err := q.Get(ctx, &d.Project, `SELECT id, workspace_id, key, name, description, icon, visibility, sprints_enabled, agent_approval, release_auto,
		agent_quiet_minutes, agent_take_back, parent_done, archive_after_days, sprints_auto, agent_text, standards, dates, dates_since, rank, next_issue_number, archived_at, created_at, updated_at FROM projects WHERE id = ?`, id)
	if err != nil {
		return nil, orNotFound(err)
	}
	if d.Fields, err = projectFields(ctx, q, id); err != nil {
		return nil, err
	}

	// Rows that hang on an issue or page follow only what is not in the trash.
	const liveIssues = `SELECT id FROM issues WHERE project_id = ? AND deleted_at IS NULL`
	shown := publishedOnly(drafts)
	livePages := `SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ? AND pg.deleted_at IS NULL` + shown
	var labels, releases []struct {
		IssueID string `db:"issue_id"`
		ID      string `db:"id"`
	}
	var values []struct {
		IssueID string `db:"issue_id"`
		FieldID string `db:"field_id"`
		Value   string `db:"value"`
	}
	var pageLabels []struct {
		PageID string `db:"page_id"`
		ID     string `db:"id"`
	}
	var urls []IssueURL
	var origins []struct {
		ID        string `db:"id"`
		IssueID   string `db:"issue_id"`
		URL       string `db:"url"`
		Repo      string `db:"repo"`
		Number    int64  `db:"number"`
		CreatedAt int64  `db:"created_at"`
	}
	var pageIssues []dumpPageIssue
	var revisions []dumpRevision
	var issueTemplates []templateRow
	for _, l := range []struct {
		dest  any
		query string
		args  []any
	}{
		{&d.Statuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank, id`, []any{id}},
		{&d.Types, `SELECT * FROM issue_types WHERE project_id = ? ORDER BY rank, id`, []any{id}},
		{&d.Transitions, `SELECT * FROM status_transitions WHERE project_id = ? ORDER BY id`, []any{id}},
		{&d.Labels, `SELECT id, workspace_id, name, color FROM labels WHERE id IN (SELECT label_id FROM issue_labels WHERE issue_id IN (` + liveIssues + `))
			OR id IN (SELECT label_id FROM page_labels WHERE page_id IN (` + livePages + `)) ORDER BY name, id`, []any{id, id}},
		{&d.Sprints, `SELECT id, project_id, name, goal, state, start_date, end_date, started_at, closed_at, rank, created_at
			FROM sprints WHERE project_id = ? ORDER BY rank, id`, []any{id}},
		{&d.Releases, `SELECT id, project_id, name, notes, state, release_date, released_at, rank, created_at
			FROM releases WHERE project_id = ? ORDER BY rank, id`, []any{id}},
		{&d.Issues, `SELECT id, number, type_id, parent_id, status_id, sprint_id, title, description, priority, assignee_id, reporter_id, imported_name, estimate,
			start_date, due_date, recurrence, rank, revision, resolved_at, archived_at, created_at, updated_at, NOT (` + notOutside + `) AS outside
			FROM issues i WHERE project_id = ? AND deleted_at IS NULL ORDER BY number`, []any{id}},
		{&labels, `SELECT issue_id, label_id AS id FROM issue_labels WHERE issue_id IN (` + liveIssues + `)`, []any{id}},
		{&releases, `SELECT issue_id, release_id AS id FROM issue_releases WHERE kind = 'fixes' AND issue_id IN (` + liveIssues + `)`, []any{id}},
		{&values, `SELECT issue_id, field_id, value FROM custom_field_values WHERE issue_id IN (` + liveIssues + `)`, []any{id}},
		{&urls, `SELECT * FROM issue_urls WHERE issue_id IN (` + liveIssues + `) ORDER BY id`, []any{id}},
		{&origins, `SELECT gi.id, gi.issue_id, gi.url, gi.number, gi.created_at, gr.name AS repo FROM git_issues gi JOIN project_repos pr ON pr.id = gi.project_repo_id
			JOIN git_repos gr ON gr.id = pr.repo_id WHERE gi.issue_id IN (` + liveIssues + `) ORDER BY gi.id`, []any{id}},
		// Joined, because SQLite tries all pairs of two lists.
		{&d.Links, `SELECT l.id, l.source_id, l.target_id, l.kind, l.created_by, l.created_at, l.resolved_at
			FROM issue_links l JOIN issues a ON a.id = l.source_id JOIN issues b ON b.id = l.target_id
			WHERE a.project_id = ? AND a.deleted_at IS NULL AND b.project_id = ? AND b.deleted_at IS NULL ORDER BY l.id`, []any{id, id}},
		{&d.Comments, `SELECT id, issue_id, page_id, parent_id, author_id, imported_name, body, resolved_at, edited_at, created_at FROM comments
			WHERE issue_id IN (` + liveIssues + `) OR page_id IN (` + livePages + `) ORDER BY id`, []any{id, id}},
		{&d.TimeEntries, `SELECT id, issue_id, user_id, imported_name, note, started_at, ended_at, seconds, created_at FROM time_entries
			WHERE ended_at IS NOT NULL AND issue_id IN (` + liveIssues + `) ORDER BY id`, []any{id}},
		{&d.Handovers, `SELECT ` + handoverColumns + ` FROM handovers WHERE issue_id IN (` + liveIssues + `) ORDER BY id`, []any{id}},
		{&d.Pages, `SELECT pg.id, pg.parent_id, pg.title, pg.icon, pg.body, pg.state, pg.rank, pg.revision, pg.template_id, pg.replaced_by, pg.created_by, pg.updated_by,
			pg.confirmed_at, pg.confirmed_by, pg.confirmed_revision,
			pg.archived_at, pg.created_at, pg.updated_at FROM pages pg JOIN spaces sp ON sp.id = pg.space_id
			WHERE sp.project_id = ? AND pg.deleted_at IS NULL` + shown + ` ORDER BY pg.rank, pg.id`, []any{id}},
		{&pageLabels, `SELECT page_id, label_id AS id FROM page_labels WHERE page_id IN (` + livePages + `)`, []any{id}},
		{&pageIssues, `SELECT pi.page_id, pi.issue_id, pi.origin, pi.created_at FROM page_issues pi JOIN issues i ON i.id = pi.issue_id
			WHERE pi.page_id IN (` + livePages + `) AND i.project_id = ? AND i.deleted_at IS NULL ORDER BY i.number`, []any{id, id}},
		{&revisions, `SELECT page_id, revision, title, body, author_id, imported_name, note, created_at FROM page_revisions
			WHERE page_id IN (` + livePages + `) ORDER BY page_id, revision`, []any{id}},
		{&d.Templates, `SELECT id, workspace_id, project_id, name, icon, body, required_sections, rank, created_at, updated_at FROM page_templates
			WHERE project_id = ? ORDER BY rank, id`, []any{id}},
		{&issueTemplates, `SELECT * FROM issue_templates WHERE project_id = ? ORDER BY rank, id`, []any{id}},
	} {
		if err := q.Select(ctx, l.dest, l.query, l.args...); err != nil {
			return nil, err
		}
	}

	shipped := make([]Release, len(d.Releases))
	for i, r := range d.Releases {
		shipped[i].ID = r.ID
	}
	if err := attachGit(ctx, q, shipped, `JOIN releases r ON r.id = g.release_id WHERE r.project_id = ?`, id); err != nil {
		return nil, err
	}
	for i, r := range shipped {
		if r.link != nil && r.link.out() {
			d.Releases[i].GitHub = &dumpGitHub{r.link.Tag, r.link.URL, r.link.PublishedAt, r.link.Prerelease}
		}
	}

	if d.Questions, err = selectQuestions(ctx, q, `WHERE issue_id IN (`+liveIssues+`) ORDER BY id`, id); err != nil {
		return nil, err
	}

	at := Project{ID: id, WorkspaceID: d.Project.WorkspaceID}
	if err := q.Get(ctx, &at.StandardsFrom, `SELECT standards_from FROM projects WHERE id = ?`, id); err != nil {
		return nil, err
	}
	standards, err := projectStandards(ctx, q, at)
	if err != nil {
		return nil, err
	}
	for _, st := range standards {
		if deref(st.Source) == "project" {
			d.Standards = append(d.Standards, dumpStandard{st.TypeID, st.Standard})
		}
	}
	templates := map[string]bool{}
	for i := range d.Templates {
		t := &d.Templates[i]
		t.Sections, templates[t.ID] = sectionsOf(t.Body, fromJSON[[]string](t.SectionsRaw)), true
	}

	if err := d.addIssueTemplates(ctx, q, issueTemplates); err != nil {
		return nil, err
	}

	d.leaveStrays()

	// Lists follow the order of what they point to, which an import keeps.
	position := map[string]int{}
	for i, l := range d.Labels {
		position[l.ID] = i
	}
	for i, r := range d.Releases {
		position[r.ID] = i
	}
	byPosition := func(a, b string) int { return cmp.Compare(position[a], position[b]) }
	issues := map[string]*dumpIssue{}
	present := map[string]bool{}
	for i := range d.Issues {
		is := &d.Issues[i]
		is.Key, is.LabelIDs, is.ReleaseIDs, is.Fields = issueKey(d.Project.Key, is.Number), []string{}, []string{}, map[string]any{}
		is.URLs = []IssueURL{}
		issues[is.ID], present[is.ID] = is, true
	}
	for i := range d.Issues {
		if p := d.Issues[i].ParentID; p != nil && !present[*p] {
			d.Issues[i].ParentID = nil
		}
	}
	// Rows can appear between two queries, so those of unknown owners are skipped.
	for _, l := range labels {
		if is := issues[l.IssueID]; is != nil {
			is.LabelIDs = append(is.LabelIDs, l.ID)
		}
	}
	for _, r := range releases {
		if is := issues[r.IssueID]; is != nil {
			is.ReleaseIDs = append(is.ReleaseIDs, r.ID)
		}
	}
	for _, v := range values {
		if is := issues[v.IssueID]; is != nil {
			is.Fields[v.FieldID] = fromJSON[any](v.Value)
		}
	}
	for _, u := range urls {
		if is := issues[u.IssueID]; is != nil {
			is.URLs = append(is.URLs, u)
		}
	}
	// Where an issue is from. An import makes an ordinary link of it.
	for _, g := range origins {
		if is := issues[g.IssueID]; is != nil && !slices.ContainsFunc(is.URLs, func(u IssueURL) bool { return u.URL == g.URL }) {
			is.URLs = append(is.URLs, IssueURL{ID: g.ID, IssueID: g.IssueID, Kind: "link", URL: g.URL, Title: g.Repo + " #" + strconv.FormatInt(g.Number, 10), CreatedAt: g.CreatedAt})
		}
	}
	for _, is := range d.Issues {
		slices.SortFunc(is.LabelIDs, byPosition)
		slices.SortFunc(is.ReleaseIDs, byPosition)
	}
	pages := map[string]*dumpPage{}
	for i := range d.Pages {
		p := &d.Pages[i]
		p.LabelIDs, p.Issues, p.Revisions = []string{}, []dumpPageIssue{}, []dumpRevision{}
		pages[p.ID] = p
	}
	for i := range d.Pages {
		if p := d.Pages[i].ParentID; p != nil && pages[*p] == nil {
			d.Pages[i].ParentID = nil
		}
		if t := d.Pages[i].TemplateID; t != nil && !templates[*t] {
			d.Pages[i].TemplateID = nil
		}
		p := &d.Pages[i]
		if p.ReplacedBy != nil && pages[*p.ReplacedBy] == nil {
			// It is in another wiki or the trash, or a draft that the caller does not see.
			p.ReplacedBy = nil
		}
		if p.ConfirmedAt != nil && p.ConfirmedRevision != nil {
			p.Confirmed = &Confirmation{p.ConfirmedBy, *p.ConfirmedAt, *p.ConfirmedRevision, p.Revision > *p.ConfirmedRevision}
		}
	}
	for _, l := range pageLabels {
		if p := pages[l.PageID]; p != nil {
			p.LabelIDs = append(p.LabelIDs, l.ID)
		}
	}
	for _, p := range pages {
		slices.SortFunc(p.LabelIDs, byPosition)
	}
	for _, v := range pageIssues {
		if p := pages[v.PageID]; p != nil {
			p.Issues = append(p.Issues, v)
		}
	}
	for _, r := range revisions {
		if p := pages[r.PageID]; p != nil {
			p.Revisions = append(p.Revisions, r)
		}
	}

	return d, s.dumpPeople(ctx, q, d, emails)
}

// addIssueTemplates adds the templates, and the labels that only they have.
func (d *dump) addIssueTemplates(ctx context.Context, q *store.Q, rows []templateRow) error {
	known := map[string]bool{}
	for _, l := range d.Labels {
		known[l.ID] = true
	}
	var more []string
	for _, r := range rows {
		t := dumpIssueTmpl{r.ID, r.Name, r.top(), orEmpty(r.children()), r.IsDefault, r.Rank, r.CreatedAt, r.UpdatedAt}
		for _, is := range t.all() {
			for _, l := range is.Labels {
				if !known[l.ID] {
					known[l.ID], more = true, append(more, l.ID)
				}
			}
		}
		d.IssueTemplates = append(d.IssueTemplates, t)
	}
	if len(more) == 0 {
		return nil
	}
	var labels []dumpLabel
	err := q.SelectIn(ctx, &labels, `SELECT id, workspace_id, name, color FROM labels WHERE id IN (?) ORDER BY name, id`, more)
	d.Labels = append(d.Labels, labels...)
	return err
}

// leaveStrays drops what belongs to an issue or page that appeared after those
// were read, or was made without them. An import refuses a file with such rows.
func (d *dump) leaveStrays() {
	issues, pages := map[string]bool{}, map[string]bool{}
	for _, is := range d.Issues {
		issues[is.ID] = true
	}
	for _, p := range d.Pages {
		pages[p.ID] = true
	}
	d.Links = slices.DeleteFunc(d.Links, func(l dumpLink) bool { return !issues[l.SourceID] || !issues[l.TargetID] })
	d.Comments = slices.DeleteFunc(d.Comments, func(c dumpComment) bool { return !issues[deref(c.IssueID)] && !pages[deref(c.PageID)] })
	d.TimeEntries = slices.DeleteFunc(d.TimeEntries, func(t dumpTime) bool { return !issues[t.IssueID] })
	d.Handovers = slices.DeleteFunc(d.Handovers, func(h Handover) bool { return !issues[h.IssueID] })
	d.Questions = slices.DeleteFunc(d.Questions, func(x Question) bool { return !issues[x.IssueID] })
}

// dumpPeople lists everyone the export names.
func (s *Service) dumpPeople(ctx context.Context, q *store.Q, d *dump, emails bool) error {
	ids, mentioned := map[string]bool{}, []string{}
	add := func(p ...*string) {
		for _, id := range p {
			if id != nil {
				ids[*id] = true
			}
		}
	}
	mentions := func(text string) { mentioned = append(mentioned, refs.Parse(text).UserIDs...) }
	userFields := map[string]bool{}
	for _, f := range d.Fields {
		if f.Type == "user" {
			userFields[f.ID] = true
			if v, ok := f.DefaultValue.(string); ok {
				add(&v)
			}
		}
	}
	for _, is := range d.Issues {
		add(is.AssigneeID, is.ReporterID)
		mentions(is.Description)
		for field, v := range is.Fields {
			if v, ok := v.(string); ok && userFields[field] {
				add(&v)
			}
		}
		for _, u := range is.URLs {
			add(u.CreatedBy)
		}
	}
	for _, l := range d.Links {
		add(l.CreatedBy)
	}
	for _, c := range d.Comments {
		add(c.AuthorID)
		mentions(c.Body)
	}
	for _, t := range d.TimeEntries {
		add(t.UserID)
	}
	for _, h := range d.Handovers {
		add(h.AuthorID)
	}
	for _, x := range d.Questions {
		add(x.AskedBy, x.AnsweredBy)
	}
	for i := range d.IssueTemplates {
		for _, is := range d.IssueTemplates[i].all() {
			if is.Assignee != nil {
				add(&is.Assignee.ID)
			}
			mentions(is.Description)
			for _, f := range is.Fields {
				if v, ok := f.Value.(string); ok && userFields[f.ID] {
					add(&v)
				}
			}
		}
	}
	for _, p := range d.Pages {
		add(p.CreatedBy, p.UpdatedBy, p.ConfirmedBy)
		mentions(p.Body)
		for _, r := range p.Revisions {
			add(r.AuthorID)
		}
	}
	// A mention can name anyone, so only members count beyond those in the rows.
	var members []string
	if err := q.Select(ctx, &members, `SELECT user_id FROM workspace_members WHERE workspace_id = ?`, d.Project.WorkspaceID); err != nil {
		return err
	}
	for _, id := range mentioned {
		if slices.Contains(members, id) {
			ids[id] = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var found []dumpPerson
	err := q.SelectIn(ctx, &found, `SELECT id, name, email FROM users WHERE id IN (?) ORDER BY name, id`, slices.Sorted(maps.Keys(ids)))
	if !emails {
		for i := range found {
			found[i].Email = nil
		}
	}
	d.People = orEmpty(found)
	names := map[string]string{}
	for _, p := range found {
		names[p.ID] = p.Name
	}
	// The table has only their IDs, and where the file goes they can mean nobody.
	for i := range d.IssueTemplates {
		for _, is := range d.IssueTemplates[i].all() {
			if is.Assignee != nil {
				is.Assignee.Name = cmp.Or(names[is.Assignee.ID], is.Assignee.Name)
			}
		}
	}
	return err
}

// CSV

var csvHeader = []string{"key", "title", "description", "type", "status", "priority", "assignee_email", "parent_key", "sprint",
	"estimate", "start_date", "due_date", "labels"}

const formulaStarts = "=+-@\t\r"

// csvCell stops spreadsheets from running a cell as a formula.
func csvCell(v string) string {
	if v != "" && strings.ContainsRune(formulaStarts, rune(v[0])) {
		return "'" + v
	}
	return v
}

func csvValue(v string) string {
	if len(v) > 1 && v[0] == '\'' && strings.ContainsRune(formulaStarts, rune(v[1])) {
		return v[1:]
	}
	return v
}

func (d *dump) writeCSV(w io.Writer) error {
	names := map[string]string{}
	for _, t := range d.Types {
		names[t.ID] = t.Name
	}
	for _, st := range d.Statuses {
		names[st.ID] = st.Name
	}
	for _, sp := range d.Sprints {
		names[sp.ID] = sp.Name
	}
	for _, l := range d.Labels {
		names[l.ID] = l.Name
	}
	for _, p := range d.People {
		names[p.ID] = deref(p.Email)
	}
	for _, is := range d.Issues {
		names[is.ID] = is.Key
	}
	out := csv.NewWriter(w)
	if err := out.Write(csvHeader); err != nil {
		return err
	}
	for _, is := range d.Issues {
		estimate := ""
		if is.Estimate != nil {
			estimate = strconv.FormatFloat(*is.Estimate, 'f', -1, 64)
		}
		labels := make([]string, len(is.LabelIDs))
		for i, id := range is.LabelIDs {
			labels[i] = names[id]
		}
		row := []string{is.Key, is.Title, is.Description, names[is.TypeID], names[is.StatusID], is.Priority, names[deref(is.AssigneeID)],
			names[deref(is.ParentID)], names[deref(is.SprintID)], estimate, deref(is.StartDate), deref(is.DueDate), strings.Join(labels, ",")}
		for i := range row {
			row[i] = csvCell(row[i])
		}
		if err := out.Write(row); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

// Markdown

type zipPage struct {
	ID        string  `db:"id"`
	ParentID  *string `db:"parent_id"`
	Title     string  `db:"title"`
	Body      string  `db:"body"`
	Archived  bool    `db:"archived"`
	UpdatedAt int64   `db:"updated_at"`
}

var reservedNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)

// safeName turns a title into a file name that works on every system.
func safeName(title string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\<>:"|?*`, r) {
			return '-'
		}
		return r
	}, strings.ToValidUTF8(title, ""))
	for len(name) > 120 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	name = strings.Trim(name, " .")
	if reservedNames.MatchString(name) {
		name = "_" + name
	}
	return firstNonEmpty(name, "Untitled")
}

// freeName adds a number until both the page's file and its folder are unused,
// ignoring case.
func freeName(taken map[string]bool, base string) string {
	name := base
	for n := 2; taken[strings.ToLower(name)] || taken[strings.ToLower(name)+".md"]; n++ {
		name = base + " " + strconv.Itoa(n)
	}
	taken[strings.ToLower(name)], taken[strings.ToLower(name)+".md"] = true, true
	return name
}

var localLink = regexp.MustCompile(`\]\((/(p|i|u|api/v1/files)/([A-Za-z0-9_-]+)[^)\s]*)`)

func relativeLink(from, to string) string {
	a, b := strings.Split(path.Dir(from), "/"), strings.Split(to, "/")
	if a[0] == "." {
		a = nil
	}
	n := 0
	for n < len(a) && n < len(b)-1 && a[n] == b[n] {
		n++
	}
	var parts []string
	for range a[n:] {
		parts = append(parts, "..")
	}
	for _, p := range b[n:] {
		parts = append(parts, url.PathEscape(p))
	}
	return strings.Join(parts, "/")
}

// publishedOnly narrows a query on pages pg for people who cannot see drafts.
func publishedOnly(drafts bool) string {
	if drafts {
		return ""
	}
	return ` AND pg.state = 'published'`
}

// wikiZip writes each page as Title.md, with the pages below it in a folder
// of the same name, and the files of the pages under _files. Archived pages
// form a tree of their own under _archived.
func (s *Service) wikiZip(ctx context.Context, q *store.Q, spaceID, name string, drafts bool) (Download, error) {
	var pages []zipPage
	if err := q.Select(ctx, &pages, `SELECT pg.id, pg.parent_id, pg.title, pg.body, pg.archived_at IS NOT NULL AS archived, pg.updated_at FROM pages pg
		WHERE pg.space_id = ? AND pg.deleted_at IS NULL`+publishedOnly(drafts)+` ORDER BY pg.rank, pg.id`, spaceID); err != nil {
		return Download{}, err
	}
	var attached []File
	if err := q.Select(ctx, &attached, `SELECT f.* FROM files f JOIN pages pg ON pg.id = f.page_id
		WHERE pg.space_id = ? AND pg.deleted_at IS NULL`+publishedOnly(drafts)+` ORDER BY f.id`, spaceID); err != nil {
		return Download{}, err
	}

	// archived holds which of the exported pages are archived.
	archived := map[string]bool{}
	for _, p := range pages {
		archived[p.ID] = p.Archived
	}
	children := map[string][]zipPage{}
	var archivedTops []zipPage
	for _, p := range pages {
		parent := deref(p.ParentID)
		if in, known := archived[parent]; !known || in != p.Archived {
			parent = ""
		}
		if parent == "" && p.Archived {
			archivedTops = append(archivedTops, p)
			continue
		}
		children[parent] = append(children[parent], p)
	}
	paths := map[string]string{}
	var order []zipPage
	var place func(list []zipPage, dir string, taken map[string]bool)
	place = func(list []zipPage, dir string, taken map[string]bool) {
		for _, p := range list {
			base := freeName(taken, safeName(p.Title))
			paths[p.ID] = path.Join(dir, base+".md")
			order = append(order, p)
			place(children[p.ID], path.Join(dir, base), map[string]bool{})
		}
	}
	place(children[""], "", map[string]bool{"_files": true, "_archived": true})
	place(archivedTops, "_archived", map[string]bool{})
	filePaths := map[string]string{}
	for i, f := range attached {
		filePaths[f.ID] = path.Join("_files", strconv.Itoa(i+1), safeName(f.Name))
	}

	write := func(w io.Writer) error {
		z := zip.NewWriter(w)
		for _, p := range order {
			from := paths[p.ID]
			text := localLink.ReplaceAllStringFunc(p.Body, func(link string) string {
				m := localLink.FindStringSubmatch(link)
				to := ""
				switch m[2] {
				case "p":
					to = paths[m[3]]
				case "api/v1/files":
					to = filePaths[m[3]]
				}
				if to == "" {
					return "](" + s.Cfg.BaseURL + m[1]
				}
				// The part behind # holds the width of an image or a place in a page.
				_, fragment, found := strings.Cut(m[1], "#")
				if found {
					fragment = "#" + fragment
				}
				return "](" + relativeLink(from, to) + fragment
			})
			out, err := z.CreateHeader(zipHeader(from, p.UpdatedAt))
			if err != nil {
				return err
			}
			if _, err := io.WriteString(out, text); err != nil {
				return err
			}
		}
		for _, f := range attached {
			in, err := s.Files.Open(ctx, f.SHA256)
			if errors.Is(err, fs.ErrNotExist) {
				s.Log.Error("export: the content of a file is missing", "file", f.ID, "sha256", f.SHA256)
				continue
			}
			if err != nil {
				return err
			}
			out, err := z.CreateHeader(zipHeader(filePaths[f.ID], f.CreatedAt))
			if err == nil {
				_, err = io.Copy(out, in)
			}
			_ = in.Close()
			if err != nil {
				return err
			}
		}
		return z.Close()
	}
	return Download{name, "application/zip", write}, nil
}

func zipHeader(name string, changed int64) *zip.FileHeader {
	return &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.UnixMilli(changed)}
}

// Import

type ImportInput struct {
	// ProjectID selects a CSV import into that project.
	ProjectID string
	// Key replaces the project key of a JSON file.
	Key  string
	Data []byte
}

type ImportResult struct {
	ProjectID string `json:"project_id"`
	Created   int    `json:"created"`
	// Incomplete counts the issues and pages that lack what a standard asks for.
	Incomplete int             `json:"incomplete"`
	Failed     []ImportFailure `json:"failed"`
}

type ImportFailure struct {
	Row    int    `json:"row,omitempty"`
	ID     string `json:"id,omitempty"`
	Detail string `json:"detail"`
}

// MaxImportBytes is the size of an import file. It is read into memory whole,
// so it does not grow with the limit for uploads.
const MaxImportBytes = 64 << 20

const (
	maxImportRows   = 5000
	maxImportRecord = 100_000
	// maxImportSetup holds for each of statuses, types, fields and standards,
	// which are compared with each other.
	maxImportSetup = 1000
)

// tooLarge protects the database, which nobody else can change during an import.
func (d *dump) tooLarge() bool {
	if max(len(d.Statuses), len(d.Types), len(d.Fields), len(d.Standards)) > maxImportSetup {
		return true
	}
	records := len(d.Issues) + len(d.Pages) + len(d.Comments) + len(d.TimeEntries) + len(d.Links) + len(d.Labels) + len(d.Sprints) +
		len(d.Releases) + len(d.People) + len(d.Transitions) + len(d.Templates) + len(d.IssueTemplates) + len(d.Handovers) + len(d.Questions)
	// What only connects or fills records is small and quick to add.
	entries := 0
	for _, is := range d.Issues {
		records += len(is.URLs)
		entries += len(is.LabelIDs) + len(is.ReleaseIDs) + len(is.Fields)
	}
	for _, t := range d.IssueTemplates {
		records += len(t.SubIssues)
	}
	for _, p := range d.Pages {
		records += len(p.Revisions)
		entries += len(p.LabelIDs) + len(p.Issues)
	}
	return records > maxImportRecord || entries > 3*maxImportRecord
}

// tooDense protects the memory. A few bytes of a file can stand for a whole
// record, so what it holds is counted before it is read into records. The lists
// directly in the file hold the large ones.
func tooDense(data []byte) bool {
	const maxDepth = 100
	var lists [maxDepth]bool
	depth, records, entries, members := 0, 0, 0, 0
	add := func() {
		switch {
		case !lists[depth]:
			members++
		case depth == 2:
			records++
		default:
			entries++
		}
	}
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '"':
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
		case '[', '{':
			if depth++; depth == maxDepth {
				return true
			}
			lists[depth] = data[i] == '['
			if rest := bytes.TrimLeft(data[i+1:], " \t\r\n"); len(rest) > 0 && rest[0] != ']' && rest[0] != '}' {
				add()
			}
		case ']', '}':
			depth = max(depth-1, 0)
		case ',':
			add()
		}
	}
	return records > maxImportRecord+4*maxImportSetup || entries > 5*maxImportRecord || members > 50*maxImportRecord
}

// ImportTurn waits until no other import runs, because each holds its whole file
// in memory. Call it before the file is read, and done at the end.
func (s *Service) ImportTurn(ctx context.Context) (done func(), err error) {
	select {
	case s.importing <- struct{}{}:
		return func() { <-s.importing }, nil
	case <-ctx.Done():
		return func() {}, ctx.Err()
	}
}

// MayImport checks what can be known before the file is read: whether the caller
// can write in the workspace or in one of its projects.
func (s *Service) MayImport(ctx context.Context, a Actor, workspaceID string) error {
	return s.writesSomewhere(ctx, s.DB.Q(), a, workspaceID)
}

// Import makes a new project from a JSON export, or adds the issues of a CSV
// file to a project. It notifies nobody and starts no agent.
func (s *Service) Import(ctx context.Context, a Actor, workspaceID string, in ImportInput) (ImportResult, error) {
	a.Via = "import"
	aboutMany(ctx)
	in.Data = bytes.TrimPrefix(in.Data, []byte("\ufeff"))
	if in.ProjectID != "" {
		return s.importCSV(ctx, a, workspaceID, in)
	}
	return s.importJSON(ctx, a, workspaceID, in)
}

var (
	errBadExport      = invalid("The file is not a complete Kura export")
	errTooManyRecords = invalid("The file has too many records")
)

type importer struct {
	s   *Service
	q   *store.Q
	a   Actor
	d   *dump
	p   Project
	res *ImportResult
	// ids maps the IDs of the file to new or existing ones.
	ids map[string]string
	// credited are the people whose work in the file may count as theirs here,
	// and names what everyone in it is called.
	credited, names map[string]string
	// managed says that someone who manages the workspace imports in the browser.
	managed bool
	// withheld says that somebody was not credited because of that, and vouched
	// that somebody besides the importer was.
	withheld, vouched bool
	// templates does the same for page templates.
	templates map[string]string
	keys      *regexp.Regexp
	number    map[int64]bool
}

func (s *Service) importJSON(ctx context.Context, a Actor, workspaceID string, in ImportInput) (ImportResult, error) {
	res := ImportResult{Failed: []ImportFailure{}}
	var d dump
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, workspaceID, canWrite); err != nil {
		return res, err
	}
	if tooDense(in.Data) {
		return res, errTooManyRecords
	}
	if err := json.Unmarshal(in.Data, &d); err != nil || d.Format != "kura" {
		return res, errBadExport
	}
	if d.Version != 1 {
		return res, invalid("This export was made by another version of Kura")
	}
	if d.tooLarge() {
		return res, errTooManyRecords
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		role, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite)
		if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", workspaceID); err != nil {
			return err
		}
		m := &importer{s: s, q: q, a: a, d: &d, res: &res, ids: map[string]string{}, number: map[int64]bool{},
			credited: map[string]string{}, names: map[string]string{}, managed: workspaceLevel(role) == canManage && a.Person() == nil}
		for _, step := range []func(context.Context) error{
			func(ctx context.Context) error { return m.project(ctx, workspaceID, in.Key) },
			m.people, m.workflow, m.labels, m.planning, m.issues, m.standards, m.issueTemplates, m.pages, m.discussion, m.agentWork, m.marks,
		} {
			if err := step(ctx); err != nil {
				return err
			}
		}
		if m.vouched {
			if err := q.Exec(ctx, `UPDATE spaces SET vouched = TRUE WHERE project_id = ?`, m.p.ID); err != nil {
				return err
			}
		}
		if m.withheld {
			res.Failed = append(res.Failed, ImportFailure{Detail: "Only someone who manages the workspace can import work in the name of others, so their names were kept as text"})
		}
		res.ProjectID, res.Created = m.p.ID, len(d.Issues)
		return s.record(ctx, q, a, projectEvent(m.p, "project.created"))
	})
	if store.Conflict(err) {
		err = invalid("The file lists something twice that must be unique")
	} else if store.Broken(err) {
		// Such as a type that is the ID of a status.
		err = errBadExport
	}
	if err != nil {
		return ImportResult{Failed: []ImportFailure{}}, err
	}
	return res, nil
}

func (m *importer) newID(old string) (string, error) {
	if old == "" || m.ids[old] != "" {
		return "", errBadExport
	}
	m.ids[old] = store.NewID()
	return m.ids[old], nil
}

// ref is the new ID of an optional reference, or nil when it is not in the file.
func (m *importer) ref(old *string) *string {
	if old == nil {
		return nil
	}
	return optional(m.ids[*old])
}

// credit says who a row of the file belongs to here: a person, or nobody and
// the name the file gives. Anybody can write a file, so it is no proof that
// someone said or did what it holds.
func (m *importer) credit(old, imported *string) (id, name *string, err error) {
	if old != nil {
		if user := m.credited[*old]; user != "" {
			m.vouched = m.vouched || user != m.a.UserID
			return &user, nil, nil
		}
		m.withheld = m.withheld || m.ids[*old] != "" && m.names[*old] != ""
		if given := m.names[*old]; given != "" {
			imported = &given
		}
	}
	given, err := line("Name", deref(imported), 0, 80)
	return nil, optional(given), err
}

var idLink = regexp.MustCompile(`\]\(/(p|u|i)/([A-Za-z0-9_-]+)`)

// text points links and, after a change of key, issue keys to the new rows.
func (m *importer) text(v string) (string, error) {
	v = idLink.ReplaceAllStringFunc(v, func(link string) string {
		parts := idLink.FindStringSubmatch(link)
		if id := m.ids[parts[2]]; id != "" {
			return "](/" + parts[1] + "/" + id
		}
		return link
	})
	if m.keys != nil {
		v = m.keys.ReplaceAllStringFunc(v, func(key string) string {
			n, _ := strconv.ParseInt(key[strings.LastIndexByte(key, '-')+1:], 10, 64)
			if m.number[n] {
				return issueKey(m.p.Key, n)
			}
			return key
		})
	}
	return body(v)
}

func validRank(rank string) bool {
	return rank != "" && len(rank) <= 200 && !strings.HasSuffix(rank, "0") &&
		strings.IndexFunc(rank, func(r rune) bool {
			return (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
		}) < 0
}

func optionalDate(field string, v *string) error {
	if v == nil {
		return nil
	}
	return date(field, *v)
}

func (m *importer) project(ctx context.Context, workspaceID, key string) error {
	src := m.d.Project
	now := store.Now()
	m.p = Project{ID: store.NewID(), WorkspaceID: workspaceID, Visibility: "workspace", CreatedAt: src.CreatedAt, UpdatedAt: src.UpdatedAt}
	if key == "" {
		key = src.Key
	}
	if err := (ProjectInput{Name: &src.Name, Key: &key, Description: &src.Description, Icon: &src.Icon, Visibility: &src.Visibility,
		SprintsEnabled: &src.SprintsEnabled, AgentApproval: &src.AgentApproval, ReleaseAuto: &src.ReleaseAuto,
		ParentDone: new(firstNonEmpty(src.ParentDone, parentOff)), ArchiveAfter: &src.ArchiveAfterDays, SprintsAuto: &src.SprintsAuto}).apply(&m.p); err != nil {
		return err
	}
	m.p.followSprints(m.a, false)
	m.p.AgentQuietMinutes, m.p.AgentTakeBack = defaultQuietMinutes, src.AgentTakeBack
	if src.AgentQuietMinutes != nil {
		if m.p.AgentQuietMinutes = *src.AgentQuietMinutes; !slices.Contains(agentQuietTimes, m.p.AgentQuietMinutes) {
			return errBadExport
		}
	}
	var err error
	if m.p.AgentText, err = text("Text for agents", src.AgentText, 0, maxAgentText); err != nil {
		return err
	}
	if m.a.KeyID != "" && m.p.AgentText != "" {
		m.p.AgentText = ""
		m.res.Failed = append(m.res.Failed, ImportFailure{ID: src.ID, Detail: "An API key cannot write the text for agents, so it was left out"})
	}
	m.p.Standards = "inherit"
	if m.a.KeyID != "" {
		m.leaveStandards()
		if m.p.Visibility == "public" {
			m.p.Visibility = "workspace"
			m.res.Failed = append(m.res.Failed, ImportFailure{ID: src.ID, Detail: "An API key cannot make a project public, so only the workspace sees it"})
		}
	}
	if since := m.d.switchedDates(); since != nil {
		// As the update to 1.3 does with a project that is there.
		var shared bool
		if err := m.q.Get(ctx, &shared, `SELECT standards_enabled FROM workspaces WHERE id = ?`, workspaceID); err != nil {
			return err
		}
		m.d.Project.Dates, src.DatesSince = "on", since
		m.d.Project.Standards, m.d.Standards = "inherit", nil
		if shared {
			m.d.Project.Standards = "off"
		}
	}
	if m.d.Project.Standards != "" {
		if err := (ProjectInput{Standards: &m.d.Project.Standards}).apply(&m.p); err != nil {
			return err
		}
	}
	if m.p.Dates = firstNonEmpty(m.d.Project.Dates, "inherit"); !oneOf(m.p.Dates, "inherit", "on", "off") {
		return errBadExport
	}
	if m.p.Dates != "inherit" {
		since := now
		if src.DatesSince != nil {
			since = min(*src.DatesSince, now)
		}
		m.p.DatesSince = &since
	}
	m.p.ArchivedAt = src.ArchivedAt
	m.ids[src.ID] = m.p.ID
	if m.p.Key != src.Key && keyRe.MatchString(src.Key) {
		m.keys = regexp.MustCompile(`\b` + src.Key + `-[1-9][0-9]*\b`)
	}
	if err := claimKey(ctx, m.q, m.p); err != nil {
		return err
	}
	var last string
	if err := m.q.Get(ctx, &last, `SELECT COALESCE(MAX(rank), '') FROM projects WHERE workspace_id = ?`, workspaceID); err != nil {
		return err
	}
	m.p.Rank = src.Rank
	if !validRank(src.Rank) || src.Rank <= last {
		var err error
		if m.p.Rank, err = store.RankBetween(last, ""); err != nil {
			return err
		}
	}
	if src.NextIssueNumber > math.MaxInt32 {
		return errBadExport
	}
	next := max(src.NextIssueNumber, 1)
	for _, is := range m.d.Issues {
		if is.Number < 1 || is.Number > math.MaxInt32 || m.number[is.Number] {
			return errBadExport
		}
		m.number[is.Number] = true
		next = max(next, is.Number+1)
	}
	if err := m.q.Insert(ctx, "projects", `id, workspace_id, key, name, description, icon, visibility, next_issue_number, sprints_enabled,
		agent_approval, release_auto, agent_quiet_minutes, agent_take_back, parent_done, archive_after_days, sprints_auto, sprints_auto_by, agent_text, standards, dates, dates_since, rank, archived_at, created_at, updated_at`, m.p.ID, workspaceID, m.p.Key, m.p.Name, m.p.Description, m.p.Icon,
		m.p.Visibility, next, m.p.SprintsEnabled, m.p.AgentApproval, m.p.ReleaseAuto, m.p.AgentQuietMinutes, m.p.AgentTakeBack, m.p.ParentDone, m.p.ArchiveAfterDays, m.p.SprintsAuto, m.p.SprintsAutoBy, m.p.AgentText, m.p.Standards, m.p.Dates, m.p.DatesSince, m.p.Rank, m.p.ArchivedAt, m.p.CreatedAt, m.p.UpdatedAt); err != nil {
		return orConflict(err, keyTaken)
	}
	if err := m.q.Insert(ctx, "spaces", "id, workspace_id, project_id, name, created_at, updated_at",
		store.NewID(), workspaceID, m.p.ID, m.p.Name, now, now); err != nil {
		return err
	}
	if m.p.Visibility == "public" {
		if err := m.s.audit(ctx, m.q, m.a, "project.visibility", "project", m.p.ID, map[string]any{"from": "", "to": m.p.Visibility}); err != nil {
			return err
		}
	}
	return addLeads(ctx, m.q, m.p.ID, m.a)
}

// switchedDates finds the switch for dates in a file from before 1.3. It was
// written as an empty standard with the two dates for every type but subtasks,
// which would hide the texts of the workspace. It returns since when it was on,
// or null when a standard says anything else.
func (d *dump) switchedDates() *int64 {
	if d.Project.Dates != "" || d.Project.Standards != "on" {
		return nil
	}
	own := map[string]dumpStandard{}
	for _, st := range d.Standards {
		own[st.TypeID] = st
	}
	var since *int64
	for _, t := range d.Types {
		st, there := own[t.ID]
		subtask := t.Level == "subtask"
		switch {
		case !there && subtask:
			continue
		case !there, st.Body != "", len(st.Sections) > 0, st.AsksFrom == nil:
			return nil
		case subtask:
			if len(st.Fields) > 0 {
				return nil
			}
			continue
		case len(st.Fields) != 2 || !slices.Contains(st.Fields, "start_date") || !slices.Contains(st.Fields, "due_date"):
			return nil
		}
		if since == nil || *st.AsksFrom > *since {
			since = st.AsksFrom
		}
	}
	return since
}

// leaveStandards takes everything out of the file that needs manage, which keys
// never have.
func (m *importer) leaveStandards() {
	src := &m.d.Project
	found := !oneOf(src.Standards, "", "inherit") || !oneOf(src.Dates, "", "inherit") || len(m.d.Standards) > 0
	src.Standards, src.Dates, m.d.Standards = "", "", nil
	for i := range m.d.Templates {
		for j := range m.d.Templates[i].Sections {
			sec := &m.d.Templates[i].Sections[j]
			found = found || sec.Required
			sec.Required = false
		}
	}
	if found {
		m.res.Failed = append(m.res.Failed, ImportFailure{Detail: "An API key cannot set standards, so those in the file were left out"})
	}
}

// sections returns the sections of a standard or template for a request. Their
// headings change like the text they are in.
func (m *importer) sections(src []StandardSection) (*[]SectionInput, error) {
	out := make([]SectionInput, len(src))
	for i, sec := range src {
		heading, err := m.text(sec.Heading)
		if err != nil {
			return nil, err
		}
		out[i] = SectionInput{heading, sec.Required}
	}
	return &out, nil
}

// standards adds the project's own standards and its page templates.
func (m *importer) standards(ctx context.Context) error {
	fields, err := projectFields(ctx, m.q, m.p.ID)
	if err != nil {
		return err
	}
	now := store.Now()
	for _, src := range m.d.Standards {
		if !slices.ContainsFunc(m.d.Types, func(t IssueType) bool { return t.ID == src.TypeID }) {
			return errBadExport
		}
		typeID := m.ids[src.TypeID]
		content, err := m.text(src.Body)
		if err != nil {
			return err
		}
		sections, err := m.sections(src.Sections)
		if err != nil {
			return err
		}
		asked := make([]string, len(src.Fields))
		for i, f := range src.Fields {
			if id, custom := strings.CutPrefix(f, fieldPrefix); custom {
				f = fieldPrefix + m.ids[id]
			}
			asked[i] = f
		}
		r := standardRow{ID: store.NewID(), TypeID: &typeID, SectionsRaw: "[]", FieldsRaw: "[]", DoneRaw: "[]", CreatedAt: now, UpdatedAt: now}
		if err := (StandardInput{Body: &content, Sections: sections, Fields: &asked, Done: &src.Done}).apply(&r, projectField(fields)); err != nil {
			return err
		}
		if src.AsksFrom != nil {
			from := min(*src.AsksFrom, now)
			r.AsksFrom = &from
		}
		if err := insertStandard(ctx, m.q, r); err != nil {
			return err
		}
	}
	m.templates = map[string]string{}
	for _, src := range m.d.Templates {
		content, err := m.text(src.Body)
		if err != nil {
			return err
		}
		sections, err := m.sections(src.Sections)
		if err != nil {
			return err
		}
		if !validRank(src.Rank) {
			return errBadExport
		}
		t := Template{ID: store.NewID(), WorkspaceID: m.p.WorkspaceID}
		if err := (TemplateInput{Name: &src.Name, Icon: &src.Icon, Body: &content, Sections: sections, ProjectID: &m.p.ID}).apply(&t); err != nil {
			return err
		}
		m.templates[src.ID] = t.ID
		if err := m.q.Insert(ctx, "page_templates", templateColumns+", rank, created_by, created_at, updated_at",
			t.ID, t.WorkspaceID, t.ProjectID, t.Name, t.Icon, t.Body, t.SectionsRaw, src.Rank, m.a.UserID, src.CreatedAt, src.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

// issueTemplates adds the templates for issues. What they point at and is not in the file, or
// means nobody here, keeps only its name, as when it is deleted later.
func (m *importer) issueTemplates(ctx context.Context) error {
	if len(m.d.IssueTemplates) > maxTemplates {
		return errBadExport
	}
	users := map[string]bool{}
	for _, f := range m.d.Fields {
		users[f.ID] = f.Type == "user"
	}
	size := 0
	for _, src := range m.d.IssueTemplates {
		if size += textSize(src.Issue) + textSize(src.SubIssues...); size > maxTemplateText {
			return errTemplateText
		}
		r := templateRow{ID: store.NewID(), ProjectID: m.p.ID, IsDefault: src.IsDefault, Rank: src.Rank, CreatedBy: optional(m.a.UserID), CreatedAt: src.CreatedAt, UpdatedAt: src.UpdatedAt}
		if err := r.rename(src.Name); err != nil {
			return err
		}
		if !validRank(src.Rank) || len(src.SubIssues) > maxPlanIssues || src.IsDefault && len(src.SubIssues) > 0 {
			return errBadExport
		}
		if r.IsDefault && m.a.KeyID != "" {
			r.IsDefault = false
			m.res.Failed = append(m.res.Failed, ImportFailure{ID: src.ID, Detail: "An API key cannot choose the default issue template, so none is"})
		}
		for i, is := range src.all() {
			if err := m.templateIssue(is, users); err != nil {
				return err
			}
			// Each stands after the one above it.
			if is.Above < 0 || is.Above > 0 && is.Above >= i {
				return errBadExport
			}
		}
		top := src.Issue
		r.Title, r.Description = top.Title, top.Description
		top.Title, top.Description = "", ""
		r.FieldsRaw, r.ChildrenRaw = toJSON(top), toJSON(orEmpty(src.SubIssues))
		if err := insertIssueTemplate(ctx, m.q, r); err != nil {
			return err
		}
	}
	return nil
}

// templateIssue turns an issue of a template in the file into one for here.
func (m *importer) templateIssue(is *templateIssue, users map[string]bool) error {
	title, err := m.text(strings.Join(strings.Fields(is.Title), " "))
	if err != nil {
		return err
	}
	if is.Title, err = line("Title", title, 1, 300); err != nil {
		return err
	}
	if is.Description, err = m.text(withoutFiles(is.Description)); err != nil {
		return err
	}
	if !oneOf(is.Priority, "none", "low", "medium", "high", "urgent") || !oneOf(is.Type.Level, "epic", "standard", "subtask") ||
		(is.Estimate != nil && (*is.Estimate < 0 || *is.Estimate > 1e6)) {
		return errBadExport
	}
	points := []*templateRef{&is.Type.templateRef}
	if is.Assignee != nil {
		if m.ids[is.Assignee.ID] != "" {
			// Somebody here, whose account says the name.
			is.Assignee.Name = ""
		}
		points = append(points, is.Assignee)
	}
	for i := range is.Labels {
		points = append(points, &is.Labels[i])
	}
	for i := range is.Fields {
		f := &is.Fields[i]
		if who, isText := f.Value.(string); isText && users[f.ID] {
			f.Value = m.ids[who]
		}
		points = append(points, &f.templateRef)
	}
	for _, p := range points {
		// An ID that is not in the file could be that of something else here.
		if p.ID = m.ids[p.ID]; p.ID == "" {
			p.ID = store.NewID()
		}
		if p.Name, err = line("Name", p.Name, 0, 80); err != nil {
			return err
		}
	}
	return nil
}

// marks marks what is incomplete and counts it. An import refuses nothing.
func (m *importer) marks(ctx context.Context) error {
	if err := markProject(ctx, m.q, m.p.ID); err != nil {
		return err
	}
	return m.q.Get(ctx, &m.res.Incomplete, `SELECT (SELECT COUNT(*) FROM issues WHERE project_id = ? AND standard_missing IS NOT NULL)
		+ (SELECT COUNT(*) FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ? AND pg.standard_missing IS NOT NULL)`, m.p.ID, m.p.ID)
}

// accessByEmail maps the lower-case addresses of those with access to their IDs.
func (s *Service) accessByEmail(ctx context.Context, q *store.Q, p Project) (map[string]string, error) {
	audience, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err != nil || len(audience) == 0 {
		return nil, err
	}
	var people []dumpPerson
	if err := q.SelectIn(ctx, &people, `SELECT id, name, email FROM users WHERE disabled_at IS NULL AND email IS NOT NULL AND id IN (?)`,
		slices.Collect(maps.Keys(audience))); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, u := range people {
		out[*u.Email] = u.ID
	}
	return out, nil
}

func (m *importer) people(ctx context.Context) error {
	found, err := m.s.accessByEmail(ctx, m.q, m.p)
	if err != nil {
		return err
	}
	for _, p := range m.d.People {
		if m.ids[p.ID] != "" {
			return errBadExport
		}
		m.names[p.ID] = p.Name
		if id := found[lowerEmail(deref(p.Email))]; id != "" {
			m.ids[p.ID] = id
			if m.managed || id == m.a.UserID {
				m.credited[p.ID] = id
			}
			continue
		}
		who := p.Name
		if p.Email != nil {
			who += " (" + *p.Email + ")"
		}
		m.res.Failed = append(m.res.Failed, ImportFailure{ID: p.ID, Detail: who + " was not found among the people with access, so only the name was kept"})
	}
	return nil
}

func (m *importer) workflow(ctx context.Context) error {
	var slugs []string
	for _, src := range m.d.Statuses {
		st := Status{ProjectID: m.p.ID, Category: "todo"}
		var err error
		if st.ID, err = m.newID(src.ID); err != nil {
			return err
		}
		if err := (StatusInput{Name: &src.Name, Category: &src.Category, Color: &src.Color, Icon: &src.Icon, WaitsForPerson: &src.WaitsForPerson}).apply(&st); err != nil {
			return err
		}
		st.Slug = unique(firstNonEmpty(slugify(src.Slug), slugify(st.Name), "status"), slugs)
		slugs = append(slugs, st.Slug)
		if !validRank(src.Rank) {
			return errBadExport
		}
		if err := m.q.Insert(ctx, "statuses", statusColumns, st.ID, st.ProjectID, st.Name, st.Slug, st.Category, st.Color, st.Icon, st.WaitsForPerson, src.Rank); err != nil {
			return err
		}
	}
	for _, src := range m.d.Types {
		t := IssueType{Level: "standard"}
		var err error
		if t.ID, err = m.newID(src.ID); err != nil {
			return err
		}
		if err := (TypeInput{Name: &src.Name, Icon: &src.Icon, Level: &src.Level, PlanFirst: new(src.PlanFirstAt != nil && src.Level != "subtask")}).apply(&t); err != nil {
			return err
		}
		if !validRank(src.Rank) {
			return errBadExport
		}
		if err := m.q.Insert(ctx, "issue_types", typeColumns, t.ID, m.p.ID, t.Name, t.Icon, t.Level, t.PlanFirstAt, src.Rank); err != nil {
			return err
		}
	}
	if err := openAndDone(ctx, m.q, m.p.ID); err != nil {
		return err
	}
	if err := hasStandardType(ctx, m.q, m.p.ID); err != nil {
		return err
	}
	for _, t := range m.d.Transitions {
		to, from := m.ids[t.ToStatusID], m.ref(t.FromStatusID)
		if to == "" || (t.FromStatusID != nil && from == nil) || !oneOf(t.MinRole, "member", "admin") {
			return errBadExport
		}
		if err := m.q.Insert(ctx, "status_transitions", "id, project_id, from_status_id, to_status_id, min_role",
			store.NewID(), m.p.ID, from, to, t.MinRole); err != nil {
			return err
		}
	}
	for i, src := range m.d.Fields {
		f := CustomField{ProjectID: m.p.ID, Type: src.Type}
		var err error
		if f.ID, err = m.newID(src.ID); err != nil {
			return err
		}
		if !oneOf(f.Type, "text", "number", "date", "checkbox", "select", "multi_select", "user", "url") || !validRank(src.Rank) {
			return errBadExport
		}
		if v, ok := src.DefaultValue.(string); ok && f.Type == "user" {
			src.DefaultValue = m.ids[v]
		}
		in := FieldInput{Name: &src.Name, DefaultValue: src.DefaultValue, Required: &src.Required}
		if len(src.Options) > 0 {
			in.Options = &src.Options
		}
		if err := in.apply(&f); err != nil {
			return err
		}
		if len(src.Hidden) > maxOptions {
			return errBadExport
		}
		// Hidden options are no longer offered, but issues may still have them.
		f.Hidden = orEmpty(src.Hidden)
		f.HiddenRaw = toJSON(f.Hidden)
		m.d.Fields[i] = f
		m.d.Fields[i].ID, m.d.Fields[i].Rank = src.ID, src.Rank
		if err := m.q.Insert(ctx, "custom_fields", "id, project_id, name, type, options, hidden_options, default_value, required, rank",
			f.ID, m.p.ID, f.Name, f.Type, f.OptionsRaw, f.HiddenRaw, f.DefaultRaw, f.Required, src.Rank); err != nil {
			return err
		}
	}
	return nil
}

// labels reuses the workspace's labels of the same name and adds the others.
func (m *importer) labels(ctx context.Context) error {
	var have []dumpLabel
	if err := m.q.Select(ctx, &have, `SELECT id, workspace_id, name, color FROM labels WHERE workspace_id = ?`, m.p.WorkspaceID); err != nil {
		return err
	}
	known := make(map[string]string, len(have))
	for _, l := range have {
		known[strings.ToLower(l.Name)] = l.ID
	}
	for _, src := range m.d.Labels {
		name, err := line("Label name", src.Name, 1, 80)
		if err != nil {
			return err
		}
		color, err := color(src.Color)
		if err != nil {
			// Other names are shown as gray anyway.
			color = "gray"
		}
		if id := known[strings.ToLower(name)]; id != "" {
			m.ids[src.ID] = id
			continue
		}
		id, err := m.newID(src.ID)
		if err != nil {
			return err
		}
		known[strings.ToLower(name)] = id
		if err := m.q.Insert(ctx, "labels", "id, workspace_id, name, color", id, m.p.WorkspaceID, name, color); err != nil {
			return err
		}
	}
	return nil
}

func (m *importer) planning(ctx context.Context) error {
	for _, sp := range m.d.Sprints {
		id, err := m.newID(sp.ID)
		if err != nil {
			return err
		}
		if sp.Name, err = line("Sprint name", sp.Name, 1, 80); err != nil {
			return err
		}
		if sp.Goal, err = body(sp.Goal); err != nil {
			return err
		}
		if !oneOf(sp.State, "planned", "active", "closed") || !validRank(sp.Rank) {
			return errBadExport
		}
		if err := errors.Join(optionalDate("Start date", sp.StartDate), optionalDate("End date", sp.EndDate)); err != nil {
			return errBadExport
		}
		if err := m.q.Insert(ctx, "sprints", "id, project_id, name, goal, state, start_date, end_date, started_at, closed_at, rank, created_at",
			id, m.p.ID, sp.Name, sp.Goal, sp.State, sp.StartDate, sp.EndDate, sp.StartedAt, sp.ClosedAt, sp.Rank, sp.CreatedAt); err != nil {
			return err
		}
	}
	for _, r := range m.d.Releases {
		id, err := m.newID(r.ID)
		if err != nil {
			return err
		}
		if r.Name, err = line("Release name", r.Name, 1, 80); err != nil {
			return err
		}
		if r.Notes, err = body(r.Notes); err != nil {
			return err
		}
		if !oneOf(r.State, "planned", "released", "archived") || !validRank(r.Rank) || optionalDate("Release date", r.ReleaseDate) != nil {
			return errBadExport
		}
		if err := m.q.Insert(ctx, "releases", "id, project_id, name, notes, state, release_date, released_at, rank, created_at",
			id, m.p.ID, r.Name, r.Notes, r.State, r.ReleaseDate, r.ReleasedAt, r.Rank, r.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

// acyclic reports whether no row is below itself. parents maps child to parent.
func acyclic(parents map[string]string) bool {
	done := map[string]bool{}
	for id := range parents {
		seen := map[string]bool{}
		for next := id; next != "" && !done[next]; next = parents[next] {
			if seen[next] {
				return false
			}
			seen[next] = true
		}
		maps.Copy(done, seen)
	}
	return true
}

func (m *importer) issues(ctx context.Context) error {
	// All IDs first, because texts and parents can point forward.
	for _, is := range m.d.Issues {
		if _, err := m.newID(is.ID); err != nil {
			return err
		}
	}
	for _, p := range m.d.Pages {
		if _, err := m.newID(p.ID); err != nil {
			return err
		}
	}
	fields := map[string]CustomField{}
	for _, f := range m.d.Fields {
		fields[f.ID] = f
	}
	done := map[string]bool{}
	for _, st := range m.d.Statuses {
		done[st.ID] = st.Category == "done"
	}
	releases := map[string]bool{}
	for _, r := range m.d.Releases {
		releases[r.ID] = true
	}
	people, err := m.s.audience(ctx, m.q, m.p.WorkspaceID, m.p.ID)
	if err != nil {
		return err
	}
	parents := map[string]string{}
	for _, is := range m.d.Issues {
		id := m.ids[is.ID]
		title, err := m.text(strings.Join(strings.Fields(is.Title), " "))
		if err != nil {
			return err
		}
		if title, err = line("Title", title, 1, 300); err != nil {
			return err
		}
		desc, err := m.text(is.Description)
		if err != nil {
			return err
		}
		typeID, statusID, sprintID := m.ids[is.TypeID], m.ids[is.StatusID], m.ref(is.SprintID)
		if typeID == "" || statusID == "" || !validRank(is.Rank) || !oneOf(is.Priority, "none", "low", "medium", "high", "urgent") ||
			optionalDate("Start date", is.StartDate) != nil || optionalDate("Due date", is.DueDate) != nil ||
			(is.Recurrence != nil && !recurrence.Valid(*is.Recurrence)) || (is.Estimate != nil && (*is.Estimate < 0 || *is.Estimate > 1e6)) {
			return errBadExport
		}
		resolved := is.ResolvedAt
		if !done[is.StatusID] {
			resolved = nil
		} else if resolved == nil {
			resolved = &is.UpdatedAt
		}
		assignee := m.ref(is.AssigneeID)
		if assignee != nil && !people[*assignee] {
			assignee = nil
		}
		reporter, imported, err := m.credit(is.ReporterID, is.Imported)
		if err != nil {
			return err
		}
		checks, checked := refs.Checklist(desc)
		if err := m.q.Insert(ctx, "issues", `id, project_id, number, type_id, status_id, sprint_id, title, description, priority, assignee_id, reporter_id, imported_name,
			estimate, start_date, due_date, recurrence, rank, revision, resolved_at, archived_at, created_at, updated_at, checklist_total, checklist_done, outside`,
			id, m.p.ID, is.Number, typeID, statusID, sprintID, title, desc, is.Priority, assignee, reporter, imported,
			is.Estimate, is.StartDate, is.DueDate, is.Recurrence, is.Rank, max(is.Revision, 1), resolved, is.ArchivedAt, is.CreatedAt, is.UpdatedAt, checks, checked, is.Outside); err != nil {
			return err
		}
		for _, l := range is.LabelIDs {
			if m.ids[l] == "" {
				return errBadExport
			}
			if err := m.q.Exec(ctx, `INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, m.ids[l]); err != nil {
				return err
			}
		}
		for _, r := range is.ReleaseIDs {
			if !releases[r] {
				return errBadExport
			}
			if err := m.q.Insert(ctx, "issue_releases", "issue_id, release_id, kind", id, m.ids[r], "fixes"); err != nil {
				return err
			}
		}
		for field, v := range is.Fields {
			f, ok := fields[field]
			if !ok {
				return errBadExport
			}
			if old, isText := v.(string); isText && f.Type == "user" {
				v = m.ids[old]
			}
			if isEmptyValue(v) {
				continue
			}
			f.Options = slices.Concat(f.Options, f.Hidden)
			if err := f.check(v); err != nil {
				return err
			}
			if err := m.q.Insert(ctx, "custom_field_values", "issue_id, field_id, value", id, m.ids[field], toJSON(v)); err != nil {
				return err
			}
		}
		for _, u := range is.URLs {
			if err := m.url(ctx, id, u); err != nil {
				return err
			}
		}
		if p := m.ref(is.ParentID); p != nil {
			parents[id] = *p
		}
		if err := indexIssue(ctx, m.q, m.p, Issue{ID: id, Title: title, Description: desc}); err != nil {
			return err
		}
		if _, err := insertEvent(ctx, m.q, m.a, issueEvent(m.p, id, "issue.created")); err != nil {
			return err
		}
	}
	issueIDs := map[string]bool{}
	for _, is := range m.d.Issues {
		issueIDs[m.ids[is.ID]] = true
	}
	if !acyclic(parents) {
		return errBadExport
	}
	for child, parent := range parents {
		if !issueIDs[parent] {
			return errBadExport
		}
		if err := m.q.Exec(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, parent, child); err != nil {
			return err
		}
	}
	for _, l := range m.d.Links {
		from, to := m.ids[l.SourceID], m.ids[l.TargetID]
		if !issueIDs[from] || !issueIDs[to] || from == to || !oneOf(l.Kind, "blocks", "relates", "duplicates") {
			return errBadExport
		}
		by, _, err := m.credit(l.CreatedBy, nil)
		if err != nil {
			return err
		}
		if err := m.q.Insert(ctx, "issue_links", "id, source_id, target_id, kind, created_by, created_at, resolved_at",
			store.NewID(), from, to, l.Kind, by, l.CreatedAt, l.ResolvedAt); err != nil {
			return err
		}
	}
	for _, t := range m.d.TimeEntries {
		issue := m.ids[t.IssueID]
		note, err := text("Note", t.Note, 0, 5000)
		if err != nil {
			return err
		}
		if !issueIDs[issue] || t.EndedAt == nil || t.Seconds < 0 {
			return errBadExport
		}
		user, imported, err := m.credit(t.UserID, t.Imported)
		if err != nil {
			return err
		}
		if err := m.q.Insert(ctx, "time_entries", "id, issue_id, user_id, imported_name, note, started_at, ended_at, seconds, created_at",
			store.NewID(), issue, user, imported, note, t.StartedAt, t.EndedAt, t.Seconds, t.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

// url adds an address to an issue. New IDs keep the order of the file.
func (m *importer) url(ctx context.Context, issueID string, src IssueURL) error {
	u, err := newIssueURL(IssueURLInput{URL: src.URL, Title: src.Title, Kind: src.Kind, State: src.State})
	if err != nil {
		return err
	}
	u.IssueID, u.CreatedAt = issueID, src.CreatedAt
	if u.CreatedBy, _, err = m.credit(src.CreatedBy, nil); err != nil {
		return err
	}
	return insertIssueURL(ctx, m.q, u)
}

func (m *importer) pages(ctx context.Context) error {
	var spaceID string
	if err := m.q.Get(ctx, &spaceID, `SELECT id FROM spaces WHERE project_id = ?`, m.p.ID); err != nil {
		return err
	}
	pageIDs, issueIDs := map[string]bool{}, map[string]bool{}
	for _, p := range m.d.Pages {
		pageIDs[m.ids[p.ID]] = true
	}
	for _, is := range m.d.Issues {
		issueIDs[m.ids[is.ID]] = true
	}
	parents, replaced := map[string]string{}, map[string]string{}
	bodies := map[string]string{}
	for _, p := range m.d.Pages {
		id := m.ids[p.ID]
		title, err := line("Title", p.Title, 1, 300)
		if err != nil {
			return err
		}
		icon, err := iconName(p.Icon)
		if err != nil {
			return err
		}
		content, err := m.text(p.Body)
		if err != nil {
			return err
		}
		if !oneOf(p.State, "draft", "published") || !validRank(p.Rank) {
			return errBadExport
		}
		createdBy, _, err := m.credit(p.CreatedBy, nil)
		if err != nil {
			return err
		}
		updatedBy, _, err := m.credit(p.UpdatedBy, nil)
		if err != nil {
			return err
		}
		revision := max(p.Revision, 1)
		if err := m.q.Insert(ctx, "pages", `id, space_id, title, icon, body, state, template_id, created_by, updated_by, rank, revision, archived_at, created_at, updated_at`,
			id, spaceID, title, icon, content, p.State, optional(m.templates[deref(p.TemplateID)]), createdBy, updatedBy, p.Rank, revision, p.ArchivedAt, p.CreatedAt, p.UpdatedAt); err != nil {
			return err
		}
		if parent := m.ref(p.ParentID); parent != nil {
			if !pageIDs[*parent] {
				return errBadExport
			}
			parents[id] = *parent
		}
		if by := m.ref(p.ReplacedBy); by != nil {
			if !pageIDs[*by] {
				return errBadExport
			}
			replaced[id] = *by
		}
		bodies[id] = content
		revisions := p.Revisions
		if len(revisions) == 0 {
			revisions = []dumpRevision{{Revision: revision, Title: p.Title, Body: p.Body, AuthorID: p.UpdatedBy, CreatedAt: p.UpdatedAt}}
		}
		for _, r := range revisions {
			old, err := m.text(r.Body)
			if err != nil {
				return err
			}
			note, err := text("Note", r.Note, 0, 1000)
			if err != nil {
				return err
			}
			oldTitle, err := line("Title", r.Title, 1, 300)
			if err != nil {
				return err
			}
			author, imported, err := m.credit(r.AuthorID, r.Imported)
			if err != nil {
				return err
			}
			if err := m.q.Insert(ctx, "page_revisions", "page_id, revision, title, body, author_id, imported_name, note, created_at",
				id, r.Revision, oldTitle, old, author, imported, note, r.CreatedAt); err != nil {
				return err
			}
		}
		for _, l := range p.LabelIDs {
			if m.ids[l] == "" {
				return errBadExport
			}
			if err := m.q.Exec(ctx, `INSERT INTO page_labels (page_id, label_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, m.ids[l]); err != nil {
				return err
			}
		}
		for _, v := range p.Issues {
			if !issueIDs[m.ids[v.IssueID]] || !oneOf(v.Origin, "mention", "manual", "created_from") {
				return errBadExport
			}
			if err := m.q.Insert(ctx, "page_issues", "page_id, issue_id, origin, created_at", id, m.ids[v.IssueID], v.Origin, v.CreatedAt); err != nil {
				return err
			}
		}
		if err := m.q.IndexDoc(ctx, store.SearchDoc{Kind: "page", ID: id, WorkspaceID: m.p.WorkspaceID, ProjectID: &m.p.ID, PageID: &id,
			Title: title, Body: content}); err != nil {
			return err
		}
		if _, err := insertEvent(ctx, m.q, m.a, Event{WorkspaceID: m.p.WorkspaceID, ProjectID: &m.p.ID, PageID: &id, Kind: "page.created"}); err != nil {
			return err
		}
	}
	if !acyclic(parents) || !acyclic(replaced) {
		return errBadExport
	}
	for child, parent := range parents {
		if err := m.q.Exec(ctx, `UPDATE pages SET parent_id = ? WHERE id = ?`, parent, child); err != nil {
			return err
		}
	}
	for old, by := range replaced {
		if err := m.q.Exec(ctx, `UPDATE pages SET replaced_by = ? WHERE id = ?`, by, old); err != nil {
			return err
		}
	}
	for from, content := range bodies {
		for _, to := range refs.Parse(content).PageIDs {
			if to != from && pageIDs[to] {
				if err := m.q.Exec(ctx, `INSERT INTO page_links (from_page_id, to_page_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, from, to); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// discussion adds the comments.
func (m *importer) discussion(ctx context.Context) error {
	issues, pages := map[string]bool{}, map[string]bool{}
	for _, is := range m.d.Issues {
		issues[is.ID] = true
	}
	for _, p := range m.d.Pages {
		pages[p.ID] = true
	}
	added := map[string]bool{}
	for _, c := range m.d.Comments {
		onIssue := c.IssueID != nil && issues[*c.IssueID]
		onPage := c.PageID != nil && pages[*c.PageID]
		if onIssue == onPage {
			return errBadExport
		}
		id, err := m.newID(c.ID)
		if err != nil {
			return err
		}
		content, err := m.text(c.Body)
		if err != nil {
			return err
		}
		// A reply follows its parent in the file.
		var parent *string
		if c.ParentID != nil && added[*c.ParentID] {
			parent = m.ref(c.ParentID)
		}
		added[c.ID] = true
		author, imported, err := m.credit(c.AuthorID, c.Imported)
		if err != nil {
			return err
		}
		issueID, pageID := m.ref(c.IssueID), m.ref(c.PageID)
		if err := m.q.Insert(ctx, "comments", "id, issue_id, page_id, parent_id, author_id, imported_name, body, resolved_at, edited_at, created_at",
			id, issueID, pageID, parent, author, imported, content, c.ResolvedAt, c.EditedAt, c.CreatedAt); err != nil {
			return err
		}
		if err := m.q.IndexDoc(ctx, store.SearchDoc{Kind: "comment", ID: id, WorkspaceID: m.p.WorkspaceID, ProjectID: &m.p.ID,
			IssueID: issueID, PageID: pageID, Body: content}); err != nil {
			return err
		}
	}
	return nil
}

// agentWork adds handover notes and questions. An import starts no agent, so
// nobody waits for the answer to an open question any more.
func (m *importer) agentWork(ctx context.Context) error {
	issues := map[string]bool{}
	for _, is := range m.d.Issues {
		issues[is.ID] = true
	}
	for _, h := range m.d.Handovers {
		if !issues[h.IssueID] {
			return errBadExport
		}
		err := h.check()
		if err != nil {
			return err
		}
		// After the check, because a longer key makes the text longer.
		for _, part := range []*string{&h.Done, &h.NotDone, &h.Location, &h.WatchOut} {
			if *part, err = m.text(*part); err != nil {
				return err
			}
		}
		h.ID, h.IssueID = store.NewID(), m.ids[h.IssueID]
		if h.AuthorID, h.Imported, err = m.credit(h.AuthorID, h.Imported); err != nil {
			return err
		}
		if err := insertHandover(ctx, m.q, h); err != nil {
			return err
		}
	}
	unapproved := false
	for _, x := range m.d.Questions {
		// Files from before there were plans do not say what it is.
		x.Kind = firstNonEmpty(x.Kind, kindQuestion)
		plan := x.Kind == kindPlan
		if !issues[x.IssueID] || !oneOf(x.State, "open", "answered", "withdrawn", "closed") || (x.State == "answered") != (x.Answer != nil) ||
			!oneOf(x.Kind, kindQuestion, kindPlan) || (x.Approved != nil) != (plan && x.State == "answered") {
			return errBadExport
		}
		err := x.check()
		if err != nil {
			return err
		}
		parts := []*string{&x.Body, &x.Explanation}
		if x.Answer != nil {
			least := 1
			if plan {
				// Approving needs no words.
				least = 0
			}
			answer, err := text("Answer", *x.Answer, least, maxAnswer)
			if err != nil {
				return err
			}
			x.Answer = &answer
			parts = append(parts, x.Answer)
		}
		for _, part := range parts {
			if *part, err = m.text(*part); err != nil {
				return err
			}
		}
		if x.Approved != nil && *x.Approved && m.a.Person() != nil {
			// No key approves a plan, so none brings an approval along either.
			x.State, x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName = "closed", nil, nil, nil, nil
			unapproved = true
		}
		if x.State == "open" {
			x.State = "closed"
		}
		if x.ClosedAt == nil {
			now := store.Now()
			x.ClosedAt = &now
		}
		x.ID, x.IssueID, x.CommentID = store.NewID(), m.ids[x.IssueID], m.ref(x.CommentID)
		if x.AskedBy, x.Imported, err = m.credit(x.AskedBy, x.Imported); err != nil {
			return err
		}
		if x.AnsweredBy, x.AnsweredName, err = m.credit(x.AnsweredBy, x.AnsweredName); err != nil {
			return err
		}
		if err := insertQuestion(ctx, m.q, x); err != nil {
			return err
		}
	}
	if unapproved {
		m.res.Failed = append(m.res.Failed, ImportFailure{Detail: "An API key cannot bring approvals along, so approved plans were closed"})
	}
	return nil
}

// csvTarget is what the names in a CSV file are looked up in.
type csvTarget struct {
	types, statuses, sprints, labels, people map[string]string
	defaultType                              string
}

func (s *Service) csvTarget(ctx context.Context, q *store.Q, p Project) (t csvTarget, err error) {
	for _, l := range []struct {
		dest  *map[string]string
		query string
		arg   string
	}{
		{&t.types, `SELECT id, name FROM issue_types WHERE project_id = ?`, p.ID},
		{&t.statuses, `SELECT id, name FROM statuses WHERE project_id = ?`, p.ID},
		{&t.sprints, `SELECT id, name FROM sprints WHERE project_id = ? AND state <> 'closed' ORDER BY rank`, p.ID},
		{&t.labels, `SELECT id, name FROM labels WHERE workspace_id = ?`, p.WorkspaceID},
	} {
		var rows []struct {
			ID   string `db:"id"`
			Name string `db:"name"`
		}
		if err := q.Select(ctx, &rows, l.query, l.arg); err != nil {
			return t, err
		}
		*l.dest = map[string]string{}
		for _, r := range rows {
			(*l.dest)[strings.ToLower(r.Name)] = r.ID
		}
	}
	if err := q.Get(ctx, &t.defaultType, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard' ORDER BY rank LIMIT 1`, p.ID); err != nil {
		return t, err
	}
	t.people, err = s.accessByEmail(ctx, q, p)
	return t, err
}

type csvRow struct {
	line  int
	cells map[string]string
}

const maxImportColumns = 1000

// tooWide reports whether a row has too many columns. Commas and line breaks in
// quotation marks are text.
func tooWide(data []byte) bool {
	columns, quoted := 1, false
	for _, c := range data {
		switch {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '\n':
			columns = 1
		case c == ',':
			if columns++; columns > maxImportColumns {
				return true
			}
		}
	}
	return false
}

func readCSV(data []byte) ([]csvRow, error) {
	if !utf8.Valid(data) {
		return nil, invalid("The file must be UTF-8 text")
	}
	if tooWide(data) {
		return nil, invalid("A row can have " + strconv.Itoa(maxImportColumns) + " columns")
	}
	in := csv.NewReader(bytes.NewReader(data))
	in.FieldsPerRecord = -1
	header, err := in.Read()
	if err != nil {
		return nil, invalid("The file is not a CSV file with a header row")
	}
	for i := range header {
		header[i] = strings.ToLower(strings.TrimSpace(header[i]))
	}
	if !slices.Contains(header, "title") {
		return nil, invalid("The header row needs a title column")
	}
	var rows []csvRow
	for {
		record, err := in.Read()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return nil, invalid("The file cannot be read as CSV: " + err.Error())
		}
		if len(rows) == maxImportRows {
			return nil, invalid("The file has more than " + strconv.Itoa(maxImportRows) + " rows")
		}
		row := csvRow{cells: map[string]string{}}
		row.line, _ = in.FieldPos(0)
		for i, v := range record {
			if i < len(header) && slices.Contains(csvHeader, header[i]) {
				row.cells[header[i]] = csvValue(v)
			}
		}
		rows = append(rows, row)
	}
}

func (s *Service) importCSV(ctx context.Context, a Actor, workspaceID string, in ImportInput) (ImportResult, error) {
	res := ImportResult{ProjectID: in.ProjectID, Failed: []ImportFailure{}}
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, in.ProjectID, canWrite)
	if err != nil {
		return res, err
	}
	if acc.Project.WorkspaceID != workspaceID {
		return res, errNotFound
	}
	rows, err := readCSV(in.Data)
	if err != nil {
		return res, err
	}
	target, err := s.csvTarget(ctx, q, acc.Project)
	if err != nil {
		return res, err
	}

	inFile := map[string]bool{}
	for _, r := range rows {
		if key := strings.ToUpper(strings.TrimSpace(r.cells["key"])); key != "" {
			inFile[key] = true
		}
	}
	created := map[string]string{}
	// Parents first: a row waits until the row it names has been made.
	for waiting, force := rows, false; len(waiting) > 0; {
		var later []csvRow
		for _, r := range waiting {
			key := strings.ToUpper(strings.TrimSpace(r.cells["key"]))
			parentKey := strings.ToUpper(strings.TrimSpace(r.cells["parent_key"]))
			if !force && inFile[parentKey] && parentKey != key && created[parentKey] == "" {
				later = append(later, r)
				continue
			}
			parent := created[parentKey]
			if parent == "" && parentKey != "" && !inFile[parentKey] {
				if id, err := s.issueID(ctx, q, a, workspaceID, parentKey); err == nil {
					if project, err := projectOf(ctx, q, "issues", id); err == nil && project == in.ProjectID {
						parent = id
					}
				}
			}
			id, people, incomplete, err := s.importRow(ctx, a, in.ProjectID, target, r, parent)
			if err != nil {
				var known *Error
				if !errors.As(err, &known) {
					return res, err
				}
				res.Failed = append(res.Failed, ImportFailure{Row: r.line, Detail: known.Message})
				continue
			}
			if people != "" {
				res.Failed = append(res.Failed, ImportFailure{Row: r.line, Detail: people + " has no access to this project; the assignee was left empty"})
			}
			if key != "" {
				created[key] = id
			}
			res.Created++
			if incomplete {
				res.Incomplete++
			}
		}
		force = len(later) == len(waiting)
		waiting = later
	}
	if res.Created == 0 {
		return res, nil
	}
	return res, s.DB.Tx(ctx, func(q *store.Q) error {
		return s.announce(ctx, q, a, projectEvent(acc.Project, "issue.created"))
	})
}

// importRow creates one issue. unknown is an address that matched nobody. An
// incomplete issue keeps its status and is marked.
func (s *Service) importRow(ctx context.Context, a Actor, projectID string, t csvTarget, r csvRow, parentID string) (id, unknown string, incomplete bool, err error) {
	cell := func(name string) string { return strings.TrimSpace(r.cells[name]) }
	named := func(m map[string]string, name string) string { return m[strings.ToLower(cell(name))] }
	title, description := cell("title"), r.cells["description"]
	priority := strings.ToLower(cell("priority"))
	if !oneOf(priority, "low", "medium", "high", "urgent") {
		priority = "none"
	}
	typeID := firstNonEmpty(named(t.types, "type"), t.defaultType)
	sprintID, startDate, dueDate := named(t.sprints, "sprint"), cell("start_date"), cell("due_date")
	assignee := ""
	if email := cell("assignee_email"); email != "" {
		if assignee = t.people[lowerEmail(email)]; assignee == "" {
			unknown = email
		}
	}
	labels := []string{}
	for _, name := range strings.Split(cell("labels"), ",") {
		if l := t.labels[strings.ToLower(strings.TrimSpace(name))]; l != "" {
			labels = append(labels, l)
		}
	}
	in := IssueInput{Title: &title, Description: &description, Priority: &priority, TypeID: &typeID, SprintID: &sprintID,
		StartDate: &startDate, DueDate: &dueDate, AssigneeID: &assignee, ParentID: &parentID, LabelIDs: &labels}
	if v := cell("estimate"); v != "" {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", "", false, invalid("The estimate must be a positive number")
		}
		in.Estimate = &n
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", acc.Project.WorkspaceID); err != nil {
			return err
		}
		is := Issue{ID: store.NewID(), ProjectID: projectID, Priority: "none", ReporterID: &a.UserID, StatusID: named(t.statuses, "status")}
		if is.StatusID == "" {
			if is.StatusID, err = openStatus(ctx, q, projectID); err != nil {
				return err
			}
		}
		if err := s.editIssue(ctx, q, a, acc, &is, in, true); err != nil {
			return err
		}
		if err := planHolds(ctx, q, a, nil, is); err != nil {
			return err
		}
		if err := insertIssue(ctx, q, acc.Project, &is); err != nil {
			return err
		}
		if _, err := s.setIssueParts(ctx, q, acc.Project, is, in, true); err != nil {
			return err
		}
		gaps, err := issueGaps(ctx, q, &is)
		if err != nil {
			return err
		}
		// What a file says is over was over before, and is only marked.
		if is.ResolvedAt == nil {
			if dates, err := beginsUndated(ctx, q, a, &is); err != nil {
				return err
			} else if len(dates) > 0 {
				return unmet(gaps.with(dates), "")
			}
		}
		if incomplete = len(gaps) > 0; incomplete {
			if err := q.Exec(ctx, `UPDATE issues SET standard_missing = ? WHERE id = ?`, gaps, is.ID); err != nil {
				return err
			}
		}
		if err := indexIssue(ctx, q, acc.Project, is); err != nil {
			return err
		}
		if err := s.linkPages(ctx, q, a, acc.Project.WorkspaceID, is.ID, "", is.Description); err != nil {
			return err
		}
		for _, userID := range []*string{is.ReporterID, is.AssigneeID} {
			if userID != nil {
				if err := s.watch(ctx, q, *userID, &is.ID, nil); err != nil {
					return err
				}
			}
		}
		id = is.ID
		_, err = insertEvent(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.created"))
		return err
	})
	return id, unknown, incomplete, err
}

// Calendar

type CalendarFeed struct {
	Active    bool    `json:"active"`
	ProjectID *string `json:"project_id"`
	// URL is given only when the feed is made; the token is stored hashed.
	URL string `json:"url,omitempty"`
}

func (s *Service) CalendarFeed(ctx context.Context, a Actor) (CalendarFeed, error) {
	if err := a.Person(); err != nil {
		return CalendarFeed{}, err
	}
	var rows []struct {
		ProjectID *string `db:"project_id"`
	}
	err := s.DB.Q().Select(ctx, &rows, `SELECT project_id FROM calendar_feeds WHERE user_id = ?`, a.UserID)
	if err != nil || len(rows) == 0 {
		return CalendarFeed{}, err
	}
	return CalendarFeed{Active: true, ProjectID: rows[0].ProjectID}, nil
}

// CreateCalendarFeed makes the caller's feed or replaces it, which ends the old URL.
func (s *Service) CreateCalendarFeed(ctx context.Context, a Actor, projectID string) (CalendarFeed, error) {
	if err := a.Person(); err != nil {
		return CalendarFeed{}, err
	}
	token := randomToken("")
	feed := CalendarFeed{Active: true, ProjectID: optional(projectID), URL: s.Cfg.BaseURL + "/api/v1/calendar/" + token + ".ics"}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if projectID != "" {
			if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `DELETE FROM calendar_feeds WHERE user_id = ?`, a.UserID); err != nil {
			return err
		}
		return q.Insert(ctx, "calendar_feeds", "id, user_id, token_hash, project_id, created_at",
			store.NewID(), a.UserID, hashToken(token), feed.ProjectID, store.Now())
	})
	return feed, err
}

func (s *Service) DeleteCalendarFeed(ctx context.Context, a Actor) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Q().Exec(ctx, `DELETE FROM calendar_feeds WHERE user_id = ?`, a.UserID)
}

// Calendar returns the feed behind a token, with the owner's access of today.
func (s *Service) Calendar(ctx context.Context, token string) (Download, error) {
	q := s.DB.Q()
	var feed struct {
		UserID    string  `db:"user_id"`
		ProjectID *string `db:"project_id"`
	}
	err := q.Get(ctx, &feed, `SELECT f.user_id, f.project_id FROM calendar_feeds f JOIN users u ON u.id = f.user_id
		WHERE f.token_hash = ? AND u.disabled_at IS NULL`, hashToken(token))
	if err != nil {
		return Download{}, orNotFound(err)
	}
	a := Actor{UserID: feed.UserID, Via: "web"}
	f := filter{args: []any{feed.UserID}}
	f.add(levelSQL + " > 0")
	f.add("i.due_date IS NOT NULL AND i.deleted_at IS NULL AND i.archived_at IS NULL AND p.archived_at IS NULL")
	name := "Kura"
	if feed.ProjectID != nil {
		acc, err := s.project(ctx, q, a, *feed.ProjectID, canRead)
		if err != nil {
			return Download{}, errNotFound
		}
		name = acc.Project.Name
		f.add("i.project_id = ?", acc.Project.ID)
	} else {
		f.add("i.assignee_id = ?", feed.UserID)
	}
	issues, err := selectIssues(ctx, q, projectJoins+` WHERE `+f.String()+` ORDER BY i.due_date, i.id`, f.args...)
	if err != nil {
		return Download{}, err
	}
	events := make([]ics.Event, len(issues))
	for i, is := range issues {
		events[i] = ics.Event{UID: is.ID + "@kura", Title: is.Key + " " + is.Title, URL: s.Cfg.BaseURL + "/i/" + is.ID,
			Date: *is.DueDate, Updated: time.UnixMilli(is.UpdatedAt), Done: is.ResolvedAt != nil}
	}
	return Download{"kura.ics", "text/calendar; charset=utf-8", func(w io.Writer) error { return ics.Write(w, name, events) }}, nil
}

// Public projects. They need no sign-in and name no people.

type PublicProject struct {
	ID          string        `db:"id" json:"id"`
	Key         string        `db:"key" json:"key"`
	Name        string        `db:"name" json:"name"`
	Description string        `db:"description" json:"description"`
	Icon        string        `db:"icon" json:"icon"`
	Statuses    []Status      `db:"-" json:"statuses"`
	Types       []IssueType   `db:"-" json:"types"`
	Labels      []PublicLabel `db:"-" json:"labels"`
}

type PublicLabel struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"workspace_id"`
	Name        string `db:"name" json:"name"`
	Color       string `db:"color" json:"color"`
}

type PublicIssue struct {
	ID             string   `json:"id"`
	Key            string   `json:"key"`
	Number         int64    `json:"number"`
	TypeID         string   `json:"type_id"`
	ParentID       *string  `json:"parent_id"`
	StatusID       string   `json:"status_id"`
	Title          string   `json:"title"`
	Priority       string   `json:"priority" enum:"none,low,medium,high,urgent"`
	StartDate      *string  `json:"start_date"`
	DueDate        *string  `json:"due_date"`
	LabelIDs       []string `json:"label_ids"`
	ChildCount     int      `json:"child_count"`
	ChildDoneCount int      `json:"child_done_count"`
	CreatedAt      int64    `json:"created_at"`
	UpdatedAt      int64    `json:"updated_at"`
	ResolvedAt     *int64   `json:"resolved_at"`
}

type PublicIssueDetail struct {
	PublicIssue
	Description string `json:"description"`
}

type PublicIssueList struct {
	Items []PublicIssue `json:"items"`
	Total int           `json:"total"`
}

func publicProject(ctx context.Context, q *store.Q, id string) (PublicProject, error) {
	var p PublicProject
	err := q.Get(ctx, &p, `SELECT id, key, name, description, icon FROM projects WHERE id = ? AND visibility = 'public' AND archived_at IS NULL`, id)
	return p, orNotFound(err)
}

func (s *Service) PublicProject(ctx context.Context, id string) (PublicProject, error) {
	q := s.DB.Q()
	p, err := publicProject(ctx, q, id)
	if err != nil {
		return p, err
	}
	p.Description = s.publicText(p.Description)
	p.Statuses, p.Types, p.Labels = []Status{}, []IssueType{}, []PublicLabel{}
	for _, l := range []struct {
		dest  any
		query string
	}{
		{&p.Statuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank, id`},
		{&p.Types, `SELECT * FROM issue_types WHERE project_id = ? ORDER BY rank, id`},
		{&p.Labels, `SELECT id, workspace_id, name, color FROM labels WHERE id IN (SELECT il.label_id FROM issue_labels il
			JOIN issues i ON i.id = il.issue_id WHERE i.project_id = ? AND i.deleted_at IS NULL AND i.archived_at IS NULL) ORDER BY LOWER(name), id`},
	} {
		if err := q.Select(ctx, l.dest, l.query, id); err != nil {
			return p, err
		}
	}
	return p, nil
}

const publicWhere = `WHERE i.project_id = ? AND i.deleted_at IS NULL AND i.archived_at IS NULL`

// publicIssues selects issues of a public project and keeps only public data.
func publicIssues(ctx context.Context, q *store.Q, rest string, args ...any) ([]PublicIssue, error) {
	issues, err := selectIssues(ctx, q, rest, args...)
	if err != nil || len(issues) == 0 {
		return []PublicIssue{}, err
	}
	// Archived children and parents are not public, so they are not counted.
	var shown []struct {
		ID       string  `db:"id"`
		ParentID *string `db:"parent_id"`
		Done     *int64  `db:"resolved_at"`
	}
	if err := q.Select(ctx, &shown, `SELECT i.id, i.parent_id, i.resolved_at FROM issues i `+publicWhere, issues[0].ProjectID); err != nil {
		return nil, err
	}
	public, total, done := map[string]bool{}, map[string]int{}, map[string]int{}
	for _, c := range shown {
		public[c.ID] = true
		total[deref(c.ParentID)]++
		if c.Done != nil {
			done[deref(c.ParentID)]++
		}
	}
	out := make([]PublicIssue, len(issues))
	for i, is := range issues {
		if is.ParentID != nil && !public[*is.ParentID] {
			is.ParentID = nil
		}
		out[i] = PublicIssue{is.ID, is.Key, is.Number, is.TypeID, is.ParentID, is.StatusID, is.Title, is.Priority, is.StartDate, is.DueDate,
			is.LabelIDs, total[is.ID], done[is.ID], is.CreatedAt, is.UpdatedAt, is.ResolvedAt}
	}
	return out, nil
}

func (s *Service) PublicIssues(ctx context.Context, projectID string, limit, offset int) (PublicIssueList, error) {
	out := PublicIssueList{Items: []PublicIssue{}}
	q := s.DB.Q()
	if _, err := publicProject(ctx, q, projectID); err != nil {
		return out, err
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	var err error
	if out.Items, err = publicIssues(ctx, q, publicWhere+` ORDER BY i.rank, i.id LIMIT ? OFFSET ?`, projectID, limit, max(offset, 0)); err != nil {
		return out, err
	}
	err = q.Get(ctx, &out.Total, `SELECT COUNT(*) FROM issues i `+publicWhere, projectID)
	return out, err
}

// PublicIssue returns one issue of a public project by ID or key.
func (s *Service) PublicIssue(ctx context.Context, projectID, ref string) (PublicIssueDetail, error) {
	q := s.DB.Q()
	if _, err := publicProject(ctx, q, projectID); err != nil {
		return PublicIssueDetail{}, err
	}
	column, value := "i.id", any(ref)
	if _, number, ok := splitKey(ref); ok {
		column, value = "i.number", number
	}
	found, err := publicIssues(ctx, q, publicWhere+` AND `+column+` = ?`, projectID, value)
	if err != nil {
		return PublicIssueDetail{}, err
	}
	// A key must be the current one of this project.
	if len(found) == 0 || (column == "i.number" && !strings.EqualFold(found[0].Key, ref)) {
		return PublicIssueDetail{}, errNotFound
	}
	d := PublicIssueDetail{PublicIssue: found[0]}
	if err := q.Get(ctx, &d.Description, `SELECT description FROM issues WHERE id = ?`, d.ID); err != nil {
		return d, err
	}
	d.Description = s.publicText(d.Description)
	return d, nil
}

const linkLabel = `\[((?:\\.|\[[^\[\]]*\]|[^\[\]\\])*)\]`

// publicText removes mentions of people, pages, files and every other link
// into this server from a text.
func (s *Service) publicText(md string) string {
	base := regexp.QuoteMeta(s.Cfg.BaseURL)
	local := `(?:` + base + `)?/`
	for _, rule := range []struct{ pattern, with string }{
		{`!` + linkLabel + `\(\s*<?` + local + `[^)]*\)`, ""},
		{linkLabel + `\(\s*<?` + local + `u/[^)]*\)`, "@…"},
		{linkLabel + `\(\s*<?` + local + `(?:p|api)/[^)]*\)`, "…"},
		{linkLabel + `\(\s*<?` + local + `[^)]*\)`, "${1}"},
		{`(?m)^ {0,3}\[[^\]\n]+\]:[ \t]*<?` + local + `.*$`, ""},
		{`<?` + base + `[^\s<>()\[\]]*>?`, ""},
		{`/(?:u|p|i|api/v1/files)/[0-9a-fA-F-]{36}`, ""},
	} {
		md = regexp.MustCompile(rule.pattern).ReplaceAllString(md, rule.with)
	}
	return md
}
