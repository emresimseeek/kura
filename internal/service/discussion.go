package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// column names the foreign key that points to c, and its value.
func (c container) column() (name, id string) {
	if c.IssueID != nil {
		return "issue_id", *c.IssueID
	}
	return "page_id", *c.PageID
}

func (c container) updated() Event {
	if c.IssueID != nil {
		return c.event("issue.updated")
	}
	return c.event("page.updated")
}

// moderate checks that the caller may change what authorID added to c: people
// change their own things, agents those of all their names, and those who manage the place
// change everything.
func (s *Service) moderate(ctx context.Context, q *store.Q, a Actor, c container, authorID *string) error {
	own, err := a.owns(ctx, q, authorID)
	if err != nil || own {
		return err
	}
	if c.ProjectID != "" {
		_, err = s.project(ctx, q, a, c.ProjectID, canManage)
	} else {
		_, err = s.workspaceRole(ctx, q, a, c.WorkspaceID, canManage)
	}
	return err
}

// touched updates the agent state after a write to something that belongs to c.
func (s *Service) touched(ctx context.Context, q *store.Q, a Actor, c container) error {
	if c.IssueID == nil || a.Kind != "agent" {
		return nil
	}
	is, err := loadIssue(ctx, q, *c.IssueID)
	if err != nil {
		return err
	}
	return s.agentWorked(ctx, q, a, &is)
}

// Comments

// Comment belongs to an issue or a page. A deleted comment with replies stays
// without text and author, so the thread keeps its place.
type Comment struct {
	ID           string  `db:"id" json:"id"`
	IssueID      *string `db:"issue_id" json:"issue_id"`
	PageID       *string `db:"page_id" json:"page_id"`
	ParentID     *string `db:"parent_id" json:"parent_id"`
	AuthorID     *string `db:"author_id" json:"author_id"`
	JobID        *string `db:"job_id" json:"-"`
	Imported     *string `db:"imported_name" json:"imported_name" doc:"The author in an imported file, when author_id is null"`
	AgentMessage bool    `db:"agent_message" json:"agent_message"`
	ToAgentID    *string `db:"to_agent_id" json:"to_agent_id,omitempty"`
	MessageWaits bool    `db:"message_waits" json:"message_waits,omitempty"`
	Outside      bool    `db:"-" json:"outside,omitempty"`
	Body         string  `db:"body" json:"body"`
	ResolvedAt   *int64  `db:"resolved_at" json:"resolved_at"`
	EditedAt     *int64  `db:"edited_at" json:"edited_at"`
	CreatedAt    int64   `db:"created_at" json:"created_at"`
	// Automation is the name of the rule that wrote it, in lists of comments.
	Automation string `db:"-" json:"automation,omitempty" doc:"The automation that wrote it. author_id is whose rights it used"`
}

// commentRules adds the names of the automations that wrote some of the comments, so that
// nobody takes them for the words of the author.
func commentRules(ctx context.Context, q *store.Q, issueID *string, comments []Comment) error {
	if issueID == nil || len(comments) == 0 {
		return nil
	}
	var rows []struct {
		ID   *string `db:"new_value"`
		Name string  `db:"rule_name"`
	}
	if err := q.Select(ctx, &rows, `SELECT e.new_value, ae.rule_name FROM events e JOIN automation_events ae ON ae.event_id = e.id
		WHERE e.issue_id = ? AND e.kind = 'comment.created'`, *issueID); err != nil {
		return err
	}
	names := map[string]string{}
	for _, r := range rows {
		names[deref(r.ID)] = r.Name
	}
	for i := range comments {
		comments[i].Automation = names[comments[i].ID]
	}
	return nil
}

func (c Comment) removed() bool { return c.AuthorID == nil && c.Body == "" }

func cleanAgentText(a Actor, s string) string {
	if a.Kind != "agent" {
		return s
	}
	return refs.StripRunnerPaths(s)
}

func commentBody(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", invalid("The comment is empty")
	}
	return body(value)
}

type CommentList struct {
	Items []Comment `json:"items"`
	Total int       `json:"total"`
}

type CommentFilter struct {
	Order string `query:"order" enum:"asc,desc"`
	Since int64  `query:"since" doc:"Only comments created at or after this Unix ms time"`
}

func commentOrder(order string) (string, error) {
	switch order {
	case "", "asc":
		return "created_at, id", nil
	case "desc":
		return "created_at DESC, id DESC", nil
	default:
		return "", invalid("order must be asc or desc")
	}
}

func commentWhere(column, id string, in CommentFilter) filter {
	var f filter
	f.add(column+" = ?", id)
	if in.Since > 0 {
		f.add("created_at >= ?", in.Since)
	}
	return f
}

// Comments lists the comments of an issue or a page, whichever ID is given.
func (s *Service) Comments(ctx context.Context, a Actor, issueID, pageID string) ([]Comment, error) {
	return s.CommentsFiltered(ctx, a, issueID, pageID, CommentFilter{})
}

func attachCommentOutside(ctx context.Context, q *store.Q, items []Comment) error {
	var ids []string
	for _, cm := range items {
		if cm.JobID != nil && *cm.JobID != "" && !cm.removed() {
			ids = append(ids, *cm.JobID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	byID, err := jobsWithOutsideText(ctx, q, ids)
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].JobID != nil && byID[*items[i].JobID] && !items[i].removed() {
			items[i].Outside = true
		}
	}
	return nil
}

// CommentsFiltered lists comments of an issue or a page ordered and filtered by in.
func (s *Service) CommentsFiltered(ctx context.Context, a Actor, issueID, pageID string, in CommentFilter) ([]Comment, error) {
	q := s.DB.Q()
	c, err := s.target(ctx, q, a, issueID, pageID, canRead)
	if err != nil {
		return nil, err
	}
	orderBy, err := commentOrder(in.Order)
	if err != nil {
		return nil, err
	}
	column, id := c.column()
	f := commentWhere(column, id, in)
	var out []Comment
	if err = q.Select(ctx, &out, "SELECT * FROM comments WHERE "+f.String()+" ORDER BY "+orderBy, f.args...); err != nil {
		return nil, err
	}
	if err = attachCommentOutside(ctx, q, out); err != nil {
		return nil, err
	}
	return orEmpty(out), commentRules(ctx, q, c.IssueID, out)
}

// CommentsPage lists one page of comments of an issue or a page, oldest first by default.
func (s *Service) CommentsPage(ctx context.Context, a Actor, issueID, pageID string, limit, offset int, in CommentFilter) (CommentList, error) {
	out := CommentList{Items: []Comment{}}
	q := s.DB.Q()
	c, err := s.target(ctx, q, a, issueID, pageID, canRead)
	if err != nil {
		return out, err
	}
	orderBy, err := commentOrder(in.Order)
	if err != nil {
		return out, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit, offset = min(limit, 200), max(offset, 0)
	column, id := c.column()
	f := commentWhere(column, id, in)
	if err := q.Select(ctx, &out.Items, "SELECT * FROM comments WHERE "+f.String()+" ORDER BY "+orderBy+" LIMIT ? OFFSET ?", append(f.args, limit, offset)...); err != nil {
		return out, err
	}
	if err := attachCommentOutside(ctx, q, out.Items); err != nil {
		return out, err
	}
	if err := commentRules(ctx, q, c.IssueID, out.Items); err != nil {
		return out, err
	}
	out.Items = orEmpty(out.Items)
	out.Total = offset + len(out.Items)
	if len(out.Items) == limit || (len(out.Items) == 0 && offset > 0) {
		err = q.Get(ctx, &out.Total, "SELECT COUNT(*) FROM comments WHERE "+f.String(), f.args...)
	}
	return out, err
}

// comment loads a comment with the place it belongs to.
func (s *Service) comment(ctx context.Context, q *store.Q, a Actor, id string, need level) (Comment, container, error) {
	var cm Comment
	if err := q.Get(ctx, &cm, `SELECT * FROM comments WHERE id = ?`, id); err != nil {
		return cm, container{}, orNotFound(err)
	}
	c, err := s.target(ctx, q, a, deref(cm.IssueID), deref(cm.PageID), need)
	if err != nil {
		return cm, c, err
	}
	// Again, because the first read was made before the issue or page was locked.
	err = q.Get(ctx, &cm, `SELECT * FROM comments WHERE id = ?`, id)
	return cm, c, orNotFound(err)
}

// commentSaved does what follows from a new comment text.
func (s *Service) commentSaved(ctx context.Context, q *store.Q, a Actor, c container, cm Comment, before string) error {
	if err := q.IndexDoc(ctx, store.SearchDoc{Kind: "comment", ID: cm.ID, WorkspaceID: c.WorkspaceID, ProjectID: optional(c.ProjectID),
		IssueID: c.IssueID, PageID: c.PageID, Body: cm.Body}); err != nil {
		return err
	}
	if c.IssueID != nil {
		return s.linkPages(ctx, q, a, c.WorkspaceID, *c.IssueID, before, cm.Body)
	}
	return s.claimFiles(ctx, q, a, c, cm.Body)
}

func (s *Service) AddComment(ctx context.Context, a Actor, issueID, pageID, markdown, parentID string) (Comment, error) {
	var cm Comment
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		cm, err = s.addComment(ctx, q, a, issueID, pageID, markdown, parentID)
		return err
	})
	return cm, err
}

