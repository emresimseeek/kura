package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// How issues of a repository are read. gitissuerules.go decides, and takeIssue in
// gitissues.go makes one here.
//
// Every issue is carried over in a transaction of its own that holds the lock of the
// project and compares what GitHub has with git_issues. So the order in which changes
// are seen makes no difference, seeing them twice neither, and a round that breaks off
// goes on in the next one. What is still to do is always in the rows: a place that is
// coming, comments that were not read, a parent that was not used.

const (
	// issuesAtOnce is how many issues of a take-over a round does. The next one follows
	// directly.
	issuesAtOnce = 50
	// maxWaiting is how many issues of strangers wait for a look. Of more there is only
	// the number, until there is room.
	maxWaiting = 200
	// commentsAtOnce is how many comments one transaction saves.
	commentsAtOnce = 100
	// maxWaitingComments and maxWaitingText are for the comments that wait at one issue,
	// however many somebody writes. More are only at GitHub, until there is room.
	maxWaitingComments = 50
	maxWaitingText     = 200_000
)

// issueRound is the part of a round that is about issues.
type issueRound struct {
	*Service
	v  *gitVisit
	pr ProjectRepo
	// may is who may write, as far as GitHub was asked in the last hour. It is nil in a
	// private repository, where nobody is a stranger.
	may map[int64]bool
	// silent says that GitHub does not tell who may write.
	silent bool
	// quiet is for many changes at once, of which nobody wants to hear one by one.
	quiet bool
}

// readIssues is the part of a round that is about issues and their comments.
func (s *Service) readIssues(ctx context.Context, v *gitVisit) (err error) {
	i := slices.IndexFunc(v.projects, func(p ProjectRepo) bool { return p.FollowsIssues })
	if i < 0 {
		v.etags.Issues, v.etags.Comments, v.etags.IssuesOf = "", "", ""
		return nil
	}
	r := &issueRound{Service: s, v: v, pr: v.projects[i]}
	if !v.repo.Private {
		if r.may, err = s.knownWriters(ctx, v.repo.ID); err != nil {
			return err
		}
	}
	err = r.read(ctx)
	if errors.Is(err, errNoIssuesNow) {
		// What was read could not be saved, so it does not count as read.
		v.etags.Issues, v.etags.Comments, v.etags.IssuesOf, v.again = "", "", "", false
		return nil
	}
	if kind := github.KindOf(err); kind == github.Gone || kind == github.NoAccess {
		// The rest of the repository can be read, so this is no reason to stop.
		v.etags.Issues, v.etags.Comments, v.again = "", "", false
		v.remark = firstNonEmpty(v.remark, "GitHub does not show the issues of this repository. They may be switched off there")
		return nil
	}
	return err
}

// errNoIssuesNow ends the part about issues when the project was archived, stopped
// following them or made another choice while the round went on. Later the same is read again.
var errNoIssuesNow = errors.New("the project does not follow issues now")

// home is gitHome for a round, which ends when the project follows no longer.
func (r *issueRound) home(ctx context.Context, q *store.Q) (gitHome, error) {
	h, err := r.gitHome(ctx, q, r.pr.ID)
	if err == nil && !h.Follows {
		err = errNoIssuesNow
	}
	return h, err
}

func (r *issueRound) read(ctx context.Context) error {
	asked := fmt.Sprintf("%s:%d:%d", r.pr.ID, orZeroTime(r.pr.IssuesUntil), orZeroTime(r.pr.CommentsUntil))
	if r.v.etags.IssuesOf != asked {
		r.v.etags.Issues, r.v.etags.Comments, r.v.etags.IssuesOf = "", "", asked
	}
	for _, step := range []func(context.Context) error{r.readList, r.lookAgain, r.askAgain, r.takePast, r.closeLate, r.readNewComments, r.readChangedComments, r.usePlaces, r.finish} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

func timeOf(at *int64) time.Time {
	if at == nil {
		return time.Time{}
	}
	return time.UnixMilli(*at)
}

func orZeroTime(at *int64) int64 {
	if at == nil {
		return 0
	}
	return *at
}

// knownIssue is what tells whether an issue has to be looked at.
type knownIssue struct {
	ID         string  `db:"id"`
	ExternalID int64   `db:"external_id"`
	Gone       *string `db:"gone"`
	State      string  `db:"state"`
	Milestone  string  `db:"milestone"`
	Parent     int64   `db:"parent"`
	ChangedAt  int64   `db:"changed_at"`
}

// same says that nothing about an issue is new, as far as that can be told without its
// text. A parent and a milestone can change without a date.
func (k knownIssue) same(i github.Issue) bool {
	return k.Gone == nil && k.ChangedAt == unixMilli(i.UpdatedAt) && k.State == i.State && k.Milestone == gitLine(i.Milestone, 200) && k.Parent == i.Parent
}

// readList reads what changed, or once a day everything.
func (r *issueRound) readList(ctx context.Context) error {
	v, q := r.v, r.DB.Q()
	full, choosing := r.pr.listDue(v.start), r.pr.IssuesPast == "waiting"
	var list []github.Issue
	complete := true
	var err error
	if full {
		complete, err = v.client.Issues(ctx, v.repo.Name, func(i github.Issue) { list = append(list, i) })
	} else {
		var etag string
		list, etag, complete, err = v.client.ChangedIssues(ctx, v.repo.Name, timeOf(r.pr.IssuesUntil), v.etags.Issues)
		if github.KindOf(err) == github.NotChanged {
			return nil
		}
		v.etags.Issues = etag
	}
	if err != nil {
		return err
	}
	slices.SortFunc(list, func(a, b github.Issue) int { return cmp.Compare(a.Number, b.Number) })

	var rows []knownIssue
	if err := q.Select(ctx, &rows, `SELECT id, external_id, gone, state, milestone, COALESCE(parent_number, 0) AS parent, changed_at FROM git_issues WHERE project_repo_id = ?`, r.pr.ID); err != nil {
		return err
	}
	known := map[int64]knownIssue{}
	for _, k := range rows {
		known[k.ExternalID] = k
	}
	from, until := orZeroTime(r.pr.IssuesFrom), orZeroTime(r.pr.IssuesUntil)
	choice := fromJSON[GitIssueChoice](r.pr.IssuesChoiceRaw)
	var due, still, chosen []github.Issue
	seen := map[int64]bool{}
	for _, i := range list {
		seen[i.ID] = true
		if complete || !full {
			until = max(until, unixMilli(i.UpdatedAt))
		}
		k, here := known[i.ID]
		switch {
		case here && !k.same(i), !here && unixMilli(i.CreatedAt) >= from:
			due = append(due, i)
		case here:
			still = append(still, i)
		case choosing && choice.has(i):
			chosen = append(chosen, i)
		}
	}
	changed, err := r.sameSecond(ctx, still)
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		due = append(due, changed...)
		slices.SortFunc(due, func(a, b github.Issue) int { return cmp.Compare(a.Number, b.Number) })
	}
	if choosing {
		if err := r.choose(ctx, chosen); err != nil {
			return err
		}
	}
	r.quiet = len(due) > movesAtOnce
	for _, i := range due {
		if err := r.meet(ctx, i); err != nil {
			return err
		}
	}
	if full && complete {
		// No list says what became of the others, so each is asked for alone.
		for _, k := range rows {
			if k.Gone == nil && !seen[k.ExternalID] {
				if err := q.Exec(ctx, `UPDATE git_issues SET look = TRUE WHERE id = ?`, k.ID); err != nil {
					return err
				}
			}
		}
		if err := r.tidy(ctx); err != nil {
			return err
		}
	}
	listed := r.pr.IssuesListedAt
	if full {
		listed = new(v.start.UnixMilli())
		// A list with an end lacks the latest ones. What changed since the last look follows
		// directly.
		v.again = v.again || !complete
	} else if !complete {
		// The oldest changes are not in it.
		listed = nil
	}
	return q.Exec(ctx, `UPDATE project_repos SET issues_until = ?, issues_listed_at = ? WHERE id = ?`, until, listed, r.pr.ID)
}

