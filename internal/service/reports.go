package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	settingReportsProjectID = "reports_project_id"
	settingReportsSetBy     = "reports_set_by"

	maxReportsPerDay = 20
	reportDayWindow  = 24 * time.Hour
	maxListedReports = 200
)

var errReportsDisabled = fail(http.StatusNotFound, "reports_disabled", "Reporting to Kura is not enabled")

// UserReport is a report as seen by its sender (or the sender's owner).
// It never exposes the receiving project, its key, or the issue created there.
type UserReport struct {
	Number       int64  `db:"number" json:"number" doc:"Sequence number for the sender's account"`
	Code         string `db:"-" json:"code" doc:"Display code such as R-14"`
	Kind         string `db:"kind" json:"kind" enum:"missing,broken"`
	Title        string `db:"title" json:"title"`
	State        string `db:"-" json:"state" enum:"received,in_progress,released,declined,done"`
	Reason       string `db:"-" json:"reason" doc:"Reason when declined; empty otherwise"`
	Version      string `db:"-" json:"version" doc:"Release version when released; empty otherwise"`
	OpenQuestion string `db:"-" json:"open_question" doc:"Open question for the sender; empty when none"`
	CreatedAt    int64  `db:"created_at" json:"created_at"`
	UpdatedAt    int64  `db:"updated_at" json:"updated_at"`
}

// IssueReport is who sent a report and when, shown only to non-confined readers
// of the receiving project.
type IssueReport struct {
	SenderID   *string `db:"sender_id" json:"sender_id"`
	SenderName string  `db:"sender_name" json:"sender_name"`
	Kind       string  `db:"kind" json:"kind" enum:"missing,broken"`
	CreatedAt  int64   `db:"created_at" json:"created_at"`
}

func issueReport(ctx context.Context, q *store.Q, issueID string) (*IssueReport, error) {
	var row struct {
		IssueReport
		SenderKind string `db:"sender_kind"`
		OwnerName  string `db:"owner_name"`
	}
	err := q.Get(ctx, &row, `SELECT r.sender_id, COALESCE(u.name, '') AS sender_name,
		COALESCE(u.kind, '') AS sender_kind, COALESCE(o.name, '') AS owner_name,
		r.kind, r.created_at
		FROM reports r
		LEFT JOIN users u ON u.id = r.sender_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON o.id = COALESCE(u.owner_id, m.owner_id, r.owner_id)
		WHERE r.issue_id = ?`, issueID)
	if store.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := row.IssueReport
	if row.SenderKind == "agent" && row.OwnerName != "" && out.SenderName != "" {
		out.SenderName = out.SenderName + " · " + row.OwnerName
	}
	return &out, nil
}

