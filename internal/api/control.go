package api

import (
	"cmp"
	"context"
	"net/http"

	"github.com/emresimseeek/kura/internal/service"
)

// Control over agents, the report, undo and many issues in one call.

func registerControl(r *router) {
	action(r, "POST", "/workspaces/{id}/visit", "Note a visit", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.Visit(ctx, a, in.ID)
	})
	route(r, "GET", "/workspaces/{id}/report", "Report what happened", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.ReportQuery
	}) (service.Report, error) {
		return r.s.Report(ctx, a, in.ID, in.ReportQuery)
	})

	type words struct {
		Text string `json:"text,omitempty" doc:"In Markdown. It becomes a comment"`
	}
	route(r, "POST", "/questions/{id}/approve", "Approve a plan", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body *words
	}) (service.Question, error) {
		return r.s.ApprovePlan(ctx, a, in.ID, cmp.Or(in.Body, &words{}).Text)
	})
	route(r, "POST", "/questions/{id}/send-back", "Send a plan back", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Text string `json:"text" doc:"What to change, in Markdown. It becomes a comment"`
		}
	}) (service.Question, error) {
		return r.s.SendBackPlan(ctx, a, in.ID, in.Body.Text)
	})
	route(r, "POST", "/questions/{id}/agent-plan", "Decide on a plan as an agent strictly above", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Decision string `json:"decision" enum:"approve,send_back,pass_on"`
			Note     string `json:"note,omitempty" doc:"Optional for approve; required for send_back and pass_on"`
			ToUserID string `json:"to_user_id,omitempty" doc:"ID of a human project member who can write when passing on"`
		}
	}) (service.Question, error) {
		if a.UserID == "" {
			return service.Question{}, &service.Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "Sign in first"}
		}
		return r.s.DecidePlanByIDAsAgent(ctx, a, in.ID, in.Body.Decision, in.Body.Note, in.Body.ToUserID)
	})

	route(r, "POST", "/issues/{issue}/agent/stop", "Stop an agent on an issue", func(ctx context.Context, a service.Actor, in *IssuePath) (service.Issue, error) {
		return r.s.StopAgent(ctx, a, in.Issue)
	})
	route(r, "POST", "/agents/{id}/pause", "Stop all work of an agent", func(ctx context.Context, a service.Actor, in *IDPath) (service.AgentPause, error) {
		return r.s.PauseAgent(ctx, a, in.ID)
	})
	route(r, "POST", "/agents/{id}/resume", "Let an agent work again", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			StartIssues bool `json:"start_issues,omitempty" doc:"Also starts it again on the issues on which it is stopped"`
		}
	}) (service.AgentPause, error) {
		return r.s.ResumeAgent(ctx, a, in.ID, in.Body.StartIssues)
	})

	route(r, "GET", "/issues/{issue}/runs", "List the runs of agents on an issue", func(ctx context.Context, a service.Actor, in *IssuePath) ([]service.AgentRun, error) {
		return r.s.Runs(ctx, a, in.Issue)
	})
	route(r, "PATCH", "/issues/{issue}/run", "Update the present run", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.RunInput
	}) (service.AgentRun, error) {
		return r.s.UpdateRun(ctx, a, in.Issue, in.Body)
	})

	route(r, "POST", "/projects/{id}/issues/plan", "Create many issues", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.IssuePlanInput
	}) (service.IssuePlan, error) {
		return r.s.CreateIssuePlan(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/undo", "Take changes back", func(ctx context.Context, a service.Actor, in *struct{ Body service.UndoInput }) (service.Undone, error) {
		return r.s.Undo(ctx, a, in.Body)
	})
}