// sameSecond returns those of the issues whose title, text or labels are others than the
// ones that were read, although nothing else about them is new. GitHub counts in seconds,
// and a program can open an issue and change it within one.
func (r *issueRound) sameSecond(ctx context.Context, still []github.Issue) (changed []github.Issue, err error) {
	// Of any other place these are not kept.
	const query = `SELECT external_id, title, body, labels FROM git_issues WHERE project_repo_id = ? AND (place IN ('waiting', 'declined') OR place = 'taken' AND issue_id IS NOT NULL AND follows) AND external_id IN (?)`
	for part := range slices.Chunk(still, 500) {
		ids := make([]int64, len(part))
		for n, i := range part {
			ids[n] = i.ID
		}
		var rows []gitIssue
		if err := r.DB.Q().SelectIn(ctx, &rows, query, r.pr.ID, ids); err != nil {
			return nil, err
		}
		known := map[int64]gitIssue{}
		for _, gi := range rows {
			known[gi.ExternalID] = gi
		}
		for _, i := range part {
			if gi, ok := known[i.ID]; ok && (gi.Title != gitTitle(i.Title) || gi.Body != gitText(i.Text, github.IssueURL(r.v.repo.Name, i.Number)) || gi.LabelsRaw != labelsRaw(i.Labels)) {
				changed = append(changed, i)
			}
		}
	}
	return changed, nil
}

// tidy runs once a day. Comments that were deleted at GitHub are in no list either, so
// those of issues where one waits are read again. And nothing of an issue that was
// removed for good here is kept but the number.
func (r *issueRound) tidy(ctx context.Context) error {
	if err := r.readAgain(ctx, `SELECT id FROM git_issues WHERE project_repo_id = ? AND id IN (SELECT git_issue_id FROM git_comments WHERE waiting_body IS NOT NULL) ORDER BY id`, r.pr.ID); err != nil {
		return err
	}
	for _, query := range []string{
		`DELETE FROM git_comments WHERE git_issue_id IN (SELECT id FROM git_issues WHERE project_repo_id = ? AND place = 'taken' AND issue_id IS NULL)`,
		`UPDATE git_issues SET title = '', body = '' WHERE project_repo_id = ? AND place = 'taken' AND issue_id IS NULL AND (title <> '' OR body <> '')`,
	} {
		if err := r.DB.Q().Exec(ctx, query, r.pr.ID); err != nil {
			return err
		}
	}
	return nil
}

