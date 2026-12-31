package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

type Space struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID string  `db:"workspace_id" json:"workspace_id"`
	ProjectID   *string `db:"project_id" json:"project_id"`
	Name        string  `db:"name" json:"name"`
	CreatedAt   int64   `db:"created_at" json:"-"`
	UpdatedAt   int64   `db:"updated_at" json:"-"`
	// Vouched says that an import credited other people with work in this wiki or
	// its project, for which only the importer vouches.
	Vouched bool `db:"vouched" json:"-"`
	// PublicWiki lets visitors read published pages without sign-in.
	PublicWiki bool `db:"-" json:"public_wiki" doc:"Whether published pages can be read without sign-in. Off by default; only a signed-in person who manages the wiki changes it"`

	// access is what the person or agent may do, whatever key they use.
	access level
}

type PageNode struct {
	ID         string  `db:"id" json:"id"`
	SpaceID    string  `db:"space_id" json:"space_id"`
	ParentID   *string `db:"parent_id" json:"parent_id"`
	Title      string  `db:"title" json:"title"`
	Icon       string  `db:"icon" json:"icon"`
	Kind       string  `db:"kind" json:"kind" enum:"markdown,html"`
	State      string  `db:"state" json:"state" enum:"draft,published"`
	Rank       string  `db:"rank" json:"rank"`
	ArchivedAt *int64  `db:"archived_at" json:"archived_at"`
	DeletedAt  *int64  `db:"deleted_at" json:"deleted_at"`
	UpdatedAt  int64   `db:"updated_at" json:"updated_at"`
	Revision   int64   `db:"revision" json:"revision"`

	StandardMissing StandardGaps `db:"standard_missing" json:"standard_missing" doc:"Required sections of the template that the page lacks"`

	// Confirmed and ReplacedBy are for the eyes of the caller, see pageStates.
	Confirmed  *Confirmation `db:"-" json:"confirmed" doc:"Null when nobody confirmed the page"`
	ReplacedBy *Replacement  `db:"-" json:"replaced_by" doc:"Null when the page holds"`

	SkillLine     *string `db:"skill_line" json:"skill_line,omitempty" doc:"One-line trigger description when marked as a skill"`
	SkillApproved bool    `db:"-" json:"skill_approved,omitempty" doc:"True when the current revision of a skill page is approved by a manager"`

	// These are filled for the tree of a wiki only.
	IsPublic       bool `db:"-" json:"is_public,omitempty" doc:"In the tree of a wiki: people without an account can read the page. Absent otherwise"`
	PublicBySwitch bool `db:"-" json:"public_by_switch,omitempty" doc:"In the tree of a wiki: they can also while the switch of the wiki is off"`
	PublicBelow    bool `db:"-" json:"public_below,omitempty" doc:"In the tree of a wiki: a switch of this page or of one above includes the pages below it"`

	ConfirmedAt           *int64  `db:"confirmed_at" json:"-"`
	ConfirmedBy           *string `db:"confirmed_by" json:"-"`
	ConfirmedRevision     *int64  `db:"confirmed_revision" json:"-"`
	ReplacedByID          *string `db:"replaced_by" json:"-"`
	SkillApprovedRevision *int64  `db:"skill_approved_revision" json:"-"`
}

const pageKindSQL = `CASE WHEN EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id) THEN 'html' ELSE 'markdown' END AS kind`

const nodeColumns = `pg.id, pg.space_id, pg.parent_id, pg.title, pg.icon, ` + pageKindSQL + `, pg.state, pg.rank, pg.archived_at, pg.deleted_at, pg.updated_at, pg.revision, pg.standard_missing,
	pg.confirmed_at, pg.confirmed_by, pg.confirmed_revision, pg.replaced_by, pg.skill_line, pg.skill_approved_revision`

// Page is a row of pages.
type Page struct {
	PageNode
	Body       string  `db:"body" json:"body"`
	TemplateID *string `db:"template_id" json:"template_id"`
	CreatedBy  *string `db:"created_by" json:"created_by"`
	UpdatedBy  *string `db:"updated_by" json:"updated_by"`
	CreatedAt  int64   `db:"created_at" json:"created_at"`
}

type PageDetail struct {
	Page
	Imported   *string     `json:"imported_name" doc:"The author of the current version in an imported file, when updated_by is null"`
	LabelIDs   []string    `json:"label_ids"`
	Files      []File      `json:"files"`
	Watching   bool        `json:"watching"`
	Issues     []PageIssue `json:"issues"`
	LinkedFrom []PageNode  `json:"linked_from"`

	Public PageVisitors `json:"public"`
}

// PageIssue is an issue that is linked to a page.
type PageIssue struct {
	Issue
	Origin string `json:"origin" enum:"mention,manual,created_from"`
}

