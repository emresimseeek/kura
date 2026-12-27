package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// Many issues in one call. docs/api.md, "Issues", has the rules.

const (
	// maxPlanIssues is how many entries a call can have besides its main issue.
	maxPlanIssues = 50
	// maxPlanBlockers is how many blocked_by all entries of a call have together. Each can be
	// an issue to look up while the project is locked.
	maxPlanBlockers = 500
	// noParent is what an entry says that stands on its own.
	noParent = "none"
)

// PlannedIssue is one more issue of a call. ParentID stays empty: Parent takes its place.
type PlannedIssue struct {
	IssueInput
	Ref       string   `json:"ref,omitempty" doc:"A name for this entry, only in this call"`
	Parent    *string  `json:"parent,omitempty" doc:"The ref of an entry above, an ID or a key. The main issue when empty or not given, and none for no parent"`
	BlockedBy []string `json:"blocked_by,omitempty" doc:"Refs in any order, IDs or keys"`
	// Problem is what the caller found wrong with the entry. It is refused then, together
	// with all others that are.
	Problem string `json:"-"`
}

type IssuePlanInput struct {
	Issue IssueInput     `json:"issue" doc:"The main issue"`
	Plan  []PlannedIssue `json:"plan" minItems:"1" maxItems:"50"`
	// Problem is that of the main issue, as in PlannedIssue.
	Problem string `json:"-"`
}

// IssuePlan is what a call made, the main issue first.
type IssuePlan struct {
	AlreadyCreated bool        `json:"already_created" doc:"Whether an earlier call with the same content made them"`
	Issues         []PlanIssue `json:"issues"`
}

type PlanIssue struct {
	Ref             string       `json:"ref"`
	ID              string       `json:"id"`
	Key             string       `json:"key"`
	Title           string       `json:"title"`
	StatusID        string       `json:"status_id"`
	StandardMissing StandardGaps `json:"standard_missing"`
}

// planCheck collects what is wrong with a plan, so that one answer can tell all of it.
type planCheck struct {
	in   IssuePlanInput
	refs map[string]int
	// parents has the entry above each one, -1 for the main issue and less for any other.
	parents []int
	// lost are the entries whose parent was refused, so nothing can be said about the two.
	lost map[int]bool
	// blockers are the entries that block each one.
	blockers [][]int
	// problems begins with those of the main issue.
	problems  [][]string
	circles   []string
	unchecked []string
	// template says that the entries are the sub-issues of one. Whoever named it has written
	// no entries, and knows no refs.
	template bool
}

const (
	belowMain  = -1
	belowOther = -2
)

// checkPlan looks at what the entries say about each other.
func checkPlan(in IssuePlanInput) *planCheck {
	n := len(in.Plan)
	c := &planCheck{in: in, refs: map[string]int{}, lost: map[int]bool{}, parents: make([]int, n), blockers: make([][]int, n), problems: make([][]string, n+1)}
	c.wrong(belowMain, in.Problem)
	if in.Issue.FileID != nil {
		c.wrong(belowMain, "file_id is not supported in a plan")
	}
	for i := range in.Plan {
		e := &in.Plan[i]
		c.wrong(i, e.Problem)
		if e.FileID != nil {
			c.wrong(i, "file_id is not supported in a plan")
		}
		e.Ref = strings.TrimSpace(e.Ref)
		if e.ParentID != nil {
			c.wrong(i, "Use parent, not parent_id")
		}
		switch _, taken := c.refs[e.Ref]; {
		case e.Ref == "":
		case strings.EqualFold(e.Ref, noParent):
			c.wrong(i, `The ref "none" means no parent. Choose another one`)
		case len(e.Ref) > 100:
			c.wrong(i, "The ref is too long")
		case taken:
			c.wrong(i, "Another entry has the same ref")
		default:
			c.refs[e.Ref] = i
		}
	}
	for i, e := range in.Plan {
		c.parents[i] = belowMain
		if parent := strings.TrimSpace(deref(e.Parent)); parent != "" {
			above, ok := c.refs[parent]
			switch {
			case !ok:
				c.parents[i] = belowOther
			case above >= i:
				c.parents[i], c.lost[i] = belowOther, true
				c.wrong(i, "Its parent "+QuoteName(brief(parent, 60))+" has to stand above it in the plan")
			default:
				c.parents[i] = above
			}
		}
		for _, ref := range e.BlockedBy {
			j, ok := c.refs[strings.TrimSpace(ref)]
			switch {
			case !ok || slices.Contains(c.blockers[i], j):
			case j == i:
				c.wrong(i, "It cannot block itself")
			default:
				c.blockers[i] = append(c.blockers[i], j)
			}
		}
	}
	c.findCircles()
	return c
}

