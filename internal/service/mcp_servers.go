package service

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	// Context7 remote MCP endpoint and Bearer authentication verified against Context7 docs:
	// https://mcp.context7.com/mcp with "Authorization: Bearer <API_KEY>".
	builtinContext7    = "context7"
	context7MCPName    = "context7"
	context7MCPURL     = "https://mcp.context7.com/mcp"
	maxAgentMCPServers = 10
	maxMCPServerURLLen = 500
	maxMCPServerKeyLen = 2000
	mcpSealPrefix      = "mcp-server:"
)

var mcpServerNameRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// AgentMCPServer is an external documentation MCP server configured by a person
// for all agents they own. Keys are never returned.
type AgentMCPServer struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	URL       string  `json:"url"`
	HasKey    bool    `json:"has_key"`
	Enabled   bool    `json:"enabled"`
	Builtin   *string `json:"builtin"`
	CreatedAt int64   `json:"created_at"`
	UpdatedAt int64   `json:"updated_at"`
}

// AgentMCPServerInput creates a custom HTTP MCP server for the signed-in person.
type AgentMCPServerInput struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Key     string `json:"key,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// AgentMCPServerPatch updates a custom or built-in MCP server.
// Changing URL clears the stored key unless Key is supplied in the same request.
// Passing Key "" removes the stored key.
type AgentMCPServerPatch struct {
	Name    *string `json:"name,omitempty"`
	URL     *string `json:"url,omitempty"`
	Key     *string `json:"key,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// RunnerMCPServer carries one enabled external MCP server to the owner's runner.
type RunnerMCPServer struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Key  string `json:"key,omitempty"`
}

type agentMCPServerRow struct {
	ID        string  `db:"id"`
	OwnerID   string  `db:"owner_id"`
	Name      string  `db:"name"`
	URL       string  `db:"url"`
	KeySealed string  `db:"key_sealed"`
	Enabled   bool    `db:"enabled"`
	Builtin   *string `db:"builtin"`
	CreatedAt int64   `db:"created_at"`
	UpdatedAt int64   `db:"updated_at"`
}

func (r agentMCPServerRow) public() AgentMCPServer {
	return AgentMCPServer{
		ID:        r.ID,
		Name:      r.Name,
		URL:       r.URL,
		HasKey:    r.KeySealed != "",
		Enabled:   r.Enabled,
		Builtin:   r.Builtin,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func defaultContext7Server() AgentMCPServer {
	b := builtinContext7
	return AgentMCPServer{
		ID:      builtinContext7,
		Name:    context7MCPName,
		URL:     context7MCPURL,
		HasKey:  false,
		Enabled: true,
		Builtin: &b,
	}
}

func checkMCPServerName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if !mcpServerNameRe.MatchString(name) {
		return "", invalid("Server name must be 1 to 32 lowercase letters, digits, or hyphens")
	}
	if name == "kura" {
		return "", invalid("Server name cannot be kura")
	}
	return name, nil
}

func checkMCPServerURL(raw string) (string, error) {
	target := strings.TrimSpace(raw)
	if target == "" {
		return "", invalid("Server URL is required")
	}
	if len(target) > maxMCPServerURLLen {
		return "", invalid("Server URL is too long")
	}
	u, err := url.Parse(target)
	if err != nil {
		return "", invalid("Invalid server URL")
	}
	if u.Scheme != "https" {
		return "", invalid("Server URL must use https")
	}
	// Never allow private or local addresses for remote MCP servers.
	if err := webhook.CheckURL(target, false); err != nil {
		return "", invalid(err.Error())
	}
	return target, nil
}

func checkMCPServerKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if len(key) > maxMCPServerKeyLen {
		return "", invalid("Server key is too long")
	}
	for _, r := range key {
		if unicode.IsControl(r) {
			return "", invalid("Server key must not contain control characters")
		}
	}
	return key, nil
}

func (s *Service) sealMCPKey(id, key string) string {
	if key == "" {
		return ""
	}
	return s.seal(mcpSealPrefix+id, key)
}

func (s *Service) unsealMCPKey(id, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	return s.unseal(mcpSealPrefix+id, sealed)
}

