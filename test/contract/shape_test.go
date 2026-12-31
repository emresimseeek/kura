package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type shapeKind int

const (
	kindName    shapeKind = iota // a built-in type or a type of the document
	kindLiteral                  // "text"
	kindObject
	kindMap // {[key]: type}
	kindArray
	kindUnion
	kindBoth // A & B
)

// shape is a type written in the small part of TypeScript that docs/api.md uses.
type shape struct {
	kind   shapeKind
	name   string // kindName and kindLiteral
	fields []shapeField
	parts  []*shape // element, map value, or members of a union or "&"
}

type shapeField struct {
	name     string
	optional bool
	typ      *shape // nil when the document gives no type
}

func (s *shape) String() string {
	join := func(sep string) string {
		var out []string
		for _, p := range s.parts {
			out = append(out, p.String())
		}
		return strings.Join(out, sep)
	}
	switch s.kind {
	case kindLiteral:
		return strconv.Quote(s.name)
	case kindObject:
		return "object"
	case kindMap:
		return "map of " + join("")
	case kindArray:
		return "array of " + join("")
	case kindUnion:
		return join("|")
	case kindBoth:
		return join(" & ")
	}
	return s.name
}

// shapeParser is a recursive descent parser over the text.
type shapeParser struct {
	text string
	pos  int
}

var lineComment = regexp.MustCompile(`//[^\n]*`)

func parseShape(text string) (*shape, error) {
	p := &shapeParser{text: lineComment.ReplaceAllString(text, "")}
	s, err := p.union()
	if err != nil {
		return nil, err
	}
	if p.peek() != 0 {
		return nil, p.errorf("unexpected text")
	}
	return s, nil
}

// parseShapes reads "Name = type" definitions, one after another.
func parseShapes(text string) ([]string, map[string]*shape, error) {
	p := &shapeParser{text: lineComment.ReplaceAllString(text, "")}
	var names []string
	shapes := map[string]*shape{}
	for p.peek() != 0 {
		name := p.word()
		if name == "" || !p.take('=') {
			return nil, nil, p.errorf("want Name = type")
		}
		s, err := p.union()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		if shapes[name] != nil {
			return nil, nil, fmt.Errorf("%s is defined twice", name)
		}
		names, shapes[name] = append(names, name), s
	}
	return names, shapes, nil
}

func (p *shapeParser) errorf(format string, args ...any) error {
	rest := p.text[min(p.pos, len(p.text)):]
	return fmt.Errorf("%s at %.30q", fmt.Sprintf(format, args...), rest)
}

func (p *shapeParser) peek() byte {
	for p.pos < len(p.text) && unicode.IsSpace(rune(p.text[p.pos])) {
		p.pos++
	}
	if p.pos == len(p.text) {
		return 0
	}
	return p.text[p.pos]
}

func (p *shapeParser) take(c byte) bool {
	if p.peek() != c {
		return false
	}
	p.pos++
	return true
}

func (p *shapeParser) word() string {
	p.peek()
	start := p.pos
	for p.pos < len(p.text) {
		c := rune(p.text[p.pos])
		if c != '_' && !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			break
		}
		p.pos++
	}
	return p.text[start:p.pos]
}

