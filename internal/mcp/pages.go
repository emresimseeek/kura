package mcp

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/service"
)

type pageNode struct {
	ID         string `json:"id"`
	ParentID   string `json:"parent_page_id,omitempty"`
	Title      string `json:"title"`
	State      string `json:"state"`
	UpdatedAt  string `json:"updated_at"`
	ArchivedAt string `json:"archived_at,omitempty"`
	Missing    []gap  `json:"missing,omitempty"`
}

func nodeView(p service.PageNode) pageNode {
	return pageNode{p.ID, deref(p.ParentID), p.Title, p.State, at(p.UpdatedAt), atPtr(p.ArchivedAt), sectionGaps(p.StandardMissing)}
}

type pageDetail struct {
	pageNode
	SpaceID    string    `json:"space_id"`
	Body       string    `json:"body"`
	Revision   int64     `json:"revision"`
	CreatedAt  string    `json:"created_at"`
	UpdatedBy  string    `json:"updated_by,omitempty"`
	Labels     []string  `json:"labels,omitempty"`
	Tasks      []taskRef `json:"tasks,omitempty"`
	LinkedFrom []pageRef `json:"linked_from,omitempty"`
	Files      []link    `json:"files,omitempty"`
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
	Project   string `json:"project,omitempty" jsonschema:"the wiki of this project (key, name or ID)"`
	Workspace string `json:"workspace,omitempty" jsonschema:"without space_id and project, the shared wiki of this workspace"`
}

func (c *call) page(ctx context.Context, p service.PageDetail) (any, error) {
	sp, err := c.space(ctx, p.SpaceID)
	if err != nil {
		return nil, err
	}
	people, err := c.people(ctx, sp.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := pageDetail{pageNode: nodeView(p.PageNode), SpaceID: p.SpaceID, Body: p.Body, Revision: p.Revision, CreatedAt: at(p.CreatedAt),
		UpdatedBy: credited(people, p.UpdatedBy, p.Imported)}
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
		out.LinkedFrom = append(out.LinkedFrom, pageRef{n.ID, n.Title})
	}
	for _, f := range p.Files {
		out.Files = append(out.Files, link{Title: f.Name, URL: f.URL})
	}
	return out, nil
}

// written answers a write with the page without its text, which the caller has.
func written(p service.PageDetail) any {
	return struct {
		pageNode
		SpaceID  string `json:"space_id"`
		Revision int64  `json:"revision"`
	}{nodeView(p.PageNode), p.SpaceID, p.Revision}
}

type onePage struct {
	PageID string `json:"page_id"`
}

