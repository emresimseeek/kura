package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// Releases of a repository. weighRelease, matchRelease and settleRelease decide.
//
// Every release is taken in a transaction of its own that holds the lock of the
// project, so releasing here and publishing there at the same moment come one after
// the other, and an interrupted round goes on where it stopped.

// readReleases is the part of a round that is about releases and tags.
func (s *Service) readReleases(ctx context.Context, v *gitVisit) error {
	following := v.following()
	if len(following) == 0 {
		return nil
	}
	if following[0].ReleaseSource == "releases" {
		if err := s.readReleaseList(ctx, v, following); err != nil {
			return err
		}
	}
	if err := s.readTags(ctx, v, following); err != nil {
		return err
	}
	for _, pr := range following {
		if err := s.meetReleases(ctx, v, pr); err != nil {
			return err
		}
		if pr.takesPast() {
			if err := s.finishPast(ctx, v, pr); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) readReleaseList(ctx context.Context, v *gitVisit, following []ProjectRepo) error {
	etag := v.etags.Releases
	if v.full {
		etag = ""
	}
	list, etag, complete, err := v.client.Releases(ctx, v.repo.Name, etag, v.full)
	if github.KindOf(err) == github.NotChanged {
		return nil
	}
	if err != nil {
		return err
	}
	v.etags.Releases = etag
	for _, pr := range following {
		if pr.ReleaseSource != "releases" {
			continue
		}
		known, err := s.gitReleases(ctx, pr.ID)
		if err != nil {
			return err
		}
		// First what is gone, so that one that was made anew finds its place free.
		gone := missingReleases(known, list, complete)
		if len(gone) > 0 && len(list) > 100 {
			// While pages are read, one that is deleted moves another out of sight. The next
			// round finds that one again.
			v.relist = true
		}
		for _, id := range gone {
			if err := s.loseRelease(ctx, v, pr, id); err != nil {
				return err
			}
		}
		if err := s.takeReleases(ctx, v, pr, known, list, nil); err != nil {
			return err
		}
	}
	return nil
}

// takeReleases takes a list over, the oldest first, so that they get the same places
// whether they are found one by one or all at once. shas has the commits of tags
// without a release.
func (s *Service) takeReleases(ctx context.Context, v *gitVisit, pr ProjectRepo, known []gitRelease, list []github.Release, shas map[string]string) error {
	list = slices.Clone(list)
	slices.SortFunc(list, func(a, b github.Release) int {
		return cmp.Or(cmp.Compare(unixMilli(outAt(a)), unixMilli(outAt(b))), cmp.Compare(a.ID, b.ID), strings.Compare(a.Tag, b.Tag))
	})
	past := pr.takesPast()
	progress := func(done int) error {
		if !past {
			return nil
		}
		// Somebody can have ended it since the round began, or asked for it once more.
		// The second is for the next round.
		if err := s.DB.Q().Exec(ctx, `UPDATE project_repos SET past = 'running', past_done = ?, past_total = ? WHERE id = ? AND enabled AND (past = 'running' OR past = 'waiting' AND ? = 0)`,
			done, len(list), pr.ID, done); err != nil {
			return err
		}
		v.touch(pr.ProjectID)
		return s.announceRound(ctx, s.DB.Q(), v)
	}
	if err := progress(0); err != nil {
		return err
	}
	byID, byTag := map[int64]*gitRelease{}, map[string]*gitRelease{}
	for i, k := range known {
		if k.ExternalID != nil {
			byID[*k.ExternalID] = &known[i]
		} else {
			byTag[k.Tag] = &known[i]
		}
	}
	for i, r := range list {
		k := byID[r.ID]
		if r.ID == 0 {
			k = byTag[r.Tag]
		}
		if !isKnown(k, r, shas[r.Tag]) || past && k.ReleaseID == nil && k.GoneAt == nil {
			if err := s.takeRelease(ctx, v, pr, r, shas[r.Tag], true); err != nil {
				return err
			}
		}
		if i%50 == 49 {
			if err := progress(i + 1); err != nil {
				return err
			}
		}
	}
	return progress(len(list))
}

// outAt is when a release came out, or when a draft was begun.
func outAt(r github.Release) time.Time {
	if r.PublishedAt.IsZero() || r.Draft {
		return r.CreatedAt
	}
	return r.PublishedAt
}

// rowOf is a release as it is stored.
func rowOf(r github.Release, sha string) gitRelease {
	out := gitRelease{Tag: gitLine(r.Tag, 1000), SHA: optional(sha), Title: gitLine(r.Title, 500), Notes: fitNotes(r.Notes), URL: r.URL,
		Draft: r.Draft, Prerelease: r.Prerelease, ChangedAt: unixMilli(r.Changed())}
	if r.ID != 0 {
		out.ExternalID = &r.ID
	}
	if !r.Draft {
		out.PublishedAt = new(unixMilli(outAt(r)))
	}
	return out
}

// isKnown tells whether k has everything that a list says about a release.
func isKnown(k *gitRelease, r github.Release, sha string) bool {
	if k == nil {
		return false
	}
	if weighRelease(k, r, true) == markGone {
		return k.GoneAt != nil
	}
	now := rowOf(r, sha)
	return k.GoneAt == nil && k.Tag == now.Tag && k.Title == now.Title && k.Notes == now.Notes && k.URL == now.URL && k.Draft == now.Draft &&
		k.Prerelease == now.Prerelease && k.ChangedAt == now.ChangedAt && toJSON(k.PublishedAt) == toJSON(now.PublishedAt) && (sha == "" || deref(k.SHA) == sha)
}

// gitLine fits a text from outside into a line of at most n characters.
func gitLine(value string, n int) string {
	if r := []rune(value); len(r) > n {
		value = string(r[:n])
	}
	out, _ := line("", value, 0, n)
	return out
}

func fitNotes(notes string) string {
	notes = strings.ReplaceAll(strings.ReplaceAll(notes, "\x00", ""), "\r\n", "\n")
	if len(notes) <= maxBody {
		return notes
	}
	notes = notes[:maxBody]
	for !utf8.ValidString(notes[max(0, len(notes)-utf8.UTFMax):]) && len(notes) > maxBody-utf8.UTFMax {
		notes = notes[:len(notes)-1]
	}
	return notes
}

func (s *Service) gitReleases(ctx context.Context, projectRepoID string) (out []gitRelease, err error) {
	return out, s.DB.Q().Select(ctx, &out, `SELECT * FROM git_releases WHERE project_repo_id = ? ORDER BY id`, projectRepoID)
}

// inProject runs fn for a connection that still follows the releases, with its
// project locked. What fn returns goes to the history, unless quiet says that it is
// about the past. When the project was archived meanwhile, the round misses something,
// so the complete list is read again when it is back. v is nil outside of a round.
func (s *Service) inProject(ctx context.Context, v *gitVisit, pr ProjectRepo, fn func(q *store.Q, p Project) (events []Event, quiet bool, err error)) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var workspaceID string
		if err := q.Get(ctx, &workspaceID, `SELECT workspace_id FROM projects WHERE id = ?`, pr.ProjectID); err != nil {
			return orMissing(err)
		}
		if err := lockWork(ctx, q, workspaceID, pr.ProjectID); err != nil {
			return err
		}
		var p Project
		err := q.Get(ctx, &p, `SELECT p.* FROM projects p JOIN project_repos pr ON pr.project_id = p.id WHERE pr.id = ? AND pr.enabled AND pr.follows_releases AND p.archived_at IS NULL`, pr.ID)
		if store.NotFound(err) {
			if v != nil {
				v.relist = true
			}
			return nil
		}
		if err != nil {
			return err
		}
		events, quiet, err := fn(q, p)
		if err != nil || quiet {
			return err
		}
		return s.record(ctx, q, systemActor, events...)
	})
}

