package service

import (
	"context"
	"net/http"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	askingSide = "asker"
	askedSide  = "target"
)

// NoteOnQuestion adds news to the conversation of a question, from the side it does not
// wait for, or from both once it has an answer or was closed. It asks for nothing: who the
// question waits for and its state stay as they are, and the other side is told.
func (s *Service) NoteOnQuestion(ctx context.Context, a Actor, id, words string) (Question, error) {
	if a.outsideConfined() {
		return Question{}, errOutsideScope
	}
	var x Question
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var (
			p   Project
			is  *Issue
			err error
		)
		if x, p, is, err = s.lockQuestionForAccess(ctx, q, a, id, canWrite); err != nil {
			return err
		}
		if x.Kind == kindPlan {
			return fail(http.StatusConflict, "wrong_state", "This is a plan. Comment on the issue instead")
		}
		if isPersonReportQuestion(x) {
			return fail(http.StatusForbidden, "forbidden", "Only the report sender can answer this question")
		}
		if x.State == "withdrawn" {
			return fail(http.StatusConflict, "wrong_state", "The question was taken back. Ask a new one")
		}
		side, err := questionSide(ctx, q, a, p, x)
		if err != nil {
			return err
		}
		if side == "" {
			return fail(http.StatusForbidden, "forbidden", "Only who asked and who was asked can add to this question")
		}
		if x.State == "open" && x.WaitsForAsker == (side == askingSide) {
			alreadyAnswered := false
			if isWaitForAll(x) && side == askedSide {
				owner, err := userHumanOwner(ctx, q, a.UserID)
				if err != nil {
					return err
				}
				if idx := receiverRowIndex(x, owner); idx >= 0 && x.Receivers[idx].Answer != nil {
					alreadyAnswered = true
				}
			}
			if !alreadyAnswered {
				return fail(http.StatusConflict, "waits_for_you", "This question waits for your side. Answer it instead, or ask back")
			}
		}
		if words, err = text("Message", cleanAgentText(a, words), 1, maxAnswer); err != nil {
			return err
		}
		author := a.UserID
		if a.Kind == "agent" {
			if err := checkAgentTextLimit(ctx, q, x.ID); err != nil {
				return err
			}
			if author, err = mainAgent(ctx, q, a.UserID); err != nil {
				return err
			}
		}
		askerOwner, receivers, err := questionParties(ctx, q, x)
		if err != nil {
			return err
		}
		other, tell := askingSide, []string{deref(x.AskedBy)}
		reader := deref(x.AskedBy)
		if x.IssueID == nil {
			tell = append(tell, askerOwner)
		}
		if side == askingSide {
			other, tell, reader = askedSide, slices.Clone(receivers), ""
			// Before the answer the agents of the person hear it with the question itself.
			if x.State != "open" {
				tell = append(tell, deref(x.AnsweredBy))
				if seenBy, err := userHumanOwner(ctx, q, deref(x.SeenBy)); err != nil {
					return err
				} else if seenBy != "" && slices.Contains(receivers, seenBy) {
					tell = append(tell, *x.SeenBy)
				}
				for _, r := range x.Receivers {
					if r.SeenBy == nil || *r.SeenBy == "" {
						continue
					}
					if seenBy, err := userHumanOwner(ctx, q, *r.SeenBy); err != nil {
						return err
					} else if seenBy != "" && slices.Contains(receivers, seenBy) {
						tell = append(tell, *r.SeenBy)
					}
				}
				if len(receivers) == 0 {
					reader = deref(x.AnsweredBy)
				}
			}
		}
		if x.AskedTalk == nil || other == askedSide {
			if deaf, err := isRunnerAgent(ctx, q, reader); err != nil {
				return err
			} else if deaf {
				return fail(http.StatusConflict, "not_reached", "That agent works on a runner and does not read this conversation. Name it in a comment on the issue, which starts it")
			}
		}
		preCount, _, err := receiverTextCountAndLastAt(ctx, q, x.ID)
		if err != nil {
			return err
		}
		preItem := questionMailItem(x.ID, preCount)
		qt := QuestionText{ID: store.NewID(), QuestionID: x.ID, AuthorID: &author, Body: words, CreatedAt: store.Now()}
		if err := insertQuestionText(ctx, q, qt); err != nil {
			return err
		}
		if err := s.recordWakeWriter(ctx, q, a, x.ID, ""); err != nil {
			return err
		}
		if err := s.markConversationOpened(ctx, q, a, x.ID, "", preItem); err != nil {
			return err
		}
		x.Texts = append(x.Texts, qt)
		x.AddedText = &qt
		if err := s.record(ctx, q, a, Event{
			WorkspaceID: p.WorkspaceID, ProjectID: &p.ID, IssueID: x.IssueID,
			Kind: "question.noted", OldValue: optional(other), NewValue: &x.ID,
			Tell: uniqueNonEmpty(tell),
		}); err != nil {
			return err
		}
		if other == askingSide && x.AskedTalk != nil {
			outside, err := s.questionSenderOutside(ctx, q, a, p.WorkspaceID)
			if err != nil {
				return err
			}
			if err := s.deliverQuestionTalkUpdate(ctx, q, p, is, x, author, "News on a question", words, outside, false, false); err != nil {
				return err
			}
		}
		s.mailArrived(q, append([]string{askerOwner}, receivers...)...)
		return s.publishQuestionTalksChanged(ctx, q, x.ID)
	})
	return x, err
}

// questionSide tells for which side of a question a may write, also when it is no longer
// open: the one that asked, the one that was asked, or "" for neither.
func questionSide(ctx context.Context, q *store.Q, a Actor, p Project, x Question) (string, error) {
	askerOwner, receivers, err := questionParties(ctx, q, x)
	if err != nil {
		return "", err
	}
	isReceiver := func(uid string) bool { return slices.Contains(receivers, uid) }
	if a.Kind == "human" {
		switch {
		case a.UserID == askerOwner && len(receivers) > 0 && !isReceiver(askerOwner):
			return askingSide, nil
		case x.IssueID != nil || isReceiver(a.UserID):
			return askedSide, nil
		}
		return "", nil
	}
	if a.Kind != "agent" || !a.allows(ScopeWrite) {
		return "", nil
	}
	works := a.agentType == agentProgram
	if a.JobID != "" {
		if works, err = callerHasActiveJobInProject(ctx, q, a, p.ID); err != nil {
			return "", err
		}
	}
	if !works {
		return "", nil
	}
	for _, own := range []struct{ id, side string }{{deref(x.AskedBy), askingSide}, {deref(x.AnsweredBy), askedSide}} {
		if own.id == "" {
			continue
		}
		if same, err := sameAgent(ctx, q, a.UserID, own.id); err != nil {
			return "", err
		} else if same {
			return own.side, nil
		}
	}
	if direct, err := isOwnerDirectCaller(ctx, q, a, p.ID); err != nil || !direct {
		return "", err
	}
	owner, err := userHumanOwner(ctx, q, a.UserID)
	if err != nil || owner == "" {
		return "", err
	}
	answeredBy, err := userHumanOwner(ctx, q, deref(x.AnsweredBy))
	switch {
	case err != nil:
		return "", err
	case isReceiver(owner), len(receivers) == 0 && !hasExplicitReceivers(x) && owner == answeredBy:
		return askedSide, nil
	case owner == askerOwner:
		return askingSide, nil
	}
	return "", nil
}

func isRunnerAgent(ctx context.Context, q *store.Q, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE id = ? AND kind = 'agent' AND program_of IS NULL AND agent_type <> 'program'`, userID)
	return n > 0, err
}
