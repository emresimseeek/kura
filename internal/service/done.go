package service

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// What a standard can ask for before an issue is finished. All are off at first and hold
// only while standards do.
const (
	// DoneChecked wants a section in the description that says how the work was checked.
	DoneChecked = "checked"
	// DoneBoxes wants every box of the description ticked.
	DoneBoxes = "boxes"
	// DoneCode wants merged code whose build did not fail, in a project with a repository.
	DoneCode = "code"
	// DoneOther wants somebody other than the agent that did the work.
	DoneOther = "other"
)

var doneOrder = []string{DoneChecked, DoneBoxes, DoneCode, DoneOther}

// doneRules checks a list of rules and puts it into one order.
func doneRules(names []string) ([]string, error) {
	for _, name := range names {
		if !slices.Contains(doneOrder, name) {
			return nil, invalid("Unknown rule " + name)
		}
	}
	return slices.DeleteFunc(slices.Clone(doneOrder), func(name string) bool { return !slices.Contains(names, name) }), nil
}

// doneHeadings are what the section for DoneChecked can be called.
var doneHeadings = []string{"How it was checked", "Nasıl kontrol edildi"}

// errDoneUnmet refuses to finish an issue. about names it where it is not the one asked for.
func errDoneUnmet(gaps StandardGaps, about string) error {
	var parts []string
	for _, g := range gaps {
		parts = append(parts, g.Label)
	}
	message := strings.Join(parts, ". ")
	if about != "" {
		message = about + ": " + message
	}
	return &Error{Status: 422, Code: "done_unmet", Message: message, Missing: gaps}
}

// doneReason is why somebody finishes an issue without what is asked for, or empty. Only
// people can say so, because a key would always find a reason.
func doneReason(a Actor, reason *string) (string, error) {
	if reason == nil {
		return "", nil
	}
	if err := a.Person(); err != nil {
		return "", err
	}
	return line("The reason", *reason, 0, 500)
}

// meetDone checks what the standard asks for before an issue is finished. before is empty
// for a new one, about as in errDoneUnmet. With a reason a person goes on without it, and
// the event for the history is returned. A reason that was not needed is not kept.
func (s *Service) meetDone(ctx context.Context, q *store.Q, a Actor, p Project, before, is Issue, reason *string, about string) ([]Event, error) {
	why, err := doneReason(a, reason)
	if err != nil {
		return nil, err
	}
	gaps, err := doneGaps(ctx, q, newRuleBook(q, false), a, p, before, is)
	if err != nil || len(gaps) == 0 {
		return nil, err
	}
	if why == "" {
		return nil, errDoneUnmet(gaps, about)
	}
	return []Event{issueEvent(p, is.ID, "issue.updated").changed("done_reason", nil, &why)}, nil
}

// finishedGaps returns what an issue that is done already lacks by the rules of project p,
// as they would have been for whoever finished it. A key is asked for it where it brings
// such an issue under rules that nobody has asked about yet: a type or project that had
// none is no way around those here. What a person finished is free, and so are finished
// work from an import and a duplicate, whose work goes on in another issue.
func finishedGaps(ctx context.Context, q *store.Q, a Actor, p Project, before, is Issue) (StandardGaps, error) {
	if a.KeyID == "" || is.ResolvedAt == nil || is.DeletedAt != nil {
		return nil, nil
	}
	var by struct {
		ID        string `db:"id"`
		Kind      string `db:"kind"`
		Key       string `db:"api_key_id"`
		Via       string `db:"via"`
		Duplicate bool   `db:"duplicate"`
	}
	err := q.Get(ctx, &by, `SELECT COALESCE(e.actor_id, '') AS id, COALESCE(u.kind, '') AS kind, COALESCE(e.api_key_id, '') AS api_key_id, e.via,
			EXISTS (SELECT 1 FROM issue_links l WHERE l.source_id = e.issue_id AND l.resolved_at = ?) AS duplicate
		FROM events e LEFT JOIN users u ON u.id = e.actor_id WHERE e.issue_id = ? AND e.kind = 'issue.resolved' ORDER BY e.id DESC LIMIT 1`, before.ResolvedAt, is.ID)
	if store.NotFound(err) {
		return nil, nil
	}
	person := by.ID != "" && by.Kind != "agent" && by.Key == ""
	if err != nil || person || by.Duplicate || by.Via == "import" {
		return nil, err
	}
	return doneGaps(ctx, q, newRuleBook(q, false), Actor{UserID: by.ID, Kind: by.Kind, KeyID: a.KeyID}, p, before, is)
}

