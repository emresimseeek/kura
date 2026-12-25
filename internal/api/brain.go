package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerBrain(r *router) {
	// Agent brain (owner session for all reads/writes; project manager session for that project's reads only).
	route(r, "GET", "/agents/{id}/brain", "Get the brain of an agent", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		ProjectID string `query:"project_id" doc:"Project ID to include its project brain"`
	}) (service.BrainView, error) {
		return r.s.Brain(ctx, a, in.ID, in.ProjectID)
	})
	route(r, "GET", "/agents/{id}/brain/notes/{noteID}", "Get a brain note", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		NoteID string `path:"noteID"`
	}) (service.BrainNoteDetail, error) {
		return r.s.BrainNote(ctx, a, in.ID, in.NoteID)
	})
	route(r, "PUT", "/agents/{id}/brain/core", "Update an agent brain core", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.BrainCoreInput
	}) (service.BrainCore, error) {
		return r.s.SetBrainCore(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/agents/{id}/brain/notes", "Create a brain note", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.BrainNoteInput
	}) (service.BrainNoteDetail, error) {
		return r.s.CreateBrainNote(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/agents/{id}/brain/notes/{noteID}", "Update a brain note", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		NoteID string `path:"noteID"`
		Body   service.BrainNoteUpdateInput
	}) (service.BrainNoteDetail, error) {
		return r.s.UpdateBrainNote(ctx, a, in.ID, in.NoteID, in.Body)
	})
	action(r, "DELETE", "/agents/{id}/brain/notes/{noteID}", "Delete a brain note", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		NoteID string `path:"noteID"`
	}) error {
		return r.s.DeleteBrainNote(ctx, a, in.ID, in.NoteID)
	})
	route(r, "POST", "/agents/{id}/brain/pins", "Pin a brain core rule", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.BrainPinInput
	}) (service.BrainPin, error) {
		return r.s.PinBrainRule(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/agents/{id}/brain/pins/{pinID}", "Unpin a brain core rule", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		PinID string `path:"pinID"`
	}) error {
		return r.s.UnpinBrainRule(ctx, a, in.ID, in.PinID)
	})
	route(r, "GET", "/agents/{id}/brain/changes", "List brain changes", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.BrainChangeQuery
	}) ([]service.BrainChange, error) {
		return r.s.BrainChanges(ctx, a, in.ID, in.BrainChangeQuery)
	})
	route(r, "POST", "/agents/{id}/brain/changes/{changeID}/undo", "Undo a brain change", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		ChangeID string `path:"changeID"`
	}) (service.BrainChange, error) {
		return r.s.UndoBrainChange(ctx, a, in.ID, in.ChangeID)
	})
	route(r, "POST", "/agents/{id}/brain/changes/{changeID}/accept", "Accept a pending brain change", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		ChangeID string `path:"changeID"`
	}) (service.BrainChange, error) {
		return r.s.AcceptBrainChange(ctx, a, in.ID, in.ChangeID)
	})
	route(r, "POST", "/agents/{id}/brain/changes/{changeID}/reject", "Reject a pending brain change", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		ChangeID string `path:"changeID"`
	}) (service.BrainChange, error) {
		return r.s.RejectBrainChange(ctx, a, in.ID, in.ChangeID)
	})
	route(r, "GET", "/jobs/{id}/brain-changes", "List brain changes of a job", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.BrainChange, error) {
		return r.s.JobBrainChanges(ctx, a, in.ID)
	})

	// Wiki skills (only managers with a browser session mark, clear, or approve).
	route(r, "PUT", "/pages/{id}/skill", "Mark a wiki page as a skill", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.SkillInput
	}) (service.SkillPage, error) {
		return r.s.SetPageSkill(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/pages/{id}/skill", "Clear a wiki page skill", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.ClearPageSkill(ctx, a, in.ID)
	})
	route(r, "POST", "/pages/{id}/skill/approve", "Approve a wiki page skill", func(ctx context.Context, a service.Actor, in *IDPath) (service.SkillPage, error) {
		return r.s.ApprovePageSkill(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/skills", "List skills of a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.SkillPage, error) {
		return r.s.ProjectSkills(ctx, a, in.ID)
	})
}
