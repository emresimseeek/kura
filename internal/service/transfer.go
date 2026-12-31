package service

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/gzip"

	"github.com/emresimseeek/kura/internal/files"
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
	Outside        bool           `db:"outside" json:"outside"`
	FromOutsideJob bool           `db:"from_outside_job" json:"from_outside_job,omitempty"`
	LabelIDs       []string       `db:"-" json:"label_ids"`
	ReleaseIDs     []string       `db:"-" json:"release_ids"`
	Fields         map[string]any `db:"-" json:"fields"`
	URLs           []IssueURL     `db:"-" json:"urls"`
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
	Kind       string          `db:"kind" json:"kind,omitempty"`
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

const (
	exportBatchSize     = 200
	exportPageBatchSize = 50
	exportBufferSize    = 64 << 10
)

// ExportFile is a prepared project export backed by a temporary file below the
// data directory. Close removes the file.
type ExportFile struct {
	Name, Type, Encoding string
	Size                 int64
	File                 *files.Held
}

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
	if a.outsideConfined() {
		return Download{}, errOutsideScope
	}
	viewerOwner, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil {
		return Download{}, err
	}
	name := acc.Project.Key
	switch format {
	case "json":
		return Download{name + ".json", "application/json", func(w io.Writer) error {
			ef, err := s.exportProjectFile(ctx, id, name, format, emails, drafts, viewerOwner, false)
			if err != nil {
				return err
			}
			defer ef.File.Close()
			_, err = io.Copy(w, ef.File.File)
			return err
		}}, nil
	case "csv":
		return Download{name + ".csv", "text/csv; charset=utf-8", func(w io.Writer) error {
			ef, err := s.exportProjectFile(ctx, id, name, format, emails, drafts, viewerOwner, false)
			if err != nil {
				return err
			}
			defer ef.File.Close()
			_, err = io.Copy(w, ef.File.File)
			return err
		}}, nil
	case "markdown":
		var spaceID string
		if err := q.Get(ctx, &spaceID, `SELECT id FROM spaces WHERE project_id = ?`, id); err != nil {
			return Download{}, orNotFound(err)
		}
		return s.wikiZip(ctx, q, spaceID, name+"-wiki.zip", drafts)
	}
	return Download{}, invalid("The format must be csv, json or markdown")
}

// ExportProjectFile writes a json or csv project export into a temporary file
// inside one read-only snapshot, closes the snapshot, and returns the file for
// sending. When gzipOK is true the file is compressed with BestSpeed.
func (s *Service) ExportProjectFile(ctx context.Context, a Actor, id, format string, gzipOK bool) (ExportFile, error) {
	if format != "json" && format != "csv" {
		return ExportFile{}, invalid("The format must be csv, json or markdown")
	}
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, id, canRead)
	if err != nil {
		return ExportFile{}, err
	}
	m, err := s.membership(ctx, q, a, acc.Project.WorkspaceID)
	if err != nil {
		return ExportFile{}, err
	}
	if a.outsideConfined() {
		return ExportFile{}, errOutsideScope
	}
	viewerOwner, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil {
		return ExportFile{}, err
	}
	return s.exportProjectFile(ctx, id, acc.Project.Key, format, m.seesEmails(), acc.Level >= canWrite, viewerOwner, gzipOK)
}

func (s *Service) exportProjectFile(ctx context.Context, id, key, format string, emails, drafts bool, viewerOwner string, gzipOK bool) (ExportFile, error) {
	contentType := "application/json"
	if format == "csv" {
		contentType = "text/csv; charset=utf-8"
	}
	encoding := ""
	if gzipOK {
		encoding = "gzip"
	}
	h, err := s.Files.HoldWrite(func(f io.Writer) error {
		bw := bufio.NewWriterSize(f, exportBufferSize)
		dst := io.Writer(bw)
		var gw *gzip.Writer
		if gzipOK {
			var err error
			gw, err = gzip.NewWriterLevel(bw, gzip.BestSpeed)
			if err != nil {
				return err
			}
			dst = gw
		}
		var writeErr error
		if format == "json" {
			writeErr = s.writeProjectJSON(ctx, dst, id, emails, drafts, viewerOwner)
		} else {
			writeErr = s.writeProjectCSV(ctx, dst, id, emails)
		}
		if writeErr != nil {
			return writeErr
		}
		if gw != nil {
			if err := gw.Close(); err != nil {
				return err
			}
		}
		return bw.Flush()
	})
	if err != nil {
		return ExportFile{}, err
	}
	return ExportFile{Name: key + "." + format, Type: contentType, Encoding: encoding, Size: h.Size, File: h}, nil
}

// jsonStream writes JSON tokens using json.Encoder so escaping and key order match Encode(dump).
type jsonStream struct {
	w   io.Writer
	buf bytes.Buffer
	enc *json.Encoder
	err error
}

func newJSONStream(w io.Writer) *jsonStream {
	js := &jsonStream{w: w}
	js.enc = json.NewEncoder(&js.buf)
	return js
}

func (js *jsonStream) raw(s string) {
	if js.err != nil {
		return
	}
	_, js.err = io.WriteString(js.w, s)
}

func (js *jsonStream) val(v any) {
	if js.err != nil {
		return
	}
	js.buf.Reset()
	if err := js.enc.Encode(v); err != nil {
		js.err = err
		return
	}
	b := js.buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	_, js.err = js.w.Write(b)
}

func (js *jsonStream) item(first *bool, v any) {
	if !*first {
		js.raw(",")
	}
	*first = false
	js.val(v)
}

func positionMap[T any](items []T, id func(T) string) map[string]int {
	pos := make(map[string]int, len(items))
	for i, item := range items {
		pos[id(item)] = i
	}
	return pos
}