// ReportInput is the payload for creating a report.
type ReportInput struct {
	Kind        string `json:"kind" enum:"missing,broken"`
	Title       string `json:"title"`
	Body        string `json:"body,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type reportTarget struct {
	ProjectID string
	Project   Project
	SetByUser User
	AgentID   string
	Enabled   bool
	Reason    string
}

func (s *Service) reportTarget(ctx context.Context, q *store.Q) (reportTarget, error) {
	projectID, err := setting(ctx, q, settingReportsProjectID, "")
	if err != nil {
		return reportTarget{}, err
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return reportTarget{}, nil
	}
	out := reportTarget{ProjectID: projectID}
	err = q.Get(ctx, &out.Project, `SELECT * FROM projects WHERE id = ?`, projectID)
	if store.NotFound(err) {
		out.Reason = "The receiving project was deleted"
		return out, nil
	}
	if err != nil {
		return reportTarget{}, err
	}
	if out.Project.ArchivedAt != nil {
		out.Reason = "The receiving project is archived"
		return out, nil
	}
	setBy, err := setting(ctx, q, settingReportsSetBy, "")
	if err != nil {
		return reportTarget{}, err
	}
	setBy = strings.TrimSpace(setBy)
	if setBy == "" {
		out.Reason = "The person who chose the receiving project left or was disabled"
		return out, nil
	}
	err = q.Get(ctx, &out.SetByUser, `SELECT * FROM users WHERE id = ?`, setBy)
	if store.NotFound(err) || (err == nil && (out.SetByUser.Kind != "human" || out.SetByUser.DisabledAt != nil)) {
		out.Reason = "The person who chose the receiving project left or was disabled"
		return out, nil
	}
	if err != nil {
		return reportTarget{}, err
	}
	lvl, err := actorProjectLevel(ctx, q, setBy, out.Project.ID)
	if err != nil {
		return reportTarget{}, err
	}
	if lvl < canWrite {
		out.Reason = "The person who chose the receiving project no longer has write access to it"
		return out, nil
	}
	err = q.Get(ctx, &out.AgentID, `SELECT n.agent_id
		FROM team_nodes n
		JOIN users u ON u.id = n.agent_id
		LEFT JOIN users m ON m.id = u.program_of
		WHERE n.project_id = ? AND n.parent_id IS NULL AND n.team_of = ?
			AND COALESCE(u.owner_id, m.owner_id) = ?
			AND u.kind = 'agent' AND u.disabled_at IS NULL
		ORDER BY n.position, n.id
		LIMIT 1`, out.Project.ID, setBy, setBy)
	if err != nil && !store.NotFound(err) {
		return reportTarget{}, err
	}
	out.Enabled = true
	return out, nil
}

// ReportsEnabled reports whether the instance currently accepts reports.
func (s *Service) ReportsEnabled(ctx context.Context) bool {
	target, err := s.reportTarget(ctx, s.DB.Q())
	return err == nil && target.Enabled
}

func isReportIssue(ctx context.Context, q *store.Q, issueID string) (bool, error) {
	var ok bool
	err := q.Get(ctx, &ok, `SELECT EXISTS (SELECT 1 FROM reports WHERE issue_id = ?)`, issueID)
	return ok, err
}

func reportOwnerID(ctx context.Context, q *store.Q, a Actor) (string, error) {
	if a.Kind == "human" {
		return a.UserID, nil
	}
	mainID, err := mainAgent(ctx, q, a.UserID)
	if err != nil {
		return "", err
	}
	return agentOwner(ctx, q, mainID)
}

func reportStatusAndType(ctx context.Context, q *store.Q, projectID, kind string) (statusID, typeID string, err error) {
	err = q.Get(ctx, &statusID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'todo' ORDER BY rank, id LIMIT 1`, projectID)
	if store.NotFound(err) {
		statusID, err = openStatus(ctx, q, projectID)
	}
	if err != nil {
		return "", "", err
	}
	if kind == "broken" {
		err = q.Get(ctx, &typeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard'
			ORDER BY CASE WHEN LOWER(name) = 'bug' THEN 0 ELSE 1 END, rank, id LIMIT 1`, projectID)
	} else {
		err = q.Get(ctx, &typeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard'
			ORDER BY CASE WHEN LOWER(name) = 'story' THEN 0 WHEN LOWER(name) = 'task' THEN 1 ELSE 2 END, rank, id LIMIT 1`, projectID)
	}
	return statusID, typeID, err
}

