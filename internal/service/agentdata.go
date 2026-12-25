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

	maxQuestion       = 1000
	maxExplanation    = 4000
	minQuestionAnswer = 2
	maxQuestionAnswer = 4
	maxReadyAnswer    = 200
	maxAnswer         = 4000
	maxPlan           = 10_000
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
}

const handoverColumns = "id, issue_id, author_id, imported_name, done, not_done, location, watch_out, created_at"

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
	return q.Insert(ctx, "handovers", handoverColumns, h.ID, h.IssueID, h.AuthorID, h.Imported, h.Done, h.NotDone, h.Location, h.WatchOut, h.CreatedAt)
}

// What an agent can put before a person.
const (
	kindQuestion = "question"
	// kindPlan is what it is going to do, which a person approves or sends back.
	kindPlan = "plan"
)

// Question is what an agent needs from a person to go on. A plan is one too: Body is its
// text, and Answer what the person wrote, which is empty when they only approved.
type Question struct {
	ID          string   `db:"id" json:"id"`
	Kind        string   `db:"kind" json:"kind" enum:"question,plan"`
	IssueID     string   `db:"issue_id" json:"issue_id"`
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
	// ForPerson marks a question that only a person may answer.
	ForPerson  bool    `db:"for_person" json:"for_person"`
	PassedOnBy *string `db:"passed_on_by" json:"passed_on_by"`
	ToUserID   *string `db:"to_user" json:"to_user_id"`
	CreatedAt  int64   `db:"created_at" json:"created_at"`
	ClosedAt   *int64  `db:"closed_at" json:"closed_at"`
}

const questionColumns = "id, issue_id, kind, asked_by, imported_name, body, explanation, options, state, answer, approved, answered_by, answered_name, comment_id, for_person, passed_on_by, to_user, created_at, closed_at"

var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// check trims the texts of the question and its ready answers.
func (x *Question) check() (err error) {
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
	return q.Insert(ctx, "questions", questionColumns, x.ID, x.IssueID, x.Kind, x.AskedBy, x.Imported, x.Body, x.Explanation, x.OptionsRaw, x.State,
		x.Answer, x.Approved, x.AnsweredBy, x.AnsweredName, x.CommentID, x.ForPerson, x.PassedOnBy, x.ToUserID, x.CreatedAt, x.ClosedAt)
}

// selectQuestions runs rest after "FROM questions". It does not check access.
func selectQuestions(ctx context.Context, q *store.Q, rest string, args ...any) ([]Question, error) {
	out := []Question{}
	err := q.Select(ctx, &out, `SELECT `+questionColumns+` FROM questions `+rest, args...)
	for i := range out {
		out[i].Options = orEmpty(fromJSON[[]string](out[i].OptionsRaw))
	}
	return out, err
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