// findGitRelease returns the row for a release, or nil. A tag without a release goes
// by its name.
func findGitRelease(ctx context.Context, q *store.Q, projectRepoID string, r github.Release) (*gitRelease, error) {
	var k gitRelease
	var err error
	if r.ID != 0 {
		err = q.Get(ctx, &k, `SELECT * FROM git_releases WHERE project_repo_id = ? AND external_id = ?`, projectRepoID, r.ID)
	} else {
		err = q.Get(ctx, &k, `SELECT * FROM git_releases WHERE project_repo_id = ? AND external_id IS NULL AND tag = ?`, projectRepoID, r.Tag)
	}
	if store.NotFound(err) {
		return nil, nil
	}
	return &k, err
}

// takeRelease brings one release over. listed says that it comes from a list and not
// from a message.
func (s *Service) takeRelease(ctx context.Context, v *gitVisit, pr ProjectRepo, r github.Release, sha string, listed bool) error {
	return s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		known, err := findGitRelease(ctx, q, pr.ID, r)
		if err != nil {
			return nil, false, err
		}
		if r.TagLost() {
			if r.Tag = ""; known != nil && known.Draft {
				r.Tag = known.Tag
			}
		}
		row := rowOf(r, sha)
		// What came out before the connection is told to nobody, until it is known here. A
		// tag has the date of its commit, which can be older than the tag itself.
		quiet := row.at() < pr.EnabledAt && (known == nil || known.ReleaseID == nil || !known.out())
		if known == nil && r.ID == 0 && v != nil && slices.Contains(v.known, pr.connection()) {
			quiet = false
		}
		switch weighRelease(known, r, listed) {
		case ignoreIt:
			return nil, false, nil
		case markGone:
			if v != nil {
				v.touch(p.ID)
			}
			events, err := s.markReleaseGone(ctx, q, p, *known)
			return events, false, err
		}
		if v != nil {
			v.touch(p.ID)
		}
		if known == nil {
			// One from before is only noted when the past is not wanted. Its tag still
			// says where the next one begins.
			row.ID, row.ProjectRepoID, row.Code, row.CreatedAt = store.NewID(), pr.ID, "waiting", store.Now()
			events, err := s.placeRelease(ctx, q, p, nil, row, !quiet || row.Draft || pr.takesPast(), quiet)
			return events, quiet, err
		}
		row.ID, row.ProjectRepoID, row.ReleaseID, row.CreatedAt = known.ID, known.ProjectRepoID, known.ReleaseID, known.CreatedAt
		row.BuildState, row.BuildURL, row.SinceTag, row.Code = known.BuildState, known.BuildURL, known.SinceTag, known.Code
		if sha == "" {
			row.SHA = known.SHA
		}
		var moved []Event
		if row.Tag != known.Tag {
			// Which commit that is comes with the tags.
			row.SHA, row.Code = nil, "waiting"
		} else if now := deref(row.SHA); now != deref(known.SHA) {
			moved = tagMoved(p, &row, deref(known.SHA))
		}
		if row.Prerelease != known.Prerelease {
			// It counts from another version now, and a final one takes its issues.
			row.Code = "waiting"
		}
		// One that was deleted here comes back only with the past.
		back := pr.takesPast() && known.ReleaseID == nil
		events, err := s.placeRelease(ctx, q, p, known, row, back, quiet || back)
		return append(events, moved...), quiet || back, err
	})
}