func (s *Service) addComment(ctx context.Context, q *store.Q, a Actor, issueID, pageID, markdown, parentID string) (Comment, error) {
	var cm Comment
	err := func() error {
		c, err := s.target(ctx, q, a, issueID, pageID, canWrite)
		if err != nil {
			return err
		}
		cm = Comment{ID: store.NewID(), IssueID: c.IssueID, PageID: c.PageID, AuthorID: &a.UserID, CreatedAt: store.Now()}
		if cm.Body, err = commentBody(cleanAgentText(a, markdown)); err != nil {
			return err
		}
		column, id := c.column()
		if cm.Body, err = s.ownCopies(ctx, q, a, c.WorkspaceID, column, id, cm.Body); err != nil {
			return err
		}
		if parentID != "" {
			var parent Comment
			err := q.Get(ctx, &parent, "SELECT * FROM comments WHERE id = ? AND "+column+" = ?", parentID, id)
			if store.NotFound(err) {
				return invalid("The comment to reply to does not exist")
			}
			if err != nil {
				return err
			}
			// Threads are one level deep.
			cm.ParentID = &parent.ID
			if parent.ParentID != nil {
				cm.ParentID = parent.ParentID
			}
		}
		if err := s.insertComment(ctx, q, a, c, cm, cm.Body); err != nil {
			return err
		}
		if c.IssueID != nil {
			if err := s.recordWakeWriter(ctx, q, a, "", *c.IssueID); err != nil {
				return err
			}
			if err := s.markConversationOpened(ctx, q, a, "", *c.IssueID, ""); err != nil {
				return err
			}
		}
		return s.touched(ctx, q, a, c)
	}()
	return cm, err
}

// insertComment saves a new comment and tells of it. own is the part of its text
// that the author wrote: nobody is mentioned by a quotation.
func (s *Service) insertComment(ctx context.Context, q *store.Q, a Actor, c container, cm Comment, own string) error {
	return s.insertCommentSkip(ctx, q, a, c, cm, own, "")
}

func (s *Service) insertCommentSkip(ctx context.Context, q *store.Q, a Actor, c container, cm Comment, own, skipUser string) error {
	if err := q.Insert(ctx, "comments", "id, issue_id, page_id, parent_id, author_id, job_id, body, created_at",
		cm.ID, cm.IssueID, cm.PageID, cm.ParentID, cm.AuthorID, optional(a.JobID), cm.Body, cm.CreatedAt); err != nil {
		return err
	}
	if err := s.commentSaved(ctx, q, a, c, cm, ""); err != nil {
		return err
	}
	if err := s.watch(ctx, q, a.UserID, c.IssueID, c.PageID); err != nil {
		return err
	}
	e := c.event("comment.created").changed("", nil, &cm.ID)
	e.Mentions, e.Ref = newMentions("", own), cm.ID
	if skipUser != "" {
		e.Skip = []string{skipUser}
	}
	return s.record(ctx, q, a, e)
}

type CommentInput struct {
	Body     *string `json:"body,omitempty"`
	Resolved *bool   `json:"resolved,omitempty" doc:"For the first comment of a thread"`
}

// UpdateComment changes the text, which only the author may do, or marks the
// thread as resolved, which everyone who can comment may do.
func (s *Service) UpdateComment(ctx context.Context, a Actor, id string, in CommentInput) (Comment, error) {
	var cm Comment
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var c container
		var err error
		if cm, c, err = s.comment(ctx, q, a, id, canWrite); err != nil {
			return err
		}
		var events []Event
		before, now := cm.Body, store.Now()
		if in.Body != nil {
			if own, err := a.owns(ctx, q, cm.AuthorID); err != nil {
				return err
			} else if !own {
				return errForbidden
			}
			if err := checkOutsideEdit(ctx, q, a, cm); err != nil {
				return err
			}
			if cm.Body, err = commentBody(cleanAgentText(a, *in.Body)); err != nil {
				return err
			}
			column, id := c.column()
			if cm.Body, err = s.ownCopies(ctx, q, a, c.WorkspaceID, column, id, cm.Body); err != nil {
				return err
			}
			if cm.Body != before {
				cm.EditedAt = &now
				e := c.event("comment.updated").changed("body", nil, nil)
				e.Mentions, e.Ref = newMentions(before, cm.Body), cm.ID
				events = append(events, e)
			}
		}
		if in.Resolved != nil && *in.Resolved != (cm.ResolvedAt != nil) {
			if cm.ParentID != nil {
				return invalid("Only the first comment of a thread can be resolved")
			}
			was, is := "true", "false"
			cm.ResolvedAt = nil
			if *in.Resolved {
				was, is = is, was
				cm.ResolvedAt = &now
			}
			events = append(events, c.event("comment.updated").changed("resolved", &was, &is))
		}
		if len(events) == 0 {
			return nil
		}
		if err := q.Exec(ctx, `UPDATE comments SET body = ?, resolved_at = ?, edited_at = ? WHERE id = ?`, cm.Body, cm.ResolvedAt, cm.EditedAt, cm.ID); err != nil {
			return err
		}
		if cm.Body != before {
			if err := s.commentSaved(ctx, q, a, c, cm, before); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, events...); err != nil {
			return err
		}
		return s.touched(ctx, q, a, c)
	})
	return cm, err
}

func (s *Service) DeleteComment(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		cm, c, err := s.comment(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if err := s.moderate(ctx, q, a, c, cm.AuthorID); err != nil || cm.removed() {
			return err
		}
		var replies int
		if err := q.Get(ctx, &replies, `SELECT COUNT(*) FROM comments WHERE parent_id = ?`, cm.ID); err != nil {
			return err
		}
		if replies > 0 {
			err = q.Exec(ctx, `UPDATE comments SET body = '', author_id = NULL, imported_name = NULL, edited_at = NULL WHERE id = ?`, cm.ID)
		} else if err = q.Exec(ctx, `DELETE FROM comments WHERE id = ?`, cm.ID); err == nil && cm.ParentID != nil {
			// The last reply takes an already deleted first comment with it.
			err = q.Exec(ctx, `DELETE FROM comments WHERE id = ? AND author_id IS NULL AND body = ''
				AND NOT EXISTS (SELECT 1 FROM comments r WHERE r.parent_id = comments.id)`, *cm.ParentID)
		}
		if err != nil {
			return err
		}
		if cm.AgentMessage && cm.IssueID != nil {
			if err := syncAgentConversation(ctx, q, *cm.IssueID, c.ProjectID, deref(cm.AuthorID), deref(cm.ToAgentID)); err != nil {
				return err
			}
		}
		if err := q.UnindexDoc(ctx, "comment", cm.ID); err != nil {
			return err
		}
		if c.IssueID != nil {
			if err := s.linkPages(ctx, q, a, c.WorkspaceID, *c.IssueID, cm.Body, ""); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, c.event("comment.deleted").changed("", &cm.ID, nil)); err != nil {
			return err
		}
		return s.touched(ctx, q, a, c)
	})
}

// Files

