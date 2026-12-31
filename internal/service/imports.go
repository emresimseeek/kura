package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// Import states.
	ImportStateRunning = "running"
	ImportStateWaiting = "waiting"
	ImportStateStopped = "stopped"
	ImportStateFailed  = "failed"
	ImportStateDone    = "done"

	// Import modes.
	ImportModeDryRun = "dry_run"
	ImportModeImport = "import"

	// Structured stop and failure reasons stored in imports.stop_reason.
	ImportStopUser              = "user"
	ImportStopNoProgress        = "no_progress"
	ImportStopAuthFailed        = "auth_failed"
	ImportStopNoSpace           = "no_space"
	ImportStopNoAccess          = "no_access"
	ImportStopAccessLost        = "access_lost"
	ImportStopTokenMissing      = "token_missing"
	ImportStopConnectionDeleted = "connection_deleted"
	ImportStopSourceMissing     = "source_missing"
	ImportStopFailed            = "failed"

	// Import record states.
	ImportRecordDone    = "done"
	ImportRecordWaiting = "waiting"
	ImportRecordSkipped = "skipped"

	importTokenSealPrefix   = "import:"
	importTurnDuration      = 5 * time.Minute
	importLeaseDuration     = importTurnDuration + time.Minute
	importNoProgressTimeout = 24 * time.Hour
	importTokenIdleTTL      = 7 * 24 * time.Hour
	importDefaultWait       = 5 * time.Minute
	maxImportNotesPerReason = 1000
	maxImportMappingBytes   = 1 << 20
	maxImportTokenBytes     = 4096
	importAdvisoryLockKey   = 727375
)

// ErrImportStopped is returned by ImportTurn.Tx when an import was stopped,
// deleted, or reclaimed by another turn before the transaction committed.
var ErrImportStopped = errors.New("the import is no longer running this turn")

// ImportOutcome tells the background runner what to do after one turn.
type ImportOutcome string

const (
	// ImportOutcomeContinue leaves the import running so another turn follows.
	ImportOutcomeContinue ImportOutcome = "continue"
	// ImportOutcomeWait pauses the import until WaitUntil (or RetryAfter from now).
	ImportOutcomeWait ImportOutcome = "wait"
	// ImportOutcomeStop stops the import with StopReason; it can be resumed later.
	ImportOutcomeStop ImportOutcome = "stop"
	// ImportOutcomeFail marks the import failed with StopReason.
	ImportOutcomeFail ImportOutcome = "fail"
	// ImportOutcomeDone marks the import finished.
	ImportOutcomeDone ImportOutcome = "done"
)

// ImportSource runs one turn of an import from an external system.
// Implementations are registered by kind so Jira and test sources
// share the same tables, states, and background loop.
type ImportSource interface {
	Kind() string
	RunTurn(ctx context.Context, turn *ImportTurn) ImportTurnResult
}

// ImportTurnResult is returned by ImportSource.RunTurn.
type ImportTurnResult struct {
	Outcome    ImportOutcome
	WaitUntil  time.Time
	RetryAfter time.Duration
	StopReason string
	// Err is logged internally (with any token redacted) and never stored in the database or API.
	Err error
}

// ImportCount is the progress for one kind of record.
type ImportCount struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// ImportConnection holds connection metadata for an external source.
// The sealed token is never returned or exposed in JSON.
type ImportConnection struct {
	ID             string  `db:"id" json:"id"`
	WorkspaceID    string  `db:"workspace_id" json:"workspace_id"`
	Kind           string  `db:"kind" json:"kind"`
	Address        string  `db:"address" json:"address"`
	Account        string  `db:"account" json:"account"`
	HasToken       bool    `db:"-" json:"has_token"`
	TokenExpiresAt *int64  `db:"token_expires_at" json:"token_expires_at"`
	TokenVersion   int64   `db:"token_version" json:"-"`
	CreatedBy      *string `db:"created_by" json:"created_by"`
	CreatedAt      int64   `db:"created_at" json:"created_at"`
	UpdatedAt      int64   `db:"updated_at" json:"updated_at"`
	token          *string
}

type importConnectionRow struct {
	ID             string  `db:"id"`
	WorkspaceID    string  `db:"workspace_id"`
	Kind           string  `db:"kind"`
	Address        string  `db:"address"`
	Account        string  `db:"account"`
	Token          *string `db:"token"`
	TokenExpiresAt *int64  `db:"token_expires_at"`
	TokenVersion   int64   `db:"token_version"`
	CreatedBy      *string `db:"created_by"`
	CreatedAt      int64   `db:"created_at"`
	UpdatedAt      int64   `db:"updated_at"`
}

func (r importConnectionRow) view() ImportConnection {
	return ImportConnection{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Kind: r.Kind, Address: r.Address, Account: r.Account,
		HasToken: r.Token != nil && *r.Token != "", TokenExpiresAt: r.TokenExpiresAt, TokenVersion: r.TokenVersion,
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, token: r.Token,
	}
}

// ImportConnectionInput creates a new connection to an external source.
type ImportConnectionInput struct {
	Kind    string `json:"kind"`
	Address string `json:"address"`
	Account string `json:"account,omitempty"`
	Token   string `json:"token"`
}

// Import represents one dry run or import run in the background.
type Import struct {
	ID           string                 `json:"id"`
	WorkspaceID  string                 `json:"workspace_id"`
	ConnectionID *string                `json:"connection_id"`
	ProjectID    *string                `json:"project_id"`
	Source       string                 `json:"source"`
	SourceSite   string                 `json:"source_site"`
	SourceKey    string                 `json:"source_key"`
	SourceName   string                 `json:"source_name"`
	TargetKey    string                 `json:"target_key"`
	Mode         string                 `json:"mode"`
	State        string                 `json:"state"`
	Mapping      json.RawMessage        `json:"mapping"`
	Place        json.RawMessage        `json:"place"`
	Counts       map[string]ImportCount `json:"counts"`
	NoteCounts   map[string]int64       `json:"note_counts"`
	WaitUntil    *int64                 `json:"wait_until"`
	ProgressAt   int64                  `json:"progress_at"`
	StopReason   string                 `json:"stop_reason"`
	Outside      bool                   `json:"outside"`
	StartedBy    *string                `json:"started_by"`
	StartedVia   string                 `json:"started_via"`
	FinishedAt   *int64                 `json:"finished_at"`
	LastTurnAt   *int64                 `json:"last_turn_at"`
	CreatedAt    int64                  `json:"created_at"`
	UpdatedAt    int64                  `json:"updated_at"`
}

type importRow struct {
	ID            string  `db:"id"`
	WorkspaceID   string  `db:"workspace_id"`
	ConnectionID  *string `db:"connection_id"`
	ProjectID     *string `db:"project_id"`
	Source        string  `db:"source"`
	SourceSite    string  `db:"source_site"`
	SourceKey     string  `db:"source_key"`
	SourceName    string  `db:"source_name"`
	TargetKey     string  `db:"target_key"`
	Mode          string  `db:"mode"`
	State         string  `db:"state"`
	MappingRaw    string  `db:"mapping"`
	PlaceRaw      string  `db:"place"`
	CountsRaw     string  `db:"counts"`
	NoteCountsRaw string  `db:"note_counts"`
	WaitUntil     *int64  `db:"wait_until"`
	LockedUntil   *int64  `db:"locked_until"`
	TurnID        *string `db:"turn_id"`
	ProgressAt    int64   `db:"progress_at"`
	StopReason    string  `db:"stop_reason"`
	Outside       bool    `db:"outside"`
	StartedBy     *string `db:"started_by"`
	StartedKeyID  *string `db:"started_key_id"`
	StartedVia    string  `db:"started_via"`
	TokenVersion  *int64  `db:"token_version"`
	FinishedAt    *int64  `db:"finished_at"`
	LastTurnAt    *int64  `db:"last_turn_at"`
	CreatedAt     int64   `db:"created_at"`
	UpdatedAt     int64   `db:"updated_at"`
}