// at is when a release came out, or when a draft was changed last.
func (g gitRelease) at() int64 {
	if g.PublishedAt != nil {
		return *g.PublishedAt
	}
	return g.ChangedAt
}

// out tells whether it is public now.
func (g gitRelease) out() bool { return !g.Draft && g.GoneAt == nil && g.PublishedAt != nil }

// made tells whether r was made for g and not found here. Both then have the same time.
func (g gitRelease) made(r Release) bool { return g.CreatedAt == r.CreatedAt }

// placeRelease saves row, finds the release here that it means or makes one when
// wanted, and settles that. known is what row was before, or nil.
func (s *Service) placeRelease(ctx context.Context, q *store.Q, p Project, known *gitRelease, row gitRelease, wanted, quiet bool) (events []Event, err error) {
	var created *Event
	// left is the release that a draft was linked to until now, and parted what happened to it.
	var left *Release
	var parted []Event
	if known != nil && known.Draft && known.ReleaseID != nil && (known.Tag != row.Tag || known.Title != row.Title) {
		if left, err = leavesRelease(ctx, q, p, *known, row); err != nil {
			return nil, err
		}
		if left != nil {
			row.ReleaseID, wanted = nil, true
		}
	}
	if row.ReleaseID == nil {
		free, err := freeReleases(ctx, q, p.ID, row.Tag)
		if err != nil {
			return nil, err
		}
		if id := matchRelease(row.Tag, row.Title, row.Prerelease, free); id != "" {
			row.ReleaseID = &id
			var at int64
			if err := q.Get(ctx, &at, `SELECT created_at FROM releases WHERE id = ?`, id); err != nil {
				return nil, err
			}
			if at == row.CreatedAt {
				row.CreatedAt++
			}
		} else if wanted {
			name, err := unusedName(ctx, q, p.ID, row, "")
			if err != nil {
				return nil, err
			}
			r, e, err := insertRelease(ctx, q, systemActor, p, ReleaseInput{Name: &name})
			if err != nil {
				return nil, err
			}
			row.ReleaseID, row.CreatedAt, created = &r.ID, r.CreatedAt, &e
		}
		if row.ReleaseID != nil {
			row.Code = "waiting"
		}
	}
	zone, err := connectorZone(ctx, q, row.ProjectRepoID)
	if err != nil {
		return nil, err
	}
	row.PublishedDay = publishedDay(known, row, zone)
	if known == nil {
		err = q.Insert(ctx, "git_releases", "id, project_repo_id, release_id, external_id, tag, sha, title, notes, url, draft, prerelease, published_at, published_day, changed_at, gone_at, code, created_at",
			row.ID, row.ProjectRepoID, row.ReleaseID, row.ExternalID, row.Tag, row.SHA, row.Title, row.Notes, row.URL, row.Draft, row.Prerelease, row.PublishedAt, row.PublishedDay, row.ChangedAt, row.GoneAt, row.Code, row.CreatedAt)
	} else {
		err = q.Exec(ctx, `UPDATE git_releases SET release_id = ?, tag = ?, sha = ?, title = ?, notes = ?, url = ?, draft = ?, prerelease = ?, published_at = ?, published_day = ?, changed_at = ?, gone_at = ?, code = ?, created_at = ? WHERE id = ?`,
			row.ReleaseID, row.Tag, row.SHA, row.Title, row.Notes, row.URL, row.Draft, row.Prerelease, row.PublishedAt, row.PublishedDay, row.ChangedAt, row.GoneAt, row.Code, row.CreatedAt, row.ID)
	}
	if err != nil || row.ReleaseID == nil {
		return nil, err
	}
	if left != nil {
		if parted, err = s.leaveDraft(ctx, q, p, *known, *left, *row.ReleaseID); err != nil {
			return nil, err
		}
	} else if known != nil && known.ReleaseID != nil && known.Tag != row.Tag {
		if events, err = s.renameDraft(ctx, q, p, *known, row); err != nil {
			return nil, err
		}
	}
	if known != nil && known.GoneAt != nil {
		events = append(events, releaseEvent(p, *row.ReleaseID, "release.updated").changed("gone", &row.Tag, nil))
	}
	// It ships when it comes out, and not again when it is changed after that.
	ships := ""
	if known == nil || !known.out() || known.ReleaseID == nil {
		ships = row.ID
	}
	settled, err := s.settleEntry(ctx, q, p, *row.ReleaseID, ships, quiet)
	if err != nil {
		return nil, err
	}
	if known != nil && known.out() && known.ReleaseID != nil && known.Prerelease && !row.Prerelease && row.out() && p.ReleaseAuto {
		// It came out as a pre-release, which takes none.
		own, err := loadRelease(ctx, q, *row.ReleaseID)
		if err != nil {
			return nil, err
		}
		joined, err := joinSinceLast(ctx, q, p, own, *row.PublishedAt)
		if err != nil {
			return nil, err
		}
		if len(joined) > 0 {
			if joined, err = redraftNotes(ctx, q, p, own.ID, joined); err != nil {
				return nil, err
			}
		}
		settled = append(settled, joined...)
	}
	if created != nil {
		// What it began with is no change.
		settled = slices.DeleteFunc(settled, func(e Event) bool { return e.Kind == "release.updated" })
		return slices.Concat(parted, []Event{*created}, settled), nil
	}
	return slices.Concat(parted, events, settled), nil
}

