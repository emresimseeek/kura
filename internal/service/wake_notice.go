package service

import (
	"context"
	"strings"
	"sync"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	wakeLostItemPrefix = "wake_lost:"
	maxWakeLostCache   = 4096
)

type wakeLostState struct {
	mu   sync.Mutex
	told map[string]struct{}
}

func (w *wakeLostState) hasTold(keyID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.told[keyID]
	return ok
}

func (w *wakeLostState) markTold(keyID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.told == nil || len(w.told) >= maxWakeLostCache {
		w.told = map[string]struct{}{}
	}
	w.told[keyID] = struct{}{}
}

func wakeLostMailItem(keyID string) string {
	return wakeLostItemPrefix + keyID
}

// wakeHookProgram maps canonical program IDs that support a wake hook (see docs/agents.md)
// to their Connect a program ?program= query value and display label.
func wakeHookProgram(programID string) (queryValue, label string, ok bool) {
	switch programID {
	case "claude code":
		return "claude-code", "Claude Code", true
	case "codex":
		return "codex", "Codex", true
	case "opencode":
		return "opencode", "OpenCode", true
	default:
		return "", "", false
	}
}

// callingProgramID resolves the canonical program ID (without version) from the program
// string reported on an MCP call. HTTP libraries and empty strings return "".
func callingProgramID(program string) string {
	said := strings.TrimSpace(program)
	if said == "" {
		return ""
	}
	rec := recordedClient(said, Client{})
	if rec.Name == "" {
		return ""
	}
	id, _ := rec.program()
	return id
}

func formatLostWakeHookNotice(label, queryValue, baseURL string) string {
	place := "Connect a program"
	if base := strings.TrimRight(strings.TrimSpace(baseURL), "/"); base != "" {
		place += " (" + base + "/settings/connect?program=" + queryValue + ")"
	}
	return "This " + label + " connection has no wake hook, while an older connection of the same agent and program has one. Tell your owner to open " + place + " to create a wake key and run the setup command for this connection."
}

type wakeConnRow struct {
	ID             string  `db:"id"`
	Kind           string  `db:"kind"`
	Name           string  `db:"name"`
	CreatedAt      int64   `db:"created_at"`
	RevokedAt      *int64  `db:"revoked_at"`
	LastUsedClient string  `db:"last_used_client"`
	UserProgram    *string `db:"user_program"`
	HasWakeKey     bool    `db:"has_wake_key"`
}

// replacedBrowserIDs returns the IDs of revoked browser connections replaced by
// cur (same user, kind browser, same computer name, revoked when its successor
// was created), following replacement chains without crossing purposeful disconnects.
func replacedBrowserIDs(curID, curName string, curCreatedAt int64, rows []wakeConnRow) map[string]bool {
	replaced := map[string]bool{}
	visited := map[string]bool{curID: true}
	queue := []int64{curCreatedAt}
	for len(queue) > 0 {
		stepAt := queue[0]
		queue = queue[1:]
		for _, r := range rows {
			if visited[r.ID] || r.Kind != apiKeyKindBrowser || r.Name != curName || r.RevokedAt == nil {
				continue
			}
			if *r.RevokedAt == stepAt && r.CreatedAt <= stepAt {
				visited[r.ID] = true
				replaced[r.ID] = true
				queue = append(queue, r.CreatedAt)
			}
		}
	}
	return replaced
}

