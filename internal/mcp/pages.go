package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/service"
)

const (
	defaultHTMLSourceLimit = 20_000
	maxHTMLSourceLimit     = 50_000
)

func sliceHTMLSource(s string, offset, limit int) (chunk string, start, next int, err error) {
	if offset < 0 || offset > len(s) {
		return "", 0, 0, refuse("source_offset must be between 0 and the source length")
	}
	if limit <= 0 {
		limit = defaultHTMLSourceLimit
	}
	if limit > maxHTMLSourceLimit {
		limit = maxHTMLSourceLimit
	}
	for offset < len(s) && !utf8.RuneStart(s[offset]) {
		offset++
	}
	end := min(offset+limit, len(s))
	for end > offset && end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	if end == offset && offset < len(s) {
		_, size := utf8.DecodeRuneInString(s[offset:])
		end = offset + size
	}
	if end < len(s) {
		next = end
	}
	return s[offset:end], offset, next, nil
}

type pageNode struct {
	// Note is there when somebody reads a page that another one replaces, and comes first.
	Note         string        `json:"note,omitempty"`
	ID           string        `json:"id"`
	ParentID     string        `json:"parent_page_id,omitempty"`
	Title        string        `json:"title"`
	Kind         string        `json:"kind,omitempty"`
	State        string        `json:"state"`
	Confirmed    *confirmation `json:"confirmed,omitempty"`
	ReplacedBy   *replacement  `json:"replaced_by,omitempty"`
	UpdatedAt    string        `json:"updated_at"`
	ArchivedAt   string        `json:"archived_at,omitempty"`
	Missing      []gap         `json:"missing,omitempty"`
	MoreChildren int           `json:"more_children,omitempty"`
}

// confirmation says which person called a page right.
type confirmation struct {
	By string `json:"by,omitempty"`
	At string `json:"at"`
	// Changed says that the title or text is another one by now.
	Changed bool `json:"changed"`
}

// replacement is the page to read instead. It is empty when the caller cannot read that one.
type replacement struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title,omitempty"`
}

func confirmationView(people map[string]string, c *service.Confirmation) *confirmation {
	if c == nil {
		return nil
	}
	return &confirmation{people[deref(c.By)], at(c.At), c.Changed}
}

func replacementView(r *service.Replacement) *replacement {
	if r == nil {
		return nil
	}
	return &replacement{deref(r.ID), deref(r.Title)}
}

// readInstead is what somebody learns first who reads a page that was replaced.
func readInstead(r *service.Replacement) string {
	switch {
	case r == nil:
		return ""
	case r.ID == nil:
		return "This page was replaced by one that you cannot read. Do not rely on it, ask a person."
	}
	return "This page was replaced. Read " + *r.ID + " instead."
}

func nodeView(people map[string]string, p service.PageNode) pageNode {
	kind := ""
	if p.Kind == "html" {
		kind = "html"
	}
	return pageNode{"", p.ID, deref(p.ParentID), p.Title, kind, p.State, confirmationView(people, p.Confirmed), replacementView(p.ReplacedBy),
		at(p.UpdatedAt), atPtr(p.ArchivedAt), sectionGaps(p.StandardMissing), 0}
}

// nodeOf is nodeView for a single page, which looks for names only when one is needed.
func (c *call) nodeOf(ctx context.Context, p service.PageNode) (pageNode, error) {
	var people map[string]string
	if p.Confirmed != nil {
		sp, err := c.space(ctx, p.SpaceID)
		if err != nil {
			return pageNode{}, err
		}
		if people, err = c.peopleFor(ctx, sp.WorkspaceID, deref(p.Confirmed.By)); err != nil {
			return pageNode{}, err
		}
	}
	return nodeView(people, p), nil
}

type pageDetail struct {
	pageNode
	SpaceID       string    `json:"space_id"`
	Body          string    `json:"body"`
	SourceTotal   int       `json:"source_total,omitempty"`
	Revision      int64     `json:"revision"`
	CreatedAt     string    `json:"created_at"`
	UpdatedBy     string    `json:"updated_by,omitempty"`
	UpdatedByRole string    `json:"updated_by_role,omitempty"`
	Labels        []string  `json:"labels,omitempty"`
	Tasks         []taskRef `json:"tasks,omitempty"`
	LinkedFrom    []pageRef `json:"linked_from,omitempty"`
	Files         []file    `json:"files,omitempty"`
	Public        string    `json:"public,omitempty"`
}

