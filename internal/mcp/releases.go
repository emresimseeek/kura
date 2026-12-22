package mcp

import (
	"context"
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

// published is the answer to a release that came out here.
func (c *call) published(ctx context.Context, r service.Release, first bool, skipped []string) (any, error) {
	out := changedRelease{release: releaseView(r), Published: &first, Skipped: skipped}
	if r.Git != nil && !r.Git.Draft && !r.Git.Gone {
		return out, nil
	}
	repos, err := c.repos(ctx, r.ProjectID)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(repos, func(pr service.ProjectRepo) bool { return pr.FollowsReleases }) {
		out.OnGitHub = new(false)
		out.Note = "This version is not on GitHub, as far as Kura has seen. Kura looks there every 5 minutes and publishes nothing itself."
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
	Add     []string `json:"add_tasks,omitempty" jsonschema:"keys or IDs"`
	AddDone bool     `json:"add_done,omitempty" jsonschema:"also add every finished task that is in no release"`
}

const maxReleaseTasks = 200

func (t *toolset) releases() {
	type list struct {
		inProject
		State string `json:"state,omitempty" jsonschema:"planned, released or archived"`
	}
	add(t, "list_releases", reads, "Releases of a project with state, date, tag and progress. Use it to see what ships next or what a version was.",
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
		Release string `json:"release" jsonschema:"name or ID"`
		Draft   bool   `json:"draft_notes,omitempty" jsonschema:"also write notes from its finished tasks"`
	}
	add(t, "get_release", reads, "Read one release with its notes, tasks and code, for example to check before publishing what is still open.",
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
			total := 0
			for _, archived := range []bool{false, true} {
				found, err := c.s.Issues(ctx, c.a, p.WorkspaceID, service.IssueFilter{ProjectID: []string{p.ID}, ReleaseID: []string{r.ID},
					Archived: archived, Limit: max(maxReleaseTasks-len(issues), 1)})
				if err != nil {
					return nil, err
				}
				issues, total = append(issues, found.Items...), total+found.Total
			}
			tasks, err := c.view(ctx, issues[:min(len(issues), maxReleaseTasks)])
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
				Code      *releaseCode  `json:"code,omitempty"`
			}{release: releaseView(r), Notes: r.Notes, Tasks: []releaseTask{}, Total: total}
			if r.NotesFrom == fromGitHub {
				out.NotesFrom = fromGitHub
			}
			code, err := c.s.ReleaseCode(ctx, c.a, r.ID)
			if err != nil {
				return nil, err
			}
			out.Code = releaseCodeView(code)
			for _, t := range tasks {
				v := releaseTask{Key: t.Key, Title: t.Title, Type: t.Type, Status: t.Status, Category: t.Category, NoCode: slices.Contains(code.NoCode, t.ID)}
				for _, sooner := range code.ComesWith {
					if sooner.IssueID == t.ID {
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
		Release *string `json:"release,omitempty" jsonschema:"name or ID of the one to change; absent makes a new one"`
		Name    *string `json:"name,omitempty" jsonschema:"such as 1.4.0; needed for a new one"`
		Notes   *string `json:"notes,omitempty" jsonschema:"Markdown"`
		Date    *string `json:"release_date,omitempty" jsonschema:"YYYY-MM-DD; empty clears"`
		State   *string `json:"state,omitempty" jsonschema:"planned or archived; to release use publish_release"`
		releaseTasks
		Remove []string `json:"remove_tasks,omitempty" jsonschema:"keys or IDs"`
	}
	add(t, "save_release", changes, "Plan a new release or change one: name, notes, date, and which tasks are in it. For the releases of a single task, update_task has releases.",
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
				if status, code, message := service.StatusOf(err); code != "internal" && input != (service.ReleaseInput{}) {
					err = &service.Error{Status: status, Code: code, Message: "The release was saved, but its tasks were not changed: " + message}
				}
				return nil, err
			}
			return changedRelease{release: releaseView(changed.Release), Skipped: changed.Skipped}, nil
		})

	type publish struct {
		inProject
		Release string  `json:"release" jsonschema:"name such as 1.4.0; it is made when there is none"`
		Notes   *string `json:"notes,omitempty" jsonschema:"Markdown; made from the finished tasks when there are none"`
		Date    *string `json:"release_date,omitempty" jsonschema:"YYYY-MM-DD; the planned date or today when absent"`
		releaseTasks
		MoveOpenTo string `json:"move_open_to,omitempty" jsonschema:"planned release for unfinished tasks, or none; absent keeps them"`
	}
	add(t, "publish_release", changes, "Mark a version as released right after it shipped: finds or makes the release, adds tasks, writes notes, sets the date and tells webhooks. Calling it again changes nothing.",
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
			if known == nil {
				// GitHub can have it under a tag of the same version.
				id, err := c.s.NamedRelease(ctx, c.a, p.ID, in.Release)
				if err != nil {
					return nil, err
				}
				if i := slices.IndexFunc(all, func(r service.Release) bool { return r.ID == id }); i >= 0 {
					known = &all[i]
				}
			}
			if known != nil {
				in.Release = known.Name
			}
			if in.MoveOpenTo != "" && (known == nil || known.State == "planned") {
				return c.shipAndMove(ctx, p, known, in.Release, in.MoveOpenTo, service.ReleaseInput{Notes: in.Notes, ReleaseDate: in.Date}, in.releaseTasks)
			}
			out, err := c.s.PublishRelease(ctx, c.a, p.ID, service.PublishInput{Name: in.Release, Notes: in.Notes, IssueKeys: in.Add,
				ReleaseDate: in.Date, IncludeDone: in.AddDone})
			if err != nil {
				return nil, err
			}
			return c.published(ctx, out.Release, out.Published, out.Skipped)
		})
}

// shipAndMove publishes a release and moves what is open to another one. The
// service has no single step for all of it. The release itself comes last, so
// that a refusal before it leaves a planned release, and trying again works.
func (c *call) shipAndMove(ctx context.Context, p service.Project, r *service.Release, name, openTo string, change service.ReleaseInput, tasks releaseTasks) (any, error) {
	if strings.EqualFold(openTo, "none") {
		openTo = "none"
	} else {
		next, err := c.release(ctx, p.ID, openTo)
		if err != nil {
			return nil, err
		}
		if next.State != "planned" || (r != nil && next.ID == r.ID) {
			return nil, refuse("move_open_to must be another planned release")
		}
		openTo = next.ID
	}
	var id string
	if r == nil {
		change.Name = &name
		made, err := c.s.CreateRelease(ctx, c.a, p.ID, change)
		if err != nil {
			return nil, err
		}
		id = made.ID
	} else {
		id = r.ID
		if change != (service.ReleaseInput{}) {
			if _, err := c.s.UpdateRelease(ctx, c.a, id, change); err != nil {
				return nil, err
			}
		}
	}
	var skipped []string
	if len(tasks.Add) > 0 || tasks.AddDone {
		changed, err := c.s.SetReleaseIssues(ctx, c.a, id, service.ReleaseIssuesInput{Add: tasks.Add, AddDone: tasks.AddDone})
		if err != nil {
			return nil, err
		}
		skipped = changed.Skipped
	}
	out, err := c.s.ShipRelease(ctx, c.a, id, openTo)
	if err != nil {
		return nil, err
	}
	return c.published(ctx, out, true, skipped)
}