// MCPServers lists the signed-in person's configured external MCP servers,
// synthesizing the built-in Context7 entry when no override row exists.
func (s *Service) MCPServers(ctx context.Context, a Actor) ([]AgentMCPServer, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	var rows []agentMCPServerRow
	if err := s.DB.Q().Select(ctx, &rows, `SELECT * FROM agent_mcp_servers WHERE owner_id = ? ORDER BY CASE WHEN builtin IS NOT NULL THEN 0 ELSE 1 END, name, id`, a.UserID); err != nil {
		return nil, err
	}
	hasContext7 := false
	out := make([]AgentMCPServer, 0, len(rows)+1)
	for _, r := range rows {
		if deref(r.Builtin) == builtinContext7 {
			hasContext7 = true
		}
		out = append(out, r.public())
	}
	if !hasContext7 {
		out = append([]AgentMCPServer{defaultContext7Server()}, out...)
	}
	return out, nil
}

// CreateMCPServer adds a custom HTTPS MCP server for the signed-in person.
func (s *Service) CreateMCPServer(ctx context.Context, a Actor, in AgentMCPServerInput) (AgentMCPServer, error) {
	if err := a.Person(); err != nil {
		return AgentMCPServer{}, err
	}
	name, err := checkMCPServerName(in.Name)
	if err != nil {
		return AgentMCPServer{}, err
	}
	if name == context7MCPName {
		return AgentMCPServer{}, fail(409, "exists", "context7 is built in; update it instead")
	}
	target, err := checkMCPServerURL(in.URL)
	if err != nil {
		return AgentMCPServer{}, err
	}
	key, err := checkMCPServerKey(in.Key)
	if err != nil {
		return AgentMCPServer{}, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.clock().UnixMilli()
	row := agentMCPServerRow{
		ID:        store.NewID(),
		OwnerID:   a.UserID,
		Name:      name,
		URL:       target,
		Enabled:   enabled,
		CreatedAt: now,
		UpdatedAt: now,
	}
	row.KeySealed = s.sealMCPKey(row.ID, key)

	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		var rows []struct {
			Name    string  `db:"name"`
			Builtin *string `db:"builtin"`
		}
		if err := q.Select(ctx, &rows, `SELECT name, builtin FROM agent_mcp_servers WHERE owner_id = ?`, a.UserID); err != nil {
			return err
		}
		hasContext7 := false
		for _, r := range rows {
			if r.Name == name {
				return fail(409, "exists", "A server with this name already exists")
			}
			if deref(r.Builtin) == builtinContext7 {
				hasContext7 = true
			}
		}
		total := len(rows)
		if !hasContext7 {
			// The implicit built-in Context7 entry counts toward the per-person limit of 10.
			total++
		}
		if total >= maxAgentMCPServers {
			return fail(409, "limit_reached", "You can configure at most 10 MCP servers")
		}
		return q.Insert(ctx, "agent_mcp_servers",
			"id, owner_id, name, url, key_sealed, enabled, builtin, created_at, updated_at",
			row.ID, row.OwnerID, row.Name, row.URL, row.KeySealed, row.Enabled, nil, row.CreatedAt, row.UpdatedAt)
	})
	if err != nil {
		return AgentMCPServer{}, orConflict(err, "A server with this name already exists")
	}
	return row.public(), nil
}

