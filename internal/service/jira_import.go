package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/outbound"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	// ImportSourceJiraCloud identifies Jira Cloud (/rest/api/3).
	ImportSourceJiraCloud = "jira_cloud"
	// ImportSourceJiraServer identifies self-hosted Jira Data Center / Server (/rest/api/2).
	ImportSourceJiraServer = "jira_server"

	jiraPhaseMetadata = "metadata"
	jiraPhaseIssues   = "issues"
	jiraPhaseFinalize = "finalize"

	jiraMaxIssuesLimit = jira.MaxIssues
	jiraMaxItemsLimit  = jira.MaxItems
	jiraNoteDetailMax  = 240
)

var jiraIssueFields = []string{
	"summary",
	"description",
	"environment",
	"issuetype",
	"status",
	"priority",
	"resolution",
	"resolutiondate",
	"components",
	"fixVersions",
	"versions",
	"labels",
	"timetracking",
	"timeoriginalestimate",
	"timeestimate",
	"duedate",
	"parent",
	"created",
	"updated",
	"assignee",
	"reporter",
	"security",
	"issuelinks",
	"attachment",
	"comment",
	"worklog",
	"watches",
	"votes",
}

// ImportSourceProject describes a Jira project visible through a connection,
// together with Kura key availability in the target workspace.
type ImportSourceProject struct {
	ID             string `json:"id"`
	Key            string `json:"key"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	ProjectTypeKey string `json:"project_type_key"`
	Archived       bool   `json:"archived"`
	KeyValid       bool   `json:"key_valid"`
	KeyIssue       string `json:"key_issue"`
	SuggestedKey   string `json:"suggested_key"`
}

// JiraPersonChoice maps one Jira user key to an optional Kura user ID.
type JiraPersonChoice struct {
	UserID       string `json:"user_id"`
	AddToProject bool   `json:"add_to_project"`
}

// JiraMapping holds the active or chosen mapping for a Jira import.
type JiraMapping struct {
	TargetKey      string                      `json:"target_key"`
	Types          map[string]string           `json:"types"`
	Statuses       map[string]string           `json:"statuses"`
	Priorities     map[string]string           `json:"priorities"`
	PointsField    string                      `json:"points_field"`
	StartDateField string                      `json:"start_date_field"`
	People         map[string]JiraPersonChoice `json:"people"`
	CreditOthers   bool                        `json:"credit_others"`
	IncludeHistory bool                        `json:"include_history"`
}

// JiraMappingInput updates selected mapping choices on a Jira dry run.
type JiraMappingInput struct {
	TargetKey      *string                     `json:"target_key,omitempty"`
	Types          map[string]string           `json:"types,omitempty"`
	Statuses       map[string]string           `json:"statuses,omitempty"`
	Priorities     map[string]string           `json:"priorities,omitempty"`
	PointsField    *string                     `json:"points_field,omitempty"`
	StartDateField *string                     `json:"start_date_field,omitempty"`
	People         map[string]JiraPersonChoice `json:"people,omitempty"`
	CreditOthers   *bool                       `json:"credit_others,omitempty"`
	IncludeHistory *bool                       `json:"include_history,omitempty"`
	// Outside defaults to true; only a workspace manager in the browser may set false.
	Outside *bool `json:"outside,omitempty"`
}

// ImportCheckInput starts a Jira dry run on a saved connection.
type ImportCheckInput struct {
	SourceKey string            `json:"source_key"`
	TargetKey string            `json:"target_key,omitempty"`
	Mapping   *JiraMappingInput `json:"mapping,omitempty"`
	// Outside defaults to true; only a workspace manager in the browser may set false.
	Outside *bool `json:"outside,omitempty"`
}

// JiraDryRunCounts summarizes everything seen in the dry run.
type JiraDryRunCounts struct {
	Issues             int64 `json:"issues"`
	RestrictedIssues   int64 `json:"restricted_issues"`
	TooLargeIssues     int64 `json:"too_large_issues"`
	Comments           int64 `json:"comments"`
	InternalComments   int64 `json:"internal_comments"`
	RestrictedComments int64 `json:"restricted_comments"`
	Worklogs           int64 `json:"worklogs"`
	RestrictedWorklogs int64 `json:"restricted_worklogs"`
	Links              int64 `json:"links"`
	CrossProjectLinks  int64 `json:"cross_project_links"`
	EpicAsRelates      int64 `json:"epic_as_relates"`
	SubtasksPromoted   int64 `json:"subtasks_promoted"`
	RemoteLinks        int64 `json:"remote_links"`
	DroppedRemoteLinks int64 `json:"dropped_remote_links"`
	Files              int64 `json:"files"`
	RestrictedFiles    int64 `json:"restricted_files"`
	OversizedFiles     int64 `json:"oversized_files"`
	FileBytes          int64 `json:"file_bytes"`
	Labels             int64 `json:"labels"`
	Components         int64 `json:"components"`
	Versions           int64 `json:"versions"`
	Sprints            int64 `json:"sprints"`
	EarlierSprints     int64 `json:"earlier_sprints"`
	DemotedSprints     int64 `json:"demoted_sprints"`
	Watchers           int64 `json:"watchers"`
	Votes              int64 `json:"votes"`
	CustomFields       int64 `json:"custom_fields"`
	UnsupportedFields  int64 `json:"unsupported_fields"`
	FieldOverflows     int64 `json:"field_overflows"`
	InvalidEstimates   int64 `json:"invalid_estimates"`
	StartAfterDue      int64 `json:"start_after_due"`
	MaxIssueNumber     int64 `json:"max_issue_number"`
}

// JiraDryRunPerson shows one Jira user and their proposed or chosen Kura match.
// Email is visible only to callers with workspace email access and is cleared when the token is removed.
type JiraDryRunPerson struct {
	JiraKey          string `json:"jira_key"`
	DisplayName      string `json:"display_name"`
	Email            string `json:"email"`
	EmailState       string `json:"email_state"`
	ProposedUserID   string `json:"proposed_user_id"`
	ProposedUserName string `json:"proposed_user_name"`
	MatchReason      string `json:"match_reason"`
	UserID           string `json:"user_id"`
	AddToProject     bool   `json:"add_to_project"`
	IssueCount       int64  `json:"issue_count"`
	CommentCount     int64  `json:"comment_count"`
	WorklogCount     int64  `json:"worklog_count"`
}

// JiraDryRunLabel summarizes whether a Jira label reuses an existing workspace label.
type JiraDryRunLabel struct {
	Name   string `json:"name"`
	Reused bool   `json:"reused"`
}

// JiraDryRunItem describes something left out, reported, or warned about in a dry run.
type JiraDryRunItem struct {
	Kind   string `json:"kind"`
	Count  int64  `json:"count"`
	Detail string `json:"detail"`
}

// JiraDryRunRefusal describes something that would be refused or skipped on import.
type JiraDryRunRefusal struct {
	Code         string `json:"code"`
	Target       string `json:"target"`
	Detail       string `json:"detail"`
	SizeBytes    int64  `json:"size_bytes,omitempty"`
	LimitBytes   int64  `json:"limit_bytes,omitempty"`
	SuggestedKey string `json:"suggested_key,omitempty"`
}

// JiraDryRun is the complete result produced by a Jira dry run.
type JiraDryRun struct {
	ReadyToStart   bool                     `json:"ready_to_start"`
	Project        jira.MappedProject       `json:"project"`
	KeyValid       bool                     `json:"key_valid"`
	KeyIssue       string                   `json:"key_issue"`
	SuggestedKey   string                   `json:"suggested_key"`
	Counts         JiraDryRunCounts         `json:"counts"`
	Types          []jira.MappedIssueType   `json:"types"`
	Statuses       []jira.MappedStatus      `json:"statuses"`
	AddedStatuses  []string                 `json:"added_statuses"`
	Priorities     []jira.MappedPriority    `json:"priorities"`
	PriorityMerges []jira.PriorityMerge     `json:"priority_merges"`
	SpecialFields  jira.SpecialFields       `json:"special_fields"`
	CustomFields   []jira.MappedCustomField `json:"custom_fields"`
	HasResolution  bool                     `json:"has_resolution"`
	HasComponents  bool                     `json:"has_components"`
	HasOrigEst     bool                     `json:"has_original_estimate"`
	HasRank        bool                     `json:"has_rank"`
	Labels         []JiraDryRunLabel        `json:"labels"`
	Releases       []jira.MappedRelease     `json:"releases"`
	Sprints        []jira.MappedSprint      `json:"sprints"`
	People         []JiraDryRunPerson       `json:"people"`
	RelatesLinks   map[string]int64         `json:"relates_links"`
	MaxUploadBytes int64                    `json:"max_upload_bytes"`
	DiskFreeBytes  *uint64                  `json:"disk_free_bytes"`
	LeftOut        []JiraDryRunItem         `json:"left_out"`
	Warnings       []JiraDryRunItem         `json:"warnings"`
	Refused        []JiraDryRunRefusal      `json:"refused"`
}

// ImportRun is the public API representation of a dry run or import run.
type ImportRun struct {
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
	Mapping      JiraMapping            `json:"mapping"`
	DryRun       *JiraDryRun            `json:"dry_run"`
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

type jiraDryRunFieldFact struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	SchemaType       string `json:"schema_type"`
	SchemaCustom     string `json:"schema_custom,omitempty"`
	KuraType         string `json:"kura_type,omitempty"`
	Mode             string `json:"mode"`
	IssueCount       int64  `json:"issue_count"`
	OverflowCount    int64  `json:"overflow_count,omitempty"`
	OptionCount      int    `json:"option_count,omitempty"`
	TooManyOptions   bool   `json:"too_many_options,omitempty"`
	TruncatedOptions int    `json:"truncated_options,omitempty"`
}

type jiraPointsFieldFact struct {
	OutOfRange int64 `json:"out_of_range"`
}

type jiraStartDateFieldFact struct {
	AfterDue int64 `json:"after_due"`
}

type jiraDryRunFacts struct {
	AllFields        []jiraDryRunFieldFact             `json:"all_fields,omitempty"`
	EpicParentPairs  map[string]int64                  `json:"epic_parent_pairs,omitempty"`
	ResDatesByStatus map[string]int64                  `json:"res_dates_by_status,omitempty"`
	PointsStats      map[string]jiraPointsFieldFact    `json:"points_stats,omitempty"`
	StartDateStats   map[string]jiraStartDateFieldFact `json:"start_date_stats,omitempty"`
	CompTooManyOpts  bool                              `json:"comp_too_many_opts,omitempty"`
	CompOptCount     int                               `json:"comp_opt_count,omitempty"`
	CompTruncOpts    int                               `json:"comp_trunc_opts,omitempty"`
	ResTooManyOpts   bool                              `json:"res_too_many_opts,omitempty"`
	ResOptCount      int                               `json:"res_opt_count,omitempty"`
	ResTruncOpts     int                               `json:"res_trunc_opts,omitempty"`
	ProposedReasons  map[string]string                 `json:"proposed_reasons,omitempty"`
}

type jiraStoredMapping struct {
	Mapping                JiraMapping       `json:"mapping"`
	DryRun                 *JiraDryRun       `json:"dry_run,omitempty"`
	Facts                  *jiraDryRunFacts  `json:"facts,omitempty"`
	Report                 *JiraImportReport `json:"report,omitempty"`
	PointsFieldExplicit    bool              `json:"points_field_explicit,omitempty"`
	StartDateFieldExplicit bool              `json:"start_date_field_explicit,omitempty"`
}

func defaultJiraMapping() JiraMapping {
	return JiraMapping{
		Types:          map[string]string{},
		Statuses:       map[string]string{},
		Priorities:     map[string]string{},
		People:         map[string]JiraPersonChoice{},
		IncludeHistory: true,
	}
}

func normalizeJiraMapping(m *JiraMapping) {
	if m.Types == nil {
		m.Types = map[string]string{}
	}
	if m.Statuses == nil {
		m.Statuses = map[string]string{}
	}
	if m.Priorities == nil {
		m.Priorities = map[string]string{}
	}
	if m.People == nil {
		m.People = map[string]JiraPersonChoice{}
	}
}

func normalizeJiraDryRun(d *JiraDryRun) {
	if d == nil {
		return
	}
	if d.Types == nil {
		d.Types = []jira.MappedIssueType{}
	}
	if d.Statuses == nil {
		d.Statuses = []jira.MappedStatus{}
	}
	if d.AddedStatuses == nil {
		d.AddedStatuses = []string{}
	}
	if d.Priorities == nil {
		d.Priorities = []jira.MappedPriority{}
	}
	if d.PriorityMerges == nil {
		d.PriorityMerges = []jira.PriorityMerge{}
	}
	if d.CustomFields == nil {
		d.CustomFields = []jira.MappedCustomField{}
	}
	if d.Labels == nil {
		d.Labels = []JiraDryRunLabel{}
	}
	if d.Releases == nil {
		d.Releases = []jira.MappedRelease{}
	}
	if d.Sprints == nil {
		d.Sprints = []jira.MappedSprint{}
	}
	if d.People == nil {
		d.People = []JiraDryRunPerson{}
	}
	if d.RelatesLinks == nil {
		d.RelatesLinks = map[string]int64{}
	}
	if d.LeftOut == nil {
		d.LeftOut = []JiraDryRunItem{}
	}
	if d.Warnings == nil {
		d.Warnings = []JiraDryRunItem{}
	}
	if d.Refused == nil {
		d.Refused = []JiraDryRunRefusal{}
	}
}

func decodeJiraStored(raw json.RawMessage) jiraStoredMapping {
	var st jiraStoredMapping
	st.Mapping = defaultJiraMapping()
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &st)
	}
	normalizeJiraMapping(&st.Mapping)
	normalizeJiraDryRun(st.DryRun)
	return st
}

func importRunView(imp Import, seesEmails bool) ImportRun {
	stored := decodeJiraStored(imp.Mapping)
	if stored.DryRun != nil && !seesEmails {
		for i := range stored.DryRun.People {
			stored.DryRun.People[i].Email = ""
		}
	}
	counts := imp.Counts
	if counts == nil {
		counts = map[string]ImportCount{}
	}
	noteCounts := imp.NoteCounts
	if noteCounts == nil {
		noteCounts = map[string]int64{}
	}
	return ImportRun{
		ID: imp.ID, WorkspaceID: imp.WorkspaceID, ConnectionID: imp.ConnectionID, ProjectID: imp.ProjectID,
		Source: imp.Source, SourceSite: imp.SourceSite, SourceKey: imp.SourceKey, SourceName: imp.SourceName, TargetKey: imp.TargetKey,
		Mode: imp.Mode, State: imp.State, Mapping: stored.Mapping, DryRun: stored.DryRun,
		Counts: counts, NoteCounts: noteCounts, WaitUntil: imp.WaitUntil,
		ProgressAt: imp.ProgressAt, StopReason: imp.StopReason, Outside: imp.Outside,
		StartedBy: imp.StartedBy, StartedVia: imp.StartedVia, FinishedAt: imp.FinishedAt,
		LastTurnAt: imp.LastTurnAt, CreatedAt: imp.CreatedAt, UpdatedAt: imp.UpdatedAt,
	}
}

func jiraKindOfSource(source string) (jira.Kind, bool) {
	switch source {
	case ImportSourceJiraCloud:
		return jira.KindCloud, true
	case ImportSourceJiraServer:
		return jira.KindServer, true
	default:
		return "", false
	}
}

func (s *Service) registerJiraSources() {
	s.RegisterImportSource(&jiraImportSource{kind: jira.KindCloud, source: ImportSourceJiraCloud})
	s.RegisterImportSource(&jiraImportSource{kind: jira.KindServer, source: ImportSourceJiraServer})
}

func (s *Service) newJiraClient(kind jira.Kind, address, account, token string) (*jira.Client, error) {
	opts := jira.Options{
		Kind:    kind,
		BaseURL: address,
		Email:   account,
		Token:   token,
		Policy:  outbound.Policy{AllowedPrivateHosts: s.Cfg.ImportPrivateHosts},
		Now:     s.clock,
	}
	if s.jiraHTTP != nil {
		opts.HTTP = s.jiraHTTP
	}
	return jira.New(opts)
}

func jiraServiceError(err error, token string) error {
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*jira.Error](err); ok {
		switch e.Kind {
		case jira.ErrBlocked:
			return invalid("Address is not allowed; list exact host:port values in KURA_IMPORT_PRIVATE_HOSTS to allow a private Jira host (cloud metadata addresses stay refused)")
		case jira.ErrAuth:
			return invalid("Jira refused the credentials. Check the email address and token, then try again")
		case jira.ErrRedirect:
			return invalid("Jira returned a redirect, which is not followed. Enter the final Jira address")
		case jira.ErrWait:
			return fail(http.StatusTooManyRequests, "rate_limited", "Jira asked to wait before answering. Try again later")
		case jira.ErrNotFound:
			return fail(http.StatusBadGateway, "import_bad_response", "Jira did not find the requested resource. Check the address and project key")
		case jira.ErrTooLarge:
			return fail(http.StatusBadGateway, "import_bad_response", "Jira sent a response larger than the allowed limit")
		case jira.ErrBadResponse:
			return fail(http.StatusBadGateway, "import_bad_response", "Jira returned an unexpected response")
		case jira.ErrUnreachable:
			return fail(http.StatusBadGateway, "import_unreachable", "Could not reach Jira. Check the address and try again")
		}
	}
	_ = redactImportToken(err.Error(), token)
	return fail(http.StatusBadGateway, "import_unreachable", "Could not reach Jira. Check the address and try again")
}

// takeImportTry limits how often the server tries an import source for somebody,
// because each try is a request to an address that they name. A person and their
// agents share the count.
func (s *Service) takeImportTry(ctx context.Context, a Actor) error {
	var person string
	if err := s.DB.Q().Get(ctx, &person, `SELECT COALESCE(owner_id, id) FROM users WHERE id = ?`, firstNonEmpty(a.AgentID, a.UserID)); err != nil {
		return orNotFound(err)
	}
	_, err := s.limits.take(limit{"import-try:" + person, maxImportTries})
	return err
}

// maxImportTries counts over the window of s.limits, 15 minutes.
const maxImportTries = 10

// ConnectImport verifies address policy, credentials, and reachability against Jira,
// then saves the connection with its token sealed.
func (s *Service) ConnectImport(ctx context.Context, a Actor, workspaceID string, in ImportConnectionInput) (ImportConnection, error) {
	if a.outsideConfined() {
		return ImportConnection{}, errOutsideScope
	}
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, workspaceID, canWrite); err != nil {
		return ImportConnection{}, err
	}
	kindName, err := line("Import source", in.Kind, 1, 64)
	if err != nil {
		return ImportConnection{}, err
	}
	jiraKind, ok := jiraKindOfSource(kindName)
	if !ok {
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
	if jiraKind == jira.KindCloud && account == "" {
		return ImportConnection{}, invalid("Jira Cloud requires an email address and API token")
	}
	if jiraKind == jira.KindServer && account != "" {
		return ImportConnection{}, invalid("Self-hosted Jira uses a personal access token, not an email and password")
	}
	if err := s.takeImportTry(ctx, a); err != nil {
		return ImportConnection{}, err
	}
	client, err := s.newJiraClient(jiraKind, address, account, token)
	if err != nil {
		return ImportConnection{}, jiraServiceError(err, token)
	}
	if _, err := client.Myself(ctx); err != nil {
		return ImportConnection{}, jiraServiceError(err, token)
	}
	in.Kind, in.Address, in.Account, in.Token = kindName, address, account, token
	return s.CreateImportConnection(ctx, a, workspaceID, in)
}

// ImportConnectionViews lists import connections in a workspace visible to the caller.
// Sealed tokens are never returned.
func (s *Service) ImportConnectionViews(ctx context.Context, a Actor, workspaceID string) ([]ImportConnection, error) {
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	q := s.DB.Q()
	role, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite)
	if err != nil {
		return nil, err
	}
	var rows []importConnectionRow
	if workspaceLevel(role) == canManage && a.Person() == nil {
		err = q.Select(ctx, &rows, `SELECT `+importConnectionColumns+` FROM import_connections WHERE workspace_id = ? ORDER BY id DESC`, workspaceID)
	} else {
		err = q.Select(ctx, &rows, `SELECT `+importConnectionColumns+` FROM import_connections WHERE workspace_id = ? AND created_by IN `+oneAgent+` ORDER BY id DESC`, workspaceID, a.UserID)
	}
	if err != nil {
		return nil, err
	}
	out := make([]ImportConnection, len(rows))
	for i, r := range rows {
		out[i] = r.view()
	}
	return out, nil
}

// UpdateImportConnectionToken verifies a new token against the connection's Jira
// server using the same address policy as ConnectImport, then seals and saves it.
func (s *Service) UpdateImportConnectionToken(ctx context.Context, a Actor, id, rawToken string) (ImportConnection, error) {
	if a.outsideConfined() {
		return ImportConnection{}, errOutsideScope
	}
	conn, _, err := s.checkImportConnectionAccess(ctx, s.DB.Q(), a, id)
	if err != nil {
		return ImportConnection{}, err
	}
	jiraKind, ok := jiraKindOfSource(conn.Kind)
	if !ok {
		return ImportConnection{}, invalid("Unknown import source")
	}
	token, err := validateImportToken(rawToken)
	if err != nil {
		return ImportConnection{}, err
	}
	if err := s.takeImportTry(ctx, a); err != nil {
		return ImportConnection{}, err
	}
	client, err := s.newJiraClient(jiraKind, conn.Address, conn.Account, token)
	if err != nil {
		return ImportConnection{}, jiraServiceError(err, token)
	}
	if _, err := client.Myself(ctx); err != nil {
		return ImportConnection{}, jiraServiceError(err, token)
	}
	return s.SetImportConnectionToken(ctx, a, id, token)
}

// ImportRunViews lists Jira import runs and dry runs in a workspace visible to the caller.
// Large dry-run payloads are omitted from the list; fetch GET /imports/{id} for the full view.
func (s *Service) ImportRunViews(ctx context.Context, a Actor, workspaceID string) ([]ImportRun, error) {
	runs, err := s.ImportRuns(ctx, a, workspaceID)
	if err != nil {
		return nil, err
	}
	m, err := s.membership(ctx, s.DB.Q(), a, workspaceID)
	if err != nil {
		return nil, err
	}
	seesEmails := m.seesEmails()
	out := make([]ImportRun, len(runs))
	for i, imp := range runs {
		v := importRunView(imp, seesEmails)
		v.DryRun = nil
		out[i] = v
	}
	return out, nil
}

// ImportSourceProjects lists Jira projects accessible on the connection and reports
// whether each key is available in the connection's workspace.
func (s *Service) ImportSourceProjects(ctx context.Context, a Actor, connectionID string) ([]ImportSourceProject, error) {
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	conn, _, err := s.checkImportConnectionAccess(ctx, s.DB.Q(), a, connectionID)
	if err != nil {
		return nil, err
	}
	jiraKind, ok := jiraKindOfSource(conn.Kind)
	if !ok {
		return nil, invalid("Unknown import source")
	}
	nowMs := s.clock().UnixMilli()
	if conn.Token == nil || *conn.Token == "" {
		return nil, errImportTokenMissing
	}
	if conn.TokenExpiresAt != nil && *conn.TokenExpiresAt <= nowMs {
		_ = s.expireImportConnectionToken(ctx, conn.ID, nowMs)
		return nil, errImportTokenMissing
	}
	token, err := s.unsealImportToken(conn.ID, *conn.Token)
	if err != nil {
		return nil, errImportTokenMissing
	}
	client, err := s.newJiraClient(jiraKind, conn.Address, conn.Account, token)
	if err != nil {
		return nil, jiraServiceError(err, token)
	}
	projects, err := client.Projects(ctx)
	if err != nil {
		return nil, jiraServiceError(err, token)
	}
	taken, err := workspaceTakenKeysQ(ctx, s.DB.Q(), conn.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]ImportSourceProject, 0, len(projects))
	for _, p := range projects {
		proposed, valid, issue := jira.ProposeKey(p.Key, p.Name, func(k string) bool { return taken[k] })
		out = append(out, ImportSourceProject{
			ID:             p.ID,
			Key:            p.Key,
			Name:           p.Name,
			Description:    strings.TrimSpace(p.Description),
			ProjectTypeKey: p.ProjectTypeKey,
			Archived:       p.Archived,
			KeyValid:       valid,
			KeyIssue:       issue,
			SuggestedKey:   proposed,
		})
	}
	return out, nil
}

func validateTargetKeyChoice(raw, sourceKey, sourceName string, taken map[string]bool) (string, error) {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	proposed, _, _ := jira.ProposeKey(firstNonEmpty(sourceKey, upper), sourceName, func(k string) bool { return taken[k] })
	if !jira.ValidProjectKey(upper) {
		return "", invalid("The key must be 2 to 10 letters and digits and start with a letter. Choose a different target_key, such as " + proposed)
	}
	if taken[upper] {
		return "", fail(http.StatusConflict, "exists", "Another project uses or used this key. Choose a different target_key, such as "+proposed)
	}
	return upper, nil
}

type wsMemberRow struct {
	ID         string  `db:"id"`
	Name       string  `db:"name"`
	Kind       string  `db:"kind"`
	Email      *string `db:"email"`
	VerifiedAt *int64  `db:"email_verified_at"`
	DisabledAt *int64  `db:"disabled_at"`
	Role       string  `db:"role"`
}

func loadWorkspaceMembersForImport(ctx context.Context, q *store.Q, workspaceID string) ([]wsMemberRow, error) {
	var rows []wsMemberRow
	err := q.Select(ctx, &rows, `SELECT u.id, u.name, u.kind, u.email, u.email_verified_at, u.disabled_at, wm.role
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = ?`, workspaceID)
	return rows, err
}

func validateJiraMappingInput(ctx context.Context, q *store.Q, a Actor, workspaceID, role, sourceKey, sourceName string, dryRun *JiraDryRun, in JiraMappingInput, base JiraMapping) (JiraMapping, error) {
	out := JiraMapping{
		TargetKey:      base.TargetKey,
		Types:          maps.Clone(base.Types),
		Statuses:       maps.Clone(base.Statuses),
		Priorities:     maps.Clone(base.Priorities),
		PointsField:    base.PointsField,
		StartDateField: base.StartDateField,
		People:         maps.Clone(base.People),
		CreditOthers:   base.CreditOthers,
		IncludeHistory: base.IncludeHistory,
	}
	normalizeJiraMapping(&out)
	managed := workspaceLevel(role) == canManage && a.Person() == nil

	if in.TargetKey != nil {
		tk := strings.TrimSpace(*in.TargetKey)
		if tk == "" {
			out.TargetKey = ""
		} else {
			taken, err := workspaceTakenKeysQ(ctx, q, workspaceID)
			if err != nil {
				return out, err
			}
			validKey, err := validateTargetKeyChoice(tk, sourceKey, sourceName, taken)
			if err != nil {
				return out, err
			}
			out.TargetKey = validKey
		}
	}

	if in.IncludeHistory != nil {
		out.IncludeHistory = *in.IncludeHistory
	}

	if in.CreditOthers != nil {
		if *in.CreditOthers && !managed {
			if a.byProgram() {
				return out, errSession
			}
			return out, fail(http.StatusForbidden, "forbidden", "Only someone who manages the workspace in the browser can credit other people with their work")
		}
		out.CreditOthers = *in.CreditOthers
	}

	if len(in.Types) > 0 {
		knownTypes := map[string]bool{}
		if dryRun != nil {
			for _, t := range dryRun.Types {
				knownTypes[t.ID] = true
			}
		}
		for typeID, level := range in.Types {
			if dryRun != nil && !knownTypes[typeID] {
				return out, invalid("Unknown Jira issue type " + QuoteName(typeID) + ". Use one of the type IDs returned by the dry run")
			}
			lvl := strings.TrimSpace(level)
			if !jira.ValidTypeLevel(lvl) {
				return out, invalid("Unknown issue type level " + QuoteName(lvl) + ". Valid: epic, standard, subtask")
			}
			out.Types[typeID] = lvl
		}
		if dryRun != nil {
			hasStandard := false
			for _, t := range dryRun.Types {
				lvl := t.Level
				if override, ok := out.Types[t.ID]; ok {
					lvl = override
				}
				if lvl == jira.TypeLevelStandard {
					hasStandard = true
					break
				}
			}
			if !hasStandard {
				return out, fail(http.StatusConflict, "needed", `A project needs at least one standard issue type. Set at least one type in types to "standard"`)
			}
		}
	}

	if len(in.Statuses) > 0 {
		knownStatuses := map[string]bool{}
		if dryRun != nil {
			for _, st := range dryRun.Statuses {
				if !st.Added {
					knownStatuses[st.ID] = true
				}
			}
		}
		for statusID, cat := range in.Statuses {
			if dryRun != nil && !knownStatuses[statusID] {
				return out, invalid("Unknown Jira status " + QuoteName(statusID) + ". Use one of the status IDs returned by the dry run")
			}
			c := strings.TrimSpace(cat)
			if !jira.ValidStatusCategory(c) {
				return out, invalid("Unknown status category " + QuoteName(c) + ". Valid: backlog, todo, in_progress, done")
			}
			out.Statuses[statusID] = c
		}
	}

	if len(in.Priorities) > 0 {
		knownPriorities := map[string]bool{}
		if dryRun != nil {
			for _, p := range dryRun.Priorities {
				knownPriorities[p.Name] = true
			}
		}
		for name, pri := range in.Priorities {
			if dryRun != nil && !knownPriorities[name] {
				return out, invalid("Unknown Jira priority " + QuoteName(name) + ". Use one of the priority names returned by the dry run")
			}
			pv := strings.TrimSpace(pri)
			if !jira.ValidPriority(pv) {
				return out, invalid("Unknown priority " + QuoteName(pv) + ". Valid: none, low, medium, high, urgent")
			}
			out.Priorities[name] = pv
		}
	}

	if in.PointsField != nil {
		fid := strings.TrimSpace(*in.PointsField)
		if fid != "" && dryRun != nil {
			var validIDs []string
			found := false
			for _, c := range dryRun.SpecialFields.PointsCandidates {
				validIDs = append(validIDs, c.ID)
				if c.ID == fid {
					found = true
				}
			}
			if !found {
				avail := "none"
				if len(validIDs) > 0 {
					avail = strings.Join(validIDs, ", ")
				}
				return out, invalid("Field " + QuoteName(fid) + " cannot be used for story points. Choose a numeric field ID (" + avail + ") or leave points_field empty")
			}
		}
		out.PointsField = fid
	}

	if in.StartDateField != nil {
		fid := strings.TrimSpace(*in.StartDateField)
		if fid != "" && dryRun != nil {
			var validIDs []string
			found := false
			for _, c := range dryRun.SpecialFields.StartDateCandidates {
				validIDs = append(validIDs, c.ID)
				if c.ID == fid {
					found = true
				}
			}
			if !found {
				avail := "none"
				if len(validIDs) > 0 {
					avail = strings.Join(validIDs, ", ")
				}
				return out, invalid("Field " + QuoteName(fid) + " cannot be used for the start date. Choose a date field ID (" + avail + ") or leave start_date_field empty")
			}
		}
		out.StartDateField = fid
	}

	if len(in.People) > 0 {
		knownPeople := map[string]bool{}
		if dryRun != nil {
			for _, p := range dryRun.People {
				knownPeople[p.JiraKey] = true
			}
		}
		members, err := loadWorkspaceMembersForImport(ctx, q, workspaceID)
		if err != nil {
			return out, err
		}
		byID := make(map[string]wsMemberRow, len(members))
		for _, m := range members {
			byID[m.ID] = m
		}
		for jiraKey, choice := range in.People {
			if dryRun != nil && !knownPeople[jiraKey] {
				return out, invalid("Unknown Jira user " + QuoteName(jiraKey) + ". Use one of the jira_key values returned by the dry run")
			}
			uid := strings.TrimSpace(choice.UserID)
			if uid == "" {
				if choice.AddToProject {
					return out, invalid("Choose a Kura account before setting add_to_project, or leave add_to_project false")
				}
				out.People[jiraKey] = JiraPersonChoice{UserID: "", AddToProject: false}
				continue
			}
			if !managed && uid != a.UserID {
				return out, fail(http.StatusForbidden, "forbidden", "Only someone who manages the workspace in the browser can match Jira users to other Kura accounts. Leave user_id empty to keep the name as text")
			}
			m, ok := byID[uid]
			if !ok || m.DisabledAt != nil || m.Kind != "human" {
				return out, invalid("Account " + QuoteName(uid) + " is not an active member of this workspace. Invite or activate it first, or leave user_id empty to keep the name as text")
			}
			if choice.AddToProject {
				if !managed {
					return out, fail(http.StatusForbidden, "forbidden", "Only someone who manages the workspace in the browser can add matched people to the new project")
				}
				if workspaceLevel(m.Role) < canWrite {
					return out, invalid("A workspace viewer cannot be added as a project member for assignments. Change their workspace role to member first, or leave add_to_project false")
				}
			}
			out.People[jiraKey] = JiraPersonChoice{UserID: uid, AddToProject: choice.AddToProject}
		}
	}
	return out, nil
}

func workspaceTakenKeysQ(ctx context.Context, q *store.Q, workspaceID string) (map[string]bool, error) {
	var keys []string
	if err := q.Select(ctx, &keys, `SELECT key FROM projects WHERE workspace_id = ? UNION SELECT key FROM project_keys WHERE workspace_id = ?`, workspaceID, workspaceID); err != nil {
		return nil, err
	}
	taken := make(map[string]bool, len(keys))
	for _, k := range keys {
		taken[strings.ToUpper(strings.TrimSpace(k))] = true
	}
	return taken, nil
}

// StartImportCheck validates input and queues a Jira dry run that writes only
// its own row in imports and capped detail rows in import_notes.
func (s *Service) StartImportCheck(ctx context.Context, a Actor, connectionID string, in ImportCheckInput) (ImportRun, error) {
	if a.outsideConfined() {
		return ImportRun{}, errOutsideScope
	}
	sourceKey, err := line("Source key", in.SourceKey, 1, 255)
	if err != nil {
		return ImportRun{}, err
	}
	outside := true
	if in.Outside != nil {
		outside = *in.Outside
	} else if in.Mapping != nil && in.Mapping.Outside != nil {
		outside = *in.Mapping.Outside
	}
	q := s.DB.Q()
	conn, role, err := s.checkImportConnectionAccess(ctx, q, a, connectionID)
	if err != nil {
		return ImportRun{}, err
	}
	if _, ok := jiraKindOfSource(conn.Kind); !ok {
		return ImportRun{}, invalid("Unknown import source")
	}
	if err := checkImportOutsideChoice(role, a, outside); err != nil {
		return ImportRun{}, err
	}
	taken, err := workspaceTakenKeysQ(ctx, q, conn.WorkspaceID)
	if err != nil {
		return ImportRun{}, err
	}
	targetKey := strings.TrimSpace(in.TargetKey)
	if targetKey != "" {
		targetKey, err = validateTargetKeyChoice(targetKey, sourceKey, "", taken)
		if err != nil {
			return ImportRun{}, err
		}
	}
	mapping := defaultJiraMapping()
	mapping.TargetKey = targetKey
	if in.Mapping != nil {
		mapping, err = validateJiraMappingInput(ctx, q, a, conn.WorkspaceID, role, sourceKey, "", nil, *in.Mapping, mapping)
		if err != nil {
			return ImportRun{}, err
		}
		if mapping.TargetKey != "" {
			targetKey = mapping.TargetKey
		}
	}
	stored := jiraStoredMapping{Mapping: mapping}
	if in.Mapping != nil {
		stored.PointsFieldExplicit = in.Mapping.PointsField != nil
		stored.StartDateFieldExplicit = in.Mapping.StartDateField != nil
	}
	rawMapping, err := json.Marshal(stored)
	if err != nil {
		return ImportRun{}, err
	}
	imp, err := s.CreateImport(ctx, a, CreateImportInput{
		ConnectionID: connectionID,
		SourceKey:    sourceKey,
		TargetKey:    targetKey,
		Mode:         ImportModeDryRun,
		Mapping:      rawMapping,
		Outside:      &outside,
	})
	if err != nil {
		return ImportRun{}, err
	}
	m, err := s.membership(ctx, q, a, conn.WorkspaceID)
	if err != nil {
		return ImportRun{}, err
	}
	return importRunView(imp, m.seesEmails()), nil
}

// ImportRunView returns one import or dry-run result, hiding email addresses
// unless the caller may view workspace email addresses.
func (s *Service) ImportRunView(ctx context.Context, a Actor, id string) (ImportRun, error) {
	if a.outsideConfined() {
		return ImportRun{}, errOutsideScope
	}
	q := s.DB.Q()
	row, _, err := s.checkImportAccess(ctx, q, a, id)
	if err != nil {
		return ImportRun{}, err
	}
	m, err := s.membership(ctx, q, a, row.WorkspaceID)
	if err != nil {
		return ImportRun{}, err
	}
	return importRunView(row.view(), m.seesEmails()), nil
}

// UpdateImportMapping changes mapping choices on a completed or stopped Jira dry run,
// validates every choice, and recomputes the dry-run summary without contacting Jira.
func (s *Service) UpdateImportMapping(ctx context.Context, a Actor, id string, in JiraMappingInput) (ImportRun, error) {
	if a.outsideConfined() {
		return ImportRun{}, errOutsideScope
	}
	var out ImportRun
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		row, _, err := s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", row.WorkspaceID); err != nil {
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
		row, role, err := s.checkImportAccess(ctx, q, a, id)
		if err != nil {
			return err
		}
		if row.Mode != ImportModeDryRun {
			return fail(http.StatusConflict, "wrong_state", "Mapping can only be edited on a dry run before starting the import")
		}
		if row.State == ImportStateRunning || row.State == ImportStateWaiting {
			return errImportActive
		}
		stored := decodeJiraStored(json.RawMessage(row.MappingRaw))
		if stored.DryRun == nil {
			return fail(http.StatusConflict, "wrong_state", "Wait for the dry run to finish before changing the mapping")
		}
		outside := row.Outside
		if in.Outside != nil {
			if err := checkImportOutsideChoice(role, a, *in.Outside); err != nil {
				return err
			}
			outside = *in.Outside
		}
		next, err := validateJiraMappingInput(ctx, q, a, row.WorkspaceID, role, row.SourceKey, row.SourceName, stored.DryRun, in, stored.Mapping)
		if err != nil {
			return err
		}
		taken, err := workspaceTakenKeysQ(ctx, q, row.WorkspaceID)
		if err != nil {
			return err
		}
		clearResolvedMappingRefusals(stored.DryRun, in)
		recomputeJiraDryRun(stored.DryRun, next, stored.Facts, row.SourceKey, taken)
		if in.PointsField != nil {
			stored.PointsFieldExplicit = true
		}
		if in.StartDateField != nil {
			stored.StartDateFieldExplicit = true
		}
		stored.Mapping = next
		rawMapping := toJSON(stored)
		targetKey := firstNonEmpty(next.TargetKey, stored.DryRun.SuggestedKey)
		now := s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE imports SET target_key = ?, mapping = ?, outside = ?, updated_at = ? WHERE id = ?`,
			targetKey, rawMapping, outside, now, id); err != nil {
			return err
		}
		row, err = loadImportRow(ctx, q, id)
		if err != nil {
			return err
		}
		m, err := s.membership(ctx, q, a, row.WorkspaceID)
		if err != nil {
			return err
		}
		out = importRunView(row.view(), m.seesEmails())
		return nil
	})
	return out, err
}