func (r importRow) view() Import {
	counts := fromJSON[map[string]ImportCount](r.CountsRaw)
	if counts == nil {
		counts = map[string]ImportCount{}
	}
	noteCounts := fromJSON[map[string]int64](r.NoteCountsRaw)
	if noteCounts == nil {
		noteCounts = map[string]int64{}
	}
	mapping := json.RawMessage(r.MappingRaw)
	if len(mapping) == 0 {
		mapping = json.RawMessage(`{}`)
	}
	place := json.RawMessage(r.PlaceRaw)
	if len(place) == 0 {
		place = json.RawMessage(`{}`)
	}
	return Import{
		ID: r.ID, WorkspaceID: r.WorkspaceID, ConnectionID: r.ConnectionID, ProjectID: r.ProjectID,
		Source: r.Source, SourceSite: r.SourceSite, SourceKey: r.SourceKey, SourceName: r.SourceName, TargetKey: r.TargetKey,
		Mode: r.Mode, State: r.State, Mapping: mapping, Place: place,
		Counts: counts, NoteCounts: noteCounts, WaitUntil: r.WaitUntil,
		ProgressAt: r.ProgressAt, StopReason: r.StopReason, Outside: r.Outside,
		StartedBy: r.StartedBy, StartedVia: r.StartedVia, FinishedAt: r.FinishedAt,
		LastTurnAt: r.LastTurnAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// CreateImportInput starts a new dry run or import run on a connection.
type CreateImportInput struct {
	ConnectionID string          `json:"connection_id"`
	SourceKey    string          `json:"source_key"`
	SourceName   string          `json:"source_name,omitempty"`
	TargetKey    string          `json:"target_key,omitempty"`
	Mode         string          `json:"mode,omitempty"`
	Mapping      json.RawMessage `json:"mapping,omitempty"`
	// Outside defaults to true. Only a workspace manager in a browser session may set false.
	Outside *bool `json:"outside,omitempty"`
}

// ImportRecord tracks the mapping between an external record ID and its local Kura ID.
type ImportRecord struct {
	ID         string          `json:"id"`
	ProjectID  string          `json:"project_id"`
	Source     string          `json:"source"`
	Site       string          `json:"site"`
	Kind       string          `json:"kind"`
	ExternalID string          `json:"external_id"`
	LocalID    *string         `json:"local_id"`
	State      string          `json:"state"`
	Data       json.RawMessage `json:"data"`
	CreatedAt  int64           `json:"created_at"`
	UpdatedAt  int64           `json:"updated_at"`
}

type importRecordRow struct {
	ID         string  `db:"id"`
	ProjectID  string  `db:"project_id"`
	Source     string  `db:"source"`
	Site       string  `db:"site"`
	Kind       string  `db:"kind"`
	ExternalID string  `db:"external_id"`
	LocalID    *string `db:"local_id"`
	State      string  `db:"state"`
	DataRaw    string  `db:"data"`
	CreatedAt  int64   `db:"created_at"`
	UpdatedAt  int64   `db:"updated_at"`
}

func (r importRecordRow) view() ImportRecord {
	data := json.RawMessage(r.DataRaw)
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	return ImportRecord{
		ID: r.ID, ProjectID: r.ProjectID, Source: r.Source, Site: r.Site, Kind: r.Kind,
		ExternalID: r.ExternalID, LocalID: r.LocalID, State: r.State,
		Data: data, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// ImportRecordInput describes a record row to insert during an import turn.
type ImportRecordInput struct {
	ProjectID  string
	Kind       string
	ExternalID string
	LocalID    string
	State      string
	Data       any
}

// ImportNote is one report line attached to an import (at most 1,000 stored per reason).
type ImportNote struct {
	ID         string          `json:"id"`
	ImportID   string          `json:"import_id"`
	Reason     string          `json:"reason"`
	ExternalID string          `json:"external_id"`
	Detail     string          `json:"detail"`
	Data       json.RawMessage `json:"data"`
	CreatedAt  int64           `json:"created_at"`
}

type importNoteRow struct {
	ID         string `db:"id"`
	ImportID   string `db:"import_id"`
	Reason     string `db:"reason"`
	ExternalID string `db:"external_id"`
	Detail     string `db:"detail"`
	DataRaw    string `db:"data"`
	CreatedAt  int64  `db:"created_at"`
}

func (r importNoteRow) view() ImportNote {
	data := json.RawMessage(r.DataRaw)
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	return ImportNote{
		ID: r.ID, ImportID: r.ImportID, Reason: r.Reason,
		ExternalID: r.ExternalID, Detail: r.Detail, Data: data, CreatedAt: r.CreatedAt,
	}
}

const (
	importConnectionColumns = `id, workspace_id, kind, address, account, token, token_expires_at, token_version, created_by, created_at, updated_at`
	importColumns           = `id, workspace_id, connection_id, project_id, source, source_site, source_key, source_name, target_key, mode, state,
		mapping, place, counts, note_counts, wait_until, locked_until, turn_id, progress_at, stop_reason, outside,
		started_by, started_key_id, started_via, token_version, finished_at, last_turn_at, created_at, updated_at`
	importRecordColumns = `id, project_id, source, site, kind, external_id, local_id, state, data, created_at, updated_at`
	importNoteColumns   = `id, import_id, reason, external_id, detail, data, created_at`
)

// RegisterImportSource registers an external import source by its Kind.
func (s *Service) RegisterImportSource(src ImportSource) {
	if src == nil || src.Kind() == "" {
		return
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if s.importSources == nil {
		s.importSources = map[string]ImportSource{}
	}
	s.importSources[src.Kind()] = src
}

func (s *Service) importSource(kind string) ImportSource {
	s.importMu.RLock()
	defer s.importMu.RUnlock()
	return s.importSources[kind]
}

func (s *Service) registerActiveImport(id string, cancel context.CancelFunc) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if s.activeImports == nil {
		s.activeImports = map[string]context.CancelFunc{}
	}
	s.activeImports[id] = cancel
}

func (s *Service) unregisterActiveImport(id string) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	delete(s.activeImports, id)
}

func (s *Service) cancelActiveImport(id string) {
	s.importMu.RLock()
	cancel := s.activeImports[id]
	s.importMu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) wakeImport(q *store.Q) {
	q.AfterCommit(func() {
		if s.WakeImports == nil {
			return
		}
		select {
		case s.WakeImports <- struct{}{}:
		default:
		}
	})
}

func (s *Service) sealImportToken(connectionID, token string) string {
	return s.seal(importTokenSealPrefix+connectionID, token)
}

func (s *Service) unsealImportToken(connectionID, sealed string) (string, error) {
	return s.unseal(importTokenSealPrefix+connectionID, sealed)
}

func redactImportToken(text, token string) string {
	if token == "" || text == "" {
		return text
	}
	out := text
	for _, variant := range importTokenVariants(token) {
		out = strings.ReplaceAll(out, variant, "[redacted]")
	}
	return out
}

func importTokenVariants(token string) []string {
	variants := []string{token}
	for _, escapeHTML := range []bool{true, false} {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(escapeHTML)
		if err := enc.Encode(token); err != nil {
			continue
		}
		s := strings.TrimSuffix(buf.String(), "\n")
		if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
			inner := s[1 : len(s)-1]
			if inner != "" && !slices.Contains(variants, inner) {
				variants = append(variants, inner)
			}
		}
	}
	return variants
}

func redactImportJSON(v any, token string) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if token == "" {
		return string(raw), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return redactImportToken(string(raw), token), nil
	}
	clean, err := json.Marshal(redactImportAny(decoded, token))
	if err != nil {
		return "", err
	}
	return string(clean), nil
}

func redactImportAny(v any, token string) any {
	switch x := v.(type) {
	case string:
		return redactImportToken(x, token)
	case []any:
		for i, item := range x {
			x[i] = redactImportAny(item, token)
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[redactImportToken(k, token)] = redactImportAny(val, token)
		}
		return out
	default:
		return v
	}
}

func normalizeImportSite(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return strings.TrimRight(strings.TrimSpace(address), "/")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	site := scheme + "://" + host + path
	if u.RawQuery != "" {
		site += "?" + u.RawQuery
	}
	return site
}

func cleanImportReason(reason, token string) string {
	r := strings.TrimSpace(redactImportToken(reason, token))
	if r == "" {
		return ImportStopFailed
	}
	if len(r) > 64 {
		r = r[:64]
	}
	return r
}

func validateImportAddress(raw string) (string, error) {
	addr, err := text("Import address", raw, 1, 2000)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", invalid("Import address must use http or https")
	}
	if u.Host == "" {
		return "", invalid("Import address must have a host")
	}
	if u.User != nil {
		return "", invalid("Import address must not contain a user name or password")
	}
	if u.Fragment != "" {
		return "", invalid("Import address must not contain a fragment")
	}
	return addr, nil
}

func validateImportToken(raw string) (string, error) {
	tok := strings.TrimSpace(raw)
	if tok == "" {
		return "", invalid("Import token is required")
	}
	if len(tok) > maxImportTokenBytes {
		return "", invalid("Import token is too long")
	}
	return tok, nil
}

func normalizeImportVia(via string) string {
	switch via {
	case "web", "api", "mcp":
		return via
	default:
		return "api"
	}
}