// UpdateMCPServer updates an owned MCP server. Passing id "context7" updates (creating
// if needed) the built-in Context7 override row for the caller.
func (s *Service) UpdateMCPServer(ctx context.Context, a Actor, id string, in AgentMCPServerPatch) (AgentMCPServer, error) {
	if err := a.Person(); err != nil {
		return AgentMCPServer{}, err
	}
	var out AgentMCPServer
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		var row agentMCPServerRow
		var err error
		if id == builtinContext7 {
			err = q.Get(ctx, &row, `SELECT * FROM agent_mcp_servers WHERE owner_id = ? AND builtin = ?`, a.UserID, builtinContext7)
			if store.NotFound(err) {
				if in.Name != nil && strings.TrimSpace(*in.Name) != context7MCPName {
					return invalid("Built-in server name cannot be changed")
				}
				if in.URL != nil && strings.TrimSpace(*in.URL) != context7MCPURL {
					return invalid("Built-in server URL cannot be changed")
				}
				enabled := true
				if in.Enabled != nil {
					enabled = *in.Enabled
				}
				key := ""
				if in.Key != nil {
					if key, err = checkMCPServerKey(*in.Key); err != nil {
						return err
					}
				}
				if enabled && key == "" {
					out = defaultContext7Server()
					return nil
				}
				now := s.clock().UnixMilli()
				b := builtinContext7
				row = agentMCPServerRow{
					ID:        store.NewID(),
					OwnerID:   a.UserID,
					Name:      context7MCPName,
					URL:       context7MCPURL,
					Enabled:   enabled,
					Builtin:   &b,
					CreatedAt: now,
					UpdatedAt: now,
				}
				row.KeySealed = s.sealMCPKey(row.ID, key)
				if err := q.Insert(ctx, "agent_mcp_servers",
					"id, owner_id, name, url, key_sealed, enabled, builtin, created_at, updated_at",
					row.ID, row.OwnerID, row.Name, row.URL, row.KeySealed, row.Enabled, row.Builtin, row.CreatedAt, row.UpdatedAt); err != nil {
					return orConflict(err, "A server with this name already exists")
				}
				out = row.public()
				return nil
			}
			if err != nil {
				return err
			}
		} else {
			err = q.Get(ctx, &row, `SELECT * FROM agent_mcp_servers WHERE id = ? AND owner_id = ?`, id, a.UserID)
			if store.NotFound(err) {
				return errNotFound
			}
			if err != nil {
				return err
			}
		}

		isBuiltin := deref(row.Builtin) != ""
		if in.Name != nil {
			name, err := checkMCPServerName(*in.Name)
			if err != nil {
				return err
			}
			if isBuiltin && name != row.Name {
				return invalid("Built-in server name cannot be changed")
			}
			if !isBuiltin && name == context7MCPName {
				return fail(409, "exists", "context7 is built in; update it instead")
			}
			row.Name = name
		}
		urlChanged := false
		if in.URL != nil {
			target, err := checkMCPServerURL(*in.URL)
			if err != nil {
				return err
			}
			if isBuiltin && target != row.URL {
				return invalid("Built-in server URL cannot be changed")
			}
			urlChanged = target != row.URL
			row.URL = target
		}
		if in.Enabled != nil {
			row.Enabled = *in.Enabled
		}
		if in.Key != nil {
			key, err := checkMCPServerKey(*in.Key)
			if err != nil {
				return err
			}
			row.KeySealed = s.sealMCPKey(row.ID, key)
		} else if urlChanged {
			// Drop the previous key when the host/address changes so it cannot be sent to another server.
			row.KeySealed = ""
		}
		row.UpdatedAt = s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE agent_mcp_servers SET name = ?, url = ?, key_sealed = ?, enabled = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			row.Name, row.URL, row.KeySealed, row.Enabled, row.UpdatedAt, row.ID, a.UserID); err != nil {
			return orConflict(err, "A server with this name already exists")
		}
		out = row.public()
		return nil
	})
	return out, err
}

// DeleteMCPServer removes a custom MCP server owned by the caller.
func (s *Service) DeleteMCPServer(ctx context.Context, a Actor, id string) error {
	if err := a.Person(); err != nil {
		return err
	}
	if id == builtinContext7 {
		return fail(409, "builtin", "Built-in servers cannot be deleted; turn it off instead")
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var row agentMCPServerRow
		err := q.Get(ctx, &row, `SELECT * FROM agent_mcp_servers WHERE id = ? AND owner_id = ?`, id, a.UserID)
		if store.NotFound(err) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if deref(row.Builtin) != "" {
			return fail(409, "builtin", "Built-in servers cannot be deleted; turn it off instead")
		}
		return q.Exec(ctx, `DELETE FROM agent_mcp_servers WHERE id = ? AND owner_id = ?`, id, a.UserID)
	})
}

// handoffMCPServers loads the enabled external MCP servers for ownerID, decrypting keys
// for delivery to that owner's runner. Servers whose key cannot be decrypted are skipped
// with a warning so a single damaged secret never stops a job.
func (s *Service) handoffMCPServers(ctx context.Context, q *store.Q, ownerID string) ([]RunnerMCPServer, error) {
	var rows []agentMCPServerRow
	if err := q.Select(ctx, &rows, `SELECT * FROM agent_mcp_servers WHERE owner_id = ? ORDER BY CASE WHEN builtin IS NOT NULL THEN 0 ELSE 1 END, name, id`, ownerID); err != nil {
		return nil, err
	}
	hasContext7 := false
	out := make([]RunnerMCPServer, 0, len(rows)+1)
	for _, r := range rows {
		if deref(r.Builtin) == builtinContext7 {
			hasContext7 = true
		}
		if !r.Enabled {
			continue
		}
		key, err := s.unsealMCPKey(r.ID, r.KeySealed)
		if err != nil {
			s.Log.Warn("skipping MCP server whose key could not be decrypted", "owner", ownerID, "server", r.Name, "err", err)
			continue
		}
		out = append(out, RunnerMCPServer{Name: r.Name, URL: r.URL, Key: key})
	}
	if !hasContext7 {
		out = append([]RunnerMCPServer{{Name: context7MCPName, URL: context7MCPURL}}, out...)
	}
	return out, nil
}