// keepOriginals refuses to let a key delete issues in which the work of a duplicate goes
// on. The rules before done did not count for that only because of the link, as in
// UnlinkIssues. Duplicates that the key cannot see are none of its doing.
func (s *Service) keepOriginals(ctx context.Context, q *store.Q, a Actor, ids []string) error {
	if a.KeyID == "" || len(ids) == 0 {
		return nil
	}
	var duplicates []string
	if err := q.SelectIn(ctx, &duplicates, `SELECT i.id FROM issue_links l JOIN issues i ON i.id = l.source_id
		WHERE l.target_id IN (?) AND l.resolved_at = i.resolved_at AND i.deleted_at IS NULL ORDER BY l.id`, ids); err != nil {
		return err
	}
	for _, id := range duplicates {
		is, _, err := s.issue(ctx, q, a, id, canRead)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		return fail(409, "wrong_state", is.Key+" was finished as a duplicate of this. Open it again before you delete this")
	}
	return nil
}

// doneGaps returns what an issue lacks to be finished in project p.
func doneGaps(ctx context.Context, q *store.Q, book *ruleBook, a Actor, p Project, before, is Issue) (gaps StandardGaps, err error) {
	types, err := typesOf(ctx, q, a, before, is)
	if err != nil {
		return nil, err
	}
	for _, t := range types {
		r, err := book.issues(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		if r == nil || is.CreatedAt < r.from {
			continue
		}
		for _, name := range r.done {
			gap := StandardMissing{Kind: "done", Name: name}
			if gaps.covers(StandardGaps{gap}) {
				continue
			}
			switch name {
			case DoneChecked:
				if !r.tellsHowChecked(is.Description) {
					gap.Label = "Say how it was checked"
				}
			case DoneBoxes:
				gap.fillBoxes(is.Description)
			case DoneCode:
				err = gap.fillCode(ctx, q, t.ProjectID, p.ID, is.ID)
			case DoneOther:
				var own bool
				if own, err = ownWork(ctx, q, a, before, is); own {
					gap.Label = "Somebody other than the agent has to finish it"
				}
			}
			if err != nil {
				return nil, err
			}
			if gap.Label != "" {
				gaps = append(gaps, gap)
			}
		}
	}
	slices.SortStableFunc(gaps, func(a, b StandardMissing) int {
		return slices.Index(doneOrder, a.Name) - slices.Index(doneOrder, b.Name)
	})
	return gaps, nil
}

// heldType is a type whose rules hold, with its project.
type heldType struct {
	ID        string `db:"id"`
	ProjectID string `db:"project_id"`
}

// typesOf returns the types whose rules hold when is gets finished: the one it has, and
// unless a person finishes it also those that keys took from it, because neither another
// type nor another project is a way around a rule. Kura itself counts like a key: it
// finishes issues when code is merged, and nobody looked at the type then.
func typesOf(ctx context.Context, q *store.Q, a Actor, before, is Issue) ([]heldType, error) {
	types := []heldType{{is.TypeID, is.ProjectID}}
	if before.ID == "" || a.UserID != "" && a.KeyID == "" {
		return types, nil
	}
	var old []heldType
	if err := q.Select(ctx, &old, `SELECT t.id, t.project_id FROM issue_types t WHERE t.id IN (SELECT e.old_value FROM events e WHERE e.issue_id = ? AND e.field = 'type_id' AND e.api_key_id IS NOT NULL)
		OR t.id IN (SELECT k.type_id FROM issue_keys k WHERE k.issue_id = ?) ORDER BY t.id`, is.ID, is.ID); err != nil {
		return nil, err
	}
	for _, t := range append(old, heldType{before.TypeID, before.ProjectID}) {
		if !slices.Contains(types, t) {
			types = append(types, t)
		}
	}
	return types, nil
}

// tellsHowChecked reports whether a text says how the work was checked.
func (r *rule) tellsHowChecked(text string) bool {
	filled := r.filled(text)
	return slices.ContainsFunc(doneHeadings, func(name string) bool { return filled[typeKey(name)] })
}

func (g *StandardMissing) fillBoxes(text string) {
	total, done := refs.Checklist(text)
	switch g.Count = total - done; g.Count {
	case 0:
	case 1:
		g.Label = "1 box is still open"
	default:
		g.Label = strconv.Itoa(g.Count) + " boxes are still open"
	}
}

// fillCode looks at the merged code of an issue, as far as Kura read it itself. What a key
// says belongs to the issue proves nothing, and neither does code that only refers to it.
// asking is the project whose rule it is, and projectID the one of the issue, which can
// have moved. Nothing is asked for where the rule is from a project without a repository.
func (g *StandardMissing) fillCode(ctx context.Context, q *store.Q, asking, projectID, issueID string) error {
	var connected bool
	if err := q.Get(ctx, &connected, `SELECT EXISTS (SELECT 1 FROM project_repos WHERE project_id = ? AND enabled)`, asking); err != nil || !connected {
		return err
	}
	var merged []doneCode
	if err := q.Select(ctx, &merged, `SELECT c.repo_id, c.number, c.sha, CASE WHEN pr.enabled THEN CASE WHEN c.sha = gr.head THEN gr.build_state ELSE c.build_state END END AS build_state`+
		projectCodeFrom+`JOIN git_change_issues ci ON ci.change_id = c.id
		WHERE ci.issue_id = ? AND ci.moves AND NOT ci.by_key AND NOT ci.removed AND c.state = 'merged' AND pr.project_id IN (?, ?) AND `+codeKnown+codeOrder, issueID, asking, projectID); err != nil {
		return err
	}
	g.judge(merged)
	return nil
}

// doneCode is a merged pull request or commit of an issue.
type doneCode struct {
	RepoID     string  `db:"repo_id"`
	Number     *int64  `db:"number"`
	SHA        *string `db:"sha"`
	BuildState *string `db:"build_state"`
}

// judge looks at merged code, the newest first. In each repository the newest counts,
// because it has the older one in it: a second pull request repairs the build of the first.
func (g *StandardMissing) judge(merged []doneCode) {
	if len(merged) == 0 {
		g.Label = "No merged code yet"
		return
	}
	seen := map[string]bool{}
	for _, c := range merged {
		if seen[c.RepoID] {
			continue
		}
		seen[c.RepoID] = true
		if deref(c.BuildState) != "failed" {
			continue
		}
		if c.Number != nil {
			g.Change = "#" + strconv.FormatInt(*c.Number, 10)
		} else {
			g.Change = deref(c.SHA)[:min(7, len(deref(c.SHA)))]
		}
		g.Label = "The build of " + g.Change + " failed"
		return
	}
}

// ownWork reports whether the one who finishes an issue is an agent that did the work. An
// agent did it when the issue is or was assigned to it while it was in progress, when it
// gave the issue away itself, or when it made the issue finished as it is. All names of an
// agent are one here, because its key could sign with any of them. Kura finishes issues by
// itself when code is merged or an issue is closed elsewhere. Nobody here looked at it then,
// so work of an agent waits.
func ownWork(ctx context.Context, q *store.Q, a Actor, before, is Issue) (bool, error) {
	if a.Kind != "agent" && a.UserID != "" {
		return false, nil
	}
	if before.ID == "" {
		return a.Kind == "agent", nil
	}
	var steps []workStep
	if err := q.Select(ctx, &steps, `SELECT CASE WHEN e.kind = 'issue.created' THEN e.kind ELSE e.field END AS field, COALESCE(ma.program_of, e.actor_id, '') AS actor_id,
			COALESCE(mo.program_of, e.old_value, '') AS old_value, COALESCE(mn.program_of, e.new_value, '') AS new_value, COALESCE(o.category, '') AS old_category, COALESCE(n.category, '') AS new_category
		FROM events e LEFT JOIN statuses o ON o.id = e.old_value LEFT JOIN statuses n ON n.id = e.new_value
		LEFT JOIN users ma ON ma.id = e.actor_id LEFT JOIN users mo ON mo.id = e.old_value LEFT JOIN users mn ON mn.id = e.new_value
		WHERE e.issue_id = ? AND (e.field IN ('status_id', 'assignee_id') OR e.kind = 'issue.created') ORDER BY e.id`, is.ID); err != nil {
		return false, err
	}
	category, err := statusCategory(ctx, q, before.StatusID)
	if err != nil {
		return false, err
	}
	names := []string{deref(before.AssigneeID), deref(is.AssigneeID), a.UserID}
	for i, id := range names {
		if names[i], err = mainAgent(ctx, q, id); err != nil {
			return false, err
		}
	}
	who := append(workedOn(steps, category, names[0]), names[0], names[1])
	if a.UserID != "" {
		return slices.Contains(who, names[2]), nil
	}
	for _, id := range who {
		if agent, err := isAgent(ctx, q, optional(id)); err != nil || agent {
			return agent, err
		}
	}
	return false, nil
}

// workStep is a change of the status or the assignee of an issue, or that it was made.
// Agents stand for all of their names.
type workStep struct {
	// Field is issue.created for the latter.
	Field string `db:"field"`
	Actor string `db:"actor_id"`
	Old   string `db:"old_value"`
	New   string `db:"new_value"`
	// The categories are empty for a change of the assignee and when the status is gone.
	Was string `db:"old_category"`
	Is  string `db:"new_category"`
}

// workedOn returns who had an issue while it was in progress, who began it, who gave it
// away before that, because nobody can tell what they had done by then, and who made it
// when it was finished at once. category and assignee are the present ones.
func workedOn(steps []workStep, category, assignee string) (who []string) {
	// The first change of each says what it was at the beginning.
	for _, st := range slices.Backward(steps) {
		switch st.Field {
		case "status_id":
			category = st.Was
		case "assignee_id":
			assignee = st.Old
		}
	}
	add := func(id string) {
		if id != "" && !slices.Contains(who, id) {
			who = append(who, id)
		}
	}
	for i := -1; i < len(steps); i++ {
		if i >= 0 {
			switch st := steps[i]; st.Field {
			case "status_id":
				if category = st.Is; category == inProgress {
					add(st.Actor)
				}
			case "assignee_id":
				if st.Actor == st.Old {
					add(st.Old)
				}
				assignee = st.New
			default:
				if category == "done" {
					add(st.Actor)
				}
			}
		}
		if category == inProgress {
			add(assignee)
		}
	}
	return who
}

// refileDone keeps issues from being finished by a change of their status itself, where
// something is asked for before that. Whoever changes the status sees which one it is
// about, and can finish it like any other.
func refileDone(ctx context.Context, q *store.Q, a Actor, p Project, statusID string) error {
	issues, err := selectIssues(ctx, q, `WHERE i.project_id = ? AND i.status_id = ? AND i.resolved_at IS NULL AND i.deleted_at IS NULL ORDER BY i.number`, p.ID, statusID)
	if err != nil {
		return err
	}
	book := newRuleBook(q, false)
	for _, is := range issues {
		r, err := book.issues(ctx, is.TypeID)
		if err != nil {
			return err
		}
		if r == nil || len(r.done) == 0 {
			continue
		}
		if err := q.Get(ctx, &is.Description, `SELECT description FROM issues WHERE id = ?`, is.ID); err != nil {
			return err
		}
		if gaps, err := doneGaps(ctx, q, book, a, p, is, is); err != nil {
			return err
		} else if len(gaps) > 0 {
			return errDoneUnmet(gaps, is.Key)
		}
	}
	return nil
}
