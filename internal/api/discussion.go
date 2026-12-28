package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/klauspost/compress/gzhttp"

	"github.com/emresimseeek/kura/internal/service"
)

type commentBody struct {
	Body     string `json:"body"`
	ParentID string `json:"parent_id,omitempty"`
}

// HistoryQuery pages through a history. Before is the ID of the last event received.
type HistoryQuery struct {
	Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Before string `query:"before"`
}

func registerDiscussion(r *router) {
	registerComments(r)
	registerFiles(r)
	registerUploads(r)
	registerLabels(r)
	registerIssueActions(r)
	registerTime(r)
}

func registerComments(r *router) {
	route(r, "GET", "/issues/{issue}/comments", "List issue comments", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		service.CommentFilter
	}) ([]service.Comment, error) {
		return r.s.CommentsFiltered(ctx, a, in.Issue, "", in.CommentFilter)
	})
	route(r, "GET", "/pages/{id}/comments", "List page comments", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.CommentFilter
	}) ([]service.Comment, error) {
		return r.s.CommentsFiltered(ctx, a, "", in.ID, in.CommentFilter)
	})
	route(r, "POST", "/issues/{issue}/comments", "Comment on an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body commentBody
	}) (service.Comment, error) {
		return r.s.AddComment(ctx, a, in.Issue, "", in.Body.Body, in.Body.ParentID)
	})
	route(r, "POST", "/pages/{id}/comments", "Comment on a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body commentBody
	}) (service.Comment, error) {
		return r.s.AddComment(ctx, a, "", in.ID, in.Body.Body, in.Body.ParentID)
	})
	route(r, "PATCH", "/comments/{id}", "Update a comment", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.CommentInput
	}) (service.Comment, error) {
		return r.s.UpdateComment(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/comments/{id}", "Delete a comment", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteComment(ctx, a, in.ID)
	})

	route(r, "GET", "/issues/{issue}/history", "Get issue history", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		HistoryQuery
	}) ([]service.Event, error) {
		return r.s.History(ctx, a, in.Issue, "", in.Before, in.Limit)
	})
	route(r, "GET", "/pages/{id}/history", "Get page history", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		HistoryQuery
	}) ([]service.Event, error) {
		return r.s.History(ctx, a, "", in.ID, in.Before, in.Limit)
	})

	action(r, "PUT", "/issues/{issue}/watch", "Watch an issue", func(ctx context.Context, a service.Actor, in *IssuePath) error {
		return r.s.SetWatching(ctx, a, in.Issue, "", true)
	})
	action(r, "DELETE", "/issues/{issue}/watch", "Stop watching an issue", func(ctx context.Context, a service.Actor, in *IssuePath) error {
		return r.s.SetWatching(ctx, a, in.Issue, "", false)
	})
	action(r, "PUT", "/pages/{id}/watch", "Watch a page", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.SetWatching(ctx, a, "", in.ID, true)
	})
	action(r, "DELETE", "/pages/{id}/watch", "Stop watching a page", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.SetWatching(ctx, a, "", in.ID, false)
	})
}

// Files

func registerFiles(r *router) {
	raw(r, "POST", "/issues/{issue}/files", "Attach a file to an issue", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		return upload(w, req, func(name string, content io.Reader) (service.File, error) {
			return r.s.AddFile(req.Context(), a, req.PathValue("issue"), "", name, content)
		})
	})
	raw(r, "POST", "/pages/{id}/files", "Attach a file to a page", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		return upload(w, req, func(name string, content io.Reader) (service.File, error) {
			return r.s.AddFile(req.Context(), a, "", req.PathValue("id"), name, content)
		})
	})
	raw(r, "POST", "/workspaces/{id}/files", "Upload a file for a new text", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		return upload(w, req, func(name string, content io.Reader) (service.File, error) {
			return r.s.AddWorkspaceFile(req.Context(), a, req.PathValue("id"), name, content)
		})
	})
	raw(r, "POST", "/me/avatar", "Set my avatar", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		return upload(w, req, func(name string, content io.Reader) (service.Account, error) {
			return r.s.SetAvatar(req.Context(), a, name, content)
		})
	})
	raw(r, "GET", "/files/{id}", "Download a file", r.download)
	action(r, "DELETE", "/files/{id}", "Delete a file", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteFile(ctx, a, in.ID)
	})
}

// sender remembers why reading the request failed. That is not the server's
// fault, unlike other errors while a file is saved.
type sender struct {
	io.Reader
	err error
}

func (s *sender) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

func badUpload(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &service.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "The file is too large"}
	}
	return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "Send one file in the multipart field \"file\""}
}