// readAgain has all comments of the issues that query names read once more. It changes one
// row at a time, so that it never has one while it waits for another that somebody else has.
func (r *issueRound) readAgain(ctx context.Context, query string, args ...any) error {
	var ids []string
	if err := r.DB.Q().Select(ctx, &ids, query, args...); err != nil {
		return err
	}
	for _, id := range ids {
		if err := r.DB.Q().Exec(ctx, `UPDATE git_issues SET comments_read_at = NULL WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// choose notes which issues from before are to come. After that the choice is over, and
// the rounds only have to work through the rows. Somebody can make another choice while the
// list is read. Then this one ends, and the next round reads the list for that.
func (r *issueRound) choose(ctx context.Context, chosen []github.Issue) error {
	const same = ` WHERE id = ? AND issues_past = 'waiting' AND issues_choice = ? AND COALESCE(issues_from, 0) = ?`
	choice := []any{r.pr.ID, r.pr.IssuesChoiceRaw, orZeroTime(r.pr.IssuesFrom)}
	for part := range slices.Chunk(chosen, issuesAtOnce) {
		if err := r.DB.Tx(ctx, func(q *store.Q) error {
			h, err := r.home(ctx, q)
			if err != nil {
				return err
			}
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM project_repos`+same, choice...); err != nil {
				return err
			}
			if n == 0 {
				return errNoIssuesNow
			}
			for _, i := range part {
				if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM git_issues WHERE project_repo_id = ? AND external_id = ?`, r.pr.ID, i.ID); err != nil {
					return err
				}
				if n > 0 {
					continue
				}
				gi := newGitIssue(h, i)
				gi.Place = "coming"
				if err := gi.insert(ctx, q); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	n, err := r.DB.Q().ExecN(ctx, `UPDATE project_repos SET issues_past = 'running', issues_done = 0, issues_total = (SELECT COUNT(*) FROM git_issues gi WHERE gi.project_repo_id = project_repos.id AND gi.place = 'coming' AND NOT gi.outside)`+same, choice...)
	if err == nil && n == 0 {
		err = errNoIssuesNow
	}
	return err
}

// Who may write

// outside tells whether somebody is a stranger to the repository. Everybody is while
// GitHub does not say, and askAgain goes on asking.
func (r *issueRound) outside(ctx context.Context, who github.User) (bool, error) {
	if r.v.repo.Private {
		return false, nil
	}
	if who.ID == 0 || who.Bot {
		return true, nil
	}
	if writes, ok := r.may[who.ID]; ok {
		return !writes, nil
	}
	if r.silent {
		return true, nil
	}
	writes, err := r.v.client.MayWrite(ctx, r.v.repo.Name, who)
	if kind := github.KindOf(err); kind == github.NoAccess || kind == github.Refused {
		r.silent = true
		return true, nil
	}
	if err != nil {
		return true, err
	}
	r.may[who.ID] = writes
	return !writes, r.DB.Q().Exec(ctx, `INSERT INTO git_people (repo_id, external_id, login, writes, checked_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (repo_id, external_id) DO UPDATE SET login = excluded.login, writes = excluded.writes, checked_at = excluded.checked_at`,
		r.v.repo.ID, who.ID, gitLine(who.Login, 200), writes, r.clock().UnixMilli())
}

// askAgain asks for those that GitHub said nothing about when they wrote what waits, and
// lets that in when they may write.
func (r *issueRound) askAgain(ctx context.Context) error {
	if r.v.repo.Private || r.silent {
		return nil
	}
	const (
		issues = ` FROM git_issues gi WHERE gi.project_repo_id = ? AND gi.outside AND NOT gi.bot AND ` + readsComments + ` AND (gi.place = 'waiting' OR gi.revision > COALESCE(gi.accepted_revision, gi.revision))`
		// The later text of a comment that was deleted here is of no use.
		comments = ` FROM git_comments gc JOIN git_issues gi ON gi.id = gc.git_issue_id WHERE gi.project_repo_id = ? AND gi.gone IS NULL AND ` + readsComments + `
			AND gc.outside AND NOT gc.bot AND gc.waiting_body IS NOT NULL AND (gc.place = 'waiting' OR gc.comment_id IS NOT NULL)`
	)
	var people []struct {
		ID    int64  `db:"id"`
		Login string `db:"login"`
	}
	if err := r.DB.Q().Select(ctx, &people, `SELECT external_id AS id, MAX(author) AS login FROM (
			SELECT gi.author_external_id AS external_id, gi.author`+issues+` UNION ALL SELECT gc.author_external_id, gc.author`+comments+`) wrote
		WHERE external_id IS NOT NULL AND external_id NOT IN (SELECT external_id FROM git_people WHERE repo_id = ? AND NOT writes)
		GROUP BY external_id ORDER BY external_id LIMIT ?`, r.pr.ID, r.pr.ID, r.v.repo.ID, maxAskedPeople); err != nil {
		return err
	}
	for _, who := range people {
		outside, err := r.outside(ctx, github.User{ID: who.ID, Login: who.Login})
		if err != nil {
			return err
		}
		if r.silent {
			return nil
		}
		if outside {
			continue
		}
		var theirs []int64
		if err := r.DB.Q().Select(ctx, &theirs, `SELECT gi.external_id`+issues+` AND gi.author_external_id = ? ORDER BY gi.number`, r.pr.ID, who.ID); err != nil {
			return err
		}
		for _, id := range theirs {
			if err := r.carry(ctx, id, nil, false); err != nil {
				return err
			}
		}
		// Their comments are read again, and then come in.
		if err := r.readAgain(ctx, `SELECT DISTINCT gi.id`+comments+` AND gc.author_external_id = ? ORDER BY gi.id`, r.pr.ID, who.ID); err != nil {
			return err
		}
	}
	return nil
}

// Carrying over

func newGitIssue(h gitHome, i github.Issue) gitIssue {
	gi := gitIssue{ID: store.NewID(), ProjectRepoID: h.Link, ExternalID: i.ID, Number: i.Number, Follows: true, Revision: 1, TitleFrom: "github", TextFrom: "github",
		CreatedAt: unixMilli(i.CreatedAt)}
	gi.learn(h, i)
	gi.Title, gi.Body, gi.LabelsRaw = gitTitle(i.Title), gitText(i.Text, gi.URL), labelsRaw(i.Labels)
	if i.Author.ID != 0 {
		gi.AuthorExternalID = &i.Author.ID
	}
	if i.Comments == 0 {
		gi.CommentsReadAt = new(unixMilli(i.UpdatedAt))
	}
	return gi
}

func labelsRaw(names []string) string {
	out := []string{}
	for _, name := range names {
		if name = gitLine(name, 200); name != "" {
			out = append(out, name)
		}
	}
	return toJSON(out)
}

// learn takes over what is only noted: everything but the text and the labels.
func (gi *gitIssue) learn(h gitHome, i github.Issue) {
	gi.URL = github.IssueURL(h.Repo, gi.Number)
	gi.Author, gi.Bot = gitLine(i.Author.Login, 200), i.Author.Bot
	gi.State, gi.StateReason, gi.ClosedAt = i.State, gitLine(i.Reason, 50), nil
	if at := unixMilli(i.ClosedAt); at != 0 {
		gi.ClosedAt = &at
	}
	gi.Milestone, gi.TypeName, gi.ParentNumber = gitLine(i.Milestone, 200), gitLine(i.Type, 200), nil
	if i.Parent != 0 {
		gi.ParentNumber = &i.Parent
	}
	assignees := []int64{}
	for _, who := range i.Assignees {
		assignees = append(assignees, who.ID)
	}
	gi.AssigneesRaw, gi.ChangedAt = toJSON(assignees), unixMilli(i.UpdatedAt)
}

func (r *issueRound) meet(ctx context.Context, i github.Issue) error {
	outside, err := r.outside(ctx, i.Author)
	if err != nil {
		return err
	}
	return r.carry(ctx, i.ID, &i, outside)
}

func (r *issueRound) carry(ctx context.Context, externalID int64, i *github.Issue, outside bool) error {
	return r.carryIssue(ctx, r.pr.ID, externalID, i, outside, r.quiet, r.v.start, r.v.touch)
}

// refusedPart is a part of a change that the rules of the project do not allow. The rest
// is carried over without it.
type refusedPart struct{ part, sentence string }

func (r refusedPart) Error() string { return r.sentence }

// carryIssue brings an issue here in line with the one at GitHub. i is what was read, or
// nil to go on with what is known already. outside is also true where GitHub was not asked
// about the author. codeAt is when the code of the repository was read. touch hears of the
// project when something was done. When the project follows no issues now, errNoIssuesNow is
// returned.
func (s *Service) carryIssue(ctx context.Context, link string, externalID int64, i *github.Issue, outside, quiet bool, codeAt time.Time, touch func(projectID string)) error {
	refused := map[string]string{}
	for {
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			h, err := s.gitHome(ctx, q, link)
			if err != nil {
				return err
			}
			if !h.Follows {
				return errNoIssuesNow
			}
			did, err := s.carryOnce(ctx, q, h, externalID, i, outside, quiet, codeAt, refused)
			if did {
				q.AfterCommit(func() { touch(h.ID) })
			}
			return err
		})
		no, ok := errors.AsType[refusedPart](err)
		if !ok || refused[no.part] != "" {
			return err
		}
		refused[no.part] = no.sentence
	}
}

// carryOnce does it in one transaction. It returns whether there is something to show.
func (s *Service) carryOnce(ctx context.Context, q *store.Q, h gitHome, externalID int64, i *github.Issue, outside, quiet bool, codeAt time.Time, refused map[string]string) (did bool, err error) {
	gi, err := gitIssueToChange(ctx, q, `project_repo_id = ? AND external_id = ?`, h.Link, externalID)
	fresh := store.NotFound(err)
	if err != nil && !fresh {
		return false, err
	}
	if i != nil && !fresh && unixMilli(i.UpdatedAt) < gi.ChangedAt {
		// Something newer was here in the meantime.
		return false, nil
	}
	if away, err := gi.away(ctx, q, h); err != nil {
		return false, err
	} else if away {
		// It catches up when it is back. Only a mark that is wrong now goes.
		if i != nil && gi.Gone != nil {
			gi.Gone, gi.GoneAt = nil, nil
			return true, gi.save(ctx, q)
		}
		return false, nil
	}
	now := []string{}
	// own says that a part which was changed here may have a later one at GitHub, also when
	// that was so before. Then it stays offered until somebody decides.
	own := !fresh && gi.differs()
	counted := !fresh && gi.Place == "coming" && !gi.Outside
	switch {
	case fresh && (i == nil || unixMilli(i.CreatedAt) < h.From):
		return false, nil
	case fresh:
		gi = newGitIssue(h, *i)
		gi.Place, gi.Outside = "coming", outside
	case i != nil:
		title, text := gitTitle(i.Title), gitText(i.Text, github.IssueURL(h.Repo, gi.Number))
		if gi.Place == "duplicate" || gi.Place == "taken" && gi.IssueID == nil {
			// Nothing of it is wanted here.
			title, text = "", ""
		}
		if title != gi.Title || text != gi.Body {
			own = own || title != gi.Title && gi.TitleFrom == "own" || text != gi.Body && gi.TextFrom == "own"
			gi.Title, gi.Body, gi.Outside = title, text, outside
			gi.Revision++
		}
		if gi.Gone != nil {
			gi.Gone, gi.GoneAt, gi.CommentsReadAt = nil, nil, nil
		}
		gi.learn(h, *i)
	}
	if gi.Place == "taken" && gi.Outside && !outside && gi.differs() {
		// GitHub says only now that the author of what waits may write.
		gi.Outside = false
	}
	if i != nil {
		now = fromJSON[[]string](labelsRaw(i.Labels))
		if oneOf(gi.Place, "coming", "waiting", "declined") {
			gi.LabelsRaw = toJSON(now)
		}
	}

	past := gi.CreatedAt < h.From
	a := h.actor(quiet || past && gi.Place != "taken")
	if gi.Place == "coming" || gi.Place == "waiting" {
		if gi.Outside = outside; outside {
			did, err = s.keepWaiting(ctx, q, &gi, fresh)
		} else {
			did = true
			_, err = s.takeIssue(ctx, q, a, h, &gi, taking{Past: past})
		}
		if err == nil && counted && outside {
			err = takesOneLess(ctx, q, h.Link)
		}
		if err != nil {
			return false, err
		}
		if fresh {
			err = gi.insert(ctx, q)
		} else {
			err = gi.save(ctx, q)
		}
		if err != nil || gi.Place != "taken" {
			return did, err
		}
		if err := s.takeWaitingComments(ctx, q, a, h, gi, past); err != nil {
			return false, err
		}
	}
	if gi.Place != "taken" || gi.IssueID == nil || !gi.Follows {
		return true, gi.save(ctx, q)
	}

	is, err := loadIssue(ctx, q, *gi.IssueID)
	if err != nil {
		return false, err
	}
	if is.DeletedAt != nil {
		// It catches up when it is back.
		return true, gi.save(ctx, q)
	}
	if title, body := gi.textDue(); title || body {
		if refused["text"] == "" {
			in := IssueInput{FromGitHub: true}
			if title {
				in.Title = &gi.Title
			}
			if body {
				text, err := s.textHere(ctx, q, h, gi.Body)
				if err != nil {
					return false, err
				}
				in.Description = &text
			}
			if err := s.changePart(ctx, q, a, h, &is, "text", in); err != nil {
				return false, err
			}
			if title && body || !own {
				gi.AcceptedRevision = new(gi.Revision)
			}
		}
	}
	if i != nil {
		added, removed := labelChange(fromJSON[[]string](gi.LabelsRaw), now)
		if len(added)+len(removed) > 0 && refused["labels"] == "" {
			ids, err := labelIDs(ctx, q, h.WorkspaceID)
			if err != nil {
				return false, err
			}
			add, drop := labelsNamed(ids, added), labelsNamed(ids, removed)
			if err := s.changePart(ctx, q, a, h, &is, "labels", IssueInput{AddLabels: &add, DropLabels: &drop}); err != nil {
				return false, err
			}
		}
		gi.LabelsRaw = toJSON(now)
	}
	if deref(gi.StateUsed) != gi.State {
		no := refused["state"]
		if no != "" && closedLate(gi.ClosedAt, codeAt) {
			// The code that finishes it may not be known yet. closeLate tries it again.
			return true, gi.save(ctx, q)
		}
		if err := s.carryState(ctx, q, a, h, &gi, &is, no); err != nil {
			return false, err
		}
	}
	return true, gi.save(ctx, q)
}

// changePart changes an issue as a member could. When the rules refuse it, the whole
// transaction is made again without this part.
func (s *Service) changePart(ctx context.Context, q *store.Q, a Actor, h gitHome, is *Issue, part string, in IssueInput) error {
	err := s.changeIssue(ctx, q, a, projectAccess{Project: h.Project, Level: canWrite}, is, in)
	if no, ok := errors.AsType[*Error](err); ok && no.Status < 500 {
		return refusedPart{part, no.Message}
	}
	return err
}

// carryState finishes an issue that was closed at GitHub, once. The rules for statuses
// and those before done hold as for a member. One that was opened again there stays as
// it is here.
func (s *Service) carryState(ctx context.Context, q *store.Q, a Actor, h gitHome, gi *gitIssue, is *Issue, refused string) error {
	gi.StateUsed, gi.Refused = new(gi.State), nil
	if gi.State != github.Closed || is.ResolvedAt != nil {
		return nil
	}
	if refused != "" {
		gi.Refused = &refused
		return nil
	}
	var done []Status
	if err := q.Select(ctx, &done, `SELECT `+statusColumns+` FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank, id`, h.ID); err != nil {
		return err
	}
	acc := projectAccess{Project: h.Project, Level: canWrite}
	i := slices.IndexFunc(done, func(st Status) bool { return checkTransition(ctx, q, acc, is.StatusID, st.ID) == nil })
	if i < 0 {
		from, err := loadStatus(ctx, q, h.ID, is.StatusID)
		if err != nil {
			return err
		}
		name := "a status for finished issues"
		if len(done) > 0 {
			name = QuoteName(done[0].Name)
		}
		return refusedPart{"state", "The rules of the project do not allow " + name + " from " + QuoteName(from.Name)}
	}
	in := IssueInput{StatusID: &done[i].ID}
	if gi.StateReason == github.NotPlanned {
		id, err := s.labelNamed(ctx, q, h.WorkspaceID, notPlanned, "gray")
		if err != nil {
			return err
		}
		in.AddLabels = &[]string{id}
	}
	if err := s.record(ctx, q, a, issueEvent(h.Project, is.ID, "issue.updated").changed("github_closed", nil, &gi.URL)); err != nil {
		return err
	}
	return s.changePart(ctx, q, a, h, is, "state", in)
}

// closeLate finishes the issues of which that was put off, once the code from before they
// were closed is known. The next round comes soon while there are others.
func (r *issueRound) closeLate(ctx context.Context) error {
	var due []struct {
		ID       int64  `db:"external_id"`
		ClosedAt *int64 `db:"closed_at"`
	}
	if err := r.DB.Q().Select(ctx, &due, `SELECT gi.external_id, gi.closed_at FROM git_issues gi JOIN issues i ON i.id = gi.issue_id WHERE gi.project_repo_id = ? AND gi.place = 'taken' AND gi.follows
		AND gi.state = 'closed' AND gi.state_used = 'open' AND i.project_id = ? AND i.deleted_at IS NULL ORDER BY gi.number`, r.pr.ID, r.pr.ProjectID); err != nil {
		return err
	}
	for _, one := range due {
		if closedLate(one.ClosedAt, r.v.start) {
			r.v.unsettled = true
			continue
		}
		if err := r.carry(ctx, one.ID, nil, true); err != nil {
			return err
		}
	}
	return nil
}

// keepWaiting puts an issue of a stranger into the box, if there is room. Of one that has
// none only the number is kept.
func (s *Service) keepWaiting(ctx context.Context, q *store.Q, gi *gitIssue, fresh bool) (did bool, err error) {
	if gi.Place == "waiting" {
		return true, nil
	}
	// One of which only the number was kept has to be read again first.
	bare := !fresh && gi.Title == ""
	var waiting int
	if err := q.Get(ctx, &waiting, `SELECT COUNT(*) FROM git_issues WHERE project_repo_id = ? AND place = 'waiting'`, gi.ProjectRepoID); err != nil {
		return false, err
	}
	if waiting >= maxWaiting || bare {
		gi.Title, gi.Body, gi.LabelsRaw = "", "", "[]"
		return false, nil
	}
	gi.Place = "waiting"
	return true, nil
}

// One that is gone

// lookAgain asks for issues alone: those that may be gone, and as many from outside as
// the box has room for now.
func (r *issueRound) lookAgain(ctx context.Context) error {
	type one struct {
		ID     string `db:"id"`
		Number int64  `db:"number"`
	}
	var due, more []one
	q := r.DB.Q()
	if err := q.Select(ctx, &due, `SELECT id, number FROM git_issues WHERE project_repo_id = ? AND look ORDER BY number LIMIT ?`, r.pr.ID, issuesAtOnce); err != nil {
		return err
	}
	r.v.again = r.v.again || len(due) == issuesAtOnce
	var waiting int
	if err := q.Get(ctx, &waiting, `SELECT COUNT(*) FROM git_issues WHERE project_repo_id = ? AND place = 'waiting'`, r.pr.ID); err != nil {
		return err
	}
	if err := q.Select(ctx, &more, `SELECT id, number FROM git_issues WHERE project_repo_id = ? AND place = 'coming' AND outside AND NOT look ORDER BY number DESC LIMIT ?`,
		r.pr.ID, min(max(maxWaiting-waiting, 0), issuesAtOnce)); err != nil {
		return err
	}
	for _, one := range slices.Concat(due, more) {
		// First, so that a message that comes meanwhile is not lost.
		if err := q.Exec(ctx, `UPDATE git_issues SET look = FALSE WHERE id = ?`, one.ID); err != nil {
			return err
		}
		if err := r.lookAt(ctx, one.ID, one.Number); err != nil {
			return errors.Join(err, q.Exec(context.WithoutCancel(ctx), `UPDATE git_issues SET look = TRUE WHERE id = ?`, one.ID))
		}
	}
	return nil
}

func (r *issueRound) lookAt(ctx context.Context, id string, number int64) error {
	i, fate, err := r.v.client.Issue(ctx, r.v.repo.Name, number)
	if err != nil {
		return err
	}
	if fate == github.Here {
		if err := r.meet(ctx, i); err != nil {
			return err
		}
		// A comment may have been deleted, and it is the comments that wait which leave.
		return r.DB.Q().Exec(ctx, `UPDATE git_issues SET comments_read_at = NULL WHERE id = ? AND (comments_read_at = 0 OR EXISTS (SELECT 1 FROM git_comments gc WHERE gc.git_issue_id = git_issues.id AND gc.waiting_body IS NOT NULL))`, id)
	}
	return r.DB.Tx(ctx, func(q *store.Q) error {
		h, err := r.home(ctx, q)
		if err != nil {
			return err
		}
		gi, err := gitIssueToChange(ctx, q, `id = ?`, id)
		if err != nil {
			return orMissing(err)
		}
		q.AfterCommit(func() { r.v.touch(h.ID) })
		if gi.Place == "waiting" || gi.Place == "coming" {
			if gi.Place == "coming" && !gi.Outside {
				if err := takesOneLess(ctx, q, h.Link); err != nil {
					return err
				}
			}
			return q.Exec(ctx, `DELETE FROM git_issues WHERE id = ?`, id)
		}
		if deref(gi.Gone) != string(fate) {
			gi.Gone, gi.GoneAt = new(string(fate)), new(r.clock().UnixMilli())
		}
		// The issue goes first, as when somebody ends that it follows.
		if err := gi.save(ctx, q); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM git_comments WHERE git_issue_id = ? AND place = 'waiting'`, id)
	})
}