// canControlImport reports whether the caller may see and steer a connection or an import: whoever
// made it, or somebody who manages the workspace in the browser. An agent's is that of all its names:
// the API knows it as the agent, MCP as the name of its program.
func canControlImport(ctx context.Context, q *store.Q, role string, a Actor, ownerID *string) (bool, error) {
	if workspaceLevel(role) == canManage && a.Person() == nil {
		return true, nil
	}
	return a.owns(ctx, q, ownerID)
}

func loadImportConnection(ctx context.Context, q *store.Q, id string) (importConnectionRow, error) {
	var row importConnectionRow
	if err := q.Get(ctx, &row, `SELECT `+importConnectionColumns+` FROM import_connections WHERE id = ?`, id); err != nil {
		return importConnectionRow{}, orNotFound(err)
	}
	return row, nil
}

func loadImportRow(ctx context.Context, q *store.Q, id string) (importRow, error) {
	var row importRow
	if err := q.Get(ctx, &row, `SELECT `+importColumns+` FROM imports WHERE id = ?`, id); err != nil {
		return importRow{}, orNotFound(err)
	}
	return row, nil
}

// syncImportConnectionToken keeps import_connections.token_expires_at in line with its imports:
// active imports clear the expiry countdown, all-done imports delete the token at once once a real
// import finished with the current token_version, and idle connections keep it for 7 days.
// Callers must hold the lock on import_connections.
func syncImportConnectionToken(ctx context.Context, q *store.Q, connID string, now int64) error {
	if connID == "" {
		return nil
	}
	var tokenVersion int64
	if err := q.Get(ctx, &tokenVersion, `SELECT token_version FROM import_connections WHERE id = ?`, connID); err != nil {
		return orNotFound(err)
	}
	var counts struct {
		Active          int64 `db:"active"`
		RealDoneCurrent int64 `db:"real_done_current"`
		NotDone         int64 `db:"not_done"`
	}
	if err := q.Get(ctx, &counts, `SELECT
		COUNT(CASE WHEN state IN ('running', 'waiting') THEN 1 END) AS active,
		COUNT(CASE WHEN mode = 'import' AND state = 'done' AND token_version = ? THEN 1 END) AS real_done_current,
		COUNT(CASE WHEN state <> 'done' THEN 1 END) AS not_done
		FROM imports WHERE connection_id = ?`, tokenVersion, connID); err != nil {
		return err
	}
	switch {
	case counts.Active > 0:
		return q.Exec(ctx, `UPDATE import_connections SET token_expires_at = NULL, updated_at = ?
			WHERE id = ? AND token_expires_at IS NOT NULL`, now, connID)
	case counts.RealDoneCurrent > 0 && counts.NotDone == 0:
		if err := q.Exec(ctx, `UPDATE import_connections SET token = NULL, token_expires_at = NULL, updated_at = ?
			WHERE id = ? AND (token IS NOT NULL OR token_expires_at IS NOT NULL)`, now, connID); err != nil {
			return err
		}
		return clearConnectionDryRunEmails(ctx, q, connID)
	default:
		return q.Exec(ctx, `UPDATE import_connections SET token_expires_at = COALESCE(token_expires_at, ?), updated_at = ?
			WHERE id = ? AND token IS NOT NULL AND token_expires_at IS NULL`,
			now+importTokenIdleTTL.Milliseconds(), now, connID)
	}
}

func (s *Service) expireImportConnectionToken(ctx context.Context, connID string, now int64) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "import_connections", connID); err != nil {
			return err
		}
		var active int64
		if err := q.Get(ctx, &active, `SELECT COUNT(*) FROM imports WHERE connection_id = ? AND state IN ('running', 'waiting')`, connID); err != nil {
			return err
		}
		if active > 0 {
			return nil
		}
		n, err := q.ExecN(ctx, `UPDATE import_connections SET token = NULL, token_expires_at = NULL, updated_at = ?
			WHERE id = ? AND token IS NOT NULL AND token_expires_at IS NOT NULL AND token_expires_at <= ?`, now, connID, now)
		if err != nil {
			return err
		}
		if n > 0 {
			return clearConnectionDryRunEmails(ctx, q, connID)
		}
		return nil
	})
}

func (s *Service) checkImportConnectionAccess(ctx context.Context, q *store.Q, a Actor, id string) (importConnectionRow, string, error) {
	if a.UserID == "" {
		return importConnectionRow{}, "", errSignIn
	}
	conn, err := loadImportConnection(ctx, q, id)
	if err != nil {
		return importConnectionRow{}, "", err
	}
	role, err := s.workspaceRole(ctx, q, a, conn.WorkspaceID, canWrite)
	if err != nil {
		return importConnectionRow{}, "", err
	}
	if ok, err := canControlImport(ctx, q, role, a, conn.CreatedBy); err != nil {
		return importConnectionRow{}, "", err
	} else if !ok {
		return importConnectionRow{}, "", errNotFound
	}
	return conn, role, nil
}

func (s *Service) checkImportAccess(ctx context.Context, q *store.Q, a Actor, id string) (importRow, string, error) {
	if a.UserID == "" {
		return importRow{}, "", errSignIn
	}
	row, err := loadImportRow(ctx, q, id)
	if err != nil {
		return importRow{}, "", err
	}
	role, err := s.workspaceRole(ctx, q, a, row.WorkspaceID, canWrite)
	if err != nil {
		return importRow{}, "", err
	}
	if ok, err := canControlImport(ctx, q, role, a, row.StartedBy); err != nil {
		return importRow{}, "", err
	} else if !ok {
		return importRow{}, "", errNotFound
	}
	return row, role, nil
}

// CreateImportConnection saves a connection to an external source with its token sealed.
// The token is never returned, logged, or placed in audit entries.
func (s *Service) CreateImportConnection(ctx context.Context, a Actor, workspaceID string, in ImportConnectionInput) (ImportConnection, error) {
	if a.outsideConfined() {
		return ImportConnection{}, errOutsideScope
	}
	kind, err := line("Import source", in.Kind, 1, 64)
	if err != nil {
		return ImportConnection{}, err
	}
	if s.importSource(kind) == nil {
		return ImportConnection{}, invalid("Unknown import source")
	}
	address, err := validateImportAddress(in.Address)
	if err != nil {
		return ImportConnection{}, err
	}
	account, err := line("Import account", in.Account, 0, 255)
	if err != nil {
		return ImportConnection{}, err
	}
	token, err := validateImportToken(in.Token)
	if err != nil {
		return ImportConnection{}, err
	}
	var out ImportConnection
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", workspaceID); err != nil {
			return err
		}
		id, now := store.NewID(), s.clock().UnixMilli()
		expiresAt := now + importTokenIdleTTL.Milliseconds()
		sealed := s.sealImportToken(id, token)
		if err := q.Insert(ctx, "import_connections", "id, workspace_id, kind, address, account, token, token_expires_at, token_version, created_by, created_at, updated_at",
			id, workspaceID, kind, address, account, sealed, expiresAt, 1, optional(a.UserID), now, now); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "import_connection.created", "import_connection", id,
			map[string]any{"workspace_id": workspaceID, "kind": kind}); err != nil {
			return err
		}
		row, err := loadImportConnection(ctx, q, id)
		if err != nil {
			return err
		}
		out = row.view()
		return nil
	})
	return out, err
}

// ImportConnection returns one import connection without its token.
func (s *Service) ImportConnection(ctx context.Context, a Actor, id string) (ImportConnection, error) {
	if a.outsideConfined() {
		return ImportConnection{}, errOutsideScope
	}
	conn, _, err := s.checkImportConnectionAccess(ctx, s.DB.Q(), a, id)
	if err != nil {
		return ImportConnection{}, err
	}
	return conn.view(), nil
}

// SetImportConnectionToken replaces the sealed token of a connection.
func (s *Service) SetImportConnectionToken(ctx context.Context, a Actor, id, rawToken string) (ImportConnection, error) {
	if a.outsideConfined() {
		return ImportConnection{}, errOutsideScope
	}
	token, err := validateImportToken(rawToken)
	if err != nil {
		return ImportConnection{}, err
	}
	var out ImportConnection
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if _, _, err := s.checkImportConnectionAccess(ctx, q, a, id); err != nil {
			return err
		}
		if err := q.Lock(ctx, "import_connections", id); err != nil {
			return err
		}
		conn, _, err := s.checkImportConnectionAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		sealed := s.sealImportToken(id, token)
		var active int64
		if err := q.Get(ctx, &active, `SELECT COUNT(*) FROM imports WHERE connection_id = ? AND state IN ('running', 'waiting')`, id); err != nil {
			return err
		}
		var expiresAt *int64
		if active == 0 {
			expiresAt = new(now + importTokenIdleTTL.Milliseconds())
		}
		if err := q.Exec(ctx, `UPDATE import_connections SET token = ?, token_expires_at = ?, token_version = token_version + 1, updated_at = ? WHERE id = ?`, sealed, expiresAt, now, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "import_connection.token_updated", "import_connection", id,
			map[string]any{"workspace_id": conn.WorkspaceID, "kind": conn.Kind}); err != nil {
			return err
		}
		row, err := loadImportConnection(ctx, q, id)
		if err != nil {
			return err
		}
		out = row.view()
		return nil
	})
	return out, err
}

