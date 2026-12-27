package service

import (
	"context"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// NewProjectInput makes a project.
type NewProjectInput struct {
	ProjectInput
	CopyFrom string `json:"copy_from,omitempty" doc:"The ID of a project of the workspace whose settings the new one gets. Never with an API key"`
}

// CreateProjectFrom makes a project as CreateProject does, or with the settings of another
// one: its statuses, types, fields, standards and templates under new IDs, and its switches.
// What in says wins. Nothing connects the two after that.
func (s *Service) CreateProjectFrom(ctx context.Context, a Actor, workspaceID string, in NewProjectInput) (ProjectDetail, error) {
	if in.CopyFrom != "" {
		// The text for agents and the standards come along, which no key may write.
		if err := a.Person(); err != nil {
			return ProjectDetail{}, err
		}
	}
	return s.createProject(ctx, a, workspaceID, in.ProjectInput, in.CopyFrom)
}

// settingsOf gives p the switches of another project of its workspace, which stays locked.
func (s *Service) settingsOf(ctx context.Context, q *store.Q, a Actor, from string, p *Project) error {
	if err := lockProject(ctx, q, from); err != nil {
		return err
	}
	acc, err := s.project(ctx, q, a, from, canRead)
	if err != nil {
		return err
	}
	src := acc.Project
	if src.WorkspaceID != p.WorkspaceID {
		return errNotFound
	}
	if src.Visibility == "private" {
		p.Visibility = "private"
	}
	p.SprintsEnabled, p.AgentApproval, p.ReleaseAuto = src.SprintsEnabled, src.AgentApproval, src.ReleaseAuto
	p.AgentQuietMinutes, p.AgentTakeBack, p.AgentText = src.AgentQuietMinutes, src.AgentTakeBack, src.AgentText
	p.AgentsRun, p.AgentsRights, p.AgentsBuild, p.AgentsBrowser, p.AgentsCoauthor, p.AgentsInternet, p.AgentsFound, p.AgentsNewIssues, p.AgentsMerge, p.AgentsFollow, p.AgentsStack, p.AgentsCIAttempts, p.AgentsAtOnce, p.AgentsAnswer, p.AgentsSide, p.AgentsPlans = src.AgentsRun, src.AgentsRights, src.AgentsBuild, src.AgentsBrowser, src.AgentsCoauthor, src.AgentsInternet, src.AgentsFound, src.AgentsNewIssues, src.AgentsMerge, src.AgentsFollow, src.AgentsStack, src.AgentsCIAttempts, src.AgentsAtOnce, src.AgentsAnswer, src.AgentsSide, src.AgentsPlans
	p.BuildMinutes, p.BuildSetup = src.BuildMinutes, src.BuildSetup
	p.BuildNetList, p.BuildNetHostsRaw = src.BuildNetList, src.BuildNetHostsRaw
	p.AgentsMonthTokens, p.AgentsReviewRounds, p.AgentsLeadWatch = src.AgentsMonthTokens, src.AgentsReviewRounds, src.AgentsLeadWatch
	p.AgentsRelease, p.AgentsReleaseMinutes = src.AgentsRelease, src.AgentsReleaseMinutes
	p.ParentDone, p.ArchiveAfterDays, p.SprintsAuto = src.ParentDone, src.ArchiveAfterDays, src.SprintsAuto
	p.Standards, p.Dates = src.Standards, src.Dates
	if p.Dates == "on" {
		p.DatesSince = &p.CreatedAt
	}
	return nil
}

// newIDs are those of a copy by the ones of the original.
type newIDs map[string]string

func (ids newIDs) add(old string) string {
	ids[old] = store.NewID()
	return ids[old]
}

// of returns the new ID, or the old one of what was not copied.
func (ids newIDs) of(old string) string { return firstNonEmpty(ids[old], old) }

// copyParts gives a new project what belongs to another one and is no work: everything that
// points at a part of the old one points at that of the new one.
func (s *Service) copyParts(ctx context.Context, q *store.Q, a Actor, from string, p Project) error {
	ids := newIDs{}
	var statuses []Status
	if err := q.Select(ctx, &statuses, `SELECT `+statusColumns+` FROM statuses WHERE project_id = ?`, from); err != nil {
		return err
	}
	for _, st := range statuses {
		if err := q.Insert(ctx, "statuses", statusColumns, ids.add(st.ID), p.ID, st.Name, st.Slug, st.Category, st.Color, st.Icon, st.WaitsForPerson, st.Rank); err != nil {
			return err
		}
	}
	var transitions []Transition
	if err := q.Select(ctx, &transitions, `SELECT * FROM status_transitions WHERE project_id = ? ORDER BY id`, from); err != nil {
		return err
	}
	for _, t := range transitions {
		if err := q.Insert(ctx, "status_transitions", "id, project_id, from_status_id, to_status_id, min_role",
			store.NewID(), p.ID, optional(ids.of(deref(t.FromStatusID))), ids.of(t.ToStatusID), t.MinRole); err != nil {
			return err
		}
	}
	var types []IssueType
	if err := q.Select(ctx, &types, `SELECT `+typeColumns+` FROM issue_types WHERE project_id = ?`, from); err != nil {
		return err
	}
	for _, t := range types {
		if t.PlanFirstAt != nil {
			t.PlanFirstAt = &p.CreatedAt
		}
		if err := q.Insert(ctx, "issue_types", typeColumns, ids.add(t.ID), p.ID, t.Name, t.Icon, t.Level, t.PlanFirstAt, t.Rank); err != nil {
			return err
		}
	}
	fields, err := projectFields(ctx, q, from)
	if err != nil {
		return err
	}
	for _, f := range fields {
		if err := s.checkDefaultUser(ctx, q, p, f); err != nil {
			if status, _, _ := StatusOf(err); status >= 500 {
				return err
			}
			// Somebody who does not see the new project.
			f.DefaultRaw = nil
		}
		if err := q.Insert(ctx, "custom_fields", fieldColumns, ids.add(f.ID), p.ID, f.Name, f.Type, f.OptionsRaw, f.HiddenRaw, f.DefaultRaw, f.Required, f.Rank); err != nil {
			return err
		}
	}
	if err := s.copyStandards(ctx, q, a, from, p, ids); err != nil {
		return err
	}
	if err := s.copyPageTemplates(ctx, q, a, from, p); err != nil {
		return err
	}
	return copyIssueTemplates(ctx, q, a, from, p, ids)
}

func (s *Service) copyStandards(ctx context.Context, q *store.Q, a Actor, from string, p Project, ids newIDs) error {
	var rows []standardRow
	if err := q.Select(ctx, &rows, `SELECT st.* FROM issue_standards st JOIN issue_types t ON t.id = st.type_id WHERE t.project_id = ? ORDER BY st.id`, from); err != nil {
		return err
	}
	for _, r := range rows {
		r.ID, r.TypeID = store.NewID(), new(ids.of(*r.TypeID))
		if r.AsksFrom != nil {
			r.AsksFrom = &p.CreatedAt
		}
		names := orEmpty(fromJSON[[]string](r.FieldsRaw))
		for i, name := range names {
			if id, own := strings.CutPrefix(name, fieldPrefix); own {
				names[i] = fieldPrefix + ids.of(id)
			}
		}
		r.FieldsRaw, r.CreatedAt, r.UpdatedAt = toJSON(names), p.CreatedAt, p.CreatedAt
		var err error
		if r.Body, err = s.ownCopies(ctx, q, a, p.WorkspaceID, "standard_id", r.ID, r.Body); err != nil {
			return err
		}
		if err := insertStandard(ctx, q, r); err != nil {
			return err
		}
		if err := s.claimFor(ctx, q, a, p.WorkspaceID, "standard_id", r.ID, r.Body); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) copyPageTemplates(ctx context.Context, q *store.Q, a Actor, from string, p Project) error {
	var rows []Template
	if err := q.Select(ctx, &rows, `SELECT `+templateColumns+` FROM page_templates WHERE project_id = ? ORDER BY rank, id`, from); err != nil {
		return err
	}
	for _, t := range rows {
		t.ID, t.ProjectID = store.NewID(), &p.ID
		if err := s.templateFiles(ctx, q, a, &t); err != nil {
			return err
		}
		rank, err := nextRank(ctx, q, "page_templates", "workspace_id = ?", p.WorkspaceID)
		if err != nil {
			return err
		}
		if err := q.Insert(ctx, "page_templates", templateColumns+", rank, created_by, created_at, updated_at",
			t.ID, t.WorkspaceID, t.ProjectID, t.Name, t.Icon, t.Body, t.SectionsRaw, rank, optional(a.UserID), p.CreatedAt, p.CreatedAt); err != nil {
			return err
		}
		if err := s.claimFor(ctx, q, a, p.WorkspaceID, "template_id", t.ID, t.Body); err != nil {
			return err
		}
	}
	return nil
}

func copyIssueTemplates(ctx context.Context, q *store.Q, a Actor, from string, p Project, ids newIDs) error {
	var rows []templateRow
	if err := q.Select(ctx, &rows, `SELECT * FROM issue_templates WHERE project_id = ?`, from); err != nil {
		return err
	}
	point := func(t *templateIssue) {
		t.Type.ID = ids.of(t.Type.ID)
		for i := range t.Fields {
			t.Fields[i].ID = ids.of(t.Fields[i].ID)
		}
	}
	for _, r := range rows {
		top, children := fromJSON[templateIssue](r.FieldsRaw), r.children()
		point(&top)
		for i := range children {
			point(&children[i])
		}
		r.ID, r.ProjectID, r.FieldsRaw, r.ChildrenRaw = store.NewID(), p.ID, toJSON(top), toJSON(orEmpty(children))
		r.CreatedBy, r.CreatedAt, r.UpdatedAt = optional(a.UserID), p.CreatedAt, p.CreatedAt
		if err := insertIssueTemplate(ctx, q, r); err != nil {
			return err
		}
	}
	return nil
}