func hasStandardJiraType(types []jira.MappedIssueType) bool {
	for _, t := range types {
		if t.Level == jira.TypeLevelStandard {
			return true
		}
	}
	return false
}

func deriveMatchReason(userID, proposedUserID, proposedReason string) string {
	if userID == proposedUserID {
		if proposedReason != "" {
			return proposedReason
		}
		return "email_missing"
	}
	if userID == "" {
		return "unmatched"
	}
	return "manual"
}

func clearResolvedMappingRefusals(d *JiraDryRun, in JiraMappingInput) {
	d.Refused = slices.DeleteFunc(d.Refused, func(r JiraDryRunRefusal) bool {
		if r.Code != "mapping_invalid" {
			return false
		}
		switch {
		case in.Types != nil && strings.HasPrefix(r.Target, "types."):
			return true
		case in.Statuses != nil && strings.HasPrefix(r.Target, "statuses."):
			return true
		case in.Priorities != nil && strings.HasPrefix(r.Target, "priorities."):
			return true
		case in.PointsField != nil && r.Target == "points_field":
			return true
		case in.StartDateField != nil && r.Target == "start_date_field":
			return true
		case in.People != nil && strings.HasPrefix(r.Target, "people."):
			return true
		}
		return false
	})
}

func recomputeJiraDryRun(d *JiraDryRun, m JiraMapping, facts *jiraDryRunFacts, sourceKey string, taken map[string]bool) {
	// Re-evaluate key validity and refusals.
	checkKey := firstNonEmpty(m.TargetKey, sourceKey)
	proposed, valid, issue := jira.ProposeKey(checkKey, d.Project.Name, func(k string) bool { return taken[k] })
	d.KeyValid, d.KeyIssue, d.SuggestedKey = valid, issue, proposed
	d.Refused = slices.DeleteFunc(d.Refused, func(r JiraDryRunRefusal) bool {
		return r.Code == "key_invalid" || r.Code == "key_taken" || r.Code == "no_standard_type"
	})
	if !valid {
		if issue == jira.KeyIssueInvalid {
			d.Refused = append([]JiraDryRunRefusal{{
				Code:         "key_invalid",
				Target:       checkKey,
				Detail:       "The key must be 2 to 10 letters and digits and start with a letter",
				SuggestedKey: proposed,
			}}, d.Refused...)
		} else {
			d.Refused = append([]JiraDryRunRefusal{{
				Code:         "key_taken",
				Target:       checkKey,
				Detail:       "Another project uses or used this key",
				SuggestedKey: proposed,
			}}, d.Refused...)
		}
	}

	// Apply issue type level overrides and verify at least one standard type exists.
	levelByTypeID := make(map[string]string, len(d.Types))
	for i := range d.Types {
		if lvl, ok := m.Types[d.Types[i].ID]; ok {
			d.Types[i].Level = lvl
		}
		levelByTypeID[d.Types[i].ID] = d.Types[i].Level
	}
	standardOK := hasStandardJiraType(d.Types)
	if !standardOK {
		d.Refused = append(d.Refused, JiraDryRunRefusal{
			Code:   "no_standard_type",
			Target: d.Project.SourceKey,
			Detail: `A project needs at least one standard issue type. Set at least one issue type to "standard" with PATCH /imports/{id}/mapping`,
		})
	}

	// Apply status category overrides and recompute added open/done statuses.
	var baseStatuses []jira.MappedStatus
	catByStatusID := make(map[string]string, len(d.Statuses))
	for _, st := range d.Statuses {
		if st.Added {
			continue
		}
		if cat, ok := m.Statuses[st.ID]; ok {
			st.Category = cat
		}
		catByStatusID[st.ID] = st.Category
		baseStatuses = append(baseStatuses, st)
	}
	d.Statuses, d.AddedStatuses = jira.EnsureOpenAndDoneStatuses(baseStatuses)

	// Apply priority overrides and recompute merges.
	for i := range d.Priorities {
		if pri, ok := m.Priorities[d.Priorities[i].Name]; ok {
			d.Priorities[i].Priority = pri
		}
	}
	d.PriorityMerges = jira.FindPriorityMerges(d.Priorities)

	// Apply special field choices.
	d.SpecialFields.PointsFieldID = m.PointsField
	d.SpecialFields.StartDateFieldID = m.StartDateField

	if facts != nil {
		// Recompute custom fields and their counts, overflows, left-out items, warnings, and option refusals.
		var mappedFields []jira.MappedCustomField
		var customCount, unsupportedCount, overflowCount int64
		truncByField := map[string]int{}
		for _, ff := range facts.AllFields {
			if ff.ID == m.PointsField || ff.ID == m.StartDateField {
				continue
			}
			mf := jira.MappedCustomField{
				ID:             ff.ID,
				Name:           ff.Name,
				SchemaType:     ff.SchemaType,
				SchemaCustom:   ff.SchemaCustom,
				KuraType:       ff.KuraType,
				Mode:           ff.Mode,
				IssueCount:     ff.IssueCount,
				OverflowCount:  ff.OverflowCount,
				OptionCount:    ff.OptionCount,
				TooManyOptions: ff.TooManyOptions,
			}
			mappedFields = append(mappedFields, mf)
			if ff.Mode == jira.FieldModeUnsupported {
				unsupportedCount++
			} else {
				customCount++
			}
			overflowCount += ff.OverflowCount
			if ff.TruncatedOptions > 0 {
				truncByField[ff.ID] = ff.TruncatedOptions
			}
		}
		mappedFields = jira.UniqueFieldNames(mappedFields,
			jira.ReservedResFld, jira.ReservedCompFld, jira.ReservedOrigEstFld, jira.ReservedAssigneeFld)
		slices.SortFunc(mappedFields, func(a, b jira.MappedCustomField) int {
			if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		d.CustomFields = mappedFields
		d.Counts.CustomFields = customCount
		d.Counts.UnsupportedFields = unsupportedCount
		d.Counts.FieldOverflows = overflowCount

		// Recompute epic-above-epic count from stored (childTypeID, parentTypeID) pairs.
		var epicAsRelates int64
		for pair, n := range facts.EpicParentPairs {
			childTID, parentTID, ok := strings.Cut(pair, "\x00")
			if !ok {
				continue
			}
			if levelByTypeID[childTID] == jira.TypeLevelEpic && levelByTypeID[parentTID] == jira.TypeLevelEpic {
				epicAsRelates += n
			}
		}
		d.Counts.EpicAsRelates = epicAsRelates

		// Recompute dropped resolution dates from effective status categories.
		var droppedResDates int64
		for sid, n := range facts.ResDatesByStatus {
			if catByStatusID[sid] != jira.StatusCategoryDone {
				droppedResDates += n
			}
		}

		// Recompute chosen points and start date value violations.
		d.Counts.InvalidEstimates = 0
		if m.PointsField != "" {
			d.Counts.InvalidEstimates = facts.PointsStats[m.PointsField].OutOfRange
		}
		d.Counts.StartAfterDue = 0
		if m.StartDateField != "" {
			d.Counts.StartAfterDue = facts.StartDateStats[m.StartDateField].AfterDue
		}

		// Rebuild mapping-dependent left_out entries.
		d.LeftOut = slices.DeleteFunc(d.LeftOut, func(it JiraDryRunItem) bool {
			return it.Kind == "resolution_date_not_done" || it.Kind == "unsupported_custom_field"
		})
		if droppedResDates > 0 {
			d.LeftOut = append(d.LeftOut, JiraDryRunItem{
				Kind:   "resolution_date_not_done",
				Count:  droppedResDates,
				Detail: "Finish dates on issues not in a done status are left out",
			})
		}
		for _, mf := range mappedFields {
			if mf.Mode == jira.FieldModeUnsupported {
				d.LeftOut = append(d.LeftOut, JiraDryRunItem{
					Kind:   "unsupported_custom_field",
					Count:  mf.IssueCount,
					Detail: "Custom field " + mf.Name + " (" + firstNonEmpty(mf.SchemaCustom, mf.SchemaType) + ") is not imported",
				})
			}
		}

		// Rebuild mapping-dependent warnings.
		d.Warnings = slices.DeleteFunc(d.Warnings, func(it JiraDryRunItem) bool {
			return it.Kind == "epic_above_epic" || it.Kind == "field_text_overflow"
		})
		if d.Counts.EpicAsRelates > 0 {
			d.Warnings = append(d.Warnings, JiraDryRunItem{
				Kind:   "epic_above_epic",
				Count:  d.Counts.EpicAsRelates,
				Detail: "Epic-to-epic parent links become relates links",
			})
		}
		if d.Counts.FieldOverflows > 0 {
			d.Warnings = append(d.Warnings, JiraDryRunItem{
				Kind:   "field_text_overflow",
				Count:  d.Counts.FieldOverflows,
				Detail: "Custom field texts over 5,000 bytes move to a section at the end of the description",
			})
		}

		// Rebuild mapping-dependent non-blocking refusals.
		d.Refused = slices.DeleteFunc(d.Refused, func(r JiraDryRunRefusal) bool {
			return r.Code == "field_too_many_options" || r.Code == "option_too_long" ||
				r.Code == "estimate_out_of_range" || r.Code == "start_after_due"
		})
		for _, mf := range mappedFields {
			if mf.TooManyOptions {
				d.Refused = append(d.Refused, JiraDryRunRefusal{
					Code:       "field_too_many_options",
					Target:     mf.Name,
					Detail:     "Field has more than 500 select options; extra options will be left out",
					LimitBytes: jira.MaxSelectOptions,
				})
			}
			if n := truncByField[mf.ID]; n > 0 {
				d.Refused = append(d.Refused, JiraDryRunRefusal{
					Code:       "option_too_long",
					Target:     mf.Name,
					Detail:     strconv.Itoa(n) + " option(s) exceed 100 characters and will be shortened",
					SizeBytes:  int64(n),
					LimitBytes: jira.MaxOptionRunes,
				})
			}
		}
		if facts.CompTooManyOpts {
			d.Refused = append(d.Refused, JiraDryRunRefusal{
				Code:       "field_too_many_options",
				Target:     jira.ReservedCompFld,
				Detail:     "Components has more than 500 values; extra options will be left out",
				SizeBytes:  int64(facts.CompOptCount),
				LimitBytes: jira.MaxSelectOptions,
			})
		}
		if facts.CompTruncOpts > 0 {
			d.Refused = append(d.Refused, JiraDryRunRefusal{
				Code:       "option_too_long",
				Target:     jira.ReservedCompFld,
				Detail:     strconv.Itoa(facts.CompTruncOpts) + " option(s) exceed 100 characters and will be shortened",
				SizeBytes:  int64(facts.CompTruncOpts),
				LimitBytes: jira.MaxOptionRunes,
			})
		}
		if facts.ResTooManyOpts {
			d.Refused = append(d.Refused, JiraDryRunRefusal{
				Code:       "field_too_many_options",
				Target:     jira.ReservedResFld,
				Detail:     "Resolution has more than 500 values; extra options will be left out",
				SizeBytes:  int64(facts.ResOptCount),
				LimitBytes: jira.MaxSelectOptions,
			})
		}
		if facts.ResTruncOpts > 0 {
			d.Refused = append(d.Refused, JiraDryRunRefusal{
				Code:       "option_too_long",
				Target:     jira.ReservedResFld,
				Detail:     strconv.Itoa(facts.ResTruncOpts) + " option(s) exceed 100 characters and will be shortened",
				SizeBytes:  int64(facts.ResTruncOpts),
				LimitBytes: jira.MaxOptionRunes,
			})
		}
		if d.Counts.InvalidEstimates > 0 {
			d.Refused = append(d.Refused, JiraDryRunRefusal{
				Code:       "estimate_out_of_range",
				Target:     m.PointsField,
				Detail:     strconv.FormatInt(d.Counts.InvalidEstimates, 10) + " issue(s) have a points value below 0 or above 1,000,000",
				SizeBytes:  d.Counts.InvalidEstimates,
				LimitBytes: 1_000_000,
			})
		}
		if d.Counts.StartAfterDue > 0 {
			d.Refused = append(d.Refused, JiraDryRunRefusal{
				Code:      "start_after_due",
				Target:    m.StartDateField,
				Detail:    strconv.FormatInt(d.Counts.StartAfterDue, 10) + " issue(s) have a start date after the due date",
				SizeBytes: d.Counts.StartAfterDue,
			})
		}
	}

	// Apply people choices without mutating proposed_user_id, proposed_user_name,
	// or the original proposal reason.
	for i := range d.People {
		p := &d.People[i]
		if choice, ok := m.People[p.JiraKey]; ok {
			p.UserID = choice.UserID
			p.AddToProject = choice.AddToProject
		}
		origReason := ""
		if facts != nil {
			origReason = facts.ProposedReasons[p.JiraKey]
		}
		p.MatchReason = deriveMatchReason(p.UserID, p.ProposedUserID, origReason)
	}

	hardBlocked := !d.KeyValid || !standardOK
	for _, r := range d.Refused {
		if r.Code == "issues_limit" || r.Code == "items_limit" || r.Code == "no_space" || r.Code == "mapping_invalid" {
			hardBlocked = true
		}
	}
	d.ReadyToStart = !hardBlocked
	normalizeJiraDryRun(d)
}

// clearConnectionDryRunEmails wipes stored email addresses from Jira dry runs
// attached to connID whenever the connection's token is deleted or expires.
// Callers must hold the lock on import_connections for connID.
func clearConnectionDryRunEmails(ctx context.Context, q *store.Q, connID string) error {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM imports
		WHERE connection_id = ? AND mode = ? AND source IN (?, ?) ORDER BY id`,
		connID, ImportModeDryRun, ImportSourceJiraCloud, ImportSourceJiraServer); err != nil {
		return err
	}
	for _, impID := range ids {
		if err := q.Lock(ctx, "imports", impID); err != nil {
			return err
		}
	}
	var rows []struct {
		ID         string `db:"id"`
		MappingRaw string `db:"mapping"`
		PlaceRaw   string `db:"place"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, mapping, place FROM imports
		WHERE connection_id = ? AND mode = ? AND source IN (?, ?) ORDER BY id`,
		connID, ImportModeDryRun, ImportSourceJiraCloud, ImportSourceJiraServer); err != nil {
		return err
	}
	for _, r := range rows {
		changed := false
		mappingRaw := r.MappingRaw
		if mappingRaw != "" && mappingRaw != "{}" {
			var stored jiraStoredMapping
			if err := json.Unmarshal([]byte(mappingRaw), &stored); err == nil && stored.DryRun != nil {
				for i := range stored.DryRun.People {
					if stored.DryRun.People[i].Email != "" {
						stored.DryRun.People[i].Email = ""
						changed = true
					}
				}
				if changed {
					mappingRaw = toJSON(stored)
				}
			}
		}
		placeRaw := r.PlaceRaw
		placeChanged := false
		if placeRaw != "" && placeRaw != "{}" {
			var st jiraScanState
			if err := json.Unmarshal([]byte(placeRaw), &st); err == nil {
				if st.Project.Lead != nil && st.Project.Lead.EmailAddress != nil {
					st.Project.Lead.EmailAddress = nil
					placeChanged = true
				}
				for i := range st.Components {
					if st.Components[i].Lead != nil && st.Components[i].Lead.EmailAddress != nil {
						st.Components[i].Lead.EmailAddress = nil
						placeChanged = true
					}
				}
				for k, p := range st.People {
					if p.Email != "" || p.EmailState == jira.EmailStatePresent {
						p.Email = ""
						p.EmailState = jira.EmailStateMissing
						st.People[k] = p
						placeChanged = true
					}
				}
				if placeChanged {
					placeRaw = toJSON(st)
				}
			}
		}
		if changed || placeChanged {
			if err := q.Exec(ctx, `UPDATE imports SET mapping = ?, place = ? WHERE id = ?`, mappingRaw, placeRaw, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- Background dry-run source ---

type jiraImportSource struct {
	kind   jira.Kind
	source string
}

func (j *jiraImportSource) Kind() string { return j.source }

type jiraScanPerson struct {
	JiraKey      string `json:"jira_key"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email,omitempty"`
	EmailState   string `json:"email_state"`
	IssueCount   int64  `json:"issue_count"`
	CommentCount int64  `json:"comment_count"`
	WorklogCount int64  `json:"worklog_count"`
}

type jiraScanField struct {
	IssueCount       int64    `json:"issue_count"`
	OverflowCount    int64    `json:"overflow_count"`
	Options          []string `json:"options,omitempty"`
	TooManyOptions   bool     `json:"too_many_options,omitempty"`
	TruncatedOptions int      `json:"truncated_options,omitempty"`
}

type jiraScanState struct {
	Phase                    string                            `json:"phase"`
	Cursor                   jira.Cursor                       `json:"cursor"`
	PageSize                 int                               `json:"page_size"`
	ApproxTotal              int64                             `json:"approx_total"`
	Project                  jira.Project                      `json:"project"`
	Fields                   []jira.Field                      `json:"fields"`
	Special                  jira.SpecialFields                `json:"special"`
	IssueTypes               []jira.IssueType                  `json:"issue_types"`
	Statuses                 []jira.Status                     `json:"statuses"`
	Priorities               []jira.Priority                   `json:"priorities"`
	Resolutions              []jira.Resolution                 `json:"resolutions"`
	Components               []jira.Component                  `json:"components"`
	Versions                 []jira.Version                    `json:"versions"`
	Sprints                  map[int64]jira.Sprint             `json:"sprints"`
	PendingSprintIDs         []int64                           `json:"pending_sprint_ids"`
	MissingSprintIDs         []int64                           `json:"missing_sprint_ids"`
	SeenLinkIDs              map[string]bool                   `json:"seen_link_ids"`
	SeenLinkPairs            map[string]bool                   `json:"seen_link_pairs"`
	RelatesLinks             map[string]int64                  `json:"relates_links"`
	LinksToKey               map[string]int64                  `json:"links_to_key"`
	RelatesToKey             map[string]map[string]int64       `json:"relates_to_key"`
	LabelsSeen               map[string]bool                   `json:"labels_seen"`
	ResolutionOpts           map[string]bool                   `json:"resolution_opts"`
	ComponentOpts            map[string]bool                   `json:"component_opts"`
	FieldStats               map[string]*jiraScanField         `json:"field_stats"`
	PointsStats              map[string]jiraPointsFieldFact    `json:"points_stats"`
	StartDateStats           map[string]jiraStartDateFieldFact `json:"start_date_stats"`
	People                   map[string]jiraScanPerson         `json:"people"`
	IssueVersionIDs          map[string]bool                   `json:"issue_version_ids"`
	KeyTypeIDs               map[string]string                 `json:"key_type_ids"`
	IncludedKeys             map[string]bool                   `json:"included_keys"`
	RestrictedKeys           map[string]bool                   `json:"restricted_keys"`
	TooLargeKeys             map[string]bool                   `json:"too_large_keys"`
	MissingKeys              map[string]bool                   `json:"missing_keys"`
	EpicLinkTargets          map[string]bool                   `json:"epic_link_targets"`
	SubtaskParents           map[string]string                 `json:"subtask_parents"`
	EpicParents              map[string]string                 `json:"epic_parents"`
	IssueSprintIDs           [][]int64                         `json:"issue_sprint_ids"`
	UnknownNodes             map[string]int64                  `json:"unknown_nodes"`
	ResDatesByStatus         map[string]int64                  `json:"res_dates_by_status"`
	UnmatchedRestrictedFiles int64                             `json:"unmatched_restricted_files"`
	TextTruncated            int64                             `json:"text_truncated"`
	TextDepthExceeded        int64                             `json:"text_depth_exceeded"`
	TitlesTooLong            int64                             `json:"titles_too_long"`
	BadWorklogs              int64                             `json:"bad_worklogs"`
	HasOrigEst               bool                              `json:"has_orig_est"`
	RemainingEstCount        int64                             `json:"remaining_est_count"`
	CompLeadOrDesc           int64                             `json:"comp_lead_or_desc"`
	HasRankValue             bool                              `json:"has_rank_value"`
	LimitIssuesHit           bool                              `json:"limit_issues_hit"`
	LimitItemsHit            bool                              `json:"limit_items_hit"`
	TokenRestarts            int                               `json:"token_restarts"`
	Counts                   JiraDryRunCounts                  `json:"counts"`
}

func newJiraScanState() jiraScanState {
	return jiraScanState{
		Phase:            jiraPhaseMetadata,
		PageSize:         jira.DefaultPageSize,
		Sprints:          map[int64]jira.Sprint{},
		SeenLinkIDs:      map[string]bool{},
		SeenLinkPairs:    map[string]bool{},
		RelatesLinks:     map[string]int64{},
		LinksToKey:       map[string]int64{},
		RelatesToKey:     map[string]map[string]int64{},
		LabelsSeen:       map[string]bool{},
		ResolutionOpts:   map[string]bool{},
		ComponentOpts:    map[string]bool{},
		FieldStats:       map[string]*jiraScanField{},
		PointsStats:      map[string]jiraPointsFieldFact{},
		StartDateStats:   map[string]jiraStartDateFieldFact{},
		People:           map[string]jiraScanPerson{},
		IssueVersionIDs:  map[string]bool{},
		KeyTypeIDs:       map[string]string{},
		IncludedKeys:     map[string]bool{},
		RestrictedKeys:   map[string]bool{},
		TooLargeKeys:     map[string]bool{},
		MissingKeys:      map[string]bool{},
		EpicLinkTargets:  map[string]bool{},
		SubtaskParents:   map[string]string{},
		EpicParents:      map[string]string{},
		UnknownNodes:     map[string]int64{},
		ResDatesByStatus: map[string]int64{},
	}
}

func ensureScanMaps(st *jiraScanState) {
	if st.PageSize <= 0 {
		st.PageSize = jira.DefaultPageSize
	}
	if st.Sprints == nil {
		st.Sprints = map[int64]jira.Sprint{}
	}
	if st.SeenLinkIDs == nil {
		st.SeenLinkIDs = map[string]bool{}
	}
	if st.SeenLinkPairs == nil {
		st.SeenLinkPairs = map[string]bool{}
	}
	if st.RelatesLinks == nil {
		st.RelatesLinks = map[string]int64{}
	}
	if st.LinksToKey == nil {
		st.LinksToKey = map[string]int64{}
	}
	if st.RelatesToKey == nil {
		st.RelatesToKey = map[string]map[string]int64{}
	}
	if st.LabelsSeen == nil {
		st.LabelsSeen = map[string]bool{}
	}
	if st.ResolutionOpts == nil {
		st.ResolutionOpts = map[string]bool{}
	}
	if st.ComponentOpts == nil {
		st.ComponentOpts = map[string]bool{}
	}
	if st.FieldStats == nil {
		st.FieldStats = map[string]*jiraScanField{}
	}
	if st.PointsStats == nil {
		st.PointsStats = map[string]jiraPointsFieldFact{}
	}
	if st.StartDateStats == nil {
		st.StartDateStats = map[string]jiraStartDateFieldFact{}
	}
	if st.People == nil {
		st.People = map[string]jiraScanPerson{}
	}
	if st.IssueVersionIDs == nil {
		st.IssueVersionIDs = map[string]bool{}
	}
	if st.KeyTypeIDs == nil {
		st.KeyTypeIDs = map[string]string{}
	}
	if st.IncludedKeys == nil {
		st.IncludedKeys = map[string]bool{}
	}
	if st.RestrictedKeys == nil {
		st.RestrictedKeys = map[string]bool{}
	}
	if st.TooLargeKeys == nil {
		st.TooLargeKeys = map[string]bool{}
	}
	if st.MissingKeys == nil {
		st.MissingKeys = map[string]bool{}
	}
	if st.EpicLinkTargets == nil {
		st.EpicLinkTargets = map[string]bool{}
	}
	if st.SubtaskParents == nil {
		st.SubtaskParents = map[string]string{}
	}
	if st.EpicParents == nil {
		st.EpicParents = map[string]string{}
	}
	if st.UnknownNodes == nil {
		st.UnknownNodes = map[string]int64{}
	}
	if st.ResDatesByStatus == nil {
		st.ResDatesByStatus = map[string]int64{}
	}
}

func (j *jiraImportSource) RunTurn(ctx context.Context, turn *ImportTurn) ImportTurnResult {
	if turn.Import.Mode == ImportModeImport {
		client, err := turn.Service.newJiraClient(j.kind, turn.Connection.Address, turn.Connection.Account, turn.Token)
		if err != nil {
			return jiraTurnError(err)
		}
		return j.runImportTurn(ctx, client, turn, decodeJiraStored(turn.Import.Mapping))
	}
	if turn.Import.Mode != ImportModeDryRun {
		return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: "not_implemented"}
	}
	client, err := turn.Service.newJiraClient(j.kind, turn.Connection.Address, turn.Connection.Account, turn.Token)
	if err != nil {
		return jiraTurnError(err)
	}

	st := newJiraScanState()
	if len(turn.Import.Place) > 2 {
		if err := json.Unmarshal(turn.Import.Place, &st); err != nil {
			return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: ImportStopFailed, Err: err}
		}
		if st.Phase == "" {
			st.Phase = jiraPhaseMetadata
		}
		ensureScanMaps(&st)
	}
	stored := decodeJiraStored(turn.Import.Mapping)

	if st.Phase == jiraPhaseMetadata {
		res := j.runMetadataPhase(ctx, client, turn, &st)
		if res.Outcome != ImportOutcomeContinue {
			return res
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}

	if st.Phase == jiraPhaseIssues {
		res := j.runIssuesPhase(ctx, client, turn, &st)
		if res.Outcome != ImportOutcomeContinue {
			return res
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}

	if st.Phase == jiraPhaseFinalize {
		return j.runFinalizePhase(ctx, client, turn, &st, stored)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func jiraTurnError(err error) ImportTurnResult {
	if errors.Is(err, ErrImportStopped) {
		return ImportTurnResult{Outcome: ImportOutcomeContinue}
	}
	if isImportDiskFull(err) {
		return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopNoSpace, Err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ImportTurnResult{Outcome: ImportOutcomeContinue, Err: err}
	}
	switch jira.KindOf(err) {
	case jira.ErrAuth:
		return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopAuthFailed, Err: err}
	case jira.ErrWait:
		return ImportTurnResult{Outcome: ImportOutcomeWait, WaitUntil: jira.WaitUntilOf(err), Err: err}
	case jira.ErrBlocked:
		return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: "address_blocked", Err: err}
	case jira.ErrRedirect:
		return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: "redirect_refused", Err: err}
	default:
		return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: ImportStopFailed, Err: err}
	}
}

