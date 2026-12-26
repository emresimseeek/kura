package mcp

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/emresimseeek/kura/internal/service"
)

type comment struct {
	ID         string `json:"id"`
	ParentID   string `json:"reply_to,omitempty"`
	AuthorID   string `json:"author_id,omitempty"`
	Author     string `json:"author,omitempty"`
	AuthorRole string `json:"author_role,omitempty"`
	Body       string `json:"body"`
	CreatedAt  string `json:"created_at"`
	EditedAt   string `json:"edited_at,omitempty"`
	ResolvedAt string `json:"resolved_at,omitempty"`
}

// credited names who did something. A name that came with an import is only what
// its file said.
func credited(people map[string]string, id, imported *string) string {
	if id == nil && imported != nil {
		return *imported + " (imported)"
	}
	return people[deref(id)]
}

func commentView(people, roles map[string]string, m service.Comment) comment {
	return comment{m.ID, deref(m.ParentID), deref(m.AuthorID), credited(people, m.AuthorID, m.Imported), authorRole(roles, m.AuthorID, m.Imported), m.Body, at(m.CreatedAt), atPtr(m.EditedAt), atPtr(m.ResolvedAt)}
}

type pageArgs struct {
	Limit  int `json:"limit,omitempty" jsonschema:"default 50, max 200"`
	Offset int `json:"offset,omitempty"`
}

func offsetCut(noun string, offset, shown, total int) string {
	if offset+shown >= total {
		return ""
	}
	if offset == 0 {
		return fmt.Sprintf("%d of %d %s. Call again with offset %d for the rest", shown, total, noun, offset+shown)
	}
	return fmt.Sprintf("%d of %d %s (from %d). Call again with offset %d for the rest", shown, total, noun, offset, offset+shown)
}

func beforeCut(noun, lastID string) string {
	return fmt.Sprintf("More %s exist. Call again with before %q for older ones", noun, lastID)
}

// comments lists the comments of a task or page in one workspace.
func (c *call) comments(ctx context.Context, workspaceID, projectID, issueID, pageID string, p pageArgs) (any, error) {
	list, err := c.s.CommentsPage(ctx, c.a, issueID, pageID, p.Limit, p.Offset)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list.Items))
	for _, m := range list.Items {
		ids = append(ids, deref(m.AuthorID))
	}
	people, err := c.peopleFor(ctx, workspaceID, ids...)
	if err != nil {
		return nil, err
	}
	roles, err := c.authorRoles(ctx, workspaceID, projectID, ids...)
	if err != nil {
		return nil, err
	}
	out := []comment{}
	for _, m := range list.Items {
		out = append(out, commentView(people, roles, m))
	}
	res := map[string]any{"comments": out}
	offset := max(p.Offset, 0)
	if p.Limit > 0 || p.Offset > 0 || offset+len(out) < list.Total {
		res["total"] = list.Total
	}
	if cut := offsetCut("comments", offset, len(out), list.Total); cut != "" {
		res["cut"] = cut
	}
	return res, nil
}

func (c *call) addComment(ctx context.Context, issueID, pageID, body, replyTo string) (any, error) {
	m, err := c.s.AddComment(ctx, c.a, issueID, pageID, body, replyTo)
	if err != nil {
		return nil, err
	}
	author := map[string]string{c.a.UserID: c.a.Name}
	roles := map[string]string{}
	if c.a.Kind == "agent" {
		roles[c.a.UserID] = "agent"
	}
	return commentView(author, roles, m), nil
}