// CreateReport turns a report from any signed-in person or agent into an issue
// in the instance's receiving project without exposing that project to the sender.
func (s *Service) CreateReport(ctx context.Context, a Actor, in ReportInput) (UserReport, error) {
	if a.UserID == "" {
		return UserReport{}, errSignIn
	}
	if a.outsideConfined() {
		return UserReport{}, errOutsideScope
	}
	if !a.allows(ScopeWrite) {
		return UserReport{}, fail(http.StatusForbidden, "forbidden", "This API key may not write")
	}
	if !oneOf(in.Kind, "missing", "broken") {
		return UserReport{}, invalid("kind must be missing or broken")
	}
	cleanTitle, err := issueTitle(in.Title)
	if err != nil {
		return UserReport{}, err
	}
	cleanBody, err := body(in.Body)
	if err != nil {
		return UserReport{}, err
	}
	var out UserReport
	issueCtx := withoutAction(withoutSubject(ctx))
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		target, err := s.reportTarget(ctx, q)
		if err != nil {
			return err
		}
		if !target.Enabled {
			return errReportsDisabled
		}
		ownerID, err := reportOwnerID(ctx, q, a)
		if err != nil {
			return err
		}
		if ownerID == "" {
			return errForbidden
		}
		wsID := firstNonEmpty(strings.TrimSpace(in.WorkspaceID), a.WorkspaceID)
		if wsID != "" {
			if _, err := s.membership(ctx, q, a, wsID); err != nil {
				return err
			}
		}
		// Lock the sender owner's row to serialize both the 24-hour quota and R-number allocation.
		if err := q.Lock(ctx, "users", ownerID); err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		since := now - reportDayWindow.Milliseconds()
		var recent []int64
		if err := q.Select(ctx, &recent, `SELECT created_at FROM reports WHERE owner_id = ? AND created_at > ? ORDER BY created_at ASC`, ownerID, since); err != nil {
			return err
		}
		if len(recent) >= maxReportsPerDay {
			nextAt := time.UnixMilli(recent[0] + reportDayWindow.Milliseconds()).UTC().Format(time.RFC3339)
			return fail(http.StatusTooManyRequests, "rate_limited",
				fmt.Sprintf("You have sent %d reports in the last 24 hours. Try again after %s", maxReportsPerDay, nextAt))
		}
		var lastNumber int64
		if err := q.Get(ctx, &lastNumber, `SELECT COALESCE(MAX(number), 0) FROM reports WHERE owner_id = ?`, ownerID); err != nil {
			return err
		}
		number := lastNumber + 1
		p := target.Project
		if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		statusID, typeID, err := reportStatusAndType(ctx, q, p.ID, in.Kind)
		if err != nil {
			return err
		}
		setter := Actor{
			UserID:  target.SetByUser.ID,
			Name:    target.SetByUser.Name,
			Kind:    "human",
			IsAdmin: target.SetByUser.IsAdmin,
			Via:     "web",
			Zone:    target.SetByUser.TimeZone,
		}
		is := Issue{
			ID:             store.NewID(),
			ProjectID:      p.ID,
			TypeID:         typeID,
			StatusID:       statusID,
			Title:          cleanTitle,
			Description:    cleanBody,
			Priority:       "none",
			ReporterID:     &target.SetByUser.ID,
			AssigneeID:     optional(target.AgentID),
			FromOutsideJob: true,
		}
		if err := insertIssue(issueCtx, q, setter, p, &is); err != nil {
			return err
		}
		if err := indexIssue(issueCtx, q, p, is); err != nil {
			return err
		}
		for _, uid := range []*string{is.ReporterID, is.AssigneeID} {
			if uid != nil {
				if err := s.watch(issueCtx, q, *uid, &is.ID, nil); err != nil {
					return err
				}
			}
		}
		events := createdEvents(p, is)
		if is.AssigneeID != nil {
			events = append(events, issueEvent(p, is.ID, "issue.updated").changed("assignee_id", nil, is.AssigneeID))
		}
		if err := s.record(issueCtx, q, setter, events...); err != nil {
			return err
		}
		if is.AssigneeID != nil {
			if err := s.assignAgent(issueCtx, q, setter, p, &is); err != nil {
				return err
			}
		}
		if err := q.Insert(ctx, "reports", "id, sender_id, owner_id, workspace_id, issue_id, number, kind, title, created_at, updated_at",
			store.NewID(), optional(a.UserID), optional(ownerID), optional(wsID), is.ID, number, in.Kind, cleanTitle, now, now); err != nil {
			return err
		}
		out = UserReport{
			Number:    number,
			Code:      fmt.Sprintf("R-%d", number),
			Kind:      in.Kind,
			Title:     cleanTitle,
			State:     "received",
			CreatedAt: now,
			UpdatedAt: now,
		}
		return nil
	})
	return out, err
}

// ListReports returns the caller owner's own reports, newest first.
// State and release version are read live from the backing issue.
func (s *Service) ListReports(ctx context.Context, a Actor) ([]UserReport, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	q := s.DB.Q()
	ownerID, err := reportOwnerID(ctx, q, a)
	if err != nil {
		return nil, err
	}
	if ownerID == "" {
		return nil, errForbidden
	}
	var rows []struct {
		UserReport
		StatusCategory string `db:"status_category"`
		ReleaseVersion string `db:"release_version"`
	}
	if err := q.Select(ctx, &rows, `SELECT r.number, r.kind, r.title, r.created_at, r.updated_at,
		COALESCE(st.category, '') AS status_category,
		COALESCE((
			SELECT rel.name FROM issue_releases ir
			JOIN releases rel ON rel.id = ir.release_id
			WHERE ir.issue_id = r.issue_id AND ir.kind = 'fixes' AND rel.state = 'released'
			ORDER BY COALESCE(rel.released_at, 0) DESC, rel.id DESC
			LIMIT 1
		), '') AS release_version
		FROM reports r
		LEFT JOIN issues i ON i.id = r.issue_id
		LEFT JOIN statuses st ON st.id = i.status_id
		WHERE r.owner_id = ?
		ORDER BY r.number DESC
		LIMIT ?`, ownerID, maxListedReports); err != nil {
		return nil, err
	}
	out := make([]UserReport, len(rows))
	for i, row := range rows {
		r := row.UserReport
		r.Code = fmt.Sprintf("R-%d", r.Number)
		r.State = "received"
		switch {
		case row.ReleaseVersion != "":
			r.State = "released"
			r.Version = row.ReleaseVersion
		case row.StatusCategory == "done":
			r.State = "done"
		case row.StatusCategory == "in_progress":
			r.State = "in_progress"
		}
		out[i] = r
	}
	return orEmpty(out), nil
}