// File without an issue and a page is an avatar when it has no workspace
// either. Otherwise it waits for the text it was uploaded for.
type File struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID *string `db:"workspace_id" json:"-"`
	IssueID     *string `db:"issue_id" json:"issue_id"`
	PageID      *string `db:"page_id" json:"page_id"`
	TemplateID  *string `db:"template_id" json:"-"`
	StandardID  *string `db:"standard_id" json:"-"`
	UploadedBy  *string `db:"uploaded_by" json:"uploaded_by"`
	Name        string  `db:"name" json:"name"`
	MimeType    string  `db:"mime_type" json:"mime_type"`
	Size        int64   `db:"size" json:"size"`
	SHA256      string  `db:"sha256" json:"-"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	URL         string  `db:"-" json:"url"`
}

const (
	filesPath      = "/api/v1/files/"
	minFreeBytes   = uint64(1 << 30)
	minFreeDivisor = 20 // 5% of volume size
)

var errNoSpace = fail(http.StatusInsufficientStorage, "no_space", "Not enough free disk space on the server to store this file")

// checkDiskSpace refuses writes when free space on the local data volume is
// already below the floor (the smaller of 1 GiB and 5% of the volume) and
// returns a check for the final file size.
func (s *Service) checkDiskSpace() (func(size int64) error, error) {
	if s.diskSpace == nil {
		return nil, nil
	}
	free, total, ok, err := s.diskSpace()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	floor := min(minFreeBytes, total/minFreeDivisor)
	if free < floor {
		return nil, errNoSpace
	}
	return func(size int64) error {
		if size < 0 || uint64(size) > free || free-uint64(size) < floor {
			return errNoSpace
		}
		return nil
	}, nil
}

// filesOf lists the files of an issue or page; column is issue_id or page_id.
func filesOf(ctx context.Context, q *store.Q, column, id string) ([]File, error) {
	var out []File
	err := q.Select(ctx, &out, "SELECT * FROM files WHERE "+column+" = ? ORDER BY id", id)
	for i := range out {
		out[i].URL = filesPath + out[i].ID
	}
	return orEmpty(out), err
}

// Inline reports whether browsers may show the file instead of saving it.
// Only raster images qualify: they cannot carry scripts.
func (f File) Inline() bool {
	return oneOf(f.MimeType, "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif")
}

// fileName cleans a name that a file is saved under.
func fileName(name string) (string, error) {
	// A path or control character in a name is never intended.
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	return line("File name", name, 1, 255)
}

// saveFile stores content. The row is written afterwards; content
// without a row is removed by the scheduled cleaning.
func (s *Service) saveFile(ctx context.Context, name string, r io.Reader) (File, error) {
	check, err := s.checkDiskSpace()
	if err != nil {
		return File{}, err
	}
	return s.saveFileChecked(ctx, name, r, check)
}

func (s *Service) saveFileChecked(ctx context.Context, name string, r io.Reader, check func(size int64) error) (File, error) {
	name, err := fileName(name)
	if err != nil {
		return File{}, err
	}
	in := bufio.NewReader(r)
	head, _ := in.Peek(12)
	blob, err := s.Files.SaveChecked(ctx, in, s.Cfg.MaxUploadBytes, check)
	if errors.Is(err, files.ErrTooLarge) {
		return File{}, fail(413, "too_large", "The file is too large")
	}
	if err != nil {
		return File{}, err
	}
	// The standard library does not know this format.
	if len(head) == 12 && oneOf(string(head[4:]), "ftypavif", "ftypavis") {
		blob.MIME = "image/avif"
	}
	id := store.NewID()
	return File{ID: id, Name: name, MimeType: blob.MIME, Size: blob.Size, SHA256: blob.SHA256, CreatedAt: store.Now(), URL: filesPath + id}, nil
}

func insertFile(ctx context.Context, q *store.Q, f File) error {
	return q.Insert(ctx, "files", "id, workspace_id, issue_id, page_id, uploaded_by, name, mime_type, size, sha256, created_at",
		f.ID, f.WorkspaceID, f.IssueID, f.PageID, f.UploadedBy, f.Name, f.MimeType, f.Size, f.SHA256, f.CreatedAt)
}

// AddFile attaches a file to an issue or a page, whichever ID is given.
func (s *Service) AddFile(ctx context.Context, a Actor, issueID, pageID, name string, r io.Reader) (File, error) {
	// Checked before anything is stored, and again when it is attached.
	c, err := s.target(ctx, s.DB.Q(), a, issueID, pageID, canWrite)
	if err != nil {
		return File{}, err
	}
	if err := checkOutsideAttach(ctx, s.DB.Q(), a, c); err != nil {
		return File{}, err
	}
	check, err := s.checkDiskSpace()
	if err != nil {
		return File{}, err
	}
	return s.addFile(ctx, a, issueID, pageID, name, r, check)
}

func (s *Service) addFile(ctx context.Context, a Actor, issueID, pageID, name string, r io.Reader, check func(size int64) error) (File, error) {
	f, err := s.saveFileChecked(ctx, name, r, check)
	if err != nil {
		return File{}, err
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		c, err := s.target(ctx, q, a, issueID, pageID, canWrite)
		if err != nil {
			return err
		}
		if err := checkOutsideAttach(ctx, q, a, c); err != nil {
			return err
		}
		f.WorkspaceID, f.IssueID, f.PageID, f.UploadedBy = &c.WorkspaceID, c.IssueID, c.PageID, &a.UserID
		if err := insertFile(ctx, q, f); err != nil {
			return err
		}
		if f.PageID != nil {
			if err := endSkillApprovals(ctx, q, a, c.WorkspaceID, *f.PageID); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, c.updated().changed("files", nil, &f.Name)); err != nil {
			return err
		}
		return s.touched(ctx, q, a, c)
	})
	return f, err
}

// AddWorkspaceFile stores a file for a text that is not saved yet. Only the
// uploader can read it until a text that is saved takes it over.
func (s *Service) AddWorkspaceFile(ctx context.Context, a Actor, workspaceID, name string, r io.Reader) (File, error) {
	if err := s.writesSomewhere(ctx, s.DB.Q(), a, workspaceID); err != nil {
		return File{}, err
	}
	if a.outsideConfined() {
		return File{}, errOutsideScope
	}
	check, err := s.checkDiskSpace()
	if err != nil {
		return File{}, err
	}
	return s.addWorkspaceFile(ctx, a, workspaceID, name, r, check)
}

func (s *Service) addWorkspaceFile(ctx context.Context, a Actor, workspaceID, name string, r io.Reader, check func(size int64) error) (File, error) {
	f, err := s.saveFileChecked(ctx, name, r, check)
	if err != nil {
		return File{}, err
	}
	f.WorkspaceID, f.UploadedBy = &workspaceID, &a.UserID
	return f, insertFile(ctx, s.DB.Q(), f)
}

var fileRe = regexp.MustCompile(regexp.QuoteMeta(filesPath) + `([A-Za-z0-9-]+)`)

// maxClaimed keeps the statement within what the databases accept.
const maxClaimed = 1000

// fileIDs lists the files that a text uses, each once.
func fileIDs(markdown string) []string {
	var ids []string
	for _, m := range fileRe.FindAllStringSubmatch(markdown, -1) {
		ids = append(ids, m[1])
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	return ids[:min(len(ids), maxClaimed)]
}

// claimFiles gives the caller's waiting files to the issue or page whose text
// uses them.
func (s *Service) claimFiles(ctx context.Context, q *store.Q, a Actor, c container, markdown string) error {
	column, id := c.column()
	return s.claimFor(ctx, q, a, c.WorkspaceID, column, id, markdown)
}

// claimFor is claimFiles for any owner of a text. column is that of files.
func (s *Service) claimFor(ctx context.Context, q *store.Q, a Actor, workspaceID, column, id, markdown string) error {
	ids := fileIDs(markdown)
	if len(ids) == 0 {
		return nil
	}
	var f filter
	f.add("workspace_id = ? AND uploaded_by IN "+oneAgent+" AND issue_id IS NULL AND page_id IS NULL AND template_id IS NULL AND standard_id IS NULL", workspaceID, a.UserID)
	f.in("id", ids)
	n, err := q.ExecN(ctx, `UPDATE files SET `+column+` = ? WHERE `+f.String(), append([]any{id}, f.args...)...)
	if err != nil || n == 0 || column != "page_id" {
		return err
	}
	// A comment or a text brought the page a file, as an attachment would.
	return endSkillApprovals(ctx, q, a, workspaceID, id)
}

// file loads a file and checks access to it. c is empty for files that belong
// to no issue or page, and those of a template or standard can only be read.
func (s *Service) file(ctx context.Context, q *store.Q, a Actor, id string, need level) (f File, c container, err error) {
	if a.UserID == "" {
		return f, c, errSignIn
	}
	if err := q.Get(ctx, &f, `SELECT * FROM files WHERE id = ?`, id); err != nil {
		return f, c, orNotFound(err)
	}
	f.URL = filesPath + f.ID
	if f.IssueID != nil || f.PageID != nil {
		c, err = s.target(ctx, q, a, deref(f.IssueID), deref(f.PageID), need)
		return f, c, err
	}
	if f.TemplateID != nil || f.StandardID != nil {
		return f, c, s.fileAccess(ctx, q, a, f, need)
	}
	avatar := f.WorkspaceID == nil && need == canRead
	if !avatar {
		if own, err := a.owns(ctx, q, f.UploadedBy); err != nil {
			return f, c, err
		} else if !own {
			return f, c, errNotFound
		}
	}
	if !a.allows(scopeFor(need)) {
		return f, c, errForbidden
	}
	return f, c, nil
}

// OpenFile returns a file and its content, which the caller must close.
func (s *Service) OpenFile(ctx context.Context, a Actor, id string) (File, files.Content, error) {
	f, _, err := s.file(ctx, s.DB.Q(), a, id, canRead)
	if err != nil {
		return File{}, nil, err
	}
	content, err := s.openStoredFile(ctx, f)
	return f, content, err
}

func (s *Service) openStoredFile(ctx context.Context, f File) (files.Content, error) {
	content, err := s.Files.Open(ctx, f.SHA256)
	if errors.Is(err, fs.ErrNotExist) {
		s.Log.Error("the content of a file is missing", "file", f.ID, "sha256", f.SHA256)
		return nil, fail(404, "not_found", "The content of this file is missing on the server")
	}
	return content, err
}

// DeleteFile removes the row. The content can be shared with other files, so
// the scheduled cleaning decides about it.
func (s *Service) DeleteFile(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		f, c, err := s.file(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if f.WorkspaceID == nil {
			// An account must not point to a missing avatar.
			if err := q.Exec(ctx, `UPDATE users SET avatar_file_id = NULL, updated_at = ? WHERE avatar_file_id = ?`, store.Now(), f.ID); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `DELETE FROM files WHERE id = ?`, f.ID); err != nil {
			return err
		}
		if f.IssueID == nil && f.PageID == nil {
			return nil
		}
		if f.PageID != nil {
			if err := endSkillApprovals(ctx, q, a, c.WorkspaceID, *f.PageID); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, c.updated().changed("files", &f.Name, nil)); err != nil {
			return err
		}
		return s.touched(ctx, q, a, c)
	})
}

// SetAvatar replaces the caller's picture.
func (s *Service) SetAvatar(ctx context.Context, a Actor, name string, r io.Reader) (Account, error) {
	if err := a.Person(); err != nil {
		return Account{}, err
	}
	f, err := s.saveFile(ctx, name, r)
	if err != nil {
		return Account{}, err
	}
	if !f.Inline() {
		return Account{}, invalid("Use a PNG, JPEG, GIF, WebP or AVIF image")
	}
	f.UploadedBy = &a.UserID
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := insertFile(ctx, q, f); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE users SET avatar_file_id = ?, updated_at = ? WHERE id = ?`, f.ID, store.Now(), a.UserID); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM files WHERE uploaded_by = ? AND workspace_id IS NULL AND id <> ?`, a.UserID, f.ID)
	})
	if err != nil {
		return Account{}, err
	}
	return s.Me(ctx, a)
}

// History and watching

// History lists events of an issue or page, newest first. before is the ID of
// the last event the caller already has.
func (s *Service) History(ctx context.Context, a Actor, issueID, pageID, before string, limit int) ([]Event, error) {
	items, _, err := s.HistoryPage(ctx, a, issueID, pageID, before, limit)
	return items, err
}

// HistoryPage is History and reports whether older events follow.
func (s *Service) HistoryPage(ctx context.Context, a Actor, issueID, pageID, before string, limit int) ([]Event, bool, error) {
	q := s.DB.Q()
	c, err := s.target(ctx, q, a, issueID, pageID, canRead)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	var f filter
	column, id := c.column()
	f.add(column+" = ?", id)
	if before != "" {
		f.add("id < ?", before)
	}
	var out []Event
	err = q.Select(ctx, &out, `SELECT * FROM events WHERE `+f.String()+` ORDER BY id DESC LIMIT ?`, append(f.args, limit+1)...)
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	if err != nil {
		return nil, false, err
	}
	shown := make([]*Event, len(out))
	for i := range out {
		shown[i] = &out[i]
	}
	if err := nameRules(ctx, q, shown); err != nil {
		return nil, false, err
	}
	return orEmpty(out), more, s.nameLinkIssues(ctx, a, shown)
}

// parseLinkValue splits a removed link event value ("<kind>:<issueID>").
func parseLinkValue(value string) (kind, id string, ok bool) {
	kind, id, ok = strings.Cut(value, ":")
	if !ok || id == "" {
		return "", "", false
	}
	switch kind {
	case "blocks", "blocked_by", "relates", "duplicates", "duplicated_by":
		return kind, id, true
	}
	return "", "", false
}

// linkIssueID extracts the other issue's ID from a links event value, accepting
// both "<kind>:<issueID>" (removed links) and plain issue IDs (added or legacy links).
func linkIssueID(value *string) string {
	v := deref(value)
	if v == "" {
		return ""
	}
	if _, id, ok := parseLinkValue(v); ok {
		return id
	}
	if strings.Contains(v, ":") {
		return ""
	}
	return v
}

// nameLinkIssues resolves the current key of each readable, non-trashed issue
// referenced by a links history event. Hidden and trashed issues stay unnamed.
func (s *Service) nameLinkIssues(ctx context.Context, a Actor, events []*Event) error {
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, e := range events {
		if e.Field != "links" {
			continue
		}
		add(linkIssueID(e.OldValue))
		add(linkIssueID(e.NewValue))
	}
	if len(ids) == 0 {
		return nil
	}
	keys, err := s.IssueKeys(ctx, a, ids)
	if err != nil {
		return err
	}
	for _, e := range events {
		if e.Field != "links" {
			continue
		}
		if id := linkIssueID(e.OldValue); id != "" {
			e.OldKey = keys[id]
		}
		if id := linkIssueID(e.NewValue); id != "" {
			e.NewKey = keys[id]
		}
	}
	return nil
}

// SetWatching subscribes the caller to an issue or page, or ends that.
func (s *Service) SetWatching(ctx context.Context, a Actor, issueID, pageID string, on bool) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		c, err := s.target(ctx, q, a, issueID, pageID, canRead)
		if err != nil {
			return err
		}
		if err := a.mayKeep(); err != nil {
			return err
		}
		if on {
			return s.watch(ctx, q, a.UserID, c.IssueID, c.PageID)
		}
		column, id := c.column()
		return q.Exec(ctx, "DELETE FROM watchers WHERE user_id = ? AND "+column+" = ?", a.UserID, id)
	})
}

// Labels

type Label struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"workspace_id"`
	Name        string `db:"name" json:"name"`
	Color       string `db:"color" json:"color"`
}

