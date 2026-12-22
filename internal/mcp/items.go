package mcp

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

// Saved filters

type savedFilter struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	ProjectID string            `json:"project_id,omitempty"`
	Shared    bool              `json:"shared"`
	Query     map[string]string `json:"query"`
}

func filterView(f service.SavedFilter) savedFilter {
	return savedFilter{f.ID, f.Name, deref(f.ProjectID), f.IsShared, f.Query}
}

// filter finds a saved filter by ID or name. With a project, those of other
// projects are left out.
func (c *call) filter(ctx context.Context, workspaceID, projectID, ref string) (service.SavedFilter, error) {
	all, err := c.s.Filters(ctx, c.a, workspaceID)
	if err != nil {
		return service.SavedFilter{}, err
	}
	if projectID != "" {
		all = slices.DeleteFunc(all, func(f service.SavedFilter) bool { return f.ProjectID != nil && *f.ProjectID != projectID })
	}
	return pick("saved filter", ref, all, func(f service.SavedFilter) (string, []string) { return f.ID, []string{f.Name} })
}

// savedFilter reads what a saved filter asks for.
func (c *call) savedFilter(ctx context.Context, workspaceID, projectID, ref string) (service.IssueFilter, error) {
	f, err := c.filter(ctx, workspaceID, projectID, ref)
	if err != nil {
		return service.IssueFilter{}, err
	}
	out := issueFilter(f.Query)
	if f.ProjectID != nil {
		out.ProjectID = []string{*f.ProjectID}
	}
	return out, nil
}

