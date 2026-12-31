package service

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

type Release struct {
	ID        string `db:"id" json:"id"`
	ProjectID string `db:"project_id" json:"project_id"`
	Name      string `db:"name" json:"name"`
	Notes     string `db:"notes" json:"notes"`
	// Only notes of the last two kinds follow GitHub.
	NotesFrom   string  `db:"notes_from" json:"notes_from" enum:"own,draft,github" doc:"own when somebody wrote the notes here, draft when Kura made them from the finished issues"`
	State       string  `db:"state" json:"state" enum:"planned,released,archived"`
	ReleaseDate *string `db:"release_date" json:"release_date"`
	ReleasedAt  *int64  `db:"released_at" json:"released_at"`
	Rank        string  `db:"rank" json:"-"`
	CreatedAt   int64   `db:"created_at" json:"-"`
	IssueCount  int     `db:"issue_count" json:"issue_count"`
	DoneCount   int     `db:"done_count" json:"done_count"`
	ChangeCount int     `db:"change_count" json:"change_count" doc:"Merged pull requests and commits in it, once it came out"`
	// Git is what GitHub says, and link the row behind it.
	Git  *ReleaseGit `db:"-" json:"git" doc:"What GitHub says about it. null when it is not there"`
	Tag  *ReleaseTag `db:"-" json:"tag,omitempty" doc:"Tag announcement or result when brought out through Kura"`
	link *linkedRelease
}

type ReleaseInput struct {
	Name        *string `json:"name,omitempty"`
	Notes       *string `json:"notes,omitempty"`
	ReleaseDate *string `json:"release_date,omitempty"`
	State       *string `json:"state,omitempty" enum:"planned,released,archived"`
	AfterID     *string `json:"after_id,omitempty"`
	NotesFrom   *string `json:"notes_from,omitempty" enum:"github" doc:"Take the notes from GitHub in place of those that are here"`
}

const releaseSelect = `SELECT r.*,
	(SELECT COUNT(*) FROM issue_releases ir JOIN issues i ON i.id = ir.issue_id
		WHERE ir.release_id = r.id AND ir.kind = 'fixes' AND i.deleted_at IS NULL) AS issue_count,
	(SELECT COUNT(i.resolved_at) FROM issue_releases ir JOIN issues i ON i.id = ir.issue_id
		WHERE ir.release_id = r.id AND ir.kind = 'fixes' AND i.deleted_at IS NULL) AS done_count,
	(SELECT COUNT(*) FROM release_changes rc WHERE rc.release_id = r.id) AS change_count
	FROM releases r `

const releaseTaken = "A release with this name already exists"

var (
	errReleaseState = fail(409, "wrong_state", "This works only with a planned release")
	errNoGitNotes   = fail(409, "not_on_github", "GitHub has no notes for this release")
	errReleaseDate  = fail(409, "from_github", "The date of this release comes from GitHub")
)

func (in ReleaseInput) apply(r *Release) (err error) {
	if in.Name != nil {
		if r.Name, err = line("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Notes != nil {
		if r.Notes, err = body(*in.Notes); err != nil {
			return err
		}
	}
	if in.ReleaseDate != nil {
		if *in.ReleaseDate != "" {
			if err := date("Release date", *in.ReleaseDate); err != nil {
				return err
			}
		}
		r.ReleaseDate = optional(*in.ReleaseDate)
	}
	if in.State != nil && *in.State != r.State {
		switch *in.State {
		case "planned":
			r.ReleasedAt = nil
		case "released":
			if r.ReleasedAt == nil {
				now := store.Now()
				r.ReleasedAt = &now
			}
		case "archived":
		default:
			return invalid("Unknown release state")
		}
		r.State = *in.State
	}
	return nil
}

func (s *Service) Releases(ctx context.Context, a Actor, projectID string) ([]Release, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	out := []Release{}
	if err := q.Select(ctx, &out, releaseSelect+`WHERE r.project_id = ? ORDER BY r.rank, r.id`, projectID); err != nil {
		return nil, err
	}
	if a.outsideConfined() {
		for i := range out {
			out[i].Notes = ""
			out[i].NotesFrom = ""
		}
		return out, nil
	}
	if err := attachGit(ctx, q, out, `JOIN releases r ON r.id = g.release_id WHERE r.project_id = ?`, projectID); err != nil {
		return nil, err
	}
	return out, attachReleaseTags(ctx, q, out, `WHERE rt.project_id = ?`, projectID)
}

func (s *Service) Release(ctx context.Context, a Actor, id string) (Release, error) {
	r, _, err := s.release(ctx, s.DB.Q(), a, id, canRead)
	if err != nil {
		return Release{}, err
	}
	if a.outsideConfined() {
		return Release{}, errOutsideScope
	}
	return r, nil
}

func loadRelease(ctx context.Context, q *store.Q, id string) (Release, error) {
	out := make([]Release, 1)
	if err := q.Get(ctx, &out[0], releaseSelect+`WHERE r.id = ?`, id); err != nil {
		return Release{}, orNotFound(err)
	}
	if err := attachGit(ctx, q, out, `WHERE g.release_id = ?`, id); err != nil {
		return Release{}, err
	}
	return out[0], attachReleaseTags(ctx, q, out, `WHERE rt.release_id = ?`, id)
}

// release loads a release and checks access to its project. For writing, the
// project is locked, so releases of one project change one after another.
func (s *Service) release(ctx context.Context, q *store.Q, a Actor, id string, need level) (Release, Project, error) {
	projectID, err := projectOf(ctx, q, "releases", id)
	if err != nil {
		return Release{}, Project{}, err
	}
	acc, err := s.project(ctx, q, a, projectID, need)
	if err != nil {
		return Release{}, Project{}, err
	}
	if need > canRead {
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return Release{}, Project{}, err
		}
	}
	r, err := loadRelease(ctx, q, id)
	return r, acc.Project, err
}