type LabelInput struct {
	Name  *string `json:"name,omitempty"`
	Color *string `json:"color,omitempty" enum:"gray,red,orange,amber,green,teal,blue,indigo,purple,pink"`
}

const labelTaken = "This workspace already has a label with this name"

func (in LabelInput) apply(l *Label) (err error) {
	if in.Name != nil {
		if l.Name, err = line("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Color != nil {
		if !oneOf(*in.Color, "gray", "red", "orange", "amber", "green", "teal", "blue", "indigo", "purple", "pink") {
			return invalid("Unknown color")
		}
		l.Color = *in.Color
	}
	return nil
}

func (s *Service) Labels(ctx context.Context, a Actor, workspaceID string) ([]Label, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	var out []Label
	err := q.Select(ctx, &out, `SELECT * FROM labels WHERE workspace_id = ? ORDER BY LOWER(name), id`, workspaceID)
	return orEmpty(out), err
}

// changeLabel runs fn for a label and tells open browsers.
func (s *Service) changeLabel(ctx context.Context, a Actor, id string, need level, fn func(q *store.Q, l *Label) error) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var l Label
		if err := q.Get(ctx, &l, `SELECT * FROM labels WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		if _, err := s.workspaceRole(ctx, q, a, l.WorkspaceID, need); err != nil {
			return err
		}
		if err := fn(q, &l); err != nil {
			return err
		}
		return s.announce(ctx, q, a, Event{WorkspaceID: l.WorkspaceID, Kind: "label.updated"})
	})
}

func (s *Service) CreateLabel(ctx context.Context, a Actor, workspaceID string, in LabelInput) (Label, error) {
	if a.outsideConfined() {
		return Label{}, errOutsideScope
	}
	l := Label{ID: store.NewID(), WorkspaceID: workspaceID, Color: "gray"}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
			return err
		}
		if in.Name == nil {
			return invalid("Name is required")
		}
		if err := in.apply(&l); err != nil {
			return err
		}
		if err := q.Insert(ctx, "labels", "id, workspace_id, name, color", l.ID, l.WorkspaceID, l.Name, l.Color); err != nil {
			return orConflict(err, labelTaken)
		}
		return s.announce(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "label.updated"})
	})
	return l, err
}

func (s *Service) UpdateLabel(ctx context.Context, a Actor, id string, in LabelInput) (Label, error) {
	var out Label
	err := s.changeLabel(ctx, a, id, canWrite, func(q *store.Q, l *Label) error {
		if err := in.apply(l); err != nil {
			return err
		}
		out = *l
		return orConflict(q.Exec(ctx, `UPDATE labels SET name = ?, color = ? WHERE id = ?`, l.Name, l.Color, l.ID), labelTaken)
	})
	return out, err
}

// DeleteLabel also takes the label off every issue and page, so it needs the
// right to manage the workspace. A key with the scope delete may do it when its
// user has that right.
func (s *Service) DeleteLabel(ctx context.Context, a Actor, id string) error {
	need := canManage
	if a.KeyID != "" {
		if err := a.mayDelete(); err != nil {
			return err
		}
		need = canWrite
	}
	return s.changeLabel(ctx, a, id, need, func(q *store.Q, l *Label) error {
		if a.KeyID != "" {
			role, err := s.workspaceRole(ctx, q, a, l.WorkspaceID, canWrite)
			if err != nil {
				return err
			}
			if workspaceLevel(role) < canManage {
				return errForbidden
			}
		}
		if err := q.Lock(ctx, "workspaces", l.WorkspaceID); err != nil {
			return err
		}
		var issues []string
		if err := q.Select(ctx, &issues, `SELECT issue_id FROM issue_labels WHERE label_id = ?`, l.ID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM labels WHERE id = ?`, l.ID); err != nil {
			return err
		}
		return markIssueIDs(ctx, q, issues)
	})
}

// Issue links

// inverseLinkKind returns how kind reads from the target issue's side.
func inverseLinkKind(kind string) string {
	switch kind {
	case "blocks":
		return "blocked_by"
	case "duplicates":
		return "duplicated_by"
	default:
		return kind
	}
}

// recordLink writes the change into the history of both issues, which can
// belong to different projects. When removing a link, old_value carries
// "<kind>:<otherIssueID>" from each side's perspective so the relation can be set again.
func (s *Service) recordLink(ctx context.Context, q *store.Q, a Actor, one, two Event, kind string, added bool) error {
	for _, side := range []struct {
		self, other Event
		kind        string
	}{
		{one, two, kind},
		{two, one, inverseLinkKind(kind)},
	} {
		e := side.self.changed("links", nil, side.other.IssueID)
		if !added {
			val := side.kind + ":" + deref(side.other.IssueID)
			e = side.self.changed("links", &val, nil)
		}
		if err := s.record(ctx, q, a, e); err != nil {
			return err
		}
	}
	return nil
}

// LinkIssue links an issue to target, an ID or key in the same workspace. The
// caller needs to read the target only, but may not be stopped on it.
func (s *Service) LinkIssue(ctx context.Context, a Actor, ref, kind, target string) (IssueLink, error) {
	var out IssueLink
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		id, err := s.link(ctx, q, a, is, acc, kind, target)
		if err != nil {
			return err
		}
		if err := s.agentWorked(ctx, q, a, &is); err != nil {
			return err
		}
		out, err = s.linkOf(ctx, q, a, is.ID, id)
		return err
	})
	return out, err
}

// linkOf returns a link as it stands at one of its two issues.
func (s *Service) linkOf(ctx context.Context, q *store.Q, a Actor, issueID, linkID string) (IssueLink, error) {
	links, err := s.issueLinks(ctx, q, a, issueID)
	if i := slices.IndexFunc(links, func(l IssueLink) bool { return l.ID == linkID }); i >= 0 {
		return links[i], err
	}
	return IssueLink{}, err
}

