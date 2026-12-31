package service

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	ConversationTabYou      = "you"
	ConversationTabOthers   = "others"
	ConversationTabFinished = "finished"
	ConversationTabAll      = "all"

	maxConversationText = 300
	defaultConvLimit    = 50
	maxConvLimit        = 100
)

// ConversationQuery filters and pages workspace conversations.
type ConversationQuery struct {
	Tab       string `query:"tab" default:"you" doc:"you, others, finished or all (those of everybody, for admins of the workspace)"`
	ProjectID string `query:"project_id"`
	With      string `query:"with" doc:"Person or agent on either side"`
	From      string `query:"from" doc:"Who asked or wrote. A person stands for their agents too"`
	To        string `query:"to" doc:"Who was asked or written to. A person stands for their agents too"`
	Before    string `query:"before"`
	Limit     int    `query:"limit" minimum:"1" maximum:"100" default:"50"`
}

// ConversationIssue identifies the issue linked to a conversation.
type ConversationIssue struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
}

// Conversation is one question, plan, or issue agent-message pair in a user's list.
type Conversation struct {
	ID         string             `json:"id"`
	Type       string             `json:"type" enum:"question,messages"`
	Question   *Question          `json:"question"`
	Issue      *ConversationIssue `json:"issue"`
	ProjectID  string             `json:"project_id"`
	FromID     *string            `json:"from_id"`
	ToID       *string            `json:"to_id"`
	ToIDs      []string           `json:"to_ids,omitempty"`
	Text       string             `json:"text"`
	Outside    bool               `json:"outside,omitempty"`
	WaitsSince *int64             `json:"waits_since"`
	LastAt     int64              `json:"last_at"`

	sortID        string `json:"-"`
	lastCommentID string `json:"-"`
}

// ConversationCounts holds the open counts shown on the tabs and sidebar.
type ConversationCounts struct {
	You    int `json:"you"`
	Others int `json:"others"`
}

// ConversationList is one cursor-paginated slice of conversations.
type ConversationList struct {
	Items  []Conversation     `json:"items"`
	Next   *string            `json:"next"`
	Counts ConversationCounts `json:"counts"`
}

// ConversationMessagesPage returns one page of agent messages on an issue between two agents.
type ConversationMessagesPage struct {
	Items     []Comment         `json:"items"`
	Next      *string           `json:"next"`
	Issue     ConversationIssue `json:"issue"`
	ProjectID string            `json:"project_id"`
	AgentA    *string           `json:"agent_a"`
	AgentB    *string           `json:"agent_b"`
}

type convCursor struct {
	T int64  `json:"t"`
	K int    `json:"k"` // 0=messages, 1=question for ascending; 1=messages, 0=question for descending
	I string `json:"i"`
}

func encodeConvCursor(c convCursor) *string {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil
	}
	s := base64.RawURLEncoding.EncodeToString(raw)
	return &s
}

func decodeConvCursor(raw string) (*convCursor, error) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, invalid("Invalid before cursor")
	}
	var c convCursor
	if err := json.Unmarshal(b, &c); err != nil || c.I == "" {
		return nil, invalid("Invalid before cursor")
	}
	return &c, nil
}

func messageConvID(issueID, a, b string) string {
	pa, pb := orderedPair(a, b)
	return "m:" + issueID + ":" + pa + ":" + pb
}

func parseMessageConvID(id string) (issueID, agentA, agentB string, ok bool) {
	parts := strings.Split(id, ":")
	if len(parts) != 4 || parts[0] != "m" || parts[1] == "" {
		return "", "", "", false
	}
	pa, pb := orderedPair(parts[2], parts[3])
	if parts[2] != pa || parts[3] != pb {
		return "", "", "", false
	}
	return parts[1], pa, pb, true
}

func orderedPair(a, b string) (string, string) {
	if a <= b {
		return a, b
	}
	return b, a
}