func releaseEvent(p Project, id, kind string) Event {
	e := projectEvent(p, kind)
	e.Ref = id
	return e
}

// insertRelease adds a release to a project that is locked already.
func insertRelease(ctx context.Context, q *store.Q, a Actor, p Project, in ReleaseInput) (Release, Event, error) {
	r := Release{ID: store.NewID(), ProjectID: p.ID, NotesFrom: "own", State: "planned", CreatedAt: store.Now()}
	if in.Name == nil {
		return r, Event{}, invalid("Name is required")
	}
	if in.NotesFrom != nil {
		return r, Event{}, errNoGitNotes
	}
	err := in.apply(&r)
	if err != nil {
		return r, Event{}, err
	}
	if r.State == "released" && r.ReleaseDate == nil {
		if r.ReleaseDate, err = todayOf(ctx, q, a); err != nil {
			return r, Event{}, err
		}
	}
	if r.Rank, err = nextRank(ctx, q, "releases", "project_id = ?", p.ID); err != nil {
		return r, Event{}, err
	}
	if err := q.Insert(ctx, "releases", "id, project_id, name, notes, notes_from, state, release_date, released_at, rank, created_at",
		r.ID, r.ProjectID, r.Name, r.Notes, r.NotesFrom, r.State, r.ReleaseDate, r.ReleasedAt, r.Rank, r.CreatedAt); err != nil {
		return r, Event{}, orConflict(err, releaseTaken)
	}
	return r, releaseEvent(p, r.ID, "release.created").changed("", nil, &r.Name), nil
}

// saveRelease applies in to a release that was loaded for writing and returns
// the history entries. One that is released for the first time gets the day as
// its date and a list of its finished issues as its notes, where it has none. Once
// it is public at GitHub, its date is the one from there.
func saveRelease(ctx context.Context, q *store.Q, a Actor, p Project, r *Release, in ReleaseInput) ([]Event, error) {
	before := *r
	err := in.apply(r)
	if err != nil {
		return nil, err
	}
	if in.AfterID != nil {
		if r.Rank, err = rankAfter(ctx, q, "releases", r.ID, *in.AfterID, "project_id = ?", p.ID); err != nil {
			return nil, err
		}
	}
	if err := r.takeNotes(before, in); err != nil {
		return nil, err
	}
	if at := r.link; at != nil && at.out() && r.State != "planned" {
		if before.State == "planned" {
			r.ReleasedAt, r.ReleaseDate = at.PublishedAt, cmp.Or(at.PublishedDay, r.ReleaseDate)
		} else if deref(r.ReleaseDate) != deref(before.ReleaseDate) {
			return nil, errReleaseDate
		}
	}
	if r.State == "released" && before.ReleasedAt == nil {
		// Waits for issues that are just joining, see stillPlanned.
		if err := q.Lock(ctx, "releases", r.ID); err != nil {
			return nil, err
		}
		if r.ReleaseDate == nil {
			if r.ReleaseDate, err = todayOf(ctx, q, a); err != nil {
				return nil, err
			}
		}
		if r.Notes == "" && in.Notes == nil {
			if r.Notes, err = draftNotes(ctx, q, r.ID); err != nil {
				return nil, err
			}
			if r.Notes != "" {
				r.NotesFrom = "draft"
			}
		}
	}
	e := releaseEvent(p, r.ID, "release.updated")
	var events changes
	events.add(e, "name", before.Name, r.Name)
	events.addText(e, "notes", before.Notes, r.Notes)
	events.add(e, "state", before.State, r.State)
	events.add(e, "release_date", deref(before.ReleaseDate), deref(r.ReleaseDate))
	if r.Rank != before.Rank {
		events = append(events, e.changed("after_id", nil, optional(*in.AfterID)))
	}
	if len(events) == 0 && r.NotesFrom == before.NotesFrom {
		return nil, nil
	}
	err = q.Exec(ctx, `UPDATE releases SET name = ?, notes = ?, notes_from = ?, state = ?, release_date = ?, released_at = ?, rank = ? WHERE id = ?`,
		r.Name, r.Notes, r.NotesFrom, r.State, r.ReleaseDate, r.ReleasedAt, r.Rank, r.ID)
	return events, orConflict(err, releaseTaken)
}

