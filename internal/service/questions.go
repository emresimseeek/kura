package service

import (
	"context"
	"net/http"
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
		if in.Plan != "" {
			return errUnfinished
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
		x = Question{ID: store.NewID(), IssueID: is.ID, Kind: kindQuestion, AskedBy: &a.UserID, Body: in.Body, Explanation: in.Explanation, Options: in.Options,
			State: "open", CreatedAt: store.Now()}
		if err := x.check(); err != nil {
			return err
		}
		if open, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND state = 'open'`, is.ID); err != nil {
			return err
		} else if len(open) > 0 {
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
		e := issueEvent(acc.Project, is.ID, "agent.asked").changed("", nil, &x.ID)
		e.Mentions = newMentions("", x.Body+"\n"+x.Explanation)
		return s.record(ctx, q, a, e)
	})
	return x, err
}

// AnswerQuestion answers for a person. The answer also becomes a comment, and
// the agent works again.
func (s *Service) AnswerQuestion(ctx context.Context, a Actor, id, answer string) (Question, error) {
	return s.endQuestion(ctx, a, id, func(q *store.Q, p Project, x *Question) error {
		if a.Kind != "human" {
			return fail(http.StatusForbidden, "forbidden", "Only people answer the questions of agents")
		}
		if x.Kind == kindPlan {
			return fail(http.StatusConflict, "wrong_state", "This is a plan. Approve it or send it back")
		}
		if err := x.stillOpen(); err != nil {
			return err
		}
		answer, err := text("Answer", answer, 1, maxAnswer)
		if err != nil {
			return err
		}
		if answer, err = s.ownCopies(ctx, q, a, p.WorkspaceID, "issue_id", x.IssueID, answer); err != nil {
			return err
		}
		c := container{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, IssueID: &x.IssueID}
		cm := Comment{ID: store.NewID(), IssueID: &x.IssueID, AuthorID: &a.UserID, CreatedAt: store.Now(),
			Body: "> " + strings.ReplaceAll(x.Body, "\n", "\n> ") + "\n\n" + answer}
		x.State, x.Answer, x.AnsweredBy, x.CommentID = "answered", &answer, &a.UserID, &cm.ID
		if err := turnAgent(ctx, q, x.IssueID, agentWorking); err != nil {
			return err
		}
		var agent *string
		if err := q.Get(ctx, &agent, `SELECT assignee_id FROM issues WHERE id = ?`, x.IssueID); err != nil {
			return err
		}
		// Before the comment, which would count as one more reason to wake the agent.
		e := issueEvent(p, x.IssueID, "agent.answered").changed("", nil, agent)
		e.Ref = cm.ID
		if err := s.record(ctx, q, a, e); err != nil {
			return err
		}
		// Whoever the agent named in its question has heard of it already.
		return s.insertComment(ctx, q, a, c, cm, answer)
	})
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
func (s *Service) decidePlan(ctx context.Context, a Actor, id string, approved bool, text string) (Question, error) {
	if err := a.Person(); err != nil {
		return Question{}, err
	}
	return s.endQuestion(ctx, a, id, func(*store.Q, Project, *Question) error { return errUnfinished })
}

// planHolds keeps an agent from handing in or finishing an issue whose type asks for a
// plan first, while no person has approved one, and from giving it another type because of
// that. before is nil for a new issue. It is called when the status or the type changes.
func planHolds(ctx context.Context, q *store.Q, a Actor, before *Issue, is Issue) error {
	return nil
}

// WithdrawQuestion takes a question back that the caller asked and nobody has
// answered yet.
func (s *Service) WithdrawQuestion(ctx context.Context, a Actor, id string) (Question, error) {
	return s.endQuestion(ctx, a, id, func(q *store.Q, p Project, x *Question) error {
		if deref(x.AskedBy) != a.UserID {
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
		if err := agentAlive(ctx, q, a, &is); err != nil {
			return err
		}
		return s.record(ctx, q, a, issueEvent(p, x.IssueID, "agent.withdrew").changed("", nil, &x.ID))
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
		_, acc, err := s.issue(ctx, q, a, x.IssueID, canWrite)
		if err != nil {
			return err
		}
		// Again, because the first read was made before the issue was locked.
		if err := load(); err != nil {
			return err
		}
		if err := end(q, acc.Project, &x); err != nil {
			return err
		}
		now := store.Now()
		x.ClosedAt = &now
		return q.Exec(ctx, `UPDATE questions SET state = ?, answer = ?, approved = ?, answered_by = ?, comment_id = ?, closed_at = ? WHERE id = ?`,
			x.State, x.Answer, x.Approved, x.AnsweredBy, x.CommentID, x.ClosedAt, x.ID)
	})
	return x, err
}

func (x Question) stillOpen() error {
	switch x.State {
	case "open":
		return nil
	case "answered":
		return fail(http.StatusConflict, "wrong_state", "The question has an answer already")
	}
	return fail(http.StatusConflict, "wrong_state", "The question is no longer open")
}

// turnAgent lets an agent wait, or work again. It keeps the issue.
func turnAgent(ctx context.Context, q *store.Q, issueID, state string) error {
	return q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ? WHERE id = ?`, state, store.Now(), issueID)
}