func (s *Service) writeProjectJSON(ctx context.Context, w io.Writer, id string, emails, drafts bool, viewerOwner string) error {
	return s.DB.ReadTx(ctx, func(q *store.Q) error {
		const liveIssues = `SELECT id FROM issues WHERE project_id = ? AND deleted_at IS NULL`
		shown := publishedOnly(drafts)
		livePages := `SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ? AND pg.deleted_at IS NULL` + shown

		var proj dumpProject
		err := q.Get(ctx, &proj, `SELECT id, workspace_id, key, name, description, icon, visibility, sprints_enabled, agent_approval, release_auto,
			agent_quiet_minutes, agent_take_back, parent_done, archive_after_days, sprints_auto, agent_text, standards, dates, dates_since, rank, next_issue_number, archived_at, created_at, updated_at FROM projects WHERE id = ?`, id)
		if err != nil {
			return orNotFound(err)
		}
		fields, err := projectFields(ctx, q, id)
		if err != nil {
			return err
		}

		statuses := []Status{}
		types := []IssueType{}
		transitions := []Transition{}
		labels := []dumpLabel{}
		sprints := []dumpSprint{}
		releases := []dumpRelease{}
		templates := []dumpTmpl{}
		var issueTemplateRows []templateRow
		standards := []dumpStandard{}

		for _, l := range []struct {
			dest  any
			query string
			args  []any
		}{
			{&statuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank, id`, []any{id}},
			{&types, `SELECT * FROM issue_types WHERE project_id = ? ORDER BY rank, id`, []any{id}},
			{&transitions, `SELECT * FROM status_transitions WHERE project_id = ? ORDER BY id`, []any{id}},
			{&labels, `SELECT id, workspace_id, name, color FROM labels WHERE id IN (SELECT label_id FROM issue_labels WHERE issue_id IN (` + liveIssues + `))
				OR id IN (SELECT label_id FROM page_labels WHERE page_id IN (` + livePages + `)) ORDER BY name, id`, []any{id, id}},
			{&sprints, `SELECT id, project_id, name, goal, state, start_date, end_date, started_at, closed_at, rank, created_at
				FROM sprints WHERE project_id = ? ORDER BY rank, id`, []any{id}},
			{&releases, `SELECT id, project_id, name, notes, state, release_date, released_at, rank, created_at
				FROM releases WHERE project_id = ? ORDER BY rank, id`, []any{id}},
			{&templates, `SELECT id, workspace_id, project_id, name, icon, body, required_sections, rank, created_at, updated_at FROM page_templates
				WHERE project_id = ? ORDER BY rank, id`, []any{id}},
			{&issueTemplateRows, `SELECT * FROM issue_templates WHERE project_id = ? ORDER BY rank, id`, []any{id}},
		} {
			if err := q.Select(ctx, l.dest, l.query, l.args...); err != nil {
				return err
			}
		}

		shipped := make([]Release, len(releases))
		for i, r := range releases {
			shipped[i].ID = r.ID
		}
		if err := attachGit(ctx, q, shipped, `JOIN releases r ON r.id = g.release_id WHERE r.project_id = ?`, id); err != nil {
			return err
		}
		for i, r := range shipped {
			if r.link != nil && r.link.out() {
				releases[i].GitHub = &dumpGitHub{r.link.Tag, r.link.URL, r.link.PublishedAt, r.link.Prerelease}
			}
		}

		at := Project{ID: id, WorkspaceID: proj.WorkspaceID}
		if err := q.Get(ctx, &at.StandardsFrom, `SELECT standards_from FROM projects WHERE id = ?`, id); err != nil {
			return err
		}
		projStandards, err := projectStandards(ctx, q, at)
		if err != nil {
			return err
		}
		for _, st := range projStandards {
			if deref(st.Source) == "project" {
				standards = append(standards, dumpStandard{st.TypeID, st.Standard})
			}
		}

		templateSet := make(map[string]bool, len(templates))
		for i := range templates {
			t := &templates[i]
			t.Sections, templateSet[t.ID] = sectionsOf(t.Body, fromJSON[[]string](t.SectionsRaw)), true
		}

		meta := &dump{Labels: labels, IssueTemplates: []dumpIssueTmpl{}}
		if err := meta.addIssueTemplates(ctx, q, issueTemplateRows); err != nil {
			return err
		}
		labels = meta.Labels
		issueTemplates := meta.IssueTemplates

		people, err := collectDumpPeople(ctx, q, proj.WorkspaceID, id, drafts, viewerOwner, liveIssues, livePages, fields, issueTemplates, emails)
		if err != nil {
			return err
		}

		labelPos := positionMap(labels, func(l dumpLabel) string { return l.ID })
		releasePos := positionMap(releases, func(r dumpRelease) string { return r.ID })
		byLabelPos := func(a, b string) int { return cmp.Compare(labelPos[a], labelPos[b]) }
		byReleasePos := func(a, b string) int { return cmp.Compare(releasePos[a], releasePos[b]) }

		js := newJSONStream(w)
		js.raw(`{"format":"kura","version":1,"project":`)
		js.val(proj)
		js.raw(`,"statuses":`)
		js.val(statuses)
		js.raw(`,"types":`)
		js.val(types)
		js.raw(`,"transitions":`)
		js.val(transitions)
		js.raw(`,"fields":`)
		js.val(fields)
		js.raw(`,"labels":`)
		js.val(labels)
		js.raw(`,"sprints":`)
		js.val(sprints)
		js.raw(`,"releases":`)
		js.val(releases)
		js.raw(`,"people":`)
		js.val(people)

		js.raw(`,"issues":[`)
		if err := streamDumpIssues(ctx, q, js, id, proj.Key, byLabelPos, byReleasePos); err != nil {
			return err
		}
		js.raw(`],"links":[`)
		if err := streamDumpLinks(ctx, q, js, id); err != nil {
			return err
		}
		js.raw(`],"comments":[`)
		if err := streamDumpComments(ctx, q, js, id, drafts); err != nil {
			return err
		}
		js.raw(`],"time_entries":[`)
		if err := streamByID[dumpTime](ctx, q, js,
			`SELECT id, issue_id, user_id, imported_name, note, started_at, ended_at, seconds, created_at FROM time_entries WHERE ended_at IS NOT NULL AND issue_id IN (`+liveIssues+`)`,
			[]any{id}, func(t dumpTime) string { return t.ID }); err != nil {
			return err
		}
		js.raw(`],"handovers":[`)
		if err := streamByID[Handover](ctx, q, js,
			`SELECT `+handoverColumns+` FROM handovers WHERE issue_id IN (`+liveIssues+`)`,
			[]any{id}, func(h Handover) string { return h.ID }); err != nil {
			return err
		}
		js.raw(`],"questions":[`)
		if err := streamDumpQuestions(ctx, q, js, id, viewerOwner, liveIssues); err != nil {
			return err
		}
		js.raw(`],"pages":[`)
		if err := streamDumpPages(ctx, q, js, id, drafts, templateSet, byLabelPos); err != nil {
			return err
		}
		js.raw(`],"templates":`)
		js.val(templates)
		js.raw(`,"issue_templates":`)
		js.val(issueTemplates)
		js.raw(`,"standards":`)
		js.val(standards)
		js.raw("}\n")
		return js.err
	})
}

func collectDumpPeople(ctx context.Context, q *store.Q, workspaceID, projectID string, drafts bool, viewerOwner, liveIssues, livePages string, fields []CustomField, issueTemplates []dumpIssueTmpl, emails bool) ([]dumpPerson, error) {
	ids := map[string]bool{}
	add := func(p ...*string) {
		for _, id := range p {
			if id != nil {
				ids[*id] = true
			}
		}
	}
	var members []string
	if err := q.Select(ctx, &members, `SELECT user_id FROM workspace_members WHERE workspace_id = ?`, workspaceID); err != nil {
		return nil, err
	}
	memberSet := make(map[string]bool, len(members))
	for _, id := range members {
		memberSet[id] = true
	}
	mentions := func(text string) {
		for _, id := range refs.Parse(text).UserIDs {
			if memberSet[id] {
				ids[id] = true
			}
		}
	}

	userFields := map[string]bool{}
	userFieldIDs := []string{}
	for _, f := range fields {
		if f.Type == "user" {
			userFields[f.ID] = true
			userFieldIDs = append(userFieldIDs, f.ID)
			if v, ok := f.DefaultValue.(string); ok {
				add(&v)
			}
		}
	}
	for i := range issueTemplates {
		for _, is := range issueTemplates[i].all() {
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

	var lastNum int64
	first := true
	for {
		var rows []struct {
			Number      int64   `db:"number"`
			AssigneeID  *string `db:"assignee_id"`
			ReporterID  *string `db:"reporter_id"`
			Description string  `db:"description"`
		}
		query := `SELECT number, assignee_id, reporter_id, description FROM issues WHERE project_id = ? AND deleted_at IS NULL`
		args := []any{projectID}
		if !first {
			query += ` AND number > ?`
			args = append(args, lastNum)
		}
		query += ` ORDER BY number LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &rows, query, args...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.AssigneeID, r.ReporterID)
			mentions(r.Description)
			lastNum = r.Number
		}
		if len(rows) < exportBatchSize {
			break
		}
		first = false
	}

	if len(userFieldIDs) > 0 {
		var rawValues []string
		if err := q.SelectIn(ctx, &rawValues, `SELECT DISTINCT value FROM custom_field_values WHERE issue_id IN (`+liveIssues+`) AND field_id IN (?)`, projectID, userFieldIDs); err != nil {
			return nil, err
		}
		for _, raw := range rawValues {
			if v, ok := fromJSON[any](raw).(string); ok {
				add(&v)
			}
		}
	}

	for _, query := range []struct {
		sql  string
		args []any
	}{
		{`SELECT DISTINCT created_by FROM issue_urls WHERE created_by IS NOT NULL AND issue_id IN (` + liveIssues + `)`, []any{projectID}},
		{`SELECT DISTINCT l.created_by FROM issue_links l JOIN issues a ON a.id = l.source_id JOIN issues b ON b.id = l.target_id WHERE l.created_by IS NOT NULL AND a.project_id = ? AND a.deleted_at IS NULL AND b.project_id = ? AND b.deleted_at IS NULL`, []any{projectID, projectID}},
		{`SELECT DISTINCT user_id FROM time_entries WHERE ended_at IS NOT NULL AND user_id IS NOT NULL AND issue_id IN (` + liveIssues + `)`, []any{projectID}},
		{`SELECT DISTINCT author_id FROM handovers WHERE author_id IS NOT NULL AND issue_id IN (` + liveIssues + `)`, []any{projectID}},
		{`SELECT DISTINCT author_id FROM page_revisions WHERE author_id IS NOT NULL AND page_id IN (` + livePages + `)`, []any{projectID}},
	} {
		var cols []string
		if err := q.Select(ctx, &cols, query.sql, query.args...); err != nil {
			return nil, err
		}
		for _, u := range cols {
			ids[u] = true
		}
	}

	var questionUsers []struct {
		AskedBy    *string `db:"asked_by"`
		AnsweredBy *string `db:"answered_by"`
		ToUser     *string `db:"to_user"`
		SeenBy     *string `db:"seen_by"`
	}
	qWhere := `qx.issue_id IN (` + liveIssues + `)`
	qArgs := []any{projectID}
	if viewerOwner != "" {
		qWhere = `(` + qWhere + ` OR (qx.issue_id IS NULL AND qx.project_id = ? AND (` + questionMatchesReceiverSQL("qx", "?") + ` OR COALESCE(qu.owner_id, qm.owner_id, qx.asked_by) = ?)))`
		qArgs = append(qArgs, projectID, viewerOwner, viewerOwner)
	}
	qFrom := `FROM questions qx LEFT JOIN users qu ON qu.id = qx.asked_by LEFT JOIN users qm ON qm.id = qu.program_of WHERE ` + qWhere
	if err := q.Select(ctx, &questionUsers, `SELECT DISTINCT qx.asked_by, qx.answered_by, qx.to_user, qx.seen_by `+qFrom, qArgs...); err != nil {
		return nil, err
	}
	for _, r := range questionUsers {
		add(r.AskedBy, r.AnsweredBy, r.ToUser, r.SeenBy)
	}
	var qrUsers []struct {
		UserID     *string `db:"user_id"`
		SeenBy     *string `db:"seen_by"`
		AnsweredBy *string `db:"answered_by"`
	}
	if err := q.Select(ctx, &qrUsers, `SELECT DISTINCT qr.user_id, qr.seen_by, qr.answered_by FROM question_receivers qr WHERE qr.question_id IN (SELECT qx.id `+qFrom+`)`, qArgs...); err != nil {
		return nil, err
	}
	for _, r := range qrUsers {
		add(r.UserID, r.SeenBy, r.AnsweredBy)
	}
	var qtAuthors []string
	if err := q.Select(ctx, &qtAuthors, `SELECT DISTINCT qt.author_id FROM question_texts qt WHERE qt.author_id IS NOT NULL AND qt.question_id IN (SELECT qx.id `+qFrom+`)`, qArgs...); err != nil {
		return nil, err
	}
	for _, id := range qtAuthors {
		ids[id] = true
	}

	var lastID string
	first = true
	pageJoin := `LEFT JOIN pages pg ON pg.id = c.page_id AND pg.deleted_at IS NULL` + publishedOnly(drafts)
	for {
		var rows []struct {
			ID       string  `db:"id"`
			AuthorID *string `db:"author_id"`
			Body     string  `db:"body"`
		}
		query := `SELECT c.id, c.author_id, c.body FROM comments c
			LEFT JOIN issues i ON i.id = c.issue_id AND i.project_id = ? AND i.deleted_at IS NULL
			` + pageJoin + `
			LEFT JOIN spaces sp ON sp.id = pg.space_id AND sp.project_id = ?
			WHERE (i.id IS NOT NULL OR sp.id IS NOT NULL)`
		args := []any{projectID, projectID}
		if !first {
			query += ` AND c.id > ?`
			args = append(args, lastID)
		}
		query += ` ORDER BY c.id LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &rows, query, args...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.AuthorID)
			mentions(r.Body)
			lastID = r.ID
		}
		if len(rows) < exportBatchSize {
			break
		}
		first = false
	}

	var lastRank string
	lastID = ""
	first = true
	for {
		var rows []struct {
			ID          string  `db:"id"`
			Rank        string  `db:"rank"`
			CreatedBy   *string `db:"created_by"`
			UpdatedBy   *string `db:"updated_by"`
			ConfirmedBy *string `db:"confirmed_by"`
			Body        string  `db:"body"`
		}
		query := `SELECT pg.id, pg.rank, pg.created_by, pg.updated_by, pg.confirmed_by, pg.body FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ? AND pg.deleted_at IS NULL` + publishedOnly(drafts)
		args := []any{projectID}
		if !first {
			query += ` AND (pg.rank > ? OR (pg.rank = ? AND pg.id > ?))`
			args = append(args, lastRank, lastRank, lastID)
		}
		query += ` ORDER BY pg.rank, pg.id LIMIT ?`
		args = append(args, exportPageBatchSize)
		if err := q.Select(ctx, &rows, query, args...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.CreatedBy, r.UpdatedBy, r.ConfirmedBy)
			mentions(r.Body)
			lastRank, lastID = r.Rank, r.ID
		}
		if len(rows) < exportPageBatchSize {
			break
		}
		first = false
	}

	if len(ids) == 0 {
		return []dumpPerson{}, nil
	}
	var found []dumpPerson
	if err := q.SelectIn(ctx, &found, `SELECT id, name, email FROM users WHERE id IN (?) ORDER BY name, id`, slices.Sorted(maps.Keys(ids))); err != nil {
		return nil, err
	}
	if !emails {
		for i := range found {
			found[i].Email = nil
		}
	}
	names := make(map[string]string, len(found))
	for _, p := range found {
		names[p.ID] = p.Name
	}
	// The table has only their IDs, and where the file goes they can mean nobody.
	for i := range issueTemplates {
		for _, is := range issueTemplates[i].all() {
			if is.Assignee != nil {
				is.Assignee.Name = cmp.Or(names[is.Assignee.ID], is.Assignee.Name)
			}
		}
	}
	return orEmpty(found), nil
}

func streamDumpIssues(ctx context.Context, q *store.Q, js *jsonStream, projectID, projectKey string, byLabelPos, byReleasePos func(a, b string) int) error {
	var lastNum int64
	firstBatch, firstItem := true, true
	for {
		var batch []dumpIssue
		query := `SELECT i.id, i.number, i.type_id, parent.id AS parent_id, i.status_id, i.sprint_id, i.title, i.description, i.priority, i.assignee_id, i.reporter_id, i.imported_name, i.estimate,
			i.start_date, i.due_date, i.recurrence, i.rank, i.revision, i.resolved_at, i.archived_at, i.created_at, i.updated_at, NOT (` + notOutside + `) AS outside, i.from_outside_job
			FROM issues i LEFT JOIN issues parent ON parent.id = i.parent_id AND parent.project_id = i.project_id AND parent.deleted_at IS NULL
			WHERE i.project_id = ? AND i.deleted_at IS NULL`
		args := []any{projectID}
		if !firstBatch {
			query += ` AND i.number > ?`
			args = append(args, lastNum)
		}
		query += ` ORDER BY i.number LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &batch, query, args...); err != nil {
			return err
		}
		if len(batch) == 0 {
			return js.err
		}

		ids := make([]string, len(batch))
		byID := make(map[string]*dumpIssue, len(batch))
		for i := range batch {
			is := &batch[i]
			is.Key = issueKey(projectKey, is.Number)
			is.LabelIDs, is.ReleaseIDs, is.Fields, is.URLs = []string{}, []string{}, map[string]any{}, []IssueURL{}
			ids[i], byID[is.ID] = is.ID, is
			lastNum = is.Number
		}

		var labels, releases []struct {
			IssueID string `db:"issue_id"`
			ID      string `db:"id"`
		}
		var values []struct {
			IssueID string `db:"issue_id"`
			FieldID string `db:"field_id"`
			Value   string `db:"value"`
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
		if err := q.SelectIn(ctx, &labels, `SELECT issue_id, label_id AS id FROM issue_labels WHERE issue_id IN (?)`, ids); err != nil {
			return err
		}
		if err := q.SelectIn(ctx, &releases, `SELECT issue_id, release_id AS id FROM issue_releases WHERE kind = 'fixes' AND issue_id IN (?)`, ids); err != nil {
			return err
		}
		if err := q.SelectIn(ctx, &values, `SELECT issue_id, field_id, value FROM custom_field_values WHERE issue_id IN (?)`, ids); err != nil {
			return err
		}
		if err := q.SelectIn(ctx, &urls, `SELECT * FROM issue_urls WHERE issue_id IN (?) ORDER BY id`, ids); err != nil {
			return err
		}
		if err := q.SelectIn(ctx, &origins, `SELECT gi.id, gi.issue_id, gi.url, gi.number, gi.created_at, gr.name AS repo FROM git_issues gi JOIN project_repos pr ON pr.id = gi.project_repo_id
			JOIN git_repos gr ON gr.id = pr.repo_id WHERE gi.issue_id IN (?) ORDER BY gi.id`, ids); err != nil {
			return err
		}
		for _, l := range labels {
			if is := byID[l.IssueID]; is != nil {
				is.LabelIDs = append(is.LabelIDs, l.ID)
			}
		}
		for _, r := range releases {
			if is := byID[r.IssueID]; is != nil {
				is.ReleaseIDs = append(is.ReleaseIDs, r.ID)
			}
		}
		for _, v := range values {
			if is := byID[v.IssueID]; is != nil {
				is.Fields[v.FieldID] = fromJSON[any](v.Value)
			}
		}
		for _, u := range urls {
			if is := byID[u.IssueID]; is != nil {
				is.URLs = append(is.URLs, u)
			}
		}
		// Where an issue is from. An import makes an ordinary link of it.
		for _, g := range origins {
			if is := byID[g.IssueID]; is != nil && !slices.ContainsFunc(is.URLs, func(u IssueURL) bool { return sameIssueURL(u.URL, g.URL) }) {
				is.URLs = append(is.URLs, IssueURL{ID: g.ID, IssueID: g.IssueID, Kind: "link", URL: g.URL, Title: g.Repo + " #" + strconv.FormatInt(g.Number, 10), CreatedAt: g.CreatedAt})
			}
		}
		for i := range batch {
			is := &batch[i]
			slices.SortFunc(is.LabelIDs, byLabelPos)
			slices.SortFunc(is.ReleaseIDs, byReleasePos)
			js.item(&firstItem, is)
		}
		if js.err != nil {
			return js.err
		}
		if len(batch) < exportBatchSize {
			return nil
		}
		firstBatch = false
	}
}

func streamDumpLinks(ctx context.Context, q *store.Q, js *jsonStream, projectID string) error {
	var lastID string
	firstBatch, firstItem := true, true
	for {
		var batch []dumpLink
		query := `SELECT l.id, l.source_id, l.target_id, l.kind, l.created_by, l.created_at, l.resolved_at
			FROM issue_links l JOIN issues a ON a.id = l.source_id JOIN issues b ON b.id = l.target_id
			WHERE a.project_id = ? AND a.deleted_at IS NULL AND b.project_id = ? AND b.deleted_at IS NULL`
		args := []any{projectID, projectID}
		if !firstBatch {
			query += ` AND l.id > ?`
			args = append(args, lastID)
		}
		query += ` ORDER BY l.id LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &batch, query, args...); err != nil {
			return err
		}
		for _, item := range batch {
			js.item(&firstItem, item)
			lastID = item.ID
		}
		if js.err != nil {
			return js.err
		}
		if len(batch) < exportBatchSize {
			return nil
		}
		firstBatch = false
	}
}

func streamDumpComments(ctx context.Context, q *store.Q, js *jsonStream, projectID string, drafts bool) error {
	var lastID string
	firstBatch, firstItem := true, true
	pageJoin := `LEFT JOIN pages pg ON pg.id = c.page_id AND pg.deleted_at IS NULL` + publishedOnly(drafts)
	for {
		var batch []dumpComment
		query := `SELECT c.id, c.issue_id, c.page_id, c.parent_id, c.author_id, c.imported_name, c.body, c.resolved_at, c.edited_at, c.created_at FROM comments c
			LEFT JOIN issues i ON i.id = c.issue_id AND i.project_id = ? AND i.deleted_at IS NULL
			` + pageJoin + `
			LEFT JOIN spaces sp ON sp.id = pg.space_id AND sp.project_id = ?
			WHERE (i.id IS NOT NULL OR sp.id IS NOT NULL)`
		args := []any{projectID, projectID}
		if !firstBatch {
			query += ` AND c.id > ?`
			args = append(args, lastID)
		}
		query += ` ORDER BY c.id LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &batch, query, args...); err != nil {
			return err
		}
		for _, item := range batch {
			js.item(&firstItem, item)
			lastID = item.ID
		}
		if js.err != nil {
			return js.err
		}
		if len(batch) < exportBatchSize {
			return nil
		}
		firstBatch = false
	}
}

func streamByID[T any](ctx context.Context, q *store.Q, js *jsonStream, baseQuery string, baseArgs []any, idOf func(T) string) error {
	var lastID string
	firstBatch, firstItem := true, true
	for {
		var batch []T
		query := baseQuery
		args := slices.Clone(baseArgs)
		if !firstBatch {
			query += ` AND id > ?`
			args = append(args, lastID)
		}
		query += ` ORDER BY id LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &batch, query, args...); err != nil {
			return err
		}
		for _, item := range batch {
			js.item(&firstItem, item)
			lastID = idOf(item)
		}
		if js.err != nil {
			return js.err
		}
		if len(batch) < exportBatchSize {
			return nil
		}
		firstBatch = false
	}
}

func streamDumpQuestions(ctx context.Context, q *store.Q, js *jsonStream, projectID, viewerOwner, liveIssues string) error {
	var lastID string
	firstBatch, firstItem := true, true
	for {
		var ids []string
		query := `SELECT qx.id FROM questions qx
			LEFT JOIN users qu ON qu.id = qx.asked_by
			LEFT JOIN users qm ON qm.id = qu.program_of
			WHERE `
		args := []any{projectID}
		if viewerOwner != "" {
			query += `(qx.issue_id IN (` + liveIssues + `) OR (qx.issue_id IS NULL AND qx.project_id = ? AND (` + questionMatchesReceiverSQL("qx", "?") + ` OR COALESCE(qu.owner_id, qm.owner_id, qx.asked_by) = ?)))`
			args = append(args, projectID, viewerOwner, viewerOwner)
		} else {
			query += `qx.issue_id IN (` + liveIssues + `)`
		}
		if !firstBatch {
			query += ` AND qx.id > ?`
			args = append(args, lastID)
		}
		query += ` ORDER BY qx.id LIMIT ?`
		args = append(args, exportBatchSize)
		if err := q.Select(ctx, &ids, query, args...); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		var pick filter
		pick.in("id", ids)
		batch, err := selectQuestions(ctx, q, "WHERE "+pick.String()+" ORDER BY id", pick.args...)
		if err != nil {
			return err
		}
		for _, item := range batch {
			js.item(&firstItem, item)
			lastID = item.ID
		}
		if js.err != nil {
			return js.err
		}
		if len(batch) < exportBatchSize {
			return nil
		}
		firstBatch = false
	}
}

func streamDumpPages(ctx context.Context, q *store.Q, js *jsonStream, projectID string, drafts bool, templateSet map[string]bool, byLabelPos func(a, b string) int) error {
	shown := publishedOnly(drafts)
	parCond := `par.id = pg.parent_id AND par.space_id = pg.space_id AND par.deleted_at IS NULL`
	repCond := `rep.id = pg.replaced_by AND rep.space_id = pg.space_id AND rep.deleted_at IS NULL`
	if !drafts {
		parCond += ` AND par.state = 'published'`
		repCond += ` AND rep.state = 'published'`
	}
	var lastRank, lastID string
	firstBatch, firstItem := true, true
	for {
		var batch []dumpPage
		query := `SELECT pg.id, par.id AS parent_id, pg.title, pg.icon, ` + pageKindSQL + `, pg.body, pg.state, pg.rank, pg.revision, pg.template_id, rep.id AS replaced_by, pg.created_by, pg.updated_by,
			pg.confirmed_at, pg.confirmed_by, pg.confirmed_revision,
			pg.archived_at, pg.created_at, pg.updated_at FROM pages pg JOIN spaces sp ON sp.id = pg.space_id
			LEFT JOIN pages par ON ` + parCond + `
			LEFT JOIN pages rep ON ` + repCond + `
			WHERE sp.project_id = ? AND pg.deleted_at IS NULL` + shown
		args := []any{projectID}
		if !firstBatch {
			query += ` AND (pg.rank > ? OR (pg.rank = ? AND pg.id > ?))`
			args = append(args, lastRank, lastRank, lastID)
		}
		query += ` ORDER BY pg.rank, pg.id LIMIT ?`
		args = append(args, exportPageBatchSize)
		if err := q.Select(ctx, &batch, query, args...); err != nil {
			return err
		}
		if len(batch) == 0 {
			return js.err
		}
		ids := make([]string, len(batch))
		byID := make(map[string]*dumpPage, len(batch))
		for i := range batch {
			p := &batch[i]
			p.LabelIDs, p.Issues, p.Revisions = []string{}, []dumpPageIssue{}, []dumpRevision{}
			if p.TemplateID != nil && !templateSet[*p.TemplateID] {
				p.TemplateID = nil
			}
			if p.ConfirmedAt != nil && p.ConfirmedRevision != nil {
				p.Confirmed = &Confirmation{p.ConfirmedBy, *p.ConfirmedAt, *p.ConfirmedRevision, p.Revision > *p.ConfirmedRevision}
			}
			ids[i], byID[p.ID] = p.ID, p
			lastRank, lastID = p.Rank, p.ID
		}
		var pageLabels []struct {
			PageID string `db:"page_id"`
			ID     string `db:"id"`
		}
		var pageIssues []dumpPageIssue
		var revisions []dumpRevision
		if err := q.SelectIn(ctx, &pageLabels, `SELECT page_id, label_id AS id FROM page_labels WHERE page_id IN (?)`, ids); err != nil {
			return err
		}
		if err := q.SelectIn(ctx, &pageIssues, `SELECT pi.page_id, pi.issue_id, pi.origin, pi.created_at FROM page_issues pi JOIN issues i ON i.id = pi.issue_id
			WHERE pi.page_id IN (?) AND i.project_id = ? AND i.deleted_at IS NULL ORDER BY i.number`, ids, projectID); err != nil {
			return err
		}
		if err := q.SelectIn(ctx, &revisions, `SELECT page_id, revision, title, body, author_id, imported_name, note, created_at FROM page_revisions
			WHERE page_id IN (?) ORDER BY page_id, revision`, ids); err != nil {
			return err
		}
		for _, l := range pageLabels {
			if p := byID[l.PageID]; p != nil {
				p.LabelIDs = append(p.LabelIDs, l.ID)
			}
		}
		for _, v := range pageIssues {
			if p := byID[v.PageID]; p != nil {
				p.Issues = append(p.Issues, v)
			}
		}
		for _, r := range revisions {
			if p := byID[r.PageID]; p != nil {
				p.Revisions = append(p.Revisions, r)
			}
		}
		for i := range batch {
			p := &batch[i]
			slices.SortFunc(p.LabelIDs, byLabelPos)
			js.item(&firstItem, p)
		}
		if js.err != nil {
			return js.err
		}
		if len(batch) < exportPageBatchSize {
			return nil
		}
		firstBatch = false
	}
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

func (s *Service) writeProjectCSV(ctx context.Context, w io.Writer, id string, emails bool) error {
	return s.DB.ReadTx(ctx, func(q *store.Q) error {
		var projectKey string
		if err := q.Get(ctx, &projectKey, `SELECT key FROM projects WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		type named struct {
			ID   string `db:"id"`
			Name string `db:"name"`
		}
		var types, statuses, sprints, labels []named
		for _, l := range []struct {
			dest  *[]named
			query string
		}{
			{&types, `SELECT id, name FROM issue_types WHERE project_id = ?`},
			{&statuses, `SELECT id, name FROM statuses WHERE project_id = ?`},
			{&sprints, `SELECT id, name FROM sprints WHERE project_id = ?`},
			{&labels, `SELECT id, name FROM labels WHERE id IN (SELECT label_id FROM issue_labels WHERE issue_id IN (SELECT id FROM issues WHERE project_id = ? AND deleted_at IS NULL)) ORDER BY name, id`},
		} {
			if err := q.Select(ctx, l.dest, l.query, id); err != nil {
				return err
			}
		}
		typeNames := make(map[string]string, len(types))
		for _, t := range types {
			typeNames[t.ID] = t.Name
		}
		statusNames := make(map[string]string, len(statuses))
		for _, st := range statuses {
			statusNames[st.ID] = st.Name
		}
		sprintNames := make(map[string]string, len(sprints))
		for _, sp := range sprints {
			sprintNames[sp.ID] = sp.Name
		}
		labelNames := make(map[string]string, len(labels))
		labelPos := make(map[string]int, len(labels))
		for i, l := range labels {
			labelNames[l.ID] = l.Name
			labelPos[l.ID] = i
		}
		byLabelPos := func(a, b string) int { return cmp.Compare(labelPos[a], labelPos[b]) }

		out := csv.NewWriter(w)
		if err := out.Write(csvHeader); err != nil {
			return err
		}

		emailSelect, emailJoin := `NULL AS assignee_email`, ``
		if emails {
			emailSelect, emailJoin = `u.email AS assignee_email`, ` LEFT JOIN users u ON u.id = i.assignee_id`
		}
		var lastNum int64
		first := true
		for {
			var batch []struct {
				ID            string   `db:"id"`
				Number        int64    `db:"number"`
				TypeID        string   `db:"type_id"`
				ParentNumber  *int64   `db:"parent_number"`
				StatusID      string   `db:"status_id"`
				SprintID      *string  `db:"sprint_id"`
				Title         string   `db:"title"`
				Description   string   `db:"description"`
				Priority      string   `db:"priority"`
				AssigneeEmail *string  `db:"assignee_email"`
				Estimate      *float64 `db:"estimate"`
				StartDate     *string  `db:"start_date"`
				DueDate       *string  `db:"due_date"`
			}
			query := `SELECT i.id, i.number, i.type_id, parent.number AS parent_number, i.status_id, i.sprint_id, i.title, i.description, i.priority, ` + emailSelect + `, i.estimate, i.start_date, i.due_date
				FROM issues i LEFT JOIN issues parent ON parent.id = i.parent_id AND parent.project_id = i.project_id AND parent.deleted_at IS NULL` + emailJoin + `
				WHERE i.project_id = ? AND i.deleted_at IS NULL`
			args := []any{id}
			if !first {
				query += ` AND i.number > ?`
				args = append(args, lastNum)
			}
			query += ` ORDER BY i.number LIMIT ?`
			args = append(args, exportBatchSize)
			if err := q.Select(ctx, &batch, query, args...); err != nil {
				return err
			}
			if len(batch) == 0 {
				break
			}
			ids := make([]string, len(batch))
			for i, is := range batch {
				ids[i] = is.ID
			}
			var issueLabels []struct {
				IssueID string `db:"issue_id"`
				ID      string `db:"id"`
			}
			if err := q.SelectIn(ctx, &issueLabels, `SELECT issue_id, label_id AS id FROM issue_labels WHERE issue_id IN (?)`, ids); err != nil {
				return err
			}
			labelsOf := make(map[string][]string, len(batch))
			for _, l := range issueLabels {
				labelsOf[l.IssueID] = append(labelsOf[l.IssueID], l.ID)
			}
			for _, is := range batch {
				estimate := ""
				if is.Estimate != nil {
					estimate = strconv.FormatFloat(*is.Estimate, 'f', -1, 64)
				}
				parentKey := ""
				if is.ParentNumber != nil {
					parentKey = issueKey(projectKey, *is.ParentNumber)
				}
				ls := labelsOf[is.ID]
				slices.SortFunc(ls, byLabelPos)
				names := make([]string, len(ls))
				for i, lid := range ls {
					names[i] = labelNames[lid]
				}
				row := []string{issueKey(projectKey, is.Number), is.Title, is.Description, typeNames[is.TypeID], statusNames[is.StatusID], is.Priority, deref(is.AssigneeEmail),
					parentKey, sprintNames[deref(is.SprintID)], estimate, deref(is.StartDate), deref(is.DueDate), strings.Join(names, ",")}
				for i := range row {
					row[i] = csvCell(row[i])
				}
				if err := out.Write(row); err != nil {
					return err
				}
				lastNum = is.Number
			}
			out.Flush()
			if err := out.Error(); err != nil {
				return err
			}
			if len(batch) < exportBatchSize {
				break
			}
			first = false
		}
		out.Flush()
		return out.Error()
	})
}

