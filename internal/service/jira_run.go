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
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	jiraRunPhaseProject = "project"
	jiraRunPhaseSchema  = "schema"
	jiraRunPhaseIssues  = "issues"
	jiraRunPhaseLinks   = "links"
	jiraRunPhaseFiles   = "files"
	jiraRunPhaseOrder   = "order"
	jiraRunPhaseHistory = "history"
	jiraRunPhaseReport  = "report"

	jiraRecordProject = "project"
	jiraRecordStatus  = "status"
	jiraRecordType    = "type"
	jiraRecordField   = "field"
	jiraRecordRelease = "release"
	jiraRecordSprint  = "sprint"
	jiraRecordLabel   = "label"
	jiraRecordIssue   = "issue"
	jiraRecordByKey   = "issue_by_key"
	jiraRecordComment = "comment"
	jiraRecordWorklog = "worklog"
	jiraRecordParent  = "parent"
	jiraRecordLink    = "link"
	jiraRecordFile    = "file"
	jiraRecordHistory = "history"
	jiraRecordPage    = "page"

	jiraReservedKeyRes     = "kura:reserved:resolution"
	jiraReservedKeyComp    = "kura:reserved:components"
	jiraReservedKeyOrigEst = "kura:reserved:original_estimate"
	jiraReservedKeyAssig   = "kura:reserved:assignee"

	jiraInternalCommentPrefix = "Internal comment in Jira\n\n"
	jiraMaxTimeNoteBytes      = 5000
	jiraMaxReportKeys         = 1000
	jiraMaxParentDepth        = 100
	jiraMaxCreditNameRunes    = 80
	jiraRunBatchSize          = 200
	jiraKeyLookupChunk        = 500
)

// JiraStartInput starts a real Jira import from a finished dry run or reruns a finished import.
type JiraStartInput struct {
	ProjectID *string `json:"project_id,omitempty"`
	JiraMappingInput
	// Outside defaults to the dry run's setting (true unless a browser manager turned it off).
	Outside *bool `json:"outside,omitempty"`
}

// JiraReportRow compares counts between Jira and Kura for one kind of record.
type JiraReportRow struct {
	Kind          string `json:"kind"`
	JiraCount     int64  `json:"jira_count"`
	ImportedCount int64  `json:"imported_count"`
	ExistingCount int64  `json:"existing_count"`
	SkippedCount  int64  `json:"skipped_count"`
	Difference    int64  `json:"difference"`
	Detail        string `json:"detail"`
}

// JiraReportDiff explains one difference between Jira and Kura.
type JiraReportDiff struct {
	Kind   string `json:"kind"`
	Count  int64  `json:"count"`
	Detail string `json:"detail"`
}

// JiraImportReport summarizes what a Jira import wrote, reused, skipped, or left waiting.
type JiraImportReport struct {
	ImportID            string               `json:"import_id"`
	ProjectID           string               `json:"project_id"`
	Source              string               `json:"source"`
	SourceKey           string               `json:"source_key"`
	TargetKey           string               `json:"target_key"`
	State               string               `json:"state"`
	SecondRun           bool                 `json:"second_run"`
	Rows                []JiraReportRow      `json:"rows"`
	Differences         []JiraReportDiff     `json:"differences"`
	NoteCounts          map[string]int64     `json:"note_counts"`
	RestrictedIssueKeys []string             `json:"restricted_issue_keys"`
	IncompleteCount     int                  `json:"incomplete_count"`
	Vouched             bool                 `json:"vouched"`
	Withheld            bool                 `json:"withheld"`
	PriorityMerges      []jira.PriorityMerge `json:"priority_merges"`
	RelatesLinks        map[string]int64     `json:"relates_links"`
}

type jiraRunCounts struct {
	JiraIssues          int64 `json:"jira_issues"`
	IssuesImported      int64 `json:"issues_imported"`
	ExistingIssues      int64 `json:"existing_issues"`
	DeletedHere         int64 `json:"deleted_here"`
	ChangedSince        int64 `json:"changed_since"`
	RestrictedIssues    int64 `json:"restricted_issues"`
	TooLargeIssues      int64 `json:"too_large_issues"`
	MissingIssues       int64 `json:"missing_issues"`
	RenumberedIssues    int64 `json:"renumbered_issues"`
	JiraComments        int64 `json:"jira_comments"`
	CommentsImported    int64 `json:"comments_imported"`
	InternalComments    int64 `json:"internal_comments"`
	RestrictedComments  int64 `json:"restricted_comments"`
	JiraWorklogs        int64 `json:"jira_worklogs"`
	WorklogsImported    int64 `json:"worklogs_imported"`
	RestrictedWorklogs  int64 `json:"restricted_worklogs"`
	BadWorklogs         int64 `json:"bad_worklogs"`
	JiraLinks           int64 `json:"jira_links"`
	LinksCreated        int64 `json:"links_created"`
	LinksExisting       int64 `json:"links_existing"`
	CrossLinksWaiting   int64 `json:"cross_links_waiting"`
	CrossLinksResolved  int64 `json:"cross_links_resolved"`
	IncomingCrossDone   int64 `json:"incoming_cross_done"`
	PriorCrossLinks     int64 `json:"prior_cross_links,omitempty"`
	LinksLeftOut        int64 `json:"links_left_out"`
	EpicAsRelates       int64 `json:"epic_as_relates"`
	SubtasksPromoted    int64 `json:"subtasks_promoted"`
	ParentsLeftOut      int64 `json:"parents_left_out"`
	JiraRemoteLinks     int64 `json:"jira_remote_links"`
	RemoteLinksCreated  int64 `json:"remote_links_created"`
	DroppedRemoteLinks  int64 `json:"dropped_remote_links"`
	StatusesCreated     int64 `json:"statuses_created"`
	StatusesExisting    int64 `json:"statuses_existing"`
	TypesCreated        int64 `json:"types_created"`
	TypesExisting       int64 `json:"types_existing"`
	FieldsCreated       int64 `json:"fields_created"`
	FieldsExisting      int64 `json:"fields_existing"`
	LabelsCreated       int64 `json:"labels_created"`
	LabelsReused        int64 `json:"labels_reused"`
	LabelsTooLong       int64 `json:"labels_too_long"`
	ReleasesCreated     int64 `json:"releases_created"`
	ReleasesExisting    int64 `json:"releases_existing"`
	SprintsCreated      int64 `json:"sprints_created"`
	SprintsExisting     int64 `json:"sprints_existing"`
	DemotedSprints      int64 `json:"demoted_sprints"`
	EarlierSprints      int64 `json:"earlier_sprints"`
	DroppedResDates     int64 `json:"dropped_res_dates"`
	FieldOverflows      int64 `json:"field_overflows"`
	InvalidEstimates    int64 `json:"invalid_estimates"`
	StartAfterDue       int64 `json:"start_after_due"`
	TitlesTooLong       int64 `json:"titles_too_long"`
	TextTruncated       int64 `json:"text_truncated"`
	TextDepthExceeded   int64 `json:"text_depth_exceeded"`
	AssigneesAsText     int64 `json:"assignees_as_text"`
	Watchers            int64 `json:"watchers"`
	Votes               int64 `json:"votes"`
	JiraFiles           int64 `json:"jira_files"`
	FilesImported       int64 `json:"files_imported"`
	FilesExisting       int64 `json:"files_existing"`
	FilesTooLarge       int64 `json:"files_too_large"`
	FilesMissing        int64 `json:"files_missing"`
	FilesRefused        int64 `json:"files_refused"`
	FilesFailed         int64 `json:"files_failed"`
	RestrictedFiles     int64 `json:"restricted_files"`
	UnmatchedResFiles   int64 `json:"unmatched_res_files"`
	SkippedFiles        int64 `json:"skipped_files"`
	HistoryChanges      int64 `json:"history_changes"`
	HistoryParts        int64 `json:"history_parts"`
	HistoryLinesSkipped int64 `json:"history_lines_skipped,omitempty"`
	HistorySkipped      bool  `json:"history_skipped,omitempty"`

	HistoryItemsLeftOut   int64 `json:"history_items_left_out,omitempty"`
	HistoryEntriesLeftOut int64 `json:"history_entries_left_out,omitempty"`
	HistoryIssuesMissing  int64 `json:"history_issues_missing,omitempty"`
}

type jiraRunState struct {
	Phase            string                       `json:"phase"`
	Cursor           jira.Cursor                  `json:"cursor"`
	PageSize         int                          `json:"page_size"`
	ApproxTotal      int64                        `json:"approx_total"`
	SecondRun        bool                         `json:"second_run"`
	SourceProjectID  string                       `json:"source_project_id"`
	ProjectTypeKey   string                       `json:"project_type_key"`
	ProjectArchived  bool                         `json:"project_archived"`
	ProjectName      string                       `json:"project_name"`
	ProjectDesc      string                       `json:"project_desc"`
	Fields           []jira.Field                 `json:"fields,omitempty"`
	Special          jira.SpecialFields           `json:"special"`
	EpicTypeIDs      map[string]bool              `json:"epic_type_ids,omitempty"`
	DefaultTypeID    string                       `json:"default_type_id"`
	DefaultStatusID  string                       `json:"default_status_id"`
	StatusCats       map[string]string            `json:"status_cats,omitempty"`
	StatusLocalIDs   map[string]string            `json:"status_local_ids,omitempty"`
	TypeLocalIDs     map[string]string            `json:"type_local_ids,omitempty"`
	TypeLevels       map[string]string            `json:"type_levels,omitempty"`
	PriorityMap      map[string]string            `json:"priority_map,omitempty"`
	FieldLocalIDs    map[string]string            `json:"field_local_ids,omitempty"`
	FieldTypes       map[string]string            `json:"field_types,omitempty"`
	ReleaseLocalIDs  map[string]string            `json:"release_local_ids,omitempty"`
	SprintLocalIDs   map[string]string            `json:"sprint_local_ids,omitempty"`
	SprintMeta       map[string]jira.MappedSprint `json:"sprint_meta,omitempty"`
	MissingSprintIDs map[string]bool              `json:"missing_sprint_ids,omitempty"`
	SeenInPage       map[string]bool              `json:"seen_in_page,omitempty"`
	HasAnyRank       bool                         `json:"has_any_rank"`
	LimitIssuesHit   bool                         `json:"limit_issues_hit"`
	LimitItemsHit    bool                         `json:"limit_items_hit"`
	LimitIssuesNoted bool                         `json:"limit_issues_noted,omitempty"`
	LimitItemsNoted  bool                         `json:"limit_items_noted,omitempty"`
	LinksStep        string                       `json:"links_step,omitempty"`
	LinksCursor      string                       `json:"links_cursor,omitempty"`
	FilesCursor      string                       `json:"files_cursor,omitempty"`
	OrderStep        string                       `json:"order_step,omitempty"`
	OrderCursor      string                       `json:"order_cursor,omitempty"`
	OrderRankOffset  int                          `json:"order_rank_offset,omitempty"`
	OrderLastRank    string                       `json:"order_last_rank,omitempty"`
	HistoryCursor    string                       `json:"history_cursor,omitempty"`
	HistoryPart      int                          `json:"history_part,omitempty"`
	HistoryPageID    string                       `json:"history_page_id,omitempty"`
	HistoryBatch     int                          `json:"history_batch,omitempty"`
	TokenRestarts    int                          `json:"token_restarts"`
	Vouched          bool                         `json:"vouched"`
	Withheld         bool                         `json:"withheld"`
	RelatesLinks     map[string]int64             `json:"relates_links,omitempty"`
	Counts           jiraRunCounts                `json:"counts"`
}

func newJiraRunState() jiraRunState {
	return jiraRunState{
		Phase:            jiraRunPhaseProject,
		PageSize:         jira.DefaultPageSize,
		EpicTypeIDs:      map[string]bool{},
		StatusCats:       map[string]string{},
		StatusLocalIDs:   map[string]string{},
		TypeLocalIDs:     map[string]string{},
		TypeLevels:       map[string]string{},
		PriorityMap:      map[string]string{},
		FieldLocalIDs:    map[string]string{},
		FieldTypes:       map[string]string{},
		ReleaseLocalIDs:  map[string]string{},
		SprintLocalIDs:   map[string]string{},
		SprintMeta:       map[string]jira.MappedSprint{},
		MissingSprintIDs: map[string]bool{},
		SeenInPage:       map[string]bool{},
		RelatesLinks:     map[string]int64{},
	}
}

func ensureRunMaps(st *jiraRunState) {
	if st.PageSize <= 0 {
		st.PageSize = jira.DefaultPageSize
	}
	if st.EpicTypeIDs == nil {
		st.EpicTypeIDs = map[string]bool{}
	}
	if st.StatusCats == nil {
		st.StatusCats = map[string]string{}
	}
	if st.StatusLocalIDs == nil {
		st.StatusLocalIDs = map[string]string{}
	}
	if st.TypeLocalIDs == nil {
		st.TypeLocalIDs = map[string]string{}
	}
	if st.TypeLevels == nil {
		st.TypeLevels = map[string]string{}
	}
	if st.PriorityMap == nil {
		st.PriorityMap = map[string]string{}
	}
	if st.FieldLocalIDs == nil {
		st.FieldLocalIDs = map[string]string{}
	}
	if st.FieldTypes == nil {
		st.FieldTypes = map[string]string{}
	}
	if st.ReleaseLocalIDs == nil {
		st.ReleaseLocalIDs = map[string]string{}
	}
	if st.SprintLocalIDs == nil {
		st.SprintLocalIDs = map[string]string{}
	}
	if st.SprintMeta == nil {
		st.SprintMeta = map[string]jira.MappedSprint{}
	}
	if st.MissingSprintIDs == nil {
		st.MissingSprintIDs = map[string]bool{}
	}
	if st.SeenInPage == nil {
		st.SeenInPage = map[string]bool{}
	}
	if st.RelatesLinks == nil {
		st.RelatesLinks = map[string]int64{}
	}
}

type jiraIssueRecordData struct {
	Key          string `json:"key"`
	Number       int64  `json:"number"`
	KuraNumber   int64  `json:"kura_number"`
	KuraKey      string `json:"kura_key"`
	Rank         string `json:"rank,omitempty"`
	UpdatedRaw   string `json:"updated,omitempty"`
	UpdatedMs    int64  `json:"updated_ms,omitempty"`
	RunID        string `json:"run_id"`
	CheckedRunID string `json:"checked_run_id,omitempty"`
	Reason       string `json:"reason,omitempty"`
	// What was left out of this issue, by ID only: the history must not name it.
	HiddenIDs     []string `json:"hidden_ids,omitempty"` // restricted comments and work logs
	HiddenFileIDs []string `json:"hidden_file_ids,omitempty"`
}

func jiraIssueCheckedThisRun(d jiraIssueRecordData, runID string) bool {
	return d.RunID == runID || d.CheckedRunID == runID
}

func (s *Service) jiraImportLimits() (maxIssues, maxItems int64) {
	maxIssues = s.maxImportIssues
	if maxIssues <= 0 {
		maxIssues = jiraMaxIssuesLimit
	}
	maxItems = s.maxImportItems
	if maxItems <= 0 {
		maxItems = jiraMaxItemsLimit
	}
	return maxIssues, maxItems
}

func (s *Service) jiraImportBatchSize() int {
	if s.importBatchSize > 0 {
		return s.importBatchSize
	}
	return jiraRunBatchSize
}

func updateImportRecordState(ctx context.Context, q *store.Q, projectID, source, site, kind, extID, localID, state string, data any, nowMs int64) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE import_records SET local_id = ?, state = ?, data = ?, updated_at = ?
		WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ?`,
		optional(localID), state, string(raw), nowMs, projectID, source, site, kind, extID)
}

func updateImportRecordLocal(ctx context.Context, q *store.Q, projectID, source, site, kind, extID, localID string, nowMs int64) error {
	return q.Exec(ctx, `UPDATE import_records SET local_id = ?, state = ?, updated_at = ?
		WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ?`,
		optional(localID), ImportRecordDone, nowMs, projectID, source, site, kind, extID)
}

func updateImportRecordDataByID(ctx context.Context, q *store.Q, id string, data any, nowMs int64) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE import_records SET data = ?, updated_at = ? WHERE id = ?`, string(raw), nowMs, id)
}

type jiraParentRecordData struct {
	ChildID     string `json:"child_id"`
	ChildKey    string `json:"child_key"`
	ChildTypeID string `json:"child_type_id"`
	ParentKey   string `json:"parent_key"`
	IsSubtask   bool   `json:"is_subtask"`
}

type jiraLinkRecordData struct {
	SourceKey        string `json:"source_key"`
	TargetKey        string `json:"target_key"`
	LocalKey         string `json:"local_key"`
	LocalIssueID     string `json:"local_issue_id"`
	Kind             string `json:"kind"`
	OriginalName     string `json:"original_name,omitempty"`
	CrossProject     bool   `json:"cross_project,omitempty"`
	PlaceholderURLID string `json:"placeholder_url_id,omitempty"`
	AuthorKey        string `json:"author_key,omitempty"`
	AuthorName       string `json:"author_name,omitempty"`
	CreatedAt        int64  `json:"created_at"`
	RunID            string `json:"run_id"`
}

type jiraProjectRecordData struct {
	SourceKey string `json:"source_key"`
	TargetKey string `json:"target_key"`
}