// findCircles names entries that wait for each other.
func (c *planCheck) findCircles() {
	const seen, passed = 1, 2
	state := make([]int, len(c.blockers))
	var path []int
	var visit func(i int)
	visit = func(i int) {
		state[i] = seen
		path = append(path, i)
		for _, j := range c.blockers[i] {
			switch state[j] {
			case 0:
				visit(j)
			case seen:
				var names []string
				for _, k := range path[slices.Index(path, j):] {
					names = append(names, c.name(k))
				}
				c.circles = append(c.circles, "These block each other in a circle: "+strings.Join(names, ", "))
			}
		}
		path, state[i] = path[:len(path)-1], passed
	}
	for i := range c.blockers {
		if state[i] == 0 {
			visit(i)
		}
	}
}

// wrong notes a problem of an entry, or with belowMain of the main issue. It says each once.
func (c *planCheck) wrong(i int, problem string) {
	if problem = strings.TrimRight(problem, "."); problem != "" && !slices.Contains(c.problems[i+1], problem) {
		c.problems[i+1] = append(c.problems[i+1], problem)
	}
}

// refused is wrong for the answer of a rule. Other failures come back.
func (c *planCheck) refused(i int, err error) error {
	if errors.Is(err, errOutsideScope) {
		return err
	}
	status, _, message := StatusOf(err)
	if err != nil && status >= http.StatusInternalServerError {
		return err
	}
	if err != nil {
		c.wrong(i, message)
	}
	return nil
}

func (c *planCheck) name(i int) string {
	if i == belowMain {
		return "Main issue"
	}
	title := strings.Join(strings.Fields(deref(c.in.Plan[i].Title)), " ")
	if c.template {
		return "Sub-issue " + strconv.Itoa(i+1) + ` of the template ("` + brief(title, 60) + `")`
	}
	var about []string
	if ref := c.in.Plan[i].Ref; ref != "" {
		about = append(about, "ref "+QuoteName(brief(ref, 60)))
	}
	if title != "" {
		about = append(about, QuoteName(brief(title, 60)))
	}
	name := "Entry " + strconv.Itoa(i+1)
	if len(about) > 0 {
		name += " (" + strings.Join(about, ", ") + ")"
	}
	return name
}

func brief(v string, most int) string {
	if r := []rune(v); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return v
}

// err is one refusal for all that is wrong, or nil.
func (c *planCheck) err() error {
	var lines []string
	for i, problems := range c.problems {
		if len(problems) > 0 {
			lines = append(lines, c.name(i-1)+": "+strings.Join(problems, ". "))
		}
	}
	lines = append(lines, c.circles...)
	if len(lines) == 0 {
		return nil
	}
	if len(c.unchecked) > 0 {
		what := "entry "
		if c.template {
			what = "sub-issue "
		}
		lines = append(lines, "Not fully checked, because what is above was refused: "+what+strings.Join(c.unchecked, ", "))
	}
	return invalid("Nothing was created.\n" + strings.Join(lines, "\n"))
}

// planHash tells a call apart from every other one.
func planHash(a Actor, projectID string, in IssuePlanInput) string {
	sum := sha256.Sum256([]byte(a.UserID + "\n" + projectID + "\n" + toJSON(in)))
	return hex.EncodeToString(sum[:])
}

// planPlace is the plan_hash of the entry at i, next to the ID of the main issue.
func planPlace(mainID string, i int) string { return mainID + ":" + strconv.Itoa(i+1) }

