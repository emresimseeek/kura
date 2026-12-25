package service

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// An agent that needs a decision asks one question on its issue and waits.
// docs/api.md, "Issues", has the rules.

// QuestionInput is what an agent asks.
type QuestionInput struct {
	Body        string   `json:"body,omitempty" doc:"The question, in Markdown"`
	Explanation string   `json:"explanation,omitempty" doc:"What one has to know to answer"`
	Options     []string `json:"options,omitempty" maxItems:"4" doc:"Two to four ready answers. People can also write one of their own"`
	Plan        string   `json:"plan,omitempty" doc:"What the agent is going to do, in Markdown, for a person to approve. Instead of a question"`
	ForPerson   bool     `json:"for_person,omitempty" doc:"When true, only a person may answer this question"`
	ToUserID    string   `json:"to_user_id,omitempty" doc:"ID of a human project member who can write and has to answer; sets for_person"`
}

// resolveQuestionTarget validates an optional person named on a question or plan.
// Users outside the workspace or without project access receive the same error as missing IDs.
func resolveQuestionTarget(ctx context.Context, q *store.Q, p Project, raw string) (*string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return nil, nil
	}
	var target struct {
		Kind       string `db:"kind"`
		DisabledAt *int64 `db:"disabled_at"`
		Level      int    `db:"level"`
	}
	err := q.Get(ctx, &target, `SELECT u.kind, u.disabled_at, `+levelSQL+` AS level
		FROM users u
		JOIN workspace_members wm ON wm.workspace_id = ? AND wm.user_id = u.id
		JOIN projects p ON p.id = ?
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id
		WHERE u.id = ?`, p.WorkspaceID, p.ID, id)
	if store.NotFound(err) || (err == nil && target.Level == 0) {
		return nil, invalid("The named person cannot answer in this project")
	}
	if err != nil {
		return nil, err
	}
	if target.Kind != "human" {
		return nil, invalid("Only a person can be named here, not an agent")
	}
	if target.DisabledAt != nil {
		return nil, invalid("The named person is disabled")
	}
	if target.Level < int(canWrite) {
		return nil, invalid("The named person can only read this project")
	}
	return &id, nil
}

