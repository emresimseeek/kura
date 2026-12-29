package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

type release struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	Name        string `json:"name"`
	State       string `json:"state"`
	ReleaseDate string `json:"release_date,omitempty"`
	ReleasedAt  string `json:"released_at,omitempty"`
	TaskCount   int    `json:"task_count"`
	DoneCount   int    `json:"done_count"`
	// GitHub is there when the release is.
	GitHub *releaseAtGitHub `json:"github,omitempty"`
}

func releaseView(r service.Release) release {
	return release{r.ID, r.ProjectID, r.Name, r.State, deref(r.ReleaseDate), atPtr(r.ReleasedAt), r.IssueCount, r.DoneCount, atGitHub(r.Git)}
}

type releaseAtGitHub struct {
	From       string `json:"from"`
	Tag        string `json:"tag,omitempty"`
	Title      string `json:"title,omitempty"`
	URL        string `json:"url"`
	Draft      bool   `json:"draft,omitempty"`
	Prerelease bool   `json:"prerelease,omitempty"`
	// Gone is one that was taken away there.
	Gone  bool   `json:"gone,omitempty"`
	Build string `json:"build,omitempty"`
}

func atGitHub(g *service.ReleaseGit) *releaseAtGitHub {
	if g == nil {
		return nil
	}
	out := &releaseAtGitHub{fromGitHub, g.Tag, shortTitle(g.Title), g.URL, g.Draft, g.Prerelease, g.Gone, deref(g.BuildState)}
	if g.Title == g.Tag {
		out.Title = ""
	}
	return out
}

// changedRelease is the answer to a write. Skipped are tasks that are not in
// the project.
type changedRelease struct {
	release
	Published *bool    `json:"published,omitempty"`
	Skipped   []string `json:"skipped,omitempty"`
	// OnGitHub is false when the project follows releases there and this one is not out.
	OnGitHub *bool  `json:"on_github,omitempty"`
	Note     string `json:"note,omitempty"`
}

// published is the answer to a release that came out. date is the one that was asked for.
func (c *call) published(ctx context.Context, r service.PublishedRelease, date string) (any, error) {
	out := changedRelease{release: releaseView(r.Release), Published: &r.Published, Skipped: r.Skipped}
	if r.Git != nil && !r.Git.Draft && !r.Git.Gone {
		if date != "" && date != deref(r.ReleaseDate) {
			out.Note = "release_date was left out, because a version that is on GitHub has the date from there."
		}
		return out, nil
	}
	repos, err := c.repos(ctx, r.ProjectID)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(repos, func(r service.ProjectRepo) bool { return r.FollowsReleases }); i >= 0 {
		out.OnGitHub = new(false)
		looks := "Kura looks there every 5 minutes"
		if !beingRead(repos[i]) {
			looks = "Kura cannot look there at the moment"
		}
		out.Note = "This version is not on GitHub, as far as Kura has seen. " + looks + " and publishes nothing itself."
	}
	return out, nil
}

type releaseTask struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Type     string `json:"type"`
	Status   string `json:"status"`
	Category string `json:"category"`
	// NoCode is a finished one that no code names, while others of the release have some.
	NoCode bool `json:"no_code,omitempty"`
	// ComesWith is an earlier release that its code already goes out with.
	ComesWith string `json:"comes_with,omitempty"`
}

// releaseTasks change what is in a release.
type releaseTasks struct {
	Add     []string `json:"add_tasks,omitempty" jsonschema:"keys/IDs"`
	AddDone bool     `json:"add_done,omitempty" jsonschema:"add finished tasks with no release"`
}

const maxReleaseTasks = 200