// publishedOnly narrows a query on pages pg for people who cannot see drafts.
func publishedOnly(drafts bool) string {
	if drafts {
		return ""
	}
	return ` AND pg.state = 'published'`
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
	if a.outsideConfined() {
		return ImportResult{}, errOutsideScope
	}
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
	// credit resolves who a row of the file belongs to here.
	creditState importCredit
	// templates does the same for page templates.
	templates map[string]string
	keys      *regexp.Regexp
	number    map[int64]bool
}

// importCredit decides whether an imported record credits a Kura user or falls
// back to imported_name. Only a workspace manager importing in a browser
// session may credit accounts other than the actor's own.
type importCredit struct {
	actorID  string
	managed  bool
	known    map[string]string
	credited map[string]string
	names    map[string]string
	withheld bool
	vouched  bool
}

func newImportCredit(actorID string, managed bool) importCredit {
	return importCredit{
		actorID:  actorID,
		managed:  managed,
		known:    map[string]string{},
		credited: map[string]string{},
		names:    map[string]string{},
	}
}

func (c *importCredit) allow(sourceID, userID, displayName string) {
	if sourceID == "" {
		return
	}
	if displayName != "" {
		c.names[sourceID] = displayName
	}
	if userID != "" {
		c.known[sourceID] = userID
		if c.managed || userID == c.actorID {
			c.credited[sourceID] = userID
		}
	}
}

