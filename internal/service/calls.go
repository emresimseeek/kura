package service

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// CallPause is how long calls wait to be written together.
	CallPause = 2 * time.Second
	// callRetry follows when the database could not take them.
	callRetry = 30 * time.Second
	// callBuffer is how many can wait. More are dropped and counted.
	callBuffer = 2000
	// callBatch keeps a transaction short, because SQLite has one writer.
	callBatch = 100

	keepCalls   = 30 * 24 * time.Hour
	callsPerKey = 5000
	trimBatch   = 500
	// clientLength is enough for the name and version of a program.
	clientLength = 80
)

// Call is one use of an API key, without anything that was sent or answered.
type Call struct {
	// Action is the name of a tool, or the method and the pattern of a path.
	Action string
	// Writes says that the call was there to change something.
	Writes bool
	// Status is ok or the code of an error. Empty means ok.
	Status string
	Client string
}

// What a call is about

// subject is found out while a call runs. What the call changed goes before
// what it only looked at, and an issue or page before the project around it.
type subject struct {
	mu                                          sync.Mutex
	workspace, project, issue, page             string
	changed, many, manyWorkspaces, manyProjects bool
	code                                        string
	actor                                       Actor
}

type subjectKey struct{}

// WithCall prepares a context for a call that RecordCall will be told about.
func WithCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, subjectKey{}, &subject{})
}

// WithoutSubject marks work that follows from a call (or formats lists across
// multiple projects) so it does not change what the call itself is recorded as being about.
func WithoutSubject(ctx context.Context) context.Context {
	return withoutSubject(ctx)
}

// withoutSubject is for what follows from a call and is not what it is about.
func withoutSubject(ctx context.Context) context.Context {
	return context.WithValue(ctx, subjectKey{}, (*subject)(nil))
}

// CallProject returns the single project that the call was about, or "" when none
// or several projects were read without a single item or write.
func CallProject(ctx context.Context) string {
	if s := subjectOf(ctx); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.manyProjects {
			return ""
		}
		return s.project
	}
	return ""
}

func subjectOf(ctx context.Context) *subject {
	s, _ := ctx.Value(subjectKey{}).(*subject)
	return s
}

// CallFailed notes the code of an error where the answer does not show it.
func CallFailed(ctx context.Context, code string) {
	if s := subjectOf(ctx); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.code = code
	}
}

// CallCode returns the code that CallFailed noted, or another.
func CallCode(ctx context.Context, otherwise string) string {
	if s := subjectOf(ctx); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return firstNonEmpty(s.code, otherwise)
	}
	return otherwise
}

func noteActor(ctx context.Context, a Actor) {
	if s := subjectOf(ctx); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.actor = a
	}
}

// CallActor returns the actor reloaded during a link upload or download.
func CallActor(ctx context.Context) Actor {
	if s := subjectOf(ctx); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.actor
	}
	return Actor{}
}

// aboutMany is for calls that change a list, so that no single issue or page
// stands for all of them.
func aboutMany(ctx context.Context) {
	if s := subjectOf(ctx); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.many, s.issue, s.page = true, "", ""
	}
}

// looksAt notes a place that the caller was found to have access to.
func looksAt(ctx context.Context, workspaceID, projectID, issueID, pageID string) {
	if s := subjectOf(ctx); s != nil {
		s.note(false, workspaceID, projectID, issueID, pageID)
	}
}

func (s *subject) depth() int { return depthOf(s.workspace, s.project, s.issue+s.page) }

func depthOf(workspace, project, item string) int {
	switch {
	case item != "":
		return 3
	case project != "":
		return 2
	case workspace != "":
		return 1
	}
	return 0
}

func (s *subject) note(change bool, workspace, project, issue, page string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.many {
		issue, page = "", ""
	}
	was, is := s.depth(), depthOf(workspace, project, issue+page)
	first := change && !s.changed && is >= was
	switch {
	case first || is > was && !(is == 1 && s.manyWorkspaces) && !(is == 2 && s.manyProjects):
		if workspace == "" && project == s.project {
			workspace = s.workspace
		}
		s.workspace, s.project, s.issue, s.page = workspace, project, issue, page
		if is >= 2 && workspace != "" {
			s.manyWorkspaces = false
		}
		if is >= 3 || change {
			s.manyProjects = false
		}
		s.changed = s.changed || change
	case is == 1 && was == 1 && workspace != s.workspace:
		// A look through all workspaces is about none of them.
		s.workspace, s.manyWorkspaces = "", true
	case is == 2 && was == 2 && !s.changed && project != s.project:
		// A read across several projects is about none of them.
		s.project, s.manyProjects = "", true
	}
}