// AskQuestion puts a question on the issue that the calling agent has. The agent
// waits from then on.
func (s *Service) AskQuestion(ctx context.Context, a Actor, ref string, in QuestionInput) (Question, error) {
	var x Question
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		switch {
		case a.Kind != "agent":
			return fail(http.StatusForbidden, "forbidden", "Only agents ask questions this way. People write a comment")
		case is.ResolvedAt != nil:
			return fail(http.StatusConflict, "wrong_state", "The issue is done")
		case is.ArchivedAt != nil:
			return fail(http.StatusConflict, "wrong_state", "The issue is archived. Take it out of the archive first")
		case is.AssigneeID == nil:
			return fail(http.StatusConflict, "wrong_state", "Only the agent that has the issue can ask. Claim it first")
		case *is.AssigneeID != a.UserID:
			return is.heldByOther(ctx, q)
		case deref(is.AgentState) == agentNeedsApproval:
			return fail(http.StatusConflict, "approval_needed", "The agent cannot start on this issue before its owner approves")
		}
		x = Question{ID: store.NewID(), IssueID: is.ID, Kind: kindQuestion, AskedBy: &a.UserID, Body: cleanAgentText(a, in.Body), Explanation: cleanAgentText(a, in.Explanation), Options: in.Options,
			State: "open", ForPerson: in.ForPerson, CreatedAt: store.Now()}
		var kind *string
		if in.Plan != "" {
			if in.Body != "" {
				return invalid("Give a question or a plan, not both")
			}
			x.Kind, x.Body, kind = kindPlan, cleanAgentText(a, in.Plan), optional(kindPlan)
		}
		if err := x.check(); err != nil {
			return err
		}
		toUser, err := resolveQuestionTarget(ctx, q, acc.Project, in.ToUserID)
		if err != nil {
			return err
		}
		if toUser != nil {
			x.ForPerson = true
			x.ToUserID = toUser
		}
		if open, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND state = 'open'`, is.ID); err != nil {
			return err
		} else if len(open) > 0 {
			if open[0].Kind == kindPlan {
				return fail(http.StatusConflict, "question_open", "The plan of the issue waits for a person already. Take that back before you ask something or plan it in another way")
			}
			return fail(http.StatusConflict, "question_open", "The issue has an open question already. Take that back before you ask another one")
		}
		if err := insertQuestion(ctx, q, x); err != nil {
			return err
		}
		if err := agentAlive(ctx, q, a, &is); err != nil {
			return err
		}
		if err := turnAgent(ctx, q, is.ID, agentWaiting); err != nil {
			return err
		}
		e := issueEvent(acc.Project, is.ID, "agent.asked").changed("", kind, &x.ID)
		e.Mentions = newMentions("", x.Body+"\n"+x.Explanation)
		if x.ToUserID != nil {
			e.Mentions = slices.DeleteFunc(e.Mentions, func(id string) bool { return id == *x.ToUserID })
		}
		if err := s.record(ctx, q, a, e); err != nil {
			return err
		}
		if err := s.syncQuestionTalkEntry(ctx, q, acc.Project, is, x); err != nil {
			return err
		}
		if is.ParentID != nil {
			detail := x.Kind
			if x.Kind == kindQuestion && x.ForPerson {
				detail = "for person"
			}
			return s.notifyParentTeamAgent(ctx, q, acc.Project, is, "child_question", detail)
		}
		return nil
	})
	return x, err
}

// AnswerQuestion answers for a signed-in person. The answer also becomes a
// comment, and the agent works again.
func (s *Service) AnswerQuestion(ctx context.Context, a Actor, id, answer string) (Question, error) {
	if err := a.Person(); err != nil {
		return Question{}, err
	}
	return s.endQuestion(ctx, a, id, func(q *store.Q, p Project, x *Question) error {
		if a.Kind != "human" {
			return fail(http.StatusForbidden, "forbidden", "Only people answer the questions of agents")
		}
		if x.Kind == kindPlan {
			return fail(http.StatusConflict, "wrong_state", "This is a plan. Approve it or send it back")
		}
		correction := false
		if x.State == "answered" && x.AnsweredBy != nil {
			var prevKind string
			if err := q.Get(ctx, &prevKind, `SELECT kind FROM users WHERE id = ?`, *x.AnsweredBy); err == nil && prevKind == "agent" {
				correction = true
			}
		}
		if !correction {
			if err := x.stillOpen(); err != nil {
				return err
			}
		}
		answer, err := text("Answer", answer, 1, maxAnswer)
		if err != nil {
			return err
		}
		if answer, err = s.ownCopies(ctx, q, a, p.WorkspaceID, "issue_id", x.IssueID, answer); err != nil {
			return err
		}
		prefix := ""
		if correction {
			prefix = "(Correction) "
		}
		c := container{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, IssueID: &x.IssueID}
		cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &a.UserID, CreatedAt: store.Now(),
			Body: "> " + strings.ReplaceAll(x.Body, "\n", "\n> ") + "\n\n" + prefix + answer}
		x.State, x.Answer, x.AnsweredBy, x.AnsweredName, x.CommentID = "answered", &answer, &a.UserID, nil, &cm.ID
		if correction {
			// The agent has gone on since, so its state is no longer that of this question.
			if err := s.recordAnswer(ctx, q, a, p, *x, nil); err != nil {
				return err
			}
			return s.insertComment(ctx, q, a, c, cm, answer)
		}
		if err := turnAgent(ctx, q, x.IssueID, agentWorking); err != nil {
			return err
		}
		// Before the comment, which would count as one more reason to wake the agent.
		if err := s.recordAnswer(ctx, q, a, p, *x, nil); err != nil {
			return err
		}
		// Whoever the agent named in its question has heard of it already.
		return s.insertComment(ctx, q, a, c, cm, answer)
	})
}

// AnswerQuestionAsAgent lets an authorized agent answer an open question or pass it on to a person.
func (s *Service) AnswerQuestionAsAgent(ctx context.Context, a Actor, ref, answer string, toPerson bool, toUserID string) (Question, error) {
	if a.Kind != "agent" {
		return Question{}, fail(http.StatusForbidden, "forbidden", "Only agents use this call")
	}
	if !toPerson && strings.TrimSpace(toUserID) != "" {
		return Question{}, invalid("to_user_id can only be used when passing on to a person")
	}
	var x Question
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		open, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND state = 'open'`, is.ID)
		if err != nil {
			return err
		}
		if len(open) == 0 {
			return fail(http.StatusConflict, "wrong_state", "This issue has no open question")
		}
		x = open[0]
		if x.Kind == kindPlan {
			return fail(http.StatusConflict, "wrong_state", "This is a plan. Approve it or send it back")
		}
		if x.ForPerson {
			return fail(http.StatusForbidden, "forbidden", "This question is marked for a person only")
		}
		ok, err := mayAnswerQuestion(ctx, q, a, acc.Project, is, x)
		if err != nil {
			return err
		}
		if !ok {
			return fail(http.StatusForbidden, "forbidden", "You are not allowed to answer this question")
		}
		words, err := text("Answer", cleanAgentText(a, answer), 1, maxAnswer)
		if err != nil {
			return err
		}
		callerMain, err := mainAgent(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		c := container{WorkspaceID: acc.Project.WorkspaceID, ProjectID: acc.Project.ID, IssueID: &x.IssueID}
		if toPerson {
			toUser, err := resolveQuestionTarget(ctx, q, acc.Project, toUserID)
			if err != nil {
				return err
			}
			x.ForPerson = true
			x.PassedOnBy = &callerMain
			x.ToUserID = toUser
			if err := q.Exec(ctx, `UPDATE questions SET for_person = TRUE, passed_on_by = ?, to_user = ? WHERE id = ?`, callerMain, toUser, x.ID); err != nil {
				return err
			}
			cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &callerMain, CreatedAt: store.Now(),
				Body: "Passed on to a person:\n\n" + words}
			if err := s.record(ctx, q, a, issueEvent(acc.Project, x.IssueID, "agent.passed_question").changed("", nil, &x.ID)); err != nil {
				return err
			}
			if err := s.syncQuestionTalkEntry(ctx, q, acc.Project, is, x); err != nil {
				return err
			}
			return s.insertCommentSkip(ctx, q, a, c, cm, words, deref(toUser))
		}
		if deref(is.AgentState) == agentStopped {
			return fail(http.StatusConflict, codeStopped, "The work on "+is.Key+" was stopped")
		}
		if err := x.stillOpen(); err != nil {
			return err
		}
		cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &callerMain, CreatedAt: store.Now(),
			Body: "> " + strings.ReplaceAll(x.Body, "\n", "\n> ") + "\n\n" + words}
		now := store.Now()
		x.State, x.Answer, x.AnsweredBy, x.CommentID, x.ClosedAt = "answered", &words, &callerMain, &cm.ID, &now
		if err := turnAgent(ctx, q, x.IssueID, agentWorking); err != nil {
			return err
		}
		if err := s.recordAnswer(ctx, q, a, acc.Project, x, nil); err != nil {
			return err
		}
		if err := s.insertComment(ctx, q, a, c, cm, words); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE questions SET state = ?, answer = ?, approved = ?, answered_by = ?, comment_id = ?, closed_at = ? WHERE id = ?`,
			x.State, x.Answer, x.Approved, x.AnsweredBy, x.CommentID, x.ClosedAt, x.ID); err != nil {
			return err
		}
		return s.publishQuestionTalksChanged(ctx, q, x.ID)
	})
	return x, err
}

// AnswerQuestionByIDAsAgent answers or passes on a specific question ID as an agent.
func (s *Service) AnswerQuestionByIDAsAgent(ctx context.Context, a Actor, questionID, answer string, toPerson bool, toUserID string) (Question, error) {
	var issueID string
	if err := s.DB.Q().Get(ctx, &issueID, `SELECT issue_id FROM questions WHERE id = ?`, questionID); err != nil {
		return Question{}, orNotFound(err)
	}
	return s.AnswerQuestionAsAgent(ctx, a, issueID, answer, toPerson, toUserID)
}

// recordAnswer writes that the agent can go on. what says how it went with a plan.
func (s *Service) recordAnswer(ctx context.Context, q *store.Q, a Actor, p Project, x Question, what *string) error {
	var agent *string
	if err := q.Get(ctx, &agent, `SELECT assignee_id FROM issues WHERE id = ?`, x.IssueID); err != nil {
		return err
	}
	e := issueEvent(p, x.IssueID, "agent.answered").changed("", what, agent)
	e.Ref = deref(x.CommentID)
	return s.record(ctx, q, a, e)
}

// ApprovePlan lets the agent go on as it planned. What the person writes besides becomes
// a comment.
func (s *Service) ApprovePlan(ctx context.Context, a Actor, id, text string) (Question, error) {
	return s.decidePlan(ctx, a, id, true, text)
}

// SendBackPlan tells the agent what to plan in another way.
func (s *Service) SendBackPlan(ctx context.Context, a Actor, id, text string) (Question, error) {
	return s.decidePlan(ctx, a, id, false, text)
}

// decidePlan is for signed-in people only, so that no agent approves itself with the key
// of a person.
func (s *Service) decidePlan(ctx context.Context, a Actor, id string, approved bool, words string) (Question, error) {
	if err := a.Person(); err != nil {
		return Question{}, err
	}
	return s.endQuestion(ctx, a, id, func(q *store.Q, p Project, x *Question) error {
		if x.Kind != kindPlan {
			return fail(http.StatusConflict, "wrong_state", "This is a question. Answer it")
		}
		overrideAgent := false
		if !approved && x.State == "answered" && x.Approved != nil && *x.Approved && x.AnsweredBy != nil {
			var prevKind string
			if err := q.Get(ctx, &prevKind, `SELECT kind FROM users WHERE id = ?`, *x.AnsweredBy); err == nil && prevKind == "agent" {
				var merged bool
				if err := q.Get(ctx, &merged, `SELECT EXISTS (SELECT 1 FROM issue_urls WHERE issue_id = ? AND kind = 'pull_request' AND state = 'merged')`, x.IssueID); err != nil {
					return err
				}
				if merged {
					return fail(http.StatusConflict, "wrong_state", "The pull request is already merged")
				}
				overrideAgent = true
			}
		}
		if !overrideAgent {
			if err := x.stillOpen(); err != nil {
				return err
			}
		}
		least, what := 0, "approved"
		if !approved {
			least, what = 1, "sent_back"
		}
		words, err := text("What to change", words, least, maxAnswer)
		if err != nil {
			return err
		}
		if words, err = s.ownCopies(ctx, q, a, p.WorkspaceID, "issue_id", x.IssueID, words); err != nil {
			return err
		}
		x.State, x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName = "answered", &words, &approved, &a.UserID, nil
		cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &a.UserID, CreatedAt: store.Now(), Body: words}
		if words != "" {
			x.CommentID = &cm.ID
		}
		if !overrideAgent {
			if err := turnAgent(ctx, q, x.IssueID, agentWorking); err != nil {
				return err
			}
		}
		// As with an answer, the comment is no reason of its own to wake the agent.
		if err := s.recordAnswer(ctx, q, a, p, *x, &what); err != nil || words == "" {
			return err
		}
		return s.insertComment(ctx, q, a, container{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, IssueID: &x.IssueID}, cm, words)
	})
}

// DecidePlanAsAgent lets an agent strictly above approve, send back, or pass on an open plan.
func (s *Service) DecidePlanAsAgent(ctx context.Context, a Actor, ref, decision, words, toUserID string) (Question, error) {
	if a.Kind != "agent" {
		return Question{}, fail(http.StatusForbidden, "forbidden", "Only agents use this call")
	}
	if !oneOf(decision, "approve", "send_back", "pass_on") {
		return Question{}, invalid("decision must be approve, send_back or pass_on")
	}
	if decision != "pass_on" && strings.TrimSpace(toUserID) != "" {
		return Question{}, invalid("to_user_id can only be used when passing on a plan")
	}
	var x Question
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		if deref(is.AgentState) == agentStopped {
			return fail(http.StatusConflict, codeStopped, "The work on "+is.Key+" was stopped")
		}
		open, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND state = 'open'`, is.ID)
		if err != nil {
			return err
		}
		if len(open) == 0 {
			return fail(http.StatusConflict, "wrong_state", "This issue has no open plan")
		}
		x = open[0]
		if x.Kind != kindPlan {
			return fail(http.StatusConflict, "wrong_state", "This is a question. Answer it")
		}
		if is.PlanPerson || x.ForPerson {
			return fail(http.StatusForbidden, "forbidden", "This plan must be decided by a person")
		}
		ok, err := mayDecidePlan(ctx, q, a, acc.Project, is, x)
		if err != nil {
			return err
		}
		if !ok {
			return fail(http.StatusForbidden, "forbidden", "You are not allowed to decide on this plan")
		}
		least := 0
		if decision != "approve" {
			least = 1
		}
		cleanWords, err := text("Note", cleanAgentText(a, words), least, maxAnswer)
		if err != nil {
			return err
		}
		callerMain, err := mainAgent(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		c := container{WorkspaceID: acc.Project.WorkspaceID, ProjectID: acc.Project.ID, IssueID: &x.IssueID}
		if decision == "pass_on" {
			toUser, err := resolveQuestionTarget(ctx, q, acc.Project, toUserID)
			if err != nil {
				return err
			}
			x.ForPerson = true
			x.PassedOnBy = &callerMain
			x.ToUserID = toUser
			if err := q.Exec(ctx, `UPDATE questions SET for_person = TRUE, passed_on_by = ?, to_user = ? WHERE id = ?`, callerMain, toUser, x.ID); err != nil {
				return err
			}
			cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &callerMain, CreatedAt: store.Now(),
				Body: "Plan passed on to a person:\n\n" + cleanWords}
			if err := s.record(ctx, q, a, issueEvent(acc.Project, x.IssueID, "agent.passed_plan").changed("", nil, &x.ID)); err != nil {
				return err
			}
			if err := s.syncQuestionTalkEntry(ctx, q, acc.Project, is, x); err != nil {
				return err
			}
			return s.insertCommentSkip(ctx, q, a, c, cm, cleanWords, deref(toUser))
		}
		approved := decision == "approve"
		what := "sent_back"
		if approved {
			what = "approved"
		}
		now := store.Now()
		cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &callerMain, CreatedAt: now, Body: cleanWords}
		x.State, x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName, x.ClosedAt = "answered", &cleanWords, &approved, &callerMain, nil, &now
		if cleanWords != "" {
			x.CommentID = &cm.ID
		}
		if err := turnAgent(ctx, q, x.IssueID, agentWorking); err != nil {
			return err
		}
		if err := s.recordAnswer(ctx, q, a, acc.Project, x, &what); err != nil {
			return err
		}
		if cleanWords != "" {
			if err := s.insertComment(ctx, q, a, c, cm, cleanWords); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE questions SET state = ?, answer = ?, approved = ?, answered_by = ?, answered_name = ?, comment_id = ?, closed_at = ? WHERE id = ?`,
			x.State, x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName, x.CommentID, x.ClosedAt, x.ID); err != nil {
			return err
		}
		return s.publishQuestionTalksChanged(ctx, q, x.ID)
	})
	return x, err
}

// DecidePlanByIDAsAgent decides on a specific plan ID as an authorized agent.
func (s *Service) DecidePlanByIDAsAgent(ctx context.Context, a Actor, questionID, decision, words, toUserID string) (Question, error) {
	var issueID string
	if err := s.DB.Q().Get(ctx, &issueID, `SELECT issue_id FROM questions WHERE id = ?`, questionID); err != nil {
		return Question{}, orNotFound(err)
	}
	return s.DecidePlanAsAgent(ctx, a, issueID, decision, words, toUserID)
}

// What became of the plan that an issue needs, or has anyway.
const (
	planNeeded   = "needed"
	planWaiting  = "waiting"
	planApproved = "approved"
	planSentBack = "sent_back"
)

// planState is what holds for the plan of an issue, or empty when there is none and none
// is needed. A plan that was taken back or closed counts as none. Once one is approved
// that stays so, whatever follows.
func planState(ctx context.Context, q *store.Q, is Issue) (string, error) {
	var plans []Question
	if err := q.Select(ctx, &plans, `SELECT state, approved FROM questions WHERE issue_id = ? AND kind = 'plan' AND state IN ('open', 'answered') ORDER BY id DESC`, is.ID); err != nil {
		return "", err
	}
	for _, x := range plans {
		if x.Approved != nil && *x.Approved {
			return planApproved, nil
		}
	}
	if len(plans) > 0 {
		if plans[0].State == "open" {
			return planWaiting, nil
		}
		return planSentBack, nil
	}
	var needed bool
	err := q.Get(ctx, &needed, `SELECT plan_first_at IS NOT NULL AND plan_first_at <= ? FROM issue_types WHERE id = ?`, is.takenAt(), is.TypeID)
	if err == nil && needed {
		return planNeeded, nil
	}
	return "", err
}

// takenAt is when the agent of an issue took it. For one that no agent has it lies after
// everything else, so all rules hold for it.
func (is Issue) takenAt() int64 {
	if is.ClaimedAt == nil {
		return math.MaxInt64
	}
	return *is.ClaimedAt
}

// LastQuestion is the newest question of an issue that the caller has read, or nil. A plan
// that came after it does not count.
func (s *Service) LastQuestion(ctx context.Context, is Issue) (*Question, error) {
	found, err := selectQuestions(ctx, s.DB.Q(), `WHERE issue_id = ? AND kind = 'question' ORDER BY id DESC LIMIT 1`, is.ID)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// PlanState tells an agent how it stands with the plan of an issue: needed, waiting,
// approved, sent_back, or empty.
func (s *Service) PlanState(ctx context.Context, is Issue) (string, error) {
	state, err := planState(ctx, s.DB.Q(), is)
	if state == planNeeded && is.ResolvedAt != nil {
		state = ""
	}
	return state, err
}

const codePlanNeeded = "plan_needed"

// planHolds keeps an agent from handing in or finishing an issue whose type asks for a
// plan first, while no person has approved one, and from giving it another type because of
// that. before is nil for a new issue. It is called when the status or the type changes.
func planHolds(ctx context.Context, q *store.Q, a Actor, before *Issue, is Issue) error {
	if a.Kind != "agent" && !a.forAgent {
		return nil
	}
	was := is
	if before != nil {
		was = *before
	}
	retyped := is.TypeID != was.TypeID
	var first bool
	if err := q.Get(ctx, &first, `SELECT EXISTS (SELECT 1 FROM issue_types WHERE plan_first_at <= ? AND (id = ? OR id = ?))`, was.takenAt(), was.TypeID, is.TypeID); err != nil || !first {
		return err
	}
	var to struct {
		Name     string `db:"name"`
		Category string `db:"category"`
		Waits    bool   `db:"waits_for_person"`
	}
	if err := q.Get(ctx, &to, `SELECT name, category, waits_for_person FROM statuses WHERE id = ?`, is.StatusID); err != nil {
		return err
	}
	moves := before == nil || is.StatusID != was.StatusID
	// Another type is no way around a plan either: not away from one that needs it, and not
	// to one once the issue is where only a plan leads.
	held := (moves || retyped) && (to.Category == "done" || to.Waits)
	if moves && !held && before != nil && to.Category == inProgress {
		category, err := statusCategory(ctx, q, was.StatusID)
		if err != nil {
			return err
		}
		held = category == inProgress
	}
	if !held && retyped {
		if err := q.Get(ctx, &held, `SELECT EXISTS (SELECT 1 FROM issue_types WHERE plan_first_at <= ? AND id = ?)`, was.takenAt(), was.TypeID); err != nil {
			return err
		}
	}
	if !held {
		return nil
	}
	state, err := planState(ctx, q, was)
	if err != nil || state == planApproved {
		return err
	}
	what := "The issue cannot go to " + QuoteName(to.Name)
	switch {
	case before == nil:
		return fail(http.StatusConflict, codePlanNeeded, "A new issue cannot go to "+QuoteName(to.Name)+" before a person has approved a plan for it. Create it with another status first, then hand one in")
	case is.ProjectID != was.ProjectID:
		what = "The issue cannot go to another project"
	case !moves || retyped && to.Category != "done" && !to.Waits:
		what = "The issue cannot get another type"
	}
	next := map[string]string{
		planWaiting:  "Its plan waits for a person. Do not go on before that",
		planSentBack: "Its plan was sent back. Hand in another one",
	}[state]
	if before != nil && was.ResolvedAt != nil {
		next = "It is finished, so a person has to do that"
	}
	return fail(http.StatusConflict, codePlanNeeded, what+" before a person has approved a plan for it. "+firstNonEmpty(next, "Hand one in"))
}

// WithdrawQuestion takes a question back that the caller asked and nobody has
// answered yet.
func (s *Service) WithdrawQuestion(ctx context.Context, a Actor, id string) (Question, error) {
	return s.endQuestion(ctx, a, id, func(q *store.Q, p Project, x *Question) error {
		if own, err := a.owns(ctx, q, x.AskedBy); err != nil {
			return err
		} else if !own {
			return fail(http.StatusForbidden, "forbidden", "Only the agent that asked can take the question back")
		}
		if err := x.stillOpen(); err != nil {
			return err
		}
		x.State = "withdrawn"
		if err := turnAgent(ctx, q, x.IssueID, agentWorking); err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, x.IssueID)
		if err != nil {
			return err
		}
		// Another name of the agent can have taken it back.
		if deref(is.AssigneeID) == a.UserID {
			if err := agentAlive(ctx, q, a, &is); err != nil {
				return err
			}
		}
		var kind *string
		if x.Kind == kindPlan {
			kind = optional(kindPlan)
		}
		return s.record(ctx, q, a, issueEvent(p, x.IssueID, "agent.withdrew").changed("", kind, &x.ID))
	})
}

// endQuestion loads a question with its issue locked, so that nobody else ends
// it at the same time, and saves what end makes of it.
func (s *Service) endQuestion(ctx context.Context, a Actor, id string, end func(q *store.Q, p Project, x *Question) error) (Question, error) {
	var x Question
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		load := func() error {
			found, err := selectQuestions(ctx, q, `WHERE id = ?`, id)
			if err == nil && len(found) == 0 {
				err = errNotFound
			}
			if err == nil {
				x = found[0]
			}
			return err
		}
		if err := load(); err != nil {
			return err
		}
		is, acc, err := s.issue(ctx, q, a, x.IssueID, canWrite)
		if err != nil {
			return err
		}
		// Again, because the first read was made before the issue was locked.
		if err := load(); err != nil {
			return err
		}
		if x.State == "closed" && deref(is.AgentState) == agentStopped {
			return fail(http.StatusConflict, codeStopped, "The work on "+is.Key+" was stopped")
		}
		if err := end(q, acc.Project, &x); err != nil {
			return err
		}
		now := store.Now()
		x.ClosedAt = &now
		if err := q.Exec(ctx, `UPDATE questions SET state = ?, answer = ?, approved = ?, answered_by = ?, answered_name = ?, comment_id = ?, closed_at = ? WHERE id = ?`,
			x.State, x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName, x.CommentID, x.ClosedAt, x.ID); err != nil {
			return err
		}
		return s.publishQuestionTalksChanged(ctx, q, x.ID)
	})
	return x, err
}

func (x Question) stillOpen() error {
	switch {
	case x.State == "open":
		return nil
	case x.Kind == kindPlan && x.State == "answered":
		return fail(http.StatusConflict, "wrong_state", "Somebody has decided about the plan already")
	case x.Kind == kindPlan:
		return fail(http.StatusConflict, "wrong_state", "The plan no longer waits for anybody")
	case x.State == "answered":
		return fail(http.StatusConflict, "wrong_state", "The question has an answer already")
	}
	return fail(http.StatusConflict, "wrong_state", "The question is no longer open")
}

// turnAgent lets an agent wait, or work again. It keeps the issue.
func turnAgent(ctx context.Context, q *store.Q, issueID, state string) error {
	return q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ? WHERE id = ?`, state, store.Now(), issueID)
}
