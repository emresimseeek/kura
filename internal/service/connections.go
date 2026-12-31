package service

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// ConnectionKey is the safe metadata of a connection key returned to its owner.
type ConnectionKey struct {
	ID             string      `json:"id"`
	Kind           string      `json:"kind" enum:"key,browser"`
	Name           string      `json:"name" doc:"The computer or label of the key"`
	Prefix         string      `json:"prefix"`
	Scopes         []string    `json:"scopes" enum:"read,write,delete"`
	Limited        bool        `json:"limited"`
	ProjectIDs     []string    `json:"project_ids"`
	OwnNames       bool        `json:"own_names"`
	LastUsedAt     *int64      `json:"last_used_at"`
	LastUsedVia    *string     `json:"last_used_via"`
	LastUsedClient string      `json:"last_used_client"`
	LastCall       *APIKeyCall `json:"last_call"`
	ExpiresAt      *int64      `json:"expires_at"`
	CreatedAt      int64       `json:"created_at"`
}

// Connection is one row of GET /workspaces/{id}/connections.
type Connection struct {
	AgentID       string         `json:"agent_id"`
	AgentName     string         `json:"agent_name"`
	Program       *string        `json:"program"`
	AgentType     string         `json:"agent_type" enum:"runner,program"`
	OwnerID       string         `json:"owner_id"`
	OwnerName     string         `json:"owner_name"`
	Own           bool           `json:"own"`
	OfRunnerAgent bool           `json:"of_runner_agent"`
	LastUsedAt    *int64         `json:"last_used_at"`
	Key           *ConnectionKey `json:"key" doc:"Only for the caller's own agents; null for others"`
}