// Recording

// keyCall is a row of api_key_calls.
type keyCall struct {
	ID          string  `db:"id"`
	KeyID       string  `db:"api_key_id"`
	WorkspaceID *string `db:"workspace_id"`
	ProjectID   *string `db:"project_id"`
	IssueID     *string `db:"issue_id"`
	PageID      *string `db:"page_id"`
	Via         string  `db:"via"`
	Action      string  `db:"action"`
	Writes      bool    `db:"writes"`
	Status      string  `db:"status"`
	IP          string  `db:"ip"`
	Client      string  `db:"client"`
	CreatedAt   int64   `db:"created_at"`
}

// keyUse is the last use of a key. Not every use is a call: a program that
// connects and asks for the tools has done nothing yet.
type keyUse struct {
	at                      int64
	ip, via, client, action string
	// reports says that a program only reported the tokens of its work, see reportsUsage.
	reports bool
	// keepClient says that the call used a one-use transfer link (usually with curl) and
	// must not replace the connection's last_used_client.
	keepClient bool
}

func (c keyCall) use() keyUse {
	return keyUse{
		at:         c.CreatedAt,
		ip:         c.IP,
		via:        c.Via,
		client:     c.Client,
		action:     c.Action,
		reports:    c.Action == reportsUsage,
		keepClient: isTransfer(c.Action),
	}
}

// reportsUsage is the call that a hook makes after each turn of an agent. It counts as a use
// of the key, but would hide what the agent did last and which program that was.
const reportsUsage = "PUT /usage"

const (
	uploadAction   = "POST /uploads/{token}"
	downloadAction = "GET /downloads/{token}"
)

func isTransfer(action string) bool {
	return action == uploadAction || action == downloadAction
}

// after joins two uses of one key, whichever came first.
func (u keyUse) after(last keyUse) keyUse {
	if last.at > u.at {
		last, u = u, last
	}
	at := u.at
	switch {
	case u.reports && !last.reports:
		u = last
	case u.reports || !last.reports:
		u.action = firstNonEmpty(u.action, last.action)
		if u.keepClient && !last.keepClient && !last.reports {
			u.client, u.keepClient = last.client, false
		}
	}
	u.at = at
	return u
}

// callLog holds the calls that are not written yet.
type callLog struct {
	mu      sync.Mutex
	waiting []keyCall
	used    map[string]keyUse
	dropped int
	signs   signLog
	// writing lets one batch follow the other.
	writing sync.Mutex
}

// RecordCall keeps what an API key did. It returns at once; FlushCalls writes
// it later. The context must come from WithCall to know what the call is about.
func (s *Service) RecordCall(ctx context.Context, a Actor, c Call) {
	if a.KeyID == "" {
		return
	}
	row := keyCall{ID: store.NewID(), KeyID: a.KeyID, Via: a.Via, Action: c.Action, Writes: c.Writes, Status: c.Status,
		IP: a.IP, Client: clientName(c.Client), CreatedAt: s.clock().UnixMilli()}
	if about := subjectOf(ctx); about != nil {
		about.mu.Lock()
		row.WorkspaceID, row.ProjectID, row.IssueID, row.PageID = optional(about.workspace), optional(about.project), optional(about.issue), optional(about.page)
		about.mu.Unlock()
	}
	row.Status = firstNonEmpty(row.Status, "ok")
	l := &s.calls
	l.mu.Lock()
	if len(l.waiting) < callBuffer {
		l.waiting = append(l.waiting, row)
	} else {
		l.dropped++
	}
	l.use(row.KeyID, row.use())
	if a.Kind == "agent" && row.IssueID != nil {
		l.signs.note(sign{a.UserID, *row.IssueID}, row.CreatedAt)
	}
	l.mu.Unlock()
	if a.JobID == "" && c.Action != reportsUsage {
		s.wake.noteCall(a.KeyID, row.CreatedAt)
	}
	s.wakeCalls()
}

// UseKey notes that an API key was used without a call worth a record.
func (s *Service) UseKey(a Actor, client string) {
	if a.KeyID == "" {
		return
	}
	s.calls.mu.Lock()
	s.calls.use(a.KeyID, keyUse{at: store.Now(), ip: a.IP, via: a.Via, client: clientName(client)})
	s.calls.mu.Unlock()
	s.wakeCalls()
}

func (s *Service) wakeCalls() {
	select {
	case s.WakeCalls <- struct{}{}:
	default:
	}
}