// DeleteImportConnection deletes a connection and its token at once, stopping any active imports on it.
// Completed import reports and import_records stay intact.
func (s *Service) DeleteImportConnection(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	if err := a.mayDelete(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if _, _, err := s.checkImportConnectionAccess(ctx, q, a, id); err != nil {
			return err
		}
		if err := q.Lock(ctx, "import_connections", id); err != nil {
			return err
		}
		conn, _, err := s.checkImportConnectionAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		var activeIDs []string
		if err := q.Select(ctx, &activeIDs, `SELECT id FROM imports WHERE connection_id = ? AND state IN ('running', 'waiting') ORDER BY id`, id); err != nil {
			return err
		}
		for _, impID := range activeIDs {
			if err := q.Lock(ctx, "imports", impID); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE imports
			SET state = 'stopped', stop_reason = ?, wait_until = NULL, locked_until = NULL, turn_id = NULL, updated_at = ?
			WHERE connection_id = ? AND state IN ('running', 'waiting')`, ImportStopConnectionDeleted, now, id); err != nil {
			return err
		}
		if err := clearConnectionDryRunEmails(ctx, q, id); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM import_connections WHERE id = ?`, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "import_connection.deleted", "import_connection", id,
			map[string]any{"workspace_id": conn.WorkspaceID, "kind": conn.Kind}); err != nil {
			return err
		}
		q.AfterCommit(func() {
			for _, impID := range activeIDs {
				s.cancelActiveImport(impID)
			}
		})
		return nil
	})
}

func normalizeImportMapping(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "{}", nil
	}
	if len(trimmed) > maxImportMappingBytes {
		return "", invalid("Mapping is too large")
	}
	if !json.Valid([]byte(trimmed)) || trimmed[0] != '{' {
		return "", invalid("Mapping must be a JSON object")
	}
	return trimmed, nil
}

var (
	errImportTokenMissing = fail(http.StatusConflict, "import_token_missing", "Add a new token to continue this import")
	errImportNoConnection = fail(http.StatusConflict, "import_no_connection", "The connection for this import was deleted")
	errImportActive       = fail(http.StatusConflict, "import_active", "This import is already running")
	errImportDone         = fail(http.StatusConflict, "import_done", "This import is already finished")
	errImportFinished     = fail(http.StatusConflict, "import_finished", "This import has already finished")
)

func checkImportOutsideChoice(role string, a Actor, outside bool) error {
	if outside {
		return nil
	}
	if a.byProgram() {
		return errSession
	}
	if workspaceLevel(role) != canManage {
		return errForbidden
	}
	return nil
}

// CreateImport creates and queues a background import (or dry run).
func (s *Service) CreateImport(ctx context.Context, a Actor, in CreateImportInput) (Import, error) {
	if a.outsideConfined() {
		return Import{}, errOutsideScope
	}
	sourceKey, err := line("Source key", in.SourceKey, 1, 255)
	if err != nil {
		return Import{}, err
	}
	sourceName, err := line("Source name", in.SourceName, 0, 255)
	if err != nil {
		return Import{}, err
	}
	targetKey, err := line("Target key", in.TargetKey, 0, 40)
	if err != nil {
		return Import{}, err
	}
	mode := in.Mode
	if mode == "" {
		mode = ImportModeImport
	}
	if !oneOf(mode, ImportModeDryRun, ImportModeImport) {
		return Import{}, invalid("Unknown import mode")
	}
	mapping, err := normalizeImportMapping(in.Mapping)
	if err != nil {
		return Import{}, err
	}
	outside := true
	if in.Outside != nil {
		outside = *in.Outside
	}
	var out Import
	var expiredConn string
	now := s.clock().UnixMilli()
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		conn, role, err := s.checkImportConnectionAccess(ctx, q, a, in.ConnectionID)
		if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", conn.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "import_connections", conn.ID); err != nil {
			return err
		}
		conn, role, err = s.checkImportConnectionAccess(ctx, q, a, in.ConnectionID)
		if err != nil {
			return err
		}
		if err := checkImportOutsideChoice(role, a, outside); err != nil {
			return err
		}
		if conn.Token == nil || *conn.Token == "" {
			return errImportTokenMissing
		}
		if conn.TokenExpiresAt != nil && *conn.TokenExpiresAt <= now {
			expiredConn = conn.ID
			return errImportTokenMissing
		}
		id := store.NewID()
		sourceSite := normalizeImportSite(conn.Address)
		if err := q.Insert(ctx, "imports",
			"id, workspace_id, connection_id, source, source_site, source_key, source_name, target_key, mode, state, mapping, place, counts, note_counts, progress_at, outside, started_by, started_key_id, started_via, created_at, updated_at",
			id, conn.WorkspaceID, conn.ID, conn.Kind, sourceSite, sourceKey, sourceName, targetKey, mode, ImportStateRunning, mapping, "{}", "{}", "{}", now, outside, optional(a.UserID), optional(a.KeyID), normalizeImportVia(a.Via), now, now); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE import_connections SET token_expires_at = NULL, updated_at = ? WHERE id = ?`, now, conn.ID); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "import.started", "import", id,
			map[string]any{"workspace_id": conn.WorkspaceID, "source": conn.Kind, "source_key": sourceKey, "mode": mode}); err != nil {
			return err
		}
		row, err := loadImportRow(ctx, q, id)
		if err != nil {
			return err
		}
		out = row.view()
		s.wakeImport(q)
		return nil
	})
	if expiredConn != "" {
		_ = s.expireImportConnectionToken(ctx, expiredConn, now)
	}
	return out, err
}

// ImportRun returns one import if the caller started it or manages its workspace.
func (s *Service) ImportRun(ctx context.Context, a Actor, id string) (Import, error) {
	if a.outsideConfined() {
		return Import{}, errOutsideScope
	}
	row, _, err := s.checkImportAccess(ctx, s.DB.Q(), a, id)
	if err != nil {
		return Import{}, err
	}
	return row.view(), nil
}

// ImportRuns lists imports in a workspace visible to the caller.
func (s *Service) ImportRuns(ctx context.Context, a Actor, workspaceID string) ([]Import, error) {
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	q := s.DB.Q()
	role, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite)
	if err != nil {
		return nil, err
	}
	var rows []importRow
	if workspaceLevel(role) == canManage && a.Person() == nil {
		err = q.Select(ctx, &rows, `SELECT `+importColumns+` FROM imports WHERE workspace_id = ? ORDER BY id DESC`, workspaceID)
	} else {
		err = q.Select(ctx, &rows, `SELECT `+importColumns+` FROM imports WHERE workspace_id = ? AND started_by IN `+oneAgent+` ORDER BY id DESC`, workspaceID, a.UserID)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Import, len(rows))
	for i, r := range rows {
		out[i] = r.view()
	}
	return out, nil
}

// ImportNotes lists report notes for an import, optionally filtered by reason.
func (s *Service) ImportNotes(ctx context.Context, a Actor, importID, reason string, limit int, before string) ([]ImportNote, error) {
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	q := s.DB.Q()
	if _, _, err := s.checkImportAccess(ctx, q, a, importID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	f := filter{}
	f.add("import_id = ?", importID)
	if reason != "" {
		f.add("reason = ?", reason)
	}
	if before != "" {
		f.add("id < ?", before)
	}
	var rows []importNoteRow
	if err := q.Select(ctx, &rows, `SELECT `+importNoteColumns+` FROM import_notes WHERE `+f.String()+` ORDER BY id DESC LIMIT ?`, append(f.args, min(limit, 500))...); err != nil {
		return nil, err
	}
	out := make([]ImportNote, len(rows))
	for i, r := range rows {
		out[i] = r.view()
	}
	return out, nil
}

// StopImport stops a running or waiting import. Already-stopped imports are returned unchanged.
func (s *Service) StopImport(ctx context.Context, a Actor, id string) (Import, error) {
	if a.outsideConfined() {
		return Import{}, errOutsideScope
	}
	var out Import
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		row, _, err := s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := q.Lock(ctx, "import_connections", *row.ConnectionID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "imports", id); err != nil {
			return err
		}
		row, _, err = s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		switch row.State {
		case ImportStateStopped:
			out = row.view()
			return nil
		case ImportStateDone, ImportStateFailed:
			return errImportFinished
		}
		now := s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE imports
			SET state = ?, stop_reason = ?, wait_until = NULL, locked_until = NULL, turn_id = NULL, updated_at = ?
			WHERE id = ?`, ImportStateStopped, ImportStopUser, now, id); err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := syncImportConnectionToken(ctx, q, *row.ConnectionID, now); err != nil {
				return err
			}
		}
		if err := s.audit(ctx, q, a, "import.stopped", "import", id,
			map[string]any{"workspace_id": row.WorkspaceID, "source": row.Source, "source_key": row.SourceKey}); err != nil {
			return err
		}
		row, err = loadImportRow(ctx, q, id)
		if err != nil {
			return err
		}
		out = row.view()
		q.AfterCommit(func() { s.cancelActiveImport(id) })
		return nil
	})
	return out, err
}

