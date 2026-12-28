package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const talkQuestionIDPrefix = "q-"

// talkQuestionOwnerJoins joins a talk_questions row (tq) through its live question (x)
// and issue (i) to the asking agent's owner (ow).
const talkQuestionOwnerJoins = `
	LEFT JOIN users u ON u.id = x.asked_by
	LEFT JOIN users m ON m.id = u.program_of
	LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)`

// talkQuestionVisibleSQL holds when a linked question still belongs in its chat:
// either standalone in the same project, or on a live issue in the same project,
// with no named receivers or with the asking agent's owner among them.
var talkQuestionVisibleSQL = `((x.issue_id IS NULL AND x.project_id = tq.project_id) OR (i.deleted_at IS NULL AND i.project_id = tq.project_id)) AND ((NOT ` + questionHasReceiversSQL("x") + ` AND x.to_user IS NULL) OR ` + questionMatchesReceiverSQL("x", "ow.id") + `)`

func prefixedColumns(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i, part := range parts {
		parts[i] = alias + "." + strings.TrimSpace(part)
	}
	return strings.Join(parts, ", ")
}

// questionNeedsPerson reports whether x currently waits only for a person.
func questionNeedsPerson(p Project, is *Issue, x Question, hasAbove bool) bool {
	if x.ForPerson || is == nil {
		return true
	}
	if x.Kind == kindPlan {
		return is.PlanPerson || p.AgentsPlans != answerAbove || !hasAbove
	}
	return p.AgentsAnswer != answerAbove || !hasAbove
}

// chooseQuestionTalkAgent selects the agent whose project chat receives a question
// or plan waiting for a person: the direct parent in the owner's project team tree
// when one exists, otherwise the asking agent itself. Returns ok=false when no chat
// applies (no owner, no asking agent, or an agent above may still answer or decide).
func chooseQuestionTalkAgent(ctx context.Context, q *store.Q, p Project, is *Issue, x Question) (agentID string, ok bool, err error) {
	if x.AskedBy == nil || *x.AskedBy == "" {
		return "", false, nil
	}
	askedMain, err := mainAgent(ctx, q, *x.AskedBy)
	if err != nil || askedMain == "" {
		return "", false, err
	}
	owner, err := agentOwner(ctx, q, askedMain)
	if err != nil || owner == "" {
		return "", false, err
	}
	receivers := questionReceivers(x)
	if len(receivers) > 0 && !slices.Contains(receivers, owner) {
		return "", false, nil
	}
	target := askedMain
	hasAbove := false
	var parentAgentID string
	err = q.Get(ctx, &parentAgentID, `SELECT par.agent_id
		FROM team_nodes n
		JOIN team_nodes par ON par.id = n.parent_id AND par.project_id = n.project_id AND par.team_of = n.team_of
		WHERE n.project_id = ? AND n.agent_id = ? AND n.team_of = ?`, p.ID, askedMain, owner)
	if err != nil && !store.NotFound(err) {
		return "", false, err
	}
	if err == nil && parentAgentID != "" {
		parentMain, err := mainAgent(ctx, q, parentAgentID)
		if err != nil {
			return "", false, err
		}
		if parentMain != "" {
			parentOwner, err := agentOwner(ctx, q, parentMain)
			if err != nil {
				return "", false, err
			}
			if parentOwner == owner {
				target = parentMain
				hasAbove = true
			}
		}
	}
	if !questionNeedsPerson(p, is, x, hasAbove) {
		return "", false, nil
	}
	return target, true, nil
}

// ensureTalkRow returns the talk ID for (projectID, agentID), creating an empty
// project_talks row without starting any job when it does not exist yet.
func ensureTalkRow(ctx context.Context, q *store.Q, projectID, agentID string, now int64) (string, error) {
	var talkID string
	err := q.Get(ctx, &talkID, `SELECT id FROM project_talks WHERE project_id = ? AND agent_id = ?`, projectID, agentID)
	if err == nil {
		return talkID, nil
	}
	if !store.NotFound(err) {
		return "", err
	}
	newID := store.NewID()
	if err := q.Exec(ctx, `INSERT INTO project_talks (id, project_id, agent_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (project_id, agent_id) DO NOTHING`, newID, projectID, agentID, now, now); err != nil {
		return "", err
	}
	if err := q.Get(ctx, &talkID, `SELECT id FROM project_talks WHERE project_id = ? AND agent_id = ?`, projectID, agentID); err != nil {
		return "", err
	}
	return talkID, nil
}