// link stores a link of an issue loaded with canWrite and returns its ID.
func (s *Service) link(ctx context.Context, q *store.Q, a Actor, is Issue, acc projectAccess, kind, target string) (string, error) {
	target, err := s.issueID(ctx, q, a, acc.Project.WorkspaceID, target)
	if err != nil {
		return "", err
	}
	other, otherAcc, err := s.issue(ctx, q, a, target, canRead)
	if err != nil {
		return "", err
	}
	switch {
	case other.ID == is.ID:
		return "", invalid("An issue cannot be linked to itself")
	case otherAcc.Project.WorkspaceID != acc.Project.WorkspaceID:
		return "", invalid("Both issues must be in the same workspace")
	case other.DeletedAt != nil:
		return "", fail(409, "deleted", "The other issue is in the trash")
	}
	// A link changes both, so a stop on either holds, as in UnlinkIssues.
	if err := other.heldBack(ctx, q, a); err != nil {
		return "", err
	}
	source, dest := is.ID, other.ID
	switch kind {
	case "blocks", "duplicates":
	case "relates":
		// The same both ways, so one order lets the database refuse a second one.
		source, dest = min(source, dest), max(source, dest)
	case "blocked_by":
		kind, source, dest = "blocks", dest, source
	case "duplicated_by":
		kind, source, dest = "duplicates", dest, source
	default:
		return "", invalid("Unknown kind of link")
	}
	var linked int
	if err := q.Get(ctx, &linked, `SELECT COUNT(*) FROM issue_links WHERE kind = ? AND ((source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?))`,
		kind, source, dest, dest, source); err != nil {
		return "", err
	}
	const taken = "These issues already have a link of this kind"
	if linked > 0 {
		return "", fail(409, "exists", taken)
	}
	id := store.NewID()
	if err := q.Insert(ctx, "issue_links", "id, source_id, target_id, kind, created_by, created_at", id, source, dest, kind, a.UserID, s.clock().UnixMilli()); err != nil {
		return "", orConflict(err, taken)
	}
	if kind == "blocks" {
		if err := s.refreshJobWait(ctx, q, dest); err != nil {
			return "", err
		}
		var blockerOpen bool
		if err := q.Get(ctx, &blockerOpen, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = ? AND resolved_at IS NULL AND deleted_at IS NULL)`, source); err != nil {
			return "", err
		}
		if blockerOpen {
			if err := s.notifyRunningJobsOfIssue(ctx, q, a, dest, inputKindIssueBlocked, 0); err != nil {
				return "", err
			}
		}
	}
	return id, s.recordLink(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.updated"), issueEvent(otherAcc.Project, other.ID, "issue.updated"), kind, true)
}

// mayUnlink checks whether a may remove a relation created by createdBy.
// Non-job callers and automation rules keep the delete scope rule. Active
// non-outside runner jobs may remove relations set by their own agent (any
// program name) or by an agent below them in the same team tree of the job's project.
func (s *Service) mayUnlink(ctx context.Context, q *store.Q, a Actor, createdBy *string) error {
	if a.allows(ScopeDelete) {
		return nil
	}
	if a.JobID == "" {
		return a.mayDelete()
	}
	if a.outsideConfined() {
		return fail(http.StatusForbidden, "outside_scope",
			"This job works on text from outside and may not remove relations. Ask a person or a key with the delete scope to remove it")
	}
	if a.Kind != "agent" || !a.allows(ScopeWrite) {
		return a.mayDelete()
	}
	active, err := callerHasActiveJobInProject(ctx, q, a, a.JobProjectID)
	if err != nil {
		return err
	}
	if !active {
		return a.mayDelete()
	}
	creatorID := deref(createdBy)
	if creatorID == "" {
		return fail(http.StatusForbidden, "forbidden",
			"Nobody known set this relation, so a job key cannot remove it. Ask a person or a key with the delete scope to remove it")
	}
	var creatorKind string
	if err := q.Get(ctx, &creatorKind, `SELECT kind FROM users WHERE id = ?`, creatorID); store.NotFound(err) {
		return fail(http.StatusForbidden, "forbidden",
			"Nobody known set this relation, so a job key cannot remove it. Ask a person or a key with the delete scope to remove it")
	} else if err != nil {
		return err
	}
	if creatorKind != "agent" {
		return fail(http.StatusForbidden, "forbidden",
			"A person set this relation, so a job key cannot remove it. Ask a person or a key with the delete scope to remove it")
	}
	callerMain, err := mainAgent(ctx, q, a.UserID)
	if err != nil {
		return err
	}
	creatorMain, err := mainAgent(ctx, q, creatorID)
	if err != nil {
		return err
	}
	if callerMain == creatorMain {
		return nil
	}
	var main struct {
		AgentType *string `db:"agent_type"`
		OwnerID   *string `db:"owner_id"`
	}
	if err := q.Get(ctx, &main, `SELECT agent_type, owner_id FROM users WHERE id = ?`, creatorMain); store.NotFound(err) {
		return fail(http.StatusForbidden, "forbidden",
			"Nobody known set this relation, so a job key cannot remove it. Ask a person or a key with the delete scope to remove it")
	} else if err != nil {
		return err
	}
	if deref(main.AgentType) == agentProgram {
		return fail(http.StatusForbidden, "forbidden",
			"A program outside the team set this relation, so a job key cannot remove it. Ask a person or a key with the delete scope to remove it")
	}
	callerOwner, err := agentOwner(ctx, q, callerMain)
	if err != nil {
		return err
	}
	if callerOwner != "" && callerOwner == deref(main.OwnerID) {
		if below, err := isTeamAncestor(ctx, q, a.JobProjectID, callerMain, creatorMain); err != nil {
			return err
		} else if below {
			return nil
		}
	}
	return fail(http.StatusForbidden, "forbidden",
		"Another agent outside or above your team set this relation, so a job key cannot remove it. Ask that agent, an agent above it, a person, or a key with the delete scope to remove it")
}

// UnlinkIssues removes a link. Writing to either of the two issues is enough.
func (s *Service) UnlinkIssues(ctx context.Context, a Actor, linkID string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var ends struct {
			Source    string  `db:"source_id"`
			Target    string  `db:"target_id"`
			Kind      string  `db:"kind"`
			CreatedBy *string `db:"created_by"`
			// Resolved is when the source was finished as a duplicate of the target.
			Resolved *int64 `db:"resolved_at"`
		}
		if err := q.Get(ctx, &ends, `SELECT source_id, target_id, kind, created_by, resolved_at FROM issue_links WHERE id = ?`, linkID); err != nil {
			return orNotFound(err)
		}
		source, sourceAcc, err := s.issue(ctx, q, a, ends.Source, canRead)
		if err != nil {
			return err
		}
		target, targetAcc, err := s.issue(ctx, q, a, ends.Target, canRead)
		if err != nil {
			return err
		}
		// The right to change one of the two is enough, but a stop on either holds.
		for _, is := range []Issue{source, target} {
			if err := is.heldBack(ctx, q, a); err != nil {
				return err
			}
		}
		mine := &source
		if _, _, err := s.issue(ctx, q, a, source.ID, canWrite); err != nil {
			mine = &target
			if _, _, err := s.issue(ctx, q, a, target.ID, canWrite); err != nil {
				return err
			}
		}
		if err := s.mayUnlink(ctx, q, a, ends.CreatedBy); err != nil {
			return err
		}
		if a.KeyID != "" && ends.Resolved != nil && source.ResolvedAt != nil && *ends.Resolved == *source.ResolvedAt {
			// Nothing was asked for because the work goes on in the other issue.
			return fail(409, "wrong_state", source.Key+" was finished as a duplicate. Open it again before you remove this link")
		}
		if err := q.Exec(ctx, `DELETE FROM issue_links WHERE id = ?`, linkID); err != nil {
			return err
		}
		if ends.Kind == "blocks" {
			if err := s.refreshJobWait(ctx, q, ends.Target); err != nil {
				return err
			}
		}
		if err := s.recordLink(ctx, q, a, issueEvent(sourceAcc.Project, source.ID, "issue.updated"), issueEvent(targetAcc.Project, target.ID, "issue.updated"), ends.Kind, false); err != nil {
			return err
		}
		return s.agentWorked(ctx, q, a, mine)
	})
}

// Time tracking

type TimeEntry struct {
	ID        string  `db:"id" json:"id"`
	IssueID   string  `db:"issue_id" json:"issue_id"`
	UserID    *string `db:"user_id" json:"user_id"`
	Imported  *string `db:"imported_name" json:"imported_name" doc:"The person in an imported file, when user_id is null"`
	Note      string  `db:"note" json:"note"`
	StartedAt int64   `db:"started_at" json:"started_at"`
	EndedAt   *int64  `db:"ended_at" json:"ended_at"`
	Seconds   int64   `db:"seconds" json:"seconds"`
	CreatedAt int64   `db:"created_at" json:"-"`
}

type TimeInput struct {
	Note      *string `json:"note,omitempty"`
	StartedAt *int64  `json:"started_at,omitempty"`
	Seconds   *int64  `json:"seconds,omitempty"`
}

// RunningTimer is a time entry with the issue it runs on.
type RunningTimer struct {
	TimeEntry
	IssueKey   string `json:"issue_key"`
	IssueTitle string `json:"issue_title"`
}

const (
	maxNote  = 1000
	maxTimed = 31 * 24 * 3600
	dayMilli = 24 * 3600 * 1000
)

// apply changes the note and, for finished entries, the start and duration.
func (in TimeInput) apply(e *TimeEntry) (err error) {
	if in.Note != nil {
		if e.Note, err = text("Note", *in.Note, 0, maxNote); err != nil {
			return err
		}
	}
	if in.StartedAt == nil && in.Seconds == nil {
		return nil
	}
	if in.StartedAt != nil {
		e.StartedAt = *in.StartedAt
	}
	if in.Seconds != nil {
		e.Seconds = *in.Seconds
	}
	if e.Seconds < 1 || e.Seconds > maxTimed {
		return invalid("The time must be between one second and 31 days")
	}
	latest := store.Now() + dayMilli
	if e.StartedAt <= 0 || e.StartedAt > latest || e.StartedAt+e.Seconds*1000 > latest {
		return invalid("The start time is not valid")
	}
	end := e.StartedAt + e.Seconds*1000
	e.EndedAt = &end
	return nil
}

func (s *Service) TimeEntries(ctx context.Context, a Actor, ref string) ([]TimeEntry, error) {
	q := s.DB.Q()
	is, _, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return nil, err
	}
	var out []TimeEntry
	err = q.Select(ctx, &out, `SELECT * FROM time_entries WHERE issue_id = ? ORDER BY started_at, id`, is.ID)
	return orEmpty(out), err
}

// timeChanged stores nothing; it tells browsers and the agent state. Time has no
// place in the history.
func (s *Service) timeChanged(ctx context.Context, q *store.Q, a Actor, c container) error {
	if err := s.announce(ctx, q, a, c.updated()); err != nil {
		return err
	}
	return s.touched(ctx, q, a, c)
}

func insertTime(ctx context.Context, q *store.Q, e TimeEntry) error {
	return q.Insert(ctx, "time_entries", "id, issue_id, user_id, note, started_at, ended_at, seconds, created_at",
		e.ID, e.IssueID, e.UserID, e.Note, e.StartedAt, e.EndedAt, e.Seconds, e.CreatedAt)
}

func saveTime(ctx context.Context, q *store.Q, e TimeEntry) error {
	return q.Exec(ctx, `UPDATE time_entries SET note = ?, started_at = ?, ended_at = ?, seconds = ? WHERE id = ?`, e.Note, e.StartedAt, e.EndedAt, e.Seconds, e.ID)
}

// stopTimers ends running timers. It takes the time twice.
const stopTimers = `UPDATE time_entries SET ended_at = ?, seconds = (? - started_at) / 1000 WHERE ended_at IS NULL AND `

// stopIssueTimers ends the timers on issues that are put away, whoever started
// them. where selects time entries by their issue_id.
func (s *Service) stopIssueTimers(ctx context.Context, q *store.Q, a Actor, where string, args ...any) error {
	var issues []struct {
		ID          string `db:"id"`
		ProjectID   string `db:"project_id"`
		WorkspaceID string `db:"workspace_id"`
	}
	if err := q.Select(ctx, &issues, `SELECT i.id, i.project_id, p.workspace_id FROM issues i JOIN projects p ON p.id = i.project_id
		WHERE i.id IN (SELECT issue_id FROM time_entries WHERE ended_at IS NULL AND `+where+`)`, args...); err != nil || len(issues) == 0 {
		return err
	}
	now := store.Now()
	if err := q.Exec(ctx, stopTimers+where, append([]any{now, now}, args...)...); err != nil {
		return err
	}
	for _, is := range issues {
		c := container{WorkspaceID: is.WorkspaceID, ProjectID: is.ProjectID, IssueID: &is.ID}
		if err := s.announce(ctx, q, a, c.updated()); err != nil {
			return err
		}
	}
	return nil
}

func stopTime(ctx context.Context, q *store.Q, e *TimeEntry) error {
	e.Seconds = max((store.Now()-e.StartedAt)/1000, 1)
	end := e.StartedAt + e.Seconds*1000
	e.EndedAt = &end
	return saveTime(ctx, q, *e)
}

// AddTime records time already spent. Without a start it ended just now.
func (s *Service) AddTime(ctx context.Context, a Actor, ref string, in TimeInput) (TimeEntry, error) {
	var e TimeEntry
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		c, err := s.target(ctx, q, a, ref, "", canWrite)
		if err != nil {
			return err
		}
		if in.Seconds == nil {
			return invalid("Give the time spent, or start a timer")
		}
		now := store.Now()
		e = TimeEntry{ID: store.NewID(), IssueID: *c.IssueID, UserID: &a.UserID, StartedAt: now - *in.Seconds*1000, CreatedAt: now}
		if err := in.apply(&e); err != nil {
			return err
		}
		if err := checkOutsideNote(ctx, q, a, e.IssueID, e.Note); err != nil {
			return err
		}
		if err := insertTime(ctx, q, e); err != nil {
			return err
		}
		return s.timeChanged(ctx, q, a, c)
	})
	return e, err
}

// StartTimer starts counting on an issue and stops the caller's running timer.
func (s *Service) StartTimer(ctx context.Context, a Actor, ref, note string) (TimeEntry, error) {
	var e TimeEntry
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		c, err := s.target(ctx, q, a, ref, "", canWrite)
		if err != nil {
			return err
		}
		if note, err = text("Note", note, 0, maxNote); err != nil {
			return err
		}
		if err := checkOutsideNote(ctx, q, a, *c.IssueID, note); err != nil {
			return err
		}
		// Two starts at once would otherwise both see no running timer.
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		var running []struct {
			TimeEntry
			ProjectID   string `db:"project_id"`
			WorkspaceID string `db:"workspace_id"`
		}
		if err := q.Select(ctx, &running, `SELECT t.*, i.project_id, p.workspace_id FROM time_entries t JOIN issues i ON i.id = t.issue_id
			JOIN projects p ON p.id = i.project_id WHERE t.user_id = ? AND t.ended_at IS NULL`, a.UserID); err != nil {
			return err
		}
		for _, r := range running {
			if err := stopTime(ctx, q, &r.TimeEntry); err != nil {
				return err
			}
			old := container{WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID, IssueID: &r.IssueID}
			if err := s.announce(ctx, q, a, old.updated()); err != nil {
				return err
			}
		}
		now := store.Now()
		e = TimeEntry{ID: store.NewID(), IssueID: *c.IssueID, UserID: &a.UserID, Note: note, StartedAt: now, CreatedAt: now}
		if err := insertTime(ctx, q, e); err != nil {
			return err
		}
		return s.timeChanged(ctx, q, a, c)
	})
	return e, err
}

// Timer returns the caller's running timer, or nil.
func (s *Service) Timer(ctx context.Context, a Actor) (*RunningTimer, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	if !a.allows(ScopeRead) {
		return nil, errForbidden
	}
	q := s.DB.Q()
	var e TimeEntry
	err := q.Get(ctx, &e, `SELECT * FROM time_entries WHERE user_id = ? AND ended_at IS NULL`, a.UserID)
	if store.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	is, _, err := s.issue(ctx, q, a, e.IssueID, canRead)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &RunningTimer{e, is.Key, is.Title}, nil
}

// changeTime runs fn for a time entry the caller may change.
func (s *Service) changeTime(ctx context.Context, a Actor, id string, fn func(q *store.Q, e *TimeEntry) error) (TimeEntry, error) {
	var e TimeEntry
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Get(ctx, &e, `SELECT * FROM time_entries WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		c, err := s.target(ctx, q, a, e.IssueID, "", canWrite)
		if err != nil {
			return err
		}
		if err := s.moderate(ctx, q, a, c, e.UserID); err != nil {
			return err
		}
		// Again, because the first read was made before the issue was locked.
		if err := q.Get(ctx, &e, `SELECT * FROM time_entries WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		if err := fn(q, &e); err != nil {
			return err
		}
		return s.timeChanged(ctx, q, a, c)
	})
	return e, err
}

// StopTimer ends a running entry. Stopping a finished one does nothing.
func (s *Service) StopTimer(ctx context.Context, a Actor, id string) (TimeEntry, error) {
	return s.changeTime(ctx, a, id, func(q *store.Q, e *TimeEntry) error {
		if e.EndedAt != nil {
			return nil
		}
		return stopTime(ctx, q, e)
	})
}

func (s *Service) UpdateTime(ctx context.Context, a Actor, id string, in TimeInput) (TimeEntry, error) {
	return s.changeTime(ctx, a, id, func(q *store.Q, e *TimeEntry) error {
		if e.EndedAt == nil && (in.StartedAt != nil || in.Seconds != nil) {
			return fail(409, "wrong_state", "Stop the timer before changing its time")
		}
		before := e.Note
		if err := in.apply(e); err != nil {
			return err
		}
		if e.Note != before {
			if err := checkOutsideNote(ctx, q, a, e.IssueID, e.Note); err != nil {
				return err
			}
		}
		return saveTime(ctx, q, *e)
	})
}

func (s *Service) DeleteTime(ctx context.Context, a Actor, id string) error {
	_, err := s.changeTime(ctx, a, id, func(q *store.Q, e *TimeEntry) error {
		if err := a.mayDelete(); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM time_entries WHERE id = ?`, e.ID)
	})
	return err
}