// ResumeImport resumes a stopped or failed import under the caller's rights.
// It fails with 409 import_token_missing when the connection's token is gone or expired.
func (s *Service) ResumeImport(ctx context.Context, a Actor, id string) (Import, error) {
	if a.outsideConfined() {
		return Import{}, errOutsideScope
	}
	var out Import
	var expiredConn string
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		row, _, err := s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := q.Lock(ctx, "import_connections", *row.ConnectionID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "imports", id); err != nil {
			return err
		}
		var role string
		row, role, err = s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := checkImportOutsideChoice(role, a, row.Outside); err != nil {
			return err
		}
		switch row.State {
		case ImportStateRunning, ImportStateWaiting:
			return errImportActive
		case ImportStateDone:
			return errImportDone
		}
		if row.ConnectionID == nil {
			return errImportNoConnection
		}
		conn, err := loadImportConnection(ctx, q, *row.ConnectionID)
		if errors.Is(err, errNotFound) {
			return errImportNoConnection
		}
		if err != nil {
			return err
		}
		if conn.Token == nil || *conn.Token == "" {
			return errImportTokenMissing
		}
		if conn.TokenExpiresAt != nil && *conn.TokenExpiresAt <= now {
			expiredConn = conn.ID
			return errImportTokenMissing
		}
		if err := q.Exec(ctx, `UPDATE imports
			SET state = ?, stop_reason = '', wait_until = NULL, locked_until = NULL, turn_id = NULL,
			    token_version = NULL, finished_at = NULL, progress_at = ?, started_by = ?, started_key_id = ?, started_via = ?, updated_at = ?
			WHERE id = ?`, ImportStateRunning, now, optional(a.UserID), optional(a.KeyID), normalizeImportVia(a.Via), now, id); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE import_connections SET token_expires_at = NULL, updated_at = ? WHERE id = ?`, now, conn.ID); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "import.resumed", "import", id,
			map[string]any{"workspace_id": row.WorkspaceID, "source": row.Source, "source_key": row.SourceKey}); err != nil {
			return err
		}
		row, err = loadImportRow(ctx, q, id)
		if err != nil {
			return err
		}
		out = row.view()
		s.wakeImport(q)
		return nil
	})
	if expiredConn != "" {
		_ = s.expireImportConnectionToken(ctx, expiredConn, now)
	}
	return out, err
}

// DeleteImport deletes an import run and its notes, keeping import_records on the project.
func (s *Service) DeleteImport(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	if err := a.mayDelete(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		row, _, err := s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := q.Lock(ctx, "import_connections", *row.ConnectionID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "imports", id); err != nil {
			return err
		}
		row, _, err = s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM imports WHERE id = ?`, id); err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		if row.ConnectionID != nil {
			if err := syncImportConnectionToken(ctx, q, *row.ConnectionID, now); err != nil {
				return err
			}
		}
		if err := s.audit(ctx, q, a, "import.deleted", "import", id,
			map[string]any{"workspace_id": row.WorkspaceID, "source": row.Source, "source_key": row.SourceKey}); err != nil {
			return err
		}
		q.AfterCommit(func() { s.cancelActiveImport(id) })
		return nil
	})
}

// ImportTurn is passed to ImportSource.RunTurn for a single turn of up to 5 minutes.
type ImportTurn struct {
	Service    *Service
	Import     Import
	Connection ImportConnection
	// Token is decrypted for this turn only and cleared when RunTurn returns.
	Token string
	// Actor holds the verified starter rights for this turn, with Via set to "import".
	Actor Actor

	turnID string
	// running ends with the server and with a stop of the import, not with the turn.
	running      context.Context
	madeProgress bool
	accessLost   atomic.Bool
}

// holdLease is for a step that may outlast the turn. It returns the context for
// it and keeps the import locked for d, so that no other turn starts meanwhile.
func (t *ImportTurn) holdLease(d time.Duration) (context.Context, error) {
	err := t.Service.DB.Tx(t.running, func(q *store.Q) error {
		n, err := q.ExecN(t.running, `UPDATE imports SET locked_until = ? WHERE id = ? AND turn_id = ? AND state = ?`,
			t.Service.clock().Add(d).UnixMilli(), t.Import.ID, t.turnID, ImportStateRunning)
		if err == nil && n == 0 {
			return ErrImportStopped
		}
		return err
	})
	return t.running, err
}

// Clock returns the service clock (fakeable in tests).
func (t *ImportTurn) Clock() time.Time { return t.Service.clock() }

// Tx runs fn in a transaction locked against concurrent stop/delete/reclaim of this turn.
// Lock order: workspaces (share) -> imports (lock) -> caller tables (projects, issues, ...).
// Returns ErrImportStopped without committing if this turn is no longer active.
func (t *ImportTurn) Tx(ctx context.Context, fn func(q *store.Q, state *ImportTurnState) error) error {
	var committed *ImportTurnState
	err := t.Service.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", t.Import.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "imports", t.Import.ID); err != nil {
			return err
		}
		row, err := loadImportRow(ctx, q, t.Import.ID)
		if errors.Is(err, errNotFound) {
			return ErrImportStopped
		}
		if err != nil {
			return err
		}
		if row.State != ImportStateRunning || deref(row.TurnID) != t.turnID {
			return ErrImportStopped
		}
		if row.ProjectID != nil && *row.ProjectID != "" {
			acc, err := t.Service.project(ctx, q, t.Actor, *row.ProjectID, canWrite)
			if e := (*Error)(nil); errors.As(err, &e) && e.Status < http.StatusInternalServerError {
				t.accessLost.Store(true)
				return ErrImportStopped
			}
			if err != nil {
				return err
			}
			if acc.Project.WorkspaceID != row.WorkspaceID {
				t.accessLost.Store(true)
				return ErrImportStopped
			}
		}
		counts := fromJSON[map[string]ImportCount](row.CountsRaw)
		if counts == nil {
			counts = map[string]ImportCount{}
		}
		noteCounts := fromJSON[map[string]int64](row.NoteCountsRaw)
		if noteCounts == nil {
			noteCounts = map[string]int64{}
		}
		st := &ImportTurnState{
			turn:       t,
			q:          q,
			projectID:  row.ProjectID,
			sourceName: row.SourceName,
			targetKey:  row.TargetKey,
			mappingRaw: row.MappingRaw,
			placeRaw:   row.PlaceRaw,
			counts:     counts,
			noteCounts: noteCounts,
			progressAt: row.ProgressAt,
		}
		if st.mappingRaw == "" {
			st.mappingRaw = "{}"
		}
		if st.placeRaw == "" {
			st.placeRaw = "{}"
		}
		if err := fn(q, st); err != nil {
			return err
		}
		if !st.dirty {
			return nil
		}
		now := t.Service.clock().UnixMilli()
		if st.madeProgress {
			st.progressAt = now
		}
		countsJSON := toJSON(st.counts)
		noteCountsJSON := toJSON(st.noteCounts)
		if err := q.Exec(ctx, `UPDATE imports
			SET project_id = ?, source_name = ?, target_key = ?, mapping = ?, place = ?, counts = ?, note_counts = ?, progress_at = ?, updated_at = ?
			WHERE id = ? AND state = 'running' AND turn_id = ?`,
			st.projectID, st.sourceName, st.targetKey, st.mappingRaw, st.placeRaw, countsJSON, noteCountsJSON, st.progressAt, now, t.Import.ID, t.turnID); err != nil {
			return err
		}
		committed = st
		q.AfterCommit(func() {
			if committed.madeProgress {
				t.madeProgress = true
			}
			t.Import.ProjectID = committed.projectID
			t.Import.SourceName = committed.sourceName
			t.Import.TargetKey = committed.targetKey
			t.Import.Mapping = json.RawMessage(committed.mappingRaw)
			t.Import.Place = json.RawMessage(committed.placeRaw)
			t.Import.Counts = maps.Clone(committed.counts)
			t.Import.NoteCounts = maps.Clone(committed.noteCounts)
			t.Import.ProgressAt = committed.progressAt
		})
		return nil
	})
	return err
}