// syncQuestionTalkEntry links an open question or plan to the chosen chat when it
// waits for a person. It never stores a copy of the text or starts an agent job.
func (s *Service) syncQuestionTalkEntry(ctx context.Context, q *store.Q, p Project, is *Issue, x Question) error {
	if x.State != "open" {
		return nil
	}
	targetAgent, ok, err := chooseQuestionTalkAgent(ctx, q, p, is, x)
	if err != nil {
		return err
	}
	if !ok {
		// Refresh an existing chat if a previously linked question was passed on to someone else.
		return s.publishQuestionTalksChanged(ctx, q, x.ID)
	}
	now := s.clock().UnixMilli()
	talkID, err := ensureTalkRow(ctx, q, p.ID, targetAgent, now)
	if err != nil {
		return err
	}
	var issueID *string
	if is != nil {
		issueID = &is.ID
	}
	n, err := q.ExecN(ctx, `INSERT INTO talk_questions (question_id, talk_id, project_id, issue_id, created_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (question_id) DO NOTHING`, x.ID, talkID, p.ID, issueID, now)
	if err != nil || n == 0 {
		return err
	}
	if err := q.Exec(ctx, `UPDATE project_talks SET unread = TRUE, updated_at = CASE WHEN updated_at < ? THEN ? ELSE updated_at END WHERE id = ?`,
		now, now, talkID); err != nil {
		return err
	}
	return s.publishTalkChanged(ctx, q, p.ID, talkID)
}

// syncOpenPlanTalkEntry links an issue's open plan to its chat when plan_person is turned on.
func (s *Service) syncOpenPlanTalkEntry(ctx context.Context, q *store.Q, p Project, is Issue) error {
	if !is.PlanPerson {
		return nil
	}
	open, err := selectQuestions(ctx, q, `WHERE issue_id = ? AND kind = ? AND state = 'open' AND holds`, is.ID, kindPlan)
	if err != nil || len(open) == 0 {
		return err
	}
	return s.syncQuestionTalkEntry(ctx, q, p, &is, open[0])
}

type talkRef struct {
	ProjectID string `db:"project_id"`
	TalkID    string `db:"talk_id"`
}

func (s *Service) publishTalkRefs(ctx context.Context, q *store.Q, refs []talkRef) error {
	seen := make(map[string]bool, len(refs))
	for _, r := range refs {
		if r.TalkID == "" || seen[r.TalkID] {
			continue
		}
		seen[r.TalkID] = true
		if err := s.publishTalkChanged(ctx, q, r.ProjectID, r.TalkID); err != nil {
			return err
		}
	}
	return nil
}

// publishQuestionTalksChanged notifies the chat holding questionID, if any.
func (s *Service) publishQuestionTalksChanged(ctx context.Context, q *store.Q, questionID string) error {
	var refs []talkRef
	if err := q.Select(ctx, &refs, `SELECT project_id, talk_id FROM talk_questions WHERE question_id = ?`, questionID); err != nil || len(refs) == 0 {
		return err
	}
	return s.publishTalkRefs(ctx, q, refs)
}

// deliverQuestionTalkUpdate appends a question answer, correction, plan decision,
// ask-back, or close notice to the runner agent chat where the question was asked.
func (s *Service) deliverQuestionTalkUpdate(ctx context.Context, q *store.Q, p Project, is *Issue, x Question, authorID, heading, detail string, outside, outsideJob, late bool) error {
	if x.AskedTalk == nil || *x.AskedTalk == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString(heading)
	if is != nil && is.Key != "" {
		fmt.Fprintf(&b, " (%s)", is.Key)
	}
	fmt.Fprintf(&b, " [question %s]", x.ID)
	if detail != "" {
		b.WriteString(":\n")
		b.WriteString(detail)
	}
	meta := talkInputMeta{Late: late}
	if is != nil {
		meta.IssueID = is.ID
		meta.IssueKey = is.Key
	}
	now := s.clock().UnixMilli()
	_, _, _, err := s.deliverTalkInput(ctx, q, *x.AskedTalk, p.ID, authorID, inputKindTalkAgentAnswer, b.String(), outside, outsideJob, meta, now, false)
	return err
}

