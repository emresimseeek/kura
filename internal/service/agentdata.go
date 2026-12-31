package service

import (
	"context"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// The states of an agent on an issue. An issue without one has no agent, or
// one that nothing is known about.
const (
	agentNeedsApproval = "needs_approval"
	agentQueued        = "queued"
	agentWorking       = "working"
	agentNotStarted    = "not_started"
	// agentQuiet is working without a sign of life for the time of the project.
	agentQuiet = "quiet"
	// agentWaiting is working with an open question.
	agentWaiting = "waiting"
	// agentStopped is one that a person stopped. It keeps the issue and may not change it.
	agentStopped = "stopped"
)

var agentStates = []string{agentNeedsApproval, agentQueued, agentWorking, agentNotStarted, agentQuiet, agentWaiting, agentStopped}

const (
	maxAgentText = 4000

	maxHandoverPart = 2000

	maxQuestion           = 1000
	maxExplanation        = 4000
	minQuestionAnswer     = 2
	maxQuestionAnswer     = 4
	maxReadyAnswer        = 200
	maxAnswer             = 4000
	maxPlan               = 10_000
	maxAgentQuestionTexts = 10
)

const (
	closedIssueFinished = "issue_finished"
	closedIssueTaken    = "issue_taken"
	closedAgentStopped  = "agent_stopped"
	closedAgentRemoved  = "agent_removed"
	closedImported      = "imported"
)

// agentQuietTimes are the minutes a project can choose. 0 is off.
var agentQuietTimes = []int64{0, 30, 60, 120, 240}

const defaultQuietMinutes = 60

// Handover is what somebody leaves for whoever goes on with an issue.
type Handover struct {
	ID       string  `db:"id" json:"id"`
	IssueID  string  `db:"issue_id" json:"issue_id"`
	AuthorID *string `db:"author_id" json:"author_id"`
	Imported *string `db:"imported_name" json:"imported_name"`
	Done     string  `db:"done" json:"done"`
	NotDone  string  `db:"not_done" json:"not_done"`
	// Location is the branch, the pull request and the files.
	Location  string `db:"location" json:"location"`
	WatchOut  string `db:"watch_out" json:"watch_out"`
	CreatedAt int64  `db:"created_at" json:"created_at"`
	// Outside says that a job on text from outside wrote it. It is shown as data, and another
	// agent that is handed it is confined, as one that is handed a comment of such a job.
	Outside bool `db:"outside_job" json:"outside,omitempty"`
}

const handoverColumns = "id, issue_id, author_id, imported_name, done, not_done, location, watch_out, created_at, outside_job"

// check trims the parts. At least one has to say something.
func (h *Handover) check() (err error) {
	for _, part := range []struct {
		name  string
		value *string
	}{{"Done", &h.Done}, {"Not done", &h.NotDone}, {"Where", &h.Location}, {"What to watch", &h.WatchOut}} {
		if *part.value, err = text(part.name, *part.value, 0, maxHandoverPart); err != nil {
			return invalid(part.name + " can have 2000 characters")
		}
	}
	if h.Done+h.NotDone+h.Location+h.WatchOut == "" {
		return invalid("The handover note is empty")
	}
	return nil
}

func insertHandover(ctx context.Context, q *store.Q, h Handover) error {
	return q.Insert(ctx, "handovers", handoverColumns, h.ID, h.IssueID, h.AuthorID, h.Imported, h.Done, h.NotDone, h.Location, h.WatchOut, h.CreatedAt, h.Outside)
}

// What an agent can put before a person.
const (
	kindQuestion = "question"
	// kindPlan is what it is going to do, which a person approves or sends back.
	kindPlan = "plan"
)

// QuestionText is one follow-up message in an ask-back exchange on a question.
type QuestionText struct {
	ID         string  `db:"id" json:"id"`
	QuestionID string  `db:"question_id" json:"question_id"`
	AuthorID   *string `db:"author_id" json:"author_id"`
	Imported   *string `db:"imported_name" json:"imported_name"`
	Body       string  `db:"body" json:"body"`
	ForAsker   bool    `db:"for_asker" json:"-"`
	CreatedAt  int64   `db:"created_at" json:"created_at"`
}

const questionTextColumns = "id, question_id, author_id, imported_name, body, for_asker, created_at"

const (
	deliveryNoSession = "no_session"
	deliveryUnopened  = "unopened"

	deliveryReasonNoHook       = "no_hook"
	deliveryReasonAsleep       = "asleep"
	deliveryReasonNoConnection = "no_connection"

	deliveryNextUnopened     = "It stays in the inbox."
	deliveryNextNoHook       = "It sees this at its next call."
	deliveryNextNoHookSetup  = "It sees this at its next call. Its owner sets the hook up on Connect a program."
	deliveryNextAsleep       = "It sees this at its next call, or when a session with the hook opens."
	deliveryNextNoConnection = "They see this in Kura, or can connect a program for this project."
)

// QuestionDelivery summarizes whether the receiver's wake hook opened an open question
// and, when no open session can be woken, the reason and next step.
// It never exposes IP addresses, session IDs, folder names, repositories, key prefixes,
// or names of other workspaces and projects.
type QuestionDelivery struct {
	State         string `json:"state" enum:"no_session,unopened"`
	Tries         int    `json:"tries,omitempty"`
	Reason        string `json:"reason,omitempty" enum:"no_hook,asleep,no_connection"`
	Program       string `json:"program,omitempty"`
	LastUsedAt    *int64 `json:"last_used_at,omitempty"`
	HookSupported bool   `json:"hook_supported,omitempty"`
	Next          string `json:"next,omitempty"`
}

const (
	waitForOne           = "one"
	waitForAll           = "all"
	maxQuestionReceivers = 10
)

// QuestionReceiver tracks one receiver of a multi-receiver question.
// Rows are stored only when a question has two or more distinct receivers.
type QuestionReceiver struct {
	QuestionID string            `db:"question_id" json:"-"`
	UserID     *string           `db:"user_id" json:"user_id"`
	Position   int               `db:"position" json:"-"`
	SeenAt     *int64            `db:"seen_at" json:"seen_at"`
	SeenBy     *string           `db:"seen_by" json:"seen_by"`
	Answer     *string           `db:"answer" json:"answer"`
	AnsweredBy *string           `db:"answered_by" json:"answered_by"`
	AnsweredAt *int64            `db:"answered_at" json:"answered_at"`
	CommentID  *string           `db:"comment_id" json:"comment_id"`
	Delivery   *QuestionDelivery `db:"-" json:"delivery,omitempty"`
}

const questionReceiverColumns = "question_id, user_id, position, seen_at, seen_by, answer, answered_by, answered_at, comment_id"

// Question is what an agent needs from a person to go on. A plan is one too: Body is its
// text, and Answer what the person wrote, which is empty when they only approved.
type Question struct {
	ID          string   `db:"id" json:"id"`
	Kind        string   `db:"kind" json:"kind" enum:"question,plan"`
	IssueID     *string  `db:"issue_id" json:"issue_id"`
	ProjectID   *string  `db:"project_id" json:"project_id" doc:"Set exactly when issue_id is null"`
	AskedBy     *string  `db:"asked_by" json:"asked_by"`
	Imported    *string  `db:"imported_name" json:"imported_name"`
	Body        string   `db:"body" json:"body"`
	Explanation string   `db:"explanation" json:"explanation"`
	OptionsRaw  string   `db:"options" json:"-"`
	Options     []string `db:"-" json:"options"`
	State       string   `db:"state" json:"state" enum:"open,answered,withdrawn,closed"`
	Answer      *string  `db:"answer" json:"answer"`
	// Approved is null until a person has decided about a plan, and always for a question.
	Approved   *bool   `db:"approved" json:"approved" doc:"Whether a plan was approved or sent back. null for a question and until then"`
	AnsweredBy *string `db:"answered_by" json:"answered_by"`
	// AnsweredName is for the one who answered what Imported is for the asker.
	AnsweredName *string `db:"answered_name" json:"answered_name"`
	// CommentID is the answer in the thread.
	CommentID *string `db:"comment_id" json:"comment_id"`
	// ForPerson marks a question that only a person (or their own agent) may answer.
	ForPerson     bool               `db:"for_person" json:"for_person"`
	PassedOnBy    *string            `db:"passed_on_by" json:"passed_on_by"`
	ToUserID      *string            `db:"to_user" json:"to_user_id"`
	WaitFor       string             `db:"wait_for" json:"wait_for" enum:"one,all"`
	Receivers     []QuestionReceiver `db:"-" json:"receivers"`
	Holds         bool               `db:"holds" json:"holds" doc:"True when this question or plan holds the issue until settled"`
	WaitsForAsker bool               `db:"waits_for_asker" json:"waits_for_asker" doc:"True when open and asked back to the asker"`
	SeenAt        *int64             `db:"seen_at" json:"seen_at"`
	SeenBy        *string            `db:"seen_by" json:"seen_by"`
	ClosedReason  *string            `db:"closed_reason" json:"closed_reason" enum:"issue_finished,issue_taken,agent_stopped,agent_removed,imported"`
	AskedTalk     *string            `db:"asked_talk" json:"-"`
	CreatedAt     int64              `db:"created_at" json:"created_at"`
	ClosedAt      *int64             `db:"closed_at" json:"closed_at"`
	Texts         []QuestionText     `db:"-" json:"texts"`
	// Outside says that a job on text from outside asked it. Agents are shown it as data.
	Outside bool `db:"outside_job" json:"outside,omitempty"`
	// AddedText is the follow-up or note appended by this write, if any.
	AddedText *QuestionText     `db:"-" json:"-"`
	Delivery  *QuestionDelivery `db:"-" json:"delivery,omitempty"`
}

const questionColumns = "id, issue_id, project_id, kind, asked_by, imported_name, body, explanation, options, state, answer, approved, answered_by, answered_name, comment_id, for_person, passed_on_by, to_user, wait_for, holds, waits_for_asker, seen_at, seen_by, closed_reason, asked_talk, created_at, closed_at, outside_job"

var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// check trims the texts of the question and its ready answers.
func (x *Question) check() error {
	return x.checkWith(deref(x.ToUserID) != "" || len(x.Receivers) > 0)
}

func (x *Question) checkWith(allowEmptyOptions bool) (err error) {
	// The answer quotes the question line by line, in the name of who answers. A
	// line break of another kind would end the quotation.
	x.Body, x.Explanation = lineBreaks.Replace(x.Body), lineBreaks.Replace(x.Explanation)
	if x.Kind == kindPlan {
		if x.Explanation != "" || len(x.Options) > 0 {
			return invalid("A plan has no explanation and no ready answers")
		}
		x.Options, x.OptionsRaw = []string{}, "[]"
		x.Body, err = text("Plan", x.Body, 1, maxPlan)
		return err
	}
	if x.Body, err = text("Question", x.Body, 1, maxQuestion); err != nil {
		return err
	}
	if x.Explanation, err = text("Explanation", x.Explanation, 0, maxExplanation); err != nil {
		return err
	}
	if len(x.Options) == 0 {
		if !allowEmptyOptions {
			return invalid("A question needs two to four ready answers, or a named person")
		}
		x.Options, x.OptionsRaw = []string{}, "[]"
		return nil
	}
	if len(x.Options) < minQuestionAnswer || len(x.Options) > maxQuestionAnswer {
		return invalid("A question needs two to four ready answers")
	}
	options := make([]string, 0, len(x.Options))
	for _, option := range x.Options {
		if option, err = line("Ready answer", option, 1, maxReadyAnswer); err != nil {
			return err
		}
		if slices.Contains(options, option) {
			return invalid("Two ready answers are the same")
		}
		options = append(options, option)
	}
	x.Options, x.OptionsRaw = options, toJSON(options)
	return nil
}

func insertQuestion(ctx context.Context, q *store.Q, x Question) error {
	waitFor := x.WaitFor
	if waitFor == "" {
		waitFor = waitForOne
	}
	return q.Insert(ctx, "questions", questionColumns, x.ID, x.IssueID, x.ProjectID, x.Kind, x.AskedBy, x.Imported, x.Body, x.Explanation, x.OptionsRaw, x.State,
		x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName, x.CommentID, x.ForPerson, x.PassedOnBy, x.ToUserID, waitFor,
		x.Holds, x.WaitsForAsker, x.SeenAt, x.SeenBy, x.ClosedReason, x.AskedTalk, x.CreatedAt, x.ClosedAt, x.Outside)
}

func insertQuestionReceiver(ctx context.Context, q *store.Q, r QuestionReceiver) error {
	return q.Insert(ctx, "question_receivers", questionReceiverColumns, r.QuestionID, r.UserID, r.Position, r.SeenAt, r.SeenBy, r.Answer, r.AnsweredBy, r.AnsweredAt, r.CommentID)
}

// loadQuestionReceivers attaches explicit receiver rows in position order to each question.
func loadQuestionReceivers(ctx context.Context, q *store.Q, qs []*Question) error {
	if len(qs) == 0 {
		return nil
	}
	ids := make([]string, len(qs))
	byID := make(map[string]*Question, len(qs))
	for i, x := range qs {
		x.Receivers = []QuestionReceiver{}
		if x.WaitFor == "" {
			x.WaitFor = waitForOne
		}
		ids[i] = x.ID
		byID[x.ID] = x
	}
	for chunk := range slices.Chunk(ids, 500) {
		var rows []QuestionReceiver
		if err := q.SelectIn(ctx, &rows, `SELECT `+questionReceiverColumns+` FROM question_receivers WHERE question_id IN (?) ORDER BY question_id, position`, chunk); err != nil {
			return err
		}
		for _, row := range rows {
			if target := byID[row.QuestionID]; target != nil {
				target.Receivers = append(target.Receivers, row)
			}
		}
	}
	return nil
}

func insertQuestionText(ctx context.Context, q *store.Q, t QuestionText) error {
	return q.Insert(ctx, "question_texts", questionTextColumns, t.ID, t.QuestionID, t.AuthorID, t.Imported, t.Body, t.ForAsker, t.CreatedAt)
}

// loadQuestionTexts attaches follow-up texts in creation order to each question.
func loadQuestionTexts(ctx context.Context, q *store.Q, qs []*Question) error {
	if len(qs) == 0 {
		return nil
	}
	ids := make([]string, len(qs))
	byID := make(map[string]*Question, len(qs))
	for i, x := range qs {
		x.Texts = []QuestionText{}
		ids[i] = x.ID
		byID[x.ID] = x
	}
	for chunk := range slices.Chunk(ids, 500) {
		var rows []QuestionText
		if err := q.SelectIn(ctx, &rows, `SELECT `+questionTextColumns+` FROM question_texts WHERE question_id IN (?) ORDER BY question_id, id`, chunk); err != nil {
			return err
		}
		for _, row := range rows {
			if target := byID[row.QuestionID]; target != nil {
				target.Texts = append(target.Texts, row)
			}
		}
	}
	return nil
}

// selectQuestions runs rest after "FROM questions". It does not check access.
func selectQuestions(ctx context.Context, q *store.Q, rest string, args ...any) ([]Question, error) {
	out := []Question{}
	err := q.Select(ctx, &out, `SELECT `+questionColumns+` FROM questions `+rest, args...)
	if err != nil {
		return nil, err
	}
	ptrs := make([]*Question, len(out))
	for i := range out {
		out[i].Options = orEmpty(fromJSON[[]string](out[i].OptionsRaw))
		ptrs[i] = &out[i]
	}
	if err := loadQuestionTexts(ctx, q, ptrs); err != nil {
		return nil, err
	}
	if err := loadQuestionReceivers(ctx, q, ptrs); err != nil {
		return nil, err
	}
	return out, nil
}

// SystemNotice tells an administrator about the installation. It stands in the
// inbox but belongs to no workspace.
type SystemNotice struct {
	ID         string         `db:"id" json:"id"`
	UserID     string         `db:"user_id" json:"-"`
	Kind       string         `db:"kind" json:"kind"`
	DetailsRaw string         `db:"details" json:"-"`
	Details    map[string]any `db:"-" json:"details"`
	ReadAt     *int64         `db:"read_at" json:"read_at"`
	CreatedAt  int64          `db:"created_at" json:"created_at"`
}