func (p *shapeParser) list(sep byte, kind shapeKind, next func() (*shape, error)) (*shape, error) {
	var parts []*shape
	for {
		s, err := next()
		if err != nil {
			return nil, err
		}
		parts = append(parts, s)
		if !p.take(sep) {
			break
		}
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return &shape{kind: kind, parts: parts}, nil
}

func (p *shapeParser) union() (*shape, error) { return p.list('|', kindUnion, p.both) }
func (p *shapeParser) both() (*shape, error)  { return p.list('&', kindBoth, p.postfix) }

func (p *shapeParser) postfix() (*shape, error) {
	s, err := p.primary()
	if err != nil {
		return nil, err
	}
	for p.take('[') {
		if !p.take(']') {
			return nil, p.errorf("want ]")
		}
		s = &shape{kind: kindArray, parts: []*shape{s}}
	}
	return s, nil
}

func (p *shapeParser) primary() (*shape, error) {
	switch {
	case p.take('"'):
		end := strings.IndexByte(p.text[p.pos:], '"')
		if end < 0 {
			return nil, p.errorf("text without end")
		}
		s := &shape{kind: kindLiteral, name: p.text[p.pos : p.pos+end]}
		p.pos += end + 1
		return s, nil
	case p.take('('):
		s, err := p.union()
		if err == nil && !p.take(')') {
			err = p.errorf("want )")
		}
		return s, err
	case p.take('['):
		s, err := p.union()
		if err == nil && !p.take(']') {
			err = p.errorf("want ]")
		}
		return &shape{kind: kindArray, parts: []*shape{s}}, err
	case p.take('{'):
		return p.object()
	}
	if name := p.word(); name != "" {
		return &shape{kind: kindName, name: name}, nil
	}
	return nil, p.errorf("want a type")
}

func (p *shapeParser) object() (*shape, error) {
	if p.take('[') { // {[field_id]: value}
		p.word()
		if !p.take(']') || !p.take(':') {
			return nil, p.errorf("want ]:")
		}
		value, err := p.union()
		if err == nil && !p.take('}') {
			err = p.errorf("want }")
		}
		return &shape{kind: kindMap, parts: []*shape{value}}, err
	}
	s := &shape{kind: kindObject}
	for !p.take('}') {
		f := shapeField{name: p.word()}
		if f.name == "" {
			return nil, p.errorf("want a field name")
		}
		f.optional = p.take('?')
		if p.take(':') {
			var err error
			if f.typ, err = p.union(); err != nil {
				return nil, err
			}
		}
		s.fields = append(s.fields, f)
		if !p.take(',') && p.peek() != '}' {
			return nil, p.errorf("want , or }")
		}
	}
	return s, nil
}

// checker compares decoded JSON with shapes. shapes holds the types of the
// document, fields the types of fields for which the document gives none:
// first by "Type.field", then by "field".
type checker struct {
	shapes map[string]*shape
	fields map[string]*shape
}

func newChecker(shapes map[string]*shape, fieldTypes map[string]string) (*checker, error) {
	c := &checker{shapes: shapes, fields: map[string]*shape{}}
	for name, text := range fieldTypes {
		s, err := parseShape(text)
		if err != nil {
			return nil, fmt.Errorf("type of %s: %w", name, err)
		}
		c.fields[name] = s
	}
	return c, nil
}

// builtins are the types that need no definition. All but "object" and
// "value" say more than JSON does, so that a wrong unit or format is found.
var builtins = map[string]func(any) bool{
	"string":  func(v any) bool { _, ok := v.(string); return ok },
	"boolean": func(v any) bool { _, ok := v.(bool); return ok },
	"number":  func(v any) bool { _, ok := v.(json.Number); return ok },
	"null":    func(v any) bool { return v == nil },
	"value":   func(any) bool { return true },
	"object":  func(v any) bool { _, ok := v.(map[string]any); return ok },
	"int":     func(v any) bool { _, ok := asInt(v); return ok },
	"id":      func(v any) bool { s, ok := v.(string); return ok && s != "" },
	"date": func(v any) bool {
		s, ok := v.(string)
		_, err := time.Parse(time.DateOnly, s)
		return ok && err == nil
	},
	// Milliseconds between 2001 and 2286; seconds or microseconds do not fit.
	"time": func(v any) bool { n, ok := asInt(v); return ok && n > 1e12 && n < 1e13 },
}

func asInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	return i, err == nil
}

// checkJSON returns what is wrong with a JSON text, nothing when it fits.
func (c *checker) checkJSON(raw []byte, s *shape) (any, []string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, []string{"not JSON: " + err.Error()}
	}
	if _, err := dec.Token(); err != io.EOF {
		return v, []string{"text after the JSON value"}
	}
	return v, c.check(rootName(s), "", s, v)
}

// rootName is the name used in messages for a value of this shape.
func rootName(s *shape) string {
	switch s.kind {
	case kindName:
		return s.name
	case kindArray:
		return rootName(s.parts[0]) + "[]"
	case kindBoth:
		return rootName(s.parts[0])
	}
	return "answer"
}

