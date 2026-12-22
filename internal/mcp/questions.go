package mcp

import (
	"context"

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
	Answer      string   `json:"answer,omitempty"`
	AnsweredBy  string   `json:"answered_by,omitempty"`
	AnsweredAt  string   `json:"answered_at,omitempty"`
}

func (x *question) texts() []*string { return []*string{&x.Question, &x.Explanation, &x.Answer} }

func questionView(people map[string]string, x service.Question) *question {
	v := &question{State: x.State, By: credited(people, x.AskedBy, x.Imported), At: at(x.CreatedAt), Question: x.Body}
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
	Answer     string `json:"answer,omitempty"`
	AnsweredBy string `json:"answered_by,omitempty"`
	AnsweredAt string `json:"answered_at,omitempty"`
	Next       string `json:"next,omitempty"`
}

func (x *plan) texts() []*string { return []*string{&x.Plan, &x.Answer} }

const (
	kindPlan   = "plan"
	planNeeded = "needed"
	nextPlan   = "Read what you need, then say what you are going to do with ask_question and plan. Until a person has approved it, the task cannot go to review or done."
)

// planView is the newest plan of a task. It is nil for one that was taken back or closed.
func planView(people map[string]string, x service.Question) *plan {
	v := &plan{By: credited(people, x.AskedBy, x.Imported), At: at(x.CreatedAt), Plan: x.Body}
	switch {
	case x.State == "open":
		v.State = "waiting"
	case x.State != "answered":
		return nil
	default:
		v.State, v.Answer, v.AnsweredBy, v.AnsweredAt = "sent_back", deref(x.Answer), credited(people, x.AnsweredBy, x.AnsweredName), atPtr(x.ClosedAt)
		if deref(x.Approved) {
			v.State = "approved"
		}
	}
	return v
}

// planOf tells how it stands with the plan of a task, or nil when there is none and none
// is asked for.
func (c *call) planOf(ctx context.Context, people map[string]string, d service.IssueDetail) (*plan, error) {
	if d.Plan != nil {
		if v := planView(people, *d.Plan); v != nil {
			return v, nil
		}
	}
	state, err := c.s.PlanState(ctx, d.Issue)
	switch {
	// Only agents hand in plans.
	case err != nil, state == "", state == planNeeded && c.a.Kind != "agent":
		return nil, err
	case state == planNeeded:
		return &plan{State: state, Next: nextPlan}, nil
	}
	return &plan{State: state}, nil
}

// asked is the answer to a question or plan that was put on a task.
type asked struct {
	Question *question `json:"question,omitempty"`
	Plan     *plan     `json:"plan,omitempty"`
	Next     string    `json:"next,omitempty"`
}

func (t *toolset) asking() {
	type ask struct {
		TaskRef
		Question    string   `json:"question,omitempty"`
		Explanation string   `json:"explanation,omitempty" jsonschema:"what one has to know to answer"`
		Options     []string `json:"options,omitempty" jsonschema:"two to four ready answers"`
		Plan        string   `json:"plan,omitempty" jsonschema:"Markdown; what you will do, for a person to approve, instead of a question"`
		Withdraw    bool     `json:"withdraw,omitempty" jsonschema:"take back what is open instead"`
	}
	add(t, "ask_question", adds, "Ask people for a decision that you need to go on with your task, or to approve your plan. A task has one open question or plan; get_task has the answer later.",
		func(ctx context.Context, c *call, in ask) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			people, err := c.people(ctx, p.WorkspaceID)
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
				return asked{Question: questionView(people, x)}, nil
			}
			x, err := c.s.AskQuestion(ctx, c.a, d.ID, service.QuestionInput{Body: in.Question, Explanation: in.Explanation, Options: in.Options, Plan: in.Plan})
			if err != nil {
				return nil, err
			}
			if x.Kind == kindPlan {
				// The agent knows what it wrote.
				return asked{Plan: &plan{State: "waiting", At: at(x.CreatedAt)}, Next: "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until plan has the state approved or sent_back, with what to change in answer, or until it is gone because the task was taken back. Do not begin before that. The task stays yours; you can take another one meanwhile."}, nil
			}
			return asked{Question: questionView(people, x), Next: "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until question has the state answered, or closed when the task was taken back or finished. Until then do what does not depend on it, or take another task. This one stays yours. Leave a handover if you stop before the answer comes."}, nil
		})
}