// What a project of Jira can bring at most. All of it is made in one transaction, which
// on SQLite lets nobody else save, so a longer list is refused before that.
const (
	maxJiraStatuses = 500
	maxJiraTypes    = 200
	maxJiraVersions = 5_000
)

// jiraPlanTooLarge ends a run of a project that has more than that. It is nil otherwise.
func jiraPlanTooLarge(statuses, types, versions int) *ImportTurnResult {
	if statuses <= maxJiraStatuses && types <= maxJiraTypes && versions <= maxJiraVersions {
		return nil
	}
	return &ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: "too_large",
		Err: fmt.Errorf("the project has %d statuses, %d issue types and %d versions", statuses, types, versions)}
}

func (j *jiraImportSource) runMetadataPhase(ctx context.Context, client *jira.Client, turn *ImportTurn, st *jiraScanState) ImportTurnResult {
	key := turn.Import.SourceKey
	proj, err := client.Project(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	// Never keep project lead email address in scan state.
	if proj.Lead != nil {
		proj.Lead.EmailAddress = nil
	}
	fields, err := client.Fields(ctx)
	if err != nil {
		return jiraTurnError(err)
	}
	statusesByType, err := client.ProjectStatuses(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	types, err := jiraProjectTypes(ctx, client, j.kind, proj)
	if err != nil {
		return jiraTurnError(err)
	}
	priorities, err := client.Priorities(ctx)
	if err != nil {
		return jiraTurnError(err)
	}
	resolutions, err := client.Resolutions(ctx)
	if err != nil {
		return jiraTurnError(err)
	}
	components, err := client.Components(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	versions, err := client.Versions(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	statuses := jiraListedStatuses(statusesByType)
	if stop := jiraPlanTooLarge(len(statuses), len(types), len(versions)); stop != nil {
		return *stop
	}
	approx, err := client.ApproximateCount(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}

	// Never keep component lead email addresses in scan state.
	for i := range components {
		if components[i].Lead != nil {
			components[i].Lead.EmailAddress = nil
		}
	}
	st.Project = proj
	st.Fields = fields
	st.Special = jira.FindSpecialFields(fields)
	jira.SortFieldCandidates(st.Special.PointsCandidates)
	jira.SortFieldCandidates(st.Special.StartDateCandidates)
	st.IssueTypes = types
	st.Statuses = statuses
	st.Priorities = priorities
	st.Resolutions = resolutions
	st.Components = components
	for _, c := range components {
		if strings.TrimSpace(c.Name) != "" {
			st.ComponentOpts[strings.TrimSpace(c.Name)] = true
		}
		if c.Lead != nil || strings.TrimSpace(c.Description) != "" {
			st.CompLeadOrDesc++
		}
	}
	st.Versions = versions
	st.ApproxTotal = approx
	st.Phase = jiraPhaseIssues

	err = turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		ts.SetSourceName(proj.Name)
		ts.SetCounts(map[string]ImportCount{"issues": {Done: 0, Total: approx}})
		ts.MarkProgress()
		return ts.SetPlace(st)
	})
	if err != nil {
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func mergeIssueTypes(lists ...[]jira.IssueType) []jira.IssueType {
	var out []jira.IssueType
	seen := map[string]bool{}
	for _, list := range lists {
		for _, it := range list {
			id := it.ID
			if id == "" {
				id = strings.ToLower(it.Name)
			}
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, it)
			}
		}
	}
	return out
}

// jiraProjectTypes are the issue types that a project brings. A self-hosted Jira has one
// list of types for the whole instance, which counts only when the project names none.
func jiraProjectTypes(ctx context.Context, client *jira.Client, kind jira.Kind, proj jira.Project) ([]jira.IssueType, error) {
	if kind == jira.KindServer && len(proj.IssueTypes) > 0 {
		return mergeIssueTypes(proj.IssueTypes), nil
	}
	listed, err := client.IssueTypes(ctx, proj.ID)
	if err != nil {
		return nil, err
	}
	return mergeIssueTypes(proj.IssueTypes, listed), nil
}

// jiraListedStatuses are the statuses of the workflows of a project, each once.
func jiraListedStatuses(byType []jira.IssueTypeWithStatuses) []jira.Status {
	var out []jira.Status
	seen := map[string]bool{}
	for _, group := range byType {
		for _, s := range group.Statuses {
			if s.ID != "" && !seen[s.ID] {
				seen[s.ID] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// newJiraVersionIDs are the versions that an issue names and known does not report, each once.
func newJiraVersionIDs(fields map[string]json.RawMessage, known func(id string) bool) []string {
	var fixes, affects []jira.Version
	decodeField(fields, "fixVersions", &fixes)
	decodeField(fields, "versions", &affects)
	var out []string
	seen := map[string]bool{}
	for _, v := range slices.Concat(fixes, affects) {
		if v.ID != "" && !seen[v.ID] && !known(v.ID) {
			seen[v.ID] = true
			out = append(out, v.ID)
		}
	}
	return out
}

func (j *jiraImportSource) searchFieldList(st *jiraScanState) []string {
	list := slices.Clone(jiraIssueFields)
	seen := make(map[string]bool, len(list))
	for _, f := range list {
		seen[f] = true
	}
	for _, f := range st.Fields {
		if f.Custom && f.ID != "" && !seen[f.ID] {
			seen[f.ID] = true
			list = append(list, f.ID)
		}
	}
	return list
}

func (j *jiraImportSource) runIssuesPhase(ctx context.Context, client *jira.Client, turn *ImportTurn, st *jiraScanState) ImportTurnResult {
	fieldByID := make(map[string]jira.Field, len(st.Fields))
	for _, f := range st.Fields {
		fieldByID[f.ID] = f
	}
	reqFields := j.searchFieldList(st)
	seenType := make(map[string]bool, len(st.IssueTypes))
	for _, it := range st.IssueTypes {
		seenType[it.ID] = true
	}
	seenStatus := make(map[string]bool, len(st.Statuses))
	for _, s := range st.Statuses {
		seenStatus[s.ID] = true
	}
	seenPriority := make(map[string]bool, len(st.Priorities))
	for _, p := range st.Priorities {
		seenPriority[p.Name] = true
	}
	listedVersion := make(map[string]bool, len(st.Versions))
	for _, v := range st.Versions {
		listedVersion[v.ID] = true
	}
	pendingSprintSet := make(map[int64]bool, len(st.PendingSprintIDs))
	for _, id := range st.PendingSprintIDs {
		pendingSprintSet[id] = true
	}

	for ctx.Err() == nil {
		page, err := client.SearchPage(ctx, jira.SearchRequest{
			ProjectKey: turn.Import.SourceKey,
			Fields:     reqFields,
			PageSize:   st.PageSize,
			Cursor:     st.Cursor,
		})
		if err != nil {
			kind := jira.KindOf(err)
			if kind == jira.ErrTokenExpired && st.TokenRestarts < 2 {
				// Cloud nextPageToken expired: restart from scratch and drop prior notes so counts stay exact.
				restarts := st.TokenRestarts + 1
				*st = newJiraScanState()
				st.TokenRestarts = restarts
				txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
					if err := ts.ResetNotes(ctx); err != nil {
						return err
					}
					ts.MarkProgress()
					return ts.SetPlace(st)
				})
				if txErr != nil {
					return jiraTurnError(txErr)
				}
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			}
			if kind == jira.ErrTooLarge && len(page.Issues) > 0 {
				stubKey := page.Issues[0].Key
				st.Counts.TooLargeIssues++
				st.Counts.Issues++
				st.TooLargeKeys[strings.ToUpper(stubKey)] = true
				if num, ok := jira.ParseIssueNumber(stubKey); ok && num > st.Counts.MaxIssueNumber {
					st.Counts.MaxIssueNumber = num
				}
				st.Cursor = page.Next
				if page.IsLast {
					st.Phase = jiraPhaseFinalize
				}
				txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
					if _, err := ts.AddNote(ctx, "issue_too_large", stubKey, "Issue exceeded the 32 MiB JSON limit and was left out", nil); err != nil {
						return err
					}
					ts.SetCounts(map[string]ImportCount{"issues": {Done: st.Counts.Issues, Total: max(st.ApproxTotal, st.Counts.Issues)}})
					ts.MarkProgress()
					return ts.SetPlace(st)
				})
				if txErr != nil {
					return jiraTurnError(txErr)
				}
				if page.IsLast {
					return ImportTurnResult{Outcome: ImportOutcomeContinue}
				}
				continue
			}
			return jiraTurnError(err)
		}

		if page.HalvedTo > 0 {
			st.PageSize = page.HalvedTo
		}

		var restrictedKeysThisPage []string
		var tooLargeThisPage []struct {
			key    string
			detail string
		}
		var missingKeysThisPage []string
		var unmatchedFilesThisPage []struct {
			key   string
			count int
		}
		var oversizedFilesThisPage []struct {
			key  string
			name string
			size int64
		}
		var droppedLinksThisPage []string
		var badWorklogsThisPage []string

		for _, iss := range page.Issues {
			if st.Counts.Issues >= jiraMaxIssuesLimit {
				st.LimitIssuesHit = true
				st.Phase = jiraPhaseFinalize
				break
			}
			st.Counts.Issues++
			upperKey := strings.ToUpper(iss.Key)
			if num, ok := jira.ParseIssueNumber(iss.Key); ok && num > st.Counts.MaxIssueNumber {
				st.Counts.MaxIssueNumber = num
			}
			if jira.IsRestrictedIssue(iss.Fields) {
				// Never read or record title, text, comments, worklogs, files, links, or people.
				st.Counts.RestrictedIssues++
				st.RestrictedKeys[upperKey] = true
				restrictedKeysThisPage = append(restrictedKeysThisPage, iss.Key)
				continue
			}

			// Fetch variable-size child lists before mutating scan state so a skipped
			// issue (too large or deleted/moved) never leaves partial counts behind.
			var commentPage jira.CommentPage
			decodeField(iss.Fields, "comment", &commentPage)
			comments, err := client.RemainingComments(ctx, iss.Key, commentPage)
			if err != nil {
				switch jira.KindOf(err) {
				case jira.ErrTooLarge:
					st.Counts.TooLargeIssues++
					st.TooLargeKeys[upperKey] = true
					tooLargeThisPage = append(tooLargeThisPage, struct {
						key    string
						detail string
					}{key: iss.Key, detail: "Issue comment list exceeded size or item limit and was left out"})
					continue
				case jira.ErrNotFound:
					st.MissingKeys[upperKey] = true
					missingKeysThisPage = append(missingKeysThisPage, iss.Key)
					continue
				default:
					return jiraTurnError(err)
				}
			}
			var worklogPage jira.WorklogPage
			decodeField(iss.Fields, "worklog", &worklogPage)
			worklogs, err := client.RemainingWorklogs(ctx, iss.Key, worklogPage)
			if err != nil {
				switch jira.KindOf(err) {
				case jira.ErrTooLarge:
					st.Counts.TooLargeIssues++
					st.TooLargeKeys[upperKey] = true
					tooLargeThisPage = append(tooLargeThisPage, struct {
						key    string
						detail string
					}{key: iss.Key, detail: "Issue work log list exceeded size or item limit and was left out"})
					continue
				case jira.ErrNotFound:
					st.MissingKeys[upperKey] = true
					missingKeysThisPage = append(missingKeysThisPage, iss.Key)
					continue
				default:
					return jiraTurnError(err)
				}
			}
			remoteLinks, err := client.RemoteLinks(ctx, iss.Key)
			if err != nil && jira.KindOf(err) != jira.ErrNotFound {
				return jiraTurnError(err)
			}

			st.IncludedKeys[upperKey] = true

			var visFileRefs, resFileRefs []jira.TextFileRef
			recordText := func(res jira.TextResult) {
				for name, n := range res.Unknown {
					st.UnknownNodes[name] += int64(n)
				}
				if res.Truncated {
					st.TextTruncated++
				}
				if res.DepthExceeded {
					st.TextDepthExceeded++
				}
				visFileRefs = append(visFileRefs, res.Files...)
			}

			var summary string
			decodeField(iss.Fields, "summary", &summary)
			if _, trunc := jira.ClampRunes(summary, jira.MaxIssueTitleRunes); trunc {
				st.TitlesTooLong++
			}
			if raw, ok := iss.Fields["description"]; ok {
				recordText(jira.ExtractRawText(j.kind, raw))
			}
			if raw, ok := iss.Fields["environment"]; ok {
				recordText(jira.ExtractRawText(j.kind, raw))
			}

			var it jira.IssueType
			if decodeField(iss.Fields, "issuetype", &it) && it.ID != "" {
				st.KeyTypeIDs[upperKey] = it.ID
				if !seenType[it.ID] {
					seenType[it.ID] = true
					st.IssueTypes = append(st.IssueTypes, it)
				}
			}

			var status jira.Status
			if decodeField(iss.Fields, "status", &status) && status.ID != "" {
				if !seenStatus[status.ID] {
					seenStatus[status.ID] = true
					st.Statuses = append(st.Statuses, status)
				}
			}

			for _, id := range newJiraVersionIDs(iss.Fields, func(id string) bool { return listedVersion[id] || st.IssueVersionIDs[id] }) {
				st.IssueVersionIDs[id] = true
			}
			// The import makes what stands only on issues too. Stopping here also keeps the state small.
			if stop := jiraPlanTooLarge(len(st.Statuses), len(st.IssueTypes), len(st.Versions)+len(st.IssueVersionIDs)); stop != nil {
				return *stop
			}

			var pri jira.Priority
			if decodeField(iss.Fields, "priority", &pri) && pri.Name != "" && !seenPriority[pri.Name] {
				seenPriority[pri.Name] = true
				st.Priorities = append(st.Priorities, pri)
			}

			var resObj jira.Resolution
			var resDate string
			decodeField(iss.Fields, "resolution", &resObj)
			decodeField(iss.Fields, "resolutiondate", &resDate)
			if resName, _, hasResDate := jira.MapResolution(resObj.Name, resDate, jira.StatusCategoryTodo); resName != "" || hasResDate {
				if resName != "" {
					st.ResolutionOpts[resName] = true
				}
				if hasResDate {
					st.ResDatesByStatus[status.ID]++
				}
			}

			var dueRaw string
			decodeField(iss.Fields, "duedate", &dueRaw)
			dueDate, hasDue := jira.ParseJiraDate(dueRaw)

			var comps []jira.Component
			if decodeField(iss.Fields, "components", &comps) {
				for _, c := range comps {
					if name := strings.TrimSpace(c.Name); name != "" {
						st.ComponentOpts[name] = true
					}
				}
			}

			var labels []string
			if decodeField(iss.Fields, "labels", &labels) {
				for _, l := range labels {
					if name := strings.TrimSpace(l); name != "" {
						st.LabelsSeen[name] = true
					}
				}
			}

			var tt struct {
				OriginalEstimateSeconds  int64 `json:"originalEstimateSeconds"`
				RemainingEstimateSeconds int64 `json:"remainingEstimateSeconds"`
			}
			decodeField(iss.Fields, "timetracking", &tt)
			var origSec, remSec int64
			decodeField(iss.Fields, "timeoriginalestimate", &origSec)
			decodeField(iss.Fields, "timeestimate", &remSec)
			if tt.OriginalEstimateSeconds > 0 || origSec > 0 {
				st.HasOrigEst = true
			}
			if tt.RemainingEstimateSeconds > 0 || remSec > 0 {
				st.RemainingEstCount++
			}

			var watches struct {
				WatchCount int64 `json:"watchCount"`
			}
			if decodeField(iss.Fields, "watches", &watches) {
				st.Counts.Watchers += watches.WatchCount
			}
			var votes struct {
				Votes int64 `json:"votes"`
			}
			if decodeField(iss.Fields, "votes", &votes) {
				st.Counts.Votes += votes.Votes
			}

			var reporter, assignee *jira.User
			if decodeField(iss.Fields, "reporter", &reporter) && reporter != nil {
				addScanPerson(st, reporter, true, false, false)
			}
			if decodeField(iss.Fields, "assignee", &assignee) && assignee != nil {
				addScanPerson(st, assignee, false, false, false)
			}

			// Parent / epic link tracking.
			var parent struct {
				Key string `json:"key"`
			}
			parentKey := ""
			if decodeField(iss.Fields, "parent", &parent) && strings.TrimSpace(parent.Key) != "" {
				parentKey = strings.ToUpper(strings.TrimSpace(parent.Key))
			}
			if st.Special.EpicLinkFieldID != "" {
				if raw, ok := iss.Fields[st.Special.EpicLinkFieldID]; ok {
					ek := extractEpicLinkKey(raw)
					if ek != "" {
						st.EpicLinkTargets[ek] = true
						if parentKey == "" {
							parentKey = ek
						}
					}
				}
			}
			if parentKey != "" {
				if it.Subtask {
					st.SubtaskParents[strings.ToUpper(iss.Key)] = parentKey
				} else {
					st.EpicParents[strings.ToUpper(iss.Key)] = parentKey
				}
			}

			// Sprints.
			if st.Special.SprintFieldID != "" {
				if raw, ok := iss.Fields[st.Special.SprintFieldID]; ok {
					ids, embedded := jira.SprintIDsFromRaw(raw)
					for _, sp := range embedded {
						if _, exists := st.Sprints[sp.ID]; !exists {
							st.Sprints[sp.ID] = sp
						}
						delete(pendingSprintSet, sp.ID)
					}
					for _, id := range ids {
						if _, exists := st.Sprints[id]; !exists && !pendingSprintSet[id] {
							pendingSprintSet[id] = true
							st.PendingSprintIDs = append(st.PendingSprintIDs, id)
						}
					}
					if len(ids) > 1 {
						st.IssueSprintIDs = append(st.IssueSprintIDs, ids)
					}
				}
			}

			// Rank field.
			if st.Special.RankFieldID != "" {
				if raw, ok := iss.Fields[st.Special.RankFieldID]; ok {
					var r string
					if json.Unmarshal(raw, &r) == nil && strings.TrimSpace(r) != "" {
						st.HasRankValue = true
					}
				}
			}

			// Custom fields (excluding sprint, epic link, rank, chosen points, chosen start date).
			for fid, raw := range iss.Fields {
				f, ok := fieldByID[fid]
				if !ok || !f.Custom {
					continue
				}
				if fid == st.Special.SprintFieldID || fid == st.Special.EpicLinkFieldID || fid == st.Special.RankFieldID {
					continue
				}
				kuraType, mode, _ := jira.MapCustomFieldKind(f)
				empty, overflow, textRes, opts := jira.ExtractCustomFieldValue(j.kind, f, mode, raw)
				if empty {
					continue
				}
				fs := st.FieldStats[fid]
				if fs == nil {
					fs = &jiraScanField{}
					st.FieldStats[fid] = fs
				}
				fs.IssueCount++
				if overflow {
					fs.OverflowCount++
				}
				if f.Schema.Custom == jira.CustomSchemaTextArea {
					recordText(textRes)
				}
				if kuraType == "select" || kuraType == "multi_select" {
					for _, o := range opts {
						if !slices.Contains(fs.Options, o) {
							if utf8.RuneCountInString(o) > jira.MaxOptionRunes {
								fs.TruncatedOptions++
							}
							if len(fs.Options) < jira.MaxSelectOptions {
								fs.Options = append(fs.Options, o)
							} else {
								fs.TooManyOptions = true
							}
						}
					}
				}
				if jira.IsNumericField(f) {
					var n json.Number
					if json.Unmarshal(raw, &n) == nil {
						if v, err := n.Float64(); err == nil && (math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e6) {
							pf := st.PointsStats[fid]
							pf.OutOfRange++
							st.PointsStats[fid] = pf
						}
					}
				}
				if hasDue && jira.IsDateField(f) {
					var s string
					if json.Unmarshal(raw, &s) == nil {
						if sd, ok := jira.ParseJiraDate(s); ok && sd > dueDate {
							sf := st.StartDateStats[fid]
							sf.AfterDue++
							st.StartDateStats[fid] = sf
						}
					}
				}
				if f.Schema.Custom == jira.CustomSchemaUserPicker || (f.Schema.Custom == "" && f.Schema.Type == "user") {
					var u jira.User
					if json.Unmarshal(raw, &u) == nil {
						addScanPerson(st, &u, false, false, false)
					}
				}
				if f.Schema.Custom == jira.CustomSchemaMultiUserPicker || (f.Schema.Custom == "" && f.Schema.Type == "array" && f.Schema.Items == "user") {
					var users []jira.User
					if json.Unmarshal(raw, &users) == nil {
						for i := range users {
							addScanPerson(st, &users[i], false, false, false)
						}
					}
				}
			}

			// Issue links (deduplicated across both ends).
			var links []jira.IssueLink
			if decodeField(iss.Fields, "issuelinks", &links) {
				for _, lk := range links {
					mapped, ok := jira.MapIssueLink(iss.Key, lk)
					if !ok {
						continue
					}
					if lk.ID != "" {
						if st.SeenLinkIDs[lk.ID] {
							continue
						}
						st.SeenLinkIDs[lk.ID] = true
					} else {
						pairKey := canonicalLinkPair(mapped)
						if st.SeenLinkPairs[pairKey] {
							continue
						}
						st.SeenLinkPairs[pairKey] = true
					}
					st.Counts.Links++
					if mapped.CrossProject {
						st.Counts.CrossProjectLinks++
					} else {
						otherKey := mapped.TargetKey
						if otherKey == upperKey {
							otherKey = mapped.SourceKey
						}
						st.LinksToKey[otherKey]++
						if mapped.Kind == jira.LinkKindRelates && mapped.OriginalName != "" {
							if st.RelatesToKey[otherKey] == nil {
								st.RelatesToKey[otherKey] = map[string]int64{}
							}
							st.RelatesToKey[otherKey][mapped.OriginalName]++
						}
					}
					if mapped.Kind == jira.LinkKindRelates && mapped.OriginalName != "" {
						st.RelatesLinks[mapped.OriginalName]++
					}
				}
			}

			// Comments (already fetched before mutating scan state).
			for _, cm := range comments {
				if cm.Visibility != nil {
					st.Counts.RestrictedComments++
					if len(cm.Body) > 0 {
						res := jira.ExtractRawText(j.kind, cm.Body)
						resFileRefs = append(resFileRefs, res.Files...)
					}
					continue
				}
				st.Counts.Comments++
				if cm.JSDPublic != nil && !*cm.JSDPublic {
					st.Counts.InternalComments++
				}
				if cm.Author != nil {
					addScanPerson(st, cm.Author, false, true, false)
				}
				if len(cm.Body) > 0 {
					recordText(jira.ExtractRawText(j.kind, cm.Body))
				}
			}

			// Work logs (already fetched before mutating scan state).
			for _, wl := range worklogs {
				if wl.Visibility != nil {
					st.Counts.RestrictedWorklogs++
					if len(wl.Comment) > 0 {
						res := jira.ExtractRawText(j.kind, wl.Comment)
						resFileRefs = append(resFileRefs, res.Files...)
					}
					continue
				}
				st.Counts.Worklogs++
				if wl.TimeSpentSeconds <= 0 || wl.TimeSpentSeconds > jira.MaxWorklogSeconds {
					st.BadWorklogs++
					badWorklogsThisPage = append(badWorklogsThisPage, iss.Key)
				}
				if wl.Author != nil {
					addScanPerson(st, wl.Author, false, false, true)
				}
				if len(wl.Comment) > 0 {
					recordText(jira.ExtractRawText(j.kind, wl.Comment))
				}
			}

			// Remote links (already fetched before mutating scan state).
			for _, rl := range remoteLinks {
				if ok, _ := jira.MapRemoteLink(rl); ok {
					st.Counts.RemoteLinks++
				} else {
					st.Counts.DroppedRemoteLinks++
					droppedLinksThisPage = append(droppedLinksThisPage, iss.Key)
				}
			}

			// Attachments (leave out any file used only by a restricted comment/worklog,
			// and unreferenced files on issues with unmatched restricted media refs).
			var atts []jira.Attachment
			decodeField(iss.Fields, "attachment", &atts)
			kept, dropped, unmatchedDropped := jira.FindRestrictedOnlyAttachments(atts, visFileRefs, resFileRefs)
			st.Counts.RestrictedFiles += int64(len(dropped))
			st.UnmatchedRestrictedFiles += int64(unmatchedDropped)
			if unmatchedDropped > 0 {
				unmatchedFilesThisPage = append(unmatchedFilesThisPage, struct {
					key   string
					count int
				}{key: iss.Key, count: unmatchedDropped})
			}
			for _, att := range kept {
				st.Counts.Files++
				if turn.Service.Cfg.MaxUploadBytes > 0 && att.Size > turn.Service.Cfg.MaxUploadBytes {
					st.Counts.OversizedFiles++
					oversizedFilesThisPage = append(oversizedFilesThisPage, struct {
						key  string
						name string
						size int64
					}{key: iss.Key, name: att.Filename, size: att.Size})
					continue
				}
				if att.Size > 0 {
					st.Counts.FileBytes += att.Size
				}
			}

			totalItems := st.Counts.Comments + st.Counts.Worklogs + st.Counts.Links + st.Counts.RemoteLinks + st.Counts.Files
			if totalItems > jiraMaxItemsLimit {
				st.LimitItemsHit = true
				st.Phase = jiraPhaseFinalize
				break
			}
		}

		if st.Phase == jiraPhaseIssues {
			st.Cursor = page.Next
			if page.IsLast {
				st.Phase = jiraPhaseFinalize
			}
		}

		txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			for _, rk := range restrictedKeysThisPage {
				if _, err := ts.AddNote(ctx, "restricted_issue", rk, "Restricted issue left out", nil); err != nil {
					return err
				}
			}
			for _, tl := range tooLargeThisPage {
				if _, err := ts.AddNote(ctx, "issue_too_large", tl.key, tl.detail, nil); err != nil {
					return err
				}
			}
			for _, mk := range missingKeysThisPage {
				if _, err := ts.AddNote(ctx, "issue_missing", mk, "Issue was deleted or moved during the dry run and was left out", nil); err != nil {
					return err
				}
			}
			for _, uf := range unmatchedFilesThisPage {
				detail := "Left out " + strconv.Itoa(uf.count) + " file(s) not proven visible because a restricted text referenced an unmatched or colliding-name attachment"
				if _, err := ts.AddNote(ctx, "restricted_file_unmatched", uf.key, detail, map[string]any{"count": uf.count}); err != nil {
					return err
				}
			}
			for _, f := range oversizedFilesThisPage {
				name, _ := jira.ClampRunes(f.name, jiraNoteDetailMax)
				if _, err := ts.AddNote(ctx, "file_too_large", f.key, "File exceeds upload limit: "+name, map[string]any{
					"filename": f.name, "size_bytes": f.size, "limit_bytes": turn.Service.Cfg.MaxUploadBytes,
				}); err != nil {
					return err
				}
			}
			for _, lk := range droppedLinksThisPage {
				if _, err := ts.AddNote(ctx, "remote_link_dropped", lk, "Web link left out because only http and https addresses up to 2,000 bytes are allowed", nil); err != nil {
					return err
				}
			}
			for _, wk := range badWorklogsThisPage {
				if _, err := ts.AddNote(ctx, "worklog_duration", wk, "Work log duration must be between 1 second and 31 days", nil); err != nil {
					return err
				}
			}
			ts.SetCounts(map[string]ImportCount{"issues": {Done: st.Counts.Issues, Total: max(st.ApproxTotal, st.Counts.Issues)}})
			ts.MarkProgress()
			return ts.SetPlace(st)
		})
		if txErr != nil {
			return jiraTurnError(txErr)
		}
		if st.Phase == jiraPhaseFinalize {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) runFinalizePhase(ctx context.Context, client *jira.Client, turn *ImportTurn, st *jiraScanState, storedIn jiraStoredMapping) ImportTurnResult {
	// Fetch any sprints that were only given as IDs.
	for len(st.PendingSprintIDs) > 0 {
		if ctx.Err() != nil {
			txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error { return ts.SetPlace(st) })
			if txErr != nil {
				return jiraTurnError(txErr)
			}
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
		sid := st.PendingSprintIDs[0]
		sp, err := client.Sprint(ctx, sid)
		if err != nil {
			if jira.KindOf(err) == jira.ErrNotFound {
				st.MissingSprintIDs = append(st.MissingSprintIDs, sid)
				st.PendingSprintIDs = st.PendingSprintIDs[1:]
				continue
			}
			if txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error { return ts.SetPlace(st) }); txErr != nil {
				return jiraTurnError(txErr)
			}
			return jiraTurnError(err)
		}
		st.Sprints[sid] = sp
		st.PendingSprintIDs = st.PendingSprintIDs[1:]
	}

	var stored jiraStoredMapping
	var targetKey string
	err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		taken, err := workspaceTakenKeysQ(ctx, q, turn.Import.WorkspaceID)
		if err != nil {
			return err
		}
		var existingLabelNames []string
		if err := q.Select(ctx, &existingLabelNames, `SELECT name FROM labels WHERE workspace_id = ?`, turn.Import.WorkspaceID); err != nil {
			return err
		}
		members, err := loadWorkspaceMembersForImport(ctx, q, turn.Import.WorkspaceID)
		if err != nil {
			return err
		}
		role, err := turn.Service.workspaceRole(ctx, q, turn.Actor, turn.Import.WorkspaceID, canWrite)
		if err != nil {
			return err
		}
		managed := workspaceLevel(role) == canManage && turn.Actor.Person() == nil

		var diskFree *uint64
		if turn.Service.diskSpace != nil {
			if free, _, ok, derr := turn.Service.diskSpace(); derr == nil && ok {
				diskFree = &free
			}
		}

		// Oversized file details collected from import_notes for the refusal summary.
		var fileNotes []struct {
			ExternalID string `db:"external_id"`
			DataRaw    string `db:"data"`
		}
		if err := q.Select(ctx, &fileNotes, `SELECT external_id, data FROM import_notes WHERE import_id = ? AND reason = 'file_too_large' ORDER BY id`, turn.Import.ID); err != nil {
			return err
		}

		dryRun, nextMapping, facts := buildJiraDryRun(
			j.kind, turn.Import.SourceKey, turn.Import.TargetKey, st,
			storedIn.Mapping, storedIn.PointsFieldExplicit, storedIn.StartDateFieldExplicit,
			taken, existingLabelNames, members, turn.Actor.UserID, managed, turn.Service.Cfg.MaxUploadBytes, diskFree, fileNotes,
		)
		targetKey = firstNonEmpty(nextMapping.TargetKey, dryRun.SuggestedKey)
		stored = jiraStoredMapping{
			Mapping:                nextMapping,
			DryRun:                 &dryRun,
			Facts:                  &facts,
			PointsFieldExplicit:    storedIn.PointsFieldExplicit,
			StartDateFieldExplicit: storedIn.StartDateFieldExplicit,
		}

		ts.SetTargetKey(targetKey)
		if err := ts.SetMapping(stored); err != nil {
			return err
		}
		if err := ts.SetPlace(map[string]any{}); err != nil {
			return err
		}
		ts.SetCounts(map[string]ImportCount{"issues": {Done: st.Counts.Issues, Total: st.Counts.Issues}})
		ts.MarkProgress()
		return nil
	})
	if err != nil {
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeDone}
}