type activity struct {
	At    string `json:"at"`
	ID    string `json:"id"`
	Actor string `json:"actor,omitempty"`
	Via   string `json:"via"`
	Kind  string `json:"kind"`
	Field string `json:"field,omitempty"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
	// What it was about, where the list has more than one thing.
	Key    string `json:"key,omitempty"`
	PageID string `json:"page_id,omitempty"`
	Title  string `json:"title,omitempty"`
}

// valueNames maps the IDs that history entries can hold to names. Sprints and
// releases are only looked up for one project.
func (c *call) valueNames(ctx context.Context, workspaceID string, events []service.Event, projects ...service.Project) (map[string]string, error) {
	ids := make([]string, 0, len(events))
	for _, e := range events {
		if e.ActorID != nil {
			ids = append(ids, *e.ActorID)
		}
		customField := strings.HasPrefix(e.Field, "field:")
		userField := e.Field == "assignee_id" || e.Field == "reporter_id" || e.Field == "members" || e.Field == "sprints_auto_by" || strings.HasPrefix(e.Kind, "agent.")
		if !userField && !customField {
			continue
		}
		for _, v := range []*string{e.OldValue, e.NewValue} {
			for part := range strings.SplitSeq(deref(v), ",") {
				if part == "" {
					continue
				}
				if customField && uuid.Validate(part) != nil {
					continue
				}
				ids = append(ids, part)
			}
		}
	}
	people, err := c.peopleFor(ctx, workspaceID, ids...)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(people)
	if out == nil {
		out = map[string]string{}
	}
	for _, p := range projects {
		for _, s := range p.Statuses {
			out[s.ID] = s.Name
		}
		for _, t := range p.Types {
			out[t.ID] = t.Name
		}
	}
	labels, err := c.labels(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	for _, l := range labels {
		out[l.ID] = l.Name
	}
	if len(projects) != 1 {
		return out, nil
	}
	sprints, err := c.sprints(ctx, projects[0].ID)
	if err != nil {
		return nil, err
	}
	for _, s := range sprints {
		out[s.ID] = s.Name
	}
	releases, err := c.releases(ctx, projects[0].ID)
	if err != nil {
		return nil, err
	}
	for _, r := range releases {
		out[r.ID] = r.Name
	}
	return out, nil
}

func activityView(names map[string]string, e service.Event) activity {
	if e.Field == "archived_at" || e.Kind == "issue.reopened" {
		e.OldValue, e.NewValue = isoValue(e.OldValue), isoValue(e.NewValue)
	}
	return activity{At: at(e.CreatedAt), ID: e.ID, Actor: names[deref(e.ActorID)], Via: e.Via, Kind: e.Kind, Field: e.Field,
		From: readable(names, e.OldValue), To: readable(names, e.NewValue)}
}

// readable replaces the known IDs in a value, which can be a list.
func readable(names map[string]string, value *string) string {
	parts := strings.Split(deref(value), ",")
	for i, id := range parts {
		if name, ok := names[id]; ok {
			parts[i] = name
		} else {
			return deref(value)
		}
	}
	return strings.Join(parts, ", ")
}

// isoValue formats a time that the history keeps in milliseconds.
func isoValue(value *string) *string {
	ms, err := strconv.ParseInt(deref(value), 10, 64)
	if err != nil {
		return value
	}
	s := at(ms)
	return &s
}

type timeEntry struct {
	ID        string `json:"id"`
	User      string `json:"user,omitempty"`
	Note      string `json:"note,omitempty"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at,omitempty"`
	Seconds   int64  `json:"seconds"`
}

func timeView(people map[string]string, e service.TimeEntry) timeEntry {
	return timeEntry{e.ID, credited(people, e.UserID, e.Imported), e.Note, at(e.StartedAt), atPtr(e.EndedAt), e.Seconds}
}

// feed lists the history of a page, a project or a workspace.
func (c *call) feed(ctx context.Context, workspace, project, pageID, before string, limit int) (any, error) {
	out := []activity{}
	if pageID != "" {
		p, err := c.s.Page(ctx, c.a, pageID)
		if err != nil {
			return nil, err
		}
		sp, err := c.space(ctx, p.SpaceID)
		if err != nil {
			return nil, err
		}
		events, more, err := c.s.HistoryPage(ctx, c.a, "", p.ID, before, limit)
		if err != nil {
			return nil, err
		}
		names, err := c.valueNames(ctx, sp.WorkspaceID, events)
		if err != nil {
			return nil, err
		}
		for _, e := range events {
			out = append(out, activityView(names, e))
		}
		res := map[string]any{"activity": out}
		if more && len(out) > 0 {
			res["cut"] = beforeCut("entries", out[len(out)-1].ID)
		}
		return res, nil
	}
	query := service.ActivityQuery{Before: before, Limit: limit}
	var workspaceID string
	var projects []service.Project
	if project != "" {
		p, err := c.projectMeta(ctx, project, workspace)
		if err != nil {
			return nil, err
		}
		workspaceID, query.ProjectID, projects = p.WorkspaceID, p.ID, []service.Project{p}
	} else {
		w, err := c.workspace(ctx, workspace)
		if err != nil {
			return nil, err
		}
		workspaceID = w.ID
		if projects, err = c.projectsLite(ctx, w.ID); err != nil {
			return nil, err
		}
	}
	entries, more, err := c.s.ActivityPage(ctx, c.a, workspaceID, query)
	if err != nil {
		return nil, err
	}
	events := make([]service.Event, len(entries))
	for i, e := range entries {
		events[i] = e.Event
	}
	names, err := c.valueNames(ctx, workspaceID, events, projects...)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		v := activityView(names, e.Event)
		v.Key, v.PageID, v.Title = e.Key, deref(e.Event.PageID), e.Title
		out = append(out, v)
	}
	res := map[string]any{"activity": out}
	if more && len(out) > 0 {
		res["cut"] = beforeCut("entries", out[len(out)-1].ID)
	}
	return res, nil
}