// LostWakeHookNotice returns a one-time notice for a connection that has no wake key
// while an older valid connection (or a browser sign-in replaced by this one) of the
// same agent and program (ignoring version) has one.
// Silent for runner jobs/agents, programs without a wake hook, unknown/HTTP-library clients,
// connections that already have a wake key, and connections already told. Records delivery
// atomically in mailbox_items so concurrent sessions and side-by-side servers tell each
// connection at most once.
func (s *Service) LostWakeHookNotice(ctx context.Context, a Actor, program string) string {
	if a.KeyID == "" || a.JobID != "" || a.UserID == "" || a.agentType == agentRunner || !a.allows(ScopeRead) {
		return ""
	}
	progID := callingProgramID(program)
	queryValue, label, hooked := wakeHookProgram(progID)
	if !hooked {
		return ""
	}
	if s.wakeLost.hasTold(a.KeyID) {
		return ""
	}
	readCtx := withoutSubject(ctx)
	q := s.DB.Q()
	nowMs := s.clock().UnixMilli()

	var cur struct {
		ID          string  `db:"id"`
		UserID      string  `db:"user_id"`
		Kind        string  `db:"kind"`
		Name        string  `db:"name"`
		CreatedAt   int64   `db:"created_at"`
		UserProgram *string `db:"user_program"`
		HasWakeKey  bool    `db:"has_wake_key"`
		AlreadyTold bool    `db:"already_told"`
	}
	item := wakeLostMailItem(a.KeyID)
	err := q.Get(readCtx, &cur, `SELECT k.id, k.user_id, k.kind, k.name, k.created_at, u.program AS user_program,
			CASE WHEN wk.connection_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_wake_key,
			CASE WHEN mi.item IS NOT NULL THEN TRUE ELSE FALSE END AS already_told
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON o.id = COALESCE(u.owner_id, m.owner_id)
		LEFT JOIN wake_keys wk ON wk.connection_id = k.id
		LEFT JOIN mailbox_items mi ON mi.user_id = k.user_id AND mi.item = ?
		WHERE k.id = ?
			AND k.revoked_at IS NULL AND NOT k.hidden
			AND (k.expires_at IS NULL OR k.expires_at > ?)
			AND u.disabled_at IS NULL AND o.disabled_at IS NULL`,
		item, a.KeyID, nowMs)
	if store.NotFound(err) {
		return ""
	}
	if err != nil {
		s.Log.WarnContext(ctx, "lost wake hook state could not be read", "err", err)
		return ""
	}
	if cur.AlreadyTold {
		s.wakeLost.markTold(a.KeyID)
		return ""
	}
	if cur.HasWakeKey {
		return ""
	}

	var rows []wakeConnRow
	if cur.Kind == apiKeyKindBrowser {
		err = q.Select(readCtx, &rows, `SELECT k.id, k.kind, k.name, k.created_at, k.revoked_at, k.last_used_client, u.program AS user_program,
				CASE WHEN wk.connection_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_wake_key
			FROM api_keys k
			JOIN users u ON u.id = k.user_id
			LEFT JOIN wake_keys wk ON wk.connection_id = k.id
			WHERE k.user_id = ? AND k.id <> ?
				AND NOT k.hidden
				AND (k.expires_at IS NULL OR k.expires_at > ?)
				AND (
					(k.revoked_at IS NULL AND wk.connection_id IS NOT NULL AND (k.created_at < ? OR (k.created_at = ? AND k.id < ?)))
					OR (k.kind = ? AND k.name = ? AND k.revoked_at IS NOT NULL AND k.created_at <= ?)
				)`,
			cur.UserID, cur.ID, nowMs, cur.CreatedAt, cur.CreatedAt, cur.ID, apiKeyKindBrowser, cur.Name, cur.CreatedAt)
	} else {
		err = q.Select(readCtx, &rows, `SELECT k.id, k.kind, k.name, k.created_at, k.revoked_at, k.last_used_client, u.program AS user_program,
				CASE WHEN wk.connection_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_wake_key
			FROM api_keys k
			JOIN users u ON u.id = k.user_id
			JOIN wake_keys wk ON wk.connection_id = k.id
			WHERE k.user_id = ? AND k.id <> ?
				AND (k.created_at < ? OR (k.created_at = ? AND k.id < ?))
				AND k.revoked_at IS NULL AND NOT k.hidden
				AND (k.expires_at IS NULL OR k.expires_at > ?)`,
			cur.UserID, cur.ID, cur.CreatedAt, cur.CreatedAt, cur.ID, nowMs)
	}
	if err != nil {
		s.Log.WarnContext(ctx, "older wake connections could not be read", "err", err)
		return ""
	}
	var replaced map[string]bool
	if cur.Kind == apiKeyKindBrowser {
		replaced = replacedBrowserIDs(cur.ID, cur.Name, cur.CreatedAt, rows)
	}
	hasOlder := false
	for _, old := range rows {
		if !old.HasWakeKey {
			continue
		}
		if old.RevokedAt != nil && !replaced[old.ID] {
			continue
		}
		// Only fall back to u.program for an unused browser connection (where OAuth sets
		// u.program on creation and last_used_client is still empty). Any non-empty
		// last_used_client (including HTTP libraries such as curl) never falls back, so
		// connectionReach's fallback rule stays false here.
		allowFallback := old.Kind == apiKeyKindBrowser && strings.TrimSpace(old.LastUsedClient) == ""
		oldProg, _ := clientProgram(old.LastUsedClient, old.UserProgram, allowFallback)
		if oldProg == progID {
			hasOlder = true
			break
		}
	}
	if !hasOlder {
		return ""
	}

	n, err := q.ExecN(readCtx, `INSERT INTO mailbox_items (user_id, item, session, woken_at)
		VALUES (?, ?, '', ?)
		ON CONFLICT (user_id, item) DO NOTHING`,
		cur.UserID, item, nowMs)
	if err != nil {
		s.Log.WarnContext(ctx, "lost wake hook notice could not be written", "err", err)
		return ""
	}
	s.wakeLost.markTold(a.KeyID)
	if n == 0 {
		return ""
	}
	return formatLostWakeHookNotice(label, queryValue, s.Cfg.BaseURL)
}