// takeNotes says whose the notes are after in was applied. Whoever empties them gets
// those of GitHub, and sending the same text again makes nobody their author.
func (r *Release) takeNotes(before Release, in ReleaseInput) error {
	theirs := ""
	if r.link != nil && r.link.GoneAt == nil {
		theirs = r.link.Notes
	}
	switch {
	case in.NotesFrom != nil:
		if *in.NotesFrom != "github" || in.Notes != nil {
			return invalid("Send either notes or notes_from with the value github")
		}
		if strings.TrimSpace(theirs) == "" {
			return errNoGitNotes
		}
		r.Notes, r.NotesFrom = theirs, "github"
	case in.Notes != nil && strings.TrimSpace(r.Notes) == "" && strings.TrimSpace(theirs) != "":
		r.Notes, r.NotesFrom = theirs, "github"
	case r.Notes != before.Notes:
		r.NotesFrom = "own"
	}
	return nil
}

// todayOf is the present day where the caller lives.
func todayOf(ctx context.Context, q *store.Q, a Actor) (*string, error) {
	zone, err := zoneOf(ctx, q, a)
	return optional(dayIn(time.UnixMilli(store.Now()), zone)), err
}

// NewReleaseInput is a release that starts with issues in it. What it removes is
// left out of the finished issues that it would start with.
type NewReleaseInput struct {
	ReleaseInput
	ReleaseIssuesInput
}

func (s *Service) CreateRelease(ctx context.Context, a Actor, projectID string, in ReleaseInput) (Release, error) {
	r, err := s.CreateFilledRelease(ctx, a, projectID, NewReleaseInput{ReleaseInput: in})
	return r.Release, err
}

// CreateFilledRelease creates a release and puts issues into it in one step.
func (s *Service) CreateFilledRelease(ctx context.Context, a Actor, projectID string, in NewReleaseInput) (ChangedRelease, error) {
	out := ChangedRelease{Skipped: []string{}}
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		filled, ships := len(in.Add) > 0 || in.AddDone, false
		if filled && deref(in.State) == "released" {
			// The issues come first, because the notes are made from them.
			in.State, ships = nil, true
		}
		var created Event
		if out.Release, created, err = insertRelease(ctx, q, a, acc.Project, in.ReleaseInput); err != nil {
			return err
		}
		if !filled {
			return s.record(ctx, q, a, created)
		}
		var added, released []Event
		if added, out.Skipped, err = s.changeReleaseIssues(ctx, q, a, acc.Project, out.Release, in.ReleaseIssuesInput); err != nil {
			return err
		}
		if ships {
			if released, err = saveRelease(ctx, q, a, acc.Project, &out.Release, ReleaseInput{Notes: in.Notes, State: new("released")}); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, slices.Concat([]Event{created}, added, released)...); err != nil {
			return err
		}
		out.Release, err = loadRelease(ctx, q, out.ID)
		return err
	})
	return out, err
}

func (s *Service) UpdateRelease(ctx context.Context, a Actor, id string, in ReleaseInput) (Release, error) {
	return s.changeRelease(ctx, a, id, func(q *store.Q, p Project, r *Release) ([]Event, error) {
		return saveRelease(ctx, q, a, p, r, in)
	})
}

// changeRelease runs change for a release, records what it returns and answers
// with the release as it is then.
func (s *Service) changeRelease(ctx context.Context, a Actor, id string, change func(q *store.Q, p Project, r *Release) ([]Event, error)) (Release, error) {
	if a.outsideConfined() {
		return Release{}, errOutsideScope
	}
	var out Release
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		r, p, err := s.release(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		beforeState := r.State
		events, err := change(q, p, &r)
		if err != nil {
			return err
		}
		if beforeState == "planned" && oneOf(r.State, "released", "archived") {
			if err := s.releaseMergeHoldsForRelease(ctx, q, r.ID, r.Name, r.State, s.clock().UnixMilli()); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, events...); err != nil {
			return err
		}
		out, err = loadRelease(ctx, q, id)
		return err
	})
	return out, err
}