// StartImport starts a background Jira import from a finished dry run, or runs
// a second import into an existing project created from the same Jira project.
func (s *Service) StartImport(ctx context.Context, a Actor, id string, in JiraStartInput) (ImportRun, error) {
	if a.outsideConfined() {
		return ImportRun{}, errOutsideScope
	}
	var out ImportRun
	var expiredConn string
	now := s.clock().UnixMilli()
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
		if _, ok := jiraKindOfSource(row.Source); !ok {
			return invalid("Unknown import source")
		}
		stored := decodeJiraStored(json.RawMessage(row.MappingRaw))
		switch row.Mode {
		case ImportModeDryRun:
			if row.State != ImportStateDone || stored.DryRun == nil {
				return fail(http.StatusConflict, "wrong_state", "Wait for the dry run to finish before starting the import")
			}
		case ImportModeImport:
			if row.State != ImportStateDone {
				return fail(http.StatusConflict, "wrong_state", "Only a finished dry run or import can be started again")
			}
		default:
			return fail(http.StatusConflict, "wrong_state", "Only a finished dry run or import can be started again")
		}

		outside := row.Outside
		if in.Outside != nil {
			outside = *in.Outside
		}
		if err := checkImportOutsideChoice(role, a, outside); err != nil {
			return err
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

		targetProjectID := ""
		if in.ProjectID != nil {
			targetProjectID = strings.TrimSpace(*in.ProjectID)
		} else if row.Mode == ImportModeImport && row.ProjectID != nil {
			targetProjectID = *row.ProjectID
		}

		mappingIn := in.JiraMappingInput
		var targetProj Project
		if targetProjectID != "" {
			acc, err := s.project(ctx, q, a, targetProjectID, canWrite)
			if err != nil {
				return err
			}
			if acc.Project.WorkspaceID != row.WorkspaceID {
				return errNotFound
			}
			if err := verifyProjectImportSource(ctx, q, targetProjectID, row.Source, row.SourceSite, row.SourceKey); err != nil {
				return err
			}
			targetProj = acc.Project
			mappingIn.TargetKey = nil
		}

		nextMapping, err := validateJiraMappingInput(ctx, q, a, row.WorkspaceID, role, row.SourceKey, row.SourceName, stored.DryRun, mappingIn, stored.Mapping)
		if err != nil {
			return err
		}
		if in.PointsField != nil {
			stored.PointsFieldExplicit = true
		}
		if in.StartDateField != nil {
			stored.StartDateFieldExplicit = true
		}
		if targetProjectID != "" {
			nextMapping.TargetKey = targetProj.Key
		}

		targetKey := firstNonEmpty(nextMapping.TargetKey, row.TargetKey)
		if stored.DryRun != nil {
			taken, err := workspaceTakenKeysQ(ctx, q, row.WorkspaceID)
			if err != nil {
				return err
			}
			clearResolvedMappingRefusals(stored.DryRun, mappingIn)
			recomputeJiraDryRun(stored.DryRun, nextMapping, stored.Facts, row.SourceKey, taken)
			if targetProjectID == "" {
				if !stored.DryRun.KeyValid {
					if stored.DryRun.KeyIssue == jira.KeyIssueTaken {
						return fail(http.StatusConflict, "exists", "Another project uses or used this key. Choose a different target_key, such as "+stored.DryRun.SuggestedKey)
					}
					return invalid("The key must be 2 to 10 letters and digits and start with a letter. Choose a different target_key, such as " + stored.DryRun.SuggestedKey)
				}
				if !hasStandardJiraType(stored.DryRun.Types) {
					return fail(http.StatusConflict, "needed", `A project needs at least one standard issue type. Set at least one type in types to "standard"`)
				}
				targetKey = firstNonEmpty(nextMapping.TargetKey, stored.DryRun.SuggestedKey)
			}
			for _, r := range stored.DryRun.Refused {
				switch r.Code {
				case "mapping_invalid":
					return invalid(r.Detail)
				case "issues_limit", "items_limit", "no_space":
					return fail(http.StatusConflict, r.Code, r.Detail)
				}
			}
		} else if targetProjectID == "" {
			taken, err := workspaceTakenKeysQ(ctx, q, row.WorkspaceID)
			if err != nil {
				return err
			}
			targetKey, err = validateTargetKeyChoice(firstNonEmpty(targetKey, row.SourceKey), row.SourceKey, row.SourceName, taken)
			if err != nil {
				return err
			}
			nextMapping.TargetKey = targetKey
		}

		newStored := jiraStoredMapping{
			Mapping:                nextMapping,
			DryRun:                 stored.DryRun,
			Facts:                  stored.Facts,
			PointsFieldExplicit:    stored.PointsFieldExplicit,
			StartDateFieldExplicit: stored.StartDateFieldExplicit,
		}
		rawMapping, err := json.Marshal(newStored)
		if err != nil {
			return err
		}
		newID := store.NewID()
		var projCol *string
		if targetProjectID != "" {
			projCol = &targetProjectID
		}
		if err := q.Insert(ctx, "imports",
			"id, workspace_id, connection_id, project_id, source, source_site, source_key, source_name, target_key, mode, state, mapping, place, counts, note_counts, progress_at, outside, started_by, started_key_id, started_via, created_at, updated_at",
			newID, conn.WorkspaceID, conn.ID, projCol, conn.Kind, row.SourceSite, row.SourceKey, row.SourceName, targetKey, ImportModeImport, ImportStateRunning, string(rawMapping), "{}", "{}", "{}", now, outside, optional(a.UserID), optional(a.KeyID), normalizeImportVia(a.Via), now, now); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE import_connections SET token_expires_at = NULL, updated_at = ? WHERE id = ?`, now, conn.ID); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "import.started", "import", newID,
			map[string]any{"workspace_id": conn.WorkspaceID, "source": conn.Kind, "source_key": row.SourceKey, "mode": ImportModeImport}); err != nil {
			return err
		}
		created, err := loadImportRow(ctx, q, newID)
		if err != nil {
			return err
		}
		m, err := s.membership(ctx, q, a, created.WorkspaceID)
		if err != nil {
			return err
		}
		out = importRunView(created.view(), m.seesEmails())
		s.wakeImport(q)
		return nil
	})
	if expiredConn != "" {
		_ = s.expireImportConnectionToken(ctx, expiredConn, now)
	}
	return out, err
}

func verifyProjectImportSource(ctx context.Context, q *store.Q, projectID, source, site, sourceKey string) error {
	var dataRaw string
	err := q.Get(ctx, &dataRaw, `SELECT data FROM import_records WHERE project_id = ? AND source = ? AND site = ? AND kind = ? LIMIT 1`,
		projectID, source, site, jiraRecordProject)
	if store.NotFound(err) {
		return fail(http.StatusConflict, "wrong_project", "This project was not imported from the same Jira site")
	}
	if err != nil {
		return err
	}
	var data jiraProjectRecordData
	_ = json.Unmarshal([]byte(dataRaw), &data)
	if data.SourceKey != "" && !strings.EqualFold(data.SourceKey, sourceKey) {
		return fail(http.StatusConflict, "wrong_project", "This project was imported from a different Jira project")
	}
	return nil
}

// StopImportRun stops a running or waiting import and returns its view.
func (s *Service) StopImportRun(ctx context.Context, a Actor, id string) (ImportRun, error) {
	imp, err := s.StopImport(ctx, a, id)
	if err != nil {
		return ImportRun{}, err
	}
	m, err := s.membership(ctx, s.DB.Q(), a, imp.WorkspaceID)
	if err != nil {
		return ImportRun{}, err
	}
	return importRunView(imp, m.seesEmails()), nil
}

// ResumeImportRun resumes a stopped or failed import and returns its view.
func (s *Service) ResumeImportRun(ctx context.Context, a Actor, id string) (ImportRun, error) {
	imp, err := s.ResumeImport(ctx, a, id)
	if err != nil {
		return ImportRun{}, err
	}
	m, err := s.membership(ctx, s.DB.Q(), a, imp.WorkspaceID)
	if err != nil {
		return ImportRun{}, err
	}
	return importRunView(imp, m.seesEmails()), nil
}

// ImportReportView returns the comparison report for an import run.
func (s *Service) ImportReportView(ctx context.Context, a Actor, id string) (JiraImportReport, error) {
	if a.outsideConfined() {
		return JiraImportReport{}, errOutsideScope
	}
	q := s.DB.Q()
	row, _, err := s.checkImportAccess(ctx, q, a, id)
	if err != nil {
		return JiraImportReport{}, err
	}
	if row.Mode != ImportModeImport {
		return JiraImportReport{}, fail(http.StatusConflict, "wrong_state", "Reports are available after starting an import")
	}
	stored := decodeJiraStored(json.RawMessage(row.MappingRaw))
	if stored.Report != nil {
		rep := *stored.Report
		rep.State = row.State
		if rep.NoteCounts == nil {
			rep.NoteCounts = map[string]int64{}
		}
		if rep.RestrictedIssueKeys == nil {
			rep.RestrictedIssueKeys = []string{}
		}
		if rep.Rows == nil {
			rep.Rows = []JiraReportRow{}
		}
		if rep.Differences == nil {
			rep.Differences = []JiraReportDiff{}
		}
		if rep.PriorityMerges == nil {
			rep.PriorityMerges = []jira.PriorityMerge{}
		}
		if rep.RelatesLinks == nil {
			rep.RelatesLinks = map[string]int64{}
		}
		return rep, nil
	}
	st := newJiraRunState()
	if len(row.PlaceRaw) > 2 {
		_ = json.Unmarshal([]byte(row.PlaceRaw), &st)
		ensureRunMaps(&st)
	}
	noteCounts := fromJSON[map[string]int64](row.NoteCountsRaw)
	if noteCounts == nil {
		noteCounts = map[string]int64{}
	}
	return buildJiraImportReport(ctx, q, row.view(), &st, stored.DryRun, noteCounts)
}

// --- Background real import runner ---

func (j *jiraImportSource) runImportTurn(ctx context.Context, client *jira.Client, turn *ImportTurn, stored jiraStoredMapping) ImportTurnResult {
	st := newJiraRunState()
	if len(turn.Import.Place) > 2 {
		if err := json.Unmarshal(turn.Import.Place, &st); err != nil {
			return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: ImportStopFailed, Err: err}
		}
		if st.Phase == "" {
			st.Phase = jiraRunPhaseProject
		}
		ensureRunMaps(&st)
	}

	stepHook := func(phase string) {
		if turn.Service.onImportStep != nil {
			turn.Service.onImportStep("jira:"+phase, turn.Import.ID)
		}
	}

	if st.Phase == jiraRunPhaseProject {
		if res := j.runImportProjectPhase(ctx, client, turn, &st, stored); res.Outcome != ImportOutcomeContinue {
			return res
		}
		stepHook(jiraRunPhaseProject)
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseSchema {
		if res := j.runImportSchemaPhase(ctx, client, turn, &st, stored); res.Outcome != ImportOutcomeContinue {
			return res
		}
		stepHook(jiraRunPhaseSchema)
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseIssues {
		if res := j.runImportIssuesPhase(ctx, client, turn, &st, stored); res.Outcome != ImportOutcomeContinue {
			return res
		}
		stepHook(jiraRunPhaseIssues)
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseLinks {
		if res := j.runImportLinksPhase(ctx, turn, &st, stepHook); res.Outcome != ImportOutcomeContinue {
			return res
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseFiles {
		if res := j.runImportFilesPhase(ctx, client, turn, &st, stepHook); res.Outcome != ImportOutcomeContinue {
			return res
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseOrder {
		if res := j.runImportOrderPhase(ctx, turn, &st, stepHook); res.Outcome != ImportOutcomeContinue {
			return res
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseHistory {
		if res := j.runImportHistoryPhase(ctx, client, turn, &st, stored, stepHook); res.Outcome != ImportOutcomeContinue {
			return res
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	if st.Phase == jiraRunPhaseReport {
		res := j.runImportReportPhase(ctx, turn, &st, stored)
		stepHook(jiraRunPhaseReport)
		return res
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) runImportProjectPhase(ctx context.Context, client *jira.Client, turn *ImportTurn, st *jiraRunState, stored jiraStoredMapping) ImportTurnResult {
	key := turn.Import.SourceKey
	projMeta, err := client.Project(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	if projMeta.Lead != nil {
		projMeta.Lead.EmailAddress = nil
	}
	approx, err := client.ApproximateCount(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	jiraMaxNum, err := client.MaxIssueNumber(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	maxNum := jiraMaxNum
	if stored.DryRun != nil && stored.DryRun.Counts.MaxIssueNumber > maxNum {
		maxNum = stored.DryRun.Counts.MaxIssueNumber
	}
	mp := jira.MapProjectSummary(projMeta)
	if mp.SourceKey == "" {
		mp.SourceKey = key
	}

	st.SourceProjectID = firstNonEmpty(projMeta.ID, key)
	st.ProjectTypeKey = projMeta.ProjectTypeKey
	st.ProjectArchived = projMeta.Archived
	st.ProjectName = mp.Name
	st.ProjectDesc = mp.Description
	st.ApproxTotal = approx
	if stored.DryRun != nil {
		st.Counts.Watchers = stored.DryRun.Counts.Watchers
		st.Counts.Votes = stored.DryRun.Counts.Votes
	}

	err = turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		projectID := ts.ProjectID()
		if projectID != "" {
			// Second run into an existing project: never overwrite its settings.
			if err := lockProject(ctx, q, projectID); err != nil {
				return err
			}
			var existingKey string
			if err := q.Get(ctx, &existingKey, `SELECT key FROM projects WHERE id = ?`, projectID); err != nil {
				return orNotFound(err)
			}
			st.SecondRun = true
			st.Phase = jiraRunPhaseSchema
			if maxNum > 0 && maxNum < math.MaxInt32 {
				if err := raiseNextIssueNumber(ctx, q, projectID, maxNum+1); err != nil {
					return err
				}
			}
			ts.SetSourceName(projMeta.Name)
			ts.SetTargetKey(existingKey)
			ts.SetCounts(map[string]ImportCount{"issues": {Done: 0, Total: approx}})
			ts.MarkProgress()
			return ts.SetPlace(st)
		}

		// New private project.
		targetKey := strings.ToUpper(strings.TrimSpace(firstNonEmpty(stored.Mapping.TargetKey, turn.Import.TargetKey)))
		if !jira.ValidProjectKey(targetKey) {
			return invalid("The key must be 2 to 10 letters and digits and start with a letter")
		}
		now := turn.Clock().UnixMilli()
		nextNum := int64(1)
		if maxNum > 0 && maxNum < math.MaxInt32 {
			if n, err := nextIssueNumberFrom(maxNum + 1); err == nil {
				nextNum = n
			}
		}
		proj := Project{
			ID:                   store.NewID(),
			WorkspaceID:          turn.Import.WorkspaceID,
			Key:                  targetKey,
			Name:                 mp.Name,
			Description:          mp.Description,
			Visibility:           "private",
			Standards:            "inherit",
			Dates:                "inherit",
			ParentDone:           parentOff,
			AgentQuietMinutes:    defaultQuietMinutes,
			AgentsRights:         rightsPullRequest,
			BuildMinutes:         defaultBuildMinutes,
			BuildNetList:         true,
			BuildNetHostsRaw:     "[]",
			AgentsInternet:       internetDocs,
			AgentsFound:          foundBacklog,
			AgentsNewIssues:      defaultAgentsNewIssues,
			AgentsMerge:          mergePerson,
			AgentsMergeReviewed:  true,
			AgentsFollow:         followNeeded,
			AgentsCIAttempts:     defaultCIAttempts,
			AgentsAtOnce:         defaultProjectAgentsAtOnce,
			AgentsAnswer:         answerAbove,
			AgentsPlans:          answerPeople,
			AgentsLeadWatch:      true,
			AgentsRelease:        releaseWhoPerson,
			AgentsReleaseMinutes: defaultReleaseWaitMinutes,
			AgentsMonthTokens:    defaultProjectMonthTokens,
			AgentsReviewRounds:   defaultReviewRounds,
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if err := claimKey(ctx, q, proj); err != nil {
			return err
		}
		var last string
		if err := q.Get(ctx, &last, `SELECT COALESCE(MAX(rank), '') FROM projects WHERE workspace_id = ?`, proj.WorkspaceID); err != nil {
			return err
		}
		if proj.Rank, err = nextImportRank("", last); err != nil {
			return err
		}
		if err := q.Insert(ctx, "projects", `id, workspace_id, key, name, description, icon, visibility, next_issue_number, sprints_enabled,
			agent_approval, release_auto, agent_quiet_minutes, agent_take_back, agents_run, agents_rights, agents_build, agents_browser, agents_coauthor,
			build_minutes, build_setup, build_net_list, build_net_hosts, agents_internet, agents_found, agents_new_issues, agents_merge, agents_merge_reviewed,
			agents_follow, agents_stack, agents_ci_attempts, agents_at_once, agents_answer, agents_side, agents_plans, agents_month_tokens,
			agents_reviewer_id, agents_reviewer_set_by, agents_review_rounds, parent_done, archive_after_days, sprints_auto, sprints_auto_by,
			agent_text, standards, dates, dates_since, rank, archived_at, created_at, updated_at`,
			proj.ID, proj.WorkspaceID, proj.Key, proj.Name, proj.Description, proj.Icon, proj.Visibility, nextNum, false,
			false, false, proj.AgentQuietMinutes, false, false, proj.AgentsRights, false, false, false,
			proj.BuildMinutes, "", proj.BuildNetList, proj.BuildNetHostsRaw, proj.AgentsInternet, proj.AgentsFound, proj.AgentsNewIssues, proj.AgentsMerge, proj.AgentsMergeReviewed,
			proj.AgentsFollow, false, proj.AgentsCIAttempts, proj.AgentsAtOnce, proj.AgentsAnswer, false, proj.AgentsPlans, proj.AgentsMonthTokens,
			nil, nil, proj.AgentsReviewRounds, proj.ParentDone, 0, false, nil,
			"", proj.Standards, proj.Dates, nil, proj.Rank, nil, now, now); err != nil {
			return orConflict(err, keyTaken)
		}
		if err := q.Insert(ctx, "spaces", "id, workspace_id, project_id, name, created_at, updated_at",
			store.NewID(), proj.WorkspaceID, proj.ID, proj.Name, now, now); err != nil {
			return err
		}
		if err := addLeads(ctx, q, proj.ID, turn.Actor); err != nil {
			return err
		}
		// Only a workspace manager running in a browser session may add matched people to the project.
		role, err := turn.Service.workspaceRole(ctx, q, turn.Actor, proj.WorkspaceID, canWrite)
		if err != nil {
			return err
		}
		if workspaceLevel(role) == canManage && turn.Actor.Person() == nil {
			members, err := loadWorkspaceMembersForImport(ctx, q, proj.WorkspaceID)
			if err != nil {
				return err
			}
			byID := make(map[string]wsMemberRow, len(members))
			for _, m := range members {
				byID[m.ID] = m
			}
			added := map[string]bool{}
			for _, choice := range stored.Mapping.People {
				if !choice.AddToProject || choice.UserID == "" || added[choice.UserID] {
					continue
				}
				m, ok := byID[choice.UserID]
				if !ok || m.DisabledAt != nil || m.Kind != "human" || workspaceLevel(m.Role) < canWrite {
					continue
				}
				if err := notAName(ctx, q, choice.UserID, itsRole); err != nil {
					continue
				}
				if err := q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')
					ON CONFLICT (project_id, user_id) DO NOTHING`, proj.ID, choice.UserID); err != nil {
					return err
				}
				added[choice.UserID] = true
			}
		}
		if _, err := ts.PutRecord(ctx, ImportRecordInput{
			ProjectID:  proj.ID,
			Kind:       jiraRecordProject,
			ExternalID: st.SourceProjectID,
			LocalID:    proj.ID,
			State:      ImportRecordDone,
			Data:       jiraProjectRecordData{SourceKey: key, TargetKey: proj.Key},
		}); err != nil {
			return err
		}
		// insertEvent writes history only: no notifications, webhooks, automations, or agents.
		if _, err := insertEvent(ctx, q, turn.Actor, projectEvent(proj, "project.created")); err != nil {
			return err
		}
		// Open screens have to learn of the project, or its address shows nothing there.
		if err := turn.Service.announce(ctx, q, turn.Actor, projectEvent(proj, "project.created")); err != nil {
			return err
		}
		st.Phase = jiraRunPhaseSchema
		ts.SetProjectID(proj.ID)
		ts.SetSourceName(projMeta.Name)
		ts.SetTargetKey(proj.Key)
		ts.SetCounts(map[string]ImportCount{"issues": {Done: 0, Total: approx}})
		ts.MarkProgress()
		return ts.SetPlace(st)
	})
	if err != nil {
		if e := (*Error)(nil); errors.As(err, &e) && e.Code == "exists" {
			return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: "key_taken", Err: err}
		}
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) runImportSchemaPhase(ctx context.Context, client *jira.Client, turn *ImportTurn, st *jiraRunState, stored jiraStoredMapping) ImportTurnResult {
	key := turn.Import.SourceKey
	projMeta, err := client.Project(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	fields, err := client.Fields(ctx)
	if err != nil {
		return jiraTurnError(err)
	}
	statusesByType, err := client.ProjectStatuses(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}
	allTypes, err := jiraProjectTypes(ctx, client, j.kind, projMeta)
	if err != nil {
		return jiraTurnError(err)
	}
	priorities, err := client.Priorities(ctx)
	if err != nil {
		return jiraTurnError(err)
	}
	versions, err := client.Versions(ctx, key)
	if err != nil {
		return jiraTurnError(err)
	}

	st.Fields = fields
	st.Special = jira.FindSpecialFields(fields)
	if stored.PointsFieldExplicit {
		st.Special.PointsFieldID = stored.Mapping.PointsField
	} else if stored.Mapping.PointsField != "" {
		st.Special.PointsFieldID = stored.Mapping.PointsField
	}
	if stored.StartDateFieldExplicit {
		st.Special.StartDateFieldID = stored.Mapping.StartDateField
	} else if stored.Mapping.StartDateField != "" {
		st.Special.StartDateFieldID = stored.Mapping.StartDateField
	}

	// Build epic type IDs from dry run if available (important on self-hosted Jira).
	if stored.DryRun != nil {
		for _, dt := range stored.DryRun.Types {
			lvl := dt.Level
			if override, ok := stored.Mapping.Types[dt.ID]; ok {
				lvl = override
			}
			if lvl == jira.TypeLevelEpic {
				st.EpicTypeIDs[dt.ID] = true
			}
		}
	}

	allStatuses := jiraListedStatuses(statusesByType)
	seenStatus := make(map[string]bool, len(allStatuses))
	for _, s := range allStatuses {
		seenStatus[s.ID] = true
	}
	// Include any statuses discovered only on issues during dry run.
	if stored.DryRun != nil {
		for _, ds := range stored.DryRun.Statuses {
			if !ds.Added && ds.ID != "" && !seenStatus[ds.ID] {
				seenStatus[ds.ID] = true
				allStatuses = append(allStatuses, jira.Status{
					ID: ds.ID, Name: ds.Name, StatusCategory: jira.StatusCategory{Key: ds.JiraCategory},
				})
			}
		}
		existingType := map[string]bool{}
		for _, it := range allTypes {
			existingType[it.ID] = true
		}
		for _, dt := range stored.DryRun.Types {
			if dt.ID != "" && !existingType[dt.ID] {
				existingType[dt.ID] = true
				allTypes = append(allTypes, jira.IssueType{
					ID: dt.ID, Name: dt.Name, Subtask: dt.Subtask, HierarchyLevel: dt.HierarchyLevel,
				})
			}
		}
	}

	// Jira was asked again, and can answer something else than for the check.
	if stop := jiraPlanTooLarge(len(allStatuses), len(allTypes), len(versions)); stop != nil {
		return *stop
	}

	for _, p := range priorities {
		pri, _ := jira.MapPriority(p.Name)
		if override, ok := stored.Mapping.Priorities[p.Name]; ok && jira.ValidPriority(override) {
			pri = override
		}
		st.PriorityMap[strings.ToLower(strings.TrimSpace(p.Name))] = pri
	}
	if stored.DryRun != nil {
		for _, dp := range stored.DryRun.Priorities {
			pri := dp.Priority
			if override, ok := stored.Mapping.Priorities[dp.Name]; ok && jira.ValidPriority(override) {
				pri = override
			}
			st.PriorityMap[strings.ToLower(strings.TrimSpace(dp.Name))] = pri
		}
	}

	err = turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		projectID := ts.ProjectID()
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}

		// 1. Statuses
		var mappedStatuses []jira.MappedStatus
		for _, s := range allStatuses {
			cat, known := jira.MapStatusCategory(s)
			if override, ok := stored.Mapping.Statuses[s.ID]; ok && jira.ValidStatusCategory(override) {
				cat = override
			}
			mappedStatuses = append(mappedStatuses, jira.MappedStatus{
				ID: s.ID, Name: s.Name, JiraCategory: s.StatusCategory.Key, Category: cat, UnknownCat: !known,
			})
		}
		slices.SortFunc(mappedStatuses, func(a, b jira.MappedStatus) int {
			if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		mappedStatuses = jira.UniqueStatusNames(mappedStatuses)
		mappedStatuses, _ = jira.EnsureOpenAndDoneStatuses(mappedStatuses)

		var existingStatuses []Status
		if err := q.Select(ctx, &existingStatuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank, id`, projectID); err != nil {
			return err
		}
		takenStatusNames := map[string]bool{}
		slugs := newUniqueSlugs(nil)
		lastStatusRank := ""
		for _, es := range existingStatuses {
			takenStatusNames[strings.ToLower(es.Name)] = true
			slugs.used[es.Slug] = true
			if es.Rank > lastStatusRank {
				lastStatusRank = es.Rank
			}
		}
		statusNames := jira.NewNames(takenStatusNames)
		nowMs := turn.Clock().UnixMilli()
		for _, ms := range mappedStatuses {
			rec, found, err := ts.LookupRecord(ctx, projectID, jiraRecordStatus, ms.ID)
			if err != nil {
				return err
			}
			if found && rec.LocalID != nil && *rec.LocalID != "" {
				var realCat string
				err := q.Get(ctx, &realCat, `SELECT category FROM statuses WHERE id = ? AND project_id = ?`, *rec.LocalID, projectID)
				if err == nil {
					st.StatusLocalIDs[ms.ID] = *rec.LocalID
					st.StatusCats[ms.ID] = realCat
					st.Counts.StatusesExisting++
					continue
				}
				if !store.NotFound(err) {
					return err
				}
			}
			// On a second run, skip synthetic added statuses if the project already has open and done statuses.
			if ms.Added && st.SecondRun {
				continue
			}
			name, _ := statusNames.Unique(ms.KuraName, ms.ID, jira.MaxStatusNameRunes)
			rank, err := nextImportRank("", lastStatusRank)
			if err != nil {
				return err
			}
			lastStatusRank = rank
			status := Status{ID: store.NewID(), ProjectID: projectID, Category: ms.Category, Color: statusColorForCategory(ms.Category), Icon: statusIconForCategory(ms.Category)}
			if err := (StatusInput{Name: &name, Category: &ms.Category}).apply(&status); err != nil {
				return err
			}
			status.Slug = slugs.add(firstNonEmpty(slugify(status.Name), "status"))
			if err := q.Insert(ctx, "statuses", statusColumns, status.ID, status.ProjectID, status.Name, status.Slug, status.Category, status.Color, status.Icon, false, rank); err != nil {
				return err
			}
			if found {
				if err := updateImportRecordLocal(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordStatus, ms.ID, status.ID, nowMs); err != nil {
					return err
				}
			} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordStatus, ExternalID: ms.ID, LocalID: status.ID}); err != nil {
				return err
			}
			st.StatusLocalIDs[ms.ID] = status.ID
			st.StatusCats[ms.ID] = status.Category
			st.Counts.StatusesCreated++
		}
		if err := openAndDone(ctx, q, projectID); err != nil {
			// Ensure project always has open and done statuses.
			hasOpen, hasDone := false, false
			var cur []Status
			if err2 := q.Select(ctx, &cur, `SELECT * FROM statuses WHERE project_id = ?`, projectID); err2 != nil {
				return err2
			}
			for _, cs := range cur {
				if cs.Category == "done" {
					hasDone = true
				} else {
					hasOpen = true
				}
			}
			for _, need := range []struct {
				missing bool
				base    string
				cat     string
			}{{!hasOpen, "Todo", "todo"}, {!hasDone, "Done", "done"}} {
				if !need.missing {
					continue
				}
				name, _ := statusNames.Unique(need.base, need.base, jira.MaxStatusNameRunes)
				rank, err := nextImportRank("", lastStatusRank)
				if err != nil {
					return err
				}
				lastStatusRank = rank
				sid := store.NewID()
				slug := slugs.add(slugify(name))
				if err := q.Insert(ctx, "statuses", statusColumns, sid, projectID, name, slug, need.cat, statusColorForCategory(need.cat), statusIconForCategory(need.cat), false, rank); err != nil {
					return err
				}
				st.Counts.StatusesCreated++
			}
		}
		if defStatus, err := openStatus(ctx, q, projectID); err == nil {
			st.DefaultStatusID = defStatus
		} else {
			return err
		}

		// 2. Issue types
		var mappedTypes []jira.MappedIssueType
		for _, it := range allTypes {
			lvl := jira.MapIssueTypeLevel(j.kind, it, st.EpicTypeIDs)
			if override, ok := stored.Mapping.Types[it.ID]; ok && jira.ValidTypeLevel(override) {
				lvl = override
			}
			mappedTypes = append(mappedTypes, jira.MappedIssueType{
				ID: it.ID, Name: it.Name, Subtask: it.Subtask, HierarchyLevel: it.HierarchyLevel, Level: lvl,
			})
		}
		slices.SortFunc(mappedTypes, func(a, b jira.MappedIssueType) int {
			if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		mappedTypes = jira.UniqueTypeNames(mappedTypes)

		var existingTypes []IssueType
		if err := q.Select(ctx, &existingTypes, `SELECT * FROM issue_types WHERE project_id = ? ORDER BY rank, id`, projectID); err != nil {
			return err
		}
		takenTypeNames := map[string]bool{}
		lastTypeRank := ""
		for _, et := range existingTypes {
			takenTypeNames[strings.ToLower(et.Name)] = true
			if et.Rank > lastTypeRank {
				lastTypeRank = et.Rank
			}
		}
		typeNames := jira.NewNames(takenTypeNames)
		for _, mt := range mappedTypes {
			rec, found, err := ts.LookupRecord(ctx, projectID, jiraRecordType, mt.ID)
			if err != nil {
				return err
			}
			if found && rec.LocalID != nil && *rec.LocalID != "" {
				var realLevel string
				err := q.Get(ctx, &realLevel, `SELECT level FROM issue_types WHERE id = ? AND project_id = ?`, *rec.LocalID, projectID)
				if err == nil {
					st.TypeLocalIDs[mt.ID] = *rec.LocalID
					st.TypeLevels[mt.ID] = realLevel
					st.Counts.TypesExisting++
					continue
				}
				if !store.NotFound(err) {
					return err
				}
			}
			name, _ := typeNames.Unique(mt.KuraName, mt.ID, jira.MaxTypeNameRunes)
			rank, err := nextImportRank("", lastTypeRank)
			if err != nil {
				return err
			}
			lastTypeRank = rank
			t := IssueType{ID: store.NewID(), ProjectID: projectID, Level: mt.Level, Icon: typeIconForLevel(mt.Level)}
			if err := (TypeInput{Name: &name, Level: &mt.Level}).apply(&t); err != nil {
				return err
			}
			if err := q.Insert(ctx, "issue_types", typeColumns, t.ID, projectID, t.Name, t.Icon, t.Level, nil, rank); err != nil {
				return err
			}
			if found {
				if err := updateImportRecordLocal(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordType, mt.ID, t.ID, nowMs); err != nil {
					return err
				}
			} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordType, ExternalID: mt.ID, LocalID: t.ID}); err != nil {
				return err
			}
			st.TypeLocalIDs[mt.ID] = t.ID
			st.TypeLevels[mt.ID] = t.Level
			st.Counts.TypesCreated++
		}
		if err := hasStandardType(ctx, q, projectID); err != nil {
			return err
		}
		if err := q.Get(ctx, &st.DefaultTypeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard' ORDER BY rank, id LIMIT 1`, projectID); err != nil {
			return err
		}

		// 3. Pre-create known custom fields that had values in the dry run (others are created lazily if encountered).
		if stored.DryRun != nil {
			for _, cf := range stored.DryRun.CustomFields {
				if cf.Mode == jira.FieldModeUnsupported {
					continue
				}
				if _, _, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, cf.ID, cf.KuraName, cf.KuraType, nowMs); err != nil {
					return err
				}
			}
			if stored.DryRun.HasResolution {
				if _, _, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyRes, jira.ReservedResFld, "select", nowMs); err != nil {
					return err
				}
			}
			if stored.DryRun.HasComponents {
				if _, _, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyComp, jira.ReservedCompFld, "multi_select", nowMs); err != nil {
					return err
				}
			}
			if stored.DryRun.HasOrigEst {
				if _, _, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyOrigEst, jira.ReservedOrigEstFld, "number", nowMs); err != nil {
					return err
				}
			}
		}

		// 4. Releases (versions)
		releases := make([]jira.MappedRelease, 0, len(versions))
		for _, v := range versions {
			releases = append(releases, jira.MapVersion(v))
		}
		slices.SortFunc(releases, func(a, b jira.MappedRelease) int {
			if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		releases = jira.UniqueReleaseNames(releases)
		var existingReleases []struct {
			Name string `db:"name"`
			Rank string `db:"rank"`
		}
		if err := q.Select(ctx, &existingReleases, `SELECT name, rank FROM releases WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		takenRelNames := map[string]bool{}
		lastRelRank := ""
		for _, er := range existingReleases {
			takenRelNames[strings.ToLower(er.Name)] = true
			if er.Rank > lastRelRank {
				lastRelRank = er.Rank
			}
		}
		releaseNames := jira.NewNames(takenRelNames)
		for _, rel := range releases {
			rec, found, err := ts.LookupRecord(ctx, projectID, jiraRecordRelease, rel.ID)
			if err != nil {
				return err
			}
			if found && rec.LocalID != nil && *rec.LocalID != "" {
				var existsID string
				err := q.Get(ctx, &existsID, `SELECT id FROM releases WHERE id = ? AND project_id = ?`, *rec.LocalID, projectID)
				if err == nil {
					st.ReleaseLocalIDs[rel.ID] = *rec.LocalID
					st.Counts.ReleasesExisting++
					continue
				}
				if !store.NotFound(err) {
					return err
				}
			}
			name, _ := releaseNames.Unique(rel.Name, rel.ID, jira.MaxReleaseNameRunes)
			rank, err := nextImportRank("", lastRelRank)
			if err != nil {
				return err
			}
			lastRelRank = rank
			r := Release{ID: store.NewID(), ProjectID: projectID, State: "planned"}
			notes := rel.Notes
			if err := (ReleaseInput{Name: &name, Notes: &notes, ReleaseDate: rel.ReleaseDate, State: &rel.State}).apply(&r); err != nil {
				return err
			}
			if r.State == "released" && r.ReleaseDate != nil {
				if tsMs, ok := jira.ParseJiraTime(*r.ReleaseDate); ok {
					r.ReleasedAt = &tsMs
				}
			}
			if err := q.Insert(ctx, "releases", "id, project_id, name, notes, state, release_date, released_at, rank, created_at",
				r.ID, projectID, r.Name, r.Notes, r.State, r.ReleaseDate, r.ReleasedAt, rank, nowMs); err != nil {
				return err
			}
			if found {
				if err := updateImportRecordLocal(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordRelease, rel.ID, r.ID, nowMs); err != nil {
					return err
				}
			} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordRelease, ExternalID: rel.ID, LocalID: r.ID}); err != nil {
				return err
			}
			st.ReleaseLocalIDs[rel.ID] = r.ID
			st.Counts.ReleasesCreated++
		}

		// 5. Known sprints from dry run (newly discovered sprints are created during the issues phase).
		if stored.DryRun != nil && len(stored.DryRun.Sprints) > 0 {
			for _, sp := range stored.DryRun.Sprints {
				if _, err := ensureJiraSprint(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, sp, nowMs); err != nil {
					return err
				}
			}
		}

		st.Phase = jiraRunPhaseIssues
		ts.MarkProgress()
		return ts.SetPlace(st)
	})
	if err != nil {
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func statusColorForCategory(cat string) string {
	switch cat {
	case "backlog":
		return "gray"
	case "in_progress":
		return "amber"
	case "done":
		return "green"
	default:
		return "blue"
	}
}

func statusIconForCategory(cat string) string {
	switch cat {
	case "backlog":
		return "circle-dashed"
	case "in_progress":
		return "circle-dot"
	case "done":
		return "circle-check"
	default:
		return "circle"
	}
}

func typeIconForLevel(level string) string {
	switch level {
	case "epic":
		return "zap"
	case "subtask":
		return "list-tree"
	default:
		return "square-check"
	}
}

func ensureJiraCustomField(ctx context.Context, q *store.Q, ts *ImportTurnState, source, site, projectID string, st *jiraRunState, extID, preferredName, kuraType string, nowMs int64) (string, string, error) {
	if existing := st.FieldLocalIDs[extID]; existing != "" {
		if realType := st.FieldTypes[extID]; realType != "" {
			return existing, realType, nil
		}
		var realType string
		if err := q.Get(ctx, &realType, `SELECT type FROM custom_fields WHERE id = ? AND project_id = ?`, existing, projectID); err == nil {
			st.FieldTypes[extID] = realType
			return existing, realType, nil
		} else if !store.NotFound(err) {
			return "", "", err
		}
		delete(st.FieldLocalIDs, extID)
		delete(st.FieldTypes, extID)
	}
	rec, found, err := ts.LookupRecord(ctx, projectID, jiraRecordField, extID)
	if err != nil {
		return "", "", err
	}
	if found && rec.LocalID != nil && *rec.LocalID != "" {
		var realType string
		err := q.Get(ctx, &realType, `SELECT type FROM custom_fields WHERE id = ? AND project_id = ?`, *rec.LocalID, projectID)
		if err == nil {
			st.FieldLocalIDs[extID] = *rec.LocalID
			st.FieldTypes[extID] = realType
			st.Counts.FieldsExisting++
			return *rec.LocalID, realType, nil
		}
		if !store.NotFound(err) {
			return "", "", err
		}
	}
	var existing []struct {
		Name string `db:"name"`
		Rank string `db:"rank"`
	}
	if err := q.Select(ctx, &existing, `SELECT name, rank FROM custom_fields WHERE project_id = ?`, projectID); err != nil {
		return "", "", err
	}
	taken := make(map[string]bool, len(existing))
	lastRank := ""
	for _, ef := range existing {
		taken[strings.ToLower(ef.Name)] = true
		if ef.Rank > lastRank {
			lastRank = ef.Rank
		}
	}
	name, _ := jira.UniqueName(preferredName, extID, jira.MaxFieldNameRunes, taken)
	rank, err := nextImportRank("", lastRank)
	if err != nil {
		return "", "", err
	}
	id := store.NewID()
	if err := q.Insert(ctx, "custom_fields", "id, project_id, name, type, options, hidden_options, default_value, required, rank",
		id, projectID, name, kuraType, "[]", "[]", nil, false, rank); err != nil {
		return "", "", err
	}
	if found {
		if err := updateImportRecordLocal(ctx, q, projectID, source, site, jiraRecordField, extID, id, nowMs); err != nil {
			return "", "", err
		}
	} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordField, ExternalID: extID, LocalID: id}); err != nil {
		return "", "", err
	}
	st.FieldLocalIDs[extID] = id
	st.FieldTypes[extID] = kuraType
	st.Counts.FieldsCreated++
	return id, kuraType, nil
}

func ensureJiraSprint(ctx context.Context, q *store.Q, ts *ImportTurnState, source, site, projectID string, st *jiraRunState, sp jira.MappedSprint, nowMs int64) (string, error) {
	sidKey := strconv.FormatInt(sp.ID, 10)
	st.SprintMeta[sidKey] = sp
	if existing := st.SprintLocalIDs[sidKey]; existing != "" {
		return existing, nil
	}
	rec, found, err := ts.LookupRecord(ctx, projectID, jiraRecordSprint, sidKey)
	if err != nil {
		return "", err
	}
	if found && rec.LocalID != nil && *rec.LocalID != "" {
		var existsID string
		err := q.Get(ctx, &existsID, `SELECT id FROM sprints WHERE id = ? AND project_id = ?`, *rec.LocalID, projectID)
		if err == nil {
			st.SprintLocalIDs[sidKey] = *rec.LocalID
			st.Counts.SprintsExisting++
			return *rec.LocalID, nil
		}
		if !store.NotFound(err) {
			return "", err
		}
	}
	state := sp.State
	if state == "active" {
		var hasActive bool
		if err := q.Get(ctx, &hasActive, `SELECT EXISTS (SELECT 1 FROM sprints WHERE project_id = ? AND state = 'active')`, projectID); err != nil {
			return "", err
		}
		if hasActive {
			state = "planned"
			st.Counts.DemotedSprints++
			if _, err := ts.AddNote(ctx, "sprint_demoted", sidKey, "Sprint was set to planned because another sprint is already active", map[string]any{"name": sp.Name}); err != nil {
				return "", err
			}
		}
	}
	var lastRank string
	if err := q.Get(ctx, &lastRank, `SELECT COALESCE(MAX(rank), '') FROM sprints WHERE project_id = ?`, projectID); err != nil {
		return "", err
	}
	rank, err := nextImportRank("", lastRank)
	if err != nil {
		return "", err
	}
	name, _ := jira.ClampRunes(sp.Name, jira.MaxSprintNameRunes)
	if name == "" {
		name = "Sprint " + sidKey
	}
	goal := sp.Goal
	if len(goal) > 2000 {
		goal = truncateUTF8String(goal, 2000)
	}
	startDate, endDate := sp.StartDate, sp.EndDate
	if startDate != nil && endDate != nil && *startDate > *endDate {
		endDate = nil
	}
	sprint := Sprint{ID: store.NewID(), ProjectID: projectID, State: state}
	if err := (SprintInput{Name: &name, Goal: &goal, StartDate: startDate, EndDate: endDate}).apply(&sprint); err != nil {
		// Fall back without dates if Jira supplied an out-of-range span (> 1 year).
		if err2 := (SprintInput{Name: &name, Goal: &goal}).apply(&sprint); err2 != nil {
			return "", err2
		}
	}
	var startedAt, closedAt *int64
	if state == "active" || state == "closed" {
		if sp.ActivatedDate != "" {
			if tsMs, ok := jira.ParseJiraTime(sp.ActivatedDate); ok {
				startedAt = &tsMs
			}
		}
		if startedAt == nil && sprint.StartDate != nil {
			if tsMs, ok := jira.ParseJiraTime(*sprint.StartDate); ok {
				startedAt = &tsMs
			}
		}
	}
	if state == "closed" {
		if sp.CompleteDate != "" {
			if tsMs, ok := jira.ParseJiraTime(sp.CompleteDate); ok {
				closedAt = &tsMs
			}
		}
		if closedAt == nil && sprint.EndDate != nil {
			if tsMs, ok := jira.ParseJiraTime(*sprint.EndDate); ok {
				closedAt = &tsMs
			}
		}
		if closedAt == nil {
			closedAt = &nowMs
		}
	}
	if err := q.Insert(ctx, "sprints", "id, project_id, name, goal, state, start_date, end_date, started_at, closed_at, rank, created_at",
		sprint.ID, projectID, sprint.Name, sprint.Goal, sprint.State, sprint.StartDate, sprint.EndDate, startedAt, closedAt, rank, nowMs); err != nil {
		return "", err
	}
	if err := q.Exec(ctx, `UPDATE projects SET sprints_enabled = TRUE WHERE id = ? AND NOT sprints_enabled`, projectID); err != nil {
		return "", err
	}
	if found {
		if err := updateImportRecordLocal(ctx, q, projectID, source, site, jiraRecordSprint, sidKey, sprint.ID, nowMs); err != nil {
			return "", err
		}
	} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordSprint, ExternalID: sidKey, LocalID: sprint.ID}); err != nil {
		return "", err
	}
	st.SprintLocalIDs[sidKey] = sprint.ID
	st.Counts.SprintsCreated++
	return sprint.ID, nil
}

func (j *jiraImportSource) runImportIssuesPhase(ctx context.Context, client *jira.Client, turn *ImportTurn, st *jiraRunState, stored jiraStoredMapping) ImportTurnResult {
	fieldByID := make(map[string]jira.Field, len(st.Fields))
	for _, f := range st.Fields {
		fieldByID[f.ID] = f
	}
	reqFields := slices.Clone(jiraIssueFields)
	seenField := make(map[string]bool, len(reqFields))
	for _, f := range reqFields {
		seenField[f] = true
	}
	for _, f := range st.Fields {
		if f.Custom && f.ID != "" && !seenField[f.ID] {
			seenField[f.ID] = true
			reqFields = append(reqFields, f.ID)
		}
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
				// Cloud nextPageToken expired: restart from the beginning; import_records skips everything already written.
				st.TokenRestarts++
				st.Cursor = jira.Cursor{}
				if txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
					ts.MarkProgress()
					return ts.SetPlace(st)
				}); txErr != nil {
					return jiraTurnError(txErr)
				}
				continue
			}
			if kind == jira.ErrTooLarge && len(page.Issues) > 0 {
				stubKey := page.Issues[0].Key
				stubExtID := firstNonEmpty(page.Issues[0].ID, "key:"+strings.ToUpper(stubKey))
				st.Cursor = page.Next
				if page.IsLast {
					st.Phase = jiraRunPhaseLinks
				}
				txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
					rec, found, err := ts.LookupRecord(ctx, ts.ProjectID(), jiraRecordIssue, stubExtID)
					if err != nil {
						return err
					}
					if !found {
						if _, err := ts.PutRecord(ctx, ImportRecordInput{
							Kind: jiraRecordIssue, ExternalID: stubExtID, State: ImportRecordSkipped,
							Data: jiraIssueRecordData{Key: stubKey, Reason: "too_large", RunID: turn.Import.ID, CheckedRunID: turn.Import.ID},
						}); err != nil {
							return err
						}
						st.Counts.JiraIssues++
						st.Counts.TooLargeIssues++
						if _, err := ts.AddNote(ctx, "issue_too_large", stubKey, "Issue exceeded the 32 MiB JSON limit and was left out", nil); err != nil {
							return err
						}
					} else if rec.State == ImportRecordSkipped {
						var recData jiraIssueRecordData
						_ = json.Unmarshal(rec.Data, &recData)
						if !jiraIssueCheckedThisRun(recData, turn.Import.ID) && !st.SeenInPage[stubExtID] {
							st.SeenInPage[stubExtID] = true
							recData.Key = stubKey
							recData.Reason = "too_large"
							recData.CheckedRunID = turn.Import.ID
							if err := updateImportRecordDataByID(ctx, q, rec.ID, recData, turn.Clock().UnixMilli()); err != nil {
								return err
							}
							st.Counts.JiraIssues++
							st.Counts.TooLargeIssues++
							if _, err := ts.AddNote(ctx, "issue_too_large", stubKey, "Issue exceeded the 32 MiB JSON limit and was left out", nil); err != nil {
								return err
							}
						}
					}
					ts.SetCounts(map[string]ImportCount{"issues": {Done: st.Counts.JiraIssues, Total: max(st.ApproxTotal, st.Counts.JiraIssues)}})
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

		for _, iss := range page.Issues {
			if ctx.Err() != nil {
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			}
			if res := j.importOneIssue(ctx, client, turn, st, stored, fieldByID, iss); res.Outcome != ImportOutcomeContinue {
				return res
			}
			if turn.Service.onImportStep != nil {
				turn.Service.onImportStep("jira:issue", turn.Import.ID)
			}
			if st.LimitIssuesHit || st.LimitItemsHit {
				break
			}
		}

		st.Cursor = page.Next
		clear(st.SeenInPage)
		if page.IsLast || st.LimitIssuesHit || st.LimitItemsHit {
			st.Phase = jiraRunPhaseLinks
		}
		if txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			ts.SetCounts(map[string]ImportCount{"issues": {Done: st.Counts.JiraIssues, Total: max(st.ApproxTotal, st.Counts.JiraIssues)}})
			ts.MarkProgress()
			return ts.SetPlace(st)
		}); txErr != nil {
			return jiraTurnError(txErr)
		}
		if st.Phase != jiraRunPhaseIssues {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) importOneIssue(
	ctx context.Context,
	client *jira.Client,
	turn *ImportTurn,
	st *jiraRunState,
	stored jiraStoredMapping,
	fieldByID map[string]jira.Field,
	iss jira.Issue,
) ImportTurnResult {
	projectID := deref(turn.Import.ProjectID)
	upperKey := strings.ToUpper(strings.TrimSpace(iss.Key))
	issueExtID := firstNonEmpty(iss.ID, "key:"+upperKey)

	// Check existing record before fetching comments/worklogs/remote links.
	var existingRec ImportRecord
	var found bool
	if err := turn.Service.DB.ReadTx(ctx, func(q *store.Q) error {
		var row importRecordRow
		err := q.Get(ctx, &row, `SELECT `+importRecordColumns+` FROM import_records
			WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ?`,
			projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordIssue, issueExtID)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		existingRec, found = row.view(), true
		return nil
	}); err != nil {
		return jiraTurnError(err)
	}

	wasSkipped := false
	if found {
		var recData jiraIssueRecordData
		_ = json.Unmarshal(existingRec.Data, &recData)
		if existingRec.State == ImportRecordSkipped {
			if jiraIssueCheckedThisRun(recData, turn.Import.ID) || st.SeenInPage[issueExtID] {
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			}
			wasSkipped = true
		} else {
			var updatedRaw string
			decodeField(iss.Fields, "updated", &updatedRaw)
			updatedMs, _ := jira.ParseJiraTime(updatedRaw)
			if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
				// Skip if this issue was already written or evaluated in this run (resume after mid-page stop or token restart).
				if jiraIssueCheckedThisRun(recData, turn.Import.ID) || st.SeenInPage[issueExtID] {
					return nil
				}
				st.SeenInPage[issueExtID] = true
				recData.CheckedRunID = turn.Import.ID
				if err := updateImportRecordDataByID(ctx, q, existingRec.ID, recData, turn.Clock().UnixMilli()); err != nil {
					return err
				}
				st.Counts.JiraIssues++
				var deletedAt *int64
				err := q.Get(ctx, &deletedAt, `SELECT deleted_at FROM issues WHERE id = ?`, deref(existingRec.LocalID))
				if store.NotFound(err) || deletedAt != nil {
					st.Counts.DeletedHere++
					if _, err := ts.AddNote(ctx, "issue_deleted_here", iss.Key, "Issue was deleted in Kura and was not recreated", nil); err != nil {
						return err
					}
				} else if err != nil {
					return err
				} else {
					st.Counts.ExistingIssues++
				}
				if updatedMs > 0 && recData.UpdatedMs > 0 && updatedMs > recData.UpdatedMs {
					st.Counts.ChangedSince++
					if _, err := ts.AddNote(ctx, "issue_changed_since", iss.Key, "Issue changed in Jira after it was imported; Kura copy was left unchanged", nil); err != nil {
						return err
					}
				}
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}
	}

	maxIssues, maxItems := turn.Service.jiraImportLimits()
	if st.Counts.JiraIssues >= maxIssues {
		st.LimitIssuesHit = true
		if !st.LimitIssuesNoted {
			if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
				if st.LimitIssuesNoted {
					return nil
				}
				st.LimitIssuesNoted = true
				if _, err := ts.AddNote(ctx, "issues_limit", turn.Import.SourceKey, "Import stopped at the "+strconv.FormatInt(maxIssues, 10)+" issue limit; remaining issues were left out", nil); err != nil {
					return err
				}
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
		}
		return ImportTurnResult{Outcome: ImportOutcomeContinue}
	}

	// Restricted issue: never read or store title, text, comments, worklogs, files, links, or people.
	if jira.IsRestrictedIssue(iss.Fields) {
		if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			if wasSkipped {
				var recData jiraIssueRecordData
				_ = json.Unmarshal(existingRec.Data, &recData)
				if jiraIssueCheckedThisRun(recData, turn.Import.ID) || st.SeenInPage[issueExtID] {
					return nil
				}
				st.SeenInPage[issueExtID] = true
				recData.Key = iss.Key
				recData.Reason = "restricted"
				recData.CheckedRunID = turn.Import.ID
				if err := updateImportRecordDataByID(ctx, q, existingRec.ID, recData, turn.Clock().UnixMilli()); err != nil {
					return err
				}
			} else {
				inserted, err := ts.PutRecord(ctx, ImportRecordInput{
					ProjectID: projectID, Kind: jiraRecordIssue, ExternalID: issueExtID, State: ImportRecordSkipped,
					Data: jiraIssueRecordData{Key: iss.Key, Reason: "restricted", RunID: turn.Import.ID, CheckedRunID: turn.Import.ID},
				})
				if err != nil {
					return err
				}
				if !inserted {
					return nil
				}
				st.SeenInPage[issueExtID] = true
			}
			st.Counts.JiraIssues++
			st.Counts.RestrictedIssues++
			if _, err := ts.AddNote(ctx, "restricted_issue", iss.Key, "Restricted issue left out", nil); err != nil {
				return err
			}
			return ts.SetPlace(st)
		}); err != nil {
			return jiraTurnError(err)
		}
		return ImportTurnResult{Outcome: ImportOutcomeContinue}
	}

	// Fetch variable-size child lists and any unknown sprints BEFORE opening the issue transaction.
	var commentPage jira.CommentPage
	decodeField(iss.Fields, "comment", &commentPage)
	comments, err := client.RemainingComments(ctx, iss.Key, commentPage)
	if err != nil {
		return j.handleSkippedIssueFetch(ctx, turn, st, projectID, issueExtID, iss.Key, err, "comment list", wasSkipped, existingRec)
	}
	var worklogPage jira.WorklogPage
	decodeField(iss.Fields, "worklog", &worklogPage)
	worklogs, err := client.RemainingWorklogs(ctx, iss.Key, worklogPage)
	if err != nil {
		return j.handleSkippedIssueFetch(ctx, turn, st, projectID, issueExtID, iss.Key, err, "work log list", wasSkipped, existingRec)
	}
	remoteLinks, err := client.RemoteLinks(ctx, iss.Key)
	if err != nil && jira.KindOf(err) != jira.ErrNotFound {
		return jiraTurnError(err)
	}

	var issueSprintIDs []int64
	var fetchedSprints []jira.MappedSprint
	var missingSprintsNow []int64
	if st.Special.SprintFieldID != "" {
		if raw, ok := iss.Fields[st.Special.SprintFieldID]; ok {
			ids, embedded := jira.SprintIDsFromRaw(raw)
			issueSprintIDs = ids
			embByID := map[int64]jira.Sprint{}
			for _, sp := range embedded {
				embByID[sp.ID] = sp
			}
			for _, sid := range ids {
				sidKey := strconv.FormatInt(sid, 10)
				if _, known := st.SprintMeta[sidKey]; known || st.MissingSprintIDs[sidKey] {
					continue
				}
				if sp, ok := embByID[sid]; ok {
					fetchedSprints = append(fetchedSprints, jira.MapSprint(sp))
					continue
				}
				sp, err := client.Sprint(ctx, sid)
				if err != nil {
					if jira.KindOf(err) == jira.ErrNotFound {
						missingSprintsNow = append(missingSprintsNow, sid)
						continue
					}
					return jiraTurnError(err)
				}
				fetchedSprints = append(fetchedSprints, jira.MapSprint(sp))
			}
		}
	}

	if stop := jiraIssueTooLarge(st, iss.Fields); stop != nil {
		return *stop
	}

	// Commit this entire issue (fields, labels, releases, comments, worklogs, web links, waiting parent/links, import_records) in ONE transaction.
	err = turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		curRec, exists, err := ts.LookupRecord(ctx, projectID, jiraRecordIssue, issueExtID)
		if err != nil {
			return err
		}
		if exists && curRec.State == ImportRecordDone {
			return nil
		}
		wasSkippedInDB := exists && curRec.State == ImportRecordSkipped

		var proj Project
		if err := q.Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
			return err
		}
		role, err := turn.Service.workspaceRole(ctx, q, turn.Actor, proj.WorkspaceID, canWrite)
		if err != nil {
			return err
		}
		managed := workspaceLevel(role) == canManage && turn.Actor.Person() == nil

		credit, peopleMap, err := buildJiraCredit(ctx, q, proj.WorkspaceID, turn.Actor, managed, stored)
		if err != nil {
			return err
		}
		aud, err := turn.Service.audience(ctx, q, proj.WorkspaceID, projectID)
		if err != nil {
			return err
		}

		nowMs := turn.Clock().UnixMilli()
		st.Counts.JiraIssues++

		// Mark missing sprints discovered during fetch.
		for _, sid := range missingSprintsNow {
			sidKey := strconv.FormatInt(sid, 10)
			st.MissingSprintIDs[sidKey] = true
			if _, err := ts.AddNote(ctx, "sprint_missing", sidKey, "Sprint returned 404 from Jira Agile API", nil); err != nil {
				return err
			}
		}
		for _, ms := range fetchedSprints {
			if _, err := ensureJiraSprint(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, ms, nowMs); err != nil {
				return err
			}
		}

		// Issue type (create lazily if new since schema phase).
		var it jira.IssueType
		decodeField(iss.Fields, "issuetype", &it)
		typeID := st.DefaultTypeID
		typeLevel := jira.TypeLevelStandard
		if it.ID != "" {
			if tid := st.TypeLocalIDs[it.ID]; tid != "" {
				typeID = tid
				typeLevel = firstNonEmpty(st.TypeLevels[it.ID], jira.TypeLevelStandard)
			} else {
				lvl := jira.MapIssueTypeLevel(j.kind, it, st.EpicTypeIDs)
				if override, ok := stored.Mapping.Types[it.ID]; ok && jira.ValidTypeLevel(override) {
					lvl = override
				}
				var existingNames []string
				if err := q.Select(ctx, &existingNames, `SELECT name FROM issue_types WHERE project_id = ?`, projectID); err != nil {
					return err
				}
				taken := map[string]bool{}
				for _, n := range existingNames {
					taken[strings.ToLower(n)] = true
				}
				name, _ := jira.UniqueName(it.Name, it.ID, jira.MaxTypeNameRunes, taken)
				var lastRank string
				if err := q.Get(ctx, &lastRank, `SELECT COALESCE(MAX(rank), '') FROM issue_types WHERE project_id = ?`, projectID); err != nil {
					return err
				}
				rank, err := nextImportRank("", lastRank)
				if err != nil {
					return err
				}
				t := IssueType{ID: store.NewID(), ProjectID: projectID, Level: lvl, Icon: typeIconForLevel(lvl)}
				if err := (TypeInput{Name: &name, Level: &lvl}).apply(&t); err != nil {
					return err
				}
				if err := q.Insert(ctx, "issue_types", typeColumns, t.ID, projectID, t.Name, t.Icon, t.Level, nil, rank); err != nil {
					return err
				}
				if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordType, ExternalID: it.ID, LocalID: t.ID}); err != nil {
					return err
				}
				st.TypeLocalIDs[it.ID] = t.ID
				st.TypeLevels[it.ID] = lvl
				st.Counts.TypesCreated++
				typeID, typeLevel = t.ID, lvl
			}
		}
		_ = typeLevel

		// Status (create lazily if new since schema phase).
		var statusObj jira.Status
		decodeField(iss.Fields, "status", &statusObj)
		statusID := st.DefaultStatusID
		statusCat := jira.StatusCategoryTodo
		if statusObj.ID != "" {
			if sid := st.StatusLocalIDs[statusObj.ID]; sid != "" {
				statusID = sid
				statusCat = firstNonEmpty(st.StatusCats[statusObj.ID], jira.StatusCategoryTodo)
			} else {
				cat, _ := jira.MapStatusCategory(statusObj)
				if override, ok := stored.Mapping.Statuses[statusObj.ID]; ok && jira.ValidStatusCategory(override) {
					cat = override
				}
				var existing []struct {
					Name string `db:"name"`
					Slug string `db:"slug"`
					Rank string `db:"rank"`
				}
				if err := q.Select(ctx, &existing, `SELECT name, slug, rank FROM statuses WHERE project_id = ?`, projectID); err != nil {
					return err
				}
				taken := map[string]bool{}
				var slugs []string
				lastRank := ""
				for _, es := range existing {
					taken[strings.ToLower(es.Name)] = true
					slugs = append(slugs, es.Slug)
					if es.Rank > lastRank {
						lastRank = es.Rank
					}
				}
				name, _ := jira.UniqueName(statusObj.Name, statusObj.ID, jira.MaxStatusNameRunes, taken)
				rank, err := nextImportRank("", lastRank)
				if err != nil {
					return err
				}
				sRow := Status{ID: store.NewID(), ProjectID: projectID, Category: cat, Color: statusColorForCategory(cat), Icon: statusIconForCategory(cat)}
				if err := (StatusInput{Name: &name, Category: &cat}).apply(&sRow); err != nil {
					return err
				}
				sRow.Slug = unique(firstNonEmpty(slugify(sRow.Name), "status"), slugs)
				if err := q.Insert(ctx, "statuses", statusColumns, sRow.ID, projectID, sRow.Name, sRow.Slug, sRow.Category, sRow.Color, sRow.Icon, false, rank); err != nil {
					return err
				}
				if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordStatus, ExternalID: statusObj.ID, LocalID: sRow.ID}); err != nil {
					return err
				}
				st.StatusLocalIDs[statusObj.ID] = sRow.ID
				st.StatusCats[statusObj.ID] = cat
				st.Counts.StatusesCreated++
				statusID, statusCat = sRow.ID, cat
			}
		}

		// Priority.
		var priObj jira.Priority
		decodeField(iss.Fields, "priority", &priObj)
		priority := jira.PriorityNone
		if priObj.Name != "" {
			if p, ok := st.PriorityMap[strings.ToLower(strings.TrimSpace(priObj.Name))]; ok {
				priority = p
			} else {
				priority, _ = jira.MapPriority(priObj.Name)
			}
		}

		// Issue number: preserve Jira number and gaps; allocate next free number on collision.
		jiraNum, hasNum := jira.ParseIssueNumber(iss.Key)
		assignedNum := jiraNum
		renumbered := false
		if !hasNum || jiraNum > math.MaxInt32 {
			assignedNum, err = allocateFreeIssueNumber(ctx, q, projectID)
			if err != nil {
				return err
			}
			renumbered = true
		} else {
			taken, err := issueNumberTaken(ctx, q, projectID, jiraNum)
			if err != nil {
				return err
			}
			if taken {
				assignedNum, err = allocateFreeIssueNumber(ctx, q, projectID)
				if err != nil {
					return err
				}
				renumbered = true
			} else {
				if err := raiseNextIssueNumber(ctx, q, projectID, jiraNum+1); err != nil {
					return err
				}
			}
		}
		kuraKey := issueKey(proj.Key, assignedNum)
		if renumbered {
			st.Counts.RenumberedIssues++
			if _, err := ts.AddNote(ctx, "issue_renumbered", iss.Key, "Jira key "+iss.Key+" received Kura key "+kuraKey+" because number "+strconv.FormatInt(jiraNum, 10)+" was already used", map[string]any{
				"jira_key": iss.Key, "kura_key": kuraKey, "jira_number": jiraNum, "kura_number": assignedNum,
			}); err != nil {
				return err
			}
		}

		// Title, description, environment, overflow fields.
		var summary string
		decodeField(iss.Fields, "summary", &summary)
		title, titleTrunc := jira.ClampRunes(strings.Join(strings.Fields(summary), " "), jira.MaxIssueTitleRunes)
		if title == "" {
			title, _ = jira.ClampRunes(iss.Key, jira.MaxIssueTitleRunes)
		}
		if titleTrunc {
			st.Counts.TitlesTooLong++
			if _, err := ts.AddNote(ctx, "title_too_long", iss.Key, "Issue title exceeded 300 characters and was trimmed", nil); err != nil {
				return err
			}
		}

		var visFileRefs, resFileRefs []jira.TextFileRef
		var descParts []string
		descTruncated := false
		if raw, ok := iss.Fields["description"]; ok {
			res := jira.ExtractRawText(j.kind, raw)
			visFileRefs = append(visFileRefs, res.Files...)
			if res.Truncated {
				descTruncated = true
			}
			if res.DepthExceeded {
				st.Counts.TextDepthExceeded++
			}
			if strings.TrimSpace(res.Markdown) != "" {
				descParts = append(descParts, res.Markdown)
			}
		}
		if raw, ok := iss.Fields["environment"]; ok {
			res := jira.ExtractRawText(j.kind, raw)
			visFileRefs = append(visFileRefs, res.Files...)
			if res.Truncated {
				descTruncated = true
			}
			if res.DepthExceeded {
				st.Counts.TextDepthExceeded++
			}
			if strings.TrimSpace(res.Markdown) != "" {
				descParts = append(descParts, "## Environment\n\n"+res.Markdown)
			}
		}

		// Collect custom field values (defer inserting until the issue row exists).
		type pendingFieldVal struct {
			fieldID string
			val     any
		}
		var fieldVals []pendingFieldVal
		sortedFieldIDs := slices.Sorted(maps.Keys(iss.Fields))
		for _, fid := range sortedFieldIDs {
			f, ok := fieldByID[fid]
			if !ok || !f.Custom {
				continue
			}
			if fid == st.Special.SprintFieldID || fid == st.Special.EpicLinkFieldID || fid == st.Special.RankFieldID ||
				fid == st.Special.PointsFieldID || fid == st.Special.StartDateFieldID {
				continue
			}
			raw := iss.Fields[fid]
			kuraType, mode, supported := jira.MapCustomFieldKind(f)
			if !supported {
				continue
			}
			empty, overflow, textRes, opts := jira.ExtractCustomFieldValue(j.kind, f, mode, raw)
			if empty {
				continue
			}
			visFileRefs = append(visFileRefs, textRes.Files...)
			if !overflow {
				// Only the description and comments get links to files later.
				textRes.Markdown = jira.PlainFileLinks(textRes.Markdown)
			}
			if textRes.Truncated {
				descTruncated = true
			}
			if textRes.DepthExceeded {
				st.Counts.TextDepthExceeded++
			}
			if overflow {
				st.Counts.FieldOverflows++
				descParts = append(descParts, "## "+f.Name+"\n\n"+textRes.Markdown)
				if _, err := ts.AddNote(ctx, "field_text_overflow", iss.Key, "Custom field "+f.Name+" exceeded 5,000 bytes and moved to description", nil); err != nil {
					return err
				}
				continue
			}
			localFID, actualType, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, fid, f.Name, kuraType, nowMs)
			if err != nil {
				return err
			}
			val, ok := jiraCustomFieldValue(kuraType, textRes, opts, raw)
			if !ok {
				continue
			}
			val, ok = adaptJiraFieldValue(actualType, kuraType, val)
			if !ok {
				if _, err := ts.AddNote(ctx, "field_type_changed", iss.Key, "Custom field "+f.Name+" has type "+actualType+" in Kura; value was skipped", nil); err != nil {
					return err
				}
				continue
			}
			if actualType == "select" || actualType == "multi_select" {
				val, err = mergeFieldOptions(ctx, q, ts, localFID, actualType, fieldValueOptions(val), iss.Key)
				if err != nil {
					return err
				}
				if isEmptyValue(val) {
					continue
				}
			}
			fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
		}

		// Resolution & resolved_at.
		var resObj jira.Resolution
		var resDateRaw string
		decodeField(iss.Fields, "resolution", &resObj)
		decodeField(iss.Fields, "resolutiondate", &resDateRaw)
		resName, resolvedAt, droppedResDate := jira.MapResolution(resObj.Name, resDateRaw, statusCat)
		if droppedResDate {
			st.Counts.DroppedResDates++
		}
		if resName != "" {
			localFID, actualType, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyRes, jira.ReservedResFld, "select", nowMs)
			if err != nil {
				return err
			}
			if val, ok := adaptJiraFieldValue(actualType, "select", resName); !ok {
				if _, err := ts.AddNote(ctx, "field_type_changed", iss.Key, "Field "+jira.ReservedResFld+" has type "+actualType+" in Kura; value was skipped", nil); err != nil {
					return err
				}
			} else if actualType == "select" || actualType == "multi_select" {
				if val, err = mergeFieldOptions(ctx, q, ts, localFID, actualType, fieldValueOptions(val), iss.Key); err != nil {
					return err
				} else if !isEmptyValue(val) {
					fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
				}
			} else if !isEmptyValue(val) {
				fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
			}
		}

		// Components -> multi-select field.
		var comps []jira.Component
		if decodeField(iss.Fields, "components", &comps) {
			var names []string
			for _, c := range comps {
				if n := strings.TrimSpace(c.Name); n != "" {
					names = append(names, n)
				}
			}
			if len(names) > 0 {
				localFID, actualType, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyComp, jira.ReservedCompFld, "multi_select", nowMs)
				if err != nil {
					return err
				}
				if val, ok := adaptJiraFieldValue(actualType, "multi_select", names); !ok {
					if _, err := ts.AddNote(ctx, "field_type_changed", iss.Key, "Field "+jira.ReservedCompFld+" has type "+actualType+" in Kura; value was skipped", nil); err != nil {
						return err
					}
				} else if actualType == "select" || actualType == "multi_select" {
					if val, err = mergeFieldOptions(ctx, q, ts, localFID, actualType, fieldValueOptions(val), iss.Key); err != nil {
						return err
					} else if !isEmptyValue(val) {
						fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
					}
				} else if !isEmptyValue(val) {
					fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
				}
			}
		}

		// Original time estimate -> number field in hours.
		var tt struct {
			OriginalEstimateSeconds int64 `json:"originalEstimateSeconds"`
		}
		decodeField(iss.Fields, "timetracking", &tt)
		var origSec int64
		decodeField(iss.Fields, "timeoriginalestimate", &origSec)
		if origSec <= 0 {
			origSec = tt.OriginalEstimateSeconds
		}
		if origSec > 0 {
			localFID, actualType, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyOrigEst, jira.ReservedOrigEstFld, "number", nowMs)
			if err != nil {
				return err
			}
			if val, ok := adaptJiraFieldValue(actualType, "number", float64(origSec)/3600.0); !ok {
				if _, err := ts.AddNote(ctx, "field_type_changed", iss.Key, "Field "+jira.ReservedOrigEstFld+" has type "+actualType+" in Kura; value was skipped", nil); err != nil {
					return err
				}
			} else if actualType == "select" || actualType == "multi_select" {
				if val, err = mergeFieldOptions(ctx, q, ts, localFID, actualType, fieldValueOptions(val), iss.Key); err != nil {
					return err
				} else if !isEmptyValue(val) {
					fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
				}
			} else {
				fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
			}
		}

		// Dates.
		var createdRaw, updatedRaw, dueRaw string
		decodeField(iss.Fields, "created", &createdRaw)
		decodeField(iss.Fields, "updated", &updatedRaw)
		decodeField(iss.Fields, "duedate", &dueRaw)
		createdAt, ok := jira.ParseJiraTime(createdRaw)
		if !ok {
			createdAt = nowMs
		}
		updatedAt, ok := jira.ParseJiraTime(updatedRaw)
		if !ok {
			updatedAt = createdAt
		}
		if statusCat != jira.StatusCategoryDone {
			resolvedAt = nil
		} else if resolvedAt == nil {
			resolvedAt = &updatedAt
		}

		var dueDate, startDate *string
		if d, ok := jira.ParseJiraDate(dueRaw); ok {
			dueDate = &d
		}
		if st.Special.StartDateFieldID != "" {
			if raw, ok := iss.Fields[st.Special.StartDateFieldID]; ok {
				var s string
				if json.Unmarshal(raw, &s) == nil {
					if d, ok := jira.ParseJiraDate(s); ok {
						startDate = &d
					}
				}
			}
		}
		if startDate != nil && dueDate != nil && *startDate > *dueDate {
			st.Counts.StartAfterDue++
			if _, err := ts.AddNote(ctx, "start_after_due", iss.Key, "Start date was after due date and was left empty", nil); err != nil {
				return err
			}
			startDate = nil
		}

		// Estimate (story points).
		var estimate *float64
		if st.Special.PointsFieldID != "" {
			if raw, ok := iss.Fields[st.Special.PointsFieldID]; ok {
				var n json.Number
				if json.Unmarshal(raw, &n) == nil {
					if v, err := n.Float64(); err == nil {
						if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e6 {
							st.Counts.InvalidEstimates++
							if _, err := ts.AddNote(ctx, "estimate_out_of_range", iss.Key, "Story points value was outside 0 to 1,000,000 and was left empty", nil); err != nil {
								return err
							}
						} else {
							estimate = &v
						}
					}
				}
			}
		}

		// Description clamped to 500,000 bytes.
		description := strings.Join(descParts, "\n\n")
		if len(description) > jira.MaxTextBytes {
			description = truncateUTF8String(description, jira.MaxTextBytes)
			descTruncated = true
		}
		if descTruncated {
			st.Counts.TextTruncated++
			if _, err := ts.AddNote(ctx, "text_truncated", iss.Key, "Issue description exceeded 500,000 bytes and was truncated", nil); err != nil {
				return err
			}
		}

		// People: reporter and assignee.
		var reporter, assignee *jira.User
		decodeField(iss.Fields, "reporter", &reporter)
		decodeField(iss.Fields, "assignee", &assignee)
		repKeyPtr, repNamePtr := jiraCreditUser(reporter)
		reporterID, importedName, err := credit.resolve(repKeyPtr, repNamePtr)
		if err != nil {
			return err
		}

		var assigneeID *string
		if assignee != nil {
			ak := jira.JiraUserKey(assignee)
			an := strings.TrimSpace(firstNonEmpty(assignee.DisplayName, assignee.Name, ak))
			mappedUID := peopleMap[ak]
			if mappedUID != "" && aud[mappedUID] && (managed || mappedUID == turn.Actor.UserID) {
				assigneeID = &mappedUID
			} else if an != "" {
				// Assignee lacks access or could not be matched: store name in "Assignee in Jira".
				clamped, _ := jira.ClampRunes(an, jira.MaxFieldTextBytes)
				if len(clamped) > jira.MaxFieldTextBytes {
					clamped = truncateUTF8String(clamped, jira.MaxFieldTextBytes)
				}
				localFID, actualType, err := ensureJiraCustomField(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, jiraReservedKeyAssig, jira.ReservedAssigneeFld, "text", nowMs)
				if err != nil {
					return err
				}
				if val, ok := adaptJiraFieldValue(actualType, "text", clamped); !ok {
					if _, err := ts.AddNote(ctx, "field_type_changed", iss.Key, "Field "+jira.ReservedAssigneeFld+" has type "+actualType+" in Kura; value was skipped", nil); err != nil {
						return err
					}
				} else if actualType == "select" || actualType == "multi_select" {
					if val, err = mergeFieldOptions(ctx, q, ts, localFID, actualType, fieldValueOptions(val), iss.Key); err != nil {
						return err
					} else if !isEmptyValue(val) {
						fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
						st.Counts.AssigneesAsText++
					}
				} else {
					fieldVals = append(fieldVals, pendingFieldVal{fieldID: localFID, val: val})
					st.Counts.AssigneesAsText++
				}
			}
		}

		// Outside flag: true unless a browser manager turned it off (still true for service projects and customer reporters).
		outside := turn.Import.Outside
		if !outside {
			if strings.EqualFold(st.ProjectTypeKey, "service_desk") ||
				(reporter != nil && strings.EqualFold(reporter.AccountType, "customer")) {
				outside = true
			}
		}

		// Sprint choice.
		var sprintID *string
		if len(issueSprintIDs) > 0 {
			byInt := make(map[int64]jira.MappedSprint, len(st.SprintMeta))
			for _, ms := range st.SprintMeta {
				byInt[ms.ID] = ms
			}
			chosen, earlier := jira.ChooseIssueSprint(issueSprintIDs, byInt)
			if chosen > 0 {
				if localID := st.SprintLocalIDs[strconv.FormatInt(chosen, 10)]; localID != "" {
					sprintID = &localID
				}
			}
			if len(earlier) > 0 {
				st.Counts.EarlierSprints += int64(len(earlier))
				if _, err := ts.AddNote(ctx, "earlier_sprints", iss.Key, strconv.Itoa(len(earlier))+" earlier sprint(s) were not assigned", nil); err != nil {
					return err
				}
			}
		}

		// Jira rank (LexoRank), applied in bulk during the order phase.
		jiraRank := ""
		if st.Special.RankFieldID != "" {
			if raw, ok := iss.Fields[st.Special.RankFieldID]; ok {
				var r string
				if json.Unmarshal(raw, &r) == nil && strings.TrimSpace(r) != "" {
					jiraRank = strings.TrimSpace(r)
					st.HasAnyRank = true
				}
			}
		}

		// Placeholder sequential rank; finalized in jiraRunPhaseOrder.
		tempRank, err := nextRank(ctx, q, "issues", "project_id = ?", projectID)
		if err != nil {
			return err
		}

		issueID := store.NewID()
		checks, checked := refs.Checklist(description)
		if err := q.Insert(ctx, "issues", `id, project_id, number, type_id, status_id, sprint_id, title, description, priority, assignee_id, reporter_id, imported_name,
			estimate, start_date, due_date, rank, revision, resolved_at, created_at, updated_at, checklist_total, checklist_done, outside`,
			issueID, projectID, assignedNum, typeID, statusID, sprintID, title, description, priority, assigneeID, reporterID, importedName,
			estimate, startDate, dueDate, tempRank, 1, resolvedAt, createdAt, updatedAt, checks, checked, outside); err != nil {
			return err
		}

		// Labels (reuse workspace labels case-insensitively).
		var labelNames []string
		if decodeField(iss.Fields, "labels", &labelNames) && len(labelNames) > 0 {
			knownLabels, err := loadWorkspaceLabelMap(ctx, q, proj.WorkspaceID)
			if err != nil {
				return err
			}
			for _, ln := range labelNames {
				ln = strings.TrimSpace(ln)
				if ln == "" {
					continue
				}
				if utf8.RuneCountInString(ln) > jira.MaxLabelNameRunes {
					st.Counts.LabelsTooLong++
					if _, err := ts.AddNote(ctx, "label_too_long", iss.Key, "Label exceeded 80 characters and was left out", map[string]any{"label": ln}); err != nil {
						return err
					}
					continue
				}
				lid, reused, err := ensureImportLabel(ctx, q, proj.WorkspaceID, knownLabels, ln, "gray", "")
				if err != nil {
					return err
				}
				if _, inserted := recordLabelOnce(ctx, q, ts, projectID, ln, lid); inserted {
					if reused {
						st.Counts.LabelsReused++
					} else {
						st.Counts.LabelsCreated++
					}
				}
				if err := q.Exec(ctx, `INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, issueID, lid); err != nil {
					return err
				}
			}
		}

		// Releases: fixVersions -> fixes, versions -> affects.
		var inProject jiraProjectReleases
		var fixVersions, affVersions []jira.Version
		decodeField(iss.Fields, "fixVersions", &fixVersions)
		decodeField(iss.Fields, "versions", &affVersions)
		for _, pair := range []struct {
			list []jira.Version
			kind string
		}{{fixVersions, "fixes"}, {affVersions, "affects"}} {
			for _, v := range pair.list {
				if v.ID == "" {
					continue
				}
				relID := st.ReleaseLocalIDs[v.ID]
				if relID == "" {
					relID, err = ensureJiraRelease(ctx, q, ts, turn.Import.Source, turn.Import.SourceSite, projectID, st, &inProject, jira.MapVersion(v), nowMs)
					if err != nil {
						return err
					}
				}
				if err := q.Exec(ctx, `INSERT INTO issue_releases (issue_id, release_id, kind) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, issueID, relID, pair.kind); err != nil {
					return err
				}
			}
		}

		// Custom field values.
		for _, pv := range fieldVals {
			var cf CustomField
			if err := q.Get(ctx, &cf, `SELECT * FROM custom_fields WHERE id = ? AND project_id = ?`, pv.fieldID, projectID); store.NotFound(err) {
				continue
			} else if err != nil {
				return err
			}
			cf.decode()
			if err := applyImportFieldValue(ctx, q, cf, issueID, pv.val); err != nil {
				return err
			}
		}

		// Remote (web) links (Jira does not say who added them, so created_by stays empty).
		for _, rl := range remoteLinks {
			st.Counts.JiraRemoteLinks++
			if ok, _ := jira.MapRemoteLink(rl); !ok {
				st.Counts.DroppedRemoteLinks++
				if _, err := ts.AddNote(ctx, "remote_link_dropped", iss.Key, "Web link left out because only http and https addresses up to 2,000 bytes are allowed", nil); err != nil {
					return err
				}
				continue
			}
			uTitle, _ := jira.ClampRunes(rl.Object.Title, jira.MaxIssueTitleRunes)
			if _, _, err := insertImportIssueURL(ctx, q, issueID, IssueURL{URL: rl.Object.URL, Title: uTitle, Kind: "link", CreatedAt: createdAt}, nil); err != nil {
				st.Counts.DroppedRemoteLinks++
				if _, err := ts.AddNote(ctx, "remote_link_dropped", iss.Key, "Web link could not be saved", nil); err != nil {
					return err
				}
				continue
			}
			st.Counts.RemoteLinksCreated++
		}

		// Comments.
		var hiddenIDs []string
		for idx, cm := range comments {
			if cm.Visibility != nil {
				st.Counts.RestrictedComments++
				hiddenIDs = append(hiddenIDs, cm.ID)
				if len(cm.Body) > 0 {
					res := jira.ExtractRawText(j.kind, cm.Body)
					resFileRefs = append(resFileRefs, res.Files...)
				}
				continue
			}
			res := jira.ExtractRawText(j.kind, cm.Body)
			visFileRefs = append(visFileRefs, res.Files...)
			st.Counts.JiraComments++
			cmExtID := firstNonEmpty(cm.ID, issueExtID+":c:"+strconv.Itoa(idx))
			if _, exists, err := ts.LookupRecord(ctx, projectID, jiraRecordComment, cmExtID); err != nil {
				return err
			} else if exists {
				continue
			}
			cmBody := res.Markdown
			if cm.JSDPublic != nil && !*cm.JSDPublic {
				cmBody = jiraInternalCommentPrefix + cmBody
				st.Counts.InternalComments++
			}
			if len(cmBody) > jira.MaxTextBytes {
				cmBody = truncateUTF8String(cmBody, jira.MaxTextBytes)
				st.Counts.TextTruncated++
			}
			ckPtr, cnPtr := jiraCreditUser(cm.Author)
			authorID, impName, err := credit.resolve(ckPtr, cnPtr)
			if err != nil {
				return err
			}
			cmCreated, ok := jira.ParseJiraTime(cm.Created)
			if !ok {
				cmCreated = createdAt
			}
			var cmEdited *int64
			if cm.Updated != "" {
				if ed, ok := jira.ParseJiraTime(cm.Updated); ok && ed != cmCreated {
					cmEdited = &ed
				}
			}
			cmID := store.NewID()
			if err := q.Insert(ctx, "comments", "id, issue_id, page_id, parent_id, author_id, imported_name, body, resolved_at, edited_at, created_at",
				cmID, issueID, nil, nil, authorID, impName, cmBody, nil, cmEdited, cmCreated); err != nil {
				return err
			}
			if err := indexComment(ctx, q, proj.WorkspaceID, projectID, &issueID, nil, cmID, cmBody); err != nil {
				return err
			}
			if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordComment, ExternalID: cmExtID, LocalID: cmID, Data: map[string]string{"run_id": turn.Import.ID}}); err != nil {
				return err
			}
			st.Counts.CommentsImported++
		}

		// Work logs -> time entries.
		for idx, wl := range worklogs {
			if wl.Visibility != nil {
				st.Counts.RestrictedWorklogs++
				hiddenIDs = append(hiddenIDs, wl.ID)
				if len(wl.Comment) > 0 {
					res := jira.ExtractRawText(j.kind, wl.Comment)
					resFileRefs = append(resFileRefs, res.Files...)
				}
				continue
			}
			var wlRes jira.TextResult
			if len(wl.Comment) > 0 {
				wlRes = jira.ExtractRawText(j.kind, wl.Comment)
				visFileRefs = append(visFileRefs, wlRes.Files...)
			}
			st.Counts.JiraWorklogs++
			if wl.TimeSpentSeconds <= 0 || wl.TimeSpentSeconds > jira.MaxWorklogSeconds {
				st.Counts.BadWorklogs++
				if _, err := ts.AddNote(ctx, "worklog_duration", iss.Key, "Work log duration must be between 1 second and 31 days", nil); err != nil {
					return err
				}
				continue
			}
			wlExtID := firstNonEmpty(wl.ID, issueExtID+":w:"+strconv.Itoa(idx))
			if _, exists, err := ts.LookupRecord(ctx, projectID, jiraRecordWorklog, wlExtID); err != nil {
				return err
			} else if exists {
				continue
			}
			wlNote := ""
			if len(wl.Comment) > 0 {
				wlNote = jira.PlainFileLinks(wlRes.Markdown)
				if len(wlNote) > jiraMaxTimeNoteBytes {
					wlNote = truncateUTF8String(wlNote, jiraMaxTimeNoteBytes)
				}
			}
			wkPtr, wnPtr := jiraCreditUser(wl.Author)
			userID, impName, err := credit.resolve(wkPtr, wnPtr)
			if err != nil {
				return err
			}
			wlStarted, ok := jira.ParseJiraTime(wl.Started)
			if !ok {
				wlStarted = createdAt
			}
			wlEnded := wlStarted + wl.TimeSpentSeconds*1000
			wlCreated, ok := jira.ParseJiraTime(wl.Created)
			if !ok {
				wlCreated = wlStarted
			}
			wlID := store.NewID()
			if err := q.Insert(ctx, "time_entries", "id, issue_id, user_id, imported_name, note, started_at, ended_at, seconds, created_at",
				wlID, issueID, userID, impName, wlNote, wlStarted, wlEnded, wl.TimeSpentSeconds, wlCreated); err != nil {
				return err
			}
			if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordWorklog, ExternalID: wlExtID, LocalID: wlID}); err != nil {
				return err
			}
			st.Counts.WorklogsImported++
		}

		// Track pending parent or epic link for jiraRunPhaseLinks.
		var parentObj struct {
			Key string `json:"key"`
		}
		parentKey := ""
		if decodeField(iss.Fields, "parent", &parentObj) && strings.TrimSpace(parentObj.Key) != "" {
			parentKey = strings.ToUpper(strings.TrimSpace(parentObj.Key))
		}
		if parentKey == "" && st.Special.EpicLinkFieldID != "" {
			if raw, ok := iss.Fields[st.Special.EpicLinkFieldID]; ok {
				parentKey = extractEpicLinkKey(raw)
			}
		}
		if parentKey != "" {
			if _, err := ts.PutRecord(ctx, ImportRecordInput{
				ProjectID: projectID, Kind: jiraRecordParent, ExternalID: issueExtID, State: ImportRecordWaiting,
				Data: jiraParentRecordData{
					ChildID: issueID, ChildKey: upperKey, ChildTypeID: typeID, ParentKey: parentKey, IsSubtask: typeLevel == jira.TypeLevelSubtask,
				},
			}); err != nil {
				return err
			}
		}

		// Track pending issue links for jiraRunPhaseLinks (deduplicated by Jira link ID or canonical pair).
		var rawLinks []jira.IssueLink
		if decodeField(iss.Fields, "issuelinks", &rawLinks) {
			for _, lk := range rawLinks {
				mapped, ok := jira.MapIssueLink(iss.Key, lk)
				if !ok {
					continue
				}
				linkExtID := lk.ID
				if linkExtID == "" {
					linkExtID = "pair:" + canonicalLinkPair(mapped)
				}
				inserted, err := ts.PutRecord(ctx, ImportRecordInput{
					ProjectID: projectID, Kind: jiraRecordLink, ExternalID: linkExtID, State: ImportRecordWaiting,
					Data: jiraLinkRecordData{
						SourceKey:    mapped.SourceKey,
						TargetKey:    mapped.TargetKey,
						LocalKey:     upperKey,
						LocalIssueID: issueID,
						Kind:         mapped.Kind,
						OriginalName: mapped.OriginalName,
						CrossProject: mapped.CrossProject,
						CreatedAt:    createdAt,
						RunID:        turn.Import.ID,
					},
				})
				if err != nil {
					return err
				}
				if inserted {
					st.Counts.JiraLinks++
					if mapped.Kind == jira.LinkKindRelates && mapped.OriginalName != "" {
						st.RelatesLinks[mapped.OriginalName]++
					}
				}
			}
		}

		// Attachments (leave out any file used only by a restricted comment/worklog;
		// queue kept attachments for streamed download in jiraRunPhaseFiles).
		var atts []jira.Attachment
		decodeField(iss.Fields, "attachment", &atts)
		keptAtts, droppedAtts, unmatchedDropped := jira.FindRestrictedOnlyAttachments(atts, visFileRefs, resFileRefs)
		st.Counts.RestrictedFiles += int64(len(droppedAtts))
		st.Counts.UnmatchedResFiles += int64(unmatchedDropped)
		if unmatchedDropped > 0 {
			detail := "Left out " + strconv.Itoa(unmatchedDropped) + " file(s) not proven visible because a restricted text referenced an unmatched or colliding-name attachment"
			if _, err := ts.AddNote(ctx, "restricted_file_unmatched", iss.Key, detail, map[string]any{"count": unmatchedDropped}); err != nil {
				return err
			}
		}
		var hiddenFileIDs []string
		for _, att := range droppedAtts {
			hiddenFileIDs = append(hiddenFileIDs, strings.TrimSpace(string(att.ID)))
		}
		attNameCount := make(map[string]int, len(atts))
		for _, att := range atts {
			if lower := strings.ToLower(strings.TrimSpace(att.Filename)); lower != "" {
				attNameCount[lower]++
			}
		}
		// The kept file that a name in a text stands for, when only one has it.
		linkTargets := map[string]string{}
		if len(keptAtts) > 0 {
			for idx, att := range keptAtts {
				attID := strings.TrimSpace(string(att.ID))
				attExtID := firstNonEmpty(attID, issueExtID+":a:"+strconv.Itoa(idx))
				akPtr, anPtr := jiraCreditUser(att.Author)
				contentURL := ""
				if j.kind == jira.KindServer {
					contentURL = att.Content
				}
				lowerName := strings.ToLower(strings.TrimSpace(att.Filename))
				inserted, err := ts.PutRecord(ctx, ImportRecordInput{
					ProjectID: projectID, Kind: jiraRecordFile, ExternalID: attExtID, State: ImportRecordWaiting,
					Data: jiraFileRecordData{
						IssueID:      issueID,
						IssueKey:     iss.Key,
						AttachmentID: attID,
						Filename:     att.Filename,
						Size:         att.Size,
						MimeType:     att.MimeType,
						Content:      contentURL,
						Created:      att.Created,
						AuthorKey:    deref(akPtr),
						AuthorName:   deref(anPtr),
						NameUnique:   lowerName != "" && attNameCount[lowerName] == 1,
						RunID:        turn.Import.ID,
					},
				})
				if err != nil {
					return err
				}
				if inserted {
					st.Counts.JiraFiles++
					if attNameCount[lowerName] == 1 {
						linkTargets[lowerName] = attExtID
					}
				}
			}
		}
		// Links with a text of their own now name the file's record, or keep only the text.
		if len(visFileRefs) > 0 {
			resolve := func(text string) string {
				return jira.MapFileLinks(text, func(image bool, label, target string) string {
					if id, ok := linkTargets[strings.ToLower(strings.TrimSpace(target))]; ok {
						return jira.FileLink(image, label, id)
					}
					return `\[` + label + `\]`
				})
			}
			if err := rewriteIssueTexts(ctx, q, proj, issueID, resolve); err != nil {
				return err
			}
			description = resolve(description)
		}

		// Search index + quiet issue.created event (no notification, webhook, automation, or agent).
		if err := indexIssue(ctx, q, proj, Issue{ID: issueID, Title: title, Description: description}); err != nil {
			return err
		}
		if _, err := insertEvent(ctx, q, turn.Actor, issueEvent(proj, issueID, "issue.created")); err != nil {
			return err
		}

		// Mark space vouched when someone besides the starter was credited.
		if credit.vouched && !st.Vouched {
			st.Vouched = true
			if err := q.Exec(ctx, `UPDATE spaces SET vouched = TRUE WHERE project_id = ? AND NOT vouched`, projectID); err != nil {
				return err
			}
		}
		if credit.withheld {
			st.Withheld = true
		}

		// Primary issue records (update skipped record from an earlier run if it became readable).
		issueData := jiraIssueRecordData{
			Key: iss.Key, Number: jiraNum, KuraNumber: assignedNum, KuraKey: kuraKey,
			Rank: jiraRank, UpdatedRaw: updatedRaw, UpdatedMs: updatedAt, RunID: turn.Import.ID, CheckedRunID: turn.Import.ID,
			HiddenIDs: hiddenIDs, HiddenFileIDs: hiddenFileIDs,
		}
		if wasSkippedInDB {
			if err := updateImportRecordState(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordIssue, issueExtID, issueID, ImportRecordDone, issueData, nowMs); err != nil {
				return err
			}
			ts.MarkProgress()
		} else if _, err := ts.PutRecord(ctx, ImportRecordInput{
			ProjectID: projectID, Kind: jiraRecordIssue, ExternalID: issueExtID, LocalID: issueID, State: ImportRecordDone, Data: issueData,
		}); err != nil {
			return err
		}
		byKeyData := jiraIssueRecordData{Key: iss.Key, Number: jiraNum, KuraNumber: assignedNum, KuraKey: kuraKey, RunID: turn.Import.ID, CheckedRunID: turn.Import.ID}
		if inserted, err := ts.PutRecord(ctx, ImportRecordInput{
			ProjectID: projectID, Kind: jiraRecordByKey, ExternalID: upperKey, LocalID: issueID, State: ImportRecordDone, Data: byKeyData,
		}); err != nil {
			return err
		} else if !inserted {
			if err := updateImportRecordState(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordByKey, upperKey, issueID, ImportRecordDone, byKeyData, nowMs); err != nil {
				return err
			}
		}
		st.SeenInPage[issueExtID] = true

		st.Counts.IssuesImported++
		totalItems := st.Counts.CommentsImported + st.Counts.WorklogsImported + st.Counts.JiraLinks + st.Counts.RemoteLinksCreated + st.Counts.JiraFiles
		if totalItems > maxItems {
			st.LimitItemsHit = true
			if !st.LimitItemsNoted {
				st.LimitItemsNoted = true
				if _, err := ts.AddNote(ctx, "items_limit", turn.Import.SourceKey, "Import stopped at the "+strconv.FormatInt(maxItems, 10)+" item limit; remaining issues were left out", nil); err != nil {
					return err
				}
			}
		}
		ts.SetCounts(map[string]ImportCount{"issues": {Done: st.Counts.JiraIssues, Total: max(st.ApproxTotal, st.Counts.JiraIssues)}})
		return ts.SetPlace(st)
	})
	if err != nil {
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) handleSkippedIssueFetch(ctx context.Context, turn *ImportTurn, st *jiraRunState, projectID, issueExtID, issKey string, err error, what string, wasSkipped bool, existingRec ImportRecord) ImportTurnResult {
	recordSkip := func(reason, noteReason, detail string) ImportTurnResult {
		txErr := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			if wasSkipped {
				var recData jiraIssueRecordData
				_ = json.Unmarshal(existingRec.Data, &recData)
				if jiraIssueCheckedThisRun(recData, turn.Import.ID) || st.SeenInPage[issueExtID] {
					return nil
				}
				recData.Key = issKey
				recData.Reason = reason
				recData.CheckedRunID = turn.Import.ID
				if err := updateImportRecordDataByID(ctx, q, existingRec.ID, recData, turn.Clock().UnixMilli()); err != nil {
					return err
				}
			} else {
				inserted, err := ts.PutRecord(ctx, ImportRecordInput{
					ProjectID: projectID, Kind: jiraRecordIssue, ExternalID: issueExtID, State: ImportRecordSkipped,
					Data: jiraIssueRecordData{Key: issKey, Reason: reason, RunID: turn.Import.ID, CheckedRunID: turn.Import.ID},
				})
				if err != nil || !inserted {
					return err
				}
			}
			st.SeenInPage[issueExtID] = true
			st.Counts.JiraIssues++
			if reason == "too_large" {
				st.Counts.TooLargeIssues++
			} else {
				st.Counts.MissingIssues++
			}
			if _, err := ts.AddNote(ctx, noteReason, issKey, detail, nil); err != nil {
				return err
			}
			return ts.SetPlace(st)
		})
		if txErr != nil {
			return jiraTurnError(txErr)
		}
		return ImportTurnResult{Outcome: ImportOutcomeContinue}
	}
	switch jira.KindOf(err) {
	case jira.ErrTooLarge:
		return recordSkip("too_large", "issue_too_large", "Issue "+what+" exceeded size or item limit and was left out")
	case jira.ErrNotFound:
		return recordSkip("missing", "issue_missing", "Issue was deleted or moved during the import and was left out")
	default:
		return jiraTurnError(err)
	}
}

func jiraClampCreditName(raw string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			return ' '
		case r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, raw)
	clean, _ = jira.ClampRunes(strings.TrimSpace(clean), jiraMaxCreditNameRunes)
	return strings.TrimSpace(clean)
}

func jiraCreditUser(u *jira.User) (keyPtr, namePtr *string) {
	if u == nil {
		return nil, nil
	}
	k := jira.JiraUserKey(u)
	return optional(k), optional(jiraClampCreditName(firstNonEmpty(u.DisplayName, u.Name, k)))
}

func buildJiraCredit(ctx context.Context, q *store.Q, workspaceID string, actor Actor, managed bool, stored jiraStoredMapping) (importCredit, map[string]string, error) {
	credit := newImportCredit(actor.UserID, managed)
	members, err := loadWorkspaceMembersForImport(ctx, q, workspaceID)
	if err != nil {
		return credit, nil, err
	}
	byID := make(map[string]wsMemberRow, len(members))
	for _, m := range members {
		byID[m.ID] = m
	}
	peopleMap := map[string]string{}
	dryByKey := map[string]JiraDryRunPerson{}
	if stored.DryRun != nil {
		for _, p := range stored.DryRun.People {
			dryByKey[p.JiraKey] = p
		}
	}
	for jiraKey, choice := range stored.Mapping.People {
		dp := dryByKey[jiraKey]
		display := jiraClampCreditName(dp.DisplayName)
		uid := strings.TrimSpace(choice.UserID)
		if uid == "" {
			credit.allow(jiraKey, "", display)
			continue
		}
		m, ok := byID[uid]
		if !ok || m.DisabledAt != nil || m.Kind != "human" {
			credit.allow(jiraKey, "", display)
			continue
		}
		// Automatic email proposals require a verified address matching the member's current email.
		if dp.ProposedUserID == uid && dp.MatchReason != "manual" && (m.VerifiedAt == nil || (dp.Email != "" && !strings.EqualFold(deref(m.Email), dp.Email))) {
			credit.allow(jiraKey, "", display)
			continue
		}
		credit.allow(jiraKey, uid, display)
		if managed || uid == actor.UserID {
			peopleMap[jiraKey] = uid
		}
	}
	return credit, peopleMap, nil
}

func issueNumberTaken(ctx context.Context, q *store.Q, projectID string, num int64) (bool, error) {
	var taken bool
	err := q.Get(ctx, &taken, `SELECT EXISTS (
		SELECT 1 FROM issues WHERE project_id = ? AND number = ?
		UNION
		SELECT 1 FROM issue_keys WHERE project_id = ? AND number = ?
	)`, projectID, num, projectID, num)
	return taken, err
}

func allocateFreeIssueNumber(ctx context.Context, q *store.Q, projectID string) (int64, error) {
	for {
		var n int64
		if err := q.Get(ctx, &n, `UPDATE projects SET next_issue_number = next_issue_number + 1 WHERE id = ? RETURNING next_issue_number - 1`, projectID); err != nil {
			return 0, err
		}
		taken, err := issueNumberTaken(ctx, q, projectID, n)
		if err != nil {
			return 0, err
		}
		if !taken {
			return n, nil
		}
	}
}

func jiraCustomFieldValue(kuraType string, textRes jira.TextResult, opts []string, raw json.RawMessage) (any, bool) {
	switch kuraType {
	case "text":
		s := strings.TrimSpace(textRes.Markdown)
		if s == "" {
			if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" {
				return nil, false
			}
		}
		return s, true
	case "number":
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return nil, false
		}
		v, err := n.Float64()
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		return v, true
	case "date":
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, false
		}
		d, ok := jira.ParseJiraDate(s)
		return d, ok
	case "url":
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, false
		}
		s = strings.TrimSpace(s)
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(s) > jira.MaxURLBytes {
			return nil, false
		}
		return s, true
	case "select":
		if len(opts) == 0 {
			return nil, false
		}
		return opts[0], true
	case "multi_select":
		if len(opts) == 0 {
			return nil, false
		}
		return opts, true
	default:
		return nil, false
	}
}

func adaptJiraFieldValue(actualType, expectedType string, val any) (any, bool) {
	if actualType == expectedType {
		return val, true
	}
	asString := func(v any) (string, bool) {
		switch x := v.(type) {
		case string:
			return strings.TrimSpace(x), strings.TrimSpace(x) != ""
		case []string:
			return strings.Join(x, ", "), len(x) > 0
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64), true
		default:
			return "", false
		}
	}
	switch actualType {
	case "text":
		s, ok := asString(val)
		if !ok {
			return nil, false
		}
		if len(s) > jira.MaxFieldTextBytes {
			s = truncateUTF8String(s, jira.MaxFieldTextBytes)
		}
		return s, true
	case "select":
		if list, ok := val.([]string); ok && len(list) > 0 {
			return list[0], true
		}
		s, ok := asString(val)
		return s, ok
	case "multi_select":
		if list, ok := val.([]string); ok && len(list) > 0 {
			return list, true
		}
		s, ok := asString(val)
		if !ok {
			return nil, false
		}
		return []string{s}, true
	case "number":
		switch x := val.(type) {
		case float64:
			return x, true
		case string:
			v, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, false
			}
			return v, true
		default:
			return nil, false
		}
	case "date":
		s, ok := val.(string)
		if !ok {
			return nil, false
		}
		return jira.ParseJiraDate(s)
	case "url":
		s, ok := val.(string)
		if !ok {
			return nil, false
		}
		s = strings.TrimSpace(s)
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(s) > jira.MaxURLBytes {
			return nil, false
		}
		return s, true
	default:
		return nil, false
	}
}

func fieldValueOptions(val any) []string {
	switch x := val.(type) {
	case []string:
		return x
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return []string{x}
	default:
		return nil
	}
}

func mergeFieldOptions(ctx context.Context, q *store.Q, ts *ImportTurnState, fieldID, kuraType string, rawOpts []string, issKey string) (any, error) {
	var cf CustomField
	if err := q.Get(ctx, &cf, `SELECT * FROM custom_fields WHERE id = ?`, fieldID); store.NotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	cf.decode()
	changed := false
	var kept []string
	for _, raw := range rawOpts {
		opt, trunc := jira.ClampRunes(raw, jira.MaxOptionRunes)
		if opt == "" {
			continue
		}
		if trunc {
			if _, err := ts.AddNote(ctx, "option_too_long", issKey, "Option exceeded 100 characters and was shortened", map[string]any{"field": cf.Name}); err != nil {
				return nil, err
			}
		}
		if !slices.Contains(cf.Options, opt) && !slices.Contains(cf.Hidden, opt) {
			if len(cf.Options) >= jira.MaxSelectOptions {
				if _, err := ts.AddNote(ctx, "field_too_many_options", issKey, "Field "+cf.Name+" reached 500 options; extra option was left out", nil); err != nil {
					return nil, err
				}
				continue
			}
			cf.Options = append(cf.Options, opt)
			changed = true
		}
		if !slices.Contains(kept, opt) {
			kept = append(kept, opt)
		}
	}
	if changed {
		if err := q.Exec(ctx, `UPDATE custom_fields SET options = ? WHERE id = ?`, toJSON(cf.Options), fieldID); err != nil {
			return nil, err
		}
	}
	if kuraType == "select" {
		if len(kept) == 0 {
			return nil, nil
		}
		return kept[0], nil
	}
	if len(kept) == 0 {
		return nil, nil
	}
	out := make([]any, len(kept))
	for i, o := range kept {
		out[i] = o
	}
	return out, nil
}

func recordLabelOnce(ctx context.Context, q *store.Q, ts *ImportTurnState, projectID, name, labelID string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return labelID, false
	}
	inserted, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordLabel, ExternalID: lower, LocalID: labelID})
	if err != nil {
		return labelID, false
	}
	return labelID, inserted
}

// jiraIssueTooLarge counts what an issue names and the run has not made yet together
// with what it has, before the transaction of the issue makes it.
func jiraIssueTooLarge(st *jiraRunState, fields map[string]json.RawMessage) *ImportTurnResult {
	statuses, types := len(st.StatusLocalIDs), len(st.TypeLocalIDs)
	// The statuses that Kura adds are not of the project.
	for _, id := range []string{jira.AddedTodoStatusID, jira.AddedDoneStatusID} {
		if st.StatusLocalIDs[id] != "" {
			statuses--
		}
	}
	var status jira.Status
	if decodeField(fields, "status", &status) && status.ID != "" && st.StatusLocalIDs[status.ID] == "" {
		statuses++
	}
	var it jira.IssueType
	if decodeField(fields, "issuetype", &it) && it.ID != "" && st.TypeLocalIDs[it.ID] == "" {
		types++
	}
	versions := newJiraVersionIDs(fields, func(id string) bool { return st.ReleaseLocalIDs[id] != "" })
	return jiraPlanTooLarge(statuses, types, len(st.ReleaseLocalIDs)+len(versions))
}

// jiraProjectReleases are the names and the last rank of the releases of a project,
// read once in a transaction however many versions it brings.
type jiraProjectReleases struct {
	names    *jira.Names
	lastRank string
}

func (r *jiraProjectReleases) read(ctx context.Context, q *store.Q, projectID string) error {
	if r.names != nil {
		return nil
	}
	var existing []struct {
		Name string `db:"name"`
		Rank string `db:"rank"`
	}
	if err := q.Select(ctx, &existing, `SELECT name, rank FROM releases WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	taken := make(map[string]bool, len(existing))
	for _, er := range existing {
		taken[strings.ToLower(er.Name)] = true
		r.lastRank = max(r.lastRank, er.Rank)
	}
	r.names = jira.NewNames(taken)
	return nil
}

func ensureJiraRelease(ctx context.Context, q *store.Q, ts *ImportTurnState, source, site, projectID string, st *jiraRunState, have *jiraProjectReleases, rel jira.MappedRelease, nowMs int64) (string, error) {
	if existing := st.ReleaseLocalIDs[rel.ID]; existing != "" {
		return existing, nil
	}
	rec, found, err := ts.LookupRecord(ctx, projectID, jiraRecordRelease, rel.ID)
	if err != nil {
		return "", err
	}
	if found && rec.LocalID != nil && *rec.LocalID != "" {
		var existsID string
		err := q.Get(ctx, &existsID, `SELECT id FROM releases WHERE id = ? AND project_id = ?`, *rec.LocalID, projectID)
		if err == nil {
			st.ReleaseLocalIDs[rel.ID] = *rec.LocalID
			st.Counts.ReleasesExisting++
			return *rec.LocalID, nil
		}
		if !store.NotFound(err) {
			return "", err
		}
	}
	if err := have.read(ctx, q, projectID); err != nil {
		return "", err
	}
	name, _ := have.names.Unique(rel.Name, rel.ID, jira.MaxReleaseNameRunes)
	rank, err := nextImportRank("", have.lastRank)
	if err != nil {
		return "", err
	}
	have.lastRank = rank
	r := Release{ID: store.NewID(), ProjectID: projectID, State: "planned"}
	notes := rel.Notes
	if err := (ReleaseInput{Name: &name, Notes: &notes, ReleaseDate: rel.ReleaseDate, State: &rel.State}).apply(&r); err != nil {
		return "", err
	}
	if r.State == "released" && r.ReleaseDate != nil {
		if tsMs, ok := jira.ParseJiraTime(*r.ReleaseDate); ok {
			r.ReleasedAt = &tsMs
		}
	}
	if err := q.Insert(ctx, "releases", "id, project_id, name, notes, state, release_date, released_at, rank, created_at",
		r.ID, projectID, r.Name, r.Notes, r.State, r.ReleaseDate, r.ReleasedAt, rank, nowMs); err != nil {
		return "", err
	}
	if found {
		if err := updateImportRecordLocal(ctx, q, projectID, source, site, jiraRecordRelease, rel.ID, r.ID, nowMs); err != nil {
			return "", err
		}
	} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: projectID, Kind: jiraRecordRelease, ExternalID: rel.ID, LocalID: r.ID}); err != nil {
		return "", err
	}
	st.ReleaseLocalIDs[rel.ID] = r.ID
	st.Counts.ReleasesCreated++
	return r.ID, nil
}

