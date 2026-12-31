package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	errorTokenPrefix     = "kura_err_"
	selfErrorTokenPrefix = "self:"
	selfErrorSourceName  = "Kura"
	maxErrorBodyBytes    = 64 << 10
	maxErrorTitleRunes   = 300
	defaultErrorPerHour  = 10
	maxErrorPerHour      = 100
	maxErrorReqPerMinute = 60
	maxBadErrorPerMinute = 60
	maxErrorURLBytes     = 500
	maxErrorFingerprint  = 200
)

// ErrorSource is a configured webhook source that turns incoming errors into issues.
type ErrorSource struct {
	ID           string  `db:"id" json:"id"`
	ProjectID    string  `db:"project_id" json:"project_id"`
	Name         string  `db:"name" json:"name"`
	TokenPrefix  string  `db:"token_prefix" json:"token_prefix"`
	Enabled      bool    `db:"enabled" json:"enabled"`
	MaxPerHour   int64   `db:"max_per_hour" json:"max_per_hour"`
	DroppedCount int64   `db:"dropped_count" json:"dropped_count"`
	DroppedSince *int64  `db:"dropped_since" json:"dropped_since"`
	DroppedNote  string  `db:"-" json:"dropped_note"`
	CreatedBy    *string `db:"created_by" json:"created_by"`
	CreatedAt    int64   `db:"created_at" json:"created_at"`
	LastUsedAt   *int64  `db:"last_used_at" json:"last_used_at"`
}

func (es *ErrorSource) fill() {
	switch es.DroppedCount {
	case 0:
		es.DroppedNote = ""
	case 1:
		es.DroppedNote = "1 new error was left out because the hourly limit was reached"
	default:
		es.DroppedNote = fmt.Sprintf("%d new errors were left out because the hourly limit was reached", es.DroppedCount)
	}
}

type ErrorSourceInput struct {
	Name       *string `json:"name,omitempty"`
	Enabled    *bool   `json:"enabled,omitempty"`
	MaxPerHour *int64  `json:"max_per_hour,omitempty"`
}

type CreatedErrorSource struct {
	Source ErrorSource `json:"source"`
	Token  string      `json:"token"`
	URL    string      `json:"url"`
}

// IssueError describes error aggregation metadata attached to an issue.
type IssueError struct {
	SourceID    *string `db:"source_id" json:"source_id"`
	SourceName  string  `db:"source_name" json:"source_name"`
	Fingerprint string  `db:"fingerprint" json:"fingerprint"`
	Level       string  `db:"level" json:"level" enum:"error,warning"`
	Count       int64   `db:"count" json:"count"`
	FirstAt     int64   `db:"first_at" json:"first_at"`
	LastAt      int64   `db:"last_at" json:"last_at"`
	Version     string  `db:"version" json:"version"`
}

// ErrorIngestResult is returned by POST /api/v1/errors.
type ErrorIngestResult struct {
	Status string `json:"status" enum:"created,updated,reopened,limited,ignored"`
	ID     string `json:"id,omitempty"`
	Key    string `json:"key,omitempty"`
	Count  int64  `json:"count,omitempty"`
}

type parsedErrorEvent struct {
	title       string
	fingerprint string
	body        string
	url         string
	level       string
	ignored     bool
}