func (t *toolset) pages() {
	type list struct {
		inWiki
		Archived bool `json:"include_archived,omitempty"`
	}
	add(t, "list_pages", reads, "List wiki page trees. Without space_id or project, lists every wiki of the workspace.",
		func(ctx context.Context, c *call, in list) (any, error) {
			var spaces []service.Space
			if in.SpaceID != "" || in.Project != "" {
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
			type wiki struct {
				SpaceID   string     `json:"space_id"`
				Name      string     `json:"name"`
				ProjectID string     `json:"project_id,omitempty"`
				Pages     []pageNode `json:"pages"`
			}
			out := []wiki{}
			for _, sp := range spaces {
				pages, err := c.s.Pages(ctx, c.a, sp.ID, in.Archived)
				if err != nil {
					return nil, err
				}
				w := wiki{sp.ID, sp.Name, deref(sp.ProjectID), []pageNode{}}
				for _, p := range pages {
					w.Pages = append(w.Pages, nodeView(p))
				}
				out = append(out, w)
			}
			return map[string]any{"wikis": out}, nil
		})
	add(t, "get_page", reads, "Read a wiki page as Markdown, with its linked tasks.",
		func(ctx context.Context, c *call, in onePage) (any, error) {
			p, err := c.s.Page(ctx, c.a, in.PageID)
			if err != nil {
				return nil, err
			}
			return c.page(ctx, p)
		})

	type create struct {
		inWiki
		Title    string  `json:"title"`
		Body     *string `json:"body,omitempty" jsonschema:"Markdown"`
		ParentID *string `json:"parent_page_id,omitempty" jsonschema:"page to put it below"`
		State    *string `json:"state,omitempty" jsonschema:"draft or published"`
		Template *string `json:"template,omitempty" jsonschema:"name or ID of a page template; get_project_standards lists them. It gives the text when there is no body"`
	}
	add(t, "create_page", adds, "Write a new wiki page. Goes below parent_page_id, or in the named wiki. Without state, a page that lacks a section its template requires starts as a draft, and missing in the answer names the sections.",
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
			input := service.NewPageInput{Title: in.Title, Body: in.Body, ParentID: in.ParentID, State: in.State}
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
			return written(p), nil
		})

	type update struct {
		PageID   string    `json:"page_id"`
		Title    *string   `json:"title,omitempty"`
		Body     *string   `json:"body,omitempty" jsonschema:"the whole new text in Markdown"`
		State    *string   `json:"state,omitempty" jsonschema:"draft or published"`
		Archived *bool     `json:"archived,omitempty"`
		Labels   *[]string `json:"labels,omitempty" jsonschema:"label names or IDs; replaces the whole set"`
		Revision *int64    `json:"revision,omitempty" jsonschema:"revision you read; a title or body change is refused if it is out of date"`
		Note     *string   `json:"note,omitempty" jsonschema:"what changed in this version"`
	}
	add(t, "update_page", changes, "Change a wiki page. Read it first and send its revision when rewriting the text.",
		func(ctx context.Context, c *call, in update) (any, error) {
			input := service.PageInput{Title: in.Title, Body: in.Body, State: in.State, Archived: in.Archived, Revision: in.Revision, Note: in.Note}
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
			return written(p), nil
		})

	type move struct {
		PageID   string  `json:"page_id"`
		ParentID *string `json:"parent_page_id,omitempty" jsonschema:"new parent; empty is the top level"`
		AfterID  *string `json:"after_page_id,omitempty" jsonschema:"sibling to follow; empty puts it first, absent puts it last"`
		SpaceID  *string `json:"space_id,omitempty" jsonschema:"another wiki"`
	}
	add(t, "move_page", changes, "Move a wiki page, with the pages below it, in the tree or to another wiki.",
		func(ctx context.Context, c *call, in move) (any, error) {
			p, err := c.s.MovePage(ctx, c.a, in.PageID, service.MovePageInput{ParentID: in.ParentID, AfterID: in.AfterID, SpaceID: in.SpaceID})
			if err != nil {
				return nil, err
			}
			return nodeView(p), nil
		})

	type linkPage struct {
		TaskRef
		PageID string `json:"page_id"`
	}
	add(t, "link_page_to_task", adds, "Link a wiki page and a task, so each shows the other.",
		func(ctx context.Context, c *call, in linkPage) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			return done, c.s.LinkPageIssue(ctx, c.a, in.PageID, d.ID)
		})

	// comments need the workspace of the page for the names of their authors.
	add(t, "list_page_comments", reads, "Read the comments of a wiki page, oldest first.",
		func(ctx context.Context, c *call, in onePage) (any, error) {
			p, err := c.s.Page(ctx, c.a, in.PageID)
			if err != nil {
				return nil, err
			}
			sp, err := c.space(ctx, p.SpaceID)
			if err != nil {
				return nil, err
			}
			return c.comments(ctx, sp.WorkspaceID, "", p.ID)
		})
	type pageComment struct {
		PageID  string `json:"page_id"`
		Body    string `json:"body" jsonschema:"Markdown"`
		ReplyTo string `json:"reply_to,omitempty" jsonschema:"ID of the comment to answer"`
	}
	add(t, "create_page_comment", adds, "Comment on a wiki page.",
		func(ctx context.Context, c *call, in pageComment) (any, error) {
			return c.addComment(ctx, "", in.PageID, in.Body, in.ReplyTo)
		})
}