// Taking over the past

// takePast takes the next issues of a take-over, in the order of their numbers, so that
// parents come first.
func (r *issueRound) takePast(ctx context.Context) error {
	if !oneOf(r.pr.IssuesPast, "waiting", "running") {
		return nil
	}
	var next []struct {
		ID     int64  `db:"external_id"`
		Author *int64 `db:"author_external_id"`
		Login  string `db:"author"`
		Bot    bool   `db:"bot"`
	}
	const coming = `project_repo_id = ? AND place = 'coming' AND NOT outside`
	if err := r.DB.Q().Select(ctx, &next, `SELECT external_id, author_external_id, author, bot FROM git_issues WHERE `+coming+` ORDER BY number LIMIT ?`, r.pr.ID, issuesAtOnce); err != nil || len(next) == 0 {
		return err
	}
	r.v.again = r.v.again || len(next) == issuesAtOnce
	for _, n := range next {
		outside, err := r.outside(ctx, github.User{ID: orZeroTime(n.Author), Login: n.Login, Bot: n.Bot})
		if err != nil {
			return err
		}
		if err := r.carry(ctx, n.ID, nil, outside); err != nil {
			return err
		}
	}
	return r.DB.Q().Exec(ctx, `UPDATE project_repos SET issues_done = issues_total - (SELECT COUNT(*) FROM git_issues WHERE `+coming+`) WHERE id = ? AND issues_past = 'running'`, r.pr.ID, r.pr.ID)
}

