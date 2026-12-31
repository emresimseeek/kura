package mcp

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

type questionText struct {
	ID   string `json:"id"`
	By   string `json:"by,omitempty"`
	At   string `json:"at"`
	Body string `json:"body,omitempty"`
}

type questionDelivery struct {
	State         string `json:"state"`
	Tries         int    `json:"tries,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Program       string `json:"program,omitempty"`
	LastUsedAt    string `json:"last_used_at,omitempty"`
	HookSupported bool   `json:"hook_supported,omitempty"`
	Next          string `json:"next,omitempty"`
}

func deliveryView(d *service.QuestionDelivery) *questionDelivery {
	if d == nil {
		return nil
	}
	return &questionDelivery{
		State:         d.State,
		Tries:         d.Tries,
		Reason:        d.Reason,
		Program:       d.Program,
		LastUsedAt:    atPtr(d.LastUsedAt),
		HookSupported: d.HookSupported,
		Next:          d.Next,
	}
}

type questionReceiver struct {
	For        string            `json:"for,omitempty"`
	SeenAt     string            `json:"seen_at,omitempty"`
	SeenBy     string            `json:"seen_by,omitempty"`
	Answer     string            `json:"answer,omitempty"`
	AnsweredBy string            `json:"answered_by,omitempty"`
	AnsweredAt string            `json:"answered_at,omitempty"`
	Delivery   *questionDelivery `json:"delivery,omitempty"`
}

// question is a question of a task or project. What it was asked with is only of use
// while it is open.
type question struct {
	ID            string             `json:"id,omitempty"`
	ProjectID     string             `json:"project_id,omitempty"`
	State         string             `json:"state"`
	By            string             `json:"by,omitempty"`
	At            string             `json:"at"`
	Question      string             `json:"question,omitempty"`
	Explanation   string             `json:"explanation,omitempty"`
	Options       []string           `json:"options,omitempty"`
	ForPerson     bool               `json:"for_person,omitempty"`
	For           string             `json:"for,omitempty"`
	WaitFor       string             `json:"wait_for,omitempty"`
	Receivers     []questionReceiver `json:"receivers,omitempty"`
	PassedOnBy    string             `json:"passed_on_by,omitempty"`
	Holds         bool               `json:"holds,omitempty"`
	WaitsForAsker bool               `json:"waits_for_asker,omitempty"`
	SeenAt        string             `json:"seen_at,omitempty"`
	SeenBy        string             `json:"seen_by,omitempty"`
	ClosedReason  string             `json:"closed_reason,omitempty"`
	Delivery      *questionDelivery  `json:"delivery,omitempty"`
	Texts         []questionText     `json:"texts,omitempty"`
	Answer        string             `json:"answer,omitempty"`
	AnsweredBy    string             `json:"answered_by,omitempty"`
	AnsweredAt    string             `json:"answered_at,omitempty"`
}

func (x *question) texts() []*string {
	out := []*string{&x.Question, &x.Explanation, &x.Answer}
	for i := range x.Texts {
		out = append(out, &x.Texts[i].Body)
	}
	for i := range x.Receivers {
		out = append(out, &x.Receivers[i].Answer)
	}
	return out
}

func questionPersonIDs(qs ...service.Question) []string {
	var ids []string
	for _, x := range qs {
		ids = append(ids, deref(x.AskedBy), deref(x.AnsweredBy), deref(x.ToUserID), deref(x.PassedOnBy), deref(x.SeenBy))
		for _, qt := range x.Texts {
			ids = append(ids, deref(qt.AuthorID))
		}
		for _, r := range x.Receivers {
			ids = append(ids, deref(r.UserID), deref(r.SeenBy), deref(r.AnsweredBy))
		}
	}
	return ids
}

func questionView(people map[string]string, x service.Question) *question {
	v := &question{
		ID:            x.ID,
		ProjectID:     deref(x.ProjectID),
		State:         x.State,
		By:            credited(people, x.AskedBy, x.Imported),
		At:            at(x.CreatedAt),
		Question:      x.Body,
		ForPerson:     x.ForPerson,
		For:           credited(people, x.ToUserID, nil),
		PassedOnBy:    credited(people, x.PassedOnBy, nil),
		Holds:         x.Holds,
		WaitsForAsker: x.WaitsForAsker,
		SeenAt:        atPtr(x.SeenAt),
		SeenBy:        credited(people, x.SeenBy, nil),
		ClosedReason:  deref(x.ClosedReason),
	}
	if len(x.Receivers) > 0 {
		v.WaitFor = x.WaitFor
		v.Receivers = make([]questionReceiver, len(x.Receivers))
		for i, r := range x.Receivers {
			v.Receivers[i] = questionReceiver{
				For:        credited(people, r.UserID, nil),
				SeenAt:     atPtr(r.SeenAt),
				SeenBy:     credited(people, r.SeenBy, nil),
				Answer:     deref(r.Answer),
				AnsweredBy: credited(people, r.AnsweredBy, nil),
				AnsweredAt: atPtr(r.AnsweredAt),
				Delivery:   deliveryView(r.Delivery),
			}
		}
	} else {
		v.Delivery = deliveryView(x.Delivery)
	}
	if len(x.Texts) > 0 {
		v.Texts = make([]questionText, len(x.Texts))
		for i, qt := range x.Texts {
			v.Texts[i] = questionText{ID: qt.ID, By: credited(people, qt.AuthorID, qt.Imported), At: at(qt.CreatedAt), Body: qt.Body}
		}
	}
	switch x.State {
	case "open":
		v.Explanation, v.Options = x.Explanation, x.Options
	case "answered":
		v.Answer, v.AnsweredBy, v.AnsweredAt = deref(x.Answer), credited(people, x.AnsweredBy, x.AnsweredName), atPtr(x.ClosedAt)
	}
	if x.Outside {
		// What the asking job wrote. The answers are of others.
		v.Question, v.Explanation = fenceAsked(v.Question), fenceAsked(v.Explanation)
		v.Options = slices.Clone(v.Options)
		for i := range v.Options {
			v.Options[i] = fenceAsked(v.Options[i])
		}
	}
	return v
}

// fenceAsked marks text that a job with outside text asked, as a comment of it is.
func fenceAsked(text string) string {
	if text == "" {
		return ""
	}
	return service.FenceOutsideMessage(text)
}

// plan is what an agent wants to do on a task, and what people said about it.
type plan struct {
	ID         string            `json:"id,omitempty"`
	State      string            `json:"state"`
	By         string            `json:"by,omitempty"`
	At         string            `json:"at,omitempty"`
	Plan       string            `json:"plan,omitempty"`
	ForPerson  bool              `json:"for_person,omitempty"`
	For        string            `json:"for,omitempty"`
	PassedOnBy string            `json:"passed_on_by,omitempty"`
	SeenAt     string            `json:"seen_at,omitempty"`
	SeenBy     string            `json:"seen_by,omitempty"`
	Delivery   *questionDelivery `json:"delivery,omitempty"`
	Answer     string            `json:"answer,omitempty"`
	AnsweredBy string            `json:"answered_by,omitempty"`
	AnsweredAt string            `json:"answered_at,omitempty"`
	Next       string            `json:"next,omitempty"`
}

func (x *plan) texts() []*string { return []*string{&x.Plan, &x.Answer} }

const (
	kindPlan       = "plan"
	planNeeded     = "needed"
	nextPlan       = "Read what you need, then say what you are going to do with ask_question and plan. Until it is approved, the task cannot go to review or done."
	waitForAllNext = "Answers arrive one by one in receivers; it stays open until the last one."
)

// writtenQuestionView returns question metadata after a write without echoing
// text the caller sent or already has. When added is non-nil, only the ID and
// time of that appended text are included.
func writtenQuestionView(people map[string]string, x service.Question, added *service.QuestionText) *question {
	v := &question{
		ID:            x.ID,
		ProjectID:     deref(x.ProjectID),
		State:         x.State,
		At:            at(x.CreatedAt),
		ForPerson:     x.ForPerson,
		For:           credited(people, x.ToUserID, nil),
		PassedOnBy:    credited(people, x.PassedOnBy, nil),
		Holds:         x.Holds,
		WaitsForAsker: x.WaitsForAsker,
		SeenAt:        atPtr(x.SeenAt),
		SeenBy:        credited(people, x.SeenBy, nil),
		ClosedReason:  deref(x.ClosedReason),
	}
	if len(x.Receivers) > 0 {
		v.WaitFor = x.WaitFor
		v.Receivers = make([]questionReceiver, len(x.Receivers))
		for i, r := range x.Receivers {
			v.Receivers[i] = questionReceiver{
				For:        credited(people, r.UserID, nil),
				SeenAt:     atPtr(r.SeenAt),
				SeenBy:     credited(people, r.SeenBy, nil),
				AnsweredBy: credited(people, r.AnsweredBy, nil),
				AnsweredAt: atPtr(r.AnsweredAt),
				Delivery:   deliveryView(r.Delivery),
			}
		}
	} else {
		v.Delivery = deliveryView(x.Delivery)
	}
	if added != nil {
		v.Texts = []questionText{{ID: added.ID, At: at(added.CreatedAt)}}
	}
	if x.State == "answered" {
		v.AnsweredBy, v.AnsweredAt = credited(people, x.AnsweredBy, x.AnsweredName), atPtr(x.ClosedAt)
	}
	return v
}

// writtenPlanView returns plan metadata after a decision without echoing the
// plan text or decision note.
func writtenPlanView(people map[string]string, x service.Question) *plan {
	v := planView(people, x)
	v.By, v.Plan, v.Answer = "", "", ""
	return v
}

// planView shows a plan that waits or that someone decided about.
func planView(people map[string]string, x service.Question) *plan {
	v := &plan{
		ID:         x.ID,
		By:         credited(people, x.AskedBy, x.Imported),
		At:         at(x.CreatedAt),
		Plan:       x.Body,
		ForPerson:  x.ForPerson,
		For:        credited(people, x.ToUserID, nil),
		PassedOnBy: credited(people, x.PassedOnBy, nil),
		SeenAt:     atPtr(x.SeenAt),
		SeenBy:     credited(people, x.SeenBy, nil),
		Delivery:   deliveryView(x.Delivery),
	}
	if x.Outside {
		v.Plan = fenceAsked(v.Plan)
	}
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

// asked is the answer to a question or plan.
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

type questionTargetRef struct {
	ref string
	id  string
}

func (c *call) questionToList(ctx context.Context, workspaceID string, refs terms) (single string, many []string, pairs []questionTargetRef, err error) {
	switch len(refs) {
	case 0:
		return "", nil, nil, nil
	case 1:
		id, err := c.questionTo(ctx, workspaceID, refs[0])
		return id, nil, nil, err
	}
	if len(refs) > 10 {
		return "", nil, nil, refuse("A question can have at most 10 receivers")
	}
	many = make([]string, 0, len(refs))
	pairs = make([]questionTargetRef, 0, len(refs))
	for _, ref := range refs {
		id, err := c.questionTo(ctx, workspaceID, ref)
		if err != nil {
			return "", nil, nil, err
		}
		if id == "" {
			return "", nil, nil, refuse("Receiver ID cannot be empty")
		}
		many = append(many, id)
		pairs = append(pairs, questionTargetRef{ref: strings.TrimSpace(ref), id: id})
	}
	return "", many, pairs, nil
}

func questionTargetErr(err error, pairs []questionTargetRef) error {
	if err == nil || len(pairs) == 0 {
		return err
	}
	if status, code, msg := service.StatusOf(err); status == http.StatusUnprocessableEntity && code == "invalid" {
		for _, pair := range pairs {
			if strings.HasPrefix(msg, pair.id+": ") {
				return refuse(pair.ref + strings.TrimPrefix(msg, pair.id))
			}
		}
	}
	return err
}

func (c *call) questionProject(ctx context.Context, x service.Question) (service.Project, error) {
	if x.ProjectID != nil && *x.ProjectID != "" {
		return c.projectByID(ctx, *x.ProjectID)
	}
	if x.IssueID != nil && *x.IssueID != "" {
		d, err := c.s.Issue(ctx, c.a, *x.IssueID)
		if err != nil {
			return service.Project{}, err
		}
		return c.projectByID(ctx, d.ProjectID)
	}
	return service.Project{}, refuse("Question has no project")
}

func (t *toolset) asking() {
	type ask struct {
		TaskID      string   `json:"task_id,omitempty" jsonschema:"key/ID (omit with project+to)"`
		Project     string   `json:"project,omitempty" jsonschema:"key/name/ID if no task"`
		QuestionID  string   `json:"question_id,omitempty" jsonschema:"for withdraw"`
		Workspace   string   `json:"workspace,omitempty"`
		Question    string   `json:"question,omitempty"`
		Explanation string   `json:"explanation,omitempty"`
		Options     []string `json:"options,omitempty" jsonschema:"2-4 answers (required without to)"`
		Plan        string   `json:"plan,omitempty" jsonschema:"plan for approval"`
		ForPerson   bool     `json:"for_person,omitempty" jsonschema:"person only"`
		To          terms    `json:"to,omitempty" jsonschema:"person or connected agent" maxItems:"10"`
		WaitFor     string   `json:"wait_for,omitempty" jsonschema:"one or all"`
		Withdraw    bool     `json:"withdraw,omitempty" jsonschema:"withdraw open one"`
	}
	addSchema(t, "ask_question", adds, "Ask a question or plan (with to: any writable task or project alone; options optional).", structToolSchema(reflect.TypeFor[ask]()),
		func(ctx context.Context, c *call, in ask) (any, error) {
			if in.Withdraw {
				if in.Question != "" || in.Plan != "" {
					return nil, refuse("Take back what is open first, then ask the new one in a second call")
				}
				var (
					x   service.Question
					p   service.Project
					err error
				)
				if in.QuestionID != "" {
					x, err = c.s.Question(ctx, c.a, in.QuestionID)
					if err != nil {
						return nil, err
					}
					p, err = c.questionProject(ctx, x)
					if err != nil {
						return nil, err
					}
					x, err = c.s.WithdrawQuestion(ctx, c.a, x.ID)
				} else {
					if in.TaskID == "" {
						return nil, refuse("Give task_id or question_id to withdraw")
					}
					var d service.IssueDetail
					d, p, err = c.task(ctx, TaskRef{TaskID: in.TaskID, Workspace: in.Workspace})
					if err != nil {
						return nil, err
					}
					targetID := ""
					if d.Question != nil {
						targetID = d.Question.ID
					}
					if openQs, oErr := c.s.OpenQuestions(ctx, c.a, d.ID); oErr == nil && len(openQs) > 0 {
						for _, oq := range openQs {
							if oq.AskedBy != nil && *oq.AskedBy == c.a.UserID {
								targetID = oq.ID
								break
							}
						}
					}
					if targetID == "" {
						return nil, refuse("This task has no question or plan")
					}
					x, err = c.s.WithdrawQuestion(ctx, c.a, targetID)
				}
				if err != nil {
					return nil, err
				}
				if x.Kind == kindPlan {
					return asked{Plan: &plan{ID: x.ID, State: x.State}}, nil
				}
				people, err := c.peopleFor(ctx, p.WorkspaceID, questionPersonIDs(x)...)
				if err != nil {
					return nil, err
				}
				return asked{Question: writtenQuestionView(people, x, nil)}, nil
			}
			var (
				x     service.Question
				p     service.Project
				toID  string
				toIDs []string
				pairs []questionTargetRef
				err   error
			)
			switch {
			case in.TaskID != "" && in.Project != "":
				return nil, refuse("Give task_id or project, not both")
			case in.TaskID != "":
				var d service.IssueDetail
				d, p, err = c.task(ctx, TaskRef{TaskID: in.TaskID, Workspace: in.Workspace})
				if err != nil {
					return nil, err
				}
				if in.Plan != "" && len(in.To) > 1 {
					return nil, refuse("A plan can only have one receiver")
				}
				toID, toIDs, pairs, err = c.questionToList(ctx, p.WorkspaceID, in.To)
				if err != nil {
					return nil, err
				}
				x, err = c.s.AskQuestion(ctx, c.a, d.ID, service.QuestionInput{Body: in.Question, Explanation: in.Explanation, Options: in.Options, Plan: in.Plan, ForPerson: in.ForPerson, ToUserID: toID, ToUserIDs: toIDs, WaitFor: in.WaitFor})
			case in.Project != "":
				p, err = c.projectMeta(ctx, in.Project, in.Workspace)
				if err != nil {
					return nil, err
				}
				c.a.WorkspaceID = p.WorkspaceID
				toID, toIDs, pairs, err = c.questionToList(ctx, p.WorkspaceID, in.To)
				if err != nil {
					return nil, err
				}
				x, err = c.s.AskProjectQuestion(ctx, c.a, p.ID, service.QuestionInput{Body: in.Question, Explanation: in.Explanation, Options: in.Options, Plan: in.Plan, ForPerson: in.ForPerson, ToUserID: toID, ToUserIDs: toIDs, WaitFor: in.WaitFor})
			default:
				return nil, refuse("Give task_id or project")
			}
			if err != nil {
				return nil, questionTargetErr(err, pairs)
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, questionPersonIDs(x)...)
			if err != nil {
				return nil, err
			}
			if x.Kind == kindPlan {
				// The agent knows what it wrote.
				return asked{Plan: &plan{ID: x.ID, State: "waiting", At: at(x.CreatedAt), ForPerson: x.ForPerson, For: credited(people, x.ToUserID, nil), Delivery: deliveryView(x.Delivery)}, Next: "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until plan has the state approved or sent_back, with what to change in answer, or until it is gone because the task was taken back. Do not begin before that. The task stays yours; you can take another one meanwhile."}, nil
			}
			next := "Nobody wakes you: Kura cannot reach this session. Look again later with get_task until question has the state answered, or closed when the task was taken back or finished. Until then do what does not depend on it, or take another task. This one stays yours. Leave a handover if you stop before the answer comes."
			if x.WaitFor == "all" && len(x.Receivers) > 0 {
				next += " " + waitForAllNext
			}
			return asked{Question: writtenQuestionView(people, x, nil), Next: next}, nil
		})
	type ans struct {
		TaskID     string `json:"task_id,omitempty" jsonschema:"key/ID"`
		QuestionID string `json:"question_id,omitempty" jsonschema:"question ID"`
		Workspace  string `json:"workspace,omitempty"`
		Answer     string `json:"answer" jsonschema:"answer or follow-up"`
		AskBack    bool   `json:"ask_back,omitempty" jsonschema:"ask back"`
		Note       bool   `json:"note,omitempty" jsonschema:"news for other side (needs question_id)"`
		ToPerson   bool   `json:"to_person,omitempty" jsonschema:"pass on"`
		To         string `json:"to,omitempty" jsonschema:"person if passing on"`
	}
	add(t, "answer_question", adds, "Answer, ask back, pass on, or add news to a question.",
		func(ctx context.Context, c *call, in ans) (any, error) {
			var (
				ref string
				p   service.Project
				err error
			)
			if in.QuestionID != "" {
				q, qErr := c.s.Question(ctx, c.a, in.QuestionID)
				if qErr != nil {
					return nil, qErr
				}
				p, err = c.questionProject(ctx, q)
				if err != nil {
					return nil, err
				}
			} else {
				if in.TaskID == "" {
					return nil, refuse("Give question_id or task_id")
				}
				var d service.IssueDetail
				d, p, err = c.task(ctx, TaskRef{TaskID: in.TaskID, Workspace: in.Workspace})
				if err != nil {
					return nil, err
				}
				ref = d.ID
			}
			toID, err := c.questionTo(ctx, p.WorkspaceID, in.To)
			if err != nil {
				return nil, err
			}
			var x service.Question
			if in.Note {
				if in.QuestionID == "" || in.AskBack || in.ToPerson || toID != "" {
					return nil, refuse("note needs question_id and goes with none of ask_back, to_person and to")
				}
				x, err = c.s.NoteOnQuestion(ctx, c.a, in.QuestionID, in.Answer)
			} else {
				x, err = c.s.AnswerOrAskBackAsAgent(ctx, c.a, ref, in.QuestionID, in.Answer, in.ToPerson, toID, in.AskBack)
			}
			if err != nil {
				return nil, err
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, questionPersonIDs(x)...)
			if err != nil {
				return nil, err
			}
			return asked{Question: writtenQuestionView(people, x, x.AddedText)}, nil
		})
	type planDec struct {
		TaskID     string `json:"task_id,omitempty" jsonschema:"key/ID"`
		QuestionID string `json:"question_id,omitempty" jsonschema:"plan ID"`
		Workspace  string `json:"workspace,omitempty"`
		Decision   string `json:"decision" jsonschema:"approve, send_back or pass_on"`
		Note       string `json:"note,omitempty" jsonschema:"required for send_back/pass_on"`
		To         string `json:"to,omitempty" jsonschema:"person if passing on"`
	}
	add(t, "decide_plan", adds, "Approve, send back or pass on an open plan.",
		func(ctx context.Context, c *call, in planDec) (any, error) {
			var (
				ref string
				p   service.Project
				err error
			)
			if in.QuestionID != "" {
				q, qErr := c.s.Question(ctx, c.a, in.QuestionID)
				if qErr != nil {
					return nil, qErr
				}
				p, err = c.questionProject(ctx, q)
				if err != nil {
					return nil, err
				}
			} else {
				if in.TaskID == "" {
					return nil, refuse("Give question_id or task_id")
				}
				var d service.IssueDetail
				d, p, err = c.task(ctx, TaskRef{TaskID: in.TaskID, Workspace: in.Workspace})
				if err != nil {
					return nil, err
				}
				ref = d.ID
			}
			toID, err := c.questionTo(ctx, p.WorkspaceID, in.To)
			if err != nil {
				return nil, err
			}
			var x service.Question
			if in.QuestionID != "" {
				x, err = c.s.DecidePlanByIDAsAgent(ctx, c.a, in.QuestionID, in.Decision, in.Note, toID)
			} else {
				x, err = c.s.DecidePlanAsAgent(ctx, c.a, ref, in.Decision, in.Note, toID)
			}
			if err != nil {
				return nil, err
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, questionPersonIDs(x)...)
			if err != nil {
				return nil, err
			}
			return asked{Plan: writtenPlanView(people, x)}, nil
		})
}