func (c *importCredit) resolve(old, imported *string) (id, name *string, err error) {
	if old != nil {
		if user := c.credited[*old]; user != "" {
			c.vouched = c.vouched || user != c.actorID
			return &user, nil, nil
		}
		c.withheld = c.withheld || c.known[*old] != "" && c.names[*old] != ""
		if given := c.names[*old]; given != "" {
			imported = &given
		}
	}
	given, err := line("Name", deref(imported), 0, 80)
	return nil, optional(given), err
}

func rewriteIssueKeys(v string, re *regexp.Regexp, targetKey string, hasNumber func(int64) bool) string {
	return re.ReplaceAllStringFunc(v, func(key string) string {
		n, _ := strconv.ParseInt(key[strings.LastIndexByte(key, '-')+1:], 10, 64)
		if hasNumber(n) {
			return issueKey(targetKey, n)
		}
		return key
	})
}

func nextIssueNumberFrom(base int64, numbers ...int64) (int64, error) {
	if base > math.MaxInt32 {
		return 0, errBadExport
	}
	next := max(base, 1)
	for _, n := range numbers {
		if n < 1 || n > math.MaxInt32 {
			return 0, errBadExport
		}
		next = max(next, n+1)
	}
	return next, nil
}

func raiseNextIssueNumber(ctx context.Context, q *store.Q, projectID string, minNext int64) error {
	if minNext < 1 {
		minNext = 1
	}
	return q.Exec(ctx, `UPDATE projects SET next_issue_number = ? WHERE id = ? AND next_issue_number < ?`, minNext, projectID, minNext)
}