// Bulk changes

type BulkInput struct {
	IDs    []string    `json:"ids" minItems:"1" maxItems:"500"`
	Change *IssueInput `json:"change,omitempty"`
	Action string      `json:"action,omitempty" enum:"delete,restore,archive"`
}

type BulkFailure struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
	// Missing says what a standard_unmet or done_unmet lacks.
	Missing []StandardMissing `json:"missing,omitempty"`
}

type BulkResult struct {
	Changed int           `json:"changed"`
	Failed  []BulkFailure `json:"failed"`
	// TakenFrom has who lost an issue to this change, by the ID of the issue.
	TakenFrom map[string]string `json:"-"`
}

// BulkIssues changes every issue in a transaction of its own, so one refusal
// does not stop the others.
func (s *Service) BulkIssues(ctx context.Context, a Actor, in BulkInput) (BulkResult, error) {
	out := BulkResult{Failed: []BulkFailure{}, TakenFrom: map[string]string{}}
	if a.UserID == "" {
		return out, errSignIn
	}
	if !a.allows(ScopeWrite) || (in.Action == "delete" && !a.allows(ScopeDelete)) {
		return out, errForbidden
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		return out, invalid("Choose between 1 and 500 issues")
	}
	var change IssueInput
	switch {
	case (in.Change != nil) == (in.Action != ""):
		return out, invalid("Give either a change or an action")
	case in.Action == "archive":
		archived := true
		change.Archived = &archived
	case in.Action == "delete", in.Action == "restore":
	case in.Action != "":
		return out, invalid("Unknown action")
	default:
		change = *in.Change
		if change.Title != nil || change.Description != nil || change.FileID != nil || change.Revision != nil || change.PageID != nil || change.Handover != nil {
			return out, invalid("The title, description, file, revision, page and handover note cannot be changed in bulk")
		}
	}
	if in.Action == "delete" || in.Action == "restore" {
		// Parents first: chosen subtasks go to the trash with them, not on their
		// own, and come back only when the parent is there.
		var subtasks []string
		if err := s.DB.Q().SelectIn(ctx, &subtasks, `SELECT i.id FROM issues i JOIN issue_types t ON t.id = i.type_id
			WHERE t.level = 'subtask' AND i.id IN (?)`, in.IDs); err != nil {
			return out, err
		}
		others := slices.DeleteFunc(slices.Clone(in.IDs), func(id string) bool { return slices.Contains(subtasks, id) })
		in.IDs = append(others, subtasks...)
	}
	if len(in.IDs) > 1 {
		aboutMany(ctx)
	}
	seen := map[string]bool{}
	for _, id := range in.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		var err error
		var from string
		switch in.Action {
		case "delete":
			err = s.DeleteIssue(ctx, a, id, false)
		case "restore":
			_, err = s.RestoreIssue(ctx, a, id)
		default:
			err = s.DB.Tx(ctx, func(q *store.Q) error {
				is, acc, err := s.issueToChange(ctx, q, a, id, change)
				if err != nil {
					return err
				}
				before := is.AssigneeID
				if err := s.changeIssue(ctx, q, a, acc, &is, change); err != nil {
					return err
				}
				from = takenFrom(a, before, is.AssigneeID)
				return nil
			})
		}
		if err == nil && from != "" {
			out.TakenFrom[id] = from
		}
		if err := s.tally(ctx, &out, id, err); err != nil {
			return out, err
		}
	}
	return out, nil
}

