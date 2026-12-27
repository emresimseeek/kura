package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type releaseNotes struct {
	Notes string `json:"notes"`
}

func registerPlanning(r *router) {
	type sprintBody struct {
		IDPath
		Body service.SprintInput
	}
	route(r, "GET", "/projects/{id}/sprints", "List sprints", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Sprint, error) {
		return r.s.Sprints(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/sprints", "Create a sprint", func(ctx context.Context, a service.Actor, in *sprintBody) (service.Sprint, error) {
		return r.s.CreateSprint(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/sprints/{id}", "Update a sprint", func(ctx context.Context, a service.Actor, in *sprintBody) (service.Sprint, error) {
		return r.s.UpdateSprint(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/sprints/{id}", "Delete a sprint", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteSprint(ctx, a, in.ID)
	})
	route(r, "POST", "/sprints/{id}/start", "Start a sprint", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			StartDate *string `json:"start_date,omitempty"`
			EndDate   *string `json:"end_date,omitempty"`
		}
	}) (service.Sprint, error) {
		return r.s.StartSprint(ctx, a, in.ID, in.Body.StartDate, in.Body.EndDate)
	})
	route(r, "POST", "/sprints/{id}/close", "Close a sprint", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			MoveOpenTo string `json:"move_open_to,omitempty" doc:"A planned sprint, or empty for none"`
		}
	}) (service.Sprint, error) {
		return r.s.CloseSprint(ctx, a, in.ID, in.Body.MoveOpenTo)
	})

	type releaseBody struct {
		IDPath
		Body service.ReleaseInput
	}
	route(r, "GET", "/projects/{id}/releases", "List releases", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Release, error) {
		return r.s.Releases(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/releases", "Create a release", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.NewReleaseInput
	}) (service.ChangedRelease, error) {
		return r.s.CreateFilledRelease(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/releases/{id}", "Update a release", func(ctx context.Context, a service.Actor, in *releaseBody) (service.Release, error) {
		return r.s.UpdateRelease(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/releases/{id}", "Get a release", func(ctx context.Context, a service.Actor, in *IDPath) (service.Release, error) {
		return r.s.Release(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/releases/publish", "Publish a release", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.PublishInput
	}) (service.PublishedRelease, error) {
		return r.s.PublishRelease(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/releases/{id}/release", "Release a planned release", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			MoveOpenTo string `json:"move_open_to,omitempty" doc:"Another planned release, or none. Open issues stay when absent"`
		}
	}) (service.Release, error) {
		return r.s.ShipRelease(ctx, a, in.ID, in.Body.MoveOpenTo)
	})
	route(r, "POST", "/releases/{id}/tag", "Request a release tag through the GitHub App", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ReleaseTagInput
	}) (service.ReleaseTag, error) {
		return r.s.RequestReleaseTag(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/releases/{id}/tag/stop", "Stop an announced release tag", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.StopReleaseTagInput
	}) (service.ReleaseTag, error) {
		return r.s.StopReleaseTag(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/releases/{id}/tag/now", "Create an announced release tag immediately", func(ctx context.Context, a service.Actor, in *IDPath) (service.ReleaseTag, error) {
		return r.s.TagReleaseNow(ctx, a, in.ID)
	})
	route(r, "POST", "/releases/{id}/issues", "Change the issues of a release", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ReleaseIssuesInput
	}) (service.ChangedRelease, error) {
		return r.s.SetReleaseIssues(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/releases/{id}/notes", "Draft the notes of a release", func(ctx context.Context, a service.Actor, in *IDPath) (releaseNotes, error) {
		notes, err := r.s.ReleaseNotes(ctx, a, in.ID)
		return releaseNotes{notes}, err
	})
	route(r, "GET", "/releases/{id}/github-form", "Get the address of GitHub's form for a release", func(ctx context.Context, a service.Actor, in *IDPath) (service.ReleaseFormLink, error) {
		return r.s.ReleaseForm(ctx, a, in.ID)
	})
	action(r, "DELETE", "/releases/{id}", "Delete a release", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteRelease(ctx, a, in.ID)
	})

	route(r, "GET", "/sprints/{id}/burndown", "Get a burndown", func(ctx context.Context, a service.Actor, in *IDPath) (service.Burndown, error) {
		return r.s.Burndown(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/velocity", "Get the velocity", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.VelocityEntry, error) {
		return r.s.Velocity(ctx, a, in.ID)
	})

	type filterBody struct {
		IDPath
		Body service.FilterInput
	}
	route(r, "GET", "/workspaces/{id}/filters", "List saved filters", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.SavedFilter, error) {
		return r.s.Filters(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/filters", "Save a filter", func(ctx context.Context, a service.Actor, in *filterBody) (service.SavedFilter, error) {
		return r.s.CreateFilter(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/filters/{id}", "Update a saved filter", func(ctx context.Context, a service.Actor, in *filterBody) (service.SavedFilter, error) {
		return r.s.UpdateFilter(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/filters/{id}", "Delete a saved filter", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteFilter(ctx, a, in.ID)
	})
	route(r, "GET", "/workspaces/{id}/pinned-filters", "List your pinned filters", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.PinnedFilter, error) {
		return r.s.PinnedFilters(ctx, a, in.ID)
	})
	action(r, "PUT", "/filters/{id}/pin", "Pin a saved filter", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.PinInput
	}) error {
		return r.s.PinFilter(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/filters/{id}/pin", "Unpin a saved filter", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.UnpinFilter(ctx, a, in.ID)
	})
}