// space finds a wiki by its ID.
func (c *call) space(ctx context.Context, id string) (service.Space, error) {
	workspaces, err := c.workspaces(ctx)
	if err != nil {
		return service.Space{}, err
	}
	for _, w := range workspaces {
		spaces, err := c.s.Spaces(ctx, c.a, w.ID)
		if err != nil {
			return service.Space{}, err
		}
		if i := slices.IndexFunc(spaces, func(s service.Space) bool { return s.ID == id }); i >= 0 {
			return spaces[i], nil
		}
	}
	return service.Space{}, errNotFound
}

// wiki finds the space that a tool names: by ID, as the wiki of a project, or
// else the shared wiki of a workspace.
func (c *call) wiki(ctx context.Context, in inWiki) (service.Space, error) {
	if in.SpaceID != "" {
		return c.space(ctx, in.SpaceID)
	}
	var workspaceID, projectID string
	if in.Project != "" {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return service.Space{}, err
		}
		workspaceID, projectID = p.WorkspaceID, p.ID
	} else {
		w, err := c.workspace(ctx, in.Workspace)
		if err != nil {
			return service.Space{}, err
		}
		workspaceID = w.ID
	}
	spaces, err := c.s.Spaces(ctx, c.a, workspaceID)
	if err != nil {
		return service.Space{}, err
	}
	i := slices.IndexFunc(spaces, func(s service.Space) bool { return deref(s.ProjectID) == projectID })
	if i < 0 {
		return service.Space{}, errNotFound
	}
	return spaces[i], nil
}

type inWiki struct {
	SpaceID   string `json:"space_id,omitempty"`
	Project   string `json:"project,omitempty" jsonschema:"key/name/ID"`
	Workspace string `json:"workspace,omitempty" jsonschema:"shared wiki"`
}

func (c *call) page(ctx context.Context, p service.PageDetail) (any, error) {
	sp, err := c.space(ctx, p.SpaceID)
	if err != nil {
		return nil, err
	}
	personIDs := []string{deref(p.UpdatedBy)}
	if p.Confirmed != nil {
		personIDs = append(personIDs, deref(p.Confirmed.By))
	}
	people, err := c.peopleFor(ctx, sp.WorkspaceID, personIDs...)
	if err != nil {
		return nil, err
	}
	roles, err := c.authorRoles(ctx, sp.WorkspaceID, deref(sp.ProjectID), deref(p.UpdatedBy))
	if err != nil {
		return nil, err
	}
	body := p.Body
	sourceTotal := 0
	if p.Kind == "html" {
		body = service.HTMLText(p.Body)
		sourceTotal = len(p.Body)
	}
	out := pageDetail{pageNode: nodeView(people, p.PageNode), SpaceID: p.SpaceID, Body: body, SourceTotal: sourceTotal, Revision: p.Revision, CreatedAt: at(p.CreatedAt),
		UpdatedBy: credited(people, p.UpdatedBy, p.Imported), UpdatedByRole: authorRole(roles, p.UpdatedBy, p.Imported)}
	out.Note = readInstead(p.ReplacedBy)
	out.Public = readByAll(p.Public)
	if len(p.LabelIDs) > 0 {
		labels, err := c.labels(ctx, sp.WorkspaceID)
		if err != nil {
			return nil, err
		}
		for _, l := range labels {
			if slices.Contains(p.LabelIDs, l.ID) {
				out.Labels = append(out.Labels, l.Name)
			}
		}
	}
	for _, is := range p.Issues {
		out.Tasks = append(out.Tasks, taskRef{is.ID, is.Key, is.Title})
	}
	for _, n := range p.LinkedFrom {
		out.LinkedFrom = append(out.LinkedFrom, pageRef{ID: n.ID, Title: n.Title})
	}
	for _, f := range p.Files {
		out.Files = append(out.Files, fileView(f))
	}
	return out, nil
}

// readByAll says why people without an account can read a page. It is empty when
// they cannot.
func readByAll(v service.PageVisitors) string {
	switch {
	case !v.Readable:
		return ""
	case v.Wiki:
		return "no sign-in needed: public wiki"
	case v.Own != nil:
		return "no sign-in needed: this page is switched public"
	case v.Above != nil && v.Above.ID != nil:
		return "no sign-in needed: below public page " + *v.Above.ID
	default:
		return "no sign-in needed"
	}
}