// freeReleases are the releases that one with this tag can mean: all to which no
// other public one is linked. A draft and one that is gone leave their place, and so
// does one of the same tag, because then it is the same version made anew.
func freeReleases(ctx context.Context, q *store.Q, projectID, tag string) (out []releaseName, err error) {
	return out, q.Select(ctx, &out, `SELECT r.id, r.name FROM releases r WHERE r.project_id = ? AND NOT EXISTS (
		SELECT 1 FROM git_releases g JOIN project_repos pr ON pr.id = g.project_repo_id
		WHERE g.release_id = r.id AND pr.enabled AND pr.follows_releases AND g.gone_at IS NULL AND NOT g.draft AND g.tag <> ?) ORDER BY r.rank, r.id`, projectID, tag)
}

// entryName is the name of a release that is made for one at GitHub.
func (g gitRelease) entryName() string { return gitLine(firstNonEmpty(g.Tag, g.Title, "Draft"), 80) }

// unusedName is entryName, with a number when another release than except has it.
func unusedName(ctx context.Context, q *store.Q, projectID string, g gitRelease, except string) (string, error) {
	name := g.entryName()
	for i := 2; ; i++ {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM releases WHERE project_id = ? AND name = ? AND id <> ?`, projectID, name, except); err != nil || n == 0 {
			return name, err
		}
		name = fmt.Sprintf("%s (%d)", gitLine(g.entryName(), 70), i)
	}
}

// leavesRelease returns the release that a draft was linked to, when its new tag and title
// mean another one, or that one no longer. Then it is placed as if it had been read only
// now. One that somebody gave another name, or filled after it was made for the draft,
// keeps it.
func leavesRelease(ctx context.Context, q *store.Q, p Project, known, row gitRelease) (*Release, error) {
	own, err := loadRelease(ctx, q, *known.ReleaseID)
	if err != nil {
		return nil, err
	}
	free, err := freeReleases(ctx, q, p.ID, row.Tag)
	if err != nil {
		return nil, err
	}
	id := matchRelease(row.Tag, row.Title, row.Prerelease, free)
	switch {
	case id == own.ID:
		return nil, nil
	case known.made(own):
		untouched := own.State == "planned" && own.Name == known.entryName() && own.ReleaseDate == nil && (own.NotesFrom != "own" || strings.TrimSpace(own.Notes) == "")
		if id == "" || !untouched {
			return nil, nil
		}
	case id == "" && matchRelease(known.Tag, known.Title, known.Prerelease, []releaseName{{own.ID, own.Name}}) == "":
		return nil, nil
	}
	return &own, nil
}

// leaveDraft puts a release back to what it was without the draft that now belongs to
// another one. One that was only made for the draft goes, and its issues move along.
func (s *Service) leaveDraft(ctx context.Context, q *store.Q, p Project, known gitRelease, own Release, to string) ([]Event, error) {
	if !known.made(own) {
		if own.State != "planned" || own.NotesFrom != "github" {
			return nil, nil
		}
		return []Event{releaseEvent(p, own.ID, "release.updated").changed("notes", nil, nil)},
			q.Exec(ctx, `UPDATE releases SET notes = '', notes_from = 'own' WHERE id = ?`, own.ID)
	}
	var f filter
	f.add("i.id IN (SELECT issue_id FROM issue_releases WHERE release_id = ?)", own.ID)
	ids, err := lockIssues(ctx, q, p, f)
	if err != nil {
		return nil, err
	}
	events, err := changeReleases(ctx, q, p, ids, func() error {
		if err := q.Exec(ctx, `UPDATE issue_releases SET release_id = ? WHERE release_id = ? AND NOT EXISTS
			(SELECT 1 FROM issue_releases o WHERE o.issue_id = issue_releases.issue_id AND o.kind = issue_releases.kind AND o.release_id = ?)`, to, own.ID, to); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM releases WHERE id = ?`, own.ID)
	})
	return append(events, projectEvent(p, "release.deleted").changed("", &own.Name, nil)), err
}

// renameDraft gives a release that was made for a draft the new tag as its name, as
// if the draft had been read only now. A name that somebody chose stays.
func (s *Service) renameDraft(ctx context.Context, q *store.Q, p Project, known, row gitRelease) ([]Event, error) {
	r, err := loadRelease(ctx, q, *row.ReleaseID)
	if err != nil || r.State != "planned" || !known.made(r) || r.Name != known.entryName() {
		return nil, err
	}
	name, err := unusedName(ctx, q, p.ID, row, r.ID)
	if err != nil || name == r.Name {
		return nil, err
	}
	if err := q.Exec(ctx, `UPDATE releases SET name = ? WHERE id = ?`, name, r.ID); err != nil {
		return nil, err
	}
	return []Event{releaseEvent(p, r.ID, "release.updated").changed("name", &r.Name, &name)}, nil
}