var (
	uuidRe    = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	hexPrefRe = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`)
	hexTokRe  = regexp.MustCompile(`(?i)\b[0-9a-f]{7,}\b`)
	digitRe   = regexp.MustCompile(`[0-9]+`)
)

func newErrorToken() (token, prefix, hash string, err error) {
	var raw [32]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", "", err
	}
	token = errorTokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	prefix = token[:min(len(token), 14)]
	return token, prefix, hashToken(token), nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeErrorTitle(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = uuidRe.ReplaceAllString(s, "#")
	s = hexPrefRe.ReplaceAllString(s, "#")
	s = hexTokRe.ReplaceAllStringFunc(s, func(tok string) string {
		if strings.ContainsAny(tok, "0123456789") {
			return "#"
		}
		return tok
	})
	s = digitRe.ReplaceAllString(s, "#")
	return strings.Join(strings.Fields(s), " ")
}

func errorFingerprint(explicit, title string) string {
	if fp := strings.TrimSpace(explicit); fp != "" {
		clean, _ := line("fingerprint", fp, 1, maxErrorFingerprint)
		return "fp:" + sha256Hex(strings.ToLower(clean))
	}
	return "title:" + sha256Hex(normalizeErrorTitle(title))
}

func cleanErrorURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxErrorURLBytes {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	s := u.String()
	if strings.ContainsAny(s, "\r\n\t\x00 ") || len(s) > maxErrorURLBytes {
		return ""
	}
	return s
}

func formatErrorBody(body, rawURL, level, sourceName string) (string, error) {
	if len(body) > maxErrorBodyBytes {
		return "", fail(http.StatusRequestEntityTooLarge, "too_large", "Error body must be at most 64 KB")
	}
	var meta strings.Builder
	fmt.Fprintf(&meta, "Level: %s\nSource: %s", level, sourceName)
	if safeURL := cleanErrorURL(rawURL); safeURL != "" {
		fmt.Fprintf(&meta, "\nURL: %s", safeURL)
	}
	content := meta.String()
	if strings.TrimSpace(body) != "" {
		content += "\n\n" + body
	}
	return safeCodeBlock("text", content), nil
}

// parseErrorPayload decodes Kura's native JSON format as well as Uptime Kuma
// and Better Stack incident webhook payloads using known field mappings.
func parseErrorPayload(raw []byte) (parsedErrorEvent, error) {
	var p struct {
		Title       string `json:"title"`
		Fingerprint string `json:"fingerprint"`
		Body        string `json:"body"`
		URL         string `json:"url"`
		Level       string `json:"level"`
		// Uptime Kuma default webhook payload.
		Msg       string `json:"msg"`
		Heartbeat *struct {
			Status int    `json:"status"`
			Msg    string `json:"msg"`
			Time   string `json:"time"`
		} `json:"heartbeat"`
		Monitor *struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"monitor"`
		// Better Stack incident webhook payload.
		Event string `json:"event"`
		Data  *struct {
			Type       string `json:"type"`
			Attributes struct {
				Name       string `json:"name"`
				URL        string `json:"url"`
				Cause      string `json:"cause"`
				StartedAt  string `json:"started_at"`
				HTTPMethod string `json:"http_method"`
			} `json:"attributes"`
		} `json:"data"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(&p); err != nil {
		return parsedErrorEvent{}, invalid("Request body must be valid JSON")
	}
	ev := parsedErrorEvent{
		title:       p.Title,
		fingerprint: p.Fingerprint,
		body:        p.Body,
		url:         p.URL,
		level:       strings.ToLower(strings.TrimSpace(p.Level)),
	}
	switch {
	case ev.title != "":
	case p.Heartbeat != nil && p.Monitor != nil:
		if p.Heartbeat.Status == 1 {
			return parsedErrorEvent{ignored: true}, nil
		}
		state := "DOWN"
		ev.level = "error"
		if p.Heartbeat.Status == 2 {
			state = "PENDING"
			ev.level = "warning"
		}
		ev.title = strings.TrimSpace(p.Monitor.Name + " " + state + " " + firstNonEmpty(p.Heartbeat.Msg, p.Msg))
		if p.Monitor.ID > 0 && ev.fingerprint == "" {
			ev.fingerprint = "uptime-kuma:" + strconv.FormatInt(p.Monitor.ID, 10)
		}
		if ev.url == "" {
			ev.url = p.Monitor.URL
		}
		if ev.body == "" {
			ev.body = firstNonEmpty(p.Heartbeat.Msg, p.Msg)
			if p.Heartbeat.Time != "" {
				ev.body += "\nTime: " + p.Heartbeat.Time
			}
		}
	case p.Data != nil && p.Data.Type == "incident":
		if oneOf(strings.ToLower(p.Event), "resolved", "acknowledged", "commented") {
			return parsedErrorEvent{ignored: true}, nil
		}
		attr := p.Data.Attributes
		ev.title = attr.Name
		if attr.Cause != "" {
			ev.title = firstNonEmpty(attr.Name+": "+attr.Cause, attr.Cause)
		}
		if ev.fingerprint == "" && (attr.Name != "" || attr.URL != "") {
			ev.fingerprint = "betterstack:" + attr.Name + ":" + attr.URL
		}
		if ev.url == "" {
			ev.url = attr.URL
		}
		if ev.body == "" {
			ev.body = strings.TrimSpace(strings.Join([]string{attr.Cause, attr.HTTPMethod, attr.StartedAt}, "\n"))
		}
		ev.level = "error"
	}
	if ev.level == "" {
		ev.level = "error"
	}
	if !oneOf(ev.level, "error", "warning") {
		return parsedErrorEvent{}, invalid("level must be error or warning")
	}
	if len(ev.body) > maxErrorBodyBytes {
		return parsedErrorEvent{}, fail(http.StatusRequestEntityTooLarge, "too_large", "Error body must be at most 64 KB")
	}
	cleanTitle, err := line("title", ev.title, 1, 10_000)
	if err != nil {
		return parsedErrorEvent{}, invalid("title is required")
	}
	ev.title = cutRunes(cleanTitle, maxErrorTitleRunes)
	return ev, nil
}

func isSelfErrorSource(tokenPrefix, tokenHash string) bool {
	return tokenPrefix == "" && strings.HasPrefix(tokenHash, selfErrorTokenPrefix)
}

func isSelfErrorIssue(ctx context.Context, q *store.Q, issueID string) (bool, error) {
	var ok bool
	err := q.Get(ctx, &ok, `SELECT EXISTS (
		SELECT 1 FROM error_issues ei
		JOIN error_sources es ON es.id = ei.source_id
		WHERE ei.issue_id = ? AND es.token_prefix = '' AND es.token_hash LIKE 'self:%'
	)`, issueID)
	return ok, err
}

func ensureSelfErrorSource(ctx context.Context, q *store.Q, projectID string, now int64) (id string, maxPerHour int64, err error) {
	tokenHash := selfErrorTokenPrefix + projectID
	if err := q.Exec(ctx, `INSERT INTO error_sources (id, project_id, name, token_hash, token_prefix, enabled, max_per_hour, created_by, created_at)
		VALUES (?, ?, ?, ?, '', TRUE, ?, NULL, ?) ON CONFLICT (token_hash) DO NOTHING`,
		store.NewID(), projectID, selfErrorSourceName, tokenHash, defaultErrorPerHour, now); err != nil {
		return "", 0, err
	}
	var row struct {
		ID         string `db:"id"`
		MaxPerHour int64  `db:"max_per_hour"`
	}
	if err := q.Get(ctx, &row, `SELECT id, max_per_hour FROM error_sources WHERE token_hash = ?`, tokenHash); err != nil {
		return "", 0, err
	}
	return row.ID, row.MaxPerHour, nil
}

// ErrorSources lists configured error sources for a project. Requires manage rights in a browser session.
func (s *Service) ErrorSources(ctx context.Context, a Actor, projectID string) ([]ErrorSource, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canManage); err != nil {
		return nil, err
	}
	out := []ErrorSource{}
	if err := q.Select(ctx, &out, `SELECT id, project_id, name, token_prefix, enabled, max_per_hour, dropped_count, dropped_since, created_by, created_at, last_used_at
		FROM error_sources WHERE project_id = ? AND NOT (token_prefix = '' AND token_hash LIKE 'self:%') ORDER BY created_at, id`, projectID); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].fill()
	}
	return out, nil
}

// CreateErrorSource creates a new error source and returns its token once.
func (s *Service) CreateErrorSource(ctx context.Context, a Actor, projectID string, in ErrorSourceInput) (CreatedErrorSource, error) {
	if err := a.Person(); err != nil {
		return CreatedErrorSource{}, err
	}
	if in.Name == nil {
		return CreatedErrorSource{}, invalid("name is required")
	}
	name, err := line("name", *in.Name, 1, 100)
	if err != nil {
		return CreatedErrorSource{}, err
	}
	maxPerHour := int64(defaultErrorPerHour)
	if in.MaxPerHour != nil {
		if *in.MaxPerHour < 1 || *in.MaxPerHour > maxErrorPerHour {
			return CreatedErrorSource{}, invalid("max_per_hour must be between 1 and 100")
		}
		maxPerHour = *in.MaxPerHour
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	token, prefix, hash, err := newErrorToken()
	if err != nil {
		return CreatedErrorSource{}, err
	}
	var src ErrorSource
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canManage)
		if err != nil {
			return err
		}
		if acc.Project.ArchivedAt != nil {
			return fail(http.StatusConflict, "archived", "The project is archived")
		}
		now := s.clock().UnixMilli()
		src = ErrorSource{
			ID: store.NewID(), ProjectID: projectID, Name: name, TokenPrefix: prefix,
			Enabled: enabled, MaxPerHour: maxPerHour, CreatedBy: &a.UserID, CreatedAt: now,
		}
		if err := q.Insert(ctx, "error_sources", "id, project_id, name, token_hash, token_prefix, enabled, max_per_hour, created_by, created_at",
			src.ID, src.ProjectID, src.Name, hash, src.TokenPrefix, src.Enabled, src.MaxPerHour, src.CreatedBy, src.CreatedAt); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "error_source.created", "project", projectID, map[string]any{"source_id": src.ID, "name": src.Name})
	})
	if err != nil {
		return CreatedErrorSource{}, err
	}
	return CreatedErrorSource{Source: src, Token: token, URL: s.Cfg.BaseURL + "/api/v1/errors/" + token}, nil
}

// UpdateErrorSource updates name, enabled flag, or hourly limit of an error source.
func (s *Service) UpdateErrorSource(ctx context.Context, a Actor, id string, in ErrorSourceInput) (ErrorSource, error) {
	if err := a.Person(); err != nil {
		return ErrorSource{}, err
	}
	var src ErrorSource
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var row struct {
			ErrorSource
			TokenHash string `db:"token_hash"`
		}
		if err := q.Get(ctx, &row, `SELECT id, project_id, name, token_prefix, token_hash, enabled, max_per_hour, dropped_count, dropped_since, created_by, created_at, last_used_at
			FROM error_sources WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		if isSelfErrorSource(row.TokenPrefix, row.TokenHash) {
			return errNotFound
		}
		src = row.ErrorSource
		if _, err := s.project(ctx, q, a, src.ProjectID, canManage); err != nil {
			return err
		}
		if in.Name != nil {
			name, err := line("name", *in.Name, 1, 100)
			if err != nil {
				return err
			}
			src.Name = name
		}
		if in.Enabled != nil {
			src.Enabled = *in.Enabled
		}
		if in.MaxPerHour != nil {
			if *in.MaxPerHour < 1 || *in.MaxPerHour > maxErrorPerHour {
				return invalid("max_per_hour must be between 1 and 100")
			}
			src.MaxPerHour = *in.MaxPerHour
		}
		if err := q.Exec(ctx, `UPDATE error_sources SET name = ?, enabled = ?, max_per_hour = ? WHERE id = ?`,
			src.Name, src.Enabled, src.MaxPerHour, src.ID); err != nil {
			return err
		}
		src.fill()
		return s.audit(ctx, q, a, "error_source.updated", "project", src.ProjectID, map[string]any{"source_id": src.ID, "enabled": src.Enabled})
	})
	return src, err
}