// issueFilter reads the query of an issue list as the API does. Names that only
// the web app knows, such as view, are left out.
func issueFilter(query map[string]string) service.IssueFilter {
	var f service.IssueFilter
	v := reflect.ValueOf(&f).Elem()
	for i := range v.NumField() {
		value := query[v.Type().Field(i).Tag.Get("query")]
		if value == "" {
			continue
		}
		switch into := v.Field(i).Addr().Interface().(type) {
		case *[]string:
			*into = strings.Split(value, ",")
		case *string:
			*into = value
		case *bool:
			*into = value == "true"
		case *int64:
			*into, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	for name, value := range query {
		prefix, id, ok := strings.Cut(name, ".")
		if !ok || id == "" || value == "" {
			continue
		}
		into := map[string]*map[string]string{"field": &f.Fields, "field_from": &f.FieldFrom, "field_to": &f.FieldTo, "field_empty": &f.FieldEmpty}[prefix]
		if into == nil {
			continue
		}
		if *into == nil {
			*into = map[string]string{}
		}
		(*into)[id] = value
	}
	return f
}

func (t *toolset) filters() {
	type list struct {
		Workspace string `json:"workspace,omitempty" jsonschema:"needed without a project when there are several"`
		Project   string `json:"project,omitempty" jsonschema:"key, name or ID"`
	}
	// place turns the inputs into IDs. The project can be empty.
	place := func(ctx context.Context, c *call, in list) (workspaceID, projectID string, err error) {
		if in.Project != "" {
			p, err := c.project(ctx, in.Project, in.Workspace)
			return p.WorkspaceID, p.ID, err
		}
		w, err := c.workspace(ctx, in.Workspace)
		return w.ID, "", err
	}
	add(t, "list_filters", reads, "Task lists that people saved, your own and shared ones. Use one as filter in list_tasks when someone names it.",
		func(ctx context.Context, c *call, in list) (any, error) {
			workspaceID, projectID, err := place(ctx, c, in)
			if err != nil {
				return nil, err
			}
			all, err := c.s.Filters(ctx, c.a, workspaceID)
			if err != nil {
				return nil, err
			}
			out := []savedFilter{}
			for _, f := range all {
				if projectID == "" || f.ProjectID == nil || *f.ProjectID == projectID {
					out = append(out, filterView(f))
				}
			}
			return map[string]any{"filters": out}, nil
		})
	type save struct {
		list
		Filter *string            `json:"filter,omitempty" jsonschema:"name or ID of the one to change; absent makes a new one"`
		Name   *string            `json:"name,omitempty"`
		Shared *bool              `json:"shared,omitempty" jsonschema:"others see it too"`
		Query  *map[string]string `json:"query,omitempty" jsonschema:"such as {\"category\": \"todo,in_progress\", \"assignee_id\": \"me\", \"label_id\": \"!ID\"}: names of the API's issue list, IDs as values, ! excludes"`
	}
	add(t, "save_filter", changes, "Save a task list that people should find in the web app again, or change one of yours.",
		func(ctx context.Context, c *call, in save) (any, error) {
			workspaceID, projectID, err := place(ctx, c, in.list)
			if err != nil {
				return nil, err
			}
			input := service.FilterInput{Name: in.Name, Query: in.Query, IsShared: in.Shared}
			var f service.SavedFilter
			if deref(in.Filter) == "" {
				if in.Name == nil {
					return nil, refuse("Give name for a new filter, or filter to change one")
				}
				if projectID != "" {
					input.ProjectID = &projectID
				}
				f, err = c.s.CreateFilter(ctx, c.a, workspaceID, input)
			} else if f, err = c.filter(ctx, workspaceID, projectID, *in.Filter); err == nil {
				f, err = c.s.UpdateFilter(ctx, c.a, f.ID, input)
			}
			if err != nil {
				return nil, err
			}
			return filterView(f), nil
		})
}

// Files

const (
	getFile = "get_file"

	// A picture is sent whole, so it has to fit into the answer.
	maxPicture  = 2 << 20
	maxFileText = 100_000
)

type fileContent struct {
	file
	Text string `json:"text,omitempty"`
	// Next is the offset to read on from.
	Next int64  `json:"next_offset,omitempty"`
	Note string `json:"note,omitempty"`
}

func (c *call) file(ctx context.Context, ref string, offset int64) (any, error) {
	// An address, also one with a size behind it, ends with the ID.
	ref, _, _ = strings.Cut(ref[strings.LastIndex(ref, "/")+1:], "#")
	f, content, err := c.s.OpenFile(ctx, c.a, ref)
	if err != nil {
		return nil, err
	}
	defer content.Close()
	out := fileContent{file: fileView(f)}
	kind, _, _ := strings.Cut(f.MimeType, ";")
	switch {
	case slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, kind) && f.Size <= maxPicture:
		data, err := io.ReadAll(content)
		if err != nil {
			return nil, err
		}
		about, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		return shown{[]sdk.Content{&sdk.ImageContent{Data: data, MIMEType: kind}, &sdk.TextContent{Text: string(about)}}, out}, nil
	case strings.HasPrefix(kind, "text/") || kind == "application/json":
		if offset < 0 || offset > f.Size {
			return nil, refuse("offset is not in the file")
		}
		if _, err := content.Seek(offset, io.SeekStart); err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(content, maxFileText))
		if err != nil {
			return nil, err
		}
		if end := offset + int64(len(data)); end < f.Size {
			out.Next = end
		}
		out.Text = strings.ToValidUTF8(string(data), "")
		return out, nil
	}
	out.Note = "This kind or size cannot be shown here. Its url on this server answers a GET with your key as bearer token."
	return out, nil
}

// Trash, watching and deleting

func (c *call) trash(ctx context.Context, workspace string) (any, error) {
	w, err := c.workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	trash, err := c.s.Trash(ctx, c.a, w.ID)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID        string `json:"id"`
		Key       string `json:"key,omitempty"`
		Title     string `json:"title"`
		DeletedAt string `json:"deleted_at"`
		Count     int    `json:"count"`
	}
	tasks, pages := []item{}, []item{}
	for _, is := range trash.Issues {
		tasks = append(tasks, item{is.ID, is.Key, is.Title, atPtr(is.DeletedAt), is.Count})
	}
	for _, p := range trash.Pages {
		pages = append(pages, item{p.ID, "", p.Title, atPtr(p.DeletedAt), p.Count})
	}
	return map[string]any{"tasks": tasks, "pages": pages}, nil
}

// either is the input of tools for a task or a page.
type either struct {
	TaskID    string `json:"task_id,omitempty" jsonschema:"key or ID; or give page_id"`
	PageID    string `json:"page_id,omitempty"`
	Workspace string `json:"workspace,omitempty" jsonschema:"only for an ambiguous key"`
}

