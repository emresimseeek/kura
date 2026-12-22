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

// asked is the answer to a question that was put on a task.
type asked struct {
	Question *question `json:"question"`
	Next     string    `json:"next,omitempty"`
}

func (t *toolset) asking() {
	type ask struct {
		TaskRef
		Question    string   `json:"question,omitempty"`
		Explanation string   `json:"explanation,omitempty" jsonschema:"what one has to know to answer"`
		Options     []string `json:"options,omitempty" jsonschema:"two to four ready answers"`
		Withdraw    bool     `json:"withdraw,omitempty" jsonschema:"take your open question back instead"`
	}
	add(t, "ask_question", adds, "Ask people for a decision that you need to go on with your task. A task has one open question at a time; get_task has the answer later.",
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
				if in.Question != "" {
					return nil, refuse("Take the open question back first, then ask the new one in a second call")
				}
				if d.Question == nil {
					return nil, refuse("This task has no question")
				}
				x, err := c.s.WithdrawQuestion(ctx, c.a, d.Question.ID)
				if err != nil {
					return nil, err
				}
				return asked{Question: questionView(people, x)}, nil
			}
			x, err := c.s.AskQuestion(ctx, c.a, d.ID, service.QuestionInput{Body: in.Question, Explanation: in.Explanation, Options: in.Options})
			if err != nil {
				return nil, err
			}
			return asked{questionView(people, x), "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until question has the state answered, or closed when the task was taken back or finished. Until then do what does not depend on it, or take another task. This one stays yours. Leave a handover if you stop before the answer comes."}, nil
		})
}