// partOfPage is a page without its whole text.
type partOfPage struct {
	pageNode
	SpaceID  string               `json:"space_id"`
	Revision int64                `json:"revision"`
	Outline  []string             `json:"outline,omitzero"`
	Section  *service.TextSection `json:"section,omitempty"`
}

// written answers a write with the page without its text, which the caller has.
func (c *call) written(ctx context.Context, p service.PageDetail) (partOfPage, error) {
	node, err := c.nodeOf(ctx, p.PageNode)
	return partOfPage{pageNode: node, SpaceID: p.SpaceID, Revision: p.Revision}, err
}

// textParts change a part of a text. Tools that take the whole text embed them.
type textParts struct {
	Edits []struct {
		Old string `json:"old" jsonschema:"unique match"`
		New string `json:"new"`
	} `json:"edits,omitempty" jsonschema:"replace passages"`
	Section *struct {
		Heading string `json:"heading"`
		Text    string `json:"text"`
	} `json:"section,omitempty" jsonschema:"replace section"`
}

func (p textParts) change() (c service.TextChange) {
	for _, e := range p.Edits {
		c.Edits = append(c.Edits, service.TextEdit{Old: e.Old, New: e.New})
	}
	if p.Section != nil {
		c.Section = &service.TextSection{Heading: p.Section.Heading, Text: p.Section.Text}
	}
	return c
}

type version struct {
	Revision    int64  `json:"revision"`
	Title       string `json:"title"`
	Kind        string `json:"kind,omitempty"`
	Author      string `json:"author,omitempty"`
	AuthorRole  string `json:"author_role,omitempty"`
	Note        string `json:"note,omitempty"`
	CreatedAt   string `json:"created_at"`
	Body        string `json:"body,omitempty"`
	SourceTotal int    `json:"source_total,omitempty"`
}

type onePage struct {
	PageID string `json:"page_id"`
}

// walkWikiPages orders pages depth-first (keeping s.Pages sibling rank order),
// optionally scoped to descendants of rootParent and depth levels. When
// skipArchived is true, archived pages are traversed without being listed,
// counted toward depth, or counted in childCount/effectiveParent.
func walkWikiPages(pages []service.PageNode, rootParent string, maxDepth int, skipArchived bool) (shown []service.PageNode, deeper int, childCount map[string]int, effectiveParent map[string]string) {
	hasNode := make(map[string]bool, len(pages))
	children := make(map[string][]service.PageNode)
	childCount = make(map[string]int)
	effectiveParent = make(map[string]string, len(pages))
	for _, p := range pages {
		hasNode[p.ID] = true
		if parent := deref(p.ParentID); parent != "" {
			children[parent] = append(children[parent], p)
		}
	}
	var roots []service.PageNode
	if rootParent != "" {
		roots = children[rootParent]
	} else {
		for _, p := range pages {
			if parent := deref(p.ParentID); parent == "" || !hasNode[parent] {
				roots = append(roots, p)
			}
		}
	}
	seen := make(map[string]bool, len(pages))
	var visit func(nodes []service.PageNode, level int, ancestor string)
	visit = func(nodes []service.PageNode, level int, ancestor string) {
		for _, p := range nodes {
			if seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			if skipArchived && p.ArchivedAt != nil {
				visit(children[p.ID], level, ancestor)
				continue
			}
			if ancestor != "" {
				childCount[ancestor]++
				effectiveParent[p.ID] = ancestor
			}
			if maxDepth > 0 && level > maxDepth {
				deeper++
			} else {
				shown = append(shown, p)
			}
			visit(children[p.ID], level+1, p.ID)
		}
	}
	visit(roots, 1, "")
	return shown, deeper, childCount, effectiveParent
}