func (t *toolset) releases() {
	type list struct {
		inProject
		State string `json:"state,omitempty" jsonschema:"planned/released/archived"`
	}
	add(t, "list_releases", reads, "Project releases with state, date, tag and progress.",
		func(ctx context.Context, c *call, in list) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			releases, err := c.releases(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			out := []release{}
			for _, r := range releases {
				if in.State == "" || r.State == in.State {
					out = append(out, releaseView(r))
				}
			}
			return map[string]any{"releases": out, "release_auto": p.ReleaseAuto}, nil
		})

	type get struct {
		inProject
		Release string `json:"release" jsonschema:"name/ID"`
		Draft   bool   `json:"draft_notes,omitempty" jsonschema:"draft notes from finished tasks"`
	}
	add(t, "get_release", reads, "Read a release with notes, tasks and code.",
		func(ctx context.Context, c *call, in get) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			r, err := c.release(ctx, p.ID, in.Release)
			if err != nil {
				return nil, err
			}
			// The counts of a release have the archived ones too.
			var issues []service.Issue
			var total, activeTotal, activeShown, archivedTotal, archivedShown int
			for _, archived := range []bool{false, true} {
				room := maxReleaseTasks - len(issues)
				found, err := c.s.Issues(ctx, c.a, p.WorkspaceID, service.IssueFilter{ProjectID: []string{p.ID}, ReleaseID: []string{r.ID},
					Archived: archived, Limit: max(room, 1)})
				if err != nil {
					return nil, err
				}
				take := found.Items[:min(len(found.Items), max(room, 0))]
				issues, total = append(issues, take...), total+found.Total
				if archived {
					archivedTotal, archivedShown = found.Total, len(take)
				} else {
					activeTotal, activeShown = found.Total, len(take)
				}
			}
			tasks, err := c.view(ctx, issues)
			if err != nil {
				return nil, err
			}
			out := struct {
				release
				Notes     string        `json:"notes"`
				NotesFrom string        `json:"notes_from,omitempty"`
				Draft     string        `json:"draft_notes,omitempty"`
				Tasks     []releaseTask `json:"tasks"`
				Total     int           `json:"total"`
				Cut       string        `json:"cut,omitempty"`
				Code      *releaseCode  `json:"code,omitempty"`
			}{release: releaseView(r), Notes: r.Notes, Tasks: []releaseTask{}, Total: total}
			if len(tasks) < total {
				if activeTotal > activeShown {
					out.Cut = fmt.Sprintf("%d of %d tasks. Call list_tasks with project %q, release %q and offset %d (and archived true for archived tasks) for the rest", len(tasks), total, p.Key, r.Name, activeShown)
				} else if archivedTotal > archivedShown {
					out.Cut = fmt.Sprintf("%d of %d tasks (all non-archived shown). Call list_tasks with project %q, release %q, archived true and offset %d for the rest", len(tasks), total, p.Key, r.Name, archivedShown)
				}
			}
			if r.NotesFrom == fromGitHub {
				out.NotesFrom = fromGitHub
			}
			code, err := c.s.ReleaseCode(ctx, c.a, r.ID)
			if err != nil {
				return nil, err
			}
			out.Code = releaseCodeView(code)
			for i, t := range tasks {
				id := issues[i].ID
				v := releaseTask{Key: t.Key, Title: t.Title, Type: t.Type, Status: t.Status, Category: t.Category, NoCode: slices.Contains(code.NoCode, id)}
				for _, sooner := range code.ComesWith {
					if sooner.IssueID == id {
						v.ComesWith = sooner.Release.Name
					}
				}
				out.Tasks = append(out.Tasks, v)
			}
			if in.Draft {
				if out.Draft, err = c.s.ReleaseNotes(ctx, c.a, r.ID); err != nil {
					return nil, err
				}
			}
			return out, nil
		})

	type save struct {
		inProject
		Release *string `json:"release,omitempty" jsonschema:"name/ID to edit; absent creates"`
		Name    *string `json:"name,omitempty" jsonschema:"e.g. 1.4.0; required if new"`
		Notes   *string `json:"notes,omitempty" jsonschema:"Markdown"`
		Date    *string `json:"release_date,omitempty" jsonschema:"YYYY-MM-DD; empty clears"`
		State   *string `json:"state,omitempty" jsonschema:"planned/archived"`
		releaseTasks
		Remove []string `json:"remove_tasks,omitempty" jsonschema:"keys/IDs"`
	}
	add(t, "save_release", changes, "Create or edit a release and its tasks.",
		func(ctx context.Context, c *call, in save) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			if deref(in.State) == "released" {
				return nil, refuse("Use publish_release to release it")
			}
			input := service.ReleaseInput{Name: in.Name, Notes: in.Notes, ReleaseDate: in.Date, State: in.State}
			tasks := service.ReleaseIssuesInput{Add: in.Add, Remove: in.Remove, AddDone: in.AddDone}
			var r service.Release
			switch {
			case deref(in.Release) == "" && in.Name == nil:
				return nil, refuse("Give name for a new release, or release to change one")
			case deref(in.Release) == "":
				made, err := c.s.CreateFilledRelease(ctx, c.a, p.ID, service.NewReleaseInput{ReleaseInput: input, ReleaseIssuesInput: tasks})
				if err != nil {
					return nil, err
				}
				return changedRelease{release: releaseView(made.Release), Skipped: made.Skipped}, nil
			default:
				if r, err = c.release(ctx, p.ID, *in.Release); err == nil && input != (service.ReleaseInput{}) {
					r, err = c.s.UpdateRelease(ctx, c.a, r.ID, input)
				}
			}
			if err != nil {
				return nil, err
			}
			if len(in.Add)+len(in.Remove) == 0 && !in.AddDone {
				return changedRelease{release: releaseView(r)}, nil
			}
			changed, err := c.s.SetReleaseIssues(ctx, c.a, r.ID, tasks)
			if err != nil {
				if status, code, message := service.StatusOf(err); code != "internal" && code != "database_unavailable" && input != (service.ReleaseInput{}) {
					err = &service.Error{Status: status, Code: code, Message: "The release was saved, but its tasks were not changed: " + message}
				}
				return nil, err
			}
			return changedRelease{release: releaseView(changed.Release), Skipped: changed.Skipped}, nil
		})

	type publish struct {
		inProject
		Release string  `json:"release" jsonschema:"name; created if missing"`
		Notes   *string `json:"notes,omitempty" jsonschema:"Markdown; auto if absent"`
		Date    *string `json:"release_date,omitempty" jsonschema:"YYYY-MM-DD"`
		releaseTasks
		MoveOpenTo string `json:"move_open_to,omitempty" jsonschema:"planned release or none; absent keeps"`
		Tag        bool   `json:"tag,omitempty" jsonschema:"tag via GitHub App"`
		Repo       string `json:"repo,omitempty" jsonschema:"repo if multiple"`
	}
	add(t, "publish_release", changes, "Publish a shipped release, or tag a planned one with tag: true.",
		func(ctx context.Context, c *call, in publish) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			all, err := c.releases(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			var known *service.Release
			for i, r := range all {
				exact := r.ID == in.Release || r.Name == strings.TrimSpace(in.Release)
				if exact || (known == nil && strings.EqualFold(r.Name, strings.TrimSpace(in.Release))) {
					known = &all[i]
				}
				if exact {
					break
				}
			}
			if in.Tag {
				if in.Notes != nil || in.Date != nil || len(in.Add) > 0 || in.AddDone || in.MoveOpenTo != "" {
					return nil, refuse("Do not combine tag: true with notes, date, add_tasks, add_done or move_open_to; save the release first")
				}
				if known == nil {
					if r, err := c.release(ctx, p.ID, in.Release); err == nil {
						known = &r
					}
				}
				if known == nil {
					return nil, refuse("Release not found. Create and fill it with save_release before requesting the tag")
				}
				return c.s.RequestReleaseTag(ctx, c.a, known.ID, service.ReleaseTagInput{Repo: in.Repo})
			}
			if known != nil {
				in.Release = known.Name
			}
			openTo := in.MoveOpenTo
			if strings.EqualFold(openTo, "none") {
				openTo = "none"
			} else if openTo != "" {
				next, err := c.release(ctx, p.ID, openTo)
				if err != nil {
					return nil, err
				}
				openTo = next.ID
			}
			out, err := c.s.PublishRelease(ctx, c.a, p.ID, service.PublishInput{Name: in.Release, Notes: in.Notes, IssueKeys: in.Add,
				ReleaseDate: in.Date, IncludeDone: in.AddDone, MoveOpenTo: openTo})
			if err != nil {
				return nil, err
			}
			return c.published(ctx, out, deref(in.Date))
		})
}