// check walks a value. path is for messages; owner is the document type that
// the current fields belong to, used to look up types of untyped fields.
func (c *checker) check(path, owner string, s *shape, v any) []string {
	switch s.kind {
	case kindName:
		if ok := builtins[s.name]; ok != nil {
			if !ok(v) {
				return []string{fmt.Sprintf("%s: want %s, got %s", path, s.name, describe(v))}
			}
			return nil
		}
		def := c.shapes[s.name]
		if def == nil {
			return []string{fmt.Sprintf("%s: type %s is not in the document", path, s.name)}
		}
		return c.check(path, s.name, def, v)
	case kindLiteral:
		if v != any(s.name) {
			return []string{fmt.Sprintf("%s: want %q, got %s", path, s.name, describe(v))}
		}
		return nil
	case kindArray:
		list, ok := v.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s: want an array, got %s", path, describe(v))}
		}
		var out []string
		for i, item := range list {
			out = append(out, c.check(fmt.Sprintf("%s[%d]", path, i), owner, s.parts[0], item)...)
		}
		return out
	case kindMap:
		m, ok := v.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: want an object, got %s", path, describe(v))}
		}
		var out []string
		for k, item := range m {
			out = append(out, c.check(path+"."+k, owner, s.parts[0], item)...)
		}
		return out
	case kindUnion:
		return c.checkUnion(path, owner, s, v)
	}
	return c.checkObject(path, owner, s, v)
}

func (c *checker) checkUnion(path, owner string, s *shape, v any) []string {
	var rest []*shape
	for _, p := range s.parts {
		if len(c.check(path, owner, p, v)) == 0 {
			return nil
		}
		if p.kind != kindName || p.name != "null" {
			rest = append(rest, p)
		}
	}
	// "Issue|null" with a wrong issue: say what is wrong inside the issue.
	if _, isObject := v.(map[string]any); isObject && len(rest) == 1 {
		return c.check(path, owner, rest[0], v)
	}
	return []string{fmt.Sprintf("%s: want %s, got %s", path, s, describe(v))}
}

func (c *checker) checkObject(path, owner string, s *shape, v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("%s: want an object, got %s", path, describe(v))}
	}
	fields, err := c.flatten(owner, s)
	if err != nil {
		return []string{path + ": " + err.Error()}
	}
	var out []string
	known := map[string]bool{}
	for _, f := range fields {
		known[f.name] = true
		value, present := m[f.name]
		if !present {
			if !f.optional {
				out = append(out, fmt.Sprintf("%s.%s: missing", path, f.name))
			}
			continue
		}
		if f.typ == nil {
			out = append(out, fmt.Sprintf("%s.%s: the suite has no type for this field", path, f.name))
			continue
		}
		out = append(out, c.check(path+"."+f.name, f.owner+"."+f.name, f.typ, value)...)
	}
	for name, value := range m {
		if !known[name] {
			out = append(out, fmt.Sprintf("%s.%s: not in the document, got %s", path, name, describe(value)))
		}
	}
	slices.Sort(out)
	return out
}

type flatField struct {
	shapeField
	owner string
}

// flatten collects the fields of an object or "A & B" and fills in the types
// the document leaves out.
func (c *checker) flatten(owner string, s *shape) ([]flatField, error) {
	switch s.kind {
	case kindObject:
		var out []flatField
		for _, f := range s.fields {
			if f.typ == nil {
				f.typ = c.fields[owner+"."+f.name]
			}
			if f.typ == nil {
				f.typ = c.fields[f.name]
			}
			out = append(out, flatField{f, owner})
		}
		return out, nil
	case kindBoth:
		var out []flatField
		for _, p := range s.parts {
			more, err := c.flatten(owner, p)
			if err != nil {
				return nil, err
			}
			out = append(out, more...)
		}
		return out, nil
	case kindName:
		if def := c.shapes[s.name]; def != nil {
			return c.flatten(s.name, def)
		}
	}
	return nil, fmt.Errorf("%s has no fields", s)
}