// settleEntry brings a release here in line with the one at GitHub that counts for
// it. ships is the row that just came out, and only that one can release a planned
// one: when somebody takes it back by hand, it stays so.
func (s *Service) settleEntry(ctx context.Context, q *store.Q, p Project, id, ships string, quiet bool) ([]Event, error) {
	own, err := loadRelease(ctx, q, id)
	if err != nil {
		return nil, err
	}
	at := own.link
	if at == nil || at.GoneAt != nil {
		return nil, nil
	}
	now := settleRelease(own, at.gitRelease)
	shipping := now.State != own.State
	if shipping && at.ID != ships {
		now.State, now.ReleasedAt, now.ReleaseDate, shipping = own.State, own.ReleasedAt, own.ReleaseDate, false
	}
	var events []Event
	if shipping {
		if !quiet && !at.Prerelease && p.ReleaseAuto {
			if events, err = joinSinceLast(ctx, q, p, own, *now.ReleasedAt); err != nil {
				return nil, err
			}
		}
		// Waits for issues that are just joining, see stillPlanned. They have the lock
		// of their issue already, so this one comes after those above.
		if err := q.Lock(ctx, "releases", id); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(now.Notes) == "" {
		if now.State != "planned" && (shipping || now.NotesFrom == "github") {
			if now.Notes, err = draftNotes(ctx, q, id); err != nil {
				return nil, err
			}
		}
		if now.NotesFrom = "own"; now.Notes != "" {
			now.NotesFrom = "draft"
		}
	}
	e := releaseEvent(p, id, "release.updated")
	var changed changes
	changed.addText(e, "notes", own.Notes, now.Notes)
	changed.add(e, "state", own.State, now.State)
	changed.add(e, "release_date", deref(own.ReleaseDate), deref(now.ReleaseDate))
	if err := q.Exec(ctx, `UPDATE releases SET state = ?, release_date = ?, released_at = ?, notes = ?, notes_from = ? WHERE id = ?`,
		now.State, now.ReleaseDate, now.ReleasedAt, now.Notes, now.NotesFrom, id); err != nil {
		return nil, err
	}
	if shipping && own.State == "planned" && oneOf(now.State, "released", "archived") {
		if err := s.releaseMergeHoldsForRelease(ctx, q, id, own.Name, now.State, s.clock().UnixMilli()); err != nil {
			return nil, err
		}
	}
	return append(events, changed...), nil
}

// joinSinceLast puts the issues into a release that nobody planned which were
// finished since the one before and are in none. Without one before there is no
// telling, so then it takes nothing. Those with code that waits on the branch are left to
// codeListed: a repair of an older version comes out without it.
func joinSinceLast(ctx context.Context, q *store.Q, p Project, r Release, until int64) ([]Event, error) {
	id := r.ID
	var made int
	if err := q.Get(ctx, &made, `SELECT COUNT(*) FROM git_releases WHERE release_id = ? AND created_at = ?`, id, r.CreatedAt); err != nil || made == 0 {
		return nil, err
	}
	var last *int64
	if err := q.Get(ctx, &last, `SELECT MAX(r.released_at) FROM releases r WHERE r.project_id = ? AND r.id <> ? AND r.released_at < ? AND r.state <> 'planned'
		AND NOT EXISTS (SELECT 1 FROM git_releases g WHERE g.release_id = r.id AND g.prerelease)`, p.ID, id, until); err != nil || last == nil {
		return nil, err
	}
	return joinFinished(ctx, q, p, id, *last, until, `NOT EXISTS (SELECT 1 FROM git_change_issues ci
		JOIN unreleased_changes uc ON uc.change_id = ci.change_id JOIN project_repos pr ON pr.id = uc.project_repo_id
		WHERE ci.issue_id = i.id AND ci.moves AND NOT ci.removed AND pr.project_id = i.project_id AND pr.enabled AND pr.follows_releases)`)
}

// joinFinished puts the issues into a release that were finished after one time and
// up to another and are in no release. more are further conditions.
func joinFinished(ctx context.Context, q *store.Q, p Project, id string, after, until int64, more ...string) ([]Event, error) {
	var f filter
	f.add("i.resolved_at > ? AND i.resolved_at <= ? AND i.archived_at IS NULL AND NOT EXISTS (SELECT 1 FROM issue_releases WHERE issue_id = i.id) AND NOT EXISTS (SELECT 1 FROM reports rp WHERE rp.issue_id = i.id AND rp.declined_at IS NOT NULL)", after, until)
	for _, condition := range more {
		f.add(condition)
	}
	ids, err := lockIssues(ctx, q, p, f)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return changeReleases(ctx, q, p, ids, func() error { return joinRelease(ctx, q, id, ids) })
}

// Gone

// loseRelease marks a release as no longer at GitHub. Here it stays as it is.
func (s *Service) loseRelease(ctx context.Context, v *gitVisit, pr ProjectRepo, id string) error {
	return s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		var g gitRelease
		if err := q.Get(ctx, &g, `SELECT * FROM git_releases WHERE id = ?`, id); err != nil {
			return nil, false, orMissing(err)
		}
		v.touch(p.ID)
		events, err := s.markReleaseGone(ctx, q, p, g)
		return events, false, err
	})
}

// orMissing takes a row that is gone meanwhile for nothing to do.
func orMissing(err error) error {
	if store.NotFound(err) {
		return nil
	}
	return err
}

func (s *Service) markReleaseGone(ctx context.Context, q *store.Q, p Project, g gitRelease) ([]Event, error) {
	if g.ID == "" || g.GoneAt != nil {
		return nil, nil
	}
	if err := q.Exec(ctx, `UPDATE git_releases SET gone_at = ? WHERE id = ?`, s.clock().UnixMilli(), g.ID); err != nil || g.ReleaseID == nil {
		return nil, err
	}
	// Another one of the same version may count now.
	events, err := s.settleEntry(ctx, q, p, *g.ReleaseID, "", true)
	return append([]Event{releaseEvent(p, *g.ReleaseID, "release.updated").changed("gone", nil, &g.Tag)}, events...), err
}