// WorkspaceConnections returns the caller's own connected programs (one entry per valid key,
// or one entry with key=null when an own program agent has no key yet), visible legacy keys of
// the caller's runner agents marked with of_runner_agent=true, and—for workspace managers—other
// members' connected programs without any key details.
func (s *Service) WorkspaceConnections(ctx context.Context, a Actor, workspaceID string) ([]Connection, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	me, err := s.membership(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	type agentRow struct {
		ID        string  `db:"id"`
		Name      string  `db:"name"`
		Program   *string `db:"program"`
		AgentType string  `db:"agent_type"`
		OwnerID   string  `db:"owner_id"`
		OwnerName string  `db:"owner_name"`
	}
	var ownAgents []agentRow
	if err := q.Select(ctx, &ownAgents, `SELECT u.id, u.name, u.program, COALESCE(u.agent_type, 'program') AS agent_type,
			COALESCE(u.owner_id, '') AS owner_id, COALESCE(o.name, '') AS owner_name
		FROM users u
		JOIN workspace_members wm ON wm.user_id = u.id
		LEFT JOIN users o ON o.id = u.owner_id
		WHERE wm.workspace_id = ? AND u.kind = 'agent' AND u.program_of IS NULL AND u.owner_id = ?`,
		workspaceID, a.UserID); err != nil {
		return nil, err
	}
	where := `user_id IN (SELECT u.id FROM users u JOIN workspace_members wm ON wm.user_id = u.id
		WHERE wm.workspace_id = ? AND u.kind = 'agent' AND u.program_of IS NULL AND u.owner_id = ?)` + notRevoked
	args := []any{workspaceID, a.UserID}
	keys, err := selectKeys(ctx, q, where, args...)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		if err := lastCalls(ctx, q, a, keys, where, args); err != nil {
			return nil, err
		}
	}
	keysByAgent := map[string][]APIKey{}
	for _, k := range keys {
		keysByAgent[k.UserID] = append(keysByAgent[k.UserID], k)
	}
	out := []Connection{}
	ownProgramSort := func(ag agentRow) string {
		return strings.ToLower(cmp.Or(deref(ag.Program), ag.Name))
	}
	slices.SortFunc(ownAgents, func(x, y agentRow) int {
		if x.AgentType != y.AgentType {
			if x.AgentType == agentProgram {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(ownProgramSort(x), ownProgramSort(y)); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	for _, ag := range ownAgents {
		agKeys := keysByAgent[ag.ID]
		slices.SortFunc(agKeys, func(x, y APIKey) int {
			if c := cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
				return c
			}
			return cmp.Compare(x.ID, y.ID)
		})
		if ag.AgentType == agentRunner {
			for _, k := range agKeys {
				out = append(out, Connection{
					AgentID:       ag.ID,
					AgentName:     ag.Name,
					Program:       ag.Program,
					AgentType:     agentRunner,
					OwnerID:       ag.OwnerID,
					OwnerName:     ag.OwnerName,
					Own:           true,
					OfRunnerAgent: true,
					LastUsedAt:    k.LastUsedAt,
					Key:           toConnectionKey(k),
				})
			}
			continue
		}
		if len(agKeys) == 0 {
			out = append(out, Connection{
				AgentID:   ag.ID,
				AgentName: ag.Name,
				Program:   ag.Program,
				AgentType: agentProgram,
				OwnerID:   ag.OwnerID,
				OwnerName: ag.OwnerName,
				Own:       true,
			})
			continue
		}
		for _, k := range agKeys {
			out = append(out, Connection{
				AgentID:    ag.ID,
				AgentName:  ag.Name,
				Program:    ag.Program,
				AgentType:  agentProgram,
				OwnerID:    ag.OwnerID,
				OwnerName:  ag.OwnerName,
				Own:        true,
				LastUsedAt: k.LastUsedAt,
				Key:        toConnectionKey(k),
			})
		}
	}
	if workspaceLevel(me.Role) >= canManage {
		var others []struct {
			agentRow
			LastUsedAt *int64 `db:"last_used_at"`
		}
		if err := q.Select(ctx, &others, `SELECT u.id, u.name, u.program, COALESCE(u.agent_type, 'program') AS agent_type,
				COALESCE(u.owner_id, '') AS owner_id, COALESCE(o.name, '') AS owner_name,
				(SELECT MAX(k.last_used_at) FROM api_keys k WHERE k.user_id = u.id AND NOT k.hidden AND k.revoked_at IS NULL) AS last_used_at
			FROM users u
			JOIN workspace_members wm ON wm.user_id = u.id
			LEFT JOIN users o ON o.id = u.owner_id
			WHERE wm.workspace_id = ? AND u.kind = 'agent' AND u.program_of IS NULL AND u.agent_type = 'program' AND u.owner_id <> ?
			ORDER BY LOWER(COALESCE(o.name, '')), LOWER(COALESCE(u.program, u.name)), LOWER(u.name), u.id`,
			workspaceID, a.UserID); err != nil {
			return nil, err
		}
		for _, ag := range others {
			out = append(out, Connection{
				AgentID:    ag.ID,
				AgentName:  ag.Name,
				Program:    ag.Program,
				AgentType:  agentProgram,
				OwnerID:    ag.OwnerID,
				OwnerName:  ag.OwnerName,
				Own:        false,
				LastUsedAt: ag.LastUsedAt,
				Key:        nil,
			})
		}
	}
	return out, nil
}

func toConnectionKey(k APIKey) *ConnectionKey {
	return &ConnectionKey{
		ID:             k.ID,
		Kind:           k.Kind,
		Name:           k.Name,
		Prefix:         k.Prefix,
		Scopes:         k.Scopes,
		Limited:        k.Limited,
		ProjectIDs:     k.ProjectIDs,
		OwnNames:       k.OwnNames,
		LastUsedAt:     k.LastUsedAt,
		LastUsedVia:    k.LastUsedVia,
		LastUsedClient: k.LastUsedClient,
		LastCall:       k.LastCall,
		ExpiresAt:      k.ExpiresAt,
		CreatedAt:      k.CreatedAt,
	}
}

// WorkspaceAgentProject is a project where a runner agent holds a team place.
type WorkspaceAgentProject struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// WorkspaceAgentNow summarizes what a runner agent is doing right now.
type WorkspaceAgentNow struct {
	Kind       string  `json:"kind" enum:"working,waiting,ready,away,paused,disabled,no_runner"`
	JobID      *string `json:"job_id,omitempty"`
	IssueID    *string `json:"issue_id,omitempty"`
	IssueKey   string  `json:"issue_key,omitempty"`
	ProjectID  *string `json:"project_id,omitempty"`
	ProjectKey string  `json:"project_key,omitempty"`
}

// WorkspaceAgent is one row of GET /workspaces/{id}/agents.
type WorkspaceAgent struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	OwnerID         string                  `json:"owner_id"`
	OwnerName       string                  `json:"owner_name"`
	Own             bool                    `json:"own"`
	AvatarFileID    *string                 `json:"avatar_file_id"`
	Role            string                  `json:"role" enum:"member,viewer"`
	PausedAt        *int64                  `json:"paused_at"`
	DisabledAt      *int64                  `json:"disabled_at"`
	Program         *string                 `json:"program"`
	Model           string                  `json:"model"`
	FallbackProgram string                  `json:"fallback_program"`
	FallbackModel   string                  `json:"fallback_model"`
	RunnerID        *string                 `json:"runner_id"`
	RunnerName      string                  `json:"runner_name"`
	RunnerOnline    bool                    `json:"runner_online"`
	Projects        []WorkspaceAgentProject `json:"projects"`
	Now             WorkspaceAgentNow       `json:"now"`
}

// WorkspaceAgents returns runner agents in a workspace for table A1. For other people's agents,
// runner names, runner online status, fallback settings, and talk jobs are withheld.
func (s *Service) WorkspaceAgents(ctx context.Context, a Actor, workspaceID string) ([]WorkspaceAgent, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	me, err := s.membership(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID              string  `db:"id"`
		Name            string  `db:"name"`
		OwnerID         string  `db:"owner_id"`
		OwnerName       string  `db:"owner_name"`
		AvatarFileID    *string `db:"avatar_file_id"`
		Role            string  `db:"role"`
		PausedAt        *int64  `db:"paused_at"`
		DisabledAt      *int64  `db:"disabled_at"`
		UserProgram     *string `db:"user_program"`
		HasSetup        bool    `db:"has_setup"`
		SetupProgram    string  `db:"setup_program"`
		SetupModel      string  `db:"setup_model"`
		FallbackProgram string  `db:"fallback_program"`
		FallbackModel   string  `db:"fallback_model"`
		SetupEnabled    bool    `db:"setup_enabled"`
		RunnerID        *string `db:"runner_id"`
		RunnerName      string  `db:"runner_name"`
		RunnerPausedAt  *int64  `db:"runner_paused_at"`
		RunnerSeenAt    *int64  `db:"runner_seen_at"`
	}
	if err := q.Select(ctx, &rows, `SELECT u.id, u.name, COALESCE(u.owner_id, '') AS owner_id, COALESCE(o.name, '') AS owner_name,
			u.avatar_file_id, wm.role, u.agent_paused_at AS paused_at, u.disabled_at, u.program AS user_program,
			CASE WHEN s.agent_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_setup,
			COALESCE(s.program, '') AS setup_program,
			COALESCE(s.model, '') AS setup_model,
			COALESCE(s.fallback_program, '') AS fallback_program,
			COALESCE(s.fallback_model, '') AS fallback_model,
			COALESCE(s.enabled, FALSE) AS setup_enabled,
			s.runner_id,
			COALESCE(r.name, '') AS runner_name,
			r.paused_at AS runner_paused_at,
			r.last_seen_at AS runner_seen_at
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		LEFT JOIN users o ON o.id = u.owner_id
		LEFT JOIN agent_setups s ON s.agent_id = u.id
		LEFT JOIN runners r ON r.id = s.runner_id
		WHERE wm.workspace_id = ? AND u.kind = 'agent' AND u.program_of IS NULL AND u.agent_type = 'runner'`, workspaceID); err != nil {
		return nil, err
	}
	if me.Limited {
		known, err := s.colleagues(ctx, q, a, workspaceID)
		if err != nil {
			return nil, err
		}
		rows = slices.DeleteFunc(rows, func(r struct {
			ID              string  `db:"id"`
			Name            string  `db:"name"`
			OwnerID         string  `db:"owner_id"`
			OwnerName       string  `db:"owner_name"`
			AvatarFileID    *string `db:"avatar_file_id"`
			Role            string  `db:"role"`
			PausedAt        *int64  `db:"paused_at"`
			DisabledAt      *int64  `db:"disabled_at"`
			UserProgram     *string `db:"user_program"`
			HasSetup        bool    `db:"has_setup"`
			SetupProgram    string  `db:"setup_program"`
			SetupModel      string  `db:"setup_model"`
			FallbackProgram string  `db:"fallback_program"`
			FallbackModel   string  `db:"fallback_model"`
			SetupEnabled    bool    `db:"setup_enabled"`
			RunnerID        *string `db:"runner_id"`
			RunnerName      string  `db:"runner_name"`
			RunnerPausedAt  *int64  `db:"runner_paused_at"`
			RunnerSeenAt    *int64  `db:"runner_seen_at"`
		}) bool {
			return !known[r.ID]
		})
	}
	if len(rows) == 0 {
		return []WorkspaceAgent{}, nil
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	visibleSet := make(map[string]bool, len(visible))
	for _, pid := range visible {
		visibleSet[pid] = true
	}
	var projRows []struct {
		AgentID string `db:"agent_id"`
		ID      string `db:"id"`
		Key     string `db:"key"`
		Name    string `db:"name"`
		Rank    string `db:"rank"`
	}
	if err := q.Select(ctx, &projRows, `SELECT DISTINCT n.agent_id, p.id, p.key, p.name, p.rank
		FROM team_nodes n
		JOIN projects p ON p.id = n.project_id
		WHERE p.workspace_id = ?
		ORDER BY p.rank, p.id`, workspaceID); err != nil {
		return nil, err
	}
	projectsByAgent := map[string][]WorkspaceAgentProject{}
	for _, pr := range projRows {
		if !visibleSet[pr.ID] {
			continue
		}
		projectsByAgent[pr.AgentID] = append(projectsByAgent[pr.AgentID], WorkspaceAgentProject{
			ID: pr.ID, Key: pr.Key, Name: pr.Name,
		})
	}
	var activeJobs []struct {
		ID         string  `db:"id"`
		AgentID    string  `db:"agent_id"`
		State      string  `db:"state"`
		IssueID    *string `db:"issue_id"`
		ProjectID  string  `db:"project_id"`
		ProjectKey string  `db:"project_key"`
		IssueKey   string  `db:"issue_key"`
	}
	if err := q.Select(ctx, &activeJobs, `SELECT j.id, j.agent_id, j.state, j.issue_id, j.project_id, p.key AS project_key,
			CASE WHEN i.id IS NOT NULL THEN p.key || '-' || i.number ELSE '' END AS issue_key
		FROM agent_jobs j
		JOIN projects p ON p.id = j.project_id
		LEFT JOIN issues i ON i.id = j.issue_id
		WHERE p.workspace_id = ? AND j.agent_id IS NOT NULL AND j.state IN ('running', 'waiting')
		ORDER BY CASE j.state WHEN 'running' THEN 0 ELSE 1 END, j.id DESC`, workspaceID); err != nil {
		return nil, err
	}
	jobByAgent := map[string]WorkspaceAgentNow{}
	isPerson := a.Kind == "human" && a.KeyID == ""
	ownerByAgent := make(map[string]string, len(rows))
	for _, r := range rows {
		ownerByAgent[r.ID] = r.OwnerID
	}
	for i := range activeJobs {
		j := activeJobs[i]
		if _, exists := jobByAgent[j.AgentID]; exists {
			continue
		}
		own := isPerson && ownerByAgent[j.AgentID] == a.UserID
		if !own && (j.IssueID == nil || !visibleSet[j.ProjectID]) {
			continue
		}
		kind := "working"
		if j.State == "waiting" {
			kind = "waiting"
		}
		pid := j.ProjectID
		jobByAgent[j.AgentID] = WorkspaceAgentNow{
			Kind:       kind,
			JobID:      &activeJobs[i].ID,
			IssueID:    activeJobs[i].IssueID,
			IssueKey:   j.IssueKey,
			ProjectID:  &pid,
			ProjectKey: j.ProjectKey,
		}
	}
	nowMs := s.clock().UnixMilli()
	out := make([]WorkspaceAgent, 0, len(rows))
	for _, r := range rows {
		own := isPerson && r.OwnerID == a.UserID
		program := r.UserProgram
		if r.SetupProgram != "" {
			p := r.SetupProgram
			program = &p
		}
		online := own && r.RunnerID != nil && r.RunnerPausedAt == nil && r.RunnerSeenAt != nil && nowMs-*r.RunnerSeenAt <= runnerOnlineWindow.Milliseconds()
		var now WorkspaceAgentNow
		switch {
		case r.DisabledAt != nil:
			now = WorkspaceAgentNow{Kind: "disabled"}
		case r.PausedAt != nil:
			now = WorkspaceAgentNow{Kind: "paused"}
		case jobByAgent[r.ID].Kind != "":
			now = jobByAgent[r.ID]
		case !r.HasSetup || r.RunnerID == nil || !r.SetupEnabled:
			now = WorkspaceAgentNow{Kind: "no_runner"}
		case own && !online:
			now = WorkspaceAgentNow{Kind: "away"}
		default:
			now = WorkspaceAgentNow{Kind: "ready"}
		}
		item := WorkspaceAgent{
			ID:           r.ID,
			Name:         r.Name,
			OwnerID:      r.OwnerID,
			OwnerName:    r.OwnerName,
			Own:          own,
			AvatarFileID: r.AvatarFileID,
			Role:         r.Role,
			PausedAt:     r.PausedAt,
			DisabledAt:   r.DisabledAt,
			Program:      program,
			Model:        r.SetupModel,
			Projects:     orEmpty(projectsByAgent[r.ID]),
			Now:          now,
		}
		if own {
			item.FallbackProgram = r.FallbackProgram
			item.FallbackModel = r.FallbackModel
			item.RunnerID = r.RunnerID
			item.RunnerName = r.RunnerName
			item.RunnerOnline = online
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(x, y WorkspaceAgent) int {
		if x.Own != y.Own {
			if x.Own {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(strings.ToLower(x.OwnerName), strings.ToLower(y.OwnerName)); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	return out, nil
}