// upload streams the multipart field "file" to save and answers with its result.
func upload[Out any](w http.ResponseWriter, req *http.Request, save func(name string, content io.Reader) (Out, error)) error {
	form, err := req.MultipartReader()
	if err != nil {
		return badUpload(err)
	}
	for {
		part, err := form.NextPart()
		if err != nil {
			return badUpload(err)
		}
		if part.FormName() != "file" {
			continue
		}
		from := &sender{Reader: part}
		out, err := save(part.FileName(), from)
		if err != nil && from.err != nil {
			return badUpload(from.err)
		}
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
		return nil
	}
}

// download sends a file. Uploads are untrusted, so only images are shown and
// everything else is saved, with a policy that lets nothing run either way.
func (r *router) download(w http.ResponseWriter, req *http.Request, a service.Actor) error {
	f, content, err := r.s.OpenFile(req.Context(), a, req.PathValue("id"))
	if err != nil {
		return err
	}
	defer content.Close()
	serveFile(w, req, f, content, false)
	return nil
}

func serveFile(w http.ResponseWriter, req *http.Request, f service.File, content io.ReadSeeker, oneUse bool) {
	kind, disposition := "application/octet-stream", "attachment"
	if f.Inline() {
		kind = f.MimeType
		if !oneUse && req.URL.Query().Get("download") != "1" {
			disposition = "inline"
		}
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("ETag", `"`+f.SHA256+`"`)
	// Compression would drop the length and the support for ranges.
	h.Set(gzhttp.HeaderNoCompression, "1")
	if oneUse {
		h.Set("Cache-Control", "no-store")
		h.Set("Accept-Ranges", "none")
		h.Set("Content-Length", strconv.FormatInt(f.Size, 10))
		h.Set("Last-Modified", time.UnixMilli(f.CreatedAt).UTC().Format(http.TimeFormat))
		if req.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = io.Copy(w, content)
		return
	}
	h.Set("Cache-Control", "private, max-age=300")
	h.Add("Vary", "Cookie")
	http.ServeContent(w, req, "", time.UnixMilli(f.CreatedAt), content)
}

// Labels, links, bulk changes, transfer, agents

func registerLabels(r *router) {
	route(r, "GET", "/workspaces/{id}/labels", "List labels", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Label, error) {
		return r.s.Labels(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/labels", "Create a label", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.LabelInput
	}) (service.Label, error) {
		return r.s.CreateLabel(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/labels/{id}", "Update a label", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.LabelInput
	}) (service.Label, error) {
		return r.s.UpdateLabel(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/labels/{id}", "Delete a label", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteLabel(ctx, a, in.ID)
	})
}

func registerIssueActions(r *router) {
	route(r, "POST", "/issues/{issue}/links", "Link two issues", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body struct {
			Kind   string `json:"kind" enum:"blocks,blocked_by,relates,duplicates,duplicated_by"`
			Target string `json:"target" doc:"An ID or key"`
			Close  bool   `json:"close,omitempty" doc:"Also finishes the duplicate. Only with duplicates and duplicated_by"`
		}
	}) (service.IssueLink, error) {
		if in.Body.Close {
			return r.s.CloseDuplicate(ctx, a, in.Issue, in.Body.Kind, in.Body.Target)
		}
		return r.s.LinkIssue(ctx, a, in.Issue, in.Body.Kind, in.Body.Target)
	})
	route(r, "GET", "/projects/{id}/issue-links", "List the links between the issues of a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectLink, error) {
		return r.s.ProjectLinks(ctx, a, in.ID)
	})
	action(r, "DELETE", "/issue-links/{id}", "Unlink two issues", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.UnlinkIssues(ctx, a, in.ID)
	})
	route(r, "POST", "/issues/bulk", "Change many issues", func(ctx context.Context, a service.Actor, in *struct{ Body service.BulkInput }) (service.BulkResult, error) {
		return r.s.BulkIssues(ctx, a, in.Body)
	})
	route(r, "GET", "/projects/{id}/issues/archive-done", "Count what archive_after_days would archive now", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		AfterDays int64 `query:"after_days" minimum:"1" maximum:"3650" doc:"A value for archive_after_days"`
	}) (service.ArchiveCount, error) {
		return r.s.CountRipe(ctx, a, in.ID, in.AfterDays)
	})
	route(r, "POST", "/projects/{id}/issues/archive-done", "Archive finished issues", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ArchiveDone
	}) (service.BulkResult, error) {
		return r.s.ArchiveDone(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/projects/{id}/issues/move-all", "Move all issues of a status", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.MoveAll
	}) (service.BulkResult, error) {
		return r.s.MoveAll(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/issues/{issue}/transfer", "Transfer an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.TransferInput
	}) (service.Issue, error) {
		return r.s.TransferIssue(ctx, a, in.Issue, in.Body)
	})
	route(r, "POST", "/issues/{issue}/agent/approve", "Approve an agent", func(ctx context.Context, a service.Actor, in *IssuePath) (service.Issue, error) {
		return r.s.ApproveAgent(ctx, a, in.Issue)
	})
	route(r, "POST", "/issues/{issue}/agent/take-back", "Take an issue back from its agent", func(ctx context.Context, a service.Actor, in *IssuePath) (service.Issue, error) {
		return r.s.TakeBackAgent(ctx, a, in.Issue)
	})
	route(r, "POST", "/issues/{issue}/questions", "Ask a question as the agent of an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.QuestionInput
	}) (service.Question, error) {
		return r.s.AskQuestion(ctx, a, in.Issue, in.Body)
	})
	route(r, "POST", "/projects/{id}/questions", "Ask a question to a person without an issue", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.QuestionInput
	}) (service.Question, error) {
		return r.s.AskProjectQuestion(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/questions/{id}", "Get a question", func(ctx context.Context, a service.Actor, in *IDPath) (service.Question, error) {
		return r.s.Question(ctx, a, in.ID)
	})
	route(r, "POST", "/questions/{id}/seen", "Mark a question as seen", func(ctx context.Context, a service.Actor, in *IDPath) (service.Question, error) {
		return r.s.MarkQuestionSeen(ctx, a, in.ID)
	})
	route(r, "POST", "/questions/{id}/answer", "Answer a question or ask back", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Answer  string `json:"answer" doc:"One of the ready answers or any other text, in Markdown"`
			AskBack bool   `json:"ask_back,omitempty" doc:"Append as a follow-up and turn the question back to the other side"`
		}
	}) (service.Question, error) {
		return r.s.AnswerOrAskBack(ctx, a, in.ID, in.Body.Answer, in.Body.AskBack)
	})
	route(r, "POST", "/questions/{id}/agent-answer", "Answer, ask back, or pass on a question as an authorized agent", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Answer   string `json:"answer" doc:"Answer text, follow-up question, or opinion when passing on"`
			ToPerson bool   `json:"to_person,omitempty" doc:"Pass the question on to a person"`
			ToUserID string `json:"to_user_id,omitempty" doc:"ID of a human project member who can write when passing on"`
			AskBack  bool   `json:"ask_back,omitempty" doc:"Append as a follow-up and turn the question back to the other side"`
		}
	}) (service.Question, error) {
		if a.UserID == "" {
			return service.Question{}, &service.Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "Sign in first"}
		}
		return r.s.AnswerOrAskBackAsAgent(ctx, a, "", in.ID, in.Body.Answer, in.Body.ToPerson, in.Body.ToUserID, in.Body.AskBack)
	})
	route(r, "POST", "/questions/{id}/note", "Add news to a question without asking or answering", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Text string `json:"text" doc:"In Markdown. The other side is told; the state of the question stays"`
		}
	}) (service.Question, error) {
		if a.UserID == "" {
			return service.Question{}, &service.Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "Sign in first"}
		}
		return r.s.NoteOnQuestion(ctx, a, in.ID, in.Body.Text)
	})
	route(r, "POST", "/questions/{id}/withdraw", "Take a question back", func(ctx context.Context, a service.Actor, in *IDPath) (service.Question, error) {
		return r.s.WithdrawQuestion(ctx, a, in.ID)
	})
	route(r, "POST", "/issues/{issue}/agent/resend", "Ask an agent again", func(ctx context.Context, a service.Actor, in *IssuePath) (service.Issue, error) {
		return r.s.ResendAgent(ctx, a, in.Issue)
	})
}