// Tags

// readTags learns which commit each tag stands at, which shows one that was moved,
// and takes versions from tags where a project goes by them.
func (s *Service) readTags(ctx context.Context, v *gitVisit, following []ProjectRepo) error {
	links := make([]string, len(following))
	for i, pr := range following {
		links[i] = pr.ID
	}
	// A release can be made for a tag that was there long before.
	var unknown int
	var f filter
	f.in("project_repo_id", links)
	f.add("sha IS NULL AND NOT draft AND gone_at IS NULL")
	if err := s.DB.Q().Get(ctx, &unknown, `SELECT COUNT(*) FROM git_releases WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	etag := v.etags.Tags
	if v.full || unknown > 0 {
		etag = ""
	}
	tags, etag, complete, err := v.client.Tags(ctx, v.repo.Name, etag)
	if github.KindOf(err) == github.NotChanged {
		return nil
	}
	if err != nil {
		return err
	}
	v.etags.Tags = etag
	at := make(map[string]string, len(tags))
	for _, t := range tags {
		at[t.Name] = t.SHA
	}
	for _, pr := range following {
		known, err := s.gitReleases(ctx, pr.ID)
		if err != nil {
			return err
		}
		if pr.ReleaseSource == "tags" {
			if err := s.takeTags(ctx, v, pr, known, tags, at); err != nil {
				return err
			}
		}
		for _, k := range known {
			sha, there := at[k.Tag]
			bare := k.ExternalID == nil
			switch {
			case k.Draft || k.GoneAt != nil && k.SHA == nil || bare && there && pr.ReleaseSource == "tags":
			case there && deref(k.SHA) != sha, !there && complete && k.SHA != nil:
				if err := s.setTag(ctx, v, pr, k.ID, sha); err != nil {
					return err
				}
			}
			if bare && !there && complete && k.GoneAt == nil {
				if err := s.loseRelease(ctx, v, pr, k.ID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// takeTags takes tags that are versions as releases without notes. GitHub does not
// tell in the list when they were made, so it is asked for those that are new.
func (s *Service) takeTags(ctx context.Context, v *gitVisit, pr ProjectRepo, known []gitRelease, tags []github.Tag, at map[string]string) error {
	have := map[string]gitRelease{}
	for _, k := range known {
		if k.ExternalID == nil {
			have[k.Tag] = k
		}
	}
	var fresh []string
	for _, t := range tags {
		if k, ok := have[t.Name]; isVersionTag(t.Name) && (!ok || k.GoneAt != nil || deref(k.SHA) != t.SHA) {
			fresh = append(fresh, t.Name)
		}
	}
	times, err := v.client.TagTimes(ctx, v.repo.Name, fresh)
	if err != nil {
		return err
	}
	var list []github.Release
	for _, t := range tags {
		if !isVersionTag(t.Name) {
			continue
		}
		r := github.Release{Tag: t.Name, URL: github.TagURL(v.repo.Name, t.Name), Prerelease: isPreTag(t.Name)}
		if slices.Contains(fresh, t.Name) {
			if r.PublishedAt = times[t.Name]; r.PublishedAt.IsZero() {
				// It went away while it was read. The next round asks for all again.
				v.etags.Tags = ""
				continue
			}
		} else {
			r.PublishedAt = time.UnixMilli(have[t.Name].at())
		}
		r.CreatedAt, r.UpdatedAt = r.PublishedAt, r.PublishedAt
		list = append(list, r)
	}
	return s.takeReleases(ctx, v, pr, known, list, at)
}

// setTag notes the commit of a tag. One that was moved has other code now. An empty
// sha is for a tag that is no longer there.
func (s *Service) setTag(ctx context.Context, v *gitVisit, pr ProjectRepo, id, sha string) error {
	return s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		var g gitRelease
		if err := q.Get(ctx, &g, `SELECT * FROM git_releases WHERE id = ?`, id); err != nil {
			return nil, false, orMissing(err)
		}
		was := deref(g.SHA)
		g.SHA = optional(sha)
		var events []Event
		if sha != "" && was != sha && g.GoneAt == nil {
			v.touch(p.ID)
			events = tagMoved(p, &g, was)
		}
		return events, false, q.Exec(ctx, `UPDATE git_releases SET sha = ?, code = ? WHERE id = ?`, g.SHA, g.Code, id)
	})
}

// tagMoved has the code of a release listed anew and tells the history. was is empty
// when the tag was not there before: somebody can have deleted it and made it again
// at another commit.
func tagMoved(p Project, g *gitRelease, was string) []Event {
	g.Code = "waiting"
	if g.ReleaseID == nil || was == "" {
		return nil
	}
	return []Event{releaseEvent(p, *g.ReleaseID, "release.updated").changed("commit", &was, g.SHA)}
}

// Meeting later

// meetReleases links what stands at GitHub to a release that was made here afterwards,
// also in the place of one that was deleted.
func (s *Service) meetReleases(ctx context.Context, v *gitVisit, pr ProjectRepo) error {
	var alone []gitRelease
	if err := s.DB.Q().Select(ctx, &alone, `SELECT * FROM git_releases WHERE project_repo_id = ? AND release_id IS NULL AND gone_at IS NULL ORDER BY published_at, id`, pr.ID); err != nil || len(alone) == 0 {
		return err
	}
	free, err := freeReleases(ctx, s.DB.Q(), pr.ProjectID, "")
	if err != nil {
		return err
	}
	for _, g := range alone {
		if matchRelease(g.Tag, g.Title, g.Prerelease, free) == "" {
			continue
		}
		if err := s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
			var is gitRelease
			if err := q.Get(ctx, &is, `SELECT * FROM git_releases WHERE id = ? AND release_id IS NULL AND gone_at IS NULL`, g.ID); err != nil {
				return nil, false, orMissing(err)
			}
			v.touch(p.ID)
			events, err := s.placeRelease(ctx, q, p, &is, is, false, true)
			return events, is.at() < pr.EnabledAt, err
		}); err != nil {
			return err
		}
	}
	return nil
}

// finishPast ends taking over the past. The history has one line for all of it.
func (s *Service) finishPast(ctx context.Context, v *gitVisit, pr ProjectRepo) error {
	return s.inProject(ctx, v, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(DISTINCT release_id) FROM git_releases WHERE project_repo_id = ? AND published_at < ?`, pr.ID, pr.EnabledAt); err != nil {
			return nil, false, err
		}
		// It waits again when somebody asked for it once more during this round.
		ended, err := q.ExecN(ctx, `UPDATE project_repos SET past = 'done' WHERE id = ? AND past = 'running'`, pr.ID)
		if err != nil || ended == 0 {
			return nil, true, err
		}
		v.touch(p.ID)
		return []Event{projectEvent(p, "release.taken_over").changed("", nil, new(fmt.Sprint(n)))}, false, nil
	})
}