func nextImportRank(srcRank, last string) (string, error) {
	if validRank(srcRank) && srcRank > last {
		return srcRank, nil
	}
	return store.RankBetween(last, "")
}

func applyImportFieldValue(ctx context.Context, q *store.Q, f CustomField, issueID string, v any) error {
	if isEmptyValue(v) {
		return nil
	}
	f.Options = slices.Concat(f.Options, f.Hidden)
	if err := f.check(v); err != nil {
		return err
	}
	return q.Insert(ctx, "custom_field_values", "issue_id, field_id, value", issueID, f.ID, toJSON(v))
}

func loadWorkspaceLabelMap(ctx context.Context, q *store.Q, workspaceID string) (map[string]string, error) {
	var have []dumpLabel
	if err := q.Select(ctx, &have, `SELECT id, workspace_id, name, color FROM labels WHERE workspace_id = ?`, workspaceID); err != nil {
		return nil, err
	}
	known := make(map[string]string, len(have))
	for _, l := range have {
		known[strings.ToLower(l.Name)] = l.ID
	}
	return known, nil
}

func ensureImportLabel(ctx context.Context, q *store.Q, workspaceID string, known map[string]string, rawName, rawColor, requestedID string) (id string, reused bool, err error) {
	name, err := line("Label name", rawName, 1, 80)
	if err != nil {
		return "", false, err
	}
	col, err := color(rawColor)
	if err != nil {
		// Other names are shown as gray anyway.
		col = "gray"
	}
	lower := strings.ToLower(name)
	if existing := known[lower]; existing != "" {
		return existing, true, nil
	}
	id = firstNonEmpty(requestedID, store.NewID())
	if err := q.Insert(ctx, "labels", "id, workspace_id, name, color", id, workspaceID, name, col); err != nil {
		return "", false, err
	}
	known[lower] = id
	return id, false, nil
}