type wsKeyRef struct {
	ProjectID string `db:"project_id"`
	Key       string `db:"external_id"`
	LocalID   string `db:"local_id"`
}

func loadProjectKeysByExternal(ctx context.Context, q *store.Q, projectID, source, site string, keys []string) (map[string]wsKeyRef, error) {
	out := make(map[string]wsKeyRef, len(keys))
	for i := 0; i < len(keys); i += jiraKeyLookupChunk {
		chunk := keys[i:min(i+jiraKeyLookupChunk, len(keys))]
		if len(chunk) == 0 {
			continue
		}
		var rows []wsKeyRef
		var args []any
		args = append(args, projectID, source, site, jiraRecordByKey, ImportRecordDone)
		for _, k := range chunk {
			args = append(args, k)
		}
		if err := q.Select(ctx, &rows, `SELECT project_id, external_id, local_id FROM import_records
			WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND local_id IS NOT NULL
			AND external_id IN (`+placeholders(len(chunk))+`)`, args...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[strings.ToUpper(r.Key)] = r
		}
	}
	return out, nil
}

func loadOtherReadableKeys(ctx context.Context, q *store.Q, workspaceID, excludeProjectID, source, site string, keys []string, checkReadable func(string) bool) (map[string]wsKeyRef, error) {
	out := map[string]wsKeyRef{}
	for i := 0; i < len(keys); i += jiraKeyLookupChunk {
		chunk := keys[i:min(i+jiraKeyLookupChunk, len(keys))]
		if len(chunk) == 0 {
			continue
		}
		var rows []wsKeyRef
		var args []any
		args = append(args, workspaceID, excludeProjectID, source, site, jiraRecordByKey, ImportRecordDone)
		for _, k := range chunk {
			args = append(args, k)
		}
		if err := q.Select(ctx, &rows, `SELECT r.project_id, r.external_id, r.local_id
			FROM import_records r
			JOIN projects p ON p.id = r.project_id
			WHERE p.workspace_id = ? AND r.project_id <> ? AND r.source = ? AND r.site = ? AND r.kind = ? AND r.state = ? AND r.local_id IS NOT NULL
			AND r.external_id IN (`+placeholders(len(chunk))+`)
			ORDER BY r.project_id, r.id`, args...); err != nil {
			return nil, err
		}
		for _, r := range rows {
			uk := strings.ToUpper(r.Key)
			if _, exists := out[uk]; exists {
				continue
			}
			if !checkReadable(r.ProjectID) {
				continue
			}
			out[uk] = r
		}
	}
	return out, nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func (j *jiraImportSource) runImportLinksPhase(ctx context.Context, turn *ImportTurn, st *jiraRunState, stepHook func(string)) ImportTurnResult {
	projectID := deref(turn.Import.ProjectID)
	batchSize := turn.Service.jiraImportBatchSize()
	if st.LinksStep == "" {
		st.LinksStep = "parents"
		st.LinksCursor = ""
		st.Counts.CrossLinksWaiting = 0
	}

	for ctx.Err() == nil && st.Phase == jiraRunPhaseLinks {
		err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			if err := lockProject(ctx, q, projectID); err != nil {
				return err
			}
			nowMs := turn.Clock().UnixMilli()

			switch st.LinksStep {
			case "parents":
				var waitingParents []importRecordRow
				if err := q.Select(ctx, &waitingParents, `SELECT `+importRecordColumns+` FROM import_records
					WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND id > ?
					ORDER BY id LIMIT ?`,
					projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordParent, ImportRecordWaiting, st.LinksCursor, batchSize); err != nil {
					return err
				}
				for _, rec := range waitingParents {
					st.LinksCursor = rec.ID
					var data jiraParentRecordData
					_ = json.Unmarshal([]byte(rec.DataRaw), &data)

					// Verify child exists and read its real Kura type level.
					var childLevel string
					if err := q.Get(ctx, &childLevel, `SELECT t.level FROM issues i JOIN issue_types t ON t.id = i.type_id WHERE i.id = ? AND i.deleted_at IS NULL`, data.ChildID); store.NotFound(err) {
						if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
							return err
						}
						continue
					} else if err != nil {
						return err
					}

					var parentLocalID string
					err := q.Get(ctx, &parentLocalID, `SELECT local_id FROM import_records
						WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ? AND state = ?`,
						projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordByKey, data.ParentKey, ImportRecordDone)
					if store.NotFound(err) || parentLocalID == "" {
						if childLevel == jira.TypeLevelSubtask {
							if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, parent_id = NULL WHERE id = ?`, st.DefaultTypeID, data.ChildID); err != nil {
								return err
							}
							st.Counts.SubtasksPromoted++
							if _, err := ts.AddNote(ctx, "subtask_promoted", data.ChildKey, "Subtask parent "+data.ParentKey+" was left out; promoted to standard type", nil); err != nil {
								return err
							}
						} else {
							st.Counts.ParentsLeftOut++
							if _, err := ts.AddNote(ctx, "parent_left_out", data.ChildKey, "Parent "+data.ParentKey+" was left out", nil); err != nil {
								return err
							}
						}
						if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
							return err
						}
						continue
					}
					if err != nil {
						return err
					}

					var parentLevel string
					if err := q.Get(ctx, &parentLevel, `SELECT t.level FROM issues i JOIN issue_types t ON t.id = i.type_id WHERE i.id = ? AND i.deleted_at IS NULL`, parentLocalID); store.NotFound(err) {
						if childLevel == jira.TypeLevelSubtask {
							if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, parent_id = NULL WHERE id = ?`, st.DefaultTypeID, data.ChildID); err != nil {
								return err
							}
							st.Counts.SubtasksPromoted++
							if _, err := ts.AddNote(ctx, "subtask_promoted", data.ChildKey, "Subtask parent "+data.ParentKey+" is in the trash; promoted to standard type", nil); err != nil {
								return err
							}
						} else {
							st.Counts.ParentsLeftOut++
							if _, err := ts.AddNote(ctx, "parent_left_out", data.ChildKey, "Parent "+data.ParentKey+" is in the trash and was left out", nil); err != nil {
								return err
							}
						}
						if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
							return err
						}
						continue
					} else if err != nil {
						return err
					}

					// checkParent rule: an epic may never have a parent (convert to relates link).
					if childLevel == jira.TypeLevelEpic {
						if _, _, err := insertJiraIssueLink(ctx, q, data.ChildID, parentLocalID, jira.LinkKindRelates, nil, nowMs); err != nil {
							return err
						}
						st.Counts.EpicAsRelates++
						if _, err := ts.AddNote(ctx, "epic_as_relates", data.ChildKey, "Epic parent link to "+data.ParentKey+" became a relates link", nil); err != nil {
							return err
						}
						if _, err := ts.ResolveRecord(ctx, projectID, jiraRecordParent, rec.ExternalID, parentLocalID, data); err != nil {
							return err
						}
						continue
					}

					// checkParent rule: a subtask may never be a parent.
					if parentLevel == jira.TypeLevelSubtask {
						if childLevel == jira.TypeLevelSubtask {
							if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, parent_id = NULL WHERE id = ?`, st.DefaultTypeID, data.ChildID); err != nil {
								return err
							}
							st.Counts.SubtasksPromoted++
							if _, err := ts.AddNote(ctx, "subtask_promoted", data.ChildKey, "Subtask parent "+data.ParentKey+" is a subtask; promoted to standard type", nil); err != nil {
								return err
							}
						} else {
							st.Counts.ParentsLeftOut++
							if _, err := ts.AddNote(ctx, "parent_left_out", data.ChildKey, "Parent link to "+data.ParentKey+" was left out because a subtask cannot be a parent", nil); err != nil {
								return err
							}
						}
						if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
							return err
						}
						continue
					}

					cycle, err := wouldCreateParentCycle(ctx, q, data.ChildID, parentLocalID)
					if err != nil {
						return err
					}
					if cycle || data.ChildID == parentLocalID {
						if childLevel == jira.TypeLevelSubtask {
							if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, parent_id = NULL WHERE id = ?`, st.DefaultTypeID, data.ChildID); err != nil {
								return err
							}
							st.Counts.SubtasksPromoted++
							if _, err := ts.AddNote(ctx, "subtask_promoted", data.ChildKey, "Subtask parent "+data.ParentKey+" would form a cycle; promoted to standard type", nil); err != nil {
								return err
							}
						} else {
							st.Counts.ParentsLeftOut++
							if _, err := ts.AddNote(ctx, "parent_left_out", data.ChildKey, "Parent link to "+data.ParentKey+" would form a cycle and was left out", nil); err != nil {
								return err
							}
						}
						if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
							return err
						}
						continue
					}

					// checkParent rule: an issue with children cannot be a subtask.
					if childLevel == jira.TypeLevelSubtask {
						var childCount int
						if err := q.Get(ctx, &childCount, `SELECT COUNT(*) FROM issues WHERE parent_id = ? AND deleted_at IS NULL`, data.ChildID); err != nil {
							return err
						}
						if childCount > 0 {
							if err := q.Exec(ctx, `UPDATE issues SET type_id = ? WHERE id = ?`, st.DefaultTypeID, data.ChildID); err != nil {
								return err
							}
							st.Counts.SubtasksPromoted++
							if _, err := ts.AddNote(ctx, "subtask_promoted", data.ChildKey, "Subtask has child issues and was promoted to standard type", nil); err != nil {
								return err
							}
						}
					}

					if err := q.Exec(ctx, `UPDATE issues SET parent_id = ? WHERE id = ?`, parentLocalID, data.ChildID); err != nil {
						return err
					}
					if _, err := ts.ResolveRecord(ctx, projectID, jiraRecordParent, rec.ExternalID, parentLocalID, data); err != nil {
						return err
					}
				}
				if len(waitingParents) < batchSize {
					st.LinksStep = "subtasks"
					st.LinksCursor = ""
				}

			case "subtasks":
				// Promote any issue created in this run whose real Kura type is subtask and has no parent or has children.
				var rows []importRecordRow
				if err := q.Select(ctx, &rows, `SELECT `+importRecordColumns+` FROM import_records
					WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND local_id IS NOT NULL AND id > ?
					ORDER BY id LIMIT ?`,
					projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordIssue, ImportRecordDone, st.LinksCursor, batchSize); err != nil {
					return err
				}
				for _, rec := range rows {
					st.LinksCursor = rec.ID
					var data jiraIssueRecordData
					_ = json.Unmarshal([]byte(rec.DataRaw), &data)
					if data.RunID != turn.Import.ID || deref(rec.LocalID) == "" {
						continue
					}
					var iss struct {
						ParentID *string `db:"parent_id"`
						Level    string  `db:"level"`
						Children int     `db:"children"`
					}
					err := q.Get(ctx, &iss, `SELECT i.parent_id, t.level,
						(SELECT COUNT(*) FROM issues c WHERE c.parent_id = i.id AND c.deleted_at IS NULL) AS children
						FROM issues i JOIN issue_types t ON t.id = i.type_id
						WHERE i.id = ? AND i.deleted_at IS NULL`, deref(rec.LocalID))
					if store.NotFound(err) {
						continue
					}
					if err != nil {
						return err
					}
					if iss.Level == jira.TypeLevelSubtask && (iss.ParentID == nil || iss.Children > 0) {
						if err := q.Exec(ctx, `UPDATE issues SET type_id = ? WHERE id = ?`, st.DefaultTypeID, deref(rec.LocalID)); err != nil {
							return err
						}
						st.Counts.SubtasksPromoted++
						reason := "Subtask has no parent and was promoted to standard type"
						if iss.Children > 0 {
							reason = "Subtask has child issues and was promoted to standard type"
						}
						if _, err := ts.AddNote(ctx, "subtask_promoted", strings.ToUpper(data.Key), reason, nil); err != nil {
							return err
						}
					}
				}
				if len(rows) < batchSize {
					st.LinksStep = "links_own"
					st.LinksCursor = ""
				}

			case "links_own":
				var waitingLinks []importRecordRow
				if err := q.Select(ctx, &waitingLinks, `SELECT `+importRecordColumns+` FROM import_records
					WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND id > ?
					ORDER BY id LIMIT ?`,
					projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordLink, ImportRecordWaiting, st.LinksCursor, batchSize); err != nil {
					return err
				}
				if len(waitingLinks) > 0 {
					keySet := map[string]bool{}
					parsed := make([]jiraLinkRecordData, len(waitingLinks))
					for i, rec := range waitingLinks {
						_ = json.Unmarshal([]byte(rec.DataRaw), &parsed[i])
						keySet[strings.ToUpper(parsed[i].SourceKey)] = true
						keySet[strings.ToUpper(parsed[i].TargetKey)] = true
					}
					allKeys := slices.Sorted(maps.Keys(keySet))
					ownKeys, err := loadProjectKeysByExternal(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, allKeys)
					if err != nil {
						return err
					}
					canReadCache := map[string]bool{projectID: true}
					checkReadable := func(pid string) bool {
						if ok, seen := canReadCache[pid]; seen {
							return ok
						}
						_, err := turn.Service.project(ctx, q, turn.Actor, pid, canRead)
						ok := err == nil
						canReadCache[pid] = ok
						return ok
					}
					otherKeys, err := loadOtherReadableKeys(ctx, q, turn.Import.WorkspaceID, projectID, turn.Import.Source, turn.Import.SourceSite, allKeys, checkReadable)
					if err != nil {
						return err
					}

					for i, rec := range waitingLinks {
						st.LinksCursor = rec.ID
						data := parsed[i]
						if data.RunID != turn.Import.ID {
							st.Counts.PriorCrossLinks++
						}
						srcKey := strings.ToUpper(data.SourceKey)
						dstKey := strings.ToUpper(data.TargetKey)
						// Prefer this project's own records; only cross-project links may resolve against another readable project.
						srcRef, srcOK := ownKeys[srcKey]
						if !srcOK && data.CrossProject {
							srcRef, srcOK = otherKeys[srcKey]
						}
						dstRef, dstOK := ownKeys[dstKey]
						if !dstOK && data.CrossProject {
							dstRef, dstOK = otherKeys[dstKey]
						}

						if srcOK && dstOK {
							if srcRef.LocalID == dstRef.LocalID {
								if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
									return err
								}
								continue
							}
							var alive int
							if err := q.Get(ctx, &alive, `SELECT COUNT(*) FROM issues WHERE id IN (?, ?) AND deleted_at IS NULL`, srcRef.LocalID, dstRef.LocalID); err != nil {
								return err
							}
							if alive < 2 {
								if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
									return err
								}
								st.Counts.LinksLeftOut++
								continue
							}
							linkID, created, err := insertJiraIssueLink(ctx, q, srcRef.LocalID, dstRef.LocalID, data.Kind, nil, data.CreatedAt)
							if err != nil {
								return err
							}
							if data.PlaceholderURLID != "" {
								if err := q.Exec(ctx, `DELETE FROM issue_urls WHERE id = ? AND issue_id = ?`, data.PlaceholderURLID, data.LocalIssueID); err != nil {
									return err
								}
								data.PlaceholderURLID = ""
							}
							if _, err := ts.ResolveRecord(ctx, rec.ProjectID, jiraRecordLink, rec.ExternalID, linkID, data); err != nil {
								return err
							}
							if data.CrossProject {
								if created {
									st.Counts.CrossLinksResolved++
								} else {
									st.Counts.LinksExisting++
								}
							} else if created {
								st.Counts.LinksCreated++
							} else {
								st.Counts.LinksExisting++
							}
							continue
						}

						if data.CrossProject {
							// Leave waiting with a Jira /browse/ placeholder until the other project arrives (or becomes readable).
							otherKey := data.TargetKey
							if strings.EqualFold(otherKey, data.LocalKey) {
								otherKey = data.SourceKey
							}
							if data.PlaceholderURLID == "" && data.LocalIssueID != "" {
								browseURL := strings.TrimRight(turn.Connection.Address, "/") + "/browse/" + otherKey
								title := otherKey
								if data.OriginalName != "" {
									title = data.OriginalName + " " + otherKey
								}
								title, _ = jira.ClampRunes(title, jira.MaxIssueTitleRunes)
								u, merged, err := insertImportIssueURL(ctx, q, data.LocalIssueID, IssueURL{URL: browseURL, Title: title, Kind: "link", CreatedAt: data.CreatedAt}, nil)
								if err == nil && !merged {
									data.PlaceholderURLID = u.ID
									if err := updateImportRecordDataByID(ctx, q, rec.ID, data, nowMs); err != nil {
										return err
									}
								}
							}
							st.Counts.CrossLinksWaiting++
							if _, err := ts.AddNote(ctx, "cross_project_link_waiting", otherKey, "Cross-project link from "+data.LocalKey+" to "+otherKey+" waits for the other Jira project to be imported", nil); err != nil {
								return err
							}
							continue
						}

						st.Counts.LinksLeftOut++
						if _, err := ts.AddNote(ctx, "link_left_out", data.LocalKey, "Link between "+data.SourceKey+" and "+data.TargetKey+" was left out because the other issue was not imported", nil); err != nil {
							return err
						}
						if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
							return err
						}
					}
				}
				if len(waitingLinks) < batchSize {
					st.LinksStep = "links_other"
					st.LinksCursor = ""
				}

			case "links_other":
				var waitingOther []importRecordRow
				if err := q.Select(ctx, &waitingOther, `SELECT r.id, r.project_id, r.source, r.site, r.kind, r.external_id, r.local_id, r.state, r.data, r.created_at, r.updated_at
					FROM import_records r
					JOIN projects p ON p.id = r.project_id
					WHERE p.workspace_id = ? AND r.project_id <> ? AND r.source = ? AND r.site = ? AND r.kind = ? AND r.state = ? AND r.id > ?
					ORDER BY r.id LIMIT ?`,
					turn.Import.WorkspaceID, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordLink, ImportRecordWaiting, st.LinksCursor, batchSize); err != nil {
					return err
				}
				if len(waitingOther) > 0 {
					canReadCache := map[string]bool{projectID: true}
					checkReadable := func(pid string) bool {
						if ok, seen := canReadCache[pid]; seen {
							return ok
						}
						_, err := turn.Service.project(ctx, q, turn.Actor, pid, canRead)
						ok := err == nil
						canReadCache[pid] = ok
						return ok
					}
					keySet := map[string]bool{}
					parsed := make([]jiraLinkRecordData, len(waitingOther))
					for i, rec := range waitingOther {
						_ = json.Unmarshal([]byte(rec.DataRaw), &parsed[i])
						if !checkReadable(rec.ProjectID) {
							continue
						}
						if !strings.EqualFold(parsed[i].SourceKey, parsed[i].LocalKey) {
							keySet[strings.ToUpper(parsed[i].SourceKey)] = true
						}
						if !strings.EqualFold(parsed[i].TargetKey, parsed[i].LocalKey) {
							keySet[strings.ToUpper(parsed[i].TargetKey)] = true
						}
					}
					ownKeys, err := loadProjectKeysByExternal(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite, slices.Sorted(maps.Keys(keySet)))
					if err != nil {
						return err
					}
					lockedProjects := map[string]bool{projectID: true}
					for i, rec := range waitingOther {
						st.LinksCursor = rec.ID
						if !checkReadable(rec.ProjectID) {
							continue
						}
						data := parsed[i]
						var srcRef, dstRef wsKeyRef
						var srcOK, dstOK bool
						if strings.EqualFold(data.SourceKey, data.LocalKey) {
							srcRef = wsKeyRef{ProjectID: rec.ProjectID, Key: data.LocalKey, LocalID: data.LocalIssueID}
							srcOK = srcRef.LocalID != ""
							dstRef, dstOK = ownKeys[strings.ToUpper(data.TargetKey)]
						} else {
							dstRef = wsKeyRef{ProjectID: rec.ProjectID, Key: data.LocalKey, LocalID: data.LocalIssueID}
							dstOK = dstRef.LocalID != ""
							srcRef, srcOK = ownKeys[strings.ToUpper(data.SourceKey)]
						}
						if !srcOK || !dstOK {
							continue
						}
						if srcRef.LocalID == dstRef.LocalID {
							if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
								return err
							}
							continue
						}
						var alive int
						if err := q.Get(ctx, &alive, `SELECT COUNT(*) FROM issues WHERE id IN (?, ?) AND deleted_at IS NULL`, srcRef.LocalID, dstRef.LocalID); err != nil {
							return err
						}
						if alive < 2 {
							if err := skipWaitingRecord(ctx, q, rec.ID, nowMs); err != nil {
								return err
							}
							continue
						}
						linkID, created, err := insertJiraIssueLink(ctx, q, srcRef.LocalID, dstRef.LocalID, data.Kind, nil, data.CreatedAt)
						if err != nil {
							return err
						}
						if data.PlaceholderURLID != "" {
							if !lockedProjects[rec.ProjectID] {
								if err := lockProject(ctx, q, rec.ProjectID); err != nil {
									return err
								}
								lockedProjects[rec.ProjectID] = true
							}
							if err := q.Exec(ctx, `DELETE FROM issue_urls WHERE id = ? AND issue_id = ?`, data.PlaceholderURLID, data.LocalIssueID); err != nil {
								return err
							}
							data.PlaceholderURLID = ""
						}
						if _, err := ts.ResolveRecord(ctx, rec.ProjectID, jiraRecordLink, rec.ExternalID, linkID, data); err != nil {
							return err
						}
						if created {
							st.Counts.IncomingCrossDone++
						}
					}
				}
				if len(waitingOther) < batchSize {
					st.Phase = jiraRunPhaseFiles
					st.LinksStep = ""
					st.LinksCursor = ""
				}
			}

			ts.MarkProgress()
			return ts.SetPlace(st)
		})
		if err != nil {
			return jiraTurnError(err)
		}
		stepHook(jiraRunPhaseLinks)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func skipWaitingRecord(ctx context.Context, q *store.Q, id string, nowMs int64) error {
	return q.Exec(ctx, `UPDATE import_records SET state = ?, updated_at = ? WHERE id = ?`, ImportRecordSkipped, nowMs, id)
}