// Time tracking

func registerTime(r *router) {
	route(r, "GET", "/issues/{issue}/time", "List time entries", func(ctx context.Context, a service.Actor, in *IssuePath) ([]service.TimeEntry, error) {
		return r.s.TimeEntries(ctx, a, in.Issue)
	})
	route(r, "POST", "/issues/{issue}/time", "Add time", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body struct {
			Note      string `json:"note,omitempty"`
			StartedAt *int64 `json:"started_at,omitempty"`
			Seconds   *int64 `json:"seconds,omitempty"`
			Start     bool   `json:"start,omitempty" doc:"Starts a timer instead"`
		}
	}) (service.TimeEntry, error) {
		if in.Body.Start {
			return r.s.StartTimer(ctx, a, in.Issue, in.Body.Note)
		}
		return r.s.AddTime(ctx, a, in.Issue, service.TimeInput{Note: &in.Body.Note, StartedAt: in.Body.StartedAt, Seconds: in.Body.Seconds})
	})
	route(r, "GET", "/me/timer", "Get my running timer", func(ctx context.Context, a service.Actor, _ *struct{}) (*service.RunningTimer, error) {
		return r.s.Timer(ctx, a)
	})
	route(r, "POST", "/time/{id}/stop", "Stop a timer", func(ctx context.Context, a service.Actor, in *IDPath) (service.TimeEntry, error) {
		return r.s.StopTimer(ctx, a, in.ID)
	})
	route(r, "PATCH", "/time/{id}", "Update a time entry", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.TimeInput
	}) (service.TimeEntry, error) {
		return r.s.UpdateTime(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/time/{id}", "Delete a time entry", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteTime(ctx, a, in.ID)
	})
}