// takesOneLess leaves an issue out of the number of a take-over: it waits for a look
// because a stranger wrote it, or is gone at GitHub.
func takesOneLess(ctx context.Context, q *store.Q, link string) error {
	return q.Exec(ctx, `UPDATE project_repos SET issues_total = issues_total - 1 WHERE id = ? AND issues_past = 'running' AND issues_total > 0`, link)
}

// usePlaces puts issues below their parents, whichever of the two came first. A parent
// that a level forbids is left out. One that is in the trash or in another project counts
// once it is back.
func (r *issueRound) usePlaces(ctx context.Context) error {
	const here = `i.project_id = ? AND i.deleted_at IS NULL`
	var due []string
	if err := r.DB.Q().Select(ctx, &due, `SELECT gi.id FROM git_issues gi WHERE gi.project_repo_id = ? AND NOT gi.parent_used AND gi.parent_number IS NOT NULL AND gi.follows
		AND EXISTS (SELECT 1 FROM issues i WHERE i.id = gi.issue_id AND `+here+`)
		AND EXISTS (SELECT 1 FROM git_issues pa JOIN issues i ON i.id = pa.issue_id WHERE pa.project_repo_id = gi.project_repo_id AND pa.number = gi.parent_number AND `+here+`) ORDER BY gi.number`,
		r.pr.ID, r.pr.ProjectID, r.pr.ProjectID); err != nil {
		return err
	}
	for _, id := range due {
		if err := r.DB.Tx(ctx, func(q *store.Q) error {
			h, err := r.home(ctx, q)
			if err != nil {
				return err
			}
			gi, err := gitIssueToChange(ctx, q, `id = ?`, id)
			if err != nil || !gi.Follows || gi.IssueID == nil {
				return orMissing(err)
			}
			is, err := loadIssue(ctx, q, *gi.IssueID)
			if err != nil || is.DeletedAt != nil || is.ProjectID != h.ID {
				return err
			}
			var parent string
			if err := q.Get(ctx, &parent, `SELECT i.id FROM git_issues pa JOIN issues i ON i.id = pa.issue_id WHERE pa.project_repo_id = ? AND pa.number = ? AND `+here, h.Link, gi.ParentNumber, h.ID); err != nil {
				return orMissing(err)
			}
			if err := q.Exec(ctx, `UPDATE git_issues SET parent_used = TRUE WHERE id = ?`, id); err != nil {
				return err
			}
			before := is
			if is.ParentID != nil {
				return nil
			}
			is.ParentID = &parent
			err = checkParent(ctx, q, &is)
			if no, ok := errors.AsType[*Error](err); ok && no.Status < 500 {
				return nil
			}
			if err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, is.ParentID, is.ID); err != nil {
				return err
			}
			q.AfterCommit(func() { r.v.touch(h.ID) })
			if gi.CreatedAt < h.From {
				return nil
			}
			return r.record(ctx, q, h.actor(r.quiet), issueChanges(h.Project, before, is)...)
		}); err != nil {
			return err
		}
	}
	return nil
}