func wouldCreateParentCycle(ctx context.Context, q *store.Q, childID, parentID string) (bool, error) {
	cur := parentID
	for range jiraMaxParentDepth {
		if cur == "" {
			return false, nil
		}
		if cur == childID {
			return true, nil
		}
		var next *string
		err := q.Get(ctx, &next, `SELECT parent_id FROM issues WHERE id = ?`, cur)
		if store.NotFound(err) || next == nil {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		cur = *next
	}
	return true, nil
}

func insertJiraIssueLink(ctx context.Context, q *store.Q, srcID, dstID, kind string, createdBy *string, createdAt int64) (string, bool, error) {
	if srcID == dstID {
		return "", false, nil
	}
	if kind == jira.LinkKindRelates {
		srcID, dstID = min(srcID, dstID), max(srcID, dstID)
	}
	var existingID string
	err := q.Get(ctx, &existingID, `SELECT id FROM issue_links WHERE kind = ? AND ((source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?)) LIMIT 1`,
		kind, srcID, dstID, dstID, srcID)
	if err == nil && existingID != "" {
		return existingID, false, nil
	}
	if err != nil && !store.NotFound(err) {
		return "", false, err
	}
	id := store.NewID()
	if err := q.Insert(ctx, "issue_links", "id, source_id, target_id, kind, created_by, created_at, resolved_at",
		id, srcID, dstID, kind, createdBy, createdAt, nil); err != nil {
		return "", false, err
	}
	return id, true, nil
}

func (j *jiraImportSource) runImportOrderPhase(ctx context.Context, turn *ImportTurn, st *jiraRunState, stepHook func(string)) ImportTurnResult {
	projectID := deref(turn.Import.ProjectID)
	batchSize := turn.Service.jiraImportBatchSize()
	rewriter := compileJiraKeyRewriter(turn.Import.SourceSite, turn.Import.SourceKey)
	if st.OrderStep == "" {
		st.OrderStep = "rewrite"
		st.OrderCursor = ""
		st.OrderRankOffset = 0
	}

	for ctx.Err() == nil && st.Phase == jiraRunPhaseOrder {
		err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			if err := lockProject(ctx, q, projectID); err != nil {
				return err
			}
			var proj Project
			if err := q.Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
				return err
			}

			switch st.OrderStep {
			case "rewrite":
				var rows []importRecordRow
				if err := q.Select(ctx, &rows, `SELECT `+importRecordColumns+` FROM import_records
					WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND local_id IS NOT NULL AND id > ?
					ORDER BY id LIMIT ?`,
					projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordIssue, ImportRecordDone, st.OrderCursor, batchSize); err != nil {
					return err
				}
				type commentRow struct {
					ID   string `db:"id"`
					Body string `db:"body"`
				}
				type loadedItem struct {
					issueID     string
					title       string
					description string
					comments    []commentRow
				}
				var items []loadedItem
				refNums := map[int64]bool{}
				for _, r := range rows {
					st.OrderCursor = r.ID
					var d jiraIssueRecordData
					_ = json.Unmarshal([]byte(r.DataRaw), &d)
					if d.RunID != turn.Import.ID {
						continue
					}
					localID := deref(r.LocalID)
					if localID == "" {
						continue
					}
					var iss struct {
						Title       string `db:"title"`
						Description string `db:"description"`
						DeletedAt   *int64 `db:"deleted_at"`
					}
					if err := q.Get(ctx, &iss, `SELECT title, description, deleted_at FROM issues WHERE id = ?`, localID); store.NotFound(err) || iss.DeletedAt != nil {
						continue
					} else if err != nil {
						return err
					}
					var cms []commentRow
					if err := q.Select(ctx, &cms, `SELECT id, body FROM comments WHERE issue_id = ?`, localID); err != nil {
						return err
					}
					for _, n := range rewriter.referencedNumbers(iss.Description) {
						refNums[n] = true
					}
					for _, cm := range cms {
						for _, n := range rewriter.referencedNumbers(cm.Body) {
							refNums[n] = true
						}
					}
					items = append(items, loadedItem{issueID: localID, title: iss.Title, description: iss.Description, comments: cms})
				}
				if len(items) > 0 && len(refNums) > 0 {
					upperSrc := strings.ToUpper(turn.Import.SourceKey)
					extKeys := make([]string, 0, len(refNums))
					for n := range refNums {
						extKeys = append(extKeys, upperSrc+"-"+strconv.FormatInt(n, 10))
					}
					slices.Sort(extKeys)
					keyByNum := map[int64]string{}
					for i := 0; i < len(extKeys); i += jiraKeyLookupChunk {
						chunk := extKeys[i:min(i+jiraKeyLookupChunk, len(extKeys))]
						args := make([]any, 0, 5+len(chunk))
						args = append(args, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordByKey, ImportRecordDone)
						for _, k := range chunk {
							args = append(args, k)
						}
						var keyRows []struct {
							DataRaw string `db:"data"`
						}
						if err := q.Select(ctx, &keyRows, `SELECT data FROM import_records
							WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ?
							AND external_id IN (`+placeholders(len(chunk))+`)`, args...); err != nil {
							return err
						}
						for _, kr := range keyRows {
							var d jiraIssueRecordData
							_ = json.Unmarshal([]byte(kr.DataRaw), &d)
							if d.Number > 0 && d.KuraKey != "" {
								keyByNum[d.Number] = d.KuraKey
							}
						}
					}
					if len(keyByNum) > 0 {
						resolveNum := func(n int64) (string, bool) {
							k, ok := keyByNum[n]
							return k, ok
						}
						for _, item := range items {
							rewritten := rewriter.rewrite(item.description, resolveNum)
							if len(rewritten) > jira.MaxTextBytes {
								rewritten = truncateUTF8String(rewritten, jira.MaxTextBytes)
							}
							if rewritten != item.description {
								checks, checked := refs.Checklist(rewritten)
								if err := q.Exec(ctx, `UPDATE issues SET description = ?, checklist_total = ?, checklist_done = ? WHERE id = ?`, rewritten, checks, checked, item.issueID); err != nil {
									return err
								}
								if err := indexIssue(ctx, q, proj, Issue{ID: item.issueID, Title: item.title, Description: rewritten}); err != nil {
									return err
								}
							}
							for _, cm := range item.comments {
								nextBody := rewriter.rewrite(cm.Body, resolveNum)
								if len(nextBody) > jira.MaxTextBytes {
									nextBody = truncateUTF8String(nextBody, jira.MaxTextBytes)
								}
								if nextBody != cm.Body {
									if err := q.Exec(ctx, `UPDATE comments SET body = ? WHERE id = ?`, nextBody, cm.ID); err != nil {
										return err
									}
									if err := indexComment(ctx, q, proj.WorkspaceID, projectID, &item.issueID, nil, cm.ID, nextBody); err != nil {
										return err
									}
								}
							}
						}
					}
				}
				if len(rows) < batchSize {
					st.OrderStep = "rank"
					st.OrderCursor = ""
					st.OrderRankOffset = 0
					st.OrderLastRank = ""
				}

			case "rank":
				var rows []struct {
					LocalID string `db:"local_id"`
					DataRaw string `db:"data"`
				}
				if err := q.Select(ctx, &rows, `SELECT local_id, data FROM import_records
					WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND local_id IS NOT NULL`,
					projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordIssue, ImportRecordDone); err != nil {
					return err
				}
				type rankItem struct {
					issueID string
					rank    string
					num     int64
				}
				var thisRun []rankItem
				thisRunIDs := map[string]bool{}
				for _, r := range rows {
					var d jiraIssueRecordData
					_ = json.Unmarshal([]byte(r.DataRaw), &d)
					if d.RunID == turn.Import.ID && r.LocalID != "" {
						thisRun = append(thisRun, rankItem{issueID: r.LocalID, rank: d.Rank, num: d.Number})
						thisRunIDs[r.LocalID] = true
					}
				}
				if st.OrderRankOffset == 0 && st.OrderLastRank == "" && st.SecondRun {
					var existing []struct {
						ID   string `db:"id"`
						Rank string `db:"rank"`
					}
					if err := q.Select(ctx, &existing, `SELECT id, rank FROM issues WHERE project_id = ?`, projectID); err != nil {
						return err
					}
					for _, ex := range existing {
						if !thisRunIDs[ex.ID] && ex.Rank > st.OrderLastRank {
							st.OrderLastRank = ex.Rank
						}
					}
				}
				slices.SortFunc(thisRun, func(a, b rankItem) int {
					if st.HasAnyRank {
						aEmpty, bEmpty := a.rank == "", b.rank == ""
						if aEmpty != bEmpty {
							if aEmpty {
								return 1
							}
							return -1
						}
						if !aEmpty {
							if c := cmp.Compare(a.rank, b.rank); c != 0 {
								return c
							}
						}
					}
					if c := cmp.Compare(a.num, b.num); c != 0 {
						return c
					}
					return cmp.Compare(a.issueID, b.issueID)
				})
				end := min(st.OrderRankOffset+batchSize, len(thisRun))
				for i := st.OrderRankOffset; i < end; i++ {
					rank, err := store.RankBetween(st.OrderLastRank, "")
					if err != nil {
						return err
					}
					st.OrderLastRank = rank
					if err := q.Exec(ctx, `UPDATE issues SET rank = ? WHERE id = ?`, rank, thisRun[i].issueID); err != nil {
						return err
					}
				}
				st.OrderRankOffset = end
				if st.OrderRankOffset >= len(thisRun) {
					st.OrderStep = "mark"
					st.OrderRankOffset = 0
				}

			case "mark":
				if err := markProject(ctx, q, projectID); err != nil {
					return err
				}
				st.Phase = jiraRunPhaseHistory
				st.OrderStep = ""
				st.OrderCursor = ""
			}

			ts.MarkProgress()
			return ts.SetPlace(st)
		})
		if err != nil {
			return jiraTurnError(err)
		}
		stepHook(jiraRunPhaseOrder)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) runImportReportPhase(ctx context.Context, turn *ImportTurn, st *jiraRunState, stored jiraStoredMapping) ImportTurnResult {
	err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		rep, err := buildJiraImportReport(ctx, q, turn.Import, st, stored.DryRun, ts.NoteCounts())
		if err != nil {
			return err
		}
		if _, err := updateMovedFromJiraPage(ctx, q, ts, turn, st, rep, stored.Mapping.IncludeHistory, turn.Clock().UnixMilli()); err != nil {
			return err
		}
		rep.State = ImportStateDone
		stored.Report = &rep
		if err := ts.SetMapping(stored); err != nil {
			return err
		}
		if err := ts.SetPlace(map[string]any{}); err != nil {
			return err
		}
		ts.SetCounts(jiraFileProgressCounts(st))
		ts.MarkProgress()
		// Issues come in without a message each, so one for the project reloads its lists.
		return turn.Service.announce(ctx, q, turn.Actor,
			Event{WorkspaceID: turn.Import.WorkspaceID, ProjectID: turn.Import.ProjectID, Kind: "project.updated"})
	})
	if err != nil {
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeDone}
}