// Revision is a version of a page. Lists leave out the body.
type Revision struct {
	PageID    string  `db:"page_id" json:"page_id"`
	Revision  int64   `db:"revision" json:"revision"`
	Title     string  `db:"title" json:"title"`
	Body      *string `db:"body" json:"body,omitempty"`
	AuthorID  *string `db:"author_id" json:"author_id"`
	Imported  *string `db:"imported_name" json:"imported_name" doc:"The author in an imported file, when author_id is null"`
	Note      string  `db:"note" json:"note"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

type Template struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID string  `db:"workspace_id" json:"workspace_id"`
	ProjectID   *string `db:"project_id" json:"project_id"`
	Name        string  `db:"name" json:"name"`
	Icon        string  `db:"icon" json:"icon"`
	Body        string  `db:"body" json:"body"`

	SectionsRaw string            `db:"required_sections" json:"-"`
	Sections    []StandardSection `db:"-" json:"sections" doc:"All headings of the body, in their order"`
}

const templateColumns = "id, workspace_id, project_id, name, icon, body, required_sections"

func (t *Template) required() []string { return fromJSON[[]string](t.SectionsRaw) }

func (t *Template) decode() { t.Sections = sectionsOf(t.Body, t.required()) }

// PageRef names a page that is linked to an issue.
type PageRef struct {
	ID      string `db:"id" json:"id"`
	Title   string `db:"title" json:"title"`
	SpaceID string `db:"space_id" json:"space_id"`
	Origin  string `db:"origin" json:"origin" enum:"mention,manual,created_from"`
	// ReplacedBy is only for the tools, whose answer can have the text of the page too.
	ReplacedBy *Replacement `db:"-" json:"-"`
}

// shared checks access to what belongs to a workspace but to no project: its
// wiki and its templates. They do not exist for members and keys that are
// limited to projects.
func (s *Service) shared(ctx context.Context, q *store.Q, a Actor, workspaceID string, need level) (level, error) {
	limited, err := s.limitedIn(ctx, q, a, workspaceID)
	if err != nil {
		return none, err
	}
	if limited {
		return none, errNotFound
	}
	role, err := s.workspaceRole(ctx, q, a, workspaceID, need)
	return workspaceLevel(role), err
}

// space loads a space and checks access.
func (s *Service) space(ctx context.Context, q *store.Q, a Actor, id string, need level) (Space, error) {
	var sp Space
	err := q.Get(ctx, &sp, `SELECT * FROM spaces WHERE id = ?`, id)
	if err != nil {
		return Space{}, orNotFound(err)
	}
	if sp.ProjectID != nil {
		var acc projectAccess
		acc, err = s.project(ctx, q, a, *sp.ProjectID, need)
		sp.access = acc.Level
	} else {
		sp.access, err = s.shared(ctx, q, a, sp.WorkspaceID, need)
	}
	if err != nil {
		return Space{}, err
	}
	if err := fillSpacePublicWiki(ctx, q, map[string]*Space{sp.ID: &sp}, []string{sp.ID}); err != nil {
		return Space{}, err
	}
	return sp, nil
}

// anyPage loads a page, also from the trash. Drafts are missing for people who
// cannot write in the space.
func (s *Service) anyPage(ctx context.Context, q *store.Q, a Actor, id string, need level) (Page, Space, error) {
	var at struct {
		SpaceID string `db:"space_id"`
		State   string `db:"state"`
	}
	if err := q.Get(ctx, &at, `SELECT space_id, state FROM pages WHERE id = ?`, id); err != nil {
		return Page{}, Space{}, orNotFound(err)
	}
	sp, err := s.space(ctx, q, a, at.SpaceID, need)
	if errors.Is(err, errForbidden) && at.State == "draft" {
		// Only those who can see the draft may learn that they are not allowed to do this.
		if sp, readErr := s.space(ctx, q, a, at.SpaceID, canRead); readErr != nil || sp.access < canWrite {
			err = errNotFound
		}
	}
	if errors.Is(err, errForbidden) {
		looksAt(ctx, "", "", "", id)
	}
	if err != nil {
		return Page{}, Space{}, err
	}
	if need > canRead {
		if err := q.Share(ctx, "workspaces", sp.WorkspaceID); err != nil {
			return Page{}, Space{}, err
		}
		if err := q.Lock(ctx, "pages", id); err != nil {
			return Page{}, Space{}, err
		}
	}
	var p Page
	if err := q.Get(ctx, &p, `SELECT pg.*, `+pageKindSQL+` FROM pages pg WHERE pg.id = ?`, id); err != nil {
		return Page{}, Space{}, orNotFound(err)
	}
	if p.State == "draft" && sp.access < canWrite {
		return Page{}, Space{}, errNotFound
	}
	if err := s.checkOutsidePage(ctx, q, a, id); err != nil {
		return Page{}, Space{}, err
	}
	looksAt(ctx, sp.WorkspaceID, deref(sp.ProjectID), "", id)
	return p, sp, nil
}

var errPageDeleted = fail(409, "deleted", "The page is in the trash. Restore it first")

// page loads a page and checks access. With canWrite the row is locked until
// the transaction ends, and pages in the trash are refused.
func (s *Service) page(ctx context.Context, q *store.Q, a Actor, id string, need level) (Page, Space, error) {
	p, sp, err := s.anyPage(ctx, q, a, id, need)
	if err == nil && need > canRead && p.DeletedAt != nil {
		err = errPageDeleted
	}
	return p, sp, err
}

// shareStandards keeps the standards and templates that hold in a space as they
// are until the transaction ends. Call it before locking the space or its pages.
func shareStandards(ctx context.Context, q *store.Q, spaceID string) error {
	var workspaceID string
	if err := q.Get(ctx, &workspaceID, `SELECT workspace_id FROM spaces WHERE id = ?`, spaceID); err != nil {
		return orNotFound(err)
	}
	return q.Share(ctx, "workspaces", workspaceID)
}

// lockPage loads a page for a change that others can depend on, also from the
// trash. Its space and otherSpaces are locked before the page, always in the
// same order, so trees change one at a time and nobody waits in a circle.
func (s *Service) lockPage(ctx context.Context, q *store.Q, a Actor, id string, need level, otherSpaces ...string) (Page, Space, error) {
	var spaceID string
	if err := q.Get(ctx, &spaceID, `SELECT space_id FROM pages WHERE id = ?`, id); err != nil {
		return Page{}, Space{}, orNotFound(err)
	}
	if err := shareStandards(ctx, q, spaceID); err != nil {
		return Page{}, Space{}, err
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(append(otherSpaces, spaceID)))) {
		if err := q.Lock(ctx, "spaces", id); err != nil {
			return Page{}, Space{}, err
		}
	}
	p, sp, err := s.anyPage(ctx, q, a, id, need)
	if err == nil && p.SpaceID != spaceID {
		err = errStale
	}
	return p, sp, err
}

// pageJoins and pageVisible limit pages pg to those a user can read, which
// leaves out drafts of a wiki they cannot edit. The joins take the user ID.
// Limited keys also need f.in("sp.project_id", a.Projects).
const (
	pageJoins = `JOIN spaces sp ON sp.id = pg.space_id
		JOIN workspace_members wm ON wm.workspace_id = sp.workspace_id AND wm.user_id = ?
		LEFT JOIN projects p ON p.id = sp.project_id
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id`
	pageVisible = levelSQL + ` >= CASE WHEN pg.state = 'draft' THEN 2 ELSE 1 END`
)

// issuePages lists the pages linked to an issue that the caller can read.
func (s *Service) issuePages(ctx context.Context, q *store.Q, a Actor, issueID string) ([]PageRef, error) {
	f := filter{args: []any{a.UserID}}
	f.add("pi.issue_id = ?", issueID)
	f.add("pg.deleted_at IS NULL")
	f.add(pageVisible)
	if a.limited() {
		f.in("sp.project_id", a.Projects)
	}
	if err := s.outsidePageFilter(ctx, q, a, &f, "pg.id"); err != nil {
		return nil, err
	}
	var found []struct {
		PageRef
		ReplacedByID *string `db:"replaced_by"`
	}
	if err := q.Select(ctx, &found, `SELECT pg.id, pg.title, pg.space_id, pg.replaced_by, pi.origin FROM page_issues pi JOIN pages pg ON pg.id = pi.page_id `+pageJoins+
		` WHERE `+f.String()+` ORDER BY pg.title, pg.id`, f.args...); err != nil {
		return nil, err
	}
	nodes := make([]PageNode, len(found))
	for i, p := range found {
		nodes[i].ReplacedByID = p.ReplacedByID
	}
	if err := s.pageStates(ctx, q, a, nodesOf(nodes)...); err != nil {
		return nil, err
	}
	out := make([]PageRef, len(found))
	for i, p := range found {
		out[i] = p.PageRef
		out[i].ReplacedBy = nodes[i].ReplacedBy
	}
	return out, nil
}

// Reading

// Spaces lists the wiki of the workspace and those of its projects.
func (s *Service) Spaces(ctx context.Context, a Actor, workspaceID string) ([]Space, error) {
	q := s.DB.Q()
	hidden, err := s.outsideReach(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var out []Space
	err = q.Select(ctx, &out, `SELECT sp.* FROM spaces sp LEFT JOIN projects p ON p.id = sp.project_id WHERE sp.workspace_id = ?
		ORDER BY CASE WHEN p.id IS NULL THEN 0 ELSE 1 END, p.rank, sp.id`, workspaceID)
	out = orEmpty(slices.DeleteFunc(out, func(sp Space) bool { return hidden(sp.ProjectID) }))
	if err != nil {
		return out, err
	}
	if len(out) > 0 {
		at := make(map[string]*Space, len(out))
		ids := make([]string, len(out))
		for i := range out {
			at[out[i].ID] = &out[i]
			ids[i] = out[i].ID
		}
		if err := fillSpacePublicWiki(ctx, q, at, ids); err != nil {
			return out, err
		}
	}
	return out, nil
}

// outsideReach returns a test for things of a workspace that belong to a
// project, or to all of the workspace when the project is nil.
func (s *Service) outsideReach(ctx context.Context, q *store.Q, a Actor, workspaceID string) (func(projectID *string) bool, error) {
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	_, sharedErr := s.shared(ctx, q, a, workspaceID, canRead)
	if sharedErr != nil && !errors.Is(sharedErr, errNotFound) {
		return nil, sharedErr
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	return func(projectID *string) bool {
		if projectID == nil {
			return sharedErr != nil
		}
		return !slices.Contains(visible, *projectID)
	}, err
}

// Pages lists the tree of a space in the order of its ranks.
func (s *Service) Pages(ctx context.Context, a Actor, spaceID string, archived bool) ([]PageNode, error) {
	q := s.DB.Q()
	sp, err := s.space(ctx, q, a, spaceID, canRead)
	if err != nil {
		return nil, err
	}
	var f filter
	f.add("pg.space_id = ?", spaceID)
	f.add("pg.deleted_at IS NULL")
	if !archived {
		f.add("pg.archived_at IS NULL")
	}
	if sp.access < canWrite {
		f.add("pg.state <> 'draft'")
	}
	if err := s.outsidePageFilter(ctx, q, a, &f, "pg.id"); err != nil {
		return nil, err
	}
	var out []PageNode
	if err := q.Select(ctx, &out, `SELECT `+nodeColumns+` FROM pages pg WHERE `+f.String()+` ORDER BY pg.rank, pg.id`, f.args...); err != nil {
		return nil, err
	}
	if err := markReadByVisitors(ctx, q, sp, out); err != nil {
		return nil, err
	}
	return orEmpty(out), s.pageStates(ctx, q, a, nodesOf(out)...)
}

func (s *Service) Page(ctx context.Context, a Actor, id string) (PageDetail, error) {
	q := s.DB.Q()
	p, sp, err := s.page(ctx, q, a, id, canRead)
	if err != nil {
		return PageDetail{}, err
	}
	if err := s.pageStates(ctx, q, a, &p.PageNode); err != nil {
		return PageDetail{}, err
	}
	d := PageDetail{Page: p, LabelIDs: []string{}, Issues: []PageIssue{}}
	if d.Public, err = s.pageVisitors(ctx, q, a, sp, p); err != nil {
		return d, err
	}
	if err := q.Select(ctx, &d.LabelIDs, `SELECT label_id FROM page_labels WHERE page_id = ? ORDER BY label_id`, id); err != nil {
		return d, err
	}
	if d.Files, err = filesOf(ctx, q, "page_id", id); err != nil {
		return d, err
	}
	if err := q.Get(ctx, &d.Watching, `SELECT EXISTS (SELECT 1 FROM watchers WHERE page_id = ? AND user_id = ?)`, id, a.UserID); err != nil {
		return d, err
	}
	if p.UpdatedBy == nil {
		if err := q.Get(ctx, &d.Imported, `SELECT MAX(imported_name) FROM page_revisions WHERE page_id = ? AND revision = ?`, id, p.Revision); err != nil {
			return d, err
		}
	}
	var links []struct {
		IssueID string `db:"issue_id"`
		Origin  string `db:"origin"`
	}
	if err := q.Select(ctx, &links, `SELECT issue_id, origin FROM page_issues WHERE page_id = ?`, id); err != nil {
		return d, err
	}
	ids, origins := make([]string, len(links)), map[string]string{}
	for i, l := range links {
		ids[i], origins[l.IssueID] = l.IssueID, l.Origin
	}
	issues, err := s.visibleIssues(ctx, q, a, ids)
	if err != nil {
		return d, err
	}
	for _, is := range issues {
		d.Issues = append(d.Issues, PageIssue{is, origins[is.ID]})
	}
	d.LinkedFrom, err = s.linkedFrom(ctx, q, a, id)
	return d, err
}

// linkedFrom lists the pages that mention a page and that the caller can read.
func (s *Service) linkedFrom(ctx context.Context, q *store.Q, a Actor, id string) ([]PageNode, error) {
	f := filter{args: []any{a.UserID}}
	f.add("l.to_page_id = ?", id)
	f.add("pg.deleted_at IS NULL")
	f.add(pageVisible)
	if a.limited() {
		f.in("sp.project_id", a.Projects)
	}
	if err := s.outsidePageFilter(ctx, q, a, &f, "pg.id"); err != nil {
		return nil, err
	}
	var out []PageNode
	if err := q.Select(ctx, &out, `SELECT `+nodeColumns+` FROM page_links l JOIN pages pg ON pg.id = l.from_page_id `+pageJoins+
		` WHERE `+f.String()+` ORDER BY pg.title, pg.id`, f.args...); err != nil {
		return nil, err
	}
	return orEmpty(out), s.pageStates(ctx, q, a, nodesOf(out)...)
}

const revisionColumns = "page_id, revision, title, author_id, imported_name, note, created_at"

func (s *Service) PageRevisions(ctx context.Context, a Actor, id string) ([]Revision, error) {
	q := s.DB.Q()
	if _, _, err := s.page(ctx, q, a, id, canRead); err != nil {
		return nil, err
	}
	var out []Revision
	err := q.Select(ctx, &out, `SELECT `+revisionColumns+` FROM page_revisions WHERE page_id = ? ORDER BY revision DESC`, id)
	return orEmpty(out), err
}

func (s *Service) PageRevision(ctx context.Context, a Actor, id string, n int64) (Revision, error) {
	q := s.DB.Q()
	if _, _, err := s.page(ctx, q, a, id, canRead); err != nil {
		return Revision{}, err
	}
	return loadRevision(ctx, q, id, n)
}

func loadRevision(ctx context.Context, q *store.Q, id string, n int64) (Revision, error) {
	var r Revision
	err := q.Get(ctx, &r, `SELECT `+revisionColumns+`, body FROM page_revisions WHERE page_id = ? AND revision = ?`, id, n)
	return r, orNotFound(err)
}

// Writing

func pageEvent(sp Space, id, kind string) Event {
	return Event{WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, PageID: &id, Kind: kind}
}

// PageInput changes a page. Absent fields stay as they are.
type PageInput struct {
	Title    *string   `json:"title,omitempty"`
	Icon     *string   `json:"icon,omitempty"`
	Body     *string   `json:"body,omitempty"`
	FileID   *string   `json:"file_id,omitempty" doc:"Uploaded .md/.markdown/.txt file (Markdown) or HTML file that replaces the page body"`
	State    *string   `json:"state,omitempty" enum:"draft,published"`
	Archived *bool     `json:"archived,omitempty" doc:"Applies to the pages below as well"`
	Revision *int64    `json:"revision,omitempty" doc:"Rejects a change of title or body with 409 when it is not current"`
	Note     *string   `json:"note,omitempty" doc:"Describes this version and keeps it apart from earlier saves"`
	LabelIDs *[]string `json:"label_ids,omitempty"`
	// ReplacedBy names the page that took the place of this one.
	ReplacedBy *string `json:"replaced_by,omitempty" doc:"The ID of the page to read instead, of the same workspace and published. Empty when the page holds again"`
	// Parts changes the body instead of replacing it.
	Parts TextChange `json:"-"`
}

func (in PageInput) apply(p *Page) (err error) {
	if in.Title != nil {
		if p.Title, err = line("Title", strings.Join(strings.Fields(*in.Title), " "), 1, 300); err != nil {
			return err
		}
	}
	if in.Icon != nil {
		if p.Icon, err = iconName(*in.Icon); err != nil {
			return err
		}
	}
	if in.Body != nil {
		if p.Kind == pageKindHTML {
			p.Body, err = htmlBody(*in.Body)
		} else {
			p.Body, err = body(*in.Body)
		}
		if err != nil {
			return err
		}
	}
	if in.State != nil {
		if !oneOf(*in.State, "draft", "published") {
			return invalid("Unknown state")
		}
		p.State = *in.State
	}
	return nil
}

type NewPageInput struct {
	Title      string  `json:"title"`
	ParentID   *string `json:"parent_id,omitempty"`
	Kind       *string `json:"kind,omitempty" enum:"markdown,html" doc:"Defaults to markdown and cannot be changed later"`
	Body       *string `json:"body,omitempty"`
	FileID     *string `json:"file_id,omitempty" doc:"Uploaded .md/.markdown/.txt file (Markdown) or HTML file to use as the page body"`
	TemplateID *string `json:"template_id,omitempty" doc:"Fills in the body and icon that are not given"`
	Icon       *string `json:"icon,omitempty"`
	State      *string `json:"state,omitempty" enum:"draft,published"`
}

func (s *Service) CreatePage(ctx context.Context, a Actor, spaceID string, in NewPageInput) (PageDetail, error) {
	if a.outsideConfined() {
		return PageDetail{}, errOutsideScope
	}
	kind := pageKindMarkdown
	if in.Kind != nil && *in.Kind != "" {
		if !oneOf(*in.Kind, pageKindMarkdown, pageKindHTML) {
			return PageDetail{}, invalid("Unknown kind of page")
		}
		kind = *in.Kind
	}
	if in.FileID != nil && *in.FileID != "" && in.Body != nil {
		return PageDetail{}, invalid("Give either body or file_id, not both")
	}
	if kind == pageKindHTML && deref(in.TemplateID) != "" {
		return PageDetail{}, invalid("HTML pages cannot use a template")
	}
	var loaded *loadedTextFile
	if fileID := deref(in.FileID); fileID != "" {
		sp, err := s.space(ctx, s.DB.Q(), a, spaceID, canWrite)
		if err != nil {
			return PageDetail{}, err
		}
		l, err := s.readTextFile(ctx, a, sp.WorkspaceID, "", "", fileID, kind == pageKindMarkdown)
		if err != nil {
			return PageDetail{}, err
		}
		loaded = &l
		in.Body = &loaded.body
	}
	now := s.clock().UnixMilli()
	p := Page{PageNode: PageNode{ID: store.NewID(), SpaceID: spaceID, Kind: kind, State: "published", UpdatedAt: now, Revision: 1},
		CreatedBy: &a.UserID, UpdatedBy: &a.UserID, CreatedAt: now}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := shareStandards(ctx, q, spaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "spaces", spaceID); err != nil {
			return err
		}
		sp, err := s.space(ctx, q, a, spaceID, canWrite)
		if err != nil {
			return err
		}
		if id := deref(in.TemplateID); id != "" {
			t, err := s.template(ctx, q, a, id, canRead)
			if err != nil {
				return err
			}
			if t.WorkspaceID != sp.WorkspaceID || (t.ProjectID != nil && *t.ProjectID != deref(sp.ProjectID)) {
				return invalid("The template belongs to another wiki")
			}
			p.Body, p.Icon, p.TemplateID = t.Body, t.Icon, &t.ID
		}
		if err := (PageInput{Title: &in.Title, Icon: in.Icon, Body: in.Body, State: in.State}).apply(&p); err != nil {
			return err
		}
		if loaded != nil {
			if _, err := consumeTextFile(ctx, q, a, sp.WorkspaceID, "", "", *loaded, p.Kind == pageKindMarkdown); err != nil {
				return err
			}
		}
		if p.Kind != pageKindHTML {
			if p.Body, err = s.ownCopies(ctx, q, a, sp.WorkspaceID, "page_id", p.ID, p.Body); err != nil {
				return err
			}
			if err := meetTemplate(ctx, q, nil, &p); err != nil {
				if in.State != nil || len(p.StandardMissing) == 0 {
					return err
				}
				p.State = "draft"
			}
		}
		if p.ParentID = optional(deref(in.ParentID)); p.ParentID != nil {
			if err := checkParentPage(ctx, q, spaceID, *p.ParentID); err != nil {
				return err
			}
		}
		where, args := siblings(spaceID, p.ParentID)
		if p.Rank, err = nextRank(ctx, q, "pages", where, args...); err != nil {
			return err
		}
		if err := q.Insert(ctx, "pages", "id, space_id, parent_id, title, icon, body, state, template_id, standard_missing, created_by, updated_by, rank, revision, created_at, updated_at",
			p.ID, p.SpaceID, p.ParentID, p.Title, p.Icon, p.Body, p.State, p.TemplateID, p.StandardMissing, p.CreatedBy, p.UpdatedBy, p.Rank, p.Revision, now, now); err != nil {
			return err
		}
		if p.Kind == pageKindHTML {
			if err := q.Insert(ctx, "html_pages", "page_id", p.ID); err != nil {
				return err
			}
		}
		if err := insertRevision(ctx, q, a, p, "", now); err != nil {
			return err
		}
		if err := indexPage(ctx, q, sp, p); err != nil {
			return err
		}
		created := pageEvent(sp, p.ID, "page.created")
		if p.Kind != pageKindHTML {
			if err := s.linkMentions(ctx, q, a, sp, p.ID, "", p.Body); err != nil {
				return err
			}
			created.Mentions = newMentions("", p.Body)
		}
		if err := s.watch(ctx, q, a.UserID, nil, &p.ID); err != nil {
			return err
		}
		return s.record(ctx, q, a, created)
	})
	if err != nil {
		return PageDetail{}, err
	}
	return s.Page(ctx, a, p.ID)
}

// siblings selects the pages that share a parent.
func siblings(spaceID string, parentID *string) (where string, args []any) {
	if parentID == nil {
		return "space_id = ? AND parent_id IS NULL", []any{spaceID}
	}
	return "space_id = ? AND parent_id = ?", []any{spaceID, *parentID}
}

func checkParentPage(ctx context.Context, q *store.Q, spaceID, id string) error {
	var deletedAt *int64
	if err := q.Get(ctx, &deletedAt, `SELECT deleted_at FROM pages WHERE id = ? AND space_id = ?`, id, spaceID); err != nil {
		return orNotFound(err)
	}
	if deletedAt != nil {
		return fail(409, "deleted", "The parent page is in the trash")
	}
	return nil
}

func indexPage(ctx context.Context, q *store.Q, sp Space, p Page) error {
	text := p.Body
	if p.Kind == pageKindHTML {
		text = HTMLText(p.Body)
	}
	return q.IndexDoc(ctx, store.SearchDoc{Kind: "page", ID: p.ID, WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, PageID: &p.ID, Title: p.Title, Body: text})
}

func insertRevision(ctx context.Context, q *store.Q, a Actor, p Page, note string, now int64) error {
	return q.Insert(ctx, "page_revisions", "page_id, revision, title, body, author_id, job_id, note, created_at",
		p.ID, p.Revision, p.Title, p.Body, optional(a.UserID), optional(a.JobID), note, now)
}

// quietWindow is how long the saves of one person count as one change of the
// text, so that saving often does not fill the history and the inboxes.
const quietWindow = 10 * 60 * 1000

// joinTicks takes the version before out of the history when the new one follows
// it and both only tick or clear boxes. The number still goes up, so that
// nobody can write over a tick unseen.
func joinTicks(ctx context.Context, q *store.Q, before, p Page) error {
	if p.Title != before.Title || !refs.OnlyBoxesDiffer(before.Body, p.Body) {
		return nil
	}
	var older struct{ Title, Body string }
	err := q.Get(ctx, &older, `SELECT title, body FROM page_revisions WHERE page_id = ? AND revision < ? ORDER BY revision DESC LIMIT 1`, p.ID, before.Revision)
	if store.NotFound(err) {
		return nil
	}
	// Ticks that take each other back leave the text as it was before them.
	if err != nil || older.Title != before.Title || (older.Body != before.Body && !refs.OnlyBoxesDiffer(older.Body, before.Body)) {
		return err
	}
	return q.Exec(ctx, `DELETE FROM page_revisions WHERE page_id = ? AND revision = ?`, p.ID, before.Revision)
}

// savePage stores a changed page. New text always becomes a new version. follows
// says that it goes on with a version the caller saved a moment ago.
func (s *Service) savePage(ctx context.Context, q *store.Q, a Actor, sp Space, before Page, p *Page, note string) (follows bool, err error) {
	now := s.clock().UnixMilli()
	p.UpdatedBy, p.UpdatedAt = optional(a.UserID), now
	changed := p.Title != before.Title || p.Body != before.Body
	// Words of a confined job cannot be marked on a page. Ticking boxes says nothing new.
	ticked := p.Kind != pageKindHTML && p.Title == before.Title && refs.OnlyBoxesDiffer(before.Body, p.Body)
	if a.outsideConfined() && (note != "" || changed && !ticked) {
		return false, errOutsidePageWrite
	}
	if changed {
		p.Revision++
		// A previously approved skill stays approved only when edited by a human member
		// inside the workspace; imports, agents, or unapproved edits require manager approval.
		if p.SkillLine != nil && p.SkillApprovedRevision != nil && *p.SkillApprovedRevision == before.Revision {
			keeps, err := keepsSkillApproval(ctx, q, a, sp.WorkspaceID)
			if err != nil {
				return false, err
			}
			if keeps {
				rev := p.Revision
				p.SkillApprovedRevision = &rev
			}
		}
	}
	if err := q.Exec(ctx, `UPDATE pages SET title = ?, icon = ?, body = ?, state = ?, standard_missing = ?, revision = ?, updated_by = ?, updated_at = ?, skill_approved_revision = ? WHERE id = ?`,
		p.Title, p.Icon, p.Body, p.State, p.StandardMissing, p.Revision, p.UpdatedBy, p.UpdatedAt, p.SkillApprovedRevision, p.ID); err != nil {
		return false, err
	}
	if !changed {
		if note == "" {
			return false, nil
		}
		return false, q.Exec(ctx, `UPDATE page_revisions SET note = ? WHERE page_id = ? AND revision = ?`, note, p.ID, p.Revision)
	}
	if p.Kind != pageKindHTML {
		if at := p.ConfirmedRevision; at != nil && *at == before.Revision && p.Title == before.Title && refs.OnlyBoxesDiffer(before.Body, p.Body) {
			// Whoever confirmed the words has nothing new to read.
			moved := p.Revision
			p.ConfirmedRevision = &moved
			if err := q.Exec(ctx, `UPDATE pages SET confirmed_revision = ? WHERE id = ?`, p.Revision, p.ID); err != nil {
				return false, err
			}
		}
		if note == "" {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM page_revisions
				WHERE page_id = ? AND revision = ? AND author_id = ? AND note = '' AND created_at > ?`,
				p.ID, before.Revision, a.UserID, now-quietWindow); err != nil {
				return false, err
			}
			if follows = n > 0; follows {
				if err := joinTicks(ctx, q, before, *p); err != nil {
					return false, err
				}
			}
		}
	}
	if err := insertRevision(ctx, q, a, *p, note, now); err != nil {
		return false, err
	}
	if err := indexPage(ctx, q, sp, *p); err != nil {
		return false, err
	}
	if p.Kind == pageKindHTML {
		return false, nil
	}
	return follows, s.linkMentions(ctx, q, a, sp, p.ID, before.Body, p.Body)
}