func (s *Service) DeleteRelease(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		r, p, err := s.release(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if !a.allows(ScopeDelete) {
			return errForbidden
		}
		var ids []string
		if err := q.Select(ctx, &ids, `SELECT issue_id FROM issue_releases WHERE release_id = ?`, id); err != nil {
			return err
		}
		if err := heldBackOn(ctx, q, a, ids); err != nil {
			return err
		}
		if err := s.releaseMergeHoldsForRelease(ctx, q, r.ID, r.Name, "deleted", s.clock().UnixMilli()); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM releases WHERE id = ?`, id); err != nil {
			return err
		}
		return s.record(ctx, q, a, projectEvent(p, "release.deleted").changed("", &r.Name, nil))
	})
}

// Releasing

// ShipRelease releases a planned release. Its open issues move to the planned
// release openTo, leave it when that is "none", and stay when it is empty.
func (s *Service) ShipRelease(ctx context.Context, a Actor, id, openTo string) (Release, error) {
	return s.changeRelease(ctx, a, id, func(q *store.Q, p Project, r *Release) ([]Event, error) {
		if r.State != "planned" {
			return nil, errReleaseState
		}
		events, err := moveOpenIssues(ctx, q, a, p, id, openTo)
		if err != nil {
			return nil, err
		}
		released, err := saveRelease(ctx, q, a, p, r, ReleaseInput{State: new("released")})
		return append(events, released...), err
	})
}

// moveOpenIssues takes the open issues out of a release and puts them where ShipRelease
// says.
func moveOpenIssues(ctx context.Context, q *store.Q, a Actor, p Project, id, openTo string) ([]Event, error) {
	switch openTo {
	case "":
		return nil, nil
	case "none":
		openTo = ""
	default:
		next, err := loadRelease(ctx, q, openTo)
		if err != nil && !errors.Is(err, errNotFound) {
			return nil, err
		}
		if err != nil || next.ProjectID != p.ID || next.ID == id || next.State != "planned" {
			return nil, invalid("Open issues can only move to another planned release of this project")
		}
	}
	var open filter
	open.add("i.id IN (SELECT issue_id FROM issue_releases WHERE release_id = ? AND kind = 'fixes')", id)
	open.add("i.resolved_at IS NULL")
	ids, err := lockIssues(ctx, q, p, open)
	if err != nil {
		return nil, err
	}
	if err := heldBackOn(ctx, q, a, ids); err != nil {
		return nil, err
	}
	return changeReleases(ctx, q, p, ids, func() error {
		if err := leaveRelease(ctx, q, id, ids); err != nil || openTo == "" {
			return err
		}
		return joinRelease(ctx, q, openTo, ids)
	})
}

type PublishInput struct {
	Name        string   `json:"name" doc:"The release with this name, or the only one of the same version, such as 1.4 for v1.4.0. Without any a new one is made"`
	Notes       *string  `json:"notes,omitempty" doc:"Made from the finished issues when absent and there are none yet"`
	IssueKeys   []string `json:"issue_keys,omitempty" doc:"Keys or IDs of issues to add, at most 500"`
	ReleaseDate *string  `json:"release_date,omitempty" doc:"Today when absent and there is none yet"`
	IncludeDone bool     `json:"include_done,omitempty" doc:"Also add every finished issue that is in no release"`
	// MoveOpenTo is where open issues go, as in ShipRelease. Only the tools have it.
	MoveOpenTo string `json:"-"`
}

type PublishedRelease struct {
	Release
	Published bool     `json:"published" doc:"False when it was released before. Then nothing changed, apart from what was missing in one that GitHub shipped"`
	Skipped   []string `json:"skipped" doc:"The given issues that are not in this project"`
}

// PublishRelease releases by name in one step, for builds and agents. Repeating
// it changes nothing.
func (s *Service) PublishRelease(ctx context.Context, a Actor, projectID string, in PublishInput) (PublishedRelease, error) {
	out := PublishedRelease{Skipped: []string{}}
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		p := acc.Project
		name, err := line("Name", in.Name, 1, 80)
		if err != nil {
			return err
		}
		// Two that come at the same time go one after another, so the second
		// finds what the first made.
		if err := lockWork(ctx, q, p.WorkspaceID, projectID); err != nil {
			return err
		}
		var r Release
		var events []Event
		known, err := namedRelease(ctx, q, projectID, name)
		if err != nil {
			return err
		}
		if known != "" {
			if r, err = loadRelease(ctx, q, known); err != nil {
				return err
			}
		}
		switch {
		case known == "":
			var created Event
			if r, created, err = insertRelease(ctx, q, a, p, ReleaseInput{Name: &name}); err != nil {
				return err
			}
			events = append(events, created)
		case r.State != "planned" && r.ReleasedAt != nil:
			if out.Skipped, err = s.completeRelease(ctx, q, a, p, r, in); err != nil {
				return err
			}
			out.Release, err = loadRelease(ctx, q, r.ID)
			return err
		case r.State != "planned":
			return errReleaseState
		}
		added, skipped, err := s.changeReleaseIssues(ctx, q, a, p, r, ReleaseIssuesInput{Add: in.IssueKeys, AddDone: in.IncludeDone})
		if err != nil {
			return err
		}
		moved, err := moveOpenIssues(ctx, q, a, p, r.ID, in.MoveOpenTo)
		if err != nil {
			return err
		}
		released, err := saveRelease(ctx, q, a, p, &r, ReleaseInput{Notes: in.Notes, ReleaseDate: in.ReleaseDate, State: new("released")})
		if err != nil {
			return err
		}
		if r.State == "released" {
			if err := s.releaseMergeHoldsForRelease(ctx, q, r.ID, r.Name, "released", s.clock().UnixMilli()); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, slices.Concat(events, added, moved, released)...); err != nil {
			return err
		}
		out.Published, out.Skipped = true, skipped
		out.Release, err = loadRelease(ctx, q, r.ID)
		return err
	})
	return out, err
}

// namedRelease finds the release that a build means, as matchRelease does for GitHub, so
// that both mean the same one whoever comes first. The tags at GitHub are names as well.
func namedRelease(ctx context.Context, q *store.Q, projectID, name string) (string, error) {
	var names []releaseName
	err := q.Select(ctx, &names, `SELECT id, name FROM (SELECT id, name, 0 AS tag FROM releases WHERE project_id = ?
		UNION SELECT r.id, g.tag, 1 FROM git_releases g JOIN releases r ON r.id = g.release_id WHERE r.project_id = ? AND g.gone_at IS NULL) names ORDER BY tag, id, name`, projectID, projectID)
	return matchRelease(name, "", true, names), err
}

// completeRelease adds what a build says to a release that GitHub shipped before the
// build could, so that it does not matter which of the two comes first. It can be
// repeated. Any other release that is out stays as it is.
func (s *Service) completeRelease(ctx context.Context, q *store.Q, a Actor, p Project, r Release, in PublishInput) (skipped []string, err error) {
	if r.link == nil || !r.link.out() {
		return []string{}, nil
	}
	events, skipped, err := s.changeReleaseIssues(ctx, q, a, p, r, ReleaseIssuesInput{Add: in.IssueKeys})
	if err != nil {
		return nil, err
	}
	if in.IncludeDone {
		done, err := joinFinished(ctx, q, p, r.ID, 0, *r.link.PublishedAt)
		if err != nil {
			return nil, err
		}
		events = append(events, done...)
	}
	notes, from := r.Notes, r.NotesFrom
	switch blank := strings.TrimSpace(r.Notes) == ""; {
	case in.Notes != nil && strings.TrimSpace(*in.Notes) != "" && (blank || from != "own"):
		if notes, err = body(*in.Notes); err != nil {
			return nil, err
		}
		from = "own"
	case len(events) > 0 && (blank || from == "draft"):
		if notes, err = draftNotes(ctx, q, r.ID); err != nil {
			return nil, err
		}
		if notes != "" {
			from = "draft"
		}
	}
	var changed changes
	if changed.addText(releaseEvent(p, r.ID, "release.updated"), "notes", r.Notes, notes); len(changed) > 0 || from != r.NotesFrom {
		if err := q.Exec(ctx, `UPDATE releases SET notes = ?, notes_from = ? WHERE id = ?`, notes, from, r.ID); err != nil {
			return nil, err
		}
	}
	moved, err := moveOpenIssues(ctx, q, a, p, r.ID, in.MoveOpenTo)
	if err != nil {
		return nil, err
	}
	return skipped, s.record(ctx, q, a, slices.Concat(events, changed, moved)...)
}

// ReleaseNotes drafts notes from the finished issues of a release.
func (s *Service) ReleaseNotes(ctx context.Context, a Actor, id string) (string, error) {
	q := s.DB.Q()
	if _, _, err := s.release(ctx, q, a, id, canRead); err != nil {
		return "", err
	}
	if a.outsideConfined() {
		return "", errOutsideScope
	}
	return draftNotes(ctx, q, id)
}

// draftNotes lists the finished issues of a release below the names of their
// types. Each is named by its key, which is shown as a link.
func draftNotes(ctx context.Context, q *store.Q, id string) (string, error) {
	var issues []struct {
		TypeID string `db:"type_id"`
		Type   string `db:"type_name"`
		Key    string `db:"key"`
		Number int64  `db:"number"`
		Title  string `db:"title"`
	}
	if err := q.Select(ctx, &issues, `SELECT t.id AS type_id, t.name AS type_name, p.key, i.number, i.title
		FROM issue_releases ir JOIN issues i ON i.id = ir.issue_id JOIN issue_types t ON t.id = i.type_id JOIN projects p ON p.id = i.project_id
		WHERE ir.release_id = ? AND ir.kind = 'fixes' AND i.deleted_at IS NULL AND i.resolved_at IS NOT NULL
		ORDER BY t.rank, t.id, i.number`, id); err != nil {
		return "", err
	}
	var out strings.Builder
	last := ""
	for _, is := range issues {
		entry := "- " + issueKey(is.Key, is.Number) + " " + is.Title + "\n"
		if is.TypeID != last {
			entry = "\n## " + is.Type + "\n\n" + entry
		}
		if out.Len()+len(entry) > maxBody {
			break
		}
		last = is.TypeID
		out.WriteString(entry)
	}
	return strings.TrimSpace(out.String()), nil
}

// Issues of releases

// maxReleaseIssues is the limit of bulk changes too.
const maxReleaseIssues = 500

type ReleaseIssuesInput struct {
	Add     []string `json:"add,omitempty" doc:"Keys or IDs, at most 500"`
	Remove  []string `json:"remove,omitempty" doc:"Keys or IDs, at most 500"`
	AddDone bool     `json:"add_done,omitempty" doc:"Also add every finished issue that is in no release. Only for a planned release"`
}

type ChangedRelease struct {
	Release
	Skipped []string `json:"skipped" doc:"The given issues that are not in this project"`
}

// SetReleaseIssues adds issues to a release and takes others out in one step.
func (s *Service) SetReleaseIssues(ctx context.Context, a Actor, id string, in ReleaseIssuesInput) (ChangedRelease, error) {
	var out ChangedRelease
	var err error
	out.Release, err = s.changeRelease(ctx, a, id, func(q *store.Q, p Project, r *Release) (events []Event, err error) {
		events, out.Skipped, err = s.changeReleaseIssues(ctx, q, a, p, *r, in)
		return events, err
	})
	return out, err
}

func (s *Service) changeReleaseIssues(ctx context.Context, q *store.Q, a Actor, p Project, r Release, in ReleaseIssuesInput) (events []Event, skipped []string, err error) {
	if in.AddDone && r.State != "planned" {
		return nil, nil, errReleaseState
	}
	if len(in.Add) > maxReleaseIssues || len(in.Remove) > maxReleaseIssues {
		return nil, nil, invalid("At most 500 issues at once")
	}
	add, skipped, err := s.ownIssues(ctx, q, a, p, in.Add)
	if err != nil {
		return nil, nil, err
	}
	remove, unknown, err := s.ownIssues(ctx, q, a, p, in.Remove)
	if err != nil {
		return nil, nil, err
	}
	for _, ref := range unknown {
		if !slices.Contains(skipped, ref) {
			skipped = append(skipped, ref)
		}
	}
	// All at once, so that the rows are locked in one order.
	var f filter
	f.in("i.id", slices.Concat(add, remove))
	if in.AddDone {
		f.parts[0] = "(" + f.parts[0] + " OR (i.resolved_at IS NOT NULL AND i.archived_at IS NULL AND NOT EXISTS (SELECT 1 FROM issue_releases WHERE issue_id = i.id) AND NOT EXISTS (SELECT 1 FROM reports rp WHERE rp.issue_id = i.id AND rp.declined_at IS NOT NULL)))"
	}
	ids, err := lockIssues(ctx, q, p, f)
	if err != nil {
		return nil, nil, err
	}
	if err := heldBackOn(ctx, q, a, ids); err != nil {
		return nil, nil, err
	}
	join := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(remove, id) })
	leave := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !slices.Contains(remove, id) })
	events, err = changeReleases(ctx, q, p, ids, func() error {
		if err := leaveRelease(ctx, q, r.ID, leave); err != nil {
			return err
		}
		if err := joinRelease(ctx, q, r.ID, join); err != nil {
			return err
		}
		// A choice goes before the release that an issue joined by itself.
		return eachPart(join, func(f filter) error {
			f.add("automatic AND release_id <> ? AND release_id IN (SELECT id FROM releases WHERE project_id = ? AND state = 'planned')", r.ID, p.ID)
			return q.Exec(ctx, `DELETE FROM issue_releases WHERE `+f.String(), f.args...)
		})
	})
	if err == nil && r.State == "planned" && (len(join) > 0 || len(leave) > 0) {
		err = markReleaseReadyDirty(ctx, q, p.ID, r.ID, len(join) > 0, s.clock().UnixMilli())
	}
	return events, skipped, err
}

// ownIssues turns keys and IDs into the IDs of issues of a project. What the
// project does not have, or the caller cannot see, is skipped.
func (s *Service) ownIssues(ctx context.Context, q *store.Q, a Actor, p Project, refs []string) (ids, skipped []string, err error) {
	skipped = []string{}
	if len(refs) == 0 {
		return nil, skipped, nil
	}
	found := map[string]string{}
	for _, ref := range refs {
		id, err := s.issueID(ctx, q, a, p.WorkspaceID, ref)
		if err != nil {
			if status, _, _ := StatusOf(err); status != 404 && status != 409 {
				return nil, nil, err
			}
			id = ""
		}
		found[ref] = id
		ids = append(ids, id)
	}
	var here []string
	var f filter
	f.in("id", ids)
	f.add("project_id = ? AND deleted_at IS NULL", p.ID)
	if err := q.Select(ctx, &here, `SELECT id FROM issues WHERE `+f.String()+` ORDER BY id`, f.args...); err != nil {
		return nil, nil, err
	}
	for _, ref := range refs {
		if !slices.Contains(here, found[ref]) && !slices.Contains(skipped, ref) {
			skipped = append(skipped, ref)
		}
	}
	return here, skipped, nil
}

// lockIssues returns the issues i of a project that match f, without those in
// the trash. They stay in the project until the transaction ends.
func lockIssues(ctx context.Context, q *store.Q, p Project, f filter) ([]string, error) {
	f.add("i.project_id = ? AND i.deleted_at IS NULL", p.ID)
	query := `SELECT i.id FROM issues i WHERE ` + f.String() + ` ORDER BY i.id`
	if q.Dialect == store.Postgres {
		query += " FOR NO KEY UPDATE OF i"
	}
	var ids []string
	err := q.Select(ctx, &ids, query, f.args...)
	return ids, err
}

// eachPart runs fn with a condition on issue_id for every few hundred of ids,
// because a statement can only have so many values.
func eachPart(ids []string, fn func(f filter) error) error {
	for part := range slices.Chunk(ids, 500) {
		var f filter
		f.in("issue_id", part)
		if err := fn(f); err != nil {
			return err
		}
	}
	return nil
}

func leaveRelease(ctx context.Context, q *store.Q, releaseID string, ids []string) error {
	return eachPart(ids, func(f filter) error {
		f.add("release_id = ? AND kind = 'fixes'", releaseID)
		return q.Exec(ctx, `DELETE FROM issue_releases WHERE `+f.String(), f.args...)
	})
}

// joinRelease puts issues into a release because somebody wants them there.
func joinRelease(ctx context.Context, q *store.Q, releaseID string, ids []string) error {
	return eachPart(ids, func(f filter) error {
		return q.Exec(ctx, `INSERT INTO issue_releases (issue_id, release_id, kind)
			SELECT i.issue_id, CAST(? AS TEXT), 'fixes' FROM (SELECT id AS issue_id FROM issues) i WHERE `+f.String()+`
			ON CONFLICT (issue_id, release_id, kind) DO UPDATE SET automatic = FALSE`, append([]any{releaseID}, f.args...)...)
	})
}

// changeReleases runs change and returns a history entry for each of the issues
// whose releases are different afterwards.
func changeReleases(ctx context.Context, q *store.Q, p Project, ids []string, change func() error) ([]Event, error) {
	releases := func() (map[string]string, error) {
		out := map[string]string{}
		err := eachPart(ids, func(f filter) error {
			var rows []struct {
				IssueID   string `db:"issue_id"`
				ReleaseID string `db:"release_id"`
			}
			if err := q.Select(ctx, &rows, `SELECT issue_id, release_id FROM issue_releases WHERE kind = 'fixes' AND `+f.String()+` ORDER BY release_id`, f.args...); err != nil {
				return err
			}
			for _, r := range rows {
				out[r.IssueID] = strings.TrimPrefix(out[r.IssueID]+","+r.ReleaseID, ",")
			}
			return nil
		})
		return out, err
	}
	before, err := releases()
	if err != nil {
		return nil, err
	}
	if err := change(); err != nil {
		return nil, err
	}
	after, err := releases()
	if err != nil {
		return nil, err
	}
	var events []Event
	for _, id := range ids {
		if before[id] != after[id] {
			e := issueEvent(p, id, "issue.updated").changed("release_ids", optional(before[id]), optional(after[id]))
			e.Quiet = true
			events = append(events, e)
		}
	}
	return events, nil
}

// Joining by itself

// followReleases is where issues join and leave releases by themselves. Every
// way to finish or reopen an issue comes through record, which calls it with
// its events, all of one project. It returns the events to add.
//
// Where the project wants that, an issue that was finished and is in no release
// joins the next planned one. Reopening takes it out again, unless somebody
// chose the release or it is released by now. What Undo finishes again joins only the
// one that it had left.
func followReleases(ctx context.Context, q *store.Q, a Actor, events []Event) ([]Event, error) {
	var done, open []string
	var p Project
	quiet, canUndo := false, false
	again := map[string][]string{}
	for _, e := range events {
		switch {
		case e.Kind == "issue.resolved" && e.Rejoins != nil:
			again[*e.IssueID] = e.Rejoins
		case e.Kind == "issue.resolved":
			done = append(done, *e.IssueID)
		case e.Kind == "issue.reopened":
			open, canUndo = append(open, *e.IssueID), canUndo || e.CanUndo
		default:
			continue
		}
		p, quiet = Project{ID: *e.ProjectID, WorkspaceID: e.WorkspaceID}, e.Quiet
	}
	if len(done)+len(open)+len(again) == 0 || a.Via == "import" {
		return nil, nil
	}
	next := ""
	if len(done) > 0 {
		var err error
		if next, err = nextRelease(ctx, q, p.ID); err != nil {
			return nil, err
		}
	}
	if next == "" && len(open)+len(again) == 0 {
		return nil, nil
	}
	join := func(release string, ids []string) error {
		return eachPart(ids, func(f filter) error {
			return q.Exec(ctx, `INSERT INTO issue_releases (issue_id, release_id, kind, automatic)
				SELECT i.issue_id, CAST(? AS TEXT), 'fixes', TRUE FROM (SELECT id AS issue_id, deleted_at FROM issues) i
				WHERE `+f.String()+` AND i.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM issue_releases r WHERE r.issue_id = i.issue_id)
				AND NOT EXISTS (SELECT 1 FROM reports rp WHERE rp.issue_id = i.issue_id AND rp.declined_at IS NOT NULL)`,
				append([]any{release}, f.args...)...)
		})
	}
	out, err := changeReleases(ctx, q, p, slices.Concat(done, open, slices.Collect(maps.Keys(again))), func() error {
		if next != "" {
			if err := join(next, done); err != nil {
				return err
			}
			if err := markReleaseReadyDirty(ctx, q, p.ID, next, true, store.Now()); err != nil {
				return err
			}
		}
		for id, releases := range again {
			for _, release := range releases {
				if planned, err := stillPlanned(ctx, q, release); err != nil {
					return err
				} else if !planned {
					continue
				}
				if err := join(release, []string{id}); err != nil {
					return err
				}
			}
		}
		return eachPart(open, func(f filter) error {
			f.add("automatic")
			var joined []string
			if err := q.Select(ctx, &joined, `SELECT DISTINCT release_id FROM issue_releases WHERE `+f.String()+` ORDER BY release_id`, f.args...); err != nil {
				return err
			}
			for _, id := range joined {
				planned, err := stillPlanned(ctx, q, id)
				if err != nil {
					return err
				}
				if !planned {
					continue
				}
				if err := q.Exec(ctx, `DELETE FROM issue_releases WHERE release_id = ? AND `+f.String(), append([]any{id}, f.args...)...); err != nil {
					return err
				}
			}
			return nil
		})
	})
	for i := range out {
		out[i].Quiet, out[i].CanUndo = quiet, canUndo
	}
	return out, err
}

// nextRelease is the planned release that finished issues of a project join by
// themselves, or empty.
func nextRelease(ctx context.Context, q *store.Q, projectID string) (string, error) {
	var auto bool
	if err := q.Get(ctx, &auto, `SELECT release_auto FROM projects WHERE id = ?`, projectID); store.NotFound(err) || err == nil && !auto {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return nextPlanned(ctx, q, projectID)
}

// nextPlanned is the planned release that comes next, or empty: the one with the
// earliest date, then the first in the list. A pre-release at GitHub is never it.
func nextPlanned(ctx context.Context, q *store.Q, projectID string) (string, error) {
	for {
		id, err := firstPlanned(ctx, q, projectID)
		if err != nil || id == "" {
			return "", err
		}
		// It can have been released just now. Then the next one counts.
		if planned, err := stillPlanned(ctx, q, id); err != nil || planned {
			return id, err
		}
	}
}

// firstPlanned is nextPlanned for whoever only reads.
func firstPlanned(ctx context.Context, q *store.Q, projectID string) (id string, err error) {
	err = q.Get(ctx, &id, `SELECT r.id FROM releases r WHERE r.project_id = ? AND r.state = 'planned'
		AND NOT EXISTS (SELECT 1 FROM git_releases g WHERE g.release_id = r.id AND g.prerelease AND g.gone_at IS NULL)
		ORDER BY CASE WHEN r.release_date IS NULL THEN 1 ELSE 0 END, r.release_date, r.rank, r.id LIMIT 1`, projectID)
	return id, orMissing(err)
}

// stillPlanned makes the releasing of a planned release wait until the
// transaction ends.
func stillPlanned(ctx context.Context, q *store.Q, id string) (bool, error) {
	if err := q.Share(ctx, "releases", id); err != nil {
		return false, err
	}
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM releases WHERE id = ? AND state = 'planned'`, id)
	return n > 0, err
}