// tally counts one issue of a bulk change. It fails only when the request was
// given up, so that the others are not tried.
func (s *Service) tally(ctx context.Context, out *BulkResult, id string, err error) error {
	if err == nil {
		out.Changed++
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status, code, detail := StatusOf(err)
	if status >= 500 {
		s.Log.Error("bulk change failed", "issue", id, "err", err)
	}
	out.Failed = append(out.Failed, BulkFailure{id, code, detail, MissingOf(err)})
	return nil
}

// Transfer to another project

type TransferInput struct {
	ProjectID string  `json:"project_id"`
	StatusID  *string `json:"status_id,omitempty"`
	TypeID    *string `json:"type_id,omitempty"`
	// DoneReason is that of IssueInput, for the subtasks too.
	DoneReason *string `json:"done_reason,omitempty"`
}

// transfer holds what is the same for an issue and its subtasks.
type transfer struct {
	from, to Project
	statuses []Status
	types    []IssueType
	fields   []CustomField
	people   map[string]bool
	// waiting is the backlog status that was chosen. Subtasks that are not
	// complete go there too.
	waiting *Status
	// reason is why somebody finishes them without what is asked for.
	reason *string
}

// firstOf returns the first item that fits the earliest of the wishes.
func firstOf[T any](items []T, wishes ...func(T) bool) (none T, ok bool) {
	for _, fits := range wishes {
		if i := slices.IndexFunc(items, fits); i >= 0 {
			return items[i], true
		}
	}
	return none, false
}

// status finds the counterpart of a status by name, then by category.
func (t transfer) status(old Status) Status {
	st, _ := firstOf(t.statuses,
		func(st Status) bool { return strings.EqualFold(st.Name, old.Name) },
		func(st Status) bool { return st.Category == old.Category },
		func(st Status) bool { return st.Category != "done" })
	return st
}

// issueType finds the counterpart of a type by name, then by level. A level
// that does not fit falls back to standard, which every project has.
func (t transfer) issueType(old IssueType, unfit string) IssueType {
	found, _ := firstOf(t.types,
		func(it IssueType) bool { return it.Level != unfit && strings.EqualFold(it.Name, old.Name) },
		func(it IssueType) bool { return it.Level != unfit && it.Level == old.Level },
		func(it IssueType) bool { return it.Level == "standard" })
	return found
}

// TransferIssue moves an issue with its subtasks to another project of the
// workspace. Its old key keeps working.
func (s *Service) TransferIssue(ctx context.Context, a Actor, ref string, in TransferInput) (Issue, error) {
	var is Issue
	if a.outsideConfined() {
		return is, errOutsideScope
	}
	if _, err := doneReason(a, in.DoneReason); err != nil {
		return is, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var from projectAccess
		var err error
		// Also keeps the statuses, types and fields as they are until the end.
		if ref, err = s.lockOrder(ctx, q, a, ref, in.ProjectID); err != nil {
			return err
		}
		if is, from, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
			return err
		}
		to, err := s.project(ctx, q, a, in.ProjectID, canWrite)
		if err != nil {
			return err
		}
		if to.Project.ID == from.Project.ID {
			return invalid("The issue is already in this project")
		}
		if to.Project.WorkspaceID != from.Project.WorkspaceID {
			return invalid("Both projects must be in the same workspace")
		}
		if to.Project.Visibility == "public" && from.Project.Visibility != "public" {
			// Like making a project public, this shows everybody what was written for a few.
			if err := a.Person(); err != nil {
				return err
			}
		}
		t := transfer{from: from.Project, to: to.Project, reason: in.DoneReason}
		if err := q.Select(ctx, &t.statuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank`, t.to.ID); err != nil {
			return err
		}
		if err := q.Select(ctx, &t.types, `SELECT * FROM issue_types WHERE project_id = ? ORDER BY rank`, t.to.ID); err != nil {
			return err
		}
		if t.fields, err = projectFields(ctx, q, t.to.ID); err != nil {
			return err
		}
		if t.people, err = s.audience(ctx, q, t.to.WorkspaceID, t.to.ID); err != nil {
			return err
		}

		status, kind, err := issueWorkflow(ctx, q, is)
		if err != nil {
			return err
		}
		subtasks, err := transferable(ctx, q, is.ID, kind.Level)
		if err != nil {
			return err
		}
		status, kind = t.status(status), t.issueType(kind, "subtask")
		if id := deref(in.StatusID); id != "" {
			var ok bool
			if status, ok = firstOf(t.statuses, func(st Status) bool { return st.ID == id }); !ok {
				return invalid("The status is not in this project")
			}
			if status.Category == "backlog" {
				t.waiting = &status
			}
		}
		if id := deref(in.TypeID); id != "" {
			var ok bool
			if kind, ok = firstOf(t.types, func(it IssueType) bool { return it.ID == id }); !ok {
				return invalid("The issue type is not in this project")
			}
			if kind.Level == "subtask" {
				return invalid("A subtask needs a parent")
			}
		}
		is.ParentID = nil
		if err := s.relocate(ctx, q, a, t, is, status, kind); err != nil {
			return err
		}
		for _, id := range subtasks {
			if err := q.Lock(ctx, "issues", id); err != nil {
				return err
			}
			sub, err := loadIssue(ctx, q, id)
			if err != nil {
				return err
			}
			if err := sub.heldBack(ctx, q, a); err != nil {
				return err
			}
			status, kind, err := issueWorkflow(ctx, q, sub)
			if err != nil {
				return err
			}
			if err := s.relocate(ctx, q, a, t, sub, t.status(status), t.issueType(kind, "epic")); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE spaces SET vouched = TRUE WHERE project_id = ? AND NOT vouched
			AND EXISTS (SELECT 1 FROM spaces f WHERE f.project_id = ? AND f.vouched)`, t.to.ID, t.from.ID); err != nil {
			return err
		}
		// People looking at the old project learn that the issue left.
		if err := s.announce(ctx, q, a, issueEvent(t.from, is.ID, "issue.moved")); err != nil {
			return err
		}
		is, err = s.shownIssue(ctx, q, a, is.ID)
		return err
	})
	return is, err
}

func issueWorkflow(ctx context.Context, q *store.Q, is Issue) (st Status, it IssueType, err error) {
	if err = q.Get(ctx, &st, `SELECT * FROM statuses WHERE id = ?`, is.StatusID); err != nil {
		return st, it, err
	}
	return st, it, q.Get(ctx, &it, `SELECT * FROM issue_types WHERE id = ?`, is.TypeID)
}

// transferable returns the subtasks that move along with an issue, also those
// in the trash. Other children would lose their parent, so they prevent the
// transfer.
func transferable(ctx context.Context, q *store.Q, id, level string) ([]string, error) {
	var children []struct {
		ID        string `db:"id"`
		Level     string `db:"level"`
		DeletedAt *int64 `db:"deleted_at"`
	}
	if err := q.Select(ctx, &children, `SELECT i.id, t.level, i.deleted_at FROM issues i JOIN issue_types t ON t.id = i.type_id
		WHERE i.parent_id = ? ORDER BY i.rank, i.id`, id); err != nil {
		return nil, err
	}
	var subtasks []string
	for _, c := range children {
		switch {
		case c.DeletedAt == nil && (level == "epic" || c.Level != "subtask"):
			return nil, fail(409, "in_use", "Other issues are below this one. Move them out first")
		case c.Level == "subtask":
			subtasks = append(subtasks, c.ID)
		default:
			if err := q.Exec(ctx, `UPDATE issues SET parent_id = NULL WHERE id = ?`, c.ID); err != nil {
				return nil, err
			}
		}
	}
	return subtasks, nil
}