// DeleteErrorSource removes an error source. Existing error issues remain.
func (s *Service) DeleteErrorSource(ctx context.Context, a Actor, id string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var row struct {
			ProjectID   string `db:"project_id"`
			TokenPrefix string `db:"token_prefix"`
			TokenHash   string `db:"token_hash"`
		}
		if err := q.Get(ctx, &row, `SELECT project_id, token_prefix, token_hash FROM error_sources WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		if isSelfErrorSource(row.TokenPrefix, row.TokenHash) {
			return errNotFound
		}
		if _, err := s.project(ctx, q, a, row.ProjectID, canManage); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM error_sources WHERE id = ?`, id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "error_source.deleted", "project", row.ProjectID, map[string]any{"source_id": id})
	})
}

var errBadErrorToken = fail(http.StatusUnauthorized, "unauthenticated", "The error token is not valid")

type errorTxInput struct {
	sourceID    string
	maxPerHour  int64
	fingerprint string
	title       string
	desc        string
	level       string
	version     string
	now         int64
	self        *reportTarget
}

func (s *Service) recordErrorInTx(ctx context.Context, q *store.Q, p Project, in errorTxInput) (ErrorIngestResult, error) {
	var existing struct {
		IssueID    string  `db:"issue_id"`
		Number     int64   `db:"number"`
		StatusID   string  `db:"status_id"`
		AssigneeID *string `db:"assignee_id"`
		Count      int64   `db:"count"`
		Level      string  `db:"level"`
		Version    string  `db:"version"`
		ResolvedAt *int64  `db:"resolved_at"`
		DeletedAt  *int64  `db:"deleted_at"`
	}
	err := q.Get(ctx, &existing, `SELECT ei.issue_id, i.number, i.status_id, i.assignee_id, ei.count, ei.level, ei.version, i.resolved_at, i.deleted_at
		FROM error_issues ei JOIN issues i ON i.id = ei.issue_id
		WHERE ei.project_id = ? AND ei.fingerprint = ?`, p.ID, in.fingerprint)
	if err == nil {
		nextCount := existing.Count + 1
		nextLevel := existing.Level
		if in.level == "error" {
			nextLevel = "error"
		}
		nextVersion := existing.Version
		if in.self != nil && shouldAdvanceErrorVersion(existing.Version, in.version) {
			nextVersion = in.version
		}
		if err := q.Exec(ctx, `UPDATE error_issues SET count = ?, last_at = ?, level = ?, source_id = ?, version = ? WHERE issue_id = ?`,
			nextCount, in.now, nextLevel, in.sourceID, nextVersion, existing.IssueID); err != nil {
			return ErrorIngestResult{}, err
		}
		if err := q.Exec(ctx, `UPDATE error_sources SET last_used_at = ? WHERE id = ?`, in.now, in.sourceID); err != nil {
			return ErrorIngestResult{}, err
		}
		status := "updated"
		reopen := existing.DeletedAt == nil && existing.ResolvedAt != nil
		if in.self != nil {
			reopen = reopen && isNewerErrorVersion(existing.Version, in.version)
		}
		if reopen {
			issueCtx := ctx
			actor := systemActor
			var reopenStatus string
			var nextAssignee *string
			if in.self != nil {
				issueCtx = withoutAction(withoutSubject(ctx))
				actor = reportSetter(*in.self)
				reopenStatus, _, err = reportStatusAndType(issueCtx, q, p.ID, "broken")
				if err != nil {
					return ErrorIngestResult{}, err
				}
				nextAssignee = optional(in.self.AgentID)
				if err := q.Exec(issueCtx, `UPDATE issues SET status_id = ?, assignee_id = ?, resolved_at = NULL, updated_at = ? WHERE id = ?`,
					reopenStatus, nextAssignee, in.now, existing.IssueID); err != nil {
					return ErrorIngestResult{}, err
				}
			} else {
				reopenStatus, err = openStatus(ctx, q, p.ID)
				if err != nil {
					return ErrorIngestResult{}, err
				}
				if err := q.Exec(ctx, `UPDATE issues SET status_id = ?, resolved_at = NULL, updated_at = ? WHERE id = ?`,
					reopenStatus, in.now, existing.IssueID); err != nil {
					return ErrorIngestResult{}, err
				}
			}
			cmID := store.NewID()
			cmBody := fmt.Sprintf("This error happened again (occurrence #%d).", nextCount)
			if in.self != nil && in.version != "" {
				cmBody = fmt.Sprintf("This error happened again in version %s (occurrence #%d).", in.version, nextCount)
			}
			if err := q.Insert(issueCtx, "comments", "id, issue_id, author_id, body, created_at", cmID, existing.IssueID, nil, cmBody, in.now); err != nil {
				return ErrorIngestResult{}, err
			}
			if err := q.IndexDoc(issueCtx, store.SearchDoc{Kind: "comment", ID: cmID, WorkspaceID: p.WorkspaceID, ProjectID: &p.ID, IssueID: &existing.IssueID, Body: cmBody}); err != nil {
				return ErrorIngestResult{}, err
			}
			re := issueEvent(p, existing.IssueID, "issue.reopened").changed("status_id", &existing.StatusID, &reopenStatus)
			if in.self != nil && deref(existing.AssigneeID) != deref(nextAssignee) {
				re = re.changed("assignee_id", existing.AssigneeID, nextAssignee)
			}
			re.Quiet = true
			if err := s.record(issueCtx, q, actor, re); err != nil {
				return ErrorIngestResult{}, err
			}
			if in.self != nil && nextAssignee != nil {
				if err := s.watch(issueCtx, q, *nextAssignee, &existing.IssueID, nil); err != nil {
					return ErrorIngestResult{}, err
				}
				is, err := loadIssue(issueCtx, q, existing.IssueID)
				if err != nil {
					return ErrorIngestResult{}, err
				}
				if is.AssigneeID != nil {
					if err := s.assignAgent(issueCtx, q, actor, p, &is); err != nil {
						return ErrorIngestResult{}, err
					}
				}
			}
			if err := s.refreshBlockedJobs(issueCtx, q, existing.IssueID); err != nil {
				return ErrorIngestResult{}, err
			}
			status = "reopened"
		}
		return ErrorIngestResult{Status: status, ID: existing.IssueID, Key: issueKey(p.Key, existing.Number), Count: nextCount}, nil
	}
	if !store.NotFound(err) {
		return ErrorIngestResult{}, err
	}

	// New fingerprint: enforce per-source hourly cap.
	var createdLastHour int64
	if err := q.Get(ctx, &createdLastHour, `SELECT COUNT(*) FROM error_issues WHERE source_id = ? AND first_at > ?`,
		in.sourceID, in.now-time.Hour.Milliseconds()); err != nil {
		return ErrorIngestResult{}, err
	}
	if createdLastHour >= in.maxPerHour {
		if err := q.Exec(ctx, `UPDATE error_sources SET dropped_count = dropped_count + 1, dropped_since = COALESCE(dropped_since, ?), last_used_at = ? WHERE id = ?`,
			in.now, in.now, in.sourceID); err != nil {
			return ErrorIngestResult{}, err
		}
		return ErrorIngestResult{Status: "limited"}, nil
	}

	priority := "high"
	if in.level == "warning" {
		priority = "medium"
	}
	var issueID string
	var number int64
	if in.self != nil {
		is, err := s.createConfinedIssue(ctx, q, *in.self, "broken", in.title, in.desc, priority)
		if err != nil {
			return ErrorIngestResult{}, err
		}
		issueID, number = is.ID, is.Number
	} else {
		statusID, err := openStatus(ctx, q, p.ID)
		if err != nil {
			return ErrorIngestResult{}, err
		}
		var typeID string
		if err := q.Get(ctx, &typeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard'
			ORDER BY CASE WHEN LOWER(name) = 'bug' THEN 0 ELSE 1 END, rank, id LIMIT 1`, p.ID); err != nil {
			return ErrorIngestResult{}, err
		}
		if err := q.Get(ctx, &number, `UPDATE projects SET next_issue_number = next_issue_number + 1 WHERE id = ? RETURNING next_issue_number - 1`, p.ID); err != nil {
			return ErrorIngestResult{}, err
		}
		rank, err := nextRank(ctx, q, "issues", "project_id = ?", p.ID)
		if err != nil {
			return ErrorIngestResult{}, err
		}
		issueID = store.NewID()
		if err := q.Insert(ctx, "issues", `id, project_id, number, type_id, status_id, title, description, priority, rank, revision, outside, created_at, updated_at`,
			issueID, p.ID, number, typeID, statusID, in.title, in.desc, priority, rank, 1, true, in.now, in.now); err != nil {
			return ErrorIngestResult{}, err
		}
		is := Issue{ID: issueID, ProjectID: p.ID, Number: number, Title: in.title, Description: in.desc}
		if err := indexIssue(ctx, q, p, is); err != nil {
			return ErrorIngestResult{}, err
		}
		ce := issueEvent(p, issueID, "issue.created")
		ce.Quiet = true
		if err := s.record(ctx, q, systemActor, ce); err != nil {
			return ErrorIngestResult{}, err
		}
	}
	if err := q.Insert(ctx, "error_issues", "issue_id, project_id, source_id, fingerprint, level, count, first_at, last_at, version",
		issueID, p.ID, in.sourceID, in.fingerprint, in.level, 1, in.now, in.now, in.version); err != nil {
		return ErrorIngestResult{}, err
	}
	if err := q.Exec(ctx, `UPDATE error_sources SET last_used_at = ? WHERE id = ?`, in.now, in.sourceID); err != nil {
		return ErrorIngestResult{}, err
	}
	return ErrorIngestResult{Status: "created", ID: issueID, Key: issueKey(p.Key, number), Count: 1}, nil
}

// ReceiveError ingests an error webhook using its source token without revealing
// whether a project or source exists.
func (s *Service) ReceiveError(ctx context.Context, token, ip string, raw []byte) (ErrorIngestResult, error) {
	nowTime := s.clock()
	badKey := limit{key: "err:bad:" + addressKey(ip), max: maxBadErrorPerMinute}
	badAttempt := func() (ErrorIngestResult, error) {
		if _, limitErr := s.errorLimits.takeAt(nowTime, badKey); limitErr != nil {
			return ErrorIngestResult{}, limitErr
		}
		return ErrorIngestResult{}, errBadErrorToken
	}
	if !strings.HasPrefix(token, errorTokenPrefix) || len(token) < len(errorTokenPrefix)+16 || len(token) > 128 {
		return badAttempt()
	}
	hash := hashToken(token)
	var src struct {
		ID          string `db:"id"`
		ProjectID   string `db:"project_id"`
		WorkspaceID string `db:"workspace_id"`
		Name        string `db:"name"`
		Enabled     bool   `db:"enabled"`
		MaxPerHour  int64  `db:"max_per_hour"`
		ArchivedAt  *int64 `db:"archived_at"`
	}
	if err := s.DB.Q().Get(ctx, &src, `SELECT es.id, es.project_id, p.workspace_id, es.name, es.enabled, es.max_per_hour, p.archived_at
		FROM error_sources es JOIN projects p ON p.id = es.project_id
		WHERE es.token_hash = ?`, hash); store.NotFound(err) {
		return badAttempt()
	} else if err != nil {
		return ErrorIngestResult{}, err
	}
	if !src.Enabled || src.ArchivedAt != nil {
		return badAttempt()
	}
	if _, err := s.errorLimits.takeAt(nowTime, limit{key: "err:src:" + src.ID, max: maxErrorReqPerMinute}); err != nil {
		return ErrorIngestResult{}, err
	}
	ev, err := parseErrorPayload(raw)
	if err != nil {
		return ErrorIngestResult{}, err
	}
	if ev.ignored {
		return ErrorIngestResult{Status: "ignored"}, nil
	}
	fp := errorFingerprint(ev.fingerprint, ev.title)
	desc, err := formatErrorBody(ev.body, ev.url, ev.level, src.Name)
	if err != nil {
		return ErrorIngestResult{}, err
	}

	var out ErrorIngestResult
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockWork(ctx, q, src.WorkspaceID, src.ProjectID); err != nil {
			return err
		}
		var live struct {
			Enabled    bool   `db:"enabled"`
			MaxPerHour int64  `db:"max_per_hour"`
			ArchivedAt *int64 `db:"archived_at"`
		}
		if err := q.Get(ctx, &live, `SELECT es.enabled, es.max_per_hour, p.archived_at
			FROM error_sources es JOIN projects p ON p.id = es.project_id WHERE es.id = ?`, src.ID); store.NotFound(err) {
			return errBadErrorToken
		} else if err != nil {
			return err
		}
		if !live.Enabled || live.ArchivedAt != nil {
			return errBadErrorToken
		}
		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, src.ProjectID); err != nil {
			return err
		}
		out, err = s.recordErrorInTx(ctx, q, p, errorTxInput{
			sourceID:    src.ID,
			maxPerHour:  live.MaxPerHour,
			fingerprint: fp,
			title:       ev.title,
			desc:        desc,
			level:       ev.level,
			now:         nowTime.UnixMilli(),
		})
		return err
	})
	return out, err
}

// AcceptOutsideIssue clears the outside marks on an issue: the one of a stranger's text,
// and the one of an issue that a job on such a text made. Only a signed-in person may.
func (s *Service) AcceptOutsideIssue(ctx context.Context, a Actor, ref string) (IssueDetail, error) {
	if err := a.Person(); err != nil {
		return IssueDetail{}, err
	}
	var issueID string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		issueID = is.ID
		var outside bool
		if err := q.Get(ctx, &outside, `SELECT outside OR from_outside_job FROM issues WHERE id = ?`, is.ID); err != nil {
			return err
		}
		if !outside {
			return nil
		}
		now := s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE issues SET outside = FALSE, from_outside_job = FALSE, updated_at = ? WHERE id = ?`, now, is.ID); err != nil {
			return err
		}
		return s.record(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.updated").changed("outside", new("true"), new("false")))
	})
	if err != nil {
		return IssueDetail{}, err
	}
	return s.Issue(ctx, a, issueID)
}

func unacceptedErrorIssue(ctx context.Context, q *store.Q, issueID string) (bool, error) {
	var ok bool
	return ok, q.Get(ctx, &ok, `SELECT EXISTS (SELECT 1 FROM issues i JOIN error_issues ei ON ei.issue_id = i.id WHERE i.id = ? AND i.outside)`, issueID)
}

func latestIssueError(ctx context.Context, q *store.Q, issueID string) (*IssueError, error) {
	var e IssueError
	err := q.Get(ctx, &e, `SELECT ei.source_id, COALESCE(es.name, '') AS source_name, ei.fingerprint, ei.level, ei.count, ei.first_at, ei.last_at, ei.version
		FROM error_issues ei LEFT JOIN error_sources es ON es.id = ei.source_id WHERE ei.issue_id = ?`, issueID)
	if store.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}