func (t *toolset) discussion() {
	type add_ struct {
		TaskRef
		Body    string `json:"body" jsonschema:"Markdown as in create_page"`
		ReplyTo string `json:"reply_to,omitempty" jsonschema:"comment to answer"`
	}
	add(t, "create_task_comment", adds, "Comment result, checks, or reason for stopping.",
		func(ctx context.Context, c *call, in add_) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			return c.addComment(ctx, d.ID, "", in.Body, in.ReplyTo)
		})
	type taskComments struct {
		TaskRef
		pageArgs
	}
	add(t, "list_task_comments", reads, "Task comments, oldest first.",
		func(ctx context.Context, c *call, in taskComments) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			return c.comments(ctx, p.WorkspaceID, p.ID, d.ID, "", in.pageArgs)
		})
	type edit struct {
		CommentID string  `json:"comment_id"`
		Body      *string `json:"body,omitempty" jsonschema:"Markdown as in create_page; own only"`
		Resolved  *bool   `json:"resolved,omitempty" jsonschema:"resolve/reopen thread"`
	}
	add(t, "update_task_comment", changes, "Edit your comment or resolve/reopen a thread.",
		func(ctx context.Context, c *call, in edit) (any, error) {
			m, err := c.s.UpdateComment(ctx, c.a, in.CommentID, service.CommentInput{Body: in.Body, Resolved: in.Resolved})
			if err != nil {
				return nil, err
			}
			author := map[string]string{}
			roles := map[string]string{}
			if deref(m.AuthorID) == c.a.UserID {
				author[c.a.UserID] = c.a.Name
				if c.a.Kind == "agent" {
					roles[c.a.UserID] = "agent"
				}
			}
			return commentView(author, roles, m), nil
		})

	type remove struct {
		CommentID string `json:"comment_id"`
	}
	add(t, "delete_task_comment", deletes, "Delete your comment on a task or page.",
		func(ctx context.Context, c *call, in remove) (any, error) {
			return done, c.s.DeleteComment(ctx, c.a, in.CommentID)
		})

	type history struct {
		TaskRef
		Before string `json:"before,omitempty" jsonschema:"last entry ID"`
		Limit  int    `json:"limit,omitempty" jsonschema:"default 50, max 200"`
	}
	add(t, "list_task_activity", reads, "Task history, newest first.",
		func(ctx context.Context, c *call, in history) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			events, more, err := c.s.HistoryPage(ctx, c.a, d.ID, "", in.Before, in.Limit)
			if err != nil {
				return nil, err
			}
			names, err := c.valueNames(ctx, p.WorkspaceID, events, p)
			if err != nil {
				return nil, err
			}
			out := []activity{}
			for _, e := range events {
				out = append(out, activityView(names, e))
			}
			res := map[string]any{"activity": out}
			if more && len(out) > 0 {
				res["cut"] = beforeCut("entries", out[len(out)-1].ID)
			}
			return res, nil
		})

	type feed struct {
		Workspace string `json:"workspace,omitempty" jsonschema:"if multiple, no project/page"`
		Project   string `json:"project,omitempty" jsonschema:"key/name/ID"`
		PageID    string `json:"page_id,omitempty" jsonschema:"this page only"`
		Since     string `json:"since,omitempty" jsonschema:"date/time; returns report"`
		Before    string `json:"before,omitempty" jsonschema:"last entry ID"`
		Limit     int    `json:"limit,omitempty" jsonschema:"default 50, max 200"`
	}
	add(t, "list_activity", reads, "Project, workspace or page history (since for catch-up).",
		func(ctx context.Context, c *call, in feed) (any, error) {
			if in.Since != "" {
				if in.PageID != "" || in.Before != "" {
					return nil, refuse("since goes with project, workspace and limit only")
				}
				return c.report(ctx, in.Workspace, in.Project, in.Since, in.Limit)
			}
			return c.feed(ctx, in.Workspace, in.Project, in.PageID, in.Before, in.Limit)
		})

	type spent struct {
		TaskRef
		Minutes   float64 `json:"minutes,omitempty" jsonschema:"or started_at + ended_at"`
		StartedAt string  `json:"started_at,omitempty" jsonschema:"ISO 8601"`
		EndedAt   string  `json:"ended_at,omitempty" jsonschema:"ISO 8601"`
		Note      *string `json:"note,omitempty"`
	}
	add(t, "create_time_entry", adds, "Log time on a task.",
		func(ctx context.Context, c *call, in spent) (any, error) {
			input := service.TimeInput{Note: in.Note}
			if in.StartedAt != "" {
				ms, err := when("started_at", in.StartedAt)
				if err != nil {
					return nil, err
				}
				input.StartedAt = &ms
			}
			seconds := int64(in.Minutes * 60)
			switch {
			case in.EndedAt != "":
				if input.StartedAt == nil || in.Minutes != 0 {
					return nil, refuse("Give either minutes, or started_at with ended_at")
				}
				end, err := when("ended_at", in.EndedAt)
				if err != nil {
					return nil, err
				}
				seconds = (end - *input.StartedAt) / 1000
			case in.Minutes == 0:
				return nil, refuse("Give either minutes, or started_at with ended_at")
			}
			input.Seconds = &seconds
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			e, err := c.s.AddTime(ctx, c.a, d.ID, input)
			if err != nil {
				return nil, err
			}
			return timeView(map[string]string{c.a.UserID: c.a.Name}, e), nil
		})
	type respent struct {
		EntryID   string   `json:"time_entry_id" jsonschema:"from list_task_time_entries"`
		Minutes   *float64 `json:"minutes,omitempty"`
		StartedAt *string  `json:"started_at,omitempty" jsonschema:"ISO 8601"`
		Note      *string  `json:"note,omitempty"`
	}
	add(t, "update_time_entry", changes, "Correct a time entry of yours.",
		func(ctx context.Context, c *call, in respent) (any, error) {
			input := service.TimeInput{Note: in.Note}
			if in.StartedAt != nil {
				ms, err := when("started_at", *in.StartedAt)
				if err != nil {
					return nil, err
				}
				input.StartedAt = &ms
			}
			if in.Minutes != nil {
				seconds := int64(*in.Minutes * 60)
				input.Seconds = &seconds
			}
			e, err := c.s.UpdateTime(ctx, c.a, in.EntryID, input)
			if err != nil {
				return nil, err
			}
			user := map[string]string{}
			if deref(e.UserID) == c.a.UserID {
				user[c.a.UserID] = c.a.Name
			}
			return timeView(user, e), nil
		})
	add(t, "list_task_time_entries", reads, "Time logged on a task.",
		func(ctx context.Context, c *call, ref TaskRef) (any, error) {
			d, p, err := c.task(ctx, ref)
			if err != nil {
				return nil, err
			}
			entries, err := c.s.TimeEntries(ctx, c.a, d.ID)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(entries))
			for _, e := range entries {
				ids = append(ids, deref(e.UserID))
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, ids...)
			if err != nil {
				return nil, err
			}
			out := []timeEntry{}
			for _, e := range entries {
				out = append(out, timeView(people, e))
			}
			return map[string]any{"time_entries": out, "seconds_spent": d.SecondsSpent}, nil
		})

	type inbox struct {
		Workspace string `json:"workspace,omitempty"`
		Unread    bool   `json:"unread,omitempty"`
		Kind      string `json:"kind,omitempty" jsonschema:"assigned,mentioned,commented,status,due,question.answered,question.corrected,question.plan_decided,question.asked_back,question.noted,question.closed,agent.messaged"`
		Before    string `json:"before,omitempty" jsonschema:"last item ID"`
		Limit     int    `json:"limit,omitempty" jsonschema:"default 50, max 200"`
	}
	add(t, "list_notifications", reads, "Inbox and owner's waiting questions.",
		func(ctx context.Context, c *call, in inbox) (any, error) {
			query := service.NotificationQuery{Unread: in.Unread, Kind: one(in.Kind), Before: in.Before, Limit: max(min(in.Limit, 200), 0)}
			if in.Workspace != "" {
				w, err := c.workspace(ctx, in.Workspace)
				if err != nil {
					return nil, err
				}
				query.WorkspaceID = w.ID
			}
			list, err := c.s.Notifications(ctx, c.a, query)
			if err != nil {
				return nil, err
			}
			type item struct {
				ID            string `json:"id"`
				At            string `json:"at"`
				Kind          string `json:"kind"`
				Field         string `json:"field,omitempty"`
				Actor         string `json:"actor,omitempty"`
				Title         string `json:"title"`
				Key           string `json:"key,omitempty"`
				ProjectID     string `json:"project_id,omitempty"`
				TaskID        string `json:"task_id,omitempty"`
				PageID        string `json:"page_id,omitempty"`
				QuestionID    string `json:"question_id,omitempty"`
				QuestionState string `json:"question_state,omitempty"`
				Text          string `json:"text,omitempty"`
				ClosedReason  string `json:"closed_reason,omitempty"`
				Approved      *bool  `json:"approved,omitempty"`
				// Tasks is how many pull requests moved at once. Then title and key are those of the project.
				Tasks  int    `json:"tasks,omitempty"`
				ReadAt string `json:"read_at,omitempty"`
			}
			out := []item{}
			var unreadIDs []string
			for _, n := range list.Items {
				projectID := n.CurrentProjectID
				if projectID == "" {
					projectID = deref(n.Event.ProjectID)
				}
				v := item{ID: n.ID, At: at(n.CreatedAt), Kind: n.Event.Kind, Field: n.Event.Field, Title: n.Title, Key: n.Key,
					ProjectID: projectID, TaskID: deref(n.Event.IssueID), PageID: deref(n.Event.PageID),
					QuestionID: deref(n.QuestionID), QuestionState: deref(n.QuestionState), Text: deref(n.QuestionBody),
					ClosedReason: deref(n.ClosedReason), Approved: n.Approved, ReadAt: atPtr(n.ReadAt)}
				if n.Actor != nil {
					v.Actor = n.Actor.Name
				}
				if n.Event.Kind == "repository.moved" {
					v.Tasks, _ = strconv.Atoi(deref(n.Event.NewValue))
				}
				if n.ReadAt == nil && n.Event.WorkspaceID != "" && n.Event.Kind != "reminder" {
					unreadIDs = append(unreadIDs, n.ID)
				}
				out = append(out, v)
			}
			ri := requestOf(ctx)
			prog := programOf(ctx)
			if len(unreadIDs) > 0 {
				c.s.HoldNotificationWakes(ctx, c.a, ri.session, prog, unreadIDs)
			}
			res := map[string]any{"notifications": out, "unread": list.Unread}
			if in.Kind == "" {
				waiting, qs, err := c.s.OwnerWaitingQuestions(ctx, c.a, query.WorkspaceID)
				if err != nil {
					return nil, err
				}
				if len(waiting) > 0 {
					res["waiting"] = waiting
					for _, x := range qs {
						c.s.HoldQuestionWake(ctx, c.a, ri.session, prog, x)
					}
				}
			}
			if list.More && len(out) > 0 {
				res["cut"] = beforeCut("notifications", out[len(out)-1].ID)
			}
			return res, nil
		})

	type markRead struct {
		IDs []string `json:"ids,omitempty" jsonschema:"from list_notifications"`
		All bool     `json:"all,omitempty" jsonschema:"mark all unread"`
	}
	add(t, "mark_notifications_read", changes, "Mark your unread notifications read (agents, write scope).",
		func(ctx context.Context, c *call, in markRead) (any, error) {
			if in.All == (len(in.IDs) > 0) {
				return nil, refuse("Give either ids or all: true")
			}
			return done, c.s.MarkNotifications(ctx, c.a, in.IDs, in.All, true)
		})

	const defaultSearchLimit = 10
	type search struct {
		Query     string `json:"query" jsonschema:"words or task key"`
		Workspace string `json:"workspace,omitempty" jsonschema:"if multiple, no project"`
		Project   string `json:"project,omitempty" jsonschema:"project and its wiki"`
		Kind      string `json:"kind,omitempty" jsonschema:"task, page, comment"`
		Limit     int    `json:"limit,omitempty" jsonschema:"default 10, max 200"`
		Offset    int    `json:"offset,omitempty"`
	}
	add(t, "search", reads, "Search tasks, wiki pages and comments (matches in passage). Returns up to 10 results by default with total; pass limit (max 200) and offset to get more.",
		func(ctx context.Context, c *call, in search) (any, error) {
			query := service.SearchInput{Q: in.Query, Kind: in.Kind}
			switch in.Kind {
			case "", "page", "comment":
			case "task", "issue":
				query.Kind = "issue"
			default:
				return nil, refuse("kind must be task, page or comment")
			}
			var workspaceID string
			if in.Project != "" {
				p, err := c.project(ctx, in.Project, in.Workspace)
				if err != nil {
					return nil, err
				}
				workspaceID, query.ProjectID = p.WorkspaceID, p.ID
			} else {
				w, err := c.workspace(ctx, in.Workspace)
				if err != nil {
					return nil, err
				}
				workspaceID = w.ID
			}
			limit := in.Limit
			if limit <= 0 {
				limit = defaultSearchLimit
			}
			offset := max(in.Offset, 0)
			list, err := c.s.SearchPage(ctx, c.a, workspaceID, query, limit, offset)
			if err != nil {
				return nil, err
			}
			type hit struct {
				Kind      string `json:"kind"`
				ID        string `json:"id"`
				Title     string `json:"title"`
				Key       string `json:"key,omitempty"`
				TaskID    string `json:"task_id,omitempty"`
				PageID    string `json:"page_id,omitempty"`
				ProjectID string `json:"project_id,omitempty"`
				// Those of a page. Pages that were replaced come after all others.
				Confirmed  *confirmation `json:"confirmed,omitempty"`
				ReplacedBy *replacement  `json:"replaced_by,omitempty"`
				Passage    string        `json:"passage,omitempty"`
			}
			var confirmerIDs []string
			for _, h := range list.Items {
				if h.Confirmed != nil {
					confirmerIDs = append(confirmerIDs, deref(h.Confirmed.By))
				}
			}
			var people map[string]string
			if len(confirmerIDs) > 0 {
				people, err = c.peopleFor(ctx, workspaceID, confirmerIDs...)
				if err != nil {
					return nil, err
				}
			}
			out := []hit{}
			for _, h := range list.Items {
				if h.Kind == "issue" {
					h.Kind = "task"
				}
				out = append(out, hit{h.Kind, h.ID, h.Title, h.Key, deref(h.IssueID), deref(h.PageID), deref(h.ProjectID),
					confirmationView(people, h.Confirmed), replacementView(h.ReplacedBy), marked(h.Passage)})
			}
			res := map[string]any{"results": out, "total": list.Total}
			if list.TotalMore {
				res["total"] = list.TotalText()
			}
			if list.HasMore {
				var cut string
				if list.TotalMore {
					if offset == 0 {
						cut = fmt.Sprintf("%d of %s results. Call again with offset %d for the rest", len(out), list.TotalText(), offset+len(out))
					} else {
						cut = fmt.Sprintf("%d of %s results (from %d). Call again with offset %d for the rest", len(out), list.TotalText(), offset, offset+len(out))
					}
				} else {
					cut = offsetCut("results", offset, len(out), list.Total)
				}
				if cut != "" {
					res["cut"] = cut + " (or pass a higher limit up to 200, or narrow query, project or kind)"
				}
			}
			return res, nil
		})
}