// relocate stores one issue in its new project. is.ParentID is already the
// parent it will have there.
func (s *Service) relocate(ctx context.Context, q *store.Q, a Actor, t transfer, is Issue, status Status, kind IssueType) error {
	before, err := loadIssue(ctx, q, is.ID)
	if err != nil {
		return err
	}
	if err := mayBegin(ctx, q, a, before, status.Category); err != nil {
		return err
	}
	oldStatus, oldType, err := issueWorkflow(ctx, q, before)
	if err != nil {
		return err
	}
	// The rules before done of the project that it leaves go on for keys. See typesOf.
	var held *string
	if a.KeyID != "" {
		held = &before.TypeID
	}
	if err := q.Insert(ctx, "issue_keys", "project_id, number, issue_id, type_id", t.from.ID, is.Number, is.ID, held); err != nil {
		return err
	}
	if err := q.Get(ctx, &is.Number, `UPDATE projects SET next_issue_number = next_issue_number + 1 WHERE id = ? RETURNING next_issue_number - 1`, t.to.ID); err != nil {
		return err
	}
	if is.Rank, err = nextRank(ctx, q, "issues", "project_id = ?", t.to.ID); err != nil {
		return err
	}
	if is.AssigneeID != nil && !t.people[*is.AssigneeID] {
		is.AssigneeID = nil
	}
	if err := t.moveFields(ctx, q, is.ID); err != nil {
		return err
	}
	is.ProjectID, is.TypeID, is.SprintID, is.UpdatedAt = t.to.ID, kind.ID, nil, store.Now()
	if err := s.enterStatus(ctx, q, a, &is, before.StatusID, status.Category); err != nil {
		return err
	}
	gaps, err := issueGaps(ctx, q, &is)
	if err != nil {
		return err
	}
	// What is in the trash is only marked, like everything that is restored.
	if len(gaps) > 0 && is.DeletedAt == nil {
		agent, err := isAgent(ctx, q, is.AssigneeID)
		if err != nil {
			return err
		}
		if status.Category != "backlog" && t.waiting != nil {
			status = *t.waiting
			if gaps, err = sendBack(ctx, q, &is, status.ID); err != nil {
				return err
			}
		}
		if agent || status.Category != "backlog" {
			return unmet(gaps, before.Key)
		}
	}
	if is.DeletedAt == nil {
		r, err := newRuleBook(q, false).issues(ctx, is.TypeID)
		if err != nil {
			return err
		}
		if dates, err := r.needsDates(ctx, q, a, &is, status.Category, before.ResolvedAt != nil); err != nil {
			return err
		} else if len(dates) > 0 {
			return unmet(gaps.with(dates), before.Key)
		}
	}
	is.StatusID = status.ID
	// A status that means the same as before is no move.
	was := before
	if category, err := statusCategory(ctx, q, before.StatusID); err != nil {
		return err
	} else if category == status.Category {
		was.StatusID = is.StatusID
	}
	if err := planHolds(ctx, q, a, &was, is); err != nil {
		return err
	}
	if is.AssigneeID == nil || (before.ResolvedAt == nil && is.ResolvedAt != nil) {
		if err := before.goesOn(ctx, q, a); err != nil {
			return err
		}
	}
	var why []Event
	if is.DeletedAt == nil && before.ResolvedAt == nil && is.ResolvedAt != nil {
		if why, err = s.meetDone(ctx, q, a, t.to, before, is, t.reason, before.Key); err != nil {
			return err
		}
	} else if before.ResolvedAt != nil {
		if lacks, err := finishedGaps(ctx, q, a, t.to, before, is); err != nil {
			return err
		} else if len(lacks) > 0 {
			return errDoneUnmet(lacks, before.Key)
		}
	}
	if err := q.Exec(ctx, `UPDATE issues SET project_id = ?, number = ?, type_id = ?, parent_id = ?, status_id = ?, sprint_id = NULL, assignee_id = ?,
		start_date = ?, rank = ?, resolved_at = ?, standard_missing = ?, updated_at = ? WHERE id = ?`,
		is.ProjectID, is.Number, is.TypeID, is.ParentID, is.StatusID, is.AssigneeID, is.StartDate, is.Rank, is.ResolvedAt, gaps, is.UpdatedAt, is.ID); err != nil {
		return err
	}
	// GitHub has the say only in the project that follows it, and catches up there.
	if err := lookAtGitHub(ctx, q, is.ID); err != nil {
		return err
	}
	left, err := changeReleases(ctx, q, t.to, []string{is.ID}, func() error {
		return q.Exec(ctx, `DELETE FROM issue_releases WHERE issue_id = ?`, is.ID)
	})
	if err != nil {
		return err
	}
	if err := clearAgentReviewWake(ctx, q, is.ID); err != nil {
		return err
	}
	// The history and the search entries follow the issue. Otherwise they would
	// be shown to, and deleted with, the old project.
	for _, table := range []string{"events", "search_documents", "agent_conversations"} {
		if err := q.Exec(ctx, "UPDATE "+table+" SET project_id = ? WHERE issue_id = ?", t.to.ID, is.ID); err != nil {
			return err
		}
	}

	// Status and type have new IDs. Only one that means something else is a change.
	if oldStatus.Category == status.Category && oldStatus.WaitsForPerson == status.WaitsForPerson {
		before.StatusID = is.StatusID
	}
	if strings.EqualFold(oldType.Name, kind.Name) {
		before.TypeID = is.TypeID
	}
	events := []Event{issueEvent(t.to, is.ID, "issue.updated").changed("project_id", &t.from.ID, &t.to.ID)}
	for _, e := range left {
		e.Quiet = false
		events = append(events, e)
	}
	events = append(append(events, issueChanges(t.to, before, is)...), why...)
	if err := s.record(ctx, q, a, events...); err != nil {
		return err
	}
	if is.AssigneeID == nil {
		if err := s.setAgentState(ctx, q, a, &is, ""); err != nil {
			return err
		}
		if err := s.moveIssueJobs(ctx, q, a, t.to, is); err != nil {
			return err
		}
		if (before.ResolvedAt == nil) != (is.ResolvedAt == nil) {
			return s.refreshBlockedJobs(ctx, q, is.ID)
		}
		return nil
	}
	if err := s.agentWorked(ctx, q, a, &is); err != nil {
		return err
	}
	if err := followRun(ctx, q, a, is); err != nil {
		return err
	}
	if err := s.moveIssueJobs(ctx, q, a, t.to, is); err != nil {
		return err
	}
	if (before.ResolvedAt == nil) != (is.ResolvedAt == nil) {
		return s.refreshBlockedJobs(ctx, q, is.ID)
	}
	return nil
}

// moveFields keeps custom field values that have a field of the same name and
// type in the new project, and drops the others.
func (t transfer) moveFields(ctx context.Context, q *store.Q, issueID string) error {
	var values []struct {
		Name  string `db:"name"`
		Type  string `db:"type"`
		Value string `db:"value"`
	}
	if err := q.Select(ctx, &values, `SELECT f.name, f.type, v.value FROM custom_field_values v JOIN custom_fields f ON f.id = v.field_id
		WHERE v.issue_id = ?`, issueID); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM custom_field_values WHERE issue_id = ?`, issueID); err != nil {
		return err
	}
	for _, v := range values {
		f, ok := firstOf(t.fields, func(f CustomField) bool { return f.Name == v.Name && f.Type == v.Type })
		if !ok {
			continue
		}
		value := fromJSON[any](v.Value)
		if f.check(value) != nil {
			continue
		}
		if id, _ := value.(string); f.Type == "user" && !t.people[id] {
			continue
		}
		if err := q.Insert(ctx, "custom_field_values", "issue_id, field_id, value", issueID, f.ID, v.Value); err != nil {
			return err
		}
	}
	return nil
}

// Agents

// ApproveAgent lets the assigned agent start. Only its owner may do that.
func (s *Service) ApproveAgent(ctx context.Context, a Actor, ref string) (Issue, error) {
	return s.startAgent(ctx, a, ref, func(q *store.Q, is Issue) error {
		if is.AssigneeID == nil || deref(is.AgentState) != "needs_approval" {
			return fail(409, "wrong_state", "This issue is not waiting for approval")
		}
		var owner string
		if err := q.Get(ctx, &owner, `SELECT COALESCE(owner_id, '') FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
			return err
		}
		if owner != a.UserID {
			return errForbidden
		}
		return nil
	})
}

// ResendAgent asks the assigned agent again, when it did not start, fell silent or was
// stopped.
func (s *Service) ResendAgent(ctx context.Context, a Actor, ref string) (Issue, error) {
	return s.startAgent(ctx, a, ref, func(q *store.Q, is Issue) error {
		if is.AssigneeID == nil || !oneOf(deref(is.AgentState), agentQueued, agentNotStarted, agentQuiet, agentStopped) {
			return fail(409, "wrong_state", "No agent is waiting to start, quiet or stopped on this issue")
		}
		return is.goesOn(ctx, q, a)
	})
}

func (s *Service) startAgent(ctx context.Context, a Actor, ref string, check func(q *store.Q, is Issue) error) (Issue, error) {
	var is Issue
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if is, acc, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
			return err
		}
		if err := check(q, is); err != nil {
			return err
		}
		if paused, err := isPaused(ctx, q, *is.AssigneeID); err != nil {
			return err
		} else if paused {
			return errStillPaused
		}
		if gaps, err := issueGaps(ctx, q, &is); err != nil {
			return err
		} else if len(gaps) > 0 {
			return unmet(gaps, "")
		}
		// A request that is still being retried would start the same work twice.
		if err := dropWakes(ctx, q, is.ID); err != nil {
			return err
		}
		if err := s.queueAgent(ctx, q, a, acc.Project, &is, oneOf(deref(is.AgentState), agentQuiet, agentStopped)); err != nil {
			return err
		}
		if err := s.agentWorked(ctx, q, a, &is); err != nil {
			return err
		}
		if err := s.handleEarlierHandoverAfterStart(ctx, q, acc.Project, is); err != nil {
			return err
		}
		is, err = s.shownIssue(ctx, q, a, is.ID)
		return err
	})
	return is, err
}

// checkOutsideNote refuses a note of a time entry that would not be marked.
func checkOutsideNote(ctx context.Context, q *store.Q, a Actor, issueID, note string) error {
	if note == "" {
		return nil
	}
	unmarked, err := writesUnmarked(ctx, q, a, issueID)
	if err == nil && unmarked {
		err = errOutsideAttach
	}
	return err
}

// checkOutsideEdit lets a confined job change only a comment that is shown as text from
// outside already, unless it stands on an issue from outside. A comment does not take on the
// mark of whoever changes it.
func checkOutsideEdit(ctx context.Context, q *store.Q, a Actor, cm Comment) error {
	if !a.outsideConfined() {
		return nil
	}
	if cm.IssueID != nil {
		if unmarked, err := writesUnmarked(ctx, q, a, *cm.IssueID); err != nil || !unmarked {
			return err
		}
	}
	marked, err := jobsWithOutsideText(ctx, q, []string{deref(cm.JobID)})
	if err == nil && !marked[deref(cm.JobID)] {
		err = errOutsideComment
	}
	return err
}

// checkOutsideAttach refuses files of a confined job where their words would be trusted.
func checkOutsideAttach(ctx context.Context, q *store.Q, a Actor, c container) error {
	switch {
	case !a.outsideConfined():
		return nil
	case c.IssueID == nil:
		return errOutsideAttach
	}
	unmarked, err := writesUnmarked(ctx, q, a, *c.IssueID)
	if err == nil && unmarked {
		err = errOutsideAttach
	}
	return err
}