func (s *Service) UpdatePage(ctx context.Context, a Actor, id string, in PageInput) (PageDetail, error) {
	if in.FileID != nil && *in.FileID != "" && (in.Body != nil || len(in.Parts.Edits) > 0 || in.Parts.Section != nil) {
		return PageDetail{}, invalid("Give only one of body, file_id, edits and section")
	}
	var loaded *loadedTextFile
	if fileID := deref(in.FileID); fileID != "" {
		p, sp, err := s.page(ctx, s.DB.Q(), a, id, canWrite)
		if err != nil {
			return PageDetail{}, err
		}
		l, err := s.readTextFile(ctx, a, sp.WorkspaceID, id, "", fileID, p.Kind == pageKindMarkdown)
		if err != nil {
			return PageDetail{}, err
		}
		loaded = &l
		in.Body = &loaded.body
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var others []string
		if by := deref(in.ReplacedBy); by != "" {
			var err error
			if others, err = spaceOfReplacer(ctx, q, id, by); err != nil {
				return err
			}
		}
		p, sp, err := s.lockPage(ctx, q, a, id, canWrite, others...)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil {
			return errPageDeleted
		}
		if p.Kind == pageKindHTML && (len(in.Parts.Edits) > 0 || in.Parts.Section != nil) {
			return invalid("Use body or file_id to replace an HTML page")
		}
		before := p
		if p.Kind != pageKindHTML {
			if in.Body, err = in.Parts.change(p.Body, p.Title, "body", in.Body, in.Revision, p.Revision); err != nil {
				return err
			}
		}
		if err := in.apply(&p); err != nil {
			return err
		}
		var detached bool
		if loaded != nil {
			if detached, err = consumeTextFile(ctx, q, a, sp.WorkspaceID, id, "", *loaded, p.Kind == pageKindMarkdown); err != nil {
				return err
			}
		}
		if in.Body != nil && p.Kind != pageKindHTML {
			if p.Body, err = s.ownCopies(ctx, q, a, sp.WorkspaceID, "page_id", id, p.Body); err != nil {
				return err
			}
		}
		if in.Revision != nil && *in.Revision != p.Revision && (p.Title != before.Title || p.Body != before.Body) {
			return errStale
		}
		if p.Kind != pageKindHTML {
			if err := meetTemplate(ctx, q, &before, &p); err != nil {
				return err
			}
		}
		note, err := text("Note", deref(in.Note), 0, 300)
		if err != nil {
			return err
		}

		var events []Event
		add := func(field string, old, new *string) {
			events = append(events, pageEvent(sp, id, "page.updated").changed(field, old, new))
		}
		for _, f := range []struct{ name, old, new string }{{"title", before.Title, p.Title}, {"icon", before.Icon, p.Icon}, {"state", before.State, p.State}} {
			if f.old != f.new {
				add(f.name, optional(f.old), optional(f.new))
			}
		}
		if in.LabelIDs != nil {
			old, new, err := setPageLabels(ctx, q, sp, id, *in.LabelIDs)
			if err != nil {
				return err
			}
			if old != new {
				add("label_ids", optional(old), optional(new))
			}
		}
		// The pages that agents are sent to or away from differently than before.
		var withdrawn bool
		var redirected []string
		if p.State != before.State || detached {
			redirected = append(redirected, id)
		}
		if in.ReplacedBy != nil {
			replaced, err := s.replacePage(ctx, q, a, sp, p, *in.ReplacedBy)
			if err != nil {
				return err
			}
			if replaced {
				redirected = append(redirected, id)
				withdrawn = *in.ReplacedBy != ""
				// Without the ID, because not everybody who reads this can read the other page.
				was, is := "", ""
				if p.ReplacedByID != nil {
					was = "true"
				}
				if *in.ReplacedBy != "" {
					is = "true"
				}
				add("replaced_by", optional(was), optional(is))
			}
		}
		if in.Archived != nil && *in.Archived != (p.ArchivedAt != nil) {
			var at *int64
			if now := store.Now(); *in.Archived {
				at = &now
			}
			ids, err := setBranch(ctx, q, p, "archived_at", p.ArchivedAt, at)
			if err != nil {
				return err
			}
			redirected = append(redirected, ids...)
			for _, id := range ids {
				events = append(events, pageEvent(sp, id, "page.updated").changed("archived_at", millis(p.ArchivedAt), millis(at)))
			}
		}
		if len(events) == 0 && note == "" && p.Body == before.Body {
			// A file of the page that was read into it is gone all the same.
			return endSkillApprovals(ctx, q, a, sp.WorkspaceID, redirected...)
		}
		if p.State == "draft" && before.State != "draft" {
			// Told now, because readers are no longer part of the audience afterwards.
			if err := s.announce(ctx, q, a, pageEvent(sp, id, "page.updated")); err != nil {
				return err
			}
		}
		var mentions []string
		if p.Kind != pageKindHTML {
			mentions = newMentions(before.Body, p.Body)
			if p.State != "draft" && before.State == "draft" {
				// Those who could not read the draft hear of all their mentions now.
				told, err := s.readers(ctx, q, pageEvent(sp, id, "page.updated"))
				if err != nil {
					return err
				}
				mentions = slices.DeleteFunc(mentions, func(user string) bool { return !told[user] })
				i := slices.IndexFunc(events, func(e Event) bool { return e.Field == "state" })
				events[i].Mentions = slices.DeleteFunc(newMentions("", p.Body), func(user string) bool { return told[user] })
			}
		}
		follows, err := s.savePage(ctx, q, a, sp, before, &p, note)
		if err != nil {
			return err
		}
		// After savePage, which writes the approval that the page had.
		if err := endSkillApprovals(ctx, q, a, sp.WorkspaceID, redirected...); err != nil {
			return err
		}
		// Whoever says that another page holds now withdraws this one. It does not come back by
		// itself when that other page is gone.
		if withdrawn {
			if err := dropSkillApprovals(ctx, q, id); err != nil {
				return err
			}
		}
		if p.Body != before.Body {
			e := pageEvent(sp, id, "page.updated").changed("body", nil, nil)
			// Saves that follow each other are one entry in the history, unless a
			// webhook has to hear of each.
			e.Mentions = mentions
			told := !follows || len(mentions) > 0
			if !told && p.State != "draft" {
				if told, err = webhookWants(ctx, q, sp.WorkspaceID, sp.ProjectID, "page.updated"); err != nil {
					return err
				}
			}
			if told {
				events = append(events, e)
			}
		}
		if len(events) == 0 {
			return s.announce(ctx, q, a, pageEvent(sp, id, "page.updated"))
		}
		return s.record(ctx, q, a, events...)
	})
	if err != nil {
		return PageDetail{}, err
	}
	return s.Page(ctx, a, id)
}