func pagesCut(offset, shown, total, deeper, depth int, wiki inWiki, parentID string, archived bool) string {
	var scope []string
	if wiki.SpaceID != "" {
		scope = append(scope, fmt.Sprintf("space_id %q", wiki.SpaceID))
	}
	if wiki.Project != "" {
		scope = append(scope, fmt.Sprintf("project %q", wiki.Project))
	}
	if wiki.Workspace != "" {
		scope = append(scope, fmt.Sprintf("workspace %q", wiki.Workspace))
	}
	if parentID != "" {
		scope = append(scope, fmt.Sprintf("parent_page_id %q", parentID))
	}
	var parts []string
	if cut := offsetCut("pages", offset, shown, total); cut != "" {
		keep := slices.Clone(scope)
		if depth > 0 {
			keep = append(keep, fmt.Sprintf("depth %d", depth))
		}
		if archived {
			keep = append(keep, "include_archived true")
		}
		if len(keep) > 0 {
			cut += " (keep " + strings.Join(keep, ", ") + ")"
		} else {
			cut += " (or use parent_page_id or depth)"
		}
		parts = append(parts, cut)
	}
	if deeper > 0 {
		noun := "pages"
		if deeper == 1 {
			noun = "page"
		}
		msg := fmt.Sprintf("%d deeper %s left out by depth %d", deeper, noun, depth)
		if len(parts) == 0 {
			msg += ". Call again with parent_page_id for a branch or without depth for all levels"
			keep := slices.Clone(scope)
			if archived {
				keep = append(keep, "include_archived true")
			}
			if len(keep) > 0 {
				msg += " (keep " + strings.Join(keep, ", ") + ")"
			}
		}
		parts = append(parts, msg)
	}
	return strings.Join(parts, "; ")
}