// CreateIssuePlan makes an issue and more that belong to it, all of them or none. The same
// call again finds what the first one made.
func (s *Service) CreateIssuePlan(ctx context.Context, a Actor, projectID string, in IssuePlanInput) (IssuePlan, error) {
	if len(in.Plan) == 0 || len(in.Plan) > maxPlanIssues {
		return IssuePlan{}, invalid("A plan has 1 to " + strconv.Itoa(maxPlanIssues) + " entries")
	}
	blockers := 0
	for _, e := range in.Plan {
		blockers += len(e.BlockedBy)
	}
	if blockers > maxPlanBlockers {
		return IssuePlan{}, invalid("The entries of a plan can have at most " + strconv.Itoa(maxPlanBlockers) + " blocked_by together")
	}
	aboutMany(ctx)
	hash := planHash(a, projectID, in)
	var out IssuePlan
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		// Keys mean issues of this workspace.
		a.WorkspaceID = acc.Project.WorkspaceID
		// Of two calls at once the second sees what the first one made.
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if in.Problem == "" {
			if out, err = s.plannedBefore(ctx, q, a, hash, in); err != nil || out.AlreadyCreated {
				return err
			}
		}
		if err := reserveJobIssues(ctx, q, a, 1+len(in.Plan)); err != nil {
			return err
		}
		out, err = s.createPlan(ctx, q, a, acc, hash, in)
		return err
	})
	if err != nil {
		return IssuePlan{}, err
	}
	return out, nil
}