func millis(t *int64) *string {
	if t == nil {
		return nil
	}
	return optional(strconv.FormatInt(*t, 10))
}

// setPageLabels replaces the labels of a page and returns both sets as text.
func setPageLabels(ctx context.Context, q *store.Q, sp Space, id string, labels []string) (before, after string, err error) {
	var old, allowed []string
	if err := q.Select(ctx, &old, `SELECT label_id FROM page_labels WHERE page_id = ? ORDER BY label_id`, id); err != nil {
		return "", "", err
	}
	if err := q.Select(ctx, &allowed, `SELECT id FROM labels WHERE workspace_id = ?`, sp.WorkspaceID); err != nil {
		return "", "", err
	}
	now := slices.Compact(slices.Sorted(slices.Values(labels)))
	if err := q.Exec(ctx, `DELETE FROM page_labels WHERE page_id = ?`, id); err != nil {
		return "", "", err
	}
	for _, label := range now {
		if !slices.Contains(allowed, label) {
			return "", "", invalid("A label is not in this workspace")
		}
		if err := q.Insert(ctx, "page_labels", "page_id, label_id", id, label); err != nil {
			return "", "", err
		}
	}
	return strings.Join(old, ","), strings.Join(now, ","), nil
}

// linkMentions updates the links that a page body makes. The new body must be
// saved already. Subjects the caller cannot see are not linked. Files that were
// uploaded for the text move to the page.
func (s *Service) linkMentions(ctx context.Context, q *store.Q, a Actor, sp Space, pageID, before, after string) error {
	old, now := refs.Parse(before), refs.Parse(after)
	for _, key := range now.IssueKeys {
		if slices.Contains(old.IssueKeys, key) {
			continue
		}
		issueID, err := issueByKey(ctx, q, sp.WorkspaceID, key)
		if err == nil {
			_, _, err = s.issue(ctx, q, a, issueID, canRead)
		}
		if err == nil {
			err = linkPageIssue(ctx, q, pageID, issueID, "mention")
		}
		if err != nil && !errors.Is(err, errNotFound) {
			return err
		}
	}
	for _, key := range old.IssueKeys {
		if slices.Contains(now.IssueKeys, key) {
			continue
		}
		issueID, err := issueByKey(ctx, q, sp.WorkspaceID, key)
		if err == nil {
			err = unlinkMention(ctx, q, pageID, issueID)
		}
		if err != nil && !errors.Is(err, errNotFound) {
			return err
		}
	}
	for _, id := range now.PageIDs {
		if id == pageID || slices.Contains(old.PageIDs, id) {
			continue
		}
		_, target, err := s.page(ctx, q, a, id, canRead)
		if err == nil && target.WorkspaceID == sp.WorkspaceID {
			err = q.Exec(ctx, `INSERT INTO page_links (from_page_id, to_page_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, pageID, id)
		}
		if err != nil && !errors.Is(err, errNotFound) {
			return err
		}
	}
	for _, id := range old.PageIDs {
		if !slices.Contains(now.PageIDs, id) {
			if err := q.Exec(ctx, `DELETE FROM page_links WHERE from_page_id = ? AND to_page_id = ?`, pageID, id); err != nil {
				return err
			}
		}
	}
	return s.claimFiles(ctx, q, a, container{WorkspaceID: sp.WorkspaceID, PageID: &pageID}, after)
}

// issueByKey finds an issue by a current or former key. It does not check access.
func issueByKey(ctx context.Context, q *store.Q, workspaceID, ref string) (string, error) {
	key, number, ok := splitKey(ref)
	if !ok {
		return "", errNotFound
	}
	const projects = `SELECT id FROM projects WHERE workspace_id = ? AND key = ? UNION SELECT project_id FROM project_keys WHERE workspace_id = ? AND key = ?`
	var id string
	err := q.Get(ctx, &id, `SELECT id FROM issues WHERE number = ? AND project_id IN (`+projects+`)
		UNION SELECT issue_id FROM issue_keys WHERE number = ? AND project_id IN (`+projects+`)`,
		number, workspaceID, key, workspaceID, key, number, workspaceID, key, workspaceID, key)
	return id, orNotFound(err)
}

// maxInQuery is how many values one query is asked about.
const maxInQuery = 1000

type keyedIssue struct {
	ID        string `db:"id"`
	ProjectID string `db:"project_id"`
	Number    int64  `db:"number"`
}

// issuesByKeys is issueByKey for many keys, written as refs.Parse finds them. Those without
// an issue are missing.
func issuesByKeys(ctx context.Context, q *store.Q, workspaceID string, keys []string) (map[string]keyedIssue, error) {
	numbers := map[string][]int64{}
	for _, ref := range keys {
		if key, number, ok := splitKey(ref); ok {
			numbers[key] = append(numbers[key], number)
		}
	}
	out := map[string]keyedIssue{}
	for names := range slices.Chunk(slices.Sorted(maps.Keys(numbers)), maxInQuery) {
		var projects []struct {
			ID  string `db:"id"`
			Key string `db:"key"`
		}
		if err := q.SelectIn(ctx, &projects, `SELECT id, key FROM projects WHERE workspace_id = ? AND key IN (?)
			UNION SELECT project_id, key FROM project_keys WHERE workspace_id = ? AND key IN (?)`, workspaceID, names, workspaceID, names); err != nil {
			return nil, err
		}
		for _, p := range projects {
			for some := range slices.Chunk(numbers[p.Key], maxInQuery) {
				var found []keyedIssue
				if err := q.SelectIn(ctx, &found, `SELECT id, project_id, number FROM issues WHERE project_id = ? AND number IN (?)
					UNION SELECT i.id, i.project_id, k.number FROM issue_keys k JOIN issues i ON i.id = k.issue_id WHERE k.project_id = ? AND k.number IN (?)`,
					p.ID, some, p.ID, some); err != nil {
					return nil, err
				}
				for _, is := range found {
					out[p.Key+"-"+strconv.FormatInt(is.Number, 10)] = is
				}
			}
		}
	}
	return out, nil
}

// Moving, trash and restoring

// branch selects a page and everything below it. It takes the page and its space.
const branch = `WITH RECURSIVE branch (id) AS (SELECT id FROM pages WHERE id = ?
	UNION SELECT c.id FROM pages c JOIN branch b ON c.parent_id = b.id WHERE c.space_id = ?) `

// setBranch changes archived_at or deleted_at of a page and of the pages below
// that have the same value. So pages that went away together come back
// together, and others stay as they are.
func setBranch(ctx context.Context, q *store.Q, p Page, column string, from, to *int64) ([]string, error) {
	where, args := column+" IS NULL", []any{p.ID, p.SpaceID}
	if from != nil {
		where, args = column+" = ?", append(args, *from)
	}
	var ids []string
	if err := q.Select(ctx, &ids, branch+`SELECT pg.id FROM pages pg JOIN branch b ON b.id = pg.id WHERE pg.`+where, args...); err != nil {
		return nil, err
	}
	f := filter{args: []any{to}}
	f.in("id", ids)
	return ids, q.Exec(ctx, `UPDATE pages SET `+column+` = ? WHERE `+f.String(), f.args...)
}

type MovePageInput struct {
	ParentID *string `json:"parent_id,omitempty" doc:"An empty text is the top level. Absent keeps the parent, or means the top level in a new space"`
	AfterID  *string `json:"after_id,omitempty" doc:"The page to follow, or an empty text for the front. Absent means the end"`
	SpaceID  *string `json:"space_id,omitempty"`
}

// MovePage moves a page with all pages below it.
func (s *Service) MovePage(ctx context.Context, a Actor, id string, in MovePageInput) (PageNode, error) {
	var out PageNode
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var others []string
		if deref(in.SpaceID) != "" {
			others = append(others, *in.SpaceID)
		}
		p, from, err := s.lockPage(ctx, q, a, id, canWrite, others...)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil {
			return errPageDeleted
		}
		to, parent := from, p.ParentID
		if len(others) > 0 && others[0] != from.ID {
			if to, err = s.space(ctx, q, a, others[0], canWrite); err != nil {
				return err
			}
			if to.WorkspaceID != from.WorkspaceID {
				return invalid("A page cannot move to another workspace")
			}
			parent = nil
		}
		if in.ParentID != nil {
			parent = optional(*in.ParentID)
		}
		var ids []string
		if err := q.Select(ctx, &ids, branch+`SELECT id FROM branch`, p.ID, p.SpaceID); err != nil {
			return err
		}
		if parent != nil {
			if slices.Contains(ids, *parent) {
				return invalid("A page cannot be moved below itself")
			}
			if err := checkParentPage(ctx, q, to.ID, *parent); err != nil {
				return err
			}
		}
		opened, readable, err := openedByMove(ctx, q, from, to, parent, id, ids)
		if err != nil {
			return err
		}
		if opened && maySwitchPublic(a) != nil {
			return errPublicMove
		}
		if n := len(readable); n > 0 {
			// The names of the first ones, and the number of all.
			if err := s.audit(ctx, q, a, "page.public_by_move", "page", id, map[string]any{"name": p.Title, "pages": n, "space_id": to.ID,
				"opened": readable[:min(n, 50)]}); err != nil {
				return err
			}
		}
		rank := ""
		where, args := siblings(to.ID, parent)
		if in.AfterID != nil {
			rank, err = rankAfter(ctx, q, "pages", id, *in.AfterID, where, args...)
		} else {
			rank, err = nextRank(ctx, q, "pages", where, args...)
		}
		if err != nil {
			return err
		}

		var events []Event
		if to.ID != from.ID {
			// Told now, because people without access to the new space are no longer
			// part of the audience afterwards.
			if err := s.announce(ctx, q, a, pageEvent(from, id, "page.updated")); err != nil {
				return err
			}
			if err := moveToSpace(ctx, q, ids, to); err != nil {
				return err
			}
			if err := passVouched(ctx, q, from.ID, to.ID); err != nil {
				return err
			}
			// Other jobs are told of a skill now than whoever approved it had in mind.
			if err := endSkillApprovals(ctx, q, a, to.WorkspaceID, ids...); err != nil {
				return err
			}
			// The people of the other wiki did not decide what of it everybody reads.
			if err := forgetPageSwitches(ctx, q, ids); err != nil {
				return err
			}
			var moved filter
			moved.in("pg.id", ids)
			if err := markPages(ctx, q, moved.String(), moved.args...); err != nil {
				return err
			}
			for _, id := range ids {
				events = append(events, pageEvent(to, id, "page.updated").changed("space_id", &from.ID, &to.ID))
			}
		}
		if err := q.Exec(ctx, `UPDATE pages SET parent_id = ?, rank = ? WHERE id = ?`, parent, rank, id); err != nil {
			return err
		}
		if deref(parent) != deref(p.ParentID) {
			events = append(events, pageEvent(to, id, "page.updated").changed("parent_id", p.ParentID, parent))
		}
		if len(events) == 0 {
			err = s.announce(ctx, q, a, pageEvent(to, id, "page.updated"))
		} else {
			err = s.record(ctx, q, a, events...)
		}
		if err != nil {
			return err
		}
		if err := q.Get(ctx, &out, `SELECT `+nodeColumns+` FROM pages pg WHERE pg.id = ?`, id); err != nil {
			return err
		}
		return s.pageStates(ctx, q, a, &out)
	})
	return out, err
}

// passVouched marks a space that gets something from a marked one.
func passVouched(ctx context.Context, q *store.Q, from, to string) error {
	return q.Exec(ctx, `UPDATE spaces SET vouched = TRUE WHERE id = ? AND NOT vouched AND EXISTS (SELECT 1 FROM spaces f WHERE f.id = ? AND f.vouched)`, to, from)
}

// moveToSpace takes the search entries and the history along, which belong to a
// project and would otherwise be deleted with the old one.
func moveToSpace(ctx context.Context, q *store.Q, ids []string, to Space) error {
	for _, t := range []struct {
		set, column string
		value       any
	}{
		{"pages SET space_id", "id", to.ID},
		{"search_documents SET project_id", "page_id", to.ProjectID},
		{"events SET project_id", "page_id", to.ProjectID},
	} {
		f := filter{args: []any{t.value}}
		f.in(t.column, ids)
		if err := q.Exec(ctx, "UPDATE "+t.set+" = ? WHERE "+f.String(), f.args...); err != nil {
			return err
		}
	}
	return nil
}

// DeletePage moves a page and those below it to the trash. With permanent it
// removes a page that is already there, which needs management rights.
func (s *Service) DeletePage(ctx context.Context, a Actor, id string, permanent bool) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		need := canWrite
		if permanent {
			need = canManage
		}
		p, sp, err := s.lockPage(ctx, q, a, id, need)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if permanent {
			if p.DeletedAt == nil {
				return fail(409, "not_deleted", "Move the page to the trash first")
			}
			if err := removeBranch(ctx, q, p); err != nil {
				return err
			}
			// The history of the page is gone with it, so this belongs to the space.
			return s.record(ctx, q, a, Event{WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, Kind: "page.deleted"}.changed("", &id, nil))
		}
		if p.DeletedAt != nil {
			return nil
		}
		now := store.Now()
		return s.trashBranch(ctx, q, a, sp, p, &now, "page.deleted")
	})
}

// removeBranch removes a page from the trash with those that went there together.
// Pages below that went there on their own stay until their time is over.
func removeBranch(ctx context.Context, q *store.Q, p Page) error {
	var ids []string
	if err := q.Select(ctx, &ids, branch+`SELECT pg.id FROM pages pg JOIN branch b ON b.id = pg.id WHERE pg.deleted_at = ?`, p.ID, p.SpaceID, *p.DeletedAt); err != nil {
		return err
	}
	var f filter
	f.in("parent_id", ids)
	f.add("deleted_at <> ?", *p.DeletedAt)
	if err := q.Exec(ctx, `UPDATE pages SET parent_id = NULL WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	return q.Exec(ctx, `DELETE FROM pages WHERE id = ?`, p.ID)
}

func (s *Service) trashBranch(ctx context.Context, q *store.Q, a Actor, sp Space, p Page, at *int64, kind string) error {
	ids, err := setBranch(ctx, q, p, "deleted_at", p.DeletedAt, at)
	if err != nil {
		return err
	}
	if at == nil {
		if err := endSkillApprovals(ctx, q, a, sp.WorkspaceID, ids...); err != nil {
			return err
		}
	}
	// Taking a page out of the trash must not publish it again.
	if at != nil {
		if err := forgetPageSwitches(ctx, q, ids); err != nil {
			return err
		}
	}
	events := make([]Event, len(ids))
	for i, id := range ids {
		events[i] = pageEvent(sp, id, kind)
	}
	return s.record(ctx, q, a, events...)
}

// RestorePage takes a page out of the trash, or with revision saves an old
// version of it again as the newest one.
func (s *Service) RestorePage(ctx context.Context, a Actor, id string, revision *int64) (PageDetail, error) {
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		p, sp, err := s.lockPage(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if revision != nil {
			return s.restoreRevision(ctx, q, a, sp, p, *revision)
		}
		if p.DeletedAt == nil {
			return nil
		}
		var orphan bool
		if err := q.Get(ctx, &orphan, `SELECT EXISTS (SELECT 1 FROM pages c JOIN pages parent ON parent.id = c.parent_id
			WHERE c.id = ? AND parent.deleted_at IS NOT NULL)`, id); err != nil {
			return err
		}
		if orphan {
			where, args := siblings(p.SpaceID, nil)
			rank, err := nextRank(ctx, q, "pages", where, args...)
			if err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE pages SET parent_id = NULL, rank = ? WHERE id = ?`, rank, id); err != nil {
				return err
			}
		}
		return s.trashBranch(ctx, q, a, sp, p, nil, "page.restored")
	})
	if err != nil {
		return PageDetail{}, err
	}
	return s.Page(ctx, a, id)
}

func (s *Service) restoreRevision(ctx context.Context, q *store.Q, a Actor, sp Space, p Page, n int64) error {
	if p.DeletedAt != nil {
		return errPageDeleted
	}
	r, err := loadRevision(ctx, q, p.ID, n)
	if err != nil {
		return err
	}
	before := p
	p.Title = r.Title
	if p.Kind == pageKindHTML {
		p.Body, err = htmlBody(deref(r.Body))
		if err != nil {
			return err
		}
	} else {
		if p.Body, err = s.ownCopies(ctx, q, a, sp.WorkspaceID, "page_id", p.ID, deref(r.Body)); err != nil {
			return err
		}
	}
	if p.Title == before.Title && p.Body == before.Body {
		return nil
	}
	if p.Kind != pageKindHTML {
		if err := meetTemplate(ctx, q, &before, &p); err != nil {
			return err
		}
	}
	if _, err := s.savePage(ctx, q, a, sp, before, &p, ""); err != nil {
		return err
	}
	e := pageEvent(sp, p.ID, "page.updated").changed("revision", optional(strconv.FormatInt(before.Revision, 10)), optional(strconv.FormatInt(n, 10)))
	if p.Title != before.Title {
		e.Texts = append(e.Texts, "title")
	}
	if p.Body != before.Body {
		e.Texts = append(e.Texts, "body")
	}
	return s.record(ctx, q, a, e)
}

// Links to issues

// LinkPageIssue links an issue by hand. A mention becomes such a link, so that
// it stays when the text changes.
func (s *Service) LinkPageIssue(ctx context.Context, a Actor, id, ref string) error {
	return s.changePageIssue(ctx, a, id, ref, func(q *store.Q, is Issue) error {
		if is.DeletedAt != nil {
			return fail(409, "deleted", "The issue is in the trash. Restore it first")
		}
		return q.Exec(ctx, `INSERT INTO page_issues (page_id, issue_id, origin, created_by, created_at) VALUES (?, ?, 'manual', ?, ?)
			ON CONFLICT (page_id, issue_id) DO UPDATE SET origin = 'manual', created_by = ? WHERE page_issues.origin = 'mention'`, id, is.ID, optional(a.UserID), store.Now(), optional(a.UserID))
	})
}

// UnlinkPageIssue removes a link. While a text still mentions the other side, it
// remains as a mention.
func (s *Service) UnlinkPageIssue(ctx context.Context, a Actor, id, ref string) error {
	return s.changePageIssue(ctx, a, id, ref, func(q *store.Q, is Issue) error {
		n, err := q.ExecN(ctx, `UPDATE page_issues SET origin = 'mention' WHERE page_id = ? AND issue_id = ?`, id, is.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return unlinkMention(ctx, q, id, is.ID)
	})
}

func (s *Service) changePageIssue(ctx context.Context, a Actor, id, ref string, fn func(q *store.Q, is Issue) error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		_, sp, err := s.page(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		issueID, err := s.issueID(ctx, q, a, sp.WorkspaceID, ref)
		if err != nil {
			return err
		}
		is, acc, err := s.issue(ctx, q, a, issueID, canRead)
		if err != nil {
			return err
		}
		if acc.Project.WorkspaceID != sp.WorkspaceID {
			return errNotFound
		}
		// The page is what one has to be able to write, but the issue shows the link too.
		if err := is.heldBack(ctx, q, a); err != nil {
			return err
		}
		if err := fn(q, is); err != nil {
			return err
		}
		return s.announce(ctx, q, a, pageEvent(sp, id, "page.updated"))
	})
}

// Templates

type TemplateInput struct {
	Name      *string         `json:"name,omitempty"`
	Icon      *string         `json:"icon,omitempty"`
	Body      *string         `json:"body,omitempty"`
	Sections  *[]SectionInput `json:"sections,omitempty" doc:"Headings of the body. Those left out are not required"`
	ProjectID *string         `json:"project_id,omitempty" doc:"An empty text offers the template in the whole workspace"`
}

func (in TemplateInput) apply(t *Template) (err error) {
	if in.Name != nil {
		if t.Name, err = line("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Icon != nil {
		if t.Icon, err = iconName(*in.Icon); err != nil {
			return err
		}
	}
	if in.Body != nil {
		if t.Body, err = body(*in.Body); err != nil {
			return err
		}
	}
	if in.ProjectID != nil {
		t.ProjectID = optional(*in.ProjectID)
	}
	required, err := requiredSections(t.Body, t.required(), in.Sections)
	t.SectionsRaw = toJSON(required)
	return err
}

// templateAccess checks access to where a template belongs.
func (s *Service) templateAccess(ctx context.Context, q *store.Q, a Actor, t Template, need level) error {
	if t.ProjectID == nil {
		_, err := s.shared(ctx, q, a, t.WorkspaceID, need)
		return err
	}
	acc, err := s.project(ctx, q, a, *t.ProjectID, need)
	if err == nil && acc.Project.WorkspaceID != t.WorkspaceID {
		err = errNotFound
	}
	return err
}

// manageTemplate checks that the caller may make or change a template that is a
// standard, which means that it has required sections.
func (s *Service) manageTemplate(ctx context.Context, q *store.Q, a Actor, t Template) error {
	if len(t.required()) == 0 {
		return nil
	}
	return s.templateAccess(ctx, q, a, t, canManage)
}

// ownTemplate loads a template that is about to change, and checks whether the
// caller may do that. Pages that follow it wait until the transaction ends.
func (s *Service) ownTemplate(ctx context.Context, q *store.Q, a Actor, id string) (Template, error) {
	t, err := s.template(ctx, q, a, id, canRead)
	if err != nil {
		return t, err
	}
	if err := q.Lock(ctx, "workspaces", t.WorkspaceID); err != nil {
		return t, err
	}
	if t, err = s.template(ctx, q, a, id, canWrite); err != nil {
		return t, err
	}
	return t, s.manageTemplate(ctx, q, a, t)
}

// templateFiles gives a template its own files, before it is stored.
func (s *Service) templateFiles(ctx context.Context, q *store.Q, a Actor, t *Template) (err error) {
	t.Body, err = s.ownCopies(ctx, q, a, t.WorkspaceID, "template_id", t.ID, t.Body)
	t.decode()
	return err
}

func (s *Service) template(ctx context.Context, q *store.Q, a Actor, id string, need level) (Template, error) {
	if need > canRead {
		if err := q.Lock(ctx, "page_templates", id); err != nil {
			return Template{}, err
		}
	}
	var t Template
	if err := q.Get(ctx, &t, `SELECT `+templateColumns+` FROM page_templates WHERE id = ?`, id); err != nil {
		return Template{}, orNotFound(err)
	}
	t.decode()
	return t, s.templateAccess(ctx, q, a, t, need)
}

func (s *Service) announceTemplate(ctx context.Context, q *store.Q, a Actor, t Template) error {
	return s.announce(ctx, q, a, Event{WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, Kind: "template.updated"})
}

// Templates lists the templates of the workspace and of its projects.
func (s *Service) Templates(ctx context.Context, a Actor, workspaceID string) ([]Template, error) {
	q := s.DB.Q()
	hidden, err := s.outsideReach(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var out []Template
	err = q.Select(ctx, &out, `SELECT `+templateColumns+` FROM page_templates WHERE workspace_id = ? ORDER BY rank, id`, workspaceID)
	for i := range out {
		if a.outsideConfined() {
			out[i].Body = ""
			out[i].Sections = []StandardSection{}
			continue
		}
		out[i].decode()
	}
	return orEmpty(slices.DeleteFunc(out, func(t Template) bool { return hidden(t.ProjectID) })), err
}

func (s *Service) CreateTemplate(ctx context.Context, a Actor, workspaceID string, in TemplateInput) (Template, error) {
	if a.outsideConfined() {
		return Template{}, errOutsideScope
	}
	t := Template{ID: store.NewID(), WorkspaceID: workspaceID}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		t.ProjectID = optional(deref(in.ProjectID))
		if err := s.templateAccess(ctx, q, a, t, canWrite); err != nil {
			return err
		}
		if in.Name == nil {
			return invalid("Name is required")
		}
		if err := in.apply(&t); err != nil {
			return err
		}
		if err := s.manageTemplate(ctx, q, a, t); err != nil {
			return err
		}
		if err := s.templateFiles(ctx, q, a, &t); err != nil {
			return err
		}
		rank, err := nextRank(ctx, q, "page_templates", "workspace_id = ?", workspaceID)
		if err != nil {
			return err
		}
		now := store.Now()
		if err := q.Insert(ctx, "page_templates", templateColumns+", rank, created_by, created_at, updated_at",
			t.ID, t.WorkspaceID, t.ProjectID, t.Name, t.Icon, t.Body, t.SectionsRaw, rank, optional(a.UserID), now, now); err != nil {
			return err
		}
		if err := s.claimFor(ctx, q, a, t.WorkspaceID, "template_id", t.ID, t.Body); err != nil {
			return err
		}
		return s.announceTemplate(ctx, q, a, t)
	})
	return t, err
}

// UpdateTemplate changes a template. With afterID it moves directly after that
// one, or to the front when afterID is empty.
func (s *Service) UpdateTemplate(ctx context.Context, a Actor, id string, in TemplateInput, afterID *string) (Template, error) {
	if a.outsideConfined() {
		return Template{}, errOutsideScope
	}
	var t Template
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var err error
		if t, err = s.ownTemplate(ctx, q, a, id); err != nil {
			return err
		}
		before := t
		if err := in.apply(&t); err != nil {
			return err
		}
		if deref(t.ProjectID) != deref(before.ProjectID) {
			if err := s.templateAccess(ctx, q, a, t, canWrite); err != nil {
				return err
			}
			// Told now, because the old project is no longer known afterwards.
			if err := s.announceTemplate(ctx, q, a, before); err != nil {
				return err
			}
		}
		if err := s.manageTemplate(ctx, q, a, t); err != nil {
			return err
		}
		if err := s.templateFiles(ctx, q, a, &t); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE page_templates SET project_id = ?, name = ?, icon = ?, body = ?, required_sections = ?, updated_at = ? WHERE id = ?`,
			t.ProjectID, t.Name, t.Icon, t.Body, t.SectionsRaw, store.Now(), id); err != nil {
			return err
		}
		if t.Body != before.Body || t.SectionsRaw != before.SectionsRaw {
			if err := s.claimFor(ctx, q, a, t.WorkspaceID, "template_id", id, t.Body); err != nil {
				return err
			}
			if err := markPages(ctx, q, "pg.template_id = ?", id); err != nil {
				return err
			}
		}
		if afterID != nil {
			rank, err := rankAfter(ctx, q, "page_templates", id, *afterID, "workspace_id = ? AND COALESCE(project_id, '') = ?", t.WorkspaceID, deref(t.ProjectID))
			if err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE page_templates SET rank = ? WHERE id = ?`, rank, id); err != nil {
				return err
			}
		}
		return s.announceTemplate(ctx, q, a, t)
	})
	return t, err
}

func (s *Service) DeleteTemplate(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		t, err := s.ownTemplate(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE pages SET standard_missing = NULL WHERE template_id = ?`, id); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM page_templates WHERE id = ?`, id); err != nil {
			return err
		}
		return s.announceTemplate(ctx, q, a, t)
	})
}