func (t *toolset) pages() {
	type list struct {
		inWiki
		ParentID string `json:"parent_page_id,omitempty" jsonschema:"branch"`
		Depth    int    `json:"depth,omitempty" jsonschema:"levels"`
		Archived bool   `json:"include_archived,omitempty"`
		pageArgs
	}
	add(t, "list_pages", reads, "Wiki tree (default: all). Words: use search.",
		func(ctx context.Context, c *call, in list) (any, error) {
			if in.Depth < 0 {
				return nil, refuse("depth must be 0 or greater")
			}
			var spaces []service.Space
			if in.ParentID != "" {
				parent, err := c.s.Page(ctx, c.a, in.ParentID)
				if err != nil {
					return nil, err
				}
				if in.SpaceID != "" || in.Project != "" {
					sp, err := c.wiki(ctx, in.inWiki)
					if err != nil {
						return nil, err
					}
					if parent.SpaceID != sp.ID {
						return nil, refuse("parent_page_id is not in this wiki")
					}
					spaces = []service.Space{sp}
				} else {
					sp, err := c.space(ctx, parent.SpaceID)
					if err != nil {
						return nil, err
					}
					spaces = []service.Space{sp}
				}
			} else if in.SpaceID != "" || in.Project != "" {
				sp, err := c.wiki(ctx, in.inWiki)
				if err != nil {
					return nil, err
				}
				spaces = []service.Space{sp}
			} else {
				w, err := c.workspace(ctx, in.Workspace)
				if err != nil {
					return nil, err
				}
				if spaces, err = c.s.Spaces(ctx, c.a, w.ID); err != nil {
					return nil, err
				}
			}
			limit, offset := pageWindow(in.Limit, in.Offset)
			type listedPage struct {
				spaceIdx int
				node     service.PageNode
			}
			fetchArchived := in.Archived || in.ParentID != ""
			skipArchived := !in.Archived && in.ParentID != ""
			var all []listedPage
			deeper := 0
			childCounts := make([]map[string]int, len(spaces))
			effectiveParents := make([]map[string]string, len(spaces))
			pagesCtx := ctx
			if in.Project == "" && in.SpaceID == "" && in.ParentID == "" {
				pagesCtx = service.WithoutSubject(ctx)
			}
			for i, sp := range spaces {
				pages, err := c.s.Pages(pagesCtx, c.a, sp.ID, fetchArchived)
				if err != nil {
					return nil, err
				}
				shown, d, counts, parents := walkWikiPages(pages, in.ParentID, in.Depth, skipArchived)
				deeper += d
				childCounts[i] = counts
				effectiveParents[i] = parents
				for _, p := range shown {
					all = append(all, listedPage{i, p})
				}
			}
			total := len(all)
			start := min(offset, total)
			end := min(start+limit, total)
			pageSlice := all[start:end]
			shownChildren := make([]map[string]int, len(spaces))
			grouped := make([][]service.PageNode, len(spaces))
			for _, item := range pageSlice {
				grouped[item.spaceIdx] = append(grouped[item.spaceIdx], item.node)
				if parent := effectiveParents[item.spaceIdx][item.node.ID]; parent != "" {
					if shownChildren[item.spaceIdx] == nil {
						shownChildren[item.spaceIdx] = map[string]int{}
					}
					shownChildren[item.spaceIdx][parent]++
				}
			}
			type wiki struct {
				SpaceID   string     `json:"space_id"`
				Name      string     `json:"name"`
				ProjectID string     `json:"project_id,omitempty"`
				Pages     []pageNode `json:"pages"`
			}
			out := []wiki{}
			for i, sp := range spaces {
				pages := grouped[i]
				if len(pages) == 0 && (total > 0 || offset > 0 || in.ParentID != "") {
					continue
				}
				var confirmerIDs []string
				for _, p := range pages {
					if p.Confirmed != nil {
						confirmerIDs = append(confirmerIDs, deref(p.Confirmed.By))
					}
				}
				var people map[string]string
				if len(confirmerIDs) > 0 {
					var err error
					if people, err = c.peopleFor(ctx, sp.WorkspaceID, confirmerIDs...); err != nil {
						return nil, err
					}
				}
				w := wiki{sp.ID, sp.Name, deref(sp.ProjectID), make([]pageNode, 0, len(pages))}
				for _, p := range pages {
					v := nodeView(people, p)
					if missing := childCounts[i][p.ID] - shownChildren[i][p.ID]; missing > 0 {
						v.MoreChildren = missing
					}
					w.Pages = append(w.Pages, v)
				}
				out = append(out, w)
			}
			res := map[string]any{"wikis": out, "total": total}
			if cut := pagesCut(offset, len(pageSlice), total, deeper, in.Depth, in.inWiki, in.ParentID, in.Archived); cut != "" {
				res["cut"] = cut
			}
			return res, nil
		})
	type read struct {
		onePage
		Outline      bool   `json:"outline,omitempty" jsonschema:"headings only"`
		Section      string `json:"section,omitempty" jsonschema:"section heading"`
		SourceOffset *int   `json:"source_offset,omitempty" jsonschema:"HTML offset"`
		SourceLimit  *int   `json:"source_limit,omitempty" jsonschema:"HTML bytes (<=50000)"`
		Download     bool   `json:"download,omitempty" jsonschema:"one-use URL"`
	}
	add(t, "get_page", reads, "Read page (outline/section/source_offset/download).",
		func(ctx context.Context, c *call, in read) (any, error) {
			p, err := c.s.Page(ctx, c.a, in.PageID)
			if err != nil {
				return nil, err
			}
			wantSource := in.SourceOffset != nil || in.SourceLimit != nil
			if in.Download && (wantSource || in.Outline || in.Section != "") {
				return nil, refuse("download cannot be combined with outline, section or source_offset")
			}
			if in.Download {
				ticket, err := c.s.PreparePageDownload(ctx, c.a, p.ID)
				if err != nil {
					return nil, err
				}
				node, err := c.nodeOf(ctx, p.PageNode)
				if err != nil {
					return nil, err
				}
				node.Note = readInstead(p.ReplacedBy)
				return struct {
					pageNode
					SpaceID     string `json:"space_id"`
					Revision    int64  `json:"revision"`
					Size        int    `json:"size"`
					DownloadURL string `json:"download_url"`
					ExpiresAt   string `json:"expires_at"`
					Method      string `json:"method"`
					Next        string `json:"next"`
				}{node, p.SpaceID, p.Revision, len(p.Body), ticket.DownloadURL, at(ticket.ExpiresAt), ticket.Method, ticket.Next}, nil
			}
			if wantSource {
				if p.Kind != "html" {
					return nil, refuse("source_offset is only for HTML pages")
				}
				chunk, start, next, err := sliceHTMLSource(p.Body, deref(in.SourceOffset), deref(in.SourceLimit))
				if err != nil {
					return nil, err
				}
				node, err := c.nodeOf(ctx, p.PageNode)
				if err != nil {
					return nil, err
				}
				node.Note = readInstead(p.ReplacedBy)
				return struct {
					pageNode
					SpaceID      string `json:"space_id"`
					Revision     int64  `json:"revision"`
					Source       string `json:"source"`
					SourceOffset int    `json:"source_offset"`
					SourceTotal  int    `json:"source_total"`
					NextOffset   int    `json:"next_offset,omitempty"`
				}{node, p.SpaceID, p.Revision, chunk, start, len(p.Body), next}, nil
			}
			if !in.Outline && in.Section == "" {
				return c.page(ctx, p)
			}
			part, err := c.written(ctx, p)
			if err != nil {
				return nil, err
			}
			part.Note = readInstead(p.ReplacedBy)
			if in.Outline {
				part.Outline = p.Outline()
			}
			if in.Section != "" {
				section, err := p.Section(in.Section)
				if err != nil {
					return nil, err
				}
				part.Section = &section
			}
			return part, nil
		})

	type create struct {
		inWiki
		Title    string  `json:"title"`
		Kind     *string `json:"kind,omitempty" jsonschema:"markdown/html"`
		Body     *string "json:\"body,omitempty\" jsonschema:\"Markdown: [@Name](/u/USER_ID), [Title](/p/PAGE_ID), NOVA-12, - [ ]/- [x], |a|b|, > [!NOTE|TIP|IMPORTANT|WARNING|CAUTION], ```mermaid, ```issues, ![alt](/api/v1/files/ID#width=320)\""
		FileID   *string `json:"file_id,omitempty" jsonschema:".md/.markdown/.txt or HTML file ID"`
		ParentID *string `json:"parent_page_id,omitempty" jsonschema:"parent"`
		State    *string `json:"state,omitempty" jsonschema:"draft/published"`
		Template *string `json:"template,omitempty"`
	}
	add(t, "create_page", adds, "Write page; missing required sections start as draft.",
		func(ctx context.Context, c *call, in create) (any, error) {
			if deref(in.ParentID) != "" && in.SpaceID == "" && in.Project == "" {
				parent, err := c.s.Page(ctx, c.a, *in.ParentID)
				if err != nil {
					return nil, err
				}
				in.SpaceID = parent.SpaceID
			}
			sp, err := c.wiki(ctx, in.inWiki)
			if err != nil {
				return nil, err
			}
			input := service.NewPageInput{Title: in.Title, Kind: in.Kind, Body: in.Body, FileID: in.FileID, ParentID: in.ParentID, State: in.State}
			if deref(in.Template) != "" {
				t, err := c.template(ctx, sp, *in.Template)
				if err != nil {
					return nil, err
				}
				input.TemplateID = &t.ID
			}
			p, err := c.s.CreatePage(ctx, c.a, sp.ID, input)
			if err != nil {
				return nil, err
			}
			return c.written(ctx, p)
		})

	type update struct {
		PageID   string    `json:"page_id"`
		Title    *string   `json:"title,omitempty"`
		Body     *string   `json:"body,omitempty" jsonschema:"whole text; Markdown as in create_page"`
		FileID   *string   `json:"file_id,omitempty" jsonschema:"as in create_page"`
		State    *string   `json:"state,omitempty" jsonschema:"draft/published"`
		Archived *bool     `json:"archived,omitempty"`
		Labels   *[]string `json:"labels,omitempty" jsonschema:"names/IDs; replaces all"`
		Revision *int64    `json:"revision,omitempty" jsonschema:"guards title/body"`
		Note     *string   `json:"note,omitempty" jsonschema:"version note"`
		Replaced *string   `json:"replaced_by,omitempty" jsonschema:"replacement ID; empty clears"`
		textParts
	}
	add(t, "update_page", changes, "Update page; send revision. edits/section for parts.",
		func(ctx context.Context, c *call, in update) (any, error) {
			input := service.PageInput{Title: in.Title, Body: in.Body, FileID: in.FileID, State: in.State, Archived: in.Archived, Revision: in.Revision, Note: in.Note, Parts: in.change(), ReplacedBy: in.Replaced}
			if in.Labels != nil {
				p, err := c.s.Page(ctx, c.a, in.PageID)
				if err != nil {
					return nil, err
				}
				sp, err := c.space(ctx, p.SpaceID)
				if err != nil {
					return nil, err
				}
				ids, err := c.labelIDs(ctx, sp.WorkspaceID, *in.Labels)
				if err != nil {
					return nil, err
				}
				input.LabelIDs = &ids
			}
			p, err := c.s.UpdatePage(ctx, c.a, in.PageID, input)
			if err != nil {
				return nil, err
			}
			return c.written(ctx, p)
		})

	type move struct {
		PageID   string  `json:"page_id"`
		ParentID *string `json:"parent_page_id,omitempty" jsonschema:"empty: top level"`
		AfterID  *string `json:"after_page_id,omitempty" jsonschema:"empty: first, absent: last"`
		SpaceID  *string `json:"space_id,omitempty" jsonschema:"target wiki"`
	}
	add(t, "move_page", changes, "Move page and children.",
		func(ctx context.Context, c *call, in move) (any, error) {
			p, err := c.s.MovePage(ctx, c.a, in.PageID, service.MovePageInput{ParentID: in.ParentID, AfterID: in.AfterID, SpaceID: in.SpaceID})
			if err != nil {
				return nil, err
			}
			return c.nodeOf(ctx, p)
		})

	type linkPage struct {
		TaskRef
		PageID string `json:"page_id"`
		Unlink bool   `json:"unlink,omitempty" jsonschema:"remove"`
	}
	add(t, "link_page_to_task", changes, "Link/unlink page and task.",
		func(ctx context.Context, c *call, in linkPage) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			if in.Unlink {
				return done, c.s.UnlinkPageIssue(ctx, c.a, in.PageID, d.ID)
			}
			return done, c.s.LinkPageIssue(ctx, c.a, in.PageID, d.ID)
		})

	type versions struct {
		PageID   string `json:"page_id"`
		Revision *int64 `json:"revision,omitempty" jsonschema:"version number"`
	}
	add(t, "list_page_versions", reads, "Page history; pass revision for text.",
		func(ctx context.Context, c *call, in versions) (any, error) {
			p, err := c.s.Page(ctx, c.a, in.PageID)
			if err != nil {
				return nil, err
			}
			sp, err := c.space(ctx, p.SpaceID)
			if err != nil {
				return nil, err
			}
			view := func(people, roles map[string]string, r service.Revision) version {
				return version{Revision: r.Revision, Title: r.Title, Author: credited(people, r.AuthorID, r.Imported), AuthorRole: authorRole(roles, r.AuthorID, r.Imported), Note: r.Note, CreatedAt: at(r.CreatedAt), Body: deref(r.Body)}
			}
			if in.Revision != nil {
				r, err := c.s.PageRevision(ctx, c.a, p.ID, *in.Revision)
				if err != nil {
					return nil, err
				}
				people, err := c.peopleFor(ctx, sp.WorkspaceID, deref(r.AuthorID))
				if err != nil {
					return nil, err
				}
				roles, err := c.authorRoles(ctx, sp.WorkspaceID, deref(sp.ProjectID), deref(r.AuthorID))
				if err != nil {
					return nil, err
				}
				out := view(people, roles, r)
				if p.Kind == "html" {
					raw := deref(r.Body)
					out.Kind, out.SourceTotal, out.Body = "html", len(raw), service.HTMLText(raw)
				}
				return out, nil
			}
			all, err := c.s.PageRevisions(ctx, c.a, p.ID)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(all))
			for _, r := range all {
				ids = append(ids, deref(r.AuthorID))
			}
			people, err := c.peopleFor(ctx, sp.WorkspaceID, ids...)
			if err != nil {
				return nil, err
			}
			roles, err := c.authorRoles(ctx, sp.WorkspaceID, deref(sp.ProjectID), ids...)
			if err != nil {
				return nil, err
			}
			out := []version{}
			for _, r := range all {
				out = append(out, view(people, roles, r))
			}
			return map[string]any{"versions": out}, nil
		})

	// comments need the workspace of the page for the names of their authors.
	type pageComments struct {
		onePage
		commentArgs
	}
	add(t, "list_page_comments", reads, "Page comments, order asc/desc.",
		func(ctx context.Context, c *call, in pageComments) (any, error) {
			p, err := c.s.Page(ctx, c.a, in.PageID)
			if err != nil {
				return nil, err
			}
			sp, err := c.space(ctx, p.SpaceID)
			if err != nil {
				return nil, err
			}
			return c.comments(ctx, sp.WorkspaceID, deref(sp.ProjectID), "", p.ID, in.commentArgs)
		})
	type pageComment struct {
		PageID  string `json:"page_id"`
		Body    string `json:"body" jsonschema:"as in create_page"`
		ReplyTo string `json:"reply_to,omitempty"`
	}
	add(t, "create_page_comment", adds, "Comment on page.",
		func(ctx context.Context, c *call, in pageComment) (any, error) {
			return c.addComment(ctx, "", in.PageID, in.Body, in.ReplyTo)
		})
}