func buildJiraImportReport(ctx context.Context, q *store.Q, imp Import, st *jiraRunState, dryRun *JiraDryRun, noteCounts map[string]int64) (JiraImportReport, error) {
	c := st.Counts
	projectID := deref(imp.ProjectID)
	nc := maps.Clone(noteCounts)
	if nc == nil {
		nc = map[string]int64{}
	}

	var restrictedKeys []string
	if err := q.Select(ctx, &restrictedKeys, `SELECT external_id FROM import_notes WHERE import_id = ? AND reason = 'restricted_issue' ORDER BY id LIMIT ?`,
		imp.ID, jiraMaxReportKeys); err != nil {
		return JiraImportReport{}, err
	}
	if restrictedKeys == nil {
		restrictedKeys = []string{}
	}

	incomplete := 0
	if projectID != "" {
		var err error
		if incomplete, err = countIncompleteProject(ctx, q, projectID); err != nil {
			return JiraImportReport{}, err
		}
	}

	var limitLeftOut int64
	if st.LimitIssuesHit || st.LimitItemsHit {
		limitLeftOut = max(st.ApproxTotal-c.JiraIssues, 0)
	}
	jiraIssuesTotal := c.JiraIssues + limitLeftOut
	issueSkipped := c.RestrictedIssues + c.TooLargeIssues + c.MissingIssues + limitLeftOut
	issueExisting := c.ExistingIssues + c.DeletedHere
	commentTotal := c.JiraComments + c.RestrictedComments
	worklogTotal := c.JiraWorklogs + c.RestrictedWorklogs
	worklogSkipped := c.RestrictedWorklogs + c.BadWorklogs
	linksTotal := c.JiraLinks + c.PriorCrossLinks
	fileTotal := c.JiraFiles + c.RestrictedFiles
	fileSkipped := c.RestrictedFiles + c.FilesTooLarge + c.FilesMissing + c.FilesRefused + c.FilesFailed
	historyDetail := ""
	if c.HistorySkipped {
		historyDetail = "Change history was switched off"
	} else if c.HistoryParts > 0 {
		historyDetail = fmt.Sprintf("Saved in %d compressed part(s) on the wiki page %q", c.HistoryParts, jiraMovedFromJiraTitle)
	}

	rows := []JiraReportRow{
		{
			Kind: "issues", JiraCount: jiraIssuesTotal, ImportedCount: c.IssuesImported,
			ExistingCount: issueExisting, SkippedCount: issueSkipped,
			Difference: jiraIssuesTotal - c.IssuesImported - issueExisting,
		},
		{
			Kind: "comments", JiraCount: commentTotal, ImportedCount: c.CommentsImported,
			SkippedCount: c.RestrictedComments,
			Difference:   commentTotal - c.CommentsImported,
		},
		{
			Kind: "worklogs", JiraCount: worklogTotal, ImportedCount: c.WorklogsImported,
			SkippedCount: worklogSkipped,
			Difference:   worklogTotal - c.WorklogsImported,
		},
		{
			Kind: "links", JiraCount: linksTotal, ImportedCount: c.LinksCreated + c.CrossLinksResolved,
			ExistingCount: c.LinksExisting, SkippedCount: c.LinksLeftOut + c.CrossLinksWaiting,
			Difference: linksTotal - c.LinksCreated - c.LinksExisting - c.CrossLinksResolved,
		},
		{
			Kind: "remote_links", JiraCount: c.JiraRemoteLinks, ImportedCount: c.RemoteLinksCreated,
			SkippedCount: c.DroppedRemoteLinks,
			Difference:   c.JiraRemoteLinks - c.RemoteLinksCreated,
		},
		{
			Kind: "files", JiraCount: fileTotal, ImportedCount: c.FilesImported,
			ExistingCount: c.FilesExisting, SkippedCount: fileSkipped,
			Difference: fileTotal - c.FilesImported - c.FilesExisting,
		},
		{
			Kind: "history", JiraCount: c.HistoryChanges + c.HistoryLinesSkipped + c.HistoryEntriesLeftOut,
			ImportedCount: c.HistoryChanges,
			SkippedCount:  c.HistoryLinesSkipped + c.HistoryEntriesLeftOut,
			Difference:    c.HistoryLinesSkipped + c.HistoryEntriesLeftOut,
			Detail:        historyDetail,
		},
		{
			Kind: "statuses", JiraCount: c.StatusesCreated + c.StatusesExisting,
			ImportedCount: c.StatusesCreated, ExistingCount: c.StatusesExisting,
		},
		{
			Kind: "types", JiraCount: c.TypesCreated + c.TypesExisting,
			ImportedCount: c.TypesCreated, ExistingCount: c.TypesExisting,
		},
		{
			Kind: "custom_fields", JiraCount: c.FieldsCreated + c.FieldsExisting,
			ImportedCount: c.FieldsCreated, ExistingCount: c.FieldsExisting,
		},
		{
			Kind: "labels", JiraCount: c.LabelsCreated + c.LabelsReused + c.LabelsTooLong,
			ImportedCount: c.LabelsCreated, ExistingCount: c.LabelsReused, SkippedCount: c.LabelsTooLong,
			Difference: c.LabelsTooLong,
		},
		{
			Kind: "releases", JiraCount: c.ReleasesCreated + c.ReleasesExisting,
			ImportedCount: c.ReleasesCreated, ExistingCount: c.ReleasesExisting,
		},
		{
			Kind: "sprints", JiraCount: c.SprintsCreated + c.SprintsExisting,
			ImportedCount: c.SprintsCreated, ExistingCount: c.SprintsExisting,
		},
	}

	var diffs []JiraReportDiff
	addDiff := func(kind string, count int64, detail string) {
		if count > 0 {
			diffs = append(diffs, JiraReportDiff{Kind: kind, Count: count, Detail: detail})
		}
	}
	addDiff("restricted_issues", c.RestrictedIssues, "Issues with a security level were left out; keys are listed in restricted_issue_keys")
	addDiff("too_large_issues", c.TooLargeIssues, "Issues exceeding size or item limits were left out")
	addDiff("missing_issues", c.MissingIssues, "Issues deleted or moved during the import were left out")
	if st.LimitIssuesHit {
		diffs = append(diffs, JiraReportDiff{Kind: "issues_limit", Count: limitLeftOut, Detail: "Import stopped at the 100,000 issue limit; remaining issues were left out"})
	}
	if st.LimitItemsHit {
		diffs = append(diffs, JiraReportDiff{Kind: "items_limit", Count: limitLeftOut, Detail: "Import stopped at the 1,000,000 item limit; remaining issues were left out"})
	}
	addDiff("deleted_here", c.DeletedHere, "Previously imported issues deleted in Kura were not recreated")
	addDiff("issue_changed_since", c.ChangedSince, "Previously imported issues changed in Jira after the earlier run; Kura copies stayed unchanged")
	addDiff("issue_renumbered", c.RenumberedIssues, "Issues whose Jira number was already taken in Kura received the next free number")
	addDiff("restricted_comments", c.RestrictedComments, "Comments with visibility restrictions were left out")
	addDiff("internal_comments", c.InternalComments, `Internal Jira service comments start with "Internal comment in Jira"`)
	addDiff("restricted_worklogs", c.RestrictedWorklogs, "Work logs with visibility restrictions were left out")
	addDiff("worklog_duration", c.BadWorklogs, "Work logs outside 1 second to 31 days were left out")
	addDiff("epic_as_relates", c.EpicAsRelates, "Epic-to-epic parent links became relates links")
	addDiff("subtasks_promoted", c.SubtasksPromoted, "Subtasks whose parent was left out became standard issues without a parent")
	addDiff("parent_left_out", c.ParentsLeftOut, "Parent links to left-out or cyclic issues were left out")
	addDiff("links_left_out", c.LinksLeftOut, "Links to left-out issues were left out")
	addDiff("cross_project_links_waiting", c.CrossLinksWaiting, "Cross-project links keep a Jira link placeholder until the other project is imported")
	addDiff("cross_project_links_resolved", c.CrossLinksResolved+c.IncomingCrossDone, "Cross-project links connected to imported issues in the same workspace")
	addDiff("remote_links_dropped", c.DroppedRemoteLinks, "Web links that were not http/https or exceeded 2,000 bytes were left out")
	addDiff("demoted_sprints", c.DemotedSprints, "Extra active sprints were set to planned because Kura allows one active sprint")
	addDiff("earlier_sprints", c.EarlierSprints, "Earlier sprints on multi-sprint issues were not assigned")
	addDiff("resolution_date_not_done", c.DroppedResDates, "Finish dates on issues not in a done status were left out")
	addDiff("field_text_overflow", c.FieldOverflows, "Custom field texts over 5,000 bytes moved to sections at the end of the description")
	addDiff("estimate_out_of_range", c.InvalidEstimates, "Story points outside 0 to 1,000,000 were left empty")
	addDiff("start_after_due", c.StartAfterDue, "Start dates after due dates were left empty")
	addDiff("title_too_long", c.TitlesTooLong, "Issue titles over 300 characters were trimmed")
	addDiff("text_truncated", c.TextTruncated, "Texts over 500,000 bytes were truncated")
	addDiff("text_depth_exceeded", c.TextDepthExceeded, "Deeply nested texts over 100 levels were flattened")
	addDiff("label_too_long", c.LabelsTooLong, "Labels over 80 characters were left out")
	addDiff("assignees_as_text", c.AssigneesAsText, `Unmatched assignees or assignees without project access were stored in "Assignee in Jira"`)
	addDiff("watchers", c.Watchers, "Watchers were counted only and not subscribed")
	addDiff("votes", c.Votes, "Votes were counted only")
	if c.WithheldSafe(st.Withheld) {
		addDiff("credit_withheld", 1, "Only someone who manages the workspace in the browser can credit work to other accounts; other names were kept as text")
	}
	if !st.HasAnyRank {
		addDiff("no_rank_field", 1, "No Jira rank values were found; backlog order follows issue number")
	}
	addDiff("restricted_files", c.RestrictedFiles, "Files used only by restricted comments or work logs were left out")
	addDiff("unmatched_restricted_files", c.UnmatchedResFiles, "Files not proven visible on issues with unmatched or colliding-name restricted media references were left out")
	addDiff("file_too_large", c.FilesTooLarge, "Files exceeding KURA_MAX_UPLOAD_MB were left out; names and sizes are in import notes")
	addDiff("file_missing", c.FilesMissing, "Files no longer available in Jira were left out; names and sizes are in import notes")
	addDiff("file_refused", c.FilesRefused, "Files with disallowed addresses, redirects, or refused downloads were left out; names and sizes are in import notes")
	addDiff("file_failed", c.FilesFailed, "Files that failed to download after retries were left out; names and sizes are in import notes")
	addDiff("history_line_too_large", c.HistoryLinesSkipped, "History entries exceeding the upload limit were left out")
	addDiff("history_items_left_out", c.HistoryItemsLeftOut, "History items that could name a left-out issue, comment, work log or file were not saved")
	addDiff("history_missing", c.HistoryIssuesMissing, "Jira no longer returns the change history of these issues (deleted, moved or not visible); their keys are in the import notes")

	var priorityMerges []jira.PriorityMerge
	if dryRun != nil && len(dryRun.PriorityMerges) > 0 {
		priorityMerges = dryRun.PriorityMerges
		for _, pm := range priorityMerges {
			diffs = append(diffs, JiraReportDiff{
				Kind:   "priority_merged",
				Count:  int64(len(pm.Names)),
				Detail: "Priorities merged into " + pm.Priority + ": " + strings.Join(pm.Names, ", "),
			})
		}
	}
	if priorityMerges == nil {
		priorityMerges = []jira.PriorityMerge{}
	}
	relates := maps.Clone(st.RelatesLinks)
	if relates == nil {
		relates = map[string]int64{}
	}
	for _, name := range slices.Sorted(maps.Keys(relates)) {
		diffs = append(diffs, JiraReportDiff{
			Kind:   "relates_link_type",
			Count:  relates[name],
			Detail: fmt.Sprintf("Jira link type %q became relates", name),
		})
	}
	if diffs == nil {
		diffs = []JiraReportDiff{}
	}

	return JiraImportReport{
		ImportID:            imp.ID,
		ProjectID:           projectID,
		Source:              imp.Source,
		SourceKey:           imp.SourceKey,
		TargetKey:           imp.TargetKey,
		State:               imp.State,
		SecondRun:           st.SecondRun,
		Rows:                rows,
		Differences:         diffs,
		NoteCounts:          nc,
		RestrictedIssueKeys: restrictedKeys,
		IncompleteCount:     incomplete,
		Vouched:             st.Vouched,
		Withheld:            st.Withheld,
		PriorityMerges:      priorityMerges,
		RelatesLinks:        relates,
	}, nil
}