// finish ends a take-over when nothing is left of it, and says so once in the history of
// the project.
func (r *issueRound) finish(ctx context.Context) error {
	return r.DB.Tx(ctx, func(q *store.Q) error {
		h, err := r.home(ctx, q)
		if err != nil {
			return err
		}
		ended, err := q.ExecN(ctx, `UPDATE project_repos SET issues_past = 'done', issues_done = issues_total WHERE id = ? AND issues_past = 'running' AND NOT EXISTS (
			SELECT 1 FROM git_issues gi WHERE gi.project_repo_id = project_repos.id AND (gi.place = 'coming' AND NOT gi.outside OR gi.comments_read_at IS NULL AND gi.gone IS NULL AND gi.place = 'taken' AND gi.follows
				AND EXISTS (SELECT 1 FROM issues i WHERE i.id = gi.issue_id AND i.project_id = project_repos.project_id)))`, r.pr.ID)
		if err != nil || ended == 0 {
			return err
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT issues_total FROM project_repos WHERE id = ?`, r.pr.ID); err != nil {
			return err
		}
		q.AfterCommit(func() { r.v.touch(h.ID) })
		if n == 0 {
			return nil
		}
		return r.record(ctx, q, systemActor, projectEvent(h.Project, "issue.taken_over").changed("", nil, new(fmt.Sprint(n))))
	})
}

// Comments

// readsComments is a condition on git_issues gi: its comments are read. Those of an issue
// that was declined or is in another project are not, however many come. All are read when
// it is accepted, or back.
const readsComments = `(gi.place = 'waiting' OR gi.place = 'taken' AND gi.follows AND EXISTS (SELECT 1 FROM issues i JOIN project_repos pr ON pr.project_id = i.project_id WHERE i.id = gi.issue_id AND pr.id = gi.project_repo_id))`

// readNewComments reads all comments of the issues for which that was not done yet.
func (r *issueRound) readNewComments(ctx context.Context) error {
	var due []struct {
		ID     string `db:"id"`
		Number int64  `db:"number"`
	}
	if err := r.DB.Q().Select(ctx, &due, `SELECT gi.id, gi.number FROM git_issues gi WHERE gi.project_repo_id = ? AND gi.comments_read_at IS NULL AND gi.gone IS NULL AND `+readsComments+` ORDER BY gi.number LIMIT ?`, r.pr.ID, 2*issuesAtOnce); err != nil {
		return err
	}
	r.v.again = r.v.again || len(due) == 2*issuesAtOnce
	for _, one := range due {
		list, complete, err := r.v.client.IssueComments(ctx, r.v.repo.Name, one.Number)
		if github.KindOf(err) == github.Gone {
			// It went in between. Whether it did is asked in the next round.
			if err := r.DB.Q().Exec(ctx, `UPDATE git_issues SET look = TRUE, comments_read_at = 0 WHERE id = ?`, one.ID); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := r.meetComments(ctx, one.ID, list, complete, true); err != nil {
			return err
		}
	}
	return nil
}

// readChangedComments reads the comments of all issues that changed since the last time.
// One of an issue that is not known is left out: when that comes, all of its are read.
func (r *issueRound) readChangedComments(ctx context.Context) error {
	v, q := r.v, r.DB.Q()
	list, etag, complete, err := v.client.ChangedComments(ctx, v.repo.Name, timeOf(r.pr.CommentsUntil), v.etags.Comments)
	if github.KindOf(err) == github.NotChanged {
		return nil
	}
	if err != nil {
		return err
	}
	until := orZeroTime(r.pr.CommentsUntil)
	on := map[int64][]github.IssueComment{}
	var numbers []int64
	for _, c := range list {
		until = max(until, unixMilli(c.UpdatedAt))
		if on[c.Issue] == nil {
			numbers = append(numbers, c.Issue)
		}
		on[c.Issue] = append(on[c.Issue], c)
	}
	slices.Sort(numbers)
	r.quiet = r.quiet || len(list) > movesAtOnce
	for part := range slices.Chunk(numbers, 500) {
		var rows []struct {
			ID     string `db:"id"`
			Number int64  `db:"number"`
			Read   bool   `db:"was_read"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT gi.id, gi.number, (gi.comments_read_at IS NOT NULL AND `+readsComments+`) AS was_read FROM git_issues gi WHERE gi.project_repo_id = ? AND gi.place <> 'duplicate' AND gi.number IN (?) ORDER BY gi.number`, r.pr.ID, part); err != nil {
			return err
		}
		for _, row := range rows {
			if !row.Read {
				// All of its comments are still to come.
				if err := q.Exec(ctx, `UPDATE git_issues SET comments_read_at = NULL WHERE id = ?`, row.ID); err != nil {
					return err
				}
				continue
			}
			slices.SortFunc(on[row.Number], func(a, b github.IssueComment) int { return cmp.Compare(a.ID, b.ID) })
			if err := r.meetComments(ctx, row.ID, on[row.Number], false, false); err != nil {
				return err
			}
		}
	}
	if !complete {
		if err := r.readAgain(ctx, `SELECT id FROM git_issues WHERE project_repo_id = ? AND gone IS NULL ORDER BY id`, r.pr.ID); err != nil {
			return err
		}
	}
	if err := q.Exec(ctx, `UPDATE project_repos SET comments_until = ? WHERE id = ?`, until, r.pr.ID); err != nil {
		return err
	}
	v.etags.Comments = etag
	return nil
}

// meetComments brings the comments of one issue in line with GitHub. With complete those
// that wait and are not in the list were deleted there. all says that this was the first
// reading of the issue.
func (r *issueRound) meetComments(ctx context.Context, issue string, list []github.IssueComment, complete, all bool) error {
	outside := map[int64]bool{}
	for _, c := range list {
		no, err := r.outside(ctx, c.Author)
		if err != nil {
			return err
		}
		outside[c.ID] = no
	}
	more := false
	for part := range slices.Chunk(list, commentsAtOnce) {
		if err := r.withIssue(ctx, issue, func(q *store.Q, h gitHome, gi gitIssue, live bool) error {
			for _, c := range part {
				left, err := r.meetComment(ctx, q, h, gi, c, outside[c.ID], live)
				if err != nil {
					return err
				}
				more = more || left
			}
			if more && !gi.CommentsMore {
				return q.Exec(ctx, `UPDATE git_issues SET comments_more = TRUE WHERE id = ?`, gi.ID)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if !all {
		return nil
	}
	return r.withIssue(ctx, issue, func(q *store.Q, h gitHome, gi gitIssue, live bool) error {
		if complete {
			var waiting []gitComment
			if err := q.Select(ctx, &waiting, `SELECT * FROM git_comments WHERE git_issue_id = ? AND waiting_body IS NOT NULL`, gi.ID); err != nil {
				return err
			}
			for _, gc := range waiting {
				if _, there := outside[gc.ExternalID]; there {
					continue
				}
				query := `DELETE FROM git_comments WHERE id = ?`
				if gc.Place == "taken" {
					query = `UPDATE git_comments SET waiting_body = NULL WHERE id = ?`
				}
				if err := q.Exec(ctx, query, gc.ID); err != nil {
					return err
				}
				q.AfterCommit(func() { r.v.touch(h.ID) })
			}
		}
		return q.Exec(ctx, `UPDATE git_issues SET comments_read_at = ?, comments_more = ? WHERE id = ?`, r.clock().UnixMilli(), more, gi.ID)
	})
}

// withIssue runs fn with the project and the issue locked. live tells whether the issue is
// one here that follows GitHub, so that comments can come in. Where none are read now, fn is
// left out and all of them are still to come.
func (r *issueRound) withIssue(ctx context.Context, id string, fn func(q *store.Q, h gitHome, gi gitIssue, live bool) error) error {
	return r.DB.Tx(ctx, func(q *store.Q) error {
		h, err := r.home(ctx, q)
		if err != nil {
			return err
		}
		gi, err := gitIssueToChange(ctx, q, `id = ?`, id)
		if err != nil {
			return orMissing(err)
		}
		if away, err := gi.away(ctx, q, h); err != nil {
			return err
		} else if away || gi.Place == "declined" {
			return q.Exec(ctx, `UPDATE git_issues SET comments_read_at = NULL WHERE id = ?`, gi.ID)
		}
		live, err := liveIssue(ctx, q, h, gi)
		if err != nil {
			return err
		}
		return fn(q, h, gi, live)
	})
}

func liveIssue(ctx context.Context, q *store.Q, h gitHome, gi gitIssue) (live bool, err error) {
	if gi.Place != "taken" || gi.IssueID == nil || !gi.Follows {
		return false, nil
	}
	return live, q.Get(ctx, &live, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = ? AND project_id = ? AND deleted_at IS NULL)`, *gi.IssueID, h.ID)
}

// meetComment brings one comment in line. left says that there was no room for it.
func (r *issueRound) meetComment(ctx context.Context, q *store.Q, h gitHome, gi gitIssue, c github.IssueComment, outside, live bool) (left bool, err error) {
	if gi.Place == "duplicate" || gi.Place == "taken" && gi.IssueID == nil || !gi.Follows {
		return false, nil
	}
	address := fmt.Sprintf("%s#issuecomment-%d", github.IssueURL(h.Repo, gi.Number), c.ID)
	text := gitText(c.Text, address)
	if strings.TrimSpace(text) == "" {
		return false, nil
	}
	var gc gitComment
	err = q.Get(ctx, &gc, `SELECT * FROM git_comments WHERE git_issue_id = ? AND external_id = ?`, gi.ID, c.ID)
	fresh := store.NotFound(err)
	if err != nil && !fresh {
		return false, err
	}
	digest := digestOf(text)
	if fresh {
		gc = gitComment{ID: store.NewID(), GitIssueID: gi.ID, ExternalID: c.ID, URL: address, Place: "waiting", Author: gitLine(c.Author.Login, 200), Bot: c.Author.Bot, CreatedAt: unixMilli(c.CreatedAt)}
		if c.Author.ID != 0 {
			gc.AuthorExternalID = &c.Author.ID
		}
	} else if unixMilli(c.UpdatedAt) < gc.ChangedAt {
		return false, nil
	}
	// Somebody of whom GitHub said nothing before may write after all.
	waits := !fresh && !outside && gc.WaitingBody != nil && gc.Place != "declined"
	welcome := waits && gc.Outside
	// Or it came while the issue was in the trash. One that was there when a person let the
	// issue in was left out on purpose.
	missed := waits && !gc.Outside && live && (gc.CommentID != nil || gc.Place == "waiting" && (gi.DecidedAt == nil || gc.CreatedAt > *gi.DecidedAt))
	if gc.Digest == digest && !welcome && !missed {
		return false, q.Exec(ctx, `UPDATE git_comments SET changed_at = ? WHERE id = ?`, unixMilli(c.UpdatedAt), gc.ID)
	}
	if gc.Digest != digest {
		gc.Revision++
	}
	gc.Digest, gc.Outside, gc.ChangedAt = digest, outside, unixMilli(c.UpdatedAt)
	switch {
	case gc.Place == "taken" && gc.CommentID == nil:
		// It was deleted here.
	case !outside && live && gc.Place != "declined":
		past := gi.CreatedAt < h.From && unixMilli(c.CreatedAt) < h.From
		if err := r.takeComment(ctx, q, h.actor(r.quiet), h, *gi.IssueID, &gc, text, past); err != nil {
			return false, err
		}
	default:
		if gc.Place == "waiting" {
			room, err := roomFor(ctx, q, gc, text)
			if err != nil {
				return false, err
			}
			if !room {
				return true, q.Exec(ctx, `DELETE FROM git_comments WHERE id = ?`, gc.ID)
			}
		}
		gc.WaitingBody = &text
	}
	q.AfterCommit(func() { r.v.touch(h.ID) })
	if fresh {
		return false, gc.insert(ctx, q)
	}
	return false, gc.save(ctx, q)
}

// roomFor tells whether a comment can wait with this text beside the others of its issue.
func roomFor(ctx context.Context, q *store.Q, gc gitComment, text string) (bool, error) {
	var others struct {
		Count int `db:"n"`
		Text  int `db:"length"`
	}
	err := q.Get(ctx, &others, `SELECT COUNT(*) AS n, COALESCE(SUM(LENGTH(waiting_body)), 0) AS length FROM git_comments WHERE git_issue_id = ? AND place = 'waiting' AND id <> ?`, gc.GitIssueID, gc.ID)
	return others.Count < maxWaitingComments && others.Text+utf8.RuneCountInString(text) <= maxWaitingText, err
}

// takeWaitingComments lets in what people with write rights wrote while an issue waited
// that turned out to be from one of them.
func (s *Service) takeWaitingComments(ctx context.Context, q *store.Q, a Actor, h gitHome, gi gitIssue, past bool) error {
	var waiting []gitComment
	if err := q.Select(ctx, &waiting, `SELECT * FROM git_comments WHERE git_issue_id = ? AND place = 'waiting' AND NOT outside ORDER BY external_id`, gi.ID); err != nil {
		return err
	}
	for _, gc := range waiting {
		if err := s.takeComment(ctx, q, a, h, *gi.IssueID, &gc, deref(gc.WaitingBody), past); err != nil {
			return err
		}
		if err := gc.save(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