// plannedBefore finds the issues of the same call, while its main one is still to be done.
func (s *Service) plannedBefore(ctx context.Context, q *store.Q, a Actor, hash string, in IssuePlanInput) (IssuePlan, error) {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE plan_hash = ? AND deleted_at IS NULL AND resolved_at IS NULL ORDER BY id DESC`, hash); err != nil {
		return IssuePlan{}, err
	}
	main, err := s.visibleIssues(ctx, q, a, ids)
	if err != nil || len(main) == 0 {
		return IssuePlan{}, err
	}
	places := make([]string, len(in.Plan))
	for i := range places {
		places[i] = planPlace(main[0].ID, i)
	}
	var rest []struct {
		ID    string `db:"id"`
		Place string `db:"plan_hash"`
	}
	if err := q.SelectIn(ctx, &rest, `SELECT id, plan_hash FROM issues WHERE plan_hash IN (?)`, places); err != nil {
		return IssuePlan{}, err
	}
	at := map[string]string{}
	ids = nil
	for _, r := range rest {
		at[r.Place] = r.ID
		ids = append(ids, r.ID)
	}
	seen, err := s.visibleIssues(ctx, q, a, ids)
	if err != nil {
		return IssuePlan{}, err
	}
	out := IssuePlan{AlreadyCreated: true, Issues: []PlanIssue{planned("", main[0])}}
	for i, place := range places {
		if j := slices.IndexFunc(seen, func(is Issue) bool { return is.ID == at[place] }); j >= 0 {
			out.Issues = append(out.Issues, planned(strings.TrimSpace(in.Plan[i].Ref), seen[j]))
		}
	}
	return out, nil
}

func planned(ref string, is Issue) PlanIssue {
	return PlanIssue{Ref: ref, ID: is.ID, Key: is.Key, Title: is.Title, StatusID: is.StatusID, StandardMissing: is.StandardMissing}
}

// createPlan makes the issues in a project that is locked. What is wrong does not end it, so
// that the caller hears of everything at once. The transaction is then given up.
//
// An empty hash is for a template, from which people make the same issues again and again.
// What is wrong with the main issue is refused as for any new one then, because the form
// shows that one and can ask for what it lacks.
func (s *Service) createPlan(ctx context.Context, q *store.Q, a Actor, acc projectAccess, hash string, in IssuePlanInput) (IssuePlan, error) {
	c := checkPlan(in)
	c.template = hash == ""
	outside, err := s.outsidePlan(ctx, q, a, acc, c)
	if err != nil {
		return IssuePlan{}, err
	}
	// People hear of the whole once, at the end.
	quiet := a
	quiet.Quiet = true
	made := make([]Issue, len(in.Plan)+1)
	create := func(i int, input IssueInput, mark string) error {
		if len(c.problems[i+1]) == 0 {
			is, err := s.newIssue(ctx, q, quiet, acc, input)
			if err == nil {
				made[i+1] = is
				if hash == "" {
					return nil
				}
				return q.Exec(ctx, `UPDATE issues SET plan_hash = ? WHERE id = ?`, mark, is.ID)
			}
			if hash == "" && i == belowMain {
				return err
			}
			if err := c.refused(i, err); err != nil {
				return err
			}
		}
		return s.eachInput(ctx, q, quiet, acc, c, i, input)
	}
	if err := create(belowMain, in.Issue, hash); err != nil {
		return IssuePlan{}, err
	}
	for i, e := range in.Plan {
		switch parent := strings.TrimSpace(deref(e.Parent)); {
		case c.parents[i] != belowOther:
			above := made[c.parents[i]+1].ID
			if above == "" {
				c.lost[i] = true
				c.unchecked = append(c.unchecked, strconv.Itoa(i+1))
				if err := s.eachInput(ctx, q, quiet, acc, c, i, e.IssueInput); err != nil {
					return IssuePlan{}, err
				}
				continue
			}
			e.ParentID = &above
		case c.lost[i]:
		case !strings.EqualFold(parent, noParent):
			e.ParentID = &parent
		}
		if err := create(i, e.IssueInput, planPlace(made[0].ID, i)); err != nil {
			return IssuePlan{}, err
		}
	}
	if err := c.err(); err != nil {
		return IssuePlan{}, err
	}
	for i := range in.Plan {
		blockers := outside[i]
		for _, j := range c.blockers[i] {
			blockers = append(blockers, made[j+1].ID)
		}
		for _, id := range blockers {
			if _, err := s.link(ctx, q, quiet, made[i+1], acc, "blocked_by", id); err != nil {
				if err := c.refused(i, err); err != nil {
					return IssuePlan{}, err
				}
			}
		}
	}
	if err := c.err(); err != nil {
		return IssuePlan{}, err
	}
	out := IssuePlan{Issues: []PlanIssue{planned("", made[0])}}
	for i, e := range in.Plan {
		out.Issues = append(out.Issues, planned(e.Ref, made[i+1]))
	}
	told, err := planReaders(ctx, q, made)
	if err != nil {
		return IssuePlan{}, err
	}
	e := issueEvent(acc.Project, made[0].ID, "issue.planned").changed("", nil, optional(strconv.Itoa(len(made))))
	e.Tell = told
	if hash == "" {
		// Somebody wrote this text in the form of a new issue, where names tell people.
		e.Mentions = newMentions("", made[0].Description)
	}
	return out, s.record(ctx, q, a, e)
}

// eachInput looks at the inputs of an entry that was refused one by one, because the rules
// for an issue stop at the first that is wrong. What a rule says about the whole entry, such
// as the standard of its type, has to wait until its inputs are right.
func (s *Service) eachInput(ctx context.Context, q *store.Q, a Actor, acc projectAccess, c *planCheck, i int, in IssueInput) error {
	if in.Title == nil {
		if err := c.refused(i, errNoTitle); err != nil {
			return err
		}
	}
	if _, err := plainIssue(ctx, q, a, acc.Project, &in); err != nil {
		return err
	}
	// It goes away again with everything else of this call.
	plain, err := plainIssue(ctx, q, a, acc.Project, &IssueInput{})
	if err != nil {
		return err
	}
	if err := insertIssue(ctx, q, a, acc.Project, &plain); err != nil {
		return err
	}
	alone := []IssueInput{{Title: in.Title}, {Description: in.Description}, {Priority: in.Priority}, {Estimate: in.Estimate},
		{StartDate: in.StartDate}, {DueDate: in.DueDate}, {StartDate: in.StartDate, DueDate: in.DueDate}, {Recurrence: in.Recurrence},
		{AssigneeID: in.AssigneeID}, {SprintID: in.SprintID}, {StatusID: in.StatusID}, {DoneReason: in.DoneReason},
		{LabelIDs: in.LabelIDs, AddLabels: in.AddLabels, DropLabels: in.DropLabels}, {ReleaseIDs: in.ReleaseIDs}}
	if !c.lost[i] {
		alone = append(alone, IssueInput{TypeID: in.TypeID, ParentID: in.ParentID})
	}
	for _, id := range slices.Sorted(maps.Keys(in.Fields)) {
		alone = append(alone, IssueInput{Fields: map[string]any{id: in.Fields[id]}})
	}
	for _, one := range alone {
		if reflect.ValueOf(one).IsZero() {
			continue
		}
		is := plain
		err := s.editIssue(ctx, q, a, acc, &is, one, true)
		if err == nil {
			_, err = s.setIssueParts(ctx, q, acc.Project, is, one, false)
		}
		if err := c.refused(i, err); err != nil {
			return err
		}
	}
	if in.FromTemplate {
		// It would wait in the backlog for what it lacks.
		return nil
	}
	fields, err := projectFields(ctx, q, acc.Project.ID)
	if err != nil {
		return err
	}
	for _, f := range fields {
		if _, given := in.Fields[f.ID]; f.Required && !given && f.DefaultRaw == nil {
			c.wrong(i, f.Name+" is required")
		}
	}
	if id := deref(in.PageID); id != "" {
		_, sp, err := s.page(ctx, q, a, id, canRead)
		if err == nil && sp.WorkspaceID != acc.Project.WorkspaceID {
			err = errNotFound
		}
		if err := c.refused(i, err); err != nil {
			return err
		}
	}
	if in.Handover != nil {
		_, err := addHandover(ctx, q, a, acc.Project, plain.ID, *in.Handover)
		return c.refused(i, err)
	}
	return nil
}

// outsidePlan checks the parents that are no entries, and returns the IDs of the blockers
// that are none.
func (s *Service) outsidePlan(ctx context.Context, q *store.Q, a Actor, acc projectAccess, c *planCheck) ([][]string, error) {
	out := make([][]string, len(c.in.Plan))
	unknown := func(what, ref, where string) string {
		return what + " " + QuoteName(brief(ref, 60)) + " is neither the ref of an entry nor an issue " + where
	}
	for i, e := range c.in.Plan {
		parent := strings.TrimSpace(deref(e.Parent))
		if _, known := c.refs[parent]; c.parents[i] == belowOther && !known && !strings.EqualFold(parent, noParent) {
			is, _, err := s.issue(ctx, q, a, parent, canRead)
			if errors.Is(err, errOutsideScope) {
				return nil, err
			}
			if status, _, _ := StatusOf(err); err != nil && status >= http.StatusInternalServerError {
				return nil, err
			}
			if err != nil || is.DeletedAt != nil || is.ProjectID != acc.Project.ID {
				c.lost[i] = true
				c.wrong(i, unknown("Its parent", parent, "of this project"))
			}
		}
		for _, ref := range e.BlockedBy {
			ref = strings.TrimSpace(ref)
			if _, known := c.refs[ref]; known {
				continue
			}
			is, other, err := s.issue(ctx, q, a, ref, canRead)
			if errors.Is(err, errOutsideScope) {
				return nil, err
			}
			if status, _, _ := StatusOf(err); err != nil && status >= http.StatusInternalServerError {
				return nil, err
			}
			switch {
			case err != nil || is.DeletedAt != nil || other.Project.WorkspaceID != acc.Project.WorkspaceID:
				c.wrong(i, unknown("Its blocker", ref, "of this workspace"))
			case !slices.Contains(out[i], is.ID):
				out[i] = append(out[i], is.ID)
			}
		}
	}
	return out, nil
}

// planReaders are those who got one of the issues, and the owners of agents that need their
// approval first.
func planReaders(ctx context.Context, q *store.Q, made []Issue) ([]string, error) {
	var out []string
	for _, is := range made {
		if is.AssigneeID == nil {
			continue
		}
		people := []string{*is.AssigneeID}
		if deref(is.AgentState) == agentNeedsApproval {
			var owner string
			if err := q.Get(ctx, &owner, `SELECT COALESCE(owner_id, '') FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
				return nil, err
			}
			people = append(people, owner)
		}
		for _, id := range people {
			if id != "" && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out, nil
}