func (c jiraRunCounts) WithheldSafe(withheld bool) bool { return withheld }

// --- Jira key & /browse/ URL rewriting ---

var (
	jiraMarkdownLinkRe = regexp.MustCompile(`\[([^\]]*)\]\(([^)\s]+)\)`)
	jiraURLRe          = regexp.MustCompile(`(?i)\b(?:https?://|www\.)(?:[^\s<>\[\]()]|\([^\s<>\[\]()]*\))*`)
)

type jiraKeyRewriter struct {
	sitePrefix   string
	upperSrc     string
	keyRe        *regexp.Regexp
	browsePathRe *regexp.Regexp
	bareBrowseRe *regexp.Regexp
}

func compileJiraKeyRewriter(sourceSite, sourceKey string) *jiraKeyRewriter {
	upperSrc := strings.ToUpper(sourceKey)
	if upperSrc == "" {
		return nil
	}
	// Jira ADF/wiki text escaping turns "_" into "\_" in ordinary prose.
	escapedSrc := strings.ReplaceAll(regexp.QuoteMeta(upperSrc), "_", `\\?_`)
	return &jiraKeyRewriter{
		sitePrefix:   strings.TrimRight(sourceSite, "/"),
		upperSrc:     upperSrc,
		keyRe:        regexp.MustCompile(`(?i)` + escapedSrc + `-([1-9][0-9]*)`),
		browsePathRe: regexp.MustCompile(`(?i)^/browse/` + regexp.QuoteMeta(upperSrc) + `-([1-9][0-9]*)(?:[?#].*)?$`),
		bareBrowseRe: regexp.MustCompile(`(?i)(?:https?://[^\s<>\[\]()]*)?/browse/` + regexp.QuoteMeta(upperSrc) + `-([1-9][0-9]*)(?:$|[?#][^\s<>\[\]()]*)`),
	}
}