// taskOrPage settles which workspace a key means and that one of both is given.
func (c *call) taskOrPage(ctx context.Context, in either) error {
	if (in.TaskID == "") == (in.PageID == "") {
		return refuse("Give either task_id or page_id")
	}
	if in.Workspace == "" {
		return nil
	}
	w, err := c.workspace(ctx, in.Workspace)
	c.a.WorkspaceID = w.ID
	return err
}

// removals are what delete_item can delete.
var removals = map[string]func(c *call, ctx context.Context, id string) error{
	"page":          func(c *call, ctx context.Context, id string) error { return c.s.DeletePage(ctx, c.a, id, false) },
	"sprint":        func(c *call, ctx context.Context, id string) error { return c.s.DeleteSprint(ctx, c.a, id) },
	"release":       func(c *call, ctx context.Context, id string) error { return c.s.DeleteRelease(ctx, c.a, id) },
	"filter":        func(c *call, ctx context.Context, id string) error { return c.s.DeleteFilter(ctx, c.a, id) },
	"page_template": func(c *call, ctx context.Context, id string) error { return c.s.DeleteTemplate(ctx, c.a, id) },
	"time_entry":    func(c *call, ctx context.Context, id string) error { return c.s.DeleteTime(ctx, c.a, id) },
	"file":          func(c *call, ctx context.Context, id string) error { return c.s.DeleteFile(ctx, c.a, id) },
}

func (t *toolset) items() {
	type open struct {
		File   string `json:"file" jsonschema:"url or ID"`
		Offset int64  `json:"offset,omitempty" jsonschema:"next_offset of the part before"`
	}
	add(t, getFile, reads, "Look at a file: a screenshot, log or other text that is attached to a task or page or shown in its text as /api/v1/files/ID.",
		func(ctx context.Context, c *call, in open) (any, error) { return c.file(ctx, in.File, in.Offset) })

	add(t, "list_trash", reads, "Deleted tasks and pages that can still be restored, last deleted first. count is how many come back together.",
		func(ctx context.Context, c *call, in inWorkspace) (any, error) { return c.trash(ctx, in.Workspace) })

	type restore struct {
		either
		Revision *int64 `json:"revision,omitempty" jsonschema:"bring back this earlier text of the page instead"`
	}
	add(t, "restore_item", changes, "Take a task or page out of the trash, with what was deleted together with it. With revision, make an earlier version of a page the current one.",
		func(ctx context.Context, c *call, in restore) (any, error) {
			if err := c.taskOrPage(ctx, in.either); err != nil {
				return nil, err
			}
			if in.TaskID == "" {
				p, err := c.s.RestorePage(ctx, c.a, in.PageID, in.Revision)
				if err != nil {
					return nil, err
				}
				return written(p), nil
			}
			if in.Revision != nil {
				return nil, refuse("Only pages have earlier versions. list_task_activity shows what changed on a task")
			}
			is, err := c.s.RestoreIssue(ctx, c.a, in.TaskID)
			if err != nil {
				return nil, err
			}
			return c.one(ctx, is)
		})

	type follow struct {
		either
		Stop bool `json:"stop,omitempty"`
	}
	add(t, "watch", adds, "Get changes of a task or page into list_notifications, or stop that. What you create, comment on or are assigned to you watch already.",
		func(ctx context.Context, c *call, in follow) (any, error) {
			if err := c.taskOrPage(ctx, in.either); err != nil {
				return nil, err
			}
			return done, c.s.SetWatching(ctx, c.a, in.TaskID, in.PageID, !in.Stop)
		})

	type remove struct {
		Kind string `json:"kind" jsonschema:"page, sprint, release, filter, page_template, time_entry or file"`
		ID   string `json:"id" jsonschema:"ID, not a name"`
	}
	add(t, "delete_item", deletes, "Delete something other than a task, comment, label, link or relation, only when asked to. A page goes to the trash with the pages below it. The rest is gone at once; the tasks of a sprint or release stay.",
		func(ctx context.Context, c *call, in remove) (any, error) {
			fn := removals[in.Kind]
			if fn == nil {
				return nil, refuse("kind must be page, sprint, release, filter, page_template, time_entry or file")
			}
			return done, fn(c, ctx, in.ID)
		})
}
