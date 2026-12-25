package mcp

import (
	"context"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// question is the newest one of a task. What it was asked with is only of use
// while it is open.
type question struct {
	State       string   `json:"state"`
	By          string   `json:"by,omitempty"`
	At          string   `json:"at"`
	Question    string   `json:"question"`
	Explanation string   `json:"explanation,omitempty"`
	Options     []string `json:"options,omitempty"`
	ForPerson   bool     `json:"for_person,omitempty"`
	For         string   `json:"for,omitempty"`
	PassedOnBy  string   `json:"passed_on_by,omitempty"`
	Answer      string   `json:"answer,omitempty"`
	AnsweredBy  string   `json:"answered_by,omitempty"`
	AnsweredAt  string   `json:"answered_at,omitempty"`
}

func (x *question) texts() []*string { return []*string{&x.Question, &x.Explanation, &x.Answer} }

func questionView(people map[string]string, x service.Question) *question {
	v := &question{State: x.State, By: credited(people, x.AskedBy, x.Imported), At: at(x.CreatedAt), Question: x.Body, ForPerson: x.ForPerson, For: credited(people, x.ToUserID, nil), PassedOnBy: credited(people, x.PassedOnBy, nil)}
	switch x.State {
	case "open":
		v.Explanation, v.Options = x.Explanation, x.Options
	case "answered":
		v.Answer, v.AnsweredBy, v.AnsweredAt = deref(x.Answer), credited(people, x.AnsweredBy, x.AnsweredName), atPtr(x.ClosedAt)
	}
	return v
}

// plan is what an agent wants to do on a task, and what people said about it.
type plan struct {
	State      string `json:"state"`
	By         string `json:"by,omitempty"`
	At         string `json:"at,omitempty"`
	Plan       string `json:"plan,omitempty"`
	ForPerson  bool   `json:"for_person,omitempty"`
	For        string `json:"for,omitempty"`
	PassedOnBy string `json:"passed_on_by,omitempty"`
	Answer     string `json:"answer,omitempty"`
	AnsweredBy string `json:"answered_by,omitempty"`
	AnsweredAt string `json:"answered_at,omitempty"`
	Next       string `json:"next,omitempty"`
}

func (x *plan) texts() []*string { return []*string{&x.Plan, &x.Answer} }

const (
	kindPlan   = "plan"
	planNeeded = "needed"
	nextPlan   = "Read what you need, then say what you are going to do with ask_question and plan. Until it is approved, the task cannot go to review or done."
)

// planView shows a plan that waits or that someone decided about.
func planView(people map[string]string, x service.Question) *plan {
	v := &plan{By: credited(people, x.AskedBy, x.Imported), At: at(x.CreatedAt), Plan: x.Body, ForPerson: x.ForPerson, For: credited(people, x.ToUserID, nil), PassedOnBy: credited(people, x.PassedOnBy, nil)}
	if x.State == "open" {
		v.State = "waiting"
		return v
	}
	v.State, v.Answer, v.AnsweredBy, v.AnsweredAt = "sent_back", deref(x.Answer), credited(people, x.AnsweredBy, x.AnsweredName), atPtr(x.ClosedAt)
	if deref(x.Approved) {
		v.State = "approved"
	}
	return v
}

// planOf tells how it stands with the plan of a task, or nil when there is none and none
// is asked for.
func (c *call) planOf(ctx context.Context, people map[string]string, d service.IssueDetail) (*plan, error) {
	if d.Plan != nil {
		return planView(people, *d.Plan), nil
	}
	// Only agents hand in plans.
	if state, err := c.s.PlanState(ctx, d.Issue); err != nil || state != planNeeded || c.a.Kind != "agent" {
		return nil, err
	}
	return &plan{State: planNeeded, Next: nextPlan}, nil
}

// asked is the answer to a question or plan that was put on a task.
type asked struct {
	Question *question `json:"question,omitempty"`
	Plan     *plan     `json:"plan,omitempty"`
	Next     string    `json:"next,omitempty"`
}

func (c *call) questionTo(ctx context.Context, workspaceID, ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", nil
	}
	if strings.EqualFold(trimmed, "none") {
		return "", refuse("Choose a person, not \"none\"")
	}
	if strings.EqualFold(trimmed, "me") && c.a.Kind == "agent" {
		return "", refuse("Choose a person, not \"me\"")
	}
	return c.person(ctx, workspaceID, trimmed)
}