// ImportTurnState exposes atomic state, record, and report-note writes inside ImportTurn.Tx.
type ImportTurnState struct {
	turn         *ImportTurn
	q            *store.Q
	projectID    *string
	sourceName   string
	targetKey    string
	mappingRaw   string
	placeRaw     string
	counts       map[string]ImportCount
	noteCounts   map[string]int64
	progressAt   int64
	madeProgress bool
	dirty        bool
}

func (s *ImportTurnState) ProjectID() string              { return deref(s.projectID) }
func (s *ImportTurnState) SourceName() string             { return s.sourceName }
func (s *ImportTurnState) TargetKey() string              { return s.targetKey }
func (s *ImportTurnState) Mapping() json.RawMessage       { return json.RawMessage(s.mappingRaw) }
func (s *ImportTurnState) Place() json.RawMessage         { return json.RawMessage(s.placeRaw) }
func (s *ImportTurnState) Counts() map[string]ImportCount { return maps.Clone(s.counts) }
func (s *ImportTurnState) NoteCounts() map[string]int64   { return maps.Clone(s.noteCounts) }
func (s *ImportTurnState) MadeProgress() bool             { return s.madeProgress }

func (s *ImportTurnState) SetProjectID(id string) {
	s.projectID = optional(id)
	s.dirty = true
}

func (s *ImportTurnState) SetSourceName(name string) {
	s.sourceName = redactImportToken(name, s.turn.Token)
	s.dirty = true
}

func (s *ImportTurnState) SetTargetKey(key string) {
	s.targetKey = redactImportToken(key, s.turn.Token)
	s.dirty = true
}

func (s *ImportTurnState) SetMapping(v any) error {
	raw, err := redactImportJSON(v, s.turn.Token)
	if err != nil {
		return err
	}
	s.mappingRaw = raw
	s.dirty = true
	return nil
}

func (s *ImportTurnState) SetPlace(v any) error {
	raw, err := redactImportJSON(v, s.turn.Token)
	if err != nil {
		return err
	}
	s.placeRaw = raw
	s.dirty = true
	return nil
}

func (s *ImportTurnState) SetCounts(counts map[string]ImportCount) {
	clean := make(map[string]ImportCount, len(counts))
	for k, v := range counts {
		clean[redactImportToken(k, s.turn.Token)] = v
	}
	s.counts = clean
	s.dirty = true
}

func (s *ImportTurnState) MarkProgress() {
	s.madeProgress = true
	s.dirty = true
}

// LookupRecord reads an existing import_records row by unique key.
func (s *ImportTurnState) LookupRecord(ctx context.Context, projectID, kind, externalID string) (ImportRecord, bool, error) {
	var row importRecordRow
	err := s.q.Get(ctx, &row, `SELECT `+importRecordColumns+` FROM import_records
		WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ?`,
		projectID, s.turn.Import.Source, s.turn.Import.SourceSite, kind, redactImportToken(externalID, s.turn.Token))
	if store.NotFound(err) {
		return ImportRecord{}, false, nil
	}
	if err != nil {
		return ImportRecord{}, false, err
	}
	return row.view(), true, nil
}

// PutRecord inserts a new import_records row if (project_id, source, site, kind, external_id) does not exist yet.
// Inserting a new row automatically counts as progress for the 24-hour stall check.
func (s *ImportTurnState) PutRecord(ctx context.Context, in ImportRecordInput) (bool, error) {
	projectID := firstNonEmpty(in.ProjectID, s.ProjectID())
	if projectID == "" || in.Kind == "" || in.ExternalID == "" {
		return false, errors.New("project_id, kind, and external_id are required")
	}
	state := in.State
	if state == "" {
		state = ImportRecordDone
	}
	if !oneOf(state, ImportRecordDone, ImportRecordWaiting, ImportRecordSkipped) {
		return false, errors.New("invalid import record state")
	}
	data := "{}"
	if in.Data != nil {
		raw, err := redactImportJSON(in.Data, s.turn.Token)
		if err != nil {
			return false, err
		}
		data = raw
	}
	now := s.turn.Service.clock().UnixMilli()
	n, err := s.q.ExecN(ctx, `INSERT INTO import_records (id, project_id, source, site, kind, external_id, local_id, state, data, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (project_id, source, site, kind, external_id) DO NOTHING`,
		store.NewID(), projectID, s.turn.Import.Source, s.turn.Import.SourceSite, in.Kind, redactImportToken(in.ExternalID, s.turn.Token), optional(in.LocalID), state, data, now, now)
	if err != nil {
		return false, err
	}
	if n > 0 {
		s.MarkProgress()
		return true, nil
	}
	return false, nil
}

// ResolveRecord fills in local_id on a waiting import_records row and marks it done.
// Resolving a waiting record counts as progress for the 24-hour stall check.
func (s *ImportTurnState) ResolveRecord(ctx context.Context, projectID, kind, externalID, localID string, data any) (bool, error) {
	projectID = firstNonEmpty(projectID, s.ProjectID())
	dataJSON := "{}"
	if data != nil {
		raw, err := redactImportJSON(data, s.turn.Token)
		if err != nil {
			return false, err
		}
		dataJSON = raw
	}
	now := s.turn.Service.clock().UnixMilli()
	n, err := s.q.ExecN(ctx, `UPDATE import_records
		SET local_id = ?, state = ?, data = ?, updated_at = ?
		WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ? AND state = ?`,
		optional(localID), ImportRecordDone, dataJSON, now, projectID, s.turn.Import.Source, s.turn.Import.SourceSite, kind, redactImportToken(externalID, s.turn.Token), ImportRecordWaiting)
	if err != nil {
		return false, err
	}
	if n > 0 {
		s.MarkProgress()
		return true, nil
	}
	return false, nil
}

// AddNote counts a report note in imports.note_counts and stores at most 1,000 rows per reason in import_notes.
func (s *ImportTurnState) AddNote(ctx context.Context, reason, externalID, detail string, data any) (bool, error) {
	reason = strings.TrimSpace(redactImportToken(reason, s.turn.Token))
	if reason == "" {
		return false, errors.New("import note reason is required")
	}
	s.noteCounts[reason]++
	s.dirty = true
	if s.noteCounts[reason] > maxImportNotesPerReason {
		return false, nil
	}
	dataJSON := "{}"
	if data != nil {
		raw, err := redactImportJSON(data, s.turn.Token)
		if err != nil {
			return false, err
		}
		dataJSON = raw
	}
	now := s.turn.Service.clock().UnixMilli()
	if err := s.q.Insert(ctx, "import_notes", "id, import_id, reason, external_id, detail, data, created_at",
		store.NewID(), s.turn.Import.ID, reason,
		redactImportToken(externalID, s.turn.Token),
		redactImportToken(detail, s.turn.Token),
		dataJSON, now); err != nil {
		return false, err
	}
	return true, nil
}

// ResetNotes clears all stored report notes and note counts for this import run.
func (s *ImportTurnState) ResetNotes(ctx context.Context) error {
	if err := s.q.Exec(ctx, `DELETE FROM import_notes WHERE import_id = ?`, s.turn.Import.ID); err != nil {
		return err
	}
	s.noteCounts = map[string]int64{}
	s.dirty = true
	return nil
}

// RunImports sweeps stalled imports and expired tokens, then gives each eligible import at most one turn.
func (s *Service) RunImports(ctx context.Context) error {
	if err := s.SweepImports(ctx); err != nil {
		return err
	}
	seen := map[string]bool{}
	for ctx.Err() == nil {
		id, ran, err := s.runNextImport(ctx, seen)
		if err != nil {
			return err
		}
		if !ran {
			return nil
		}
		seen[id] = true
	}
	return nil
}

// RunNextImport runs one turn for the next eligible import. It returns true when an import was claimed.
func (s *Service) RunNextImport(ctx context.Context) (bool, error) {
	_, ran, err := s.runNextImport(ctx, nil)
	return ran, err
}