func buildJiraDryRun(
	kind jira.Kind,
	sourceKey, explicitTargetKey string,
	st *jiraScanState,
	chosen JiraMapping,
	pointsExplicit, startDateExplicit bool,
	taken map[string]bool,
	existingLabels []string,
	members []wsMemberRow,
	callerID string,
	managed bool,
	maxUploadBytes int64,
	diskFree *uint64,
	fileNotes []struct {
		ExternalID string `db:"external_id"`
		DataRaw    string `db:"data"`
	},
) (JiraDryRun, JiraMapping, jiraDryRunFacts) {
	mp := jira.MapProjectSummary(st.Project)
	if mp.SourceKey == "" {
		mp.SourceKey = sourceKey
	}

	next := JiraMapping{
		TargetKey:      firstNonEmpty(chosen.TargetKey, explicitTargetKey),
		Types:          map[string]string{},
		Statuses:       map[string]string{},
		Priorities:     map[string]string{},
		People:         map[string]JiraPersonChoice{},
		IncludeHistory: chosen.IncludeHistory,
	}
	var mappingInvalid []JiraDryRunRefusal

	// Issue types (Cloud: hierarchyLevel >= 1; Server: types targeted by epic links).
	epicTypeIDs := map[string]bool{}
	if kind == jira.KindServer {
		for ek := range st.EpicLinkTargets {
			if tid := st.KeyTypeIDs[ek]; tid != "" {
				epicTypeIDs[tid] = true
			}
		}
	}
	validTypeIDs := make(map[string]bool, len(st.IssueTypes))
	for _, it := range st.IssueTypes {
		validTypeIDs[it.ID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(chosen.Types)) {
		if !validTypeIDs[id] {
			mappingInvalid = append(mappingInvalid, JiraDryRunRefusal{
				Code:   "mapping_invalid",
				Target: "types." + id,
				Detail: "Unknown Jira issue type " + QuoteName(id) + ". Use one of the type IDs returned by the dry run",
			})
			continue
		}
		if jira.ValidTypeLevel(chosen.Types[id]) {
			next.Types[id] = chosen.Types[id]
		}
	}
	mappedTypes := make([]jira.MappedIssueType, 0, len(st.IssueTypes))
	for _, it := range st.IssueTypes {
		level := jira.MapIssueTypeLevel(kind, it, epicTypeIDs)
		if override, ok := next.Types[it.ID]; ok {
			level = override
		} else {
			next.Types[it.ID] = level
		}
		mappedTypes = append(mappedTypes, jira.MappedIssueType{
			ID:             it.ID,
			Name:           it.Name,
			Subtask:        it.Subtask,
			HierarchyLevel: it.HierarchyLevel,
			Level:          level,
		})
	}
	slices.SortFunc(mappedTypes, func(a, b jira.MappedIssueType) int {
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	mappedTypes = jira.UniqueTypeNames(mappedTypes)

	// Left-out issue keys (restricted, too large, deleted/moved).
	leftOutKeys := make(map[string]bool, len(st.RestrictedKeys)+len(st.TooLargeKeys)+len(st.MissingKeys))
	for k := range st.RestrictedKeys {
		leftOutKeys[k] = true
	}
	for k := range st.TooLargeKeys {
		leftOutKeys[k] = true
	}
	for k := range st.MissingKeys {
		leftOutKeys[k] = true
	}

	// Exclude same-project links to left-out issues.
	counts := st.Counts
	relatesLinks := maps.Clone(st.RelatesLinks)
	if relatesLinks == nil {
		relatesLinks = map[string]int64{}
	}
	var droppedLinks int64
	for k := range leftOutKeys {
		droppedLinks += st.LinksToKey[k]
		for origName, n := range st.RelatesToKey[k] {
			relatesLinks[origName] -= n
			if relatesLinks[origName] <= 0 {
				delete(relatesLinks, origName)
			}
		}
	}
	counts.Links = max(0, counts.Links-droppedLinks)

	// Check parents and epics for all issues against left-out or external keys.
	isLeftOutParent := func(pk string) bool {
		return leftOutKeys[pk] || !st.IncludedKeys[pk]
	}
	for _, parentKey := range st.SubtaskParents {
		if isLeftOutParent(parentKey) {
			counts.SubtasksPromoted++
		}
	}
	var droppedParents int64
	epicParentPairs := map[string]int64{}
	for childKey, parentKey := range st.EpicParents {
		if isLeftOutParent(parentKey) {
			droppedParents++
			continue
		}
		childTID := st.KeyTypeIDs[childKey]
		parentTID := st.KeyTypeIDs[parentKey]
		if childTID != "" && parentTID != "" {
			epicParentPairs[childTID+"\x00"+parentTID]++
		}
	}

	// Statuses.
	validStatusIDs := make(map[string]bool, len(st.Statuses))
	for _, s := range st.Statuses {
		validStatusIDs[s.ID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(chosen.Statuses)) {
		if !validStatusIDs[id] {
			mappingInvalid = append(mappingInvalid, JiraDryRunRefusal{
				Code:   "mapping_invalid",
				Target: "statuses." + id,
				Detail: "Unknown Jira status " + QuoteName(id) + ". Use one of the status IDs returned by the dry run",
			})
			continue
		}
		if jira.ValidStatusCategory(chosen.Statuses[id]) {
			next.Statuses[id] = chosen.Statuses[id]
		}
	}
	var baseStatuses []jira.MappedStatus
	for _, s := range st.Statuses {
		cat, known := jira.MapStatusCategory(s)
		if override, ok := next.Statuses[s.ID]; ok {
			cat = override
		} else {
			next.Statuses[s.ID] = cat
		}
		baseStatuses = append(baseStatuses, jira.MappedStatus{
			ID:           s.ID,
			Name:         s.Name,
			JiraCategory: s.StatusCategory.Key,
			Category:     cat,
			UnknownCat:   !known,
		})
	}
	slices.SortFunc(baseStatuses, func(a, b jira.MappedStatus) int {
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	baseStatuses = jira.UniqueStatusNames(baseStatuses)

	// Priorities.
	validPriNames := make(map[string]bool, len(st.Priorities))
	for _, p := range st.Priorities {
		validPriNames[p.Name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(chosen.Priorities)) {
		if !validPriNames[name] {
			mappingInvalid = append(mappingInvalid, JiraDryRunRefusal{
				Code:   "mapping_invalid",
				Target: "priorities." + name,
				Detail: "Unknown Jira priority " + QuoteName(name) + ". Use one of the priority names returned by the dry run",
			})
			continue
		}
		if jira.ValidPriority(chosen.Priorities[name]) {
			next.Priorities[name] = chosen.Priorities[name]
		}
	}
	mappedPriorities := make([]jira.MappedPriority, 0, len(st.Priorities))
	for _, p := range st.Priorities {
		kuraPri, known := jira.MapPriority(p.Name)
		if override, ok := next.Priorities[p.Name]; ok {
			kuraPri = override
		} else {
			next.Priorities[p.Name] = kuraPri
		}
		mappedPriorities = append(mappedPriorities, jira.MappedPriority{
			ID:       p.ID,
			Name:     p.Name,
			Priority: kuraPri,
			Known:    known,
		})
	}

	// Points and start date fields (validate explicit choices; keep explicit empty choices).
	if pointsExplicit {
		fid := strings.TrimSpace(chosen.PointsField)
		if fid != "" {
			var validIDs []string
			found := false
			for _, c := range st.Special.PointsCandidates {
				validIDs = append(validIDs, c.ID)
				if c.ID == fid {
					found = true
				}
			}
			if found {
				next.PointsField = fid
			} else {
				avail := "none"
				if len(validIDs) > 0 {
					avail = strings.Join(validIDs, ", ")
				}
				mappingInvalid = append(mappingInvalid, JiraDryRunRefusal{
					Code:   "mapping_invalid",
					Target: "points_field",
					Detail: "Field " + QuoteName(fid) + " cannot be used for story points. Choose a numeric field ID (" + avail + ") or leave points_field empty",
				})
			}
		}
	} else {
		next.PointsField = st.Special.PointsFieldID
	}
	if startDateExplicit {
		fid := strings.TrimSpace(chosen.StartDateField)
		if fid != "" {
			var validIDs []string
			found := false
			for _, c := range st.Special.StartDateCandidates {
				validIDs = append(validIDs, c.ID)
				if c.ID == fid {
					found = true
				}
			}
			if found {
				next.StartDateField = fid
			} else {
				avail := "none"
				if len(validIDs) > 0 {
					avail = strings.Join(validIDs, ", ")
				}
				mappingInvalid = append(mappingInvalid, JiraDryRunRefusal{
					Code:   "mapping_invalid",
					Target: "start_date_field",
					Detail: "Field " + QuoteName(fid) + " cannot be used for the start date. Choose a date field ID (" + avail + ") or leave start_date_field empty",
				})
			}
		}
	} else {
		next.StartDateField = st.Special.StartDateFieldID
	}

	// Labels (case-insensitive dedup matching Kura's import rule, plus 80-rune check).
	existingLabelSet := make(map[string]bool, len(existingLabels))
	for _, l := range existingLabels {
		existingLabelSet[strings.ToLower(strings.TrimSpace(l))] = true
	}
	seenLabelLower := map[string]bool{}
	var labelCaseMerges int64
	var mappedLabels []JiraDryRunLabel
	for _, rawName := range slices.Sorted(maps.Keys(st.LabelsSeen)) {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if seenLabelLower[lower] {
			labelCaseMerges++
			continue
		}
		seenLabelLower[lower] = true
		mappedLabels = append(mappedLabels, JiraDryRunLabel{
			Name:   name,
			Reused: existingLabelSet[lower],
		})
	}
	counts.Labels = int64(len(mappedLabels))

	// Releases (versions), sorted and deduplicated within 80 runes.
	releases := make([]jira.MappedRelease, 0, len(st.Versions))
	for _, v := range st.Versions {
		releases = append(releases, jira.MapVersion(v))
	}
	slices.SortFunc(releases, func(a, b jira.MappedRelease) int {
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	releases = jira.UniqueReleaseNames(releases)
	counts.Versions = int64(len(releases))

	// Sprints.
	rawSprints := make([]jira.MappedSprint, 0, len(st.Sprints))
	for _, sp := range st.Sprints {
		rawSprints = append(rawSprints, jira.MapSprint(sp))
	}
	slices.SortFunc(rawSprints, func(a, b jira.MappedSprint) int { return cmp.Compare(a.ID, b.ID) })
	mappedSprints, demotedIDs := jira.ResolveActiveSprints(rawSprints)
	sprintByID := make(map[int64]jira.MappedSprint, len(mappedSprints))
	for _, sp := range mappedSprints {
		sprintByID[sp.ID] = sp
	}
	counts.Sprints = int64(len(mappedSprints))
	counts.DemotedSprints = int64(len(demotedIDs))
	for _, ids := range st.IssueSprintIDs {
		_, earlier := jira.ChooseIssueSprint(ids, sprintByID)
		counts.EarlierSprints += int64(len(earlier))
	}

	// Collect stats for all used custom fields (excluding sprint, epic link, rank)
	// so changing points_field or start_date_field recomputes cleanly later.
	var allFieldFacts []jiraDryRunFieldFact
	for _, f := range st.Fields {
		if !f.Custom {
			continue
		}
		if f.ID == st.Special.SprintFieldID || f.ID == st.Special.EpicLinkFieldID || f.ID == st.Special.RankFieldID {
			continue
		}
		fs := st.FieldStats[f.ID]
		if fs == nil || fs.IssueCount == 0 {
			continue
		}
		kuraType, mode, _ := jira.MapCustomFieldKind(f)
		allFieldFacts = append(allFieldFacts, jiraDryRunFieldFact{
			ID:               f.ID,
			Name:             f.Name,
			SchemaType:       f.Schema.Type,
			SchemaCustom:     f.Schema.Custom,
			KuraType:         kuraType,
			Mode:             mode,
			IssueCount:       fs.IssueCount,
			OverflowCount:    fs.OverflowCount,
			OptionCount:      len(fs.Options),
			TooManyOptions:   fs.TooManyOptions,
			TruncatedOptions: fs.TruncatedOptions,
		})
	}

	compTruncOpts := 0
	for name := range st.ComponentOpts {
		if utf8.RuneCountInString(name) > jira.MaxOptionRunes {
			compTruncOpts++
		}
	}
	resTruncOpts := 0
	for name := range st.ResolutionOpts {
		if utf8.RuneCountInString(name) > jira.MaxOptionRunes {
			resTruncOpts++
		}
	}

	counts.Components = int64(len(st.ComponentOpts))
	hasRes := len(st.ResolutionOpts) > 0
	hasComps := len(st.ComponentOpts) > 0

	// People matching (verified email + active workspace member + browser manager or caller's own account).
	for _, jk := range slices.Sorted(maps.Keys(chosen.People)) {
		if _, ok := st.People[jk]; !ok {
			mappingInvalid = append(mappingInvalid, JiraDryRunRefusal{
				Code:   "mapping_invalid",
				Target: "people." + jk,
				Detail: "Unknown Jira user " + QuoteName(jk) + ". Use one of the jira_key values returned by the dry run",
			})
			continue
		}
		next.People[jk] = chosen.People[jk]
	}
	memberByEmail := map[string]wsMemberRow{}
	for _, m := range members {
		if m.Email != nil && *m.Email != "" {
			memberByEmail[strings.ToLower(strings.TrimSpace(*m.Email))] = m
		}
	}
	proposedReasons := make(map[string]string, len(st.People))
	people := make([]JiraDryRunPerson, 0, len(st.People))
	for _, p := range st.People {
		dp := JiraDryRunPerson{
			JiraKey:      p.JiraKey,
			DisplayName:  p.DisplayName,
			Email:        p.Email,
			EmailState:   p.EmailState,
			IssueCount:   p.IssueCount,
			CommentCount: p.CommentCount,
			WorklogCount: p.WorklogCount,
		}
		origReason := "email_missing"
		switch p.EmailState {
		case jira.EmailStateMissing:
			origReason = "email_missing"
		case jira.EmailStateMasked:
			origReason = "email_masked"
		case jira.EmailStatePresent:
			if m, ok := memberByEmail[p.Email]; !ok {
				origReason = "not_member"
			} else if m.DisabledAt != nil {
				origReason = "disabled"
			} else if m.Kind != "human" {
				origReason = "not_member"
			} else if m.VerifiedAt == nil {
				origReason = "email_unverified"
			} else if !managed && m.ID != callerID {
				origReason = "requires_browser_manager"
			} else {
				dp.ProposedUserID = m.ID
				dp.ProposedUserName = m.Name
				dp.UserID = m.ID
				if m.ID == callerID && !managed {
					origReason = "own_account"
				} else {
					origReason = "email_match"
				}
			}
		}
		proposedReasons[p.JiraKey] = origReason
		if manual, ok := next.People[p.JiraKey]; ok {
			dp.UserID = manual.UserID
			dp.AddToProject = manual.AddToProject
		} else {
			next.People[p.JiraKey] = JiraPersonChoice{UserID: dp.UserID, AddToProject: false}
		}
		dp.MatchReason = deriveMatchReason(dp.UserID, dp.ProposedUserID, origReason)
		people = append(people, dp)
	}
	slices.SortFunc(people, func(a, b JiraDryRunPerson) int {
		if c := cmp.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)); c != 0 {
			return c
		}
		return cmp.Compare(a.JiraKey, b.JiraKey)
	})

	// Static left-out items (mapping-dependent items are appended by recomputeJiraDryRun).
	var leftOut []JiraDryRunItem
	addLeft := func(kind string, count int64, detail string) {
		if count > 0 {
			leftOut = append(leftOut, JiraDryRunItem{Kind: kind, Count: count, Detail: detail})
		}
	}
	leftOut = append(leftOut,
		JiraDryRunItem{Kind: "archived_issues", Count: 0, Detail: "Archived Jira issues are not read by the search endpoints"},
		JiraDryRunItem{Kind: "workflows", Count: 0, Detail: "Workflows are not imported; every status change is allowed"},
		JiraDryRunItem{Kind: "roles_and_permissions", Count: 0, Detail: "Project roles and permission schemes are not imported; the new project is private"},
	)
	if mp.HasLead {
		leftOut = append(leftOut, JiraDryRunItem{Kind: "project_lead", Count: 1, Detail: "Project lead is reported only and not imported"})
	}
	addLeft("restricted_issues", counts.RestrictedIssues, "Issues with a security level are left out; their keys are in import notes only")
	addLeft("restricted_comments", counts.RestrictedComments, "Comments with visibility restrictions are left out")
	addLeft("restricted_worklogs", counts.RestrictedWorklogs, "Work logs with visibility restrictions are left out")
	addLeft("restricted_files", counts.RestrictedFiles, "Files referenced only by restricted comments or work logs are left out")
	addLeft("unmatched_restricted_files", st.UnmatchedRestrictedFiles, "Files not proven visible on issues with an unmatched or colliding-name restricted media reference were left out for safety")
	addLeft("missing_issues", int64(len(st.MissingKeys)), "Issues deleted or moved during the dry run were left out")
	addLeft("links_to_left_out_issues", droppedLinks, "Links to restricted, too-large, or deleted issues are left out")
	addLeft("parent_left_out", droppedParents, "Parent or epic links to restricted, too-large, deleted, or external issues are left out")
	addLeft("component_leads_descriptions", st.CompLeadOrDesc, "Component leads and descriptions are reported only")
	addLeft("remaining_estimate", st.RemainingEstCount, "Remaining time estimates are not imported")
	addLeft("earlier_sprints", counts.EarlierSprints, "Earlier sprints on multi-sprint issues are reported only")
	addLeft("remote_links_dropped", counts.DroppedRemoteLinks, "Web links that are not http/https or exceed 2,000 bytes are left out")
	addLeft("watchers", counts.Watchers, "Watchers are counted only and not subscribed")
	addLeft("votes", counts.Votes, "Votes are counted only")
	addLeft("missing_sprints", int64(len(st.MissingSprintIDs)), "Sprints returned 404 from Jira Agile API")
	for _, node := range slices.Sorted(maps.Keys(st.UnknownNodes)) {
		leftOut = append(leftOut, JiraDryRunItem{
			Kind:   "unknown_text_node",
			Count:  st.UnknownNodes[node],
			Detail: "Unknown text node or macro " + node + " kept as readable text",
		})
	}

	var warnings []JiraDryRunItem
	if kind == jira.KindServer && (strings.EqualFold(st.Project.ProjectTypeKey, "service_desk") || counts.Comments > 0) {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "server_no_internal_comment_mark",
			Count:  counts.Comments,
			Detail: "Self-hosted Jira does not provide jsdPublic on comments, so internal service-project comments cannot be distinguished",
		})
	}
	if mp.Archived {
		warnings = append(warnings, JiraDryRunItem{Kind: "project_archived", Count: 1, Detail: "This Jira project is archived"})
	}
	if counts.DemotedSprints > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "multiple_active_sprints",
			Count:  counts.DemotedSprints,
			Detail: "Only the most recently started active sprint stays active; others become planned",
		})
	}
	if counts.SubtasksPromoted > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "subtasks_promoted",
			Count:  counts.SubtasksPromoted,
			Detail: "Subtasks whose parent was left out become the first standard type without a parent",
		})
	}
	if st.TextTruncated > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "text_truncated",
			Count:  st.TextTruncated,
			Detail: "Texts exceeding 500,000 bytes were truncated",
		})
	}
	if st.TextDepthExceeded > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "text_depth_exceeded",
			Count:  st.TextDepthExceeded,
			Detail: "Texts nested deeper than 100 levels were flattened",
		})
	}
	if st.TitlesTooLong > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "title_too_long",
			Count:  st.TitlesTooLong,
			Detail: "Issue titles over 300 characters will be trimmed",
		})
	}
	if st.BadWorklogs > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "worklog_duration",
			Count:  st.BadWorklogs,
			Detail: "Work logs outside 1 second to 31 days will be skipped or reported",
		})
	}
	if !st.HasRankValue {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "no_rank_field",
			Count:  1,
			Detail: "No Jira rank values were found; backlog order will follow issue number",
		})
	}
	if counts.InternalComments > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "internal_comments",
			Count:  counts.InternalComments,
			Detail: "Internal Jira service comments will start with \"Internal comment in Jira\"",
		})
	}
	if labelCaseMerges > 0 {
		warnings = append(warnings, JiraDryRunItem{
			Kind:   "label_case_merged",
			Count:  labelCaseMerges,
			Detail: "Labels differing only in letter case merge into one label in Kura",
		})
	}

	var refused []JiraDryRunRefusal
	refused = append(refused, mappingInvalid...)
	if st.LimitIssuesHit {
		refused = append(refused, JiraDryRunRefusal{
			Code:       "issues_limit",
			Target:     mp.SourceKey,
			Detail:     "Project exceeds the 100,000 issue import limit",
			SizeBytes:  counts.Issues,
			LimitBytes: jiraMaxIssuesLimit,
		})
	}
	if st.LimitItemsHit {
		totalItems := counts.Comments + counts.Worklogs + counts.Links + counts.RemoteLinks + counts.Files
		refused = append(refused, JiraDryRunRefusal{
			Code:       "items_limit",
			Target:     mp.SourceKey,
			Detail:     "Project exceeds the 1,000,000 item limit (comments, work logs, links, and files)",
			SizeBytes:  totalItems,
			LimitBytes: jiraMaxItemsLimit,
		})
	}
	if counts.TooLargeIssues > 0 {
		refused = append(refused, JiraDryRunRefusal{
			Code:       "issue_too_large",
			Target:     mp.SourceKey,
			Detail:     strconv.FormatInt(counts.TooLargeIssues, 10) + " issue(s) exceeded the size or item limit and would be skipped",
			LimitBytes: jira.MaxJSONBytes,
		})
	}
	for _, fn := range fileNotes {
		var data struct {
			Filename   string `json:"filename"`
			SizeBytes  int64  `json:"size_bytes"`
			LimitBytes int64  `json:"limit_bytes"`
		}
		_ = json.Unmarshal([]byte(fn.DataRaw), &data)
		refused = append(refused, JiraDryRunRefusal{
			Code:       "file_too_large",
			Target:     fn.ExternalID + ": " + data.Filename,
			Detail:     "File exceeds KURA_MAX_UPLOAD_MB and would be left out",
			SizeBytes:  data.SizeBytes,
			LimitBytes: data.LimitBytes,
		})
	}
	if diskFree != nil && counts.FileBytes > 0 && uint64(counts.FileBytes) > *diskFree {
		refused = append(refused, JiraDryRunRefusal{
			Code:       "no_space",
			Target:     mp.SourceKey,
			Detail:     "Free disk space is smaller than the total size of attachments to copy",
			SizeBytes:  counts.FileBytes,
			LimitBytes: int64(*diskFree),
		})
	}
	for _, lbl := range mappedLabels {
		if n := utf8.RuneCountInString(lbl.Name); n > jira.MaxLabelNameRunes {
			refused = append(refused, JiraDryRunRefusal{
				Code:       "label_too_long",
				Target:     lbl.Name,
				Detail:     "Label exceeds 80 characters and would be refused by Kura",
				SizeBytes:  int64(n),
				LimitBytes: jira.MaxLabelNameRunes,
			})
		}
	}

	facts := jiraDryRunFacts{
		AllFields:        allFieldFacts,
		EpicParentPairs:  epicParentPairs,
		ResDatesByStatus: maps.Clone(st.ResDatesByStatus),
		PointsStats:      maps.Clone(st.PointsStats),
		StartDateStats:   maps.Clone(st.StartDateStats),
		CompTooManyOpts:  len(st.ComponentOpts) > jira.MaxSelectOptions,
		CompOptCount:     len(st.ComponentOpts),
		CompTruncOpts:    compTruncOpts,
		ResTooManyOpts:   len(st.ResolutionOpts) > jira.MaxSelectOptions,
		ResOptCount:      len(st.ResolutionOpts),
		ResTruncOpts:     resTruncOpts,
		ProposedReasons:  proposedReasons,
	}

	dr := JiraDryRun{
		Project:        mp,
		Counts:         counts,
		Types:          mappedTypes,
		Statuses:       baseStatuses,
		Priorities:     mappedPriorities,
		SpecialFields:  st.Special,
		HasResolution:  hasRes,
		HasComponents:  hasComps,
		HasOrigEst:     st.HasOrigEst,
		HasRank:        st.HasRankValue,
		Labels:         mappedLabels,
		Releases:       releases,
		Sprints:        mappedSprints,
		People:         people,
		RelatesLinks:   relatesLinks,
		MaxUploadBytes: maxUploadBytes,
		DiskFreeBytes:  diskFree,
		LeftOut:        leftOut,
		Warnings:       warnings,
		Refused:        refused,
	}
	recomputeJiraDryRun(&dr, next, &facts, mp.SourceKey, taken)
	return dr, next, facts
}