// DateReleases gives a day to what was published before days were kept, and corrects the
// dates that came from it. It needs nothing from GitHub, so it also reaches repositories
// that say nothing new or are disconnected. Every row is done once, and nobody is told:
// open browsers only load the project again.
func (s *Service) DateReleases(ctx context.Context) error {
	const undated = ` FROM git_releases g JOIN project_repos pr ON pr.id = g.project_repo_id WHERE g.published_at IS NOT NULL AND g.published_day IS NULL`
	var projects []Project
	if err := s.DB.Q().Select(ctx, &projects, `SELECT * FROM projects WHERE id IN (SELECT pr.project_id`+undated+`) ORDER BY id`); err != nil {
		return err
	}
	for _, p := range projects {
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := lockWork(ctx, q, p.WorkspaceID, p.ID); err != nil {
				return orMissing(err)
			}
			var rows []gitRelease
			if err := q.Select(ctx, &rows, `SELECT g.*`+undated+` AND pr.project_id = ? ORDER BY g.id`, p.ID); err != nil {
				return err
			}
			corrected := false
			for _, g := range rows {
				zone, err := connectorZone(ctx, q, g.ProjectRepoID)
				if err != nil {
					return err
				}
				g.PublishedDay = publishedDay(nil, g, zone)
				if err := q.Exec(ctx, `UPDATE git_releases SET published_day = ? WHERE id = ?`, g.PublishedDay, g.ID); err != nil {
					return err
				}
				if g.ReleaseID == nil {
					continue
				}
				own, err := loadRelease(ctx, q, *g.ReleaseID)
				if err != nil {
					return err
				}
				if own.link == nil || own.link.ID != g.ID {
					continue
				}
				if day := correctedDate(own, g); deref(day) != deref(own.ReleaseDate) {
					if err := q.Exec(ctx, `UPDATE releases SET release_date = ? WHERE id = ?`, day, own.ID); err != nil {
						return err
					}
					corrected = true
				}
			}
			if !corrected {
				return nil
			}
			return s.announce(ctx, q, systemActor, projectEvent(p, "repository.read"))
		}); err != nil {
			return err
		}
	}
	return nil
}

// Messages