// SweepImports stops running or waiting imports that made no progress for 24 hours,
// and deletes tokens that have stayed at rest for 7 days.
func (s *Service) SweepImports(ctx context.Context) error {
	now := s.clock().UnixMilli()
	stallBefore := now - importNoProgressTimeout.Milliseconds()
	var stalled []string
	if err := s.DB.Q().Select(ctx, &stalled, `SELECT id FROM imports
		WHERE state IN ('running', 'waiting') AND progress_at <= ? ORDER BY id`, stallBefore); err != nil {
		return err
	}
	for _, id := range stalled {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.stopStalledImport(ctx, id, stallBefore, now); err != nil {
			return err
		}
	}
	var expiredConns []string
	if err := s.DB.Q().Select(ctx, &expiredConns, `SELECT id FROM import_connections
		WHERE token IS NOT NULL AND token_expires_at IS NOT NULL AND token_expires_at <= ? ORDER BY id`, now); err != nil {
		return err
	}
	for _, connID := range expiredConns {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.expireImportConnectionToken(ctx, connID, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) stopStalledImport(ctx context.Context, id string, stallBefore, now int64) error {
	var stopped bool
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		row, err := loadImportRow(ctx, q, id)
		if errors.Is(err, errNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := q.Lock(ctx, "import_connections", *row.ConnectionID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "imports", id); err != nil {
			return err
		}
		row, err = loadImportRow(ctx, q, id)
		if errors.Is(err, errNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if (row.State != ImportStateRunning && row.State != ImportStateWaiting) || row.ProgressAt > stallBefore {
			return nil
		}
		if err := q.Exec(ctx, `UPDATE imports
			SET state = ?, stop_reason = ?, wait_until = NULL, locked_until = NULL, turn_id = NULL, updated_at = ?
			WHERE id = ?`, ImportStateStopped, ImportStopNoProgress, now, id); err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := syncImportConnectionToken(ctx, q, *row.ConnectionID, now); err != nil {
				return err
			}
		}
		stopped = true
		q.AfterCommit(func() { s.cancelActiveImport(id) })
		return nil
	})
	if err == nil && stopped {
		s.Log.Info("stopped stalled import", "import_id", id, "reason", ImportStopNoProgress)
	}
	return err
}

func (s *Service) takeImport(ctx context.Context, skip map[string]bool) (importRow, bool, error) {
	if ctx.Err() != nil {
		return importRow{}, false, nil
	}
	now := s.clock()
	nowMs := now.UnixMilli()
	var row importRow
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if q.Dialect == store.Postgres {
			if err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(?)`, importAdvisoryLockKey); err != nil {
				return err
			}
		}
		var busy bool
		if err := q.Get(ctx, &busy, `SELECT EXISTS (SELECT 1 FROM imports WHERE locked_until IS NOT NULL AND locked_until > ?)`, nowMs); err != nil {
			return err
		}
		if busy {
			return sql.ErrNoRows
		}
		f := filter{}
		f.add(`state = 'running' OR (state = 'waiting' AND wait_until IS NOT NULL AND wait_until <= ?)`, nowMs)
		f.add(`locked_until IS NULL OR locked_until <= ?`, nowMs)
		if len(skip) > 0 {
			marks := strings.TrimSuffix(strings.Repeat("?, ", len(skip)), ", ")
			args := make([]any, 0, len(skip))
			for id := range skip {
				args = append(args, id)
			}
			f.add(`id NOT IN (`+marks+`)`, args...)
		}
		var id string
		if err := q.Get(ctx, &id, `SELECT id FROM imports WHERE `+f.String()+` ORDER BY COALESCE(last_turn_at, 0), created_at, id LIMIT 1`, f.args...); err != nil {
			return err
		}
		turnID := store.NewID()
		leaseUntil := now.Add(importLeaseDuration).UnixMilli()
		if err := q.Exec(ctx, `UPDATE imports
			SET state = ?, wait_until = NULL, locked_until = ?, turn_id = ?, last_turn_at = ?, updated_at = ?
			WHERE id = ?`, ImportStateRunning, leaseUntil, turnID, nowMs, nowMs, id); err != nil {
			return err
		}
		var err error
		row, err = loadImportRow(ctx, q, id)
		return err
	})
	if store.NotFound(err) {
		return importRow{}, false, nil
	}
	if err != nil {
		return importRow{}, false, err
	}
	return row, true, nil
}

// importStarterActor reconstructs the actor who started (or last resumed) the import
// and verifies they still hold the rights required to run it.
// Returns (actor, true, nil) when allowed, or (zero, false, nil) when rights were lost.
func (s *Service) importStarterActor(ctx context.Context, q *store.Q, row importRow) (Actor, bool, error) {
	if row.StartedBy == nil {
		return Actor{}, false, nil
	}
	var a Actor
	if row.StartedKeyID != nil {
		var err error
		a, err = s.keyActorQ(ctx, q, "k.id = ?", *row.StartedKeyID, "import", "")
		if e := (*Error)(nil); errors.As(err, &e) && e.Status == http.StatusUnauthorized {
			return Actor{}, false, nil
		}
		if err != nil {
			return Actor{}, false, err
		}
		if a.outsideConfined() {
			return Actor{}, false, nil
		}
	} else {
		var u struct {
			ID       string  `db:"id"`
			Name     string  `db:"name"`
			Kind     string  `db:"kind"`
			IsAdmin  bool    `db:"is_admin"`
			PausedAt *int64  `db:"agent_paused_at"`
			ParentAt *int64  `db:"parent_paused_at"`
			AgentTyp *string `db:"agent_type"`
		}
		err := q.Get(ctx, &u, `SELECT u.id, u.name, u.kind, u.is_admin, u.agent_paused_at, p.agent_paused_at AS parent_paused_at, u.agent_type
			FROM users u
			LEFT JOIN users o ON o.id = u.owner_id
			LEFT JOIN users p ON p.id = u.program_of
			LEFT JOIN users po ON po.id = p.owner_id
			WHERE u.id = ?
			  AND u.disabled_at IS NULL
			  AND (u.owner_id IS NULL OR o.disabled_at IS NULL)
			  AND (u.program_of IS NULL OR (p.disabled_at IS NULL AND (p.owner_id IS NULL OR po.disabled_at IS NULL)))`,
			*row.StartedBy)
		if store.NotFound(err) {
			return Actor{}, false, nil
		}
		if err != nil {
			return Actor{}, false, err
		}
		a = Actor{UserID: u.ID, Name: u.Name, Kind: u.Kind, IsAdmin: u.IsAdmin, Via: "import", paused: u.PausedAt != nil || u.ParentAt != nil}
		if u.Kind == "agent" {
			a.AgentID, a.AgentName, a.agentType = u.ID, u.Name, deref(u.AgentTyp)
		}
	}
	role, err := s.workspaceRole(ctx, q, a, row.WorkspaceID, canWrite)
	if e := (*Error)(nil); errors.As(err, &e) && e.Status < http.StatusInternalServerError {
		return Actor{}, false, nil
	}
	if err != nil {
		return Actor{}, false, err
	}
	if err := checkImportOutsideChoice(role, a, row.Outside); err != nil {
		if e := (*Error)(nil); errors.As(err, &e) && e.Status < http.StatusInternalServerError {
			return Actor{}, false, nil
		}
		return Actor{}, false, err
	}
	if row.ProjectID != nil && *row.ProjectID != "" {
		acc, err := s.project(ctx, q, a, *row.ProjectID, canWrite)
		if e := (*Error)(nil); errors.As(err, &e) && e.Status < http.StatusInternalServerError {
			return Actor{}, false, nil
		}
		if err != nil {
			return Actor{}, false, err
		}
		if acc.Project.WorkspaceID != row.WorkspaceID {
			return Actor{}, false, nil
		}
	}
	a.Via = "import"
	return a, true, nil
}

func (s *Service) runNextImport(ctx context.Context, skip map[string]bool) (string, bool, error) {
	row, ok, err := s.takeImport(ctx, skip)
	if err != nil || !ok {
		return "", false, err
	}
	if s.onImportStep != nil {
		s.onImportStep("taken", row.ID)
	}
	turnID := deref(row.TurnID)
	turnDuration := s.importTurnTime
	if turnDuration <= 0 {
		turnDuration = importTurnDuration
	}
	// A stop ends running and with it the turn; the end of the turn leaves running alone.
	running, stopRunning := context.WithCancel(ctx)
	timed, cancel := context.WithTimeout(running, turnDuration)
	s.registerActiveImport(row.ID, stopRunning)
	defer func() {
		s.unregisterActiveImport(row.ID)
		cancel()
		stopRunning()
	}()

	saving := context.WithoutCancel(ctx)
	stopTurn := func(reason string) (string, bool, error) {
		return row.ID, true, s.finishImportTurn(saving, row.ID, turnID, false, false,
			ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: reason}, "", 0)
	}
	releaseTurn := func() (string, bool, error) {
		return row.ID, true, s.finishImportTurn(saving, row.ID, turnID, true, false,
			ImportTurnResult{Outcome: ImportOutcomeContinue}, "", 0)
	}
	turnStillActive := func() (bool, error) {
		cur, err := loadImportRow(saving, s.DB.Q(), row.ID)
		if errors.Is(err, errNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return cur.State == ImportStateRunning && deref(cur.TurnID) == turnID, nil
	}

	// Close the race where StopImport/DeleteImport ran between takeImport commit and registerActiveImport.
	active, err := turnStillActive()
	if err != nil {
		if ctx.Err() != nil {
			return releaseTurn()
		}
		return row.ID, true, errors.Join(err, s.finishImportTurn(saving, row.ID, turnID, true, false,
			ImportTurnResult{Outcome: ImportOutcomeContinue}, "", 0))
	}
	if !active {
		return row.ID, true, nil
	}

	if s.onImportStep != nil {
		s.onImportStep("actor", row.ID)
	}
	actor, allowed, err := s.importStarterActor(timed, s.DB.Q(), row)
	if err != nil {
		if ctx.Err() != nil {
			return releaseTurn()
		}
		if timed.Err() != nil {
			if active, checkErr := turnStillActive(); checkErr == nil && !active {
				return row.ID, true, nil
			}
		}
		return row.ID, true, errors.Join(err, s.finishImportTurn(saving, row.ID, turnID, true, false,
			ImportTurnResult{Outcome: ImportOutcomeContinue}, "", 0))
	}
	if !allowed {
		return stopTurn(ImportStopAccessLost)
	}
	if row.ConnectionID == nil {
		return stopTurn(ImportStopConnectionDeleted)
	}
	if s.onImportStep != nil {
		s.onImportStep("connection", row.ID)
	}
	connRow, err := loadImportConnection(timed, s.DB.Q(), *row.ConnectionID)
	if errors.Is(err, errNotFound) {
		return stopTurn(ImportStopConnectionDeleted)
	}
	if err != nil {
		if ctx.Err() != nil {
			return releaseTurn()
		}
		if timed.Err() != nil {
			if active, checkErr := turnStillActive(); checkErr == nil && !active {
				return row.ID, true, nil
			}
		}
		return row.ID, true, errors.Join(err, s.finishImportTurn(saving, row.ID, turnID, true, false,
			ImportTurnResult{Outcome: ImportOutcomeContinue}, "", 0))
	}
	nowMs := s.clock().UnixMilli()
	if connRow.Token == nil || *connRow.Token == "" {
		return stopTurn(ImportStopTokenMissing)
	}
	if connRow.TokenExpiresAt != nil && *connRow.TokenExpiresAt <= nowMs {
		_ = s.expireImportConnectionToken(saving, connRow.ID, nowMs)
		return stopTurn(ImportStopTokenMissing)
	}
	token, err := s.unsealImportToken(connRow.ID, *connRow.Token)
	if err != nil {
		s.Log.Error("could not decrypt import token", "import_id", row.ID, "connection_id", connRow.ID)
		return stopTurn(ImportStopTokenMissing)
	}
	src := s.importSource(row.Source)
	if src == nil {
		return stopTurn(ImportStopSourceMissing)
	}

	connTokenVersion := connRow.TokenVersion
	turn := &ImportTurn{
		Service:    s,
		Import:     row.view(),
		Connection: connRow.view(),
		Token:      token,
		Actor:      actor,
		turnID:     turnID,
		running:    running,
	}
	turn.Connection.token = nil

	res := callImportSource(timed, src, turn)
	turn.Token = ""
	if turn.accessLost.Load() {
		res = ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopAccessLost}
	}

	shuttingDown := ctx.Err() != nil
	turnExpired := !shuttingDown && timed.Err() != nil
	if res.Err != nil && !(shuttingDown && importTurnUnfinished(res, true)) && !errors.Is(res.Err, ErrImportStopped) {
		s.Log.Warn("import turn returned error", "import_id", row.ID, "source", row.Source,
			"outcome", res.Outcome, "reason", cleanImportReason(res.StopReason, token),
			"err", redactImportToken(res.Err.Error(), token))
	}
	if err := s.finishImportTurn(saving, row.ID, turnID, shuttingDown, turnExpired, res, token, connTokenVersion); err != nil {
		return row.ID, true, err
	}
	return row.ID, true, nil
}

func importTurnUnfinished(res ImportTurnResult, shuttingDown bool) bool {
	if res.Outcome == "" || res.Outcome == ImportOutcomeContinue {
		return true
	}
	if res.Outcome != ImportOutcomeFail {
		return false
	}
	return errors.Is(res.Err, context.DeadlineExceeded) || (shuttingDown && errors.Is(res.Err, context.Canceled))
}

func callImportSource(ctx context.Context, src ImportSource, turn *ImportTurn) (res ImportTurnResult) {
	defer func() {
		if v := recover(); v != nil {
			res = ImportTurnResult{
				Outcome:    ImportOutcomeFail,
				StopReason: ImportStopFailed,
				Err:        fmt.Errorf("panic in import source: %s\n%s", redactImportToken(fmt.Sprint(v), turn.Token), redactImportToken(string(debug.Stack()), turn.Token)),
			}
		}
	}()
	return src.RunTurn(ctx, turn)
}

func (s *Service) finishImportTurn(ctx context.Context, id, turnID string, shuttingDown, turnExpired bool, res ImportTurnResult, token string, connTokenVersion int64) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		row, err := loadImportRow(ctx, q, id)
		if errors.Is(err, errNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.ConnectionID != nil {
			if err := q.Lock(ctx, "import_connections", *row.ConnectionID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "imports", id); err != nil {
			return err
		}
		row, err = loadImportRow(ctx, q, id)
		if errors.Is(err, errNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.State != ImportStateRunning || deref(row.TurnID) != turnID {
			return nil
		}
		now := s.clock()
		nowMs := now.UnixMilli()
		unfinished := importTurnUnfinished(res, shuttingDown)
		if shuttingDown && unfinished {
			return q.Exec(ctx, `UPDATE imports SET locked_until = NULL, turn_id = NULL, updated_at = ? WHERE id = ? AND turn_id = ?`,
				nowMs, id, turnID)
		}
		outcome := res.Outcome
		if turnExpired && unfinished {
			outcome = ImportOutcomeContinue
		}
		stalled := nowMs-row.ProgressAt >= importNoProgressTimeout.Milliseconds()
		switch outcome {
		case ImportOutcomeContinue:
			if stalled {
				return s.endImportRow(ctx, q, row, ImportStateStopped, ImportStopNoProgress, nil, nil, nowMs)
			}
			return q.Exec(ctx, `UPDATE imports SET state = ?, wait_until = NULL, locked_until = NULL, turn_id = NULL, updated_at = ? WHERE id = ? AND turn_id = ?`,
				ImportStateRunning, nowMs, id, turnID)
		case ImportOutcomeWait:
			if stalled {
				return s.endImportRow(ctx, q, row, ImportStateStopped, ImportStopNoProgress, nil, nil, nowMs)
			}
			until := res.WaitUntil
			if until.IsZero() {
				wait := res.RetryAfter
				if wait <= 0 {
					wait = importDefaultWait
				}
				until = now.Add(wait)
			}
			if until.Before(now) {
				until = now
			}
			return q.Exec(ctx, `UPDATE imports SET state = ?, wait_until = ?, locked_until = NULL, turn_id = NULL, updated_at = ? WHERE id = ? AND turn_id = ?`,
				ImportStateWaiting, until.UnixMilli(), nowMs, id, turnID)
		case ImportOutcomeStop:
			return s.endImportRow(ctx, q, row, ImportStateStopped, cleanImportReason(res.StopReason, token), nil, nil, nowMs)
		case ImportOutcomeDone:
			return s.endImportRow(ctx, q, row, ImportStateDone, "", &nowMs, &connTokenVersion, nowMs)
		default:
			return s.endImportRow(ctx, q, row, ImportStateFailed, cleanImportReason(res.StopReason, token), &nowMs, nil, nowMs)
		}
	})
}

func (s *Service) endImportRow(ctx context.Context, q *store.Q, row importRow, state, reason string, finishedAt, tokenVersion *int64, nowMs int64) error {
	if err := q.Exec(ctx, `UPDATE imports
		SET state = ?, stop_reason = ?, wait_until = NULL, locked_until = NULL, turn_id = NULL, finished_at = ?, token_version = ?, updated_at = ?
		WHERE id = ?`, state, reason, finishedAt, tokenVersion, nowMs, row.ID); err != nil {
		return err
	}
	if row.ConnectionID != nil {
		return syncImportConnectionToken(ctx, q, *row.ConnectionID, nowMs)
	}
	return nil
}