func decodeField(fields map[string]json.RawMessage, name string, dst any) bool {
	raw, ok := fields[name]
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

func extractEpicLinkKey(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.ToUpper(strings.TrimSpace(s))
	}
	var obj struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return strings.ToUpper(strings.TrimSpace(obj.Key))
	}
	return ""
}

func addScanPerson(st *jiraScanState, u *jira.User, isIssue, isComment, isWorklog bool) {
	key := jira.JiraUserKey(u)
	if key == "" {
		return
	}
	p, ok := st.People[key]
	if !ok {
		email := ""
		emailState := jira.EmailStateMissing
		if u.EmailAddress != nil {
			email, emailState = jira.IsMaskedEmail(*u.EmailAddress)
		}
		p = jiraScanPerson{
			JiraKey:     key,
			DisplayName: strings.TrimSpace(firstNonEmpty(u.DisplayName, u.Name, key)),
			Email:       email,
			EmailState:  emailState,
		}
	} else if p.EmailState != jira.EmailStatePresent && u.EmailAddress != nil {
		if em, state := jira.IsMaskedEmail(*u.EmailAddress); state == jira.EmailStatePresent {
			p.Email, p.EmailState = em, state
		} else if p.EmailState == jira.EmailStateMissing && state == jira.EmailStateMasked {
			p.EmailState = state
		}
	}
	if isIssue {
		p.IssueCount++
	}
	if isComment {
		p.CommentCount++
	}
	if isWorklog {
		p.WorklogCount++
	}
	st.People[key] = p
}

func canonicalLinkPair(m jira.MappedLink) string {
	a, b := m.SourceKey, m.TargetKey
	if m.Kind == jira.LinkKindRelates && a > b {
		a, b = b, a
	}
	return fmt.Sprintf("%s|%s|%s|%s", m.Kind, a, b, strings.ToLower(m.OriginalName))
}