// takeDraftMessage is called when a message is about a release. It counts only for
// drafts, for the case that GitHub does not show them to somebody who may only read:
// weighRelease decides with listed false. gone says that the message is about a
// deletion. Everything else is left to the next round.
func (s *Service) takeDraftMessage(ctx context.Context, repoID string, r github.Release, gone bool) error {
	if r.ID == 0 || !r.Draft && !gone {
		return nil
	}
	links, err := selectProjectRepos(ctx, s.DB.Q(), `JOIN projects p ON p.id = pr.project_id
		WHERE pr.repo_id = ? AND pr.enabled AND pr.follows_releases AND pr.release_source = 'releases' AND p.archived_at IS NULL ORDER BY pr.id`, repoID)
	if err != nil {
		return err
	}
	for _, pr := range links {
		if gone {
			err = s.takeDeletion(ctx, pr, r)
		} else {
			err = s.takeRelease(ctx, nil, pr, r, "", false)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// takeDeletion notes that a draft is gone, for good: GitHub never gives a number
// twice. It is also noted for one that was never heard of, because older messages
// about it can still come. One that is known as published is left to the lists.
func (s *Service) takeDeletion(ctx context.Context, pr ProjectRepo, r github.Release) error {
	return s.inProject(ctx, nil, pr, func(q *store.Q, p Project) ([]Event, bool, error) {
		known, err := findGitRelease(ctx, q, pr.ID, r)
		if err != nil || known != nil && !known.Draft {
			return nil, false, err
		}
		if known == nil {
			row, now := rowOf(r, ""), s.clock().UnixMilli()
			return nil, false, q.Insert(ctx, "git_releases", "id, project_repo_id, external_id, tag, url, draft, changed_at, gone_at, code, created_at",
				store.NewID(), pr.ID, r.ID, row.Tag, row.URL, true, row.ChangedAt, now, "none", store.Now())
		}
		events, err := s.markReleaseGone(ctx, q, p, *known)
		if err != nil {
			return nil, false, err
		}
		return events, false, q.Exec(ctx, `UPDATE git_releases SET changed_at = ? WHERE id = ?`, max(known.ChangedAt, unixMilli(r.Changed())), known.ID)
	})
}

// What Kura shows

// linkedRelease is a release at GitHub with the repository that it is in.
type linkedRelease struct {
	gitRelease
	Repo string `db:"repo_name"`
	// On says that the project still follows the releases there.
	On bool `db:"repo_on"`
}

const linkedReleaseSelect = `SELECT g.*, gr.name AS repo_name, pr.enabled AND pr.follows_releases AS repo_on
	FROM git_releases g JOIN project_repos pr ON pr.id = g.project_repo_id JOIN git_repos gr ON gr.id = pr.repo_id `

// leads tells whether a counts more than b, when both are linked to one release: the
// repository that is followed, then what is there, what is public, a release before a
// mere tag, and the newer one.
func (a linkedRelease) leads(b linkedRelease) bool {
	yes := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	id := func(g linkedRelease) int64 {
		if g.ExternalID == nil {
			return 0
		}
		return *g.ExternalID
	}
	return cmp.Or(yes(a.On)-yes(b.On), yes(a.GoneAt == nil)-yes(b.GoneAt == nil), yes(!a.Draft)-yes(!b.Draft), yes(a.ExternalID != nil)-yes(b.ExternalID != nil),
		cmp.Compare(a.at(), b.at()), cmp.Compare(id(a), id(b)), strings.Compare(a.ID, b.ID)) > 0
}

// attachGit adds to releases what GitHub says about them.
func attachGit(ctx context.Context, q *store.Q, releases []Release, where string, args ...any) error {
	var rows []linkedRelease
	if err := q.Select(ctx, &rows, linkedReleaseSelect+where, args...); err != nil || len(rows) == 0 {
		return err
	}
	leading := map[string]*linkedRelease{}
	for i, g := range rows {
		if first := leading[*g.ReleaseID]; first == nil || g.leads(*first) {
			leading[*g.ReleaseID] = &rows[i]
		}
	}
	for i := range releases {
		if g := leading[releases[i].ID]; g != nil {
			releases[i].link, releases[i].Git = g, g.view(releases[i])
		}
	}
	return nil
}

func (a linkedRelease) view(own Release) *ReleaseGit {
	out := &ReleaseGit{Tag: a.Tag, Title: a.Title, URL: a.URL, Draft: a.Draft, Prerelease: a.Prerelease, PublishedAt: a.PublishedAt, Gone: a.GoneAt != nil,
		BuildState: a.BuildState, BuildURL: a.BuildURL}
	if settleRelease(own, a.gitRelease).OtherNotes {
		out.OtherNotes = &a.Notes
	}
	// Until the code was read nobody knows what it is compared with.
	if a.PublishedAt != nil && a.Code != "waiting" {
		out.CompareURL = new(github.CompareURL(a.Repo, deref(a.SinceTag), a.Tag))
	}
	return out
}

// ReleaseFormLink opens the form for a new release at GitHub.
type ReleaseFormLink struct {
	URL string `json:"url"`
	// NotesLeftOut says that the notes were too long for an address.
	NotesLeftOut bool `json:"notes_left_out" doc:"The notes are too long for the address. Offer them for copying"`
}

// ReleaseForm is the address of GitHub's form, filled in for a planned release. Kura
// itself never writes there.
func (s *Service) ReleaseForm(ctx context.Context, a Actor, id string) (out ReleaseFormLink, err error) {
	q := s.DB.Q()
	r, _, err := s.release(ctx, q, a, id, canRead)
	if err != nil {
		return out, err
	}
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	if r.State != "planned" {
		return out, errReleaseState
	}
	links, err := selectProjectRepos(ctx, q, `WHERE pr.project_id = ? AND pr.enabled AND pr.follows_releases`, r.ProjectID)
	if err != nil {
		return out, err
	}
	if len(links) == 0 {
		return out, fail(409, "not_connected", "The project does not follow the releases of a repository")
	}
	var tags []string
	if err := q.Select(ctx, &tags, `SELECT tag FROM git_releases WHERE project_repo_id = ? AND NOT draft ORDER BY published_at DESC, id DESC LIMIT 1`, links[0].ID); err != nil {
		return out, err
	}
	form := github.ReleaseForm{Tag: tagFor(r.Name, tags), Title: r.Name, Target: deref(links[0].Branch), Notes: r.Notes}
	if r.link != nil && r.link.Draft && r.link.GoneAt == nil && r.link.Tag != "" {
		form.Tag = r.link.Tag
	}
	if form.Notes == "" {
		if form.Notes, err = draftNotes(ctx, q, id); err != nil {
			return out, err
		}
	}
	form.Prerelease = isPreTag(form.Tag)
	address, whole := form.URL(links[0].Name)
	return ReleaseFormLink{address, !whole}, nil
}

// tagFor makes a tag of the name of a release. A version gets a v in front when the
// last tag has one.
func tagFor(name string, last []string) string {
	tag := strings.Join(strings.Fields(name), "-")
	if _, ok := parseVersion(tag); ok && len(last) > 0 && !strings.HasPrefix(strings.ToLower(tag), "v") {
		if _, ok := parseVersion(last[0]); ok && strings.HasPrefix(last[0], "v") {
			return "v" + tag
		}
	}
	return tag
}