// use must be called with the lock.
func (l *callLog) use(keyID string, u keyUse) {
	if last, ok := l.used[keyID]; ok {
		u = u.after(last)
	}
	if l.used == nil {
		l.used = map[string]keyUse{}
	}
	l.used[keyID] = u
}

// ProgramOf shortens a user agent to its first product, such as curl 8.7.1. All
// browsers begin with the same one, so theirs stays as it is.
func ProgramOf(agent string) string {
	first, _, _ := strings.Cut(agent, " ")
	if strings.HasPrefix(first, "Mozilla/") {
		return agent
	}
	return strings.Replace(first, "/", " ", 1)
}

// clientName makes one short line of what a program says about itself.
func clientName(value string) string {
	value, _ = line("Client", value, 0, math.MaxInt)
	r := []rune(value)
	return strings.TrimSpace(string(r[:min(len(r), clientLength)]))
}

// take removes the oldest calls, with the last use of each key among them. With
// the last ones it also hands out the other uses.
func (l *callLog) take() (calls []keyCall, used map[string]keyUse, dropped int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := min(len(l.waiting), callBatch)
	calls = slices.Clone(l.waiting[:n])
	l.waiting = slices.Delete(l.waiting, 0, n)
	used = map[string]keyUse{}
	for _, c := range calls {
		u := c.use()
		if last, ok := used[c.KeyID]; ok {
			u = u.after(last)
		}
		used[c.KeyID] = u
	}
	if len(l.waiting) == 0 {
		maps.Copy(used, l.used)
		l.used = nil
	}
	dropped, l.dropped = l.dropped, 0
	return calls, used, dropped
}

// putBack keeps a batch that could not be written for the next try.
func (l *callLog) putBack(calls []keyCall, used map[string]keyUse) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fit := max(0, min(len(calls), callBuffer-len(l.waiting)))
	l.dropped += len(calls) - fit
	l.waiting = append(calls[len(calls)-fit:], l.waiting...)
	for id, u := range used {
		l.use(id, u)
	}
}

// FlushCalls writes the calls that wait, in short transactions, and which agents
// gave a sign of life with them.
func (s *Service) FlushCalls(ctx context.Context) error {
	return errors.Join(s.writeWaiting(ctx), s.flushSigns(ctx))
}

func (s *Service) writeWaiting(ctx context.Context) error {
	s.calls.writing.Lock()
	defer s.calls.writing.Unlock()
	for {
		calls, used, dropped := s.calls.take()
		if len(used) == 0 {
			return nil
		}
		err := s.DB.Tx(ctx, func(q *store.Q) error { return writeCalls(ctx, q, calls, used) })
		if store.Broken(err) {
			s.Log.Error("calls of API keys cannot be stored", "err", err)
			dropped, err = dropped+len(calls), nil
		}
		if dropped > 0 {
			s.Log.Warn("some calls of API keys were not recorded", "count", dropped)
		}
		if err != nil {
			s.calls.putBack(calls, used)
			time.AfterFunc(callRetry, s.wakeCalls)
			return err
		}
	}
}

func writeCalls(ctx context.Context, q *store.Q, calls []keyCall, used map[string]keyUse) error {
	// Always in the same order, so two servers do not wait for each other. The
	// change also holds the key until its calls are written.
	gone := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(used)) {
		u := used[id]
		n, err := q.ExecN(ctx, `UPDATE api_keys SET last_used_at = ?, last_used_ip = ?, last_used_via = ?,
			last_used_client = CASE WHEN ? THEN last_used_client ELSE ? END,
			last_action = COALESCE(NULLIF(?, ''), last_action) WHERE id = ? AND (last_used_via IS NULL OR NOT ?)`,
			u.at, u.ip, u.via, u.keepClient, u.client, u.action, id, u.reports)
		if err == nil && n == 0 && u.reports {
			n, err = q.ExecN(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, u.at, id)
		}
		if err != nil {
			return err
		}
		gone[id] = n == 0
	}
	calls = slices.DeleteFunc(slices.Clone(calls), func(c keyCall) bool { return gone[c.KeyID] })
	if len(calls) == 0 {
		return nil
	}
	clearWoken := map[string]int64{}
	for _, c := range calls {
		if c.Action == reportsUsage {
			continue
		}
		if cur, ok := clearWoken[c.KeyID]; !ok || c.CreatedAt > cur {
			clearWoken[c.KeyID] = c.CreatedAt
		}
	}
	for _, id := range slices.Sorted(maps.Keys(clearWoken)) {
		if err := q.Exec(ctx, `UPDATE wake_sessions SET last_woken_at = NULL WHERE connection_id = ? AND last_woken_at IS NOT NULL AND last_woken_at < ?`, id, clearWoken[id]); err != nil {
			return err
		}
	}
	const marks = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	args := make([]any, 0, 13*len(calls))
	for _, c := range calls {
		args = append(args, c.ID, c.KeyID, c.WorkspaceID, c.ProjectID, c.IssueID, c.PageID, c.Via, c.Action, c.Writes, c.Status, c.IP, c.Client, c.CreatedAt)
	}
	// After a commit that seemed to fail they may be there already.
	return q.Exec(ctx, `INSERT INTO api_key_calls (id, api_key_id, workspace_id, project_id, issue_id, page_id, via, action, writes, status, ip, client, created_at)
		VALUES `+strings.TrimSuffix(strings.Repeat(marks+", ", len(calls)), ", ")+` ON CONFLICT DO NOTHING`, args...)
}