func (t *toolset) asking() {
	type ask struct {
		TaskRef
		Question    string   `json:"question,omitempty"`
		Explanation string   `json:"explanation,omitempty" jsonschema:"context for answer"`
		Options     []string `json:"options,omitempty" jsonschema:"2-4 ready answers"`
		Plan        string   `json:"plan,omitempty" jsonschema:"Markdown plan for approval (instead of question)"`
		ForPerson   bool     `json:"for_person,omitempty" jsonschema:"only a person may answer this question"`
		To          string   `json:"to,omitempty" jsonschema:"person to answer"`
		Withdraw    bool     `json:"withdraw,omitempty" jsonschema:"withdraw open one"`
	}
	add(t, "ask_question", adds, "Ask for a decision or plan approval (one open per task; answer appears in get_task).",
		func(ctx context.Context, c *call, in ask) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			if in.Withdraw {
				if in.Question != "" || in.Plan != "" {
					return nil, refuse("Take back what is open first, then ask the new one in a second call")
				}
				if d.Question == nil {
					return nil, refuse("This task has no question or plan")
				}
				x, err := c.s.WithdrawQuestion(ctx, c.a, d.Question.ID)
				if err != nil {
					return nil, err
				}
				if x.Kind == kindPlan {
					return asked{Plan: &plan{State: x.State}}, nil
				}
				people, err := c.peopleFor(ctx, p.WorkspaceID, deref(x.AskedBy), deref(x.AnsweredBy), deref(x.ToUserID), deref(x.PassedOnBy))
				if err != nil {
					return nil, err
				}
				return asked{Question: questionView(people, x)}, nil
			}
			toID, err := c.questionTo(ctx, p.WorkspaceID, in.To)
			if err != nil {
				return nil, err
			}
			x, err := c.s.AskQuestion(ctx, c.a, d.ID, service.QuestionInput{Body: in.Question, Explanation: in.Explanation, Options: in.Options, Plan: in.Plan, ForPerson: in.ForPerson, ToUserID: toID})
			if err != nil {
				return nil, err
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, deref(x.AskedBy), deref(x.AnsweredBy), deref(x.ToUserID), deref(x.PassedOnBy))
			if err != nil {
				return nil, err
			}
			if x.Kind == kindPlan {
				// The agent knows what it wrote.
				return asked{Plan: &plan{State: "waiting", At: at(x.CreatedAt), ForPerson: x.ForPerson, For: credited(people, x.ToUserID, nil)}, Next: "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until plan has the state approved or sent_back, with what to change in answer, or until it is gone because the task was taken back. Do not begin before that. The task stays yours; you can take another one meanwhile."}, nil
			}
			return asked{Question: questionView(people, x), Next: "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until question has the state answered, or closed when the task was taken back or finished. Until then do what does not depend on it, or take another task. This one stays yours. Leave a handover if you stop before the answer comes."}, nil
		})
	type ans struct {
		TaskRef
		Answer   string `json:"answer" jsonschema:"Answer or opinion"`
		ToPerson bool   `json:"to_person,omitempty" jsonschema:"Pass on to a person"`
		To       string `json:"to,omitempty" jsonschema:"person when passing on"`
	}
	add(t, "answer_question", adds, "Answer the question of an agent below you, or pass it on to a person with your opinion.",
		func(ctx context.Context, c *call, in ans) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			toID, err := c.questionTo(ctx, p.WorkspaceID, in.To)
			if err != nil {
				return nil, err
			}
			x, err := c.s.AnswerQuestionAsAgent(ctx, c.a, d.ID, in.Answer, in.ToPerson, toID)
			if err != nil {
				return nil, err
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, deref(x.AskedBy), deref(x.AnsweredBy), deref(x.PassedOnBy), deref(x.ToUserID))
			if err != nil {
				return nil, err
			}
			return asked{Question: questionView(people, x)}, nil
		})
	type planDec struct {
		TaskRef
		Decision string `json:"decision" jsonschema:"approve, send_back or pass_on"`
		Note     string `json:"note,omitempty" jsonschema:"Note (required for send_back/pass_on)"`
		To       string `json:"to,omitempty" jsonschema:"person when passing on"`
	}
	add(t, "decide_plan", adds, "Approve, send back or pass on the plan of an agent below you (agents_plans=above).",
		func(ctx context.Context, c *call, in planDec) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			toID, err := c.questionTo(ctx, p.WorkspaceID, in.To)
			if err != nil {
				return nil, err
			}
			x, err := c.s.DecidePlanAsAgent(ctx, c.a, d.ID, in.Decision, in.Note, toID)
			if err != nil {
				return nil, err
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, deref(x.AskedBy), deref(x.AnsweredBy), deref(x.PassedOnBy), deref(x.ToUserID))
			if err != nil {
				return nil, err
			}
			return asked{Plan: planView(people, x)}, nil
		})
}