// closeQuestionsAndPublish ends open questions for issues matching where, records
// question.closed inbox entries for their asking agents, delivers close notices to
// any asking chat, refreshes linked chats, and wakes mailbox waiters on both sides.
func (s *Service) closeQuestionsAndPublish(ctx context.Context, q *store.Q, reason, where string, args ...any) error {
	holdSQL := ""
	if reason != closedIssueFinished {
		holdSQL = " AND x.holds"
	}
	var refs []talkRef
	if err := q.Select(ctx, &refs, `SELECT tq.project_id, tq.talk_id FROM talk_questions tq
		JOIN questions x ON x.id = tq.question_id
		WHERE x.state = 'open'`+holdSQL+` AND x.issue_id IN (SELECT id FROM issues WHERE `+where+`)`, args...); err != nil {
		return err
	}
	var closedRows []struct {
		ID          string  `db:"id"`
		IssueID     string  `db:"issue_id"`
		IssueKey    string  `db:"issue_key"`
		ProjectID   string  `db:"project_id"`
		WorkspaceID string  `db:"workspace_id"`
		AskedBy     *string `db:"asked_by"`
		ToUser      *string `db:"to_user"`
		AskedTalk   *string `db:"asked_talk"`
		AskerOwner  *string `db:"asker_owner"`
	}
	if err := q.Select(ctx, &closedRows, `SELECT x.id, x.issue_id, p.key || '-' || i.number AS issue_key,
		i.project_id, p.workspace_id, x.asked_by, x.to_user, x.asked_talk,
		CASE WHEN u.id IS NOT NULL THEN COALESCE(u.owner_id, m.owner_id, u.id) END AS asker_owner
		FROM questions x
		JOIN issues i ON i.id = x.issue_id
		JOIN projects p ON p.id = i.project_id
		LEFT JOIN users u ON u.id = x.asked_by
		LEFT JOIN users m ON m.id = u.program_of
		WHERE x.state = 'open'`+holdSQL+` AND x.issue_id IN (SELECT id FROM issues WHERE `+where+`)`, args...); err != nil {
		return err
	}
	if err := closeQuestions(ctx, q, reason, where, args...); err != nil {
		return err
	}
	closedIDs := make([]string, len(closedRows))
	for i, r := range closedRows {
		closedIDs[i] = r.ID
	}
	receiversByQ := map[string][]string{}
	hasExplicit := map[string]bool{}
	if len(closedIDs) > 0 {
		var rRows []struct {
			QuestionID string  `db:"question_id"`
			UserID     *string `db:"user_id"`
		}
		if err := q.SelectIn(ctx, &rRows, `SELECT question_id, user_id FROM question_receivers WHERE question_id IN (?)`, closedIDs); err != nil {
			return err
		}
		for _, rr := range rRows {
			hasExplicit[rr.QuestionID] = true
			if rr.UserID != nil && *rr.UserID != "" {
				receiversByQ[rr.QuestionID] = append(receiversByQ[rr.QuestionID], *rr.UserID)
			}
		}
	}
	var wake []string
	wokenIssues := map[string]bool{}
	for _, r := range closedRows {
		if hasExplicit[r.ID] {
			wake = append(wake, receiversByQ[r.ID]...)
		} else {
			wake = append(wake, deref(r.ToUser))
		}
		wake = append(wake, deref(r.AskerOwner), deref(r.AskedBy))
		pid, iid, qid := r.ProjectID, r.IssueID, r.ID
		if reason != closedIssueFinished && !wokenIssues[iid] {
			wokenIssues[iid] = true
			if err := s.wakeMergedMoveRepos(ctx, q, iid); err != nil {
				return err
			}
		}
		if r.AskedBy != nil && *r.AskedBy != "" {
			e := Event{
				WorkspaceID: r.WorkspaceID,
				ProjectID:   &pid,
				IssueID:     &iid,
				Kind:        "question.closed",
				Field:       "closed_reason",
				OldValue:    optional(reason),
				NewValue:    &qid,
				BySystem:    true,
				Tell:        []string{*r.AskedBy},
			}
			if err := s.record(ctx, q, systemActor, e); err != nil {
				return err
			}
		}
		if r.AskedTalk != nil && *r.AskedTalk != "" {
			is := &Issue{ID: iid, Key: r.IssueKey}
			qx := Question{ID: qid, AskedTalk: r.AskedTalk}
			if err := s.deliverQuestionTalkUpdate(ctx, q, Project{ID: pid, WorkspaceID: r.WorkspaceID}, is, qx, "", "Question closed ("+reason+")", "", false, false, false); err != nil {
				return err
			}
		}
	}
	s.mailArrived(q, wake...)
	return s.publishTalkRefs(ctx, q, refs)
}