// trimCalls removes calls that are too old, and the oldest of keys that have
// too many.
func (s *Service) trimCalls(ctx context.Context) error {
	// IDs are in the order of time.
	if err := s.deleteCalls(ctx, `id < ?`, store.IDAt(ago(keepCalls))); err != nil {
		return err
	}
	q := s.DB.Q()
	var busy []string
	if err := q.Select(ctx, &busy, `SELECT api_key_id FROM api_key_calls GROUP BY api_key_id HAVING COUNT(*) > ?`, callsPerKey); err != nil {
		return err
	}
	for _, id := range busy {
		var last string
		err := q.Get(ctx, &last, `SELECT id FROM api_key_calls WHERE api_key_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?`, id, callsPerKey)
		if store.NotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := s.deleteCalls(ctx, `api_key_id = ? AND id <= ?`, id, last); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) deleteCalls(ctx context.Context, where string, args ...any) error {
	for {
		n, err := s.DB.Q().ExecN(ctx, `DELETE FROM api_key_calls WHERE id IN (SELECT id FROM api_key_calls WHERE `+where+` ORDER BY id LIMIT ?)`,
			append(slices.Clone(args), trimBatch)...)
		if err != nil || n < trimBatch {
			return err
		}
	}
}

// Reading

type APIKeyCall struct {
	ID     string `json:"id"`
	Via    string `json:"via" enum:"api,mcp"`
	Action string `json:"action" doc:"The name of a tool, or the method and the pattern of a path"`
	Writes bool   `json:"writes" doc:"Whether the call was there to change something"`
	Status string `json:"status" doc:"ok, or the code of the error"`
	IP     string `json:"ip"`
	Client string `json:"client"`
	// The place is null when it is gone or the reader cannot see it.
	WorkspaceID *string `json:"workspace_id"`
	ProjectID   *string `json:"project_id"`
	IssueID     *string `json:"issue_id"`
	PageID      *string `json:"page_id"`
	Key         string  `json:"key" doc:"The key of the issue"`
	Title       string  `json:"title" doc:"The title of the issue or page"`
	CreatedAt   int64   `json:"created_at"`
}

type APIKeyCallQuery struct {
	Before string `query:"before" doc:"The ID of the last item received"`
	Limit  int    `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
	Only   string `query:"only" enum:"writes,errors"`
}

// APIKeyCalls lists what a key did, newest first, also after it was revoked. It
// is for the person who manages the key. An agent may see more than its owner,
// so what each call was about is checked again for the reader.
func (s *Service) APIKeyCalls(ctx context.Context, a Actor, id string, in APIKeyCallQuery) ([]APIKeyCall, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	var userID string
	if err := q.Get(ctx, &userID, `SELECT user_id FROM api_keys WHERE id = ?`, id); err != nil {
		return nil, orNotFound(err)
	}
	if _, err := s.managedUser(ctx, q, a, userID); err != nil {
		return nil, err
	}
	var f filter
	f.add("c.api_key_id = ?", id)
	switch in.Only {
	case "writes":
		f.add("c.writes")
	case "errors":
		f.add("c.status <> 'ok'")
	}
	if in.Before != "" {
		f.add("c.id < ?", in.Before)
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	rows, err := selectCalls(ctx, q, a, f, min(in.Limit, 200))
	if err != nil {
		return nil, err
	}
	out := make([]APIKeyCall, len(rows))
	for i, r := range rows {
		out[i] = r.APIKeyCall
	}
	return out, nil
}

// lastCalls puts the newest call of each key into the keys that selectKeys found. A report
// of tokens is only there when nothing else is, see reportsUsage.
func lastCalls(ctx context.Context, q *store.Q, a Actor, keys []APIKey, where string, args []any) error {
	var f filter
	f.add(`c.id IN (SELECT COALESCE((SELECT MAX(l.id) FROM api_key_calls l WHERE l.api_key_id = k.id AND l.action <> '`+reportsUsage+`'),
		(SELECT MAX(l.id) FROM api_key_calls l WHERE l.api_key_id = k.id)) FROM api_keys k WHERE `+where+`)`, args...)
	rows, err := selectCalls(ctx, q, a, f, len(keys))
	if err != nil {
		return err
	}
	last := map[string]*APIKeyCall{}
	for i := range rows {
		last[rows[i].keyID] = &rows[i].APIKeyCall
	}
	for i := range keys {
		keys[i].LastCall = last[keys[i].ID]
	}
	return lastKuraVersions(ctx, q, keys, where, args)
}

// lastKuraVersions reads the newest kura version reported by PUT /usage for
// each key while that call is still in api_key_calls.
func lastKuraVersions(ctx context.Context, q *store.Q, keys []APIKey, where string, args []any) error {
	if len(keys) == 0 {
		return nil
	}
	var rows []struct {
		KeyID  string `db:"api_key_id"`
		Client string `db:"client"`
	}
	if err := q.Select(ctx, &rows, `SELECT c.api_key_id, c.client FROM api_key_calls c
		WHERE c.id IN (SELECT MAX(l.id) FROM api_key_calls l
			WHERE l.api_key_id IN (SELECT id FROM api_keys WHERE (`+where+`) AND NOT hidden)
			AND l.action = '`+reportsUsage+`' GROUP BY l.api_key_id)`, args...); err != nil {
		return err
	}
	versions := make(map[string]string, len(rows))
	for _, r := range rows {
		if v, ok := strings.CutPrefix(r.Client, "kura "); ok && v != "" {
			versions[r.KeyID] = v
		}
	}
	for i := range keys {
		keys[i].LastKuraVersion = versions[keys[i].ID]
	}
	return nil
}

type callOfKey struct {
	keyID string
	APIKeyCall
}

// selectCalls loads calls, newest first, with what they were about as the reader
// may see it now.
func selectCalls(ctx context.Context, q *store.Q, a Actor, f filter, limit int) ([]callOfKey, error) {
	var rows []struct {
		keyCall
		// Where the issue or page is now, which may have moved.
		Workspace string `db:"now_workspace"`
		Project   string `db:"now_project"`
		Issue     string `db:"now_issue"`
		Page      string `db:"now_page"`
		Key       string `db:"issue_key"`
		Title     string `db:"title"`
		Draft     bool   `db:"draft"`
		Level     int    `db:"level"`
	}
	if err := q.Select(ctx, &rows, `SELECT c.*, COALESCE(wm.workspace_id, '') AS now_workspace, COALESCE(p.id, '') AS now_project,
			COALESCE(i.id, '') AS now_issue, COALESCE(pg.id, '') AS now_page,
			CASE WHEN i.id IS NULL THEN '' ELSE p.key || '-' || i.number END AS issue_key, COALESCE(i.title, pg.title, '') AS title,
			COALESCE(pg.state = 'draft', FALSE) AS draft, COALESCE(`+levelSQL+`, 0) AS level
		FROM api_key_calls c
		LEFT JOIN issues i ON i.id = c.issue_id
		LEFT JOIN pages pg ON pg.id = c.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN projects p ON p.id = CASE WHEN pg.id IS NULL THEN COALESCE(i.project_id, c.project_id) ELSE sp.project_id END
		LEFT JOIN workspace_members wm ON wm.user_id = ? AND wm.workspace_id = COALESCE(p.workspace_id, sp.workspace_id, c.workspace_id)
		WHERE `+f.String()+` ORDER BY c.id DESC LIMIT ?`, append(append([]any{a.UserID}, f.args...), limit)...); err != nil {
		return nil, err
	}
	out := make([]callOfKey, len(rows))
	for i, r := range rows {
		o := APIKeyCall{ID: r.ID, Via: r.Via, Action: r.Action, Writes: r.Writes, Status: r.Status, IP: r.IP, Client: shownClient(r.Client),
			WorkspaceID: optional(r.Workspace), CreatedAt: r.CreatedAt}
		if level(r.Level) >= canRead {
			o.ProjectID = optional(r.Project)
			if r.Issue != "" || r.Page != "" && (!r.Draft || level(r.Level) >= canWrite) {
				o.IssueID, o.PageID, o.Key, o.Title = optional(r.Issue), optional(r.Page), r.Key, r.Title
			}
		}
		out[i] = callOfKey{r.KeyID, o}
	}
	return out, nil
}