func (rw *jiraKeyRewriter) matchSiteBrowse(rawURL string) (int64, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		m := rw.browsePathRe.FindStringSubmatch(trimmed)
		if m == nil {
			return 0, false
		}
		n, err := strconv.ParseInt(m[1], 10, 64)
		return n, err == nil
	}
	if rw.sitePrefix == "" {
		return 0, false
	}
	norm := normalizeImportSite(trimmed)
	if !strings.HasPrefix(norm, rw.sitePrefix+"/browse/") {
		return 0, false
	}
	rest := strings.TrimPrefix(norm, rw.sitePrefix)
	m := rw.browsePathRe.FindStringSubmatch(rest)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	return n, err == nil
}

func (rw *jiraKeyRewriter) referencedNumbers(text string) []int64 {
	if rw == nil || text == "" || (!strings.ContainsRune(text, '-') && !strings.Contains(strings.ToLower(text), "/browse/")) {
		return nil
	}
	var nums []int64
	for _, m := range rw.keyRe.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
			nums = append(nums, n)
		}
	}
	return nums
}

func (rw *jiraKeyRewriter) rewrite(text string, resolve func(num int64) (string, bool)) string {
	if rw == nil || text == "" || (!strings.ContainsRune(text, '-') && !strings.Contains(strings.ToLower(text), "/browse/")) {
		return text
	}

	// Step 1: Markdown links pointing to /browse/<SRC>-<N>.
	out := jiraMarkdownLinkRe.ReplaceAllStringFunc(text, func(whole string) string {
		m := jiraMarkdownLinkRe.FindStringSubmatch(whole)
		if m == nil {
			return whole
		}
		label, target := m[1], m[2]
		num, ok := rw.matchSiteBrowse(target)
		if !ok {
			return whole
		}
		kuraKey, ok := resolve(num)
		if !ok {
			return whole
		}
		unescaped := strings.ReplaceAll(label, `\_`, `_`)
		origKey := rw.upperSrc + "-" + strconv.FormatInt(num, 10)
		if label == target || unescaped == target || strings.EqualFold(unescaped, origKey) || strings.TrimSpace(label) == "" {
			return kuraKey
		}
		return label + " (" + kuraKey + ")"
	})

	// Step 2: Bare URLs pointing to /browse/<SRC>-<N>, leaving other URLs untouched;
	// Step 3: Plain <SRC>-<N> keys outside URLs, respecting word boundaries.
	var b strings.Builder
	b.Grow(len(out))
	pos := 0
	for _, loc := range jiraURLRe.FindAllStringIndex(out, -1) {
		if loc[0] > pos {
			b.WriteString(rewritePlainJiraKeys(out[pos:loc[0]], rw.keyRe, resolve))
		}
		u := out[loc[0]:loc[1]]
		core := strings.TrimRight(u, ".,;:!?")
		trail := u[len(core):]
		if rw.bareBrowseRe.MatchString(core) {
			if num, ok := rw.matchSiteBrowse(core); ok {
				if kuraKey, ok := resolve(num); ok {
					b.WriteString(kuraKey)
					b.WriteString(trail)
					pos = loc[1]
					continue
				}
			}
		}
		b.WriteString(u)
		pos = loc[1]
	}
	if pos < len(out) {
		b.WriteString(rewritePlainJiraKeys(out[pos:], rw.keyRe, resolve))
	}
	return b.String()
}