// MarkTalkRead clears the unread flag of the caller's project chat and broadcasts talk.changed.
func (s *Service) MarkTalkRead(ctx context.Context, a Actor, projectID, agentID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canRead)
		if err != nil {
			return err
		}
		main, err := mainAgent(ctx, q, agentID)
		if err != nil {
			return err
		}
		if err := canReadTalk(ctx, q, a, acc, main); err != nil {
			return err
		}
		var talk struct {
			ID     string `db:"id"`
			Unread bool   `db:"unread"`
		}
		err = q.Get(ctx, &talk, `SELECT id, unread FROM project_talks WHERE project_id = ? AND agent_id = ?`, projectID, main)
		if store.NotFound(err) {
			_, err = noTalkYet[ProjectTalk](ctx, q, projectID, main)
			return err
		}
		if err != nil || !talk.Unread {
			return err
		}
		if err := q.Exec(ctx, `UPDATE project_talks SET unread = FALSE WHERE id = ?`, talk.ID); err != nil {
			return err
		}
		return s.publishTalkChanged(ctx, q, projectID, talk.ID)
	})
}

// loadTalkOpenQuestionsMap counts visible open linked questions and plans per talk in one query.
func loadTalkOpenQuestionsMap(ctx context.Context, q *store.Q, talkIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(talkIDs))
	if len(talkIDs) == 0 {
		return out, nil
	}
	var f filter
	f.in("tq.talk_id", talkIDs)
	f.add("x.state = 'open'")
	f.add(talkQuestionVisibleSQL)
	var rows []struct {
		TalkID string `db:"talk_id"`
		Count  int    `db:"n"`
	}
	if err := q.Select(ctx, &rows, `SELECT tq.talk_id, COUNT(*) AS n
		FROM talk_questions tq
		JOIN questions x ON x.id = tq.question_id
		LEFT JOIN issues i ON i.id = x.issue_id`+talkQuestionOwnerJoins+`
		WHERE `+f.String()+`
		GROUP BY tq.talk_id`, f.args...); err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.TalkID] = r.Count
	}
	return out, nil
}