// untyped lists the fields below a shape for which neither the document nor
// the suite has a type, and the names of types that do not exist.
func (c *checker) untyped(owner string, s *shape) []string {
	var out []string
	switch s.kind {
	case kindName:
		if builtins[s.name] == nil && c.shapes[s.name] == nil {
			out = append(out, owner+": type "+s.name+" is not defined")
		}
	case kindObject:
		fields, _ := c.flatten(owner, s)
		for _, f := range fields {
			if f.typ == nil {
				out = append(out, owner+"."+f.name)
				continue
			}
			out = append(out, c.untyped(owner+"."+f.name, f.typ)...)
		}
	default:
		for _, p := range s.parts {
			out = append(out, c.untyped(owner, p)...)
		}
	}
	return out
}

// fieldNames lists the field names of an object shape or of the objects in an
// array, with "?" behind optional ones, sorted. It is used to compare the
// suite's own answers with those written into the tables of the document.
func fieldNames(s *shape) []string {
	for s.kind == kindArray {
		s = s.parts[0]
	}
	var out []string
	for _, f := range s.fields {
		name := f.name
		if f.optional {
			name += "?"
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func describe(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%T", v)
	}
	if len(raw) > 60 {
		return string(raw[:57]) + "..."
	}
	return string(raw)
}

// fieldTypes gives a type to every field that docs/api.md names without one.
// The document says that optional references, dates and timestamps can be
// cleared but not how an empty one looks; where it does show one it is null
// ("parent: Issue|null", "project_id: string|null"), so null is expected
// everywhere, and "" is an error. Optional text is a string, possibly empty.
var fieldTypes = map[string]string{
	"id": "id", "workspace_id": "id", "project_id": "id|null", "issue_id": "id|null", "page_id": "id|null",
	"user_id": "id", "owner_id": "id|null", "parent_id": "id|null", "status_id": "id", "type_id": "id",
	"sprint_id": "id|null", "assignee_id": "id|null", "reporter_id": "id|null", "author_id": "id|null",
	"actor_id": "id|null", "space_id": "id", "agent_id": "id|null", "event_id": "id", "webhook_id": "id",
	"target_id": "string|null", "invited_by": "id|null", "uploaded_by": "id|null", "created_by": "id|null",
	"updated_by": "id|null", "avatar_file_id": "id|null", "from_status_id": "id|null", "to_status_id": "id",
	"project_ids": "id[]", "release_ids": "id[]", "label_ids": "id[]",

	"created_at": "time", "updated_at": "time", "joined_at": "time", "expires_at": "time", "started_at": "time",
	"last_seen_at": "time", "checked_at": "time", "disabled_at": "time|null", "last_used_at": "time|null", "revoked_at": "time|null",
	"archived_at": "time|null", "deleted_at": "time|null", "resolved_at": "time|null", "edited_at": "time|null",
	"ended_at": "time|null", "closed_at": "time|null", "released_at": "time|null", "read_at": "time|null",
	"delivered_at": "time|null", "last_backup_at": "time|null", "agent_seen_at": "time|null", "since": "time|null", "seen_at": "time|null",
	"start_date": "date|null", "due_date": "date|null", "end_date": "date|null", "release_date": "date|null",

	"last_used_ip": "string", "last_used_client": "string", "last_action": "string", "last_kura_version": "string", "client": "string", "status": "id", "writes": "boolean",

	"name": "string", "email": "string", "locale": "string", "slug": "id", "description": "string", "key": "id",
	"icon": "string", "rank": "id", "title": "string", "body": "string", "note": "string", "notes": "string",
	"goal": "string", "prefix": "id", "ip": "string", "user_agent": "string", "mime_type": "id", "url": "id",
	"recurrence": "string|null", "action": "id", "target_type": "string", "actor_name": "string", "details": "value",
	"tag": "string", "published_at": "time|null", "other_notes": "string|null", "build_url": "string|null", "compare_url": "string|null", "text": "string",
	"last_error": "string|null", "version": "string", "go_version": "string", "engine": "string",
	"kind": "id", "field": "string|null", "old_value": "value", "new_value": "value", "token": "id", "secret": "id",

	"is_admin": "boolean", "has_password": "boolean", "has_setup": "boolean", "has_runner": "boolean", "tokens_today": "int", "two_factor": "boolean", "current": "boolean",
	"sprints_enabled": "boolean", "agent_approval": "boolean", "release_auto": "boolean", "agent_quiet_minutes": "int",
	"agent_take_back": "boolean", "agent_text": "string", "waits_for_person": "boolean", "required": "boolean", "watching": "boolean",
	"is_shared": "boolean", "ok": "boolean", "configured": "boolean", "password": "boolean", "google": "boolean",
	"github": "boolean", "enabled": "boolean", "asks_from": "time|null",

	"number": "int", "revision": "int", "size": "int", "seconds": "int", "seconds_spent": "int", "seconds_taken": "int|null",
	"issue_count": "int", "done_count": "int", "comment_count": "int", "child_count": "int", "child_done_count": "int", "change_count": "int",
	"estimate": "number|null", "points": "number", "done_points": "number", "uptime_seconds": "number",
	"memory_bytes": "int", "live_connections": "int", "size_bytes": "int", "files_bytes": "int", "free_bytes": "int",
	"latency_ms": "number", "migrations": "int", "waiting": "int", "failed": "int", "attempts": "int",
	"status_code": "int|null",

	"time_zone": "id", "week_from": "date", "week_to": "date", "event": "Event", "next_due_date": "date|null", "heading": "id",
	"guidance": "string", "type_name": "id", "template_id": "id|null", "bucket": "string", "last_success_at": "time|null",
	"last_error_at": "time|null", "max_upload_bytes": "int", "invited_by_name": "string",

	"role":          `"owner"|"admin"|"member"|"viewer"`,
	"color":         "string",
	"origin":        `"mention"|"manual"|"created_from"`,
	"default_value": "value",
	"query":         "object",
	"registration":  `"open"|"closed"`,

	"User.email":                   "string|null", // agents have none
	"ApiKey.expires_at":            "time|null",
	"ApiKeyCall.workspace_id":      "id|null",
	"ApiKeyCall.key":               "string", // empty without an issue
	"Label.color":                  `"gray"|"red"|"orange"|"amber"|"green"|"teal"|"blue"|"indigo"|"purple"|"pink"`,
	"ProjectDetail.members.role":   `"lead"|"member"|"viewer"`,
	"CustomField.type":             `"text"|"number"|"date"|"checkbox"|"select"|"multi_select"|"user"|"url"`,
	"CustomField.project_id":       "id",
	"Status.project_id":            "id",
	"IssueType.project_id":         "id",
	"Issue.project_id":             "id",
	"TimeEntry.issue_id":           "id",
	"Sprint.project_id":            "id",
	"Sprint.started_at":            "time|null",
	"Release.project_id":           "id",
	"Handover.issue_id":            "id",
	"Question.issue_id":            "id|null",
	"Question.asked_by":            "id|null",
	"Question.answered_by":         "id|null",
	"Question.comment_id":          "id|null",
	"Question.wait_for":            `"one"|"all"`,
	"QuestionReceiver.user_id":     "id|null",
	"QuestionReceiver.seen_at":     "time|null",
	"QuestionReceiver.seen_by":     "id|null",
	"QuestionReceiver.answer":      "string|null",
	"QuestionReceiver.answered_by": "id|null",
	"QuestionReceiver.answered_at": "time|null",
	"QuestionReceiver.comment_id":  "id|null",
	"AgentRun.issue_id":            "id",
	"BackupCheck.archive":          "string",
	"BackupCheck.error":            "string", // empty when nothing is wrong
	"BackupCheck.issues":           "int",
	"BackupCheck.pages":            "int",
	"BackupCheck.files":            "int",
	"Revision.page_id":             "id",
	"Delivery.state":               `"pending"|"delivered"|"failed"`,
	"AdminUser.last_seen_at":       "time|null",
	"Flow.statuses.id":             "id|null", // the deleted ones together
	"IssueTemplate.project_id":     "id",
	"IssueTemplate.title":          "string",
	"Delivery.event_id":            "id|null", // a test is in no history

	"WebhookBody.kind": `"webhook.test"|WebhookKind`, "WebhookBody.project_key": "string", "WebhookBody.issue_key": "string",
	"WebhookBody.assignee": "id|null", "WebhookBody.actor": "id|null", "WebhookBody.sent_at": "time",
	"WebhookBody.comment_id": "id|null", "WebhookBody.release_id": "id|null", "WebhookBody.mentioned": "id|null",
	"WebhookBody.status_id": "id|null", "WebhookBody.status_category": `"backlog"|"todo"|"in_progress"|"done"|null`,

	// Runners, jobs, team, talks, proposals, planned work, brain
	"Runner.platform": "string", "Runner.programs.signed_in": "boolean", "Runner.programs.detail": "string", "Runner.max_jobs": "int",
	"Runner.build_places": "int", "Runner.build_ready": "boolean",
	"AgentBuild.id": "id", "AgentBuild.job_id": "id", "AgentBuild.issue_id": "id|null", "AgentBuild.issue_key": "string",
	"AgentBuild.project_id": "id", "AgentBuild.runner_id": "id|null", "AgentBuild.command": "string",
	"AgentBuild.state": `"waiting"|"running"|"done"|"failed"|"time"|"stopped"`, "AgentBuild.sort_order": "int",
	"AgentBuild.queued_at": "time", "AgentBuild.started_at": "time|null", "AgentBuild.ended_at": "time|null", "AgentBuild.exit_code": "int|null",
	"ProjectEnvVar.name": "string", "ProjectEnvVar.value": "string", "ProjectEnvVar.updated_by": "id|null", "ProjectEnvVar.updated_at": "time",
	"ProjectLeakAllow.id": "id", "ProjectLeakAllow.project_id": "id", "ProjectLeakAllow.pattern": "string", "ProjectLeakAllow.created_by": "id|null", "ProjectLeakAllow.created_at": "time",
	"RunnerWorktreeAction.id": "id", "RunnerWorktreeAction.runner_id": "id", "RunnerWorktreeAction.issue_key": "string",
	"RunnerWorktreeAction.action": `"discard"|"push"`, "RunnerWorktreeAction.state": `"queued"|"sent"|"done"|"failed"`,
	"RunnerWorktreeAction.detail": "string", "RunnerWorktreeAction.requested_by": "id|null",
	"RunnerWorktreeAction.branch": "string", "RunnerWorktreeAction.commits": "int",
	"RunnerWorktreeAction.created_at": "time", "RunnerWorktreeAction.updated_at": "time",
	"RunnerDiskDefaults.disk_limit_gb": "int", "RunnerDiskDefaults.worktree_days": "int",
	"RunnerDiskDefaults.build_disk_limit_gb": "int", "RunnerDiskDefaults.build_copy_hours": "int",
	"RunnerDiskDefaults.min_free_gb":      "int",
	"Runner.unpushed_worktrees.issue_key": "string", "Runner.unpushed_worktrees.branch": "string",
	"Runner.unpushed_worktrees.reason": "string", "Runner.unpushed_worktrees.bytes": "int",
	"Runner.unpushed_worktrees.commits": "int",
	"AgentSetup.wakes.assigned":         "boolean", "AgentSetup.wakes.answered": "boolean",
	"AgentSetup.wakes.comment": "boolean", "AgentSetup.wakes.mentioned": "boolean",
	"AgentSetup.wakes.ci": "boolean",
	"AgentJob.branch":     "string",
	"AgentMCPServer.id":   "id", "AgentMCPServer.name": "string", "AgentMCPServer.url": "string",
	"AgentMCPServer.has_key": "boolean", "AgentMCPServer.enabled": "boolean",
	"AgentMCPServer.builtin": "string|null", "AgentMCPServer.created_at": "int", "AgentMCPServer.updated_at": "int",
	"ReviewProof.test": "string", "ReviewProof.output": "string",
	"ReviewFinding.where": "string", "ReviewFinding.problem": "string", "ReviewFinding.proof": "ReviewProof",
	"IssueReview.id": "id", "IssueReview.verdict": `"ok"|"changes"`, "IssueReview.findings": "ReviewFinding[]",
	"ErrorSource.id": "id", "ErrorSource.name": "string", "ErrorSource.enabled": "boolean", "ErrorSource.created_at": "time",
	"CreatedErrorSource.source": "ErrorSource", "CreatedErrorSource.token": "string", "CreatedErrorSource.url": "string",
	"IssueError.level":         `"error"|"warning"`,
	"ErrorIngestResult.status": `"created"|"updated"|"reopened"|"limited"|"ignored"`,
	"ErrorIngestResult.id":     "id", "ErrorIngestResult.key": "string", "ErrorIngestResult.count": "int",
	"Runner.paused_at": "time|null", "Runner.in_quiet_hours": "boolean", "Runner.disk_used_bytes": "int",
	"Runner.disk_low":     "boolean",
	"Runner.last_seen_at": "time|null", "Runner.online": "boolean", "Runner.running_jobs": "int",
	"AgentNeed.reason": "string", "AgentNeed.next_step": "string", "AgentNeed.since": "time",

	"AgentSetup.agent_id": "id", "AgentSetup.runner_id": "id|null", "AgentSetup.model": "string",
	"AgentSetup.effort": "string", "AgentSetup.instructions": "string",
	"AgentSetup.at_once": "int", "AgentSetup.max_minutes": "int", "AgentSetup.max_job_tokens": "int",
	"AgentSetup.max_day_tokens": "int", "AgentSetup.day_tokens_used": "int",
	"AgentSetup.git_name": "string", "AgentSetup.git_email": "string", "AgentSetup.brain_after_web": "boolean",

	"AgentJob.project_id": "id", "AgentJob.runner_id": "id|null", "AgentJob.program": "string",
	"AgentJob.reason": "string", "AgentJob.attempt": "int", "AgentJob.detail": "string",
	"AgentJob.not_before": "time|null", "AgentJob.started_at": "time|null",
	"AgentJob.tokens_used": "int", "AgentJob.cache_read_tokens": "int", "AgentJob.runner_away": "boolean",

	"JobBrainStats.role_bytes": "int", "JobBrainStats.common_bytes": "int", "JobBrainStats.project_bytes": "int",
	"JobBrainStats.task_bytes": "int", "JobBrainStats.skills_bytes": "int", "JobBrainStats.total_bytes": "int",
	"JobBrainStats.new_session": "boolean", "JobBrainStats.outside": "boolean",
	"JobBrainStats.turn_ran": "boolean", "JobBrainStats.turn_input": "int", "JobBrainStats.turn_cache_write": "int",
	"JobBrainStats.turn_cache_read": "int", "JobBrainStats.turn_output": "int", "JobBrainStats.turn_tokens": "int",

	"JobStep.job_id": "id", "JobStep.seq": "int", "JobStep.attempt": "int",
	"JobStep.at": "time", "JobStep.ms": "int",

	"TeamNode.project_id": "id", "TeamNode.team_of": "id", "TeamNode.role": "string", "TeamNode.purpose": "string", "TeamNode.agent_id": "id",
	"TeamNode.agent_name": "string", "TeamNode.owner_id": "id", "TeamNode.position": "int",
	"TeamNode.effective_program": "string",
	"TeamNode.effective_model":   "string", "TeamNode.effective_effort": "string",
	"TeamNode.effective_instructions": "string", "TeamNode.setup_enabled": "boolean",
	"TeamMemberStatus.agent_id": "id", "TeamMemberStatus.name": "string", "TeamMemberStatus.role": "string",
	"TeamMemberStatus.purpose": "string", "TeamMemberStatus.program": "string", "TeamMemberStatus.model": "string",
	"TeamMemberStatus.state": "string", "TeamMemberStatus.issue_key": "string",
	"TeamStatusResult.finished.title": "string", "TeamStatusResult.finished.assignee": "string",
	"TeamStatusResult.waiting_for_person.reason": "string", "TeamStatusResult.waiting_for_person.for": "string",
	"TeamStatusResult.ready_pull_requests.url": "string", "TeamStatusResult.ready_pull_requests.title": "string",
	"TeamStatusResult.ready_pull_requests.build_state": "string",
	"MessageAgentResult.note":                          "string",

	"ProjectTeamSummary.user_id": "id", "ProjectTeamSummary.name": "string",
	"ProjectTeamSummary.agent_count": "int", "ProjectTeamSummary.working": "int",

	"ProjectTalk.project_id": "id", "ProjectTalk.agent_id": "id", "ProjectTalk.agent_name": "string",
	"TalkMessage.job_id": "id",

	"AgentProposal.project_id": "id", "AgentProposal.proposed_by": "id|null", "AgentProposal.role": "string",
	"AgentProposal.model": "string", "AgentProposal.effort": "string", "AgentProposal.instructions": "string",
	"AgentProposal.reason": "string",

	"PlannedWork.project_id": "id", "PlannedWork.run_time": "id", "PlannedWork.next_run_date": "date",
	"PlannedWork.next_run_at": "time",

	"IssueReview.issue_id": "id", "IssueReview.reviewer_id": "id|null", "IssueReview.author_id": "id|null",
	"IssueReview.job_id": "id|null", "IssueReview.head_sha": "string", "IssueReview.comment_id": "id|null",
	"IssueReview.stale": "boolean", "IssueReview.rounds": "int", "IssueReview.max_rounds": "int",
	"IssueReview.created_at": "time",

	"ErrorSource.project_id": "id", "ErrorSource.token_prefix": "string", "ErrorSource.max_per_hour": "int",
	"ErrorSource.dropped_count": "int", "ErrorSource.dropped_since": "time|null", "ErrorSource.dropped_note": "string",
	"ErrorSource.created_by": "id|null", "ErrorSource.last_used_at": "time|null",

	"IssueError.source_id": "id|null", "IssueError.source_name": "string", "IssueError.fingerprint": "string",
	"IssueError.count": "int", "IssueError.first_at": "time", "IssueError.last_at": "time", "IssueError.version": "string",

	"AgentSetup.fallback_model": "string", "AgentSetup.fallback_effort": "string", "AgentSetup.fallback_signed_out": "boolean",
	"AgentSetup.repair_model": "string", "AgentSetup.repair_effort": "string",
	"AgentJob.choice_reason": "string",

	"AgentProposal.fallback_program": "string", "AgentProposal.fallback_model": "string",
	"AgentProposal.fallback_effort": "string", "AgentProposal.fallback_signed_out": "boolean",
	"AgentProposal.repair_model": "string", "AgentProposal.repair_effort": "string",

	"JobSummary.job_id": "id", "JobSummary.state": "string", "JobSummary.empty": "boolean",
	"JobSummary.pull_request.state": "string", "JobSummary.pull_request.build_state": "string",
	"JobSummary.code.commits": "int", "JobSummary.code.files_changed": "int",
	"JobSummary.code.lines_added": "int", "JobSummary.code.lines_removed": "int",
	"JobSummary.issues.items.status_from": "string", "JobSummary.issues.items.status_to": "string",
	"JobSummary.issues.total": "int", "JobSummary.issues.more": "int", "JobSummary.issues.hidden": "int",
	"JobSummary.comments.items.target_key": "string", "JobSummary.comments.items.target_text": "string",
	"JobSummary.comments.items.project_key": "string",
	"JobSummary.comments.total":             "int", "JobSummary.comments.more": "int", "JobSummary.comments.hidden": "int",
	"JobSummary.pages.items.project_key": "string",
	"JobSummary.pages.total":             "int", "JobSummary.pages.more": "int", "JobSummary.pages.hidden": "int",
	"JobSummary.brain.items.target": "string",
	"JobSummary.brain.total":        "int", "JobSummary.brain.more": "int", "JobSummary.brain.hidden": "int",
	"JobSummary.builds.total": "int", "JobSummary.builds.items.command": "string",
	"JobSummary.builds.items.state": "string", "JobSummary.builds.items.exit_code": "int|null",
	"JobSummary.builds.more": "int",
	"JobSummary.tokens_used": "int", "JobSummary.cache_read_tokens": "int", "JobSummary.work_ms": "int",
	"JobSummary.open_ends.count": "int", "JobSummary.open_ends.detail": "string",
	"Conversation.from_id": "id|null", "Conversation.to_ids": "id[]", "ConversationMessagesPage.agent_a": "id|null", "ConversationMessagesPage.agent_b": "id|null",
	"connection_id": "id",
}