func int64OrZero(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func plainConvText(s string, max int) string {
	var parts []string
	total := 0
	eachBlock(s, func(block string, code bool) bool {
		if p := plain(block, code); p != "" {
			parts = append(parts, p)
			total += len(p) + 1
		}
		return total < max*4
	})
	return trimConvText(strings.Join(parts, " "), max)
}

func trimConvText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	if max == 1 {
		return "…"
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

// agentConversationIssuesOfUsers returns distinct issue IDs whose agent_conversations rows
// reference id or any of id's owned agents/programs.
func agentConversationIssuesOfUsers(ctx context.Context, q *store.Q, id string) ([]string, error) {
	var ids []string
	err := q.Select(ctx, &ids, `SELECT DISTINCT issue_id FROM agent_conversations
		WHERE agent_a IN (SELECT id FROM users WHERE ? IN (id, owner_id, program_of))
			OR agent_b IN (SELECT id FROM users WHERE ? IN (id, owner_id, program_of))
			OR last_from_id IN (SELECT id FROM users WHERE ? IN (id, owner_id, program_of))
			OR last_to_id IN (SELECT id FROM users WHERE ? IN (id, owner_id, program_of))`, id, id, id, id)
	return ids, err
}

// rebuildIssueAgentConversations refreshes all agent_conversations rows for one issue
// from comments after user deletion sets author_id/to_agent_id to NULL.
func rebuildIssueAgentConversations(ctx context.Context, q *store.Q, issueID string) error {
	var projectID string
	if err := q.Get(ctx, &projectID, `SELECT project_id FROM issues WHERE id = ?`, issueID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM agent_conversations WHERE issue_id = ?`, issueID); err != nil {
		return err
	}
	var pairs []struct {
		AgentA string `db:"agent_a"`
		AgentB string `db:"agent_b"`
	}
	if err := q.Select(ctx, &pairs, `SELECT DISTINCT
		CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.author_id, '') ELSE COALESCE(c.to_agent_id, '') END AS agent_a,
		CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.to_agent_id, '') ELSE COALESCE(c.author_id, '') END AS agent_b
		FROM comments c
		WHERE c.issue_id = ? AND c.agent_message = TRUE`, issueID); err != nil {
		return err
	}
	for _, p := range pairs {
		if err := syncAgentConversation(ctx, q, issueID, projectID, p.AgentA, p.AgentB); err != nil {
			return err
		}
	}
	return nil
}

// syncAgentConversation updates the summary row for one (issue, agent pair) after
// an agent_message comment is inserted or deleted.
func syncAgentConversation(ctx context.Context, q *store.Q, issueID, projectID, agent1, agent2 string) error {
	pa, pb := orderedPair(agent1, agent2)
	var latest struct {
		ID        string  `db:"id"`
		AuthorID  *string `db:"author_id"`
		ToAgentID *string `db:"to_agent_id"`
		CreatedAt int64   `db:"created_at"`
	}
	pairPred := `c.issue_id = ? AND c.agent_message = TRUE
		AND (CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.author_id, '') ELSE COALESCE(c.to_agent_id, '') END) = ?
		AND (CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.to_agent_id, '') ELSE COALESCE(c.author_id, '') END) = ?`
	err := q.Get(ctx, &latest, `SELECT c.id, c.author_id, c.to_agent_id, c.created_at
		FROM comments c
		WHERE `+pairPred+`
		ORDER BY c.created_at DESC, c.id DESC
		LIMIT 1`, issueID, pa, pb)
	if store.NotFound(err) {
		return q.Exec(ctx, `DELETE FROM agent_conversations WHERE issue_id = ? AND agent_a = ? AND agent_b = ?`, issueID, pa, pb)
	}
	if err != nil {
		return err
	}
	var waitsSince *int64
	if err := q.Get(ctx, &waitsSince, `SELECT MIN(c.created_at)
		FROM comments c
		WHERE `+pairPred+`
			AND c.message_waits = TRUE
			AND NOT EXISTS (
				SELECT 1 FROM comments r
				WHERE r.issue_id = c.issue_id
					AND r.agent_message = TRUE
					AND COALESCE(r.author_id, '') = COALESCE(c.to_agent_id, '')
					AND COALESCE(r.to_agent_id, '') = COALESCE(c.author_id, '')
					AND (r.created_at > c.created_at OR (r.created_at = c.created_at AND r.id > c.id))
			)`, issueID, pa, pb); err != nil {
		return err
	}
	if projectID == "" {
		if err := q.Get(ctx, &projectID, `SELECT project_id FROM issues WHERE id = ?`, issueID); err != nil {
			return err
		}
	}
	return q.Exec(ctx, `INSERT INTO agent_conversations (issue_id, agent_a, agent_b, project_id, last_comment_id, last_from_id, last_to_id, last_at, waits_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (issue_id, agent_a, agent_b) DO UPDATE
		SET project_id = excluded.project_id,
			last_comment_id = excluded.last_comment_id,
			last_from_id = excluded.last_from_id,
			last_to_id = excluded.last_to_id,
			last_at = excluded.last_at,
			waits_since = excluded.waits_since`,
		issueID, pa, pb, projectID, latest.ID, latest.AuthorID, latest.ToAgentID, latest.CreatedAt, waitsSince)
}

// userSideIDs returns userID and its agents/programs (for humans) or the agent and its
// programs (for agents). Used to match conversation sides and the "with" filter.
func userSideIDs(ctx context.Context, q *store.Q, userID string) (ownerID string, ids []string, err error) {
	if userID == "" {
		return "", nil, nil
	}
	var u struct {
		ID        string  `db:"id"`
		Kind      string  `db:"kind"`
		OwnerID   *string `db:"owner_id"`
		ProgramOf *string `db:"program_of"`
	}
	if err := q.Get(ctx, &u, `SELECT id, kind, owner_id, program_of FROM users WHERE id = ?`, userID); store.NotFound(err) {
		return "", []string{userID}, nil
	} else if err != nil {
		return "", nil, err
	}
	if u.Kind == "human" {
		ownerID = u.ID
		if err := q.Select(ctx, &ids, `SELECT id FROM users
			WHERE id = ? OR owner_id = ? OR program_of IN (SELECT id FROM users WHERE owner_id = ?)`, u.ID, u.ID, u.ID); err != nil {
			return "", nil, err
		}
		return ownerID, uniqueNonEmpty(ids), nil
	}
	mainID := u.ID
	if u.ProgramOf != nil && *u.ProgramOf != "" {
		mainID = *u.ProgramOf
		var mOwner *string
		if err := q.Get(ctx, &mOwner, `SELECT owner_id FROM users WHERE id = ?`, mainID); err == nil {
			ownerID = deref(mOwner)
		}
	} else {
		ownerID = deref(u.OwnerID)
	}
	if err := q.Select(ctx, &ids, `SELECT id FROM users WHERE id = ? OR program_of = ?`, mainID, mainID); err != nil {
		return "", nil, err
	}
	return ownerID, uniqueNonEmpty(ids), nil
}

// callerConversationIDs returns the human owner behind a and every account on that owner's side
// (the human, all their agents, and all program sub-accounts under those agents).
func callerConversationIDs(ctx context.Context, q *store.Q, a Actor) (ownerID string, sideIDs []string, err error) {
	ownerID, err = userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil || ownerID == "" {
		return "", nil, err
	}
	_, sideIDs, err = userSideIDs(ctx, q, ownerID)
	return ownerID, sideIDs, err
}

type convScope struct {
	wsID            string
	a               Actor
	callerOwner     string
	sideIDs         []string
	visible         []string
	archivedVisible []string
	withID          string
	withIDs         []string
	fromIDs         []string
	toIDs           []string
	// all leaves out the question whose side the caller is on, for admins.
	all           bool
	confined      bool
	allowedIssues []string
	isJobKey      bool
}

func (sc *convScope) applyIssueAccess(f *filter, issueAlias string) bool {
	if sc.confined {
		if len(sc.allowedIssues) == 0 {
			return false
		}
		f.in(issueAlias+".id", sc.allowedIssues)
	}
	return true
}

// peopleClauseForQuestion narrows questions to those with, from and to the chosen people.
func (sc *convScope) peopleClauseForQuestion(f *filter) {
	if len(sc.fromIDs) > 0 {
		f.in("x.asked_by", sc.fromIDs)
	}
	if len(sc.toIDs) > 0 {
		toSQL, toArgs := questionMatchesAnyReceiverSQL("x", sc.toIDs)
		var by, owner, assignee filter
		by.in("x.answered_by", sc.toIDs)
		owner.in("ag.owner_id", sc.toIDs)
		assignee.in("i.assignee_id", sc.toIDs)
		// Like the receiver in toConversation: a question to nobody waits for whoever has the issue.
		f.add(toSQL+" OR "+by.String()+" OR (x.to_user IS NULL AND NOT "+questionHasReceiversSQL("x")+" AND x.answered_by IS NULL AND ("+owner.String()+" OR "+assignee.String()+"))",
			slices.Concat(toArgs, by.args, owner.args, assignee.args)...)
	}
	if sc.withID == "" {
		return
	}
	var parts []string
	var args []any
	var tf filter
	tf.in("x.asked_by", sc.withIDs)
	parts = append(parts, tf.String())
	args = append(args, tf.args...)
	tf2SQL, tf2Args := questionMatchesAnyReceiverSQL("x", sc.withIDs)
	parts = append(parts, tf2SQL)
	args = append(args, tf2Args...)
	var tf3 filter
	tf3.in("x.answered_by", sc.withIDs)
	parts = append(parts, tf3.String())
	args = append(args, tf3.args...)
	f.add("("+strings.Join(parts, " OR ")+")", args...)
}

func (sc *convScope) questionSideMatch(qAlias, iAlias, agAlias string) (string, []any) {
	if sc.all {
		return "TRUE", nil
	}
	if sc.callerOwner == "" {
		return "FALSE", nil
	}
	// Standalone questions always restrict strictly to the two human sides (never job keys of others).
	var parts []string
	var args []any
	var sf filter
	sf.in(qAlias+".asked_by", sc.sideIDs)
	parts = append(parts, sf.String())
	args = append(args, sf.args...)
	parts = append(parts, questionMatchesReceiverSQL(qAlias, "?"))
	args = append(args, sc.callerOwner)
	if sc.isJobKey {
		// Job keys may also see issue-linked questions on issues they can read, never standalone of others.
		return "(" + qAlias + ".issue_id IS NOT NULL OR " + strings.Join(parts, " OR ") + ")", args
	}
	var af filter
	af.in(qAlias+".answered_by", sc.sideIDs)
	parts = append(parts, "("+qAlias+".issue_id IS NOT NULL AND "+af.String()+")")
	args = append(args, af.args...)
	var isf filter
	isf.in(iAlias+".assignee_id", sc.sideIDs)
	parts = append(parts, "("+qAlias+".issue_id IS NOT NULL AND ("+isf.String()+" OR "+iAlias+".reporter_id = ? OR "+agAlias+".owner_id = ?))")
	args = append(args, isf.args...)
	args = append(args, sc.callerOwner, sc.callerOwner)
	return "(" + strings.Join(parts, " OR ") + ")", args
}

func (sc *convScope) convAllowedByWith(c Conversation) bool {
	if sc.withID == "" {
		return true
	}
	if c.Type == "question" && c.Question != nil {
		return slices.Contains(sc.withIDs, deref(c.Question.AskedBy)) ||
			slices.ContainsFunc(questionReceivers(*c.Question), func(id string) bool { return slices.Contains(sc.withIDs, id) }) ||
			slices.Contains(sc.withIDs, deref(c.Question.AnsweredBy))
	}
	return slices.Contains(sc.withIDs, deref(c.FromID)) || slices.Contains(sc.withIDs, deref(c.ToID))
}

func convKindRankAsc(typ string) int {
	if typ == "messages" {
		return 0
	}
	return 1
}

func convKindRankDesc(typ string) int {
	if typ == "messages" {
		return 1
	}
	return 0
}

func cmpAsc(a, b Conversation) int {
	ta, tb := int64OrZero(a.WaitsSince), int64OrZero(b.WaitsSince)
	if c := cmp.Compare(ta, tb); c != 0 {
		return c
	}
	if c := cmp.Compare(convKindRankAsc(a.Type), convKindRankAsc(b.Type)); c != 0 {
		return c
	}
	return cmp.Compare(a.sortID, b.sortID)
}

func cmpDesc(a, b Conversation) int {
	if c := cmp.Compare(b.LastAt, a.LastAt); c != 0 {
		return c
	}
	if c := cmp.Compare(convKindRankDesc(b.Type), convKindRankDesc(a.Type)); c != 0 {
		return c
	}
	return cmp.Compare(b.sortID, a.sortID)
}

func afterCursorAsc(c Conversation, cur *convCursor) bool {
	if cur == nil {
		return true
	}
	t := int64OrZero(c.WaitsSince)
	if t != cur.T {
		return t > cur.T
	}
	rk := convKindRankAsc(c.Type)
	if rk != cur.K {
		return rk > cur.K
	}
	return c.sortID > cur.I
}

func afterCursorDesc(c Conversation, cur *convCursor) bool {
	if cur == nil {
		return true
	}
	if c.LastAt != cur.T {
		return c.LastAt < cur.T
	}
	rk := convKindRankDesc(c.Type)
	if rk != cur.K {
		return rk < cur.K
	}
	return c.sortID < cur.I
}

// Conversations lists questions, plans, and agent-message pairs for a person (or agent).
// "you" matches the question/plan rules of NeedsYou identically. "all" is for admins of
// the workspace: the conversations of everybody in the projects they can read.
func (s *Service) Conversations(ctx context.Context, a Actor, workspaceID string, in ConversationQuery) (ConversationList, error) {
	out := ConversationList{Items: []Conversation{}}
	tab := in.Tab
	if tab == "" {
		tab = ConversationTabYou
	}
	if !oneOf(tab, ConversationTabYou, ConversationTabOthers, ConversationTabFinished, ConversationTabAll) {
		return out, invalid("tab must be you, others, finished or all (admins of the workspace only)")
	}
	limit := in.Limit
	if limit == 0 {
		limit = defaultConvLimit
	}
	if limit < 1 || limit > maxConvLimit {
		return out, invalid("limit must be between 1 and 100")
	}
	cur, err := decodeConvCursor(in.Before)
	if err != nil {
		return out, err
	}

	q := s.DB.Q()
	role, err := s.workspaceRole(ctx, q, a, workspaceID, canRead)
	if err != nil {
		return out, err
	}
	if tab == ConversationTabAll && !readsAllConversations(a, role) {
		return out, fail(403, "forbidden", "Only admins of the workspace see the conversations of everybody. Your own are in the tabs you, others and finished")
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return out, err
	}
	if in.ProjectID != "" {
		acc, err := s.anyProject(ctx, q, a, in.ProjectID, canRead)
		if err != nil || acc.Project.WorkspaceID != workspaceID {
			return out, errNotFound
		}
		visible = []string{acc.Project.ID}
	}
	if len(visible) == 0 {
		return out, nil
	}

	var archivedVisible []string
	if err := q.SelectIn(ctx, &archivedVisible, `SELECT id FROM projects WHERE id IN (?) AND archived_at IS NOT NULL`, visible); err != nil {
		return out, err
	}
	callerOwner, sideIDs, err := callerConversationIDs(ctx, q, a)
	if err != nil {
		return out, err
	}
	sc := convScope{
		wsID:            workspaceID,
		a:               a,
		callerOwner:     callerOwner,
		sideIDs:         sideIDs,
		visible:         visible,
		archivedVisible: archivedVisible,
		confined:        a.outsideConfined(),
		isJobKey:        a.JobID != "",
	}
	if sc.confined {
		_, allowed, err := s.outsideAllowedIssues(ctx, q, a)
		if err != nil {
			return out, err
		}
		sc.allowedIssues = allowed
	}
	if with := strings.TrimSpace(in.With); with != "" {
		_, ids, err := userSideIDs(ctx, q, with)
		if err != nil {
			return out, err
		}
		sc.withID = with
		sc.withIDs = ids
	}
	for _, side := range []struct {
		id  string
		ids *[]string
	}{{in.From, &sc.fromIDs}, {in.To, &sc.toIDs}} {
		if _, *side.ids, err = userSideIDs(ctx, q, strings.TrimSpace(side.id)); err != nil {
			return out, err
		}
	}

	// Counts only read open questions and waiting message pairs.
	youRows, err := loadYouQuestionRows(ctx, q, sc)
	if err != nil {
		return out, err
	}
	out.Counts.You = len(youRows)

	otherQRows, err := loadOthersQuestionRows(ctx, q, sc, youRows)
	if err != nil {
		return out, err
	}
	otherMCount, err := countOthersMessageConvs(ctx, q, sc)
	if err != nil {
		return out, err
	}
	out.Counts.Others = len(otherQRows) + otherMCount

	var picked []Conversation
	switch tab {
	case ConversationTabYou:
		picked = filterAndPageAsc(youRows, cur, limit)
	case ConversationTabOthers:
		all := slices.Clone(otherQRows)
		mRows, err := loadOthersMessageConvs(ctx, q, sc, cur, limit+1)
		if err != nil {
			return out, err
		}
		all = append(all, mRows...)
		picked = filterAndPageAsc(all, cur, limit)
	case ConversationTabFinished, ConversationTabAll:
		var all []Conversation
		if tab == ConversationTabAll {
			sc.all = true
			if all, err = loadOthersQuestionRows(ctx, q, sc, nil); err != nil {
				return out, err
			}
		}
		qRows, err := loadFinishedQuestionRows(ctx, q, sc, cur, limit+1)
		if err != nil {
			return out, err
		}
		archRows, err := loadArchivedOpenQuestionRows(ctx, q, sc, cur, limit+1)
		if err != nil {
			return out, err
		}
		mRows, err := loadFinishedMessageConvs(ctx, q, sc, cur, limit+1)
		if err != nil {
			return out, err
		}
		all = append(all, qRows...)
		all = append(all, archRows...)
		all = append(all, mRows...)
		picked = filterAndPageDesc(all, cur, limit)
	}

	if len(picked) > limit {
		picked = picked[:limit]
		last := picked[len(picked)-1]
		if oneOf(tab, ConversationTabFinished, ConversationTabAll) {
			out.Next = encodeConvCursor(convCursor{T: last.LastAt, K: convKindRankDesc(last.Type), I: last.sortID})
		} else {
			out.Next = encodeConvCursor(convCursor{T: int64OrZero(last.WaitsSince), K: convKindRankAsc(last.Type), I: last.sortID})
		}
	}
	picked, err = hydrateConversations(ctx, q, picked)
	if err != nil {
		return out, err
	}
	var qs []*Question
	for i := range picked {
		if picked[i].Question != nil {
			qs = append(qs, picked[i].Question)
		}
	}
	if err := s.attachQuestionDelivery(ctx, q, qs); err != nil {
		return out, err
	}
	out.Items = picked
	return out, nil
}

// readsAllConversations reports whether the caller may read conversations between others:
// a person who is an admin or owner of the workspace, never an agent.
func readsAllConversations(a Actor, role string) bool {
	return a.UserID != "" && a.Kind == "human" && workspaceLevel(role) == canManage
}

func filterAndPageAsc(items []Conversation, cur *convCursor, limit int) []Conversation {
	out := make([]Conversation, 0, len(items))
	for _, it := range items {
		if afterCursorAsc(it, cur) {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, cmpAsc)
	if len(out) > limit+1 {
		return out[:limit+1]
	}
	return out
}

func filterAndPageDesc(items []Conversation, cur *convCursor, limit int) []Conversation {
	out := make([]Conversation, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		if seen[it.ID] || !afterCursorDesc(it, cur) {
			continue
		}
		seen[it.ID] = true
		out = append(out, it)
	}
	slices.SortFunc(out, cmpDesc)
	if len(out) > limit+1 {
		return out[:limit+1]
	}
	return out
}

type convQuestionRow struct {
	ID         string  `db:"id"`
	ProjectID  string  `db:"project_id"`
	IssueID    *string `db:"issue_id"`
	IssueKey   *string `db:"issue_key"`
	IssueTitle *string `db:"issue_title"`
	AskedBy    *string `db:"asked_by"`
	ToUserID   *string `db:"to_user"`
	AnsweredBy *string `db:"answered_by"`
	AgOwnerID  *string `db:"ag_owner_id"`
	AssignID   *string `db:"assignee_id"`
	State      string  `db:"state"`
	CreatedAt  int64   `db:"created_at"`
	ClosedAt   *int64  `db:"closed_at"`
	Body       string  `db:"body"`
	OutsideJob bool    `db:"outside_job"`
}

func (r convQuestionRow) toConversation(waiting bool) Conversation {
	var is *ConversationIssue
	if r.IssueID != nil && r.IssueKey != nil {
		is = &ConversationIssue{ID: *r.IssueID, Key: *r.IssueKey, Title: deref(r.IssueTitle)}
	}
	var toID *string
	switch {
	case r.ToUserID != nil && *r.ToUserID != "":
		toID = r.ToUserID
	case r.AnsweredBy != nil && *r.AnsweredBy != "":
		toID = r.AnsweredBy
	case r.AgOwnerID != nil && *r.AgOwnerID != "":
		toID = r.AgOwnerID
	case r.AssignID != nil && *r.AssignID != "":
		toID = r.AssignID
	}
	lastAt := r.CreatedAt
	if r.ClosedAt != nil {
		lastAt = *r.ClosedAt
	}
	var waitsSince *int64
	if waiting {
		ws := r.CreatedAt
		waitsSince = &ws
	}
	return Conversation{
		ID:         r.ID,
		Type:       "question",
		Issue:      is,
		ProjectID:  r.ProjectID,
		FromID:     optional(deref(r.AskedBy)),
		ToID:       toID,
		Text:       plainConvText(r.Body, maxConversationText),
		Outside:    r.OutsideJob,
		WaitsSince: waitsSince,
		LastAt:     lastAt,
		sortID:     r.ID,
	}
}

const convQuestionSelect = `SELECT x.id, COALESCE(x.project_id, i.project_id) AS project_id,
	x.issue_id, CASE WHEN i.id IS NOT NULL THEN p.key || '-' || i.number END AS issue_key, i.title AS issue_title,
	x.asked_by, x.to_user, x.answered_by, ag.owner_id AS ag_owner_id, i.assignee_id, x.state, x.created_at, x.closed_at, x.body, x.outside_job`

// loadYouQuestionRows reuses needsCaller and looseQuestionWhere from needsyou.go so
// counts and items agree identically with NeedsYou. Connected program keys (non-job
// agent keys) read what waits for their owner within the projects the key reaches,
// matching waitingQuestionsFor; job keys stay empty.
func loadYouQuestionRows(ctx context.Context, q *store.Q, sc convScope) ([]Conversation, error) {
	if sc.isJobKey {
		return nil, nil
	}
	ownerID := sc.a.UserID
	if sc.a.Kind != "human" {
		if sc.a.KeyID == "" || sc.callerOwner == "" {
			return nil, nil
		}
		var active bool
		if err := q.Get(ctx, &active, `SELECT EXISTS (SELECT 1 FROM users me
			JOIN users u ON u.id = ?
			WHERE me.id = ? AND me.disabled_at IS NULL AND u.kind = 'human' AND u.disabled_at IS NULL)`,
			sc.callerOwner, firstNonEmpty(sc.a.AgentID, sc.a.UserID)); err != nil {
			return nil, err
		}
		if !active {
			return nil, nil
		}
		ownerID = sc.callerOwner
	}
	var out []Conversation
	seen := map[string]bool{}

	// 1. Holding questions and plans on open issues (exact needsCaller predicate, driven from open questions index).
	hf := filter{args: []any{ownerID}}
	hf.in("i.project_id", sc.visible)
	hf.add("x.state = 'open' AND x.holds AND p.archived_at IS NULL AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
	hf.add(needsCaller, ownerID, ownerID, ownerID, ownerID, ownerID, ownerID)
	sc.peopleClauseForQuestion(&hf)
	var held []convQuestionRow
	if err := q.Select(ctx, &held, convQuestionSelect+`
		FROM questions x
		JOIN issues i ON i.id = x.issue_id
		JOIN projects p ON p.id = i.project_id
		JOIN statuses st ON st.id = i.status_id
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'
		WHERE `+hf.String()+`
		ORDER BY x.created_at, x.id`, hf.args...); err != nil {
		return nil, err
	}
	for _, r := range held {
		seen[r.ID] = true
		out = append(out, r.toConversation(true))
	}

	// 2. Non-holding open questions (standalone or on someone else's issue; exact looseQuestionWhere predicate).
	lf := filter{args: []any{ownerID}}
	lf.in("p.id", sc.visible)
	lf.add(looseQuestionWhere, ownerID, ownerID)
	sc.peopleClauseForQuestion(&lf)
	var loose []convQuestionRow
	if err := q.Select(ctx, &loose, convQuestionSelect+`
		FROM questions x
		LEFT JOIN issues i ON i.id = x.issue_id
		JOIN projects p ON p.id = COALESCE(x.project_id, i.project_id)
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'
		WHERE `+lf.String()+`
		ORDER BY x.created_at, x.id`, lf.args...); err != nil {
		return nil, err
	}
	for _, r := range loose {
		if seen[r.ID] {
			continue
		}
		out = append(out, r.toConversation(true))
	}
	return out, nil
}

func loadOthersQuestionRows(ctx context.Context, q *store.Q, sc convScope, youRows []Conversation) ([]Conversation, error) {
	if len(sc.sideIDs) == 0 && !sc.isJobKey {
		return nil, nil
	}
	inYou := make(map[string]bool, len(youRows))
	for _, c := range youRows {
		inYou[c.ID] = true
	}
	f := filter{}
	f.add("x.state = 'open' AND p.archived_at IS NULL")
	f.add("i.id IS NULL OR (i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL)")
	f.add(nonPersonReportQuestionWhereSQL("x"))
	f.in("COALESCE(x.project_id, i.project_id)", sc.visible)
	if sc.confined {
		if len(sc.allowedIssues) == 0 {
			return nil, nil
		}
		f.in("x.issue_id", sc.allowedIssues)
	}
	sideSQL, sideArgs := sc.questionSideMatch("x", "i", "ag")
	f.add(sideSQL, sideArgs...)
	sc.peopleClauseForQuestion(&f)

	var rows []convQuestionRow
	if err := q.Select(ctx, &rows, convQuestionSelect+`
		FROM questions x
		LEFT JOIN issues i ON i.id = x.issue_id
		JOIN projects p ON p.id = COALESCE(x.project_id, i.project_id)
		LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'
		WHERE `+f.String()+`
		ORDER BY x.created_at, x.id`, f.args...); err != nil {
		return nil, err
	}
	var out []Conversation
	for _, r := range rows {
		if inYou[r.ID] {
			continue
		}
		out = append(out, r.toConversation(true))
	}
	return out, nil
}

func buildFinishedQuestionBranch(sc convScope, extraWhere string, extraArgs []any, cur *convCursor, fetchLimit int) (string, []any) {
	f := filter{}
	f.add("x.state <> 'open'")
	f.add("i.id IS NULL OR i.deleted_at IS NULL")
	f.add(nonPersonReportQuestionWhereSQL("x"))
	f.in("COALESCE(x.project_id, i.project_id)", sc.visible)
	if sc.confined {
		f.in("x.issue_id", sc.allowedIssues)
	}
	if extraWhere != "" {
		f.add(extraWhere, extraArgs...)
	}
	sc.peopleClauseForQuestion(&f)
	if cur != nil {
		if cur.K == 0 {
			f.add("(x.closed_at < ? OR (x.closed_at = ? AND x.id < ?))", cur.T, cur.T, cur.I)
		} else {
			f.add("x.closed_at <= ?", cur.T)
		}
	}
	sql := convQuestionSelect + `
		FROM questions x
		LEFT JOIN issues i ON i.id = x.issue_id
		JOIN projects p ON p.id = COALESCE(x.project_id, i.project_id)
		LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'
		WHERE ` + f.String() + `
		ORDER BY x.closed_at DESC, x.id DESC
		LIMIT ?`
	return sql, append(f.args, fetchLimit)
}

func loadFinishedQuestionRows(ctx context.Context, q *store.Q, sc convScope, cur *convCursor, fetchLimit int) ([]Conversation, error) {
	if sc.confined && len(sc.allowedIssues) == 0 {
		return nil, nil
	}
	if sc.isJobKey {
		// Job keys see finished issue questions on issues they can read, plus standalone questions they are a side of.
		var branches []struct {
			where string
			args  []any
		}
		branches = append(branches, struct {
			where string
			args  []any
		}{where: "x.issue_id IS NOT NULL"})
		if !sc.confined && len(sc.sideIDs) > 0 {
			var af filter
			af.in("x.asked_by", sc.sideIDs)
			branches = append(branches, struct {
				where string
				args  []any
			}{where: "x.issue_id IS NULL AND " + af.String(), args: af.args})
			branches = append(branches, struct {
				where string
				args  []any
			}{where: "x.issue_id IS NULL AND x.to_user = ?", args: []any{sc.callerOwner}})
			branches = append(branches, struct {
				where string
				args  []any
			}{where: "x.issue_id IS NULL AND x.id IN (SELECT qr.question_id FROM question_receivers qr WHERE qr.user_id = ?)", args: []any{sc.callerOwner}})
		}
		return queryQuestionBranches(ctx, q, sc, branches, cur, fetchLimit)
	}
	if sc.all {
		return queryQuestionBranches(ctx, q, sc, []struct {
			where string
			args  []any
		}{{}}, cur, fetchLimit)
	}
	if len(sc.sideIDs) == 0 {
		return nil, nil
	}
	// Separate indexed branches so SQLite and PostgreSQL use the partial closed_at indexes directly.
	var af, anf, isf filter
	af.in("x.asked_by", sc.sideIDs)
	anf.in("x.answered_by", sc.sideIDs)
	isf.in("i.assignee_id", sc.sideIDs)
	if !sc.isJobKey {
		// Separate indexed branches driven from issues so reporter/assignee never scan all closed questions.
		issueBranches := []struct {
			where string
			args  []any
		}{
			{where: isf.String(), args: isf.args},
			{where: "i.reporter_id = ?", args: []any{sc.callerOwner}},
		}
		issueOut, err := queryIssueFinishedQuestionBranches(ctx, q, sc, issueBranches, cur, fetchLimit)
		if err != nil {
			return nil, err
		}
		qBranches := []struct {
			where string
			args  []any
		}{
			{where: af.String(), args: af.args},
			{where: "x.to_user = ?", args: []any{sc.callerOwner}},
			// Dedicated branch driven by question_receivers_user so questions_to_user_closed stays used.
			{where: "x.id IN (SELECT qr.question_id FROM question_receivers qr WHERE qr.user_id = ?)", args: []any{sc.callerOwner}},
			{where: "x.issue_id IS NOT NULL AND " + anf.String(), args: anf.args},
		}
		qOut, err := queryQuestionBranches(ctx, q, sc, qBranches, cur, fetchLimit)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool, len(qOut)+len(issueOut))
		var out []Conversation
		for _, c := range append(qOut, issueOut...) {
			if !seen[c.ID] {
				seen[c.ID] = true
				out = append(out, c)
			}
		}
		return out, nil
	}
	return nil, nil
}

func queryIssueFinishedQuestionBranches(ctx context.Context, q *store.Q, sc convScope, branches []struct {
	where string
	args  []any
}, cur *convCursor, fetchLimit int) ([]Conversation, error) {
	seen := map[string]bool{}
	var out []Conversation
	for _, b := range branches {
		f := filter{}
		f.add("i.deleted_at IS NULL AND x.state <> 'open'")
		f.add(nonPersonReportQuestionWhereSQL("x"))
		f.in("i.project_id", sc.visible)
		if sc.confined {
			f.in("i.id", sc.allowedIssues)
		}
		f.add(b.where, b.args...)
		sc.peopleClauseForQuestion(&f)
		if cur != nil {
			if cur.K == 0 {
				f.add("(x.closed_at < ? OR (x.closed_at = ? AND x.id < ?))", cur.T, cur.T, cur.I)
			} else {
				f.add("x.closed_at <= ?", cur.T)
			}
		}
		var rows []convQuestionRow
		if err := q.Select(ctx, &rows, convQuestionSelect+`
			FROM issues i
			JOIN questions x ON x.issue_id = i.id
			JOIN projects p ON p.id = i.project_id
			LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'
			WHERE `+f.String()+`
			ORDER BY x.closed_at DESC, x.id DESC
			LIMIT ?`, append(f.args, fetchLimit)...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			out = append(out, r.toConversation(false))
		}
	}
	return out, nil
}

func queryQuestionBranches(ctx context.Context, q *store.Q, sc convScope, branches []struct {
	where string
	args  []any
}, cur *convCursor, fetchLimit int) ([]Conversation, error) {
	seen := map[string]bool{}
	var out []Conversation
	for _, b := range branches {
		sql, args := buildFinishedQuestionBranch(sc, b.where, b.args, cur, fetchLimit)
		var rows []convQuestionRow
		if err := q.Select(ctx, &rows, sql, args...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			out = append(out, r.toConversation(false))
		}
	}
	return out, nil
}

func loadArchivedOpenQuestionRows(ctx context.Context, q *store.Q, sc convScope, cur *convCursor, fetchLimit int) ([]Conversation, error) {
	projects := sc.archivedVisible
	f := filter{}
	if sc.all {
		// Everything open that loadOthersQuestionRows leaves out.
		projects = sc.visible
		f.add("p.archived_at IS NOT NULL OR i.resolved_at IS NOT NULL OR i.archived_at IS NOT NULL")
	}
	if len(projects) == 0 {
		return nil, nil
	}
	f.add("x.state = 'open'")
	f.add("i.id IS NULL OR i.deleted_at IS NULL")
	f.add(nonPersonReportQuestionWhereSQL("x"))
	f.in("COALESCE(x.project_id, i.project_id)", projects)
	if sc.confined {
		if len(sc.allowedIssues) == 0 {
			return nil, nil
		}
		f.in("x.issue_id", sc.allowedIssues)
	}
	sideSQL, sideArgs := sc.questionSideMatch("x", "i", "ag")
	f.add(sideSQL, sideArgs...)
	sc.peopleClauseForQuestion(&f)
	if cur != nil {
		if cur.K == 0 {
			f.add("(x.created_at < ? OR (x.created_at = ? AND x.id < ?))", cur.T, cur.T, cur.I)
		} else {
			f.add("x.created_at <= ?", cur.T)
		}
	}
	var rows []convQuestionRow
	if err := q.Select(ctx, &rows, convQuestionSelect+`
		FROM questions x
		LEFT JOIN issues i ON i.id = x.issue_id
		JOIN projects p ON p.id = COALESCE(x.project_id, i.project_id)
		LEFT JOIN users ag ON ag.id = i.assignee_id AND ag.kind = 'agent'
		WHERE `+f.String()+`
		ORDER BY x.created_at DESC, x.id DESC
		LIMIT ?`, append(f.args, fetchLimit)...); err != nil {
		return nil, err
	}
	out := make([]Conversation, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toConversation(false))
	}
	return out, nil
}

type convMsgRow struct {
	IssueID       string  `db:"issue_id"`
	AgentA        string  `db:"agent_a"`
	AgentB        string  `db:"agent_b"`
	ProjectID     string  `db:"project_id"`
	IssueKey      string  `db:"issue_key"`
	IssueTitle    string  `db:"issue_title"`
	LastCommentID string  `db:"last_comment_id"`
	LastFromID    *string `db:"last_from_id"`
	LastToID      *string `db:"last_to_id"`
	LastAt        int64   `db:"last_at"`
	WaitsSince    *int64  `db:"waits_since"`
	Live          bool    `db:"live"` // neither the project nor the issue is archived, and the issue is open
}

func (r convMsgRow) toConversation(waiting bool) Conversation {
	id := messageConvID(r.IssueID, r.AgentA, r.AgentB)
	var ws *int64
	sortID := r.LastCommentID
	if waiting {
		ws = r.WaitsSince
		sortID = id
	}
	return Conversation{
		ID:            id,
		Type:          "messages",
		Issue:         &ConversationIssue{ID: r.IssueID, Key: r.IssueKey, Title: r.IssueTitle},
		ProjectID:     r.ProjectID,
		FromID:        optional(deref(r.LastFromID)),
		ToID:          r.LastToID,
		WaitsSince:    ws,
		LastAt:        r.LastAt,
		sortID:        sortID,
		lastCommentID: r.LastCommentID,
	}
}

const convMsgSelect = `SELECT ac.issue_id, ac.agent_a, ac.agent_b, ac.project_id,
	p.key || '-' || i.number AS issue_key, i.title AS issue_title,
	ac.last_comment_id, ac.last_from_id, ac.last_to_id, ac.last_at, ac.waits_since,
	(p.archived_at IS NULL AND i.resolved_at IS NULL AND i.archived_at IS NULL) AS live
	FROM agent_conversations ac
	JOIN comments lc ON lc.id = ac.last_comment_id
	JOIN issues i ON i.id = ac.issue_id
	JOIN projects p ON p.id = ac.project_id`

// applyMsgPeople narrows agent messages to pairs with, from and to the chosen people.
func (sc *convScope) applyMsgPeople(f *filter) {
	if len(sc.fromIDs)+len(sc.toIDs) > 0 {
		var m filter
		m.add("m.issue_id = ac.issue_id AND m.agent_message = TRUE")
		m.add(`(COALESCE(m.author_id, '') = ac.agent_a AND COALESCE(m.to_agent_id, '') = ac.agent_b)
			OR (COALESCE(m.author_id, '') = ac.agent_b AND COALESCE(m.to_agent_id, '') = ac.agent_a)`)
		if len(sc.fromIDs) > 0 {
			m.in("m.author_id", sc.fromIDs)
		}
		if len(sc.toIDs) > 0 {
			m.in("m.to_agent_id", sc.toIDs)
		}
		f.add("EXISTS (SELECT 1 FROM comments m WHERE "+m.String()+")", m.args...)
	}
	if sc.withID == "" {
		return
	}
	var a, b filter
	a.in("ac.agent_a", sc.withIDs)
	b.in("ac.agent_b", sc.withIDs)
	f.add("("+a.String()+" OR "+b.String()+")", append(a.args, b.args...)...)
}

func (sc *convScope) msgSideBranches() []struct {
	where string
	args  []any
} {
	if sc.isJobKey || sc.all {
		return []struct {
			where string
			args  []any
		}{{}}
	}
	if len(sc.sideIDs) == 0 {
		return nil
	}
	var a, b filter
	a.in("ac.agent_a", sc.sideIDs)
	b.in("ac.agent_b", sc.sideIDs)
	return []struct {
		where string
		args  []any
	}{
		{where: a.String(), args: a.args},
		{where: b.String(), args: b.args},
	}
}

func countOthersMessageConvs(ctx context.Context, q *store.Q, sc convScope) (int, error) {
	branches := sc.msgSideBranches()
	if len(branches) == 0 || (sc.confined && len(sc.allowedIssues) == 0) {
		return 0, nil
	}
	seen := map[string]bool{}
	for _, b := range branches {
		f := filter{}
		f.add("ac.waits_since IS NOT NULL")
		f.add("p.archived_at IS NULL AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
		f.in("ac.project_id", sc.visible)
		if !sc.applyIssueAccess(&f, "i") {
			return 0, nil
		}
		if b.where != "" {
			f.add(b.where, b.args...)
		}
		sc.applyMsgPeople(&f)
		var rows []struct {
			IssueID string `db:"issue_id"`
			AgentA  string `db:"agent_a"`
			AgentB  string `db:"agent_b"`
		}
		if err := q.Select(ctx, &rows, `SELECT ac.issue_id, ac.agent_a, ac.agent_b
			FROM agent_conversations ac
			JOIN comments lc ON lc.id = ac.last_comment_id
			JOIN issues i ON i.id = ac.issue_id
			JOIN projects p ON p.id = ac.project_id
			WHERE `+f.String(), f.args...); err != nil {
			return 0, err
		}
		for _, r := range rows {
			seen[messageConvID(r.IssueID, r.AgentA, r.AgentB)] = true
		}
	}
	return len(seen), nil
}

func loadOthersMessageConvs(ctx context.Context, q *store.Q, sc convScope, cur *convCursor, fetchLimit int) ([]Conversation, error) {
	branches := sc.msgSideBranches()
	if len(branches) == 0 || (sc.confined && len(sc.allowedIssues) == 0) {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []Conversation
	for _, b := range branches {
		f := filter{}
		f.add("ac.waits_since IS NOT NULL")
		f.add("p.archived_at IS NULL AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
		f.in("ac.project_id", sc.visible)
		if !sc.applyIssueAccess(&f, "i") {
			return nil, nil
		}
		if b.where != "" {
			f.add(b.where, b.args...)
		}
		sc.applyMsgPeople(&f)
		if cur != nil {
			f.add("ac.waits_since >= ?", cur.T)
		}
		var rows []convMsgRow
		if err := q.Select(ctx, &rows, convMsgSelect+` WHERE `+f.String()+` ORDER BY ac.waits_since, ac.issue_id, ac.agent_a, ac.agent_b LIMIT ?`, append(f.args, fetchLimit)...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			c := r.toConversation(true)
			if seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	return out, nil
}

func loadFinishedMessageConvs(ctx context.Context, q *store.Q, sc convScope, cur *convCursor, fetchLimit int) ([]Conversation, error) {
	branches := sc.msgSideBranches()
	if len(branches) == 0 || (sc.confined && len(sc.allowedIssues) == 0) {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []Conversation
	// 1. Answered/non-waiting agent conversations (uses finished partial indexes).
	for _, b := range branches {
		f := filter{}
		f.add("ac.waits_since IS NULL AND i.deleted_at IS NULL")
		f.in("ac.project_id", sc.visible)
		if !sc.applyIssueAccess(&f, "i") {
			return nil, nil
		}
		if b.where != "" {
			f.add(b.where, b.args...)
		}
		sc.applyMsgPeople(&f)
		if cur != nil {
			if cur.K == 1 {
				f.add("(ac.last_at < ? OR (ac.last_at = ? AND ac.last_comment_id < ?))", cur.T, cur.T, cur.I)
			} else {
				f.add("ac.last_at < ?", cur.T)
			}
		}
		var rows []convMsgRow
		if err := q.Select(ctx, &rows, convMsgSelect+` WHERE `+f.String()+` ORDER BY ac.last_at DESC, ac.last_comment_id DESC LIMIT ?`, append(f.args, fetchLimit)...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			c := r.toConversation(false)
			if seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	// 2. Waiting agent conversations whose project is archived or issue is resolved/archived,
	// and for "all" the ones that still wait for an answer too.
	for _, b := range branches {
		f := filter{}
		f.add("ac.waits_since IS NOT NULL AND i.deleted_at IS NULL")
		if !sc.all {
			f.add("(p.archived_at IS NOT NULL OR i.resolved_at IS NOT NULL OR i.archived_at IS NOT NULL)")
		}
		f.in("ac.project_id", sc.visible)
		if !sc.applyIssueAccess(&f, "i") {
			return nil, nil
		}
		if b.where != "" {
			f.add(b.where, b.args...)
		}
		sc.applyMsgPeople(&f)
		if cur != nil {
			if cur.K == 1 {
				f.add("(ac.last_at < ? OR (ac.last_at = ? AND ac.last_comment_id < ?))", cur.T, cur.T, cur.I)
			} else {
				f.add("ac.last_at < ?", cur.T)
			}
		}
		var rows []convMsgRow
		if err := q.Select(ctx, &rows, convMsgSelect+` WHERE `+f.String()+` ORDER BY ac.last_at DESC, ac.last_comment_id DESC LIMIT ?`, append(f.args, fetchLimit)...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			c := r.toConversation(false)
			if seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			if r.Live {
				c.WaitsSince = r.WaitsSince
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// hydrateConversations loads full Question objects (with texts) and newest message bodies
// for only the final page of conversations (<= limit rows).
func hydrateConversations(ctx context.Context, q *store.Q, items []Conversation) ([]Conversation, error) {
	if len(items) == 0 {
		return items, nil
	}
	var qIDs []string
	var commentIDs []string
	idxByComment := map[string][]int{}
	for i, it := range items {
		if it.Type == "question" {
			qIDs = append(qIDs, it.ID)
		} else if it.lastCommentID != "" {
			commentIDs = append(commentIDs, it.lastCommentID)
			idxByComment[it.lastCommentID] = append(idxByComment[it.lastCommentID], i)
		}
	}
	foundComments := map[string]bool{}
	if len(qIDs) > 0 {
		var f filter
		f.in("id", qIDs)
		qs, err := selectQuestions(ctx, q, "WHERE "+f.String(), f.args...)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*Question, len(qs))
		for i := range qs {
			byID[qs[i].ID] = &qs[i]
		}
		for i := range items {
			if items[i].Type == "question" {
				if x := byID[items[i].ID]; x != nil {
					items[i].Question = x
					if hasExplicitReceivers(*x) {
						if ids := questionReceivers(*x); len(ids) > 0 {
							items[i].ToIDs = ids
							if items[i].ToID == nil || *items[i].ToID == "" {
								first := ids[0]
								items[i].ToID = &first
							}
						}
					}
					if items[i].WaitsSince != nil && len(x.Texts) > 0 {
						last := x.Texts[len(x.Texts)-1].CreatedAt
						if last > items[i].LastAt {
							items[i].LastAt = last
						}
					}
				}
			}
		}
	}
	if len(commentIDs) > 0 {
		var rows []struct {
			ID         string  `db:"id"`
			AuthorID   *string `db:"author_id"`
			Body       string  `db:"body"`
			JobOutside bool    `db:"job_outside"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT c.id, c.author_id, c.body,
			(COALESCE(j.outside_issue, FALSE) OR COALESCE(j.brain_outside, FALSE)) AS job_outside
			FROM comments c
			LEFT JOIN agent_jobs j ON j.id = c.job_id
			WHERE c.id IN (?)`, commentIDs); err != nil {
			return nil, err
		}
		for _, r := range rows {
			foundComments[r.ID] = true
			text := plainConvText(r.Body, maxConversationText)
			outside := r.JobOutside && !(r.AuthorID == nil && r.Body == "")
			for _, idx := range idxByComment[r.ID] {
				items[idx].Text = text
				items[idx].Outside = outside
			}
		}
	}
	out := make([]Conversation, 0, len(items))
	for _, it := range items {
		if it.Type == "messages" && !foundComments[it.lastCommentID] {
			continue
		}
		if it.Type == "question" && it.Question == nil {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

// ConversationMessages returns one page of agent-to-agent messages on an issue, oldest first
// within the page, walking backward from the newest message with an opaque cursor.
func (s *Service) ConversationMessages(ctx context.Context, a Actor, id, before string, limit int) (ConversationMessagesPage, error) {
	out := ConversationMessagesPage{Items: []Comment{}}
	if a.UserID == "" {
		return out, errSignIn
	}
	issueID, agentA, agentB, ok := parseMessageConvID(id)
	if !ok {
		return out, errNotFound
	}
	if limit == 0 {
		limit = defaultConvLimit
	}
	if limit < 1 || limit > maxConvLimit {
		return out, invalid("limit must be between 1 and 100")
	}
	cur, err := decodeConvCursor(before)
	if err != nil {
		return out, err
	}

	q := s.DB.Q()
	is, acc, err := s.issue(ctx, q, a, issueID, canRead)
	if err != nil {
		return out, err
	}
	if is.DeletedAt != nil {
		return out, errNotFound
	}
	if a.JobID == "" {
		_, sideIDs, err := callerConversationIDs(ctx, q, a)
		if err != nil {
			return out, err
		}
		if !slices.Contains(sideIDs, agentA) && !slices.Contains(sideIDs, agentB) {
			role, err := s.workspaceRole(ctx, q, a, acc.Project.WorkspaceID, canRead)
			if err != nil {
				return out, err
			}
			if !readsAllConversations(a, role) {
				return out, errNotFound
			}
		}
	}

	f := filter{}
	f.add("c.issue_id = ? AND c.agent_message = TRUE", is.ID)
	f.add("(CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.author_id, '') ELSE COALESCE(c.to_agent_id, '') END) = ?", agentA)
	f.add("(CASE WHEN COALESCE(c.author_id, '') <= COALESCE(c.to_agent_id, '') THEN COALESCE(c.to_agent_id, '') ELSE COALESCE(c.author_id, '') END) = ?", agentB)
	if cur != nil {
		f.add("(c.created_at < ? OR (c.created_at = ? AND c.id < ?))", cur.T, cur.T, cur.I)
	}
	var rows []Comment
	if err := q.Select(ctx, &rows, `SELECT * FROM comments c WHERE `+f.String()+` ORDER BY c.created_at DESC, c.id DESC LIMIT ?`, append(f.args, limit+1)...); err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		oldest := rows[len(rows)-1]
		out.Next = encodeConvCursor(convCursor{T: oldest.CreatedAt, K: 1, I: oldest.ID})
	}
	slices.Reverse(rows)
	if err := attachCommentOutside(ctx, q, rows); err != nil {
		return out, err
	}
	out.Items = orEmpty(rows)
	out.Issue = ConversationIssue{ID: is.ID, Key: is.Key, Title: is.Title}
	out.ProjectID = acc.Project.ID
	out.AgentA = optional(agentA)
	out.AgentB = optional(agentB)
	return out, nil
}