// fillNeedTalkAgents sets TalkAgentID on question and plan needs whose chat belongs to the caller.
func fillNeedTalkAgents(ctx context.Context, q *store.Q, callerID string, items []Need) error {
	var qIDs []string
	for _, n := range items {
		if n.Question != nil && oneOf(n.Reason, kindQuestion, kindPlan) {
			qIDs = append(qIDs, n.Question.ID)
		}
	}
	if len(qIDs) == 0 {
		return nil
	}
	var f filter
	f.in("tq.question_id", qIDs)
	f.add("ag.owner_id = ?", callerID)
	f.add(talkQuestionVisibleSQL)
	var rows []struct {
		QuestionID string `db:"question_id"`
		AgentID    string `db:"agent_id"`
	}
	if err := q.Select(ctx, &rows, `SELECT tq.question_id, t.agent_id
		FROM talk_questions tq
		JOIN project_talks t ON t.id = tq.talk_id
		JOIN users ag ON ag.id = t.agent_id
		JOIN questions x ON x.id = tq.question_id
		LEFT JOIN issues i ON i.id = x.issue_id`+talkQuestionOwnerJoins+`
		WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	byQ := make(map[string]string, len(rows))
	for _, r := range rows {
		byQ[r.QuestionID] = r.AgentID
	}
	for i := range items {
		if items[i].Question != nil {
			items[i].TalkAgentID = byQ[items[i].Question.ID]
		}
	}
	return nil
}

// loadTalkQuestionMessages reads live question and plan entries linked to talkID.
func loadTalkQuestionMessages(ctx context.Context, q *store.Q, talkID, before string, hasAnchor bool, anchorAt int64, anchorID string) ([]TalkMessage, error) {
	f := filter{}
	f.add("tq.talk_id = ?", talkID)
	f.add(talkQuestionVisibleSQL)
	if before != "" && hasAnchor {
		f.add("tq.created_at <= ?", anchorAt)
	}
	var rows []struct {
		EntryAt        int64   `db:"entry_at"`
		IssueKey       string  `db:"issue_key"`
		AskedKind      string  `db:"asked_kind"`
		AskedName      string  `db:"asked_name"`
		AskedOwnerName *string `db:"asked_owner_name"`
		Question
	}
	err := q.Select(ctx, &rows, `SELECT tq.created_at AS entry_at,
		COALESCE(p.key || '-' || i.number, '') AS issue_key,
		COALESCE(u.kind, '') AS asked_kind, COALESCE(u.name, '') AS asked_name,
		CASE WHEN u.kind = 'agent' THEN ow.name END AS asked_owner_name,
		`+prefixedColumns("x", questionColumns)+`
		FROM talk_questions tq
		JOIN questions x ON x.id = tq.question_id
		LEFT JOIN issues i ON i.id = x.issue_id
		LEFT JOIN projects p ON p.id = COALESCE(i.project_id, x.project_id)`+talkQuestionOwnerJoins+`
		WHERE `+f.String()+`
		ORDER BY tq.created_at DESC, tq.question_id DESC LIMIT 200`, f.args...)
	if err != nil {
		return nil, err
	}
	out := make([]TalkMessage, 0, len(rows))
	var qs []*Question
	for _, r := range rows {
		msgID := talkQuestionIDPrefix + r.ID
		if before != "" {
			if hasAnchor {
				if r.EntryAt > anchorAt || (r.EntryAt == anchorAt && msgID >= anchorID) {
					continue
				}
			} else if msgID >= before {
				continue
			}
		}
		x := r.Question
		x.Options = orEmpty(fromJSON[[]string](x.OptionsRaw))
		out = append(out, TalkMessage{
			ID:        msgID,
			Kind:      x.Kind,
			AgentID:   x.AskedBy,
			AgentName: PersonName(r.AskedKind, r.AskedName, r.AskedOwnerName),
			IssueID:   x.IssueID,
			IssueKey:  r.IssueKey,
			Question:  &x,
			CreatedAt: r.EntryAt,
		})
		qs = append(qs, out[len(out)-1].Question)
	}
	if err := loadQuestionTexts(ctx, q, qs); err != nil {
		return nil, err
	}
	if err := loadQuestionReceivers(ctx, q, qs); err != nil {
		return nil, err
	}
	return out, nil
}

func talkQuestionCreatedAt(ctx context.Context, q *store.Q, talkID, before string) (int64, bool, error) {
	qID, ok := strings.CutPrefix(before, talkQuestionIDPrefix)
	if !ok || qID == "" {
		return 0, false, nil
	}
	var at int64
	err := q.Get(ctx, &at, `SELECT created_at FROM talk_questions WHERE question_id = ? AND talk_id = ?`, qID, talkID)
	if store.NotFound(err) {
		return 0, false, nil
	}
	return at, err == nil, err
}