// rewriteJiraBrowseAndKeys replaces Jira /browse/<SRC>-<N> links from sourceSite
// and plain <SRC>-<N> references with the Kura issue key returned by resolve.
func rewriteJiraBrowseAndKeys(text, sourceSite, sourceKey string, resolve func(num int64) (string, bool)) string {
	return compileJiraKeyRewriter(sourceSite, sourceKey).rewrite(text, resolve)
}

func rewritePlainJiraKeys(s string, keyRe *regexp.Regexp, resolve func(num int64) (string, bool)) string {
	locs := keyRe.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	pos := 0
	for _, m := range locs {
		start, end := m[0], m[1]
		if !jiraKeyBoundaryOK(s, start, end) {
			continue
		}
		numStr := s[m[2]:m[3]]
		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil {
			continue
		}
		kuraKey, ok := resolve(n)
		if !ok {
			continue
		}
		b.WriteString(s[pos:start])
		b.WriteString(kuraKey)
		pos = end
	}
	if pos == 0 {
		return s
	}
	b.WriteString(s[pos:])
	return b.String()
}

func jiraKeyBoundaryOK(s string, start, end int) bool {
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		if unicode.IsLetter(before) || unicode.IsDigit(before) || before == '_' || strings.ContainsRune("-/\\", before) {
			return false
		}
	}
	if end >= len(s) {
		return true
	}
	after, size := utf8.DecodeRuneInString(s[end:])
	if unicode.IsLetter(after) || unicode.IsDigit(after) || after == '_' {
		return false
	}
	if after == '-' || after == '/' {
		if end+size >= len(s) {
			return true
		}
		next, _ := utf8.DecodeRuneInString(s[end+size:])
		return !unicode.IsLetter(next) && !unicode.IsDigit(next) && next != '_'
	}
	return true
}

func truncateUTF8String(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	r, size := utf8.DecodeRuneInString(s[cut:])
	if r == utf8.RuneError && size == 1 {
		return s[:cut]
	}
	if cut+size <= maxBytes {
		return s[:cut+size]
	}
	return s[:cut]
}