func indexComment(ctx context.Context, q *store.Q, workspaceID, projectID string, issueID, pageID *string, commentID, body string) error {
	return q.IndexDoc(ctx, store.SearchDoc{Kind: "comment", ID: commentID, WorkspaceID: workspaceID, ProjectID: &projectID,
		IssueID: issueID, PageID: pageID, Body: body})
}

func countIncompleteProject(ctx context.Context, q *store.Q, projectID string) (int, error) {
	var n int
	err := q.Get(ctx, &n, `SELECT (SELECT COUNT(*) FROM issues WHERE project_id = ? AND standard_missing IS NOT NULL)
		+ (SELECT COUNT(*) FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ? AND pg.standard_missing IS NOT NULL)`, projectID, projectID)
	return n, err
}

func insertImportIssueURL(ctx context.Context, q *store.Q, issueID string, src IssueURL, createdBy *string) (IssueURL, bool, error) {
	u, err := newIssueURL(IssueURLInput{URL: src.URL, Title: src.Title, Kind: src.Kind, State: src.State})
	if err != nil {
		return IssueURL{}, false, err
	}
	u.IssueID, u.CreatedAt, u.CreatedBy = issueID, src.CreatedAt, createdBy
	all, err := issueURLs(ctx, q, issueID)
	if err != nil {
		return IssueURL{}, false, err
	}
	if matches := matchingIssueURLs(all, u.URL, nil, nil); len(matches) > 0 {
		plan := mergeIssueURLGroup(append(matches, u), false)
		plan.drop = slices.DeleteFunc(plan.drop, func(id string) bool { return id == u.ID })
		if err := applyIssueURLMerge(ctx, q, plan); err != nil {
			return IssueURL{}, true, err
		}
		if plan.winner.ID != "" {
			return plan.winner, true, nil
		}
		return u, true, nil
	}
	return u, false, insertIssueURL(ctx, q, u)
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
			creditState: newImportCredit(a.UserID, workspaceLevel(role) == canManage && a.Person() == nil)}
		for _, step := range []func(context.Context) error{
			func(ctx context.Context) error { return m.project(ctx, workspaceID, in.Key) },
			m.people, m.workflow, m.labels, m.planning, m.issues, m.standards, m.issueTemplates, m.pages, m.discussion, m.agentWork, m.marks,
		} {
			if err := step(ctx); err != nil {
				return err
			}
		}
		if m.creditState.vouched {
			if err := q.Exec(ctx, `UPDATE spaces SET vouched = TRUE WHERE project_id = ?`, m.p.ID); err != nil {
				return err
			}
		}
		if m.creditState.withheld {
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
	return m.creditState.resolve(old, imported)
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
		v = rewriteIssueKeys(v, m.keys, m.p.Key, func(n int64) bool { return m.number[n] })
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
	if m.p.Rank, err = nextImportRank(src.Rank, last); err != nil {
		return err
	}
	nums := make([]int64, len(m.d.Issues))
	for i, is := range m.d.Issues {
		if m.number[is.Number] {
			return errBadExport
		}
		m.number[is.Number] = true
		nums[i] = is.Number
	}
	next, err := nextIssueNumberFrom(src.NextIssueNumber, nums...)
	if err != nil {
		return err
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
	var err error
	m.res.Incomplete, err = countIncompleteProject(ctx, m.q, m.p.ID)
	return err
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
		if id := found[lowerEmail(deref(p.Email))]; id != "" {
			m.ids[p.ID] = id
			m.creditState.allow(p.ID, id, p.Name)
			continue
		}
		m.creditState.allow(p.ID, "", p.Name)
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
	known, err := loadWorkspaceLabelMap(ctx, m.q, m.p.WorkspaceID)
	if err != nil {
		return err
	}
	for _, src := range m.d.Labels {
		if m.ids[src.ID] != "" {
			return errBadExport
		}
		name, err := line("Label name", src.Name, 1, 80)
		if err != nil {
			return err
		}
		if existing := known[strings.ToLower(name)]; existing != "" {
			m.ids[src.ID] = existing
			continue
		}
		newID, err := m.newID(src.ID)
		if err != nil {
			return err
		}
		if _, _, err := ensureImportLabel(ctx, m.q, m.p.WorkspaceID, known, name, src.Color, newID); err != nil {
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
			estimate, start_date, due_date, recurrence, rank, revision, resolved_at, archived_at, created_at, updated_at, checklist_total, checklist_done, outside, from_outside_job`,
			id, m.p.ID, is.Number, typeID, statusID, sprintID, title, desc, is.Priority, assignee, reporter, imported,
			is.Estimate, is.StartDate, is.DueDate, is.Recurrence, is.Rank, max(is.Revision, 1), resolved, is.ArchivedAt, is.CreatedAt, is.UpdatedAt, checks, checked, is.Outside, is.FromOutsideJob); err != nil {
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
			f.ID = m.ids[field]
			if err := applyImportFieldValue(ctx, m.q, f, id, v); err != nil {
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
	createdBy, _, err := m.credit(src.CreatedBy, nil)
	if err != nil {
		return err
	}
	_, _, err = insertImportIssueURL(ctx, m.q, issueID, src, createdBy)
	return err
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
		kind := p.Kind
		if kind == "" {
			kind = pageKindMarkdown
		}
		if !oneOf(kind, pageKindMarkdown, pageKindHTML) {
			return errBadExport
		}
		var content string
		if kind == pageKindHTML {
			content, err = htmlBody(p.Body)
		} else {
			content, err = m.text(p.Body)
		}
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
		var tplID *string
		if kind != pageKindHTML {
			tplID = optional(m.templates[deref(p.TemplateID)])
		}
		if err := m.q.Insert(ctx, "pages", `id, space_id, title, icon, body, state, template_id, created_by, updated_by, rank, revision, archived_at, created_at, updated_at`,
			id, spaceID, title, icon, content, p.State, tplID, createdBy, updatedBy, p.Rank, revision, p.ArchivedAt, p.CreatedAt, p.UpdatedAt); err != nil {
			return err
		}
		if kind == pageKindHTML {
			if err := m.q.Insert(ctx, "html_pages", "page_id", id); err != nil {
				return err
			}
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
		if kind != pageKindHTML {
			bodies[id] = content
		}
		revisions := p.Revisions
		if len(revisions) == 0 {
			revisions = []dumpRevision{{Revision: revision, Title: p.Title, Body: p.Body, AuthorID: p.UpdatedBy, CreatedAt: p.UpdatedAt}}
		}
		for _, r := range revisions {
			var old string
			if kind == pageKindHTML {
				old, err = htmlBody(r.Body)
			} else {
				old, err = m.text(r.Body)
			}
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
		searchBody := content
		if kind == pageKindHTML {
			searchBody = HTMLText(content)
		}
		if err := m.q.IndexDoc(ctx, store.SearchDoc{Kind: "page", ID: id, WorkspaceID: m.p.WorkspaceID, ProjectID: &m.p.ID, PageID: &id,
			Title: title, Body: searchBody}); err != nil {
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
		if err := indexComment(ctx, m.q, m.p.WorkspaceID, m.p.ID, issueID, pageID, id, content); err != nil {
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
		// Files from before there were plans or wait_for do not say what it is.
		x.Kind = firstNonEmpty(x.Kind, kindQuestion)
		x.WaitFor = firstNonEmpty(x.WaitFor, waitForOne)
		plan := x.Kind == kindPlan
		hasIssue := x.IssueID != nil && *x.IssueID != ""
		hasProject := x.ProjectID != nil && *x.ProjectID != ""
		if hasIssue == hasProject {
			return errBadExport
		}
		if hasIssue && !issues[*x.IssueID] {
			return errBadExport
		}
		if !hasIssue && plan {
			return errBadExport
		}
		if !oneOf(x.State, "open", "answered", "withdrawn", "closed") || (x.State == "answered") != (x.Answer != nil) ||
			!oneOf(x.Kind, kindQuestion, kindPlan) || (x.Approved != nil) != (plan && x.State == "answered") ||
			!oneOf(x.WaitFor, waitForOne, waitForAll) || len(x.Receivers) > maxQuestionReceivers || (plan && len(x.Receivers) > 0) {
			return errBadExport
		}
		if x.ClosedReason != nil && !oneOf(*x.ClosedReason, closedIssueFinished, closedIssueTaken, closedAgentStopped, closedAgentRemoved, closedImported) {
			return errBadExport
		}
		// Allow empty options even when a receiver user was deleted before export (to_user_id is null).
		err := x.checkWith(true)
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
			x.ClosedReason = optional(closedImported)
			unapproved = true
		}
		if x.State == "open" {
			x.State = "closed"
			if x.ClosedReason == nil {
				x.ClosedReason = optional(closedImported)
			}
		}
		if x.ClosedAt == nil {
			now := store.Now()
			x.ClosedAt = &now
		}
		origTexts := x.Texts
		origReceivers := x.Receivers
		x.Receivers = nil
		x.ID = store.NewID()
		if hasIssue {
			mapped := m.ids[*x.IssueID]
			x.IssueID, x.ProjectID = &mapped, nil
		} else {
			pid := m.p.ID
			x.IssueID, x.ProjectID, x.Holds = nil, &pid, false
		}
		x.WaitsForAsker = false
		x.AskedTalk = nil
		x.CommentID = m.ref(x.CommentID)
		if x.AskedBy, x.Imported, err = m.credit(x.AskedBy, x.Imported); err != nil {
			return err
		}
		if x.AnsweredBy, x.AnsweredName, err = m.credit(x.AnsweredBy, x.AnsweredName); err != nil {
			return err
		}
		if x.PassedOnBy, _, err = m.credit(x.PassedOnBy, nil); err != nil {
			return err
		}
		if x.ToUserID, _, err = m.credit(x.ToUserID, nil); err != nil {
			return err
		}
		if x.SeenBy, _, err = m.credit(x.SeenBy, nil); err != nil {
			return err
		}
		if err := insertQuestion(ctx, m.q, x); err != nil {
			return err
		}
		for i, r := range origReceivers {
			if r.Answer != nil {
				ans, err := text("Answer", *r.Answer, 1, maxAnswer)
				if err != nil {
					return err
				}
				if ans, err = m.text(ans); err != nil {
					return err
				}
				r.Answer = &ans
			}
			r.QuestionID = x.ID
			r.Position = i
			r.CommentID = m.ref(r.CommentID)
			if r.UserID, _, err = m.credit(r.UserID, nil); err != nil {
				return err
			}
			if r.SeenBy, _, err = m.credit(r.SeenBy, nil); err != nil {
				return err
			}
			if r.AnsweredBy, _, err = m.credit(r.AnsweredBy, nil); err != nil {
				return err
			}
			if err := insertQuestionReceiver(ctx, m.q, r); err != nil {
				return err
			}
		}
		for _, qt := range origTexts {
			body, err := text("Answer", qt.Body, 1, maxAnswer)
			if err != nil {
				return err
			}
			if body, err = m.text(body); err != nil {
				return err
			}
			authorID, imported, err := m.credit(qt.AuthorID, qt.Imported)
			if err != nil {
				return err
			}
			if err := insertQuestionText(ctx, m.q, QuestionText{
				ID: store.NewID(), QuestionID: x.ID, AuthorID: authorID, Imported: imported, Body: body, CreatedAt: qt.CreatedAt,
			}); err != nil {
				return err
			}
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
		if err := insertIssue(ctx, q, a, acc.Project, &is); err != nil {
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

func (s *Service) PublicProject(ctx context.Context, ip, id string) (PublicProject, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return PublicProject{}, err
	}
	q := s.DB.Q()
	p, err := publicProject(ctx, q, id)
	if err != nil {
		return p, err
	}
	if p.Description, err = s.publicText(ctx, p.Description); err != nil {
		return PublicProject{}, err
	}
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
	// Archived children and parents are not public, so they are not counted. Only what concerns
	// these issues is read, however large the project is.
	ids, parents := make([]string, len(issues)), []string{}
	for i, is := range issues {
		ids[i] = is.ID
		if is.ParentID != nil {
			parents = append(parents, *is.ParentID)
		}
	}
	var children []struct {
		ParentID string `db:"parent_id"`
		Total    int    `db:"total"`
		Done     int    `db:"done"`
	}
	if err := q.SelectIn(ctx, &children, `SELECT i.parent_id, COUNT(*) AS total, COUNT(i.resolved_at) AS done FROM issues i `+publicWhere+`
		AND i.parent_id IN (?) GROUP BY i.parent_id`, issues[0].ProjectID, ids); err != nil {
		return nil, err
	}
	total, done := map[string]int{}, map[string]int{}
	for _, c := range children {
		total[c.ParentID], done[c.ParentID] = c.Total, c.Done
	}
	public := map[string]bool{}
	if len(parents) > 0 {
		var shown []string
		if err := q.SelectIn(ctx, &shown, `SELECT i.id FROM issues i `+publicWhere+` AND i.id IN (?)`, issues[0].ProjectID, compactStrings(parents)); err != nil {
			return nil, err
		}
		for _, id := range shown {
			public[id] = true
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

func (s *Service) PublicIssues(ctx context.Context, ip, projectID string, limit, offset int) (PublicIssueList, error) {
	out := PublicIssueList{Items: []PublicIssue{}}
	if err := s.takePublicReadLimit(ip); err != nil {
		return out, err
	}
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
func (s *Service) PublicIssue(ctx context.Context, ip, projectID, ref string) (PublicIssueDetail, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return PublicIssueDetail{}, err
	}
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
	if d.Description, err = s.publicText(ctx, d.Description); err != nil {
		return PublicIssueDetail{}, err
	}
	return d, nil
}

// publicText is publicTextIn when it is its turn.
func (s *Service) publicText(ctx context.Context, md string) (string, error) {
	if md == "" {
		return "", nil
	}
	var out string
	err := s.prepareForVisitors(ctx, func(w *visitorWork) error {
		out = publicTextIn(w, s.Cfg.BaseURL, md)
		return nil
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

// publicTextIn removes mentions of people, pages, files and every other link into this
// server from a text, and its comments in HTML: nobody sees those while reading. It takes time
// that grows with the length of the text, whatever the text is. When the work is to stop it
// returns nothing, because a text that is half done can still name what is private.
func publicTextIn(w *visitorWork, baseURL, md string) string {
	md = refs.WithoutComments(md)
	remove := func(string) string { return "" }
	for _, rule := range []linkHere{
		{picture: true, with: remove},
		{under: []string{"u/"}, with: func(string) string { return "@…" }},
		{under: []string{"p/", "api/"}, with: func(string) string { return "…" }},
		{with: func(label string) string { return label }},
	} {
		if !w.step(len(md)) {
			return ""
		}
		md = replaceLinksHere(md, baseURL, rule)
	}
	base := regexp.QuoteMeta(baseURL)
	local := `(?:` + base + `)?/`
	// Each of these begins with words that are its own or with a line, so no match is read twice.
	for _, pattern := range []string{
		`(?m)^ {0,3}\[[^\]\n]+\]:[ \t]*<?` + local + `.*$`,
		`<?` + base + `[^\s<>()\[\]]*>?`,
		`/(?:u|p|i|api/v1/files)/[0-9a-fA-F-]{36}`,
	} {
		if !w.step(len(md)) {
			return ""
		}
		md = regexp.MustCompile(pattern).ReplaceAllString(md, "")
	}
	return md
}
