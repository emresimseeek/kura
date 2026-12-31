package jira

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits shared between Jira dry runs and imports, matching Kura's rules.
const (
	MaxProjectNameRunes = 80
	MaxStatusNameRunes  = 40
	MaxTypeNameRunes    = 40
	MaxFieldNameRunes   = 60
	MaxOptionRunes      = 100
	MaxSelectOptions    = 500
	MaxIssueTitleRunes  = 300
	MaxLabelNameRunes   = 80
	MaxReleaseNameRunes = 80
	MaxSprintNameRunes  = 80
	MaxFieldTextBytes   = 5_000
	MaxURLBytes         = 2_000
	MaxWorklogSeconds   = 31 * 24 * 60 * 60
	ReservedAssigneeFld = "Assignee in Jira"
	ReservedCompFld     = "Components"
	ReservedResFld      = "Resolution"
	ReservedOrigEstFld  = "Original estimate (hours)"
)

// Known Jira custom field schema keys.
const (
	CustomSchemaSprint          = "com.pyxis.greenhopper.jira:gh-sprint"
	CustomSchemaEpicLink        = "com.pyxis.greenhopper.jira:gh-epic-link"
	CustomSchemaRank            = "com.pyxis.greenhopper.jira:gh-lexo-rank"
	CustomSchemaText            = "com.atlassian.jira.plugin.system.customfieldtypes:textfield"
	CustomSchemaTextArea        = "com.atlassian.jira.plugin.system.customfieldtypes:textarea"
	CustomSchemaReadOnly        = "com.atlassian.jira.plugin.system.customfieldtypes:readonlyfield"
	CustomSchemaFloat           = "com.atlassian.jira.plugin.system.customfieldtypes:float"
	CustomSchemaDatePicker      = "com.atlassian.jira.plugin.system.customfieldtypes:datepicker"
	CustomSchemaDateTime        = "com.atlassian.jira.plugin.system.customfieldtypes:datetime"
	CustomSchemaURL             = "com.atlassian.jira.plugin.system.customfieldtypes:url"
	CustomSchemaSelect          = "com.atlassian.jira.plugin.system.customfieldtypes:select"
	CustomSchemaRadio           = "com.atlassian.jira.plugin.system.customfieldtypes:radiobuttons"
	CustomSchemaMultiSelect     = "com.atlassian.jira.plugin.system.customfieldtypes:multiselect"
	CustomSchemaMultiCheckbox   = "com.atlassian.jira.plugin.system.customfieldtypes:multicheckboxes"
	CustomSchemaUserPicker      = "com.atlassian.jira.plugin.system.customfieldtypes:userpicker"
	CustomSchemaMultiUserPicker = "com.atlassian.jira.plugin.system.customfieldtypes:multiuserpicker"
	CustomSchemaCascadingSelect = "com.atlassian.jira.plugin.system.customfieldtypes:cascadingselect"
	CustomSchemaPlanStart       = "com.atlassian.jpo:jpo-custom-field-baseline-start"
)

var (
	kuraProjectKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
	jiraIssueKeyRe   = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)-([1-9][0-9]*)$`)
)

// KeyIssue values reported when a Jira project key cannot be used as-is in Kura.
const (
	KeyIssueNone    = ""
	KeyIssueInvalid = "invalid_format"
	KeyIssueTaken   = "taken"
)

// Kura enum values produced by mapping.
const (
	TypeLevelEpic     = "epic"
	TypeLevelStandard = "standard"
	TypeLevelSubtask  = "subtask"

	StatusCategoryBacklog    = "backlog"
	StatusCategoryTodo       = "todo"
	StatusCategoryInProgress = "in_progress"
	StatusCategoryDone       = "done"

	PriorityNone   = "none"
	PriorityLow    = "low"
	PriorityMedium = "medium"
	PriorityHigh   = "high"
	PriorityUrgent = "urgent"

	ReleaseStatePlanned  = "planned"
	ReleaseStateReleased = "released"
	ReleaseStateArchived = "archived"

	SprintStatePlanned = "planned"
	SprintStateActive  = "active"
	SprintStateClosed  = "closed"

	LinkKindBlocks     = "blocks"
	LinkKindDuplicates = "duplicates"
	LinkKindRelates    = "relates"

	EmailStateMissing = "missing"
	EmailStateMasked  = "masked"
	EmailStatePresent = "present"

	FieldModeDirect      = "direct"
	FieldModeAsText      = "as_text"
	FieldModeUnsupported = "unsupported"
)

// MappedProject holds the Kura fields derived from a Jira project.
type MappedProject struct {
	SourceKey   string `json:"source_key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
	Archived    bool   `json:"archived"`
	HasLead     bool   `json:"has_lead"`
	LeadName    string `json:"lead_name,omitempty"`
}

// MappedIssueType proposes a Kura issue type level for a Jira issue type.
type MappedIssueType struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	KuraName       string `json:"kura_name"`
	Subtask        bool   `json:"subtask"`
	HierarchyLevel int    `json:"hierarchy_level"`
	Level          string `json:"level"`
	Truncated      bool   `json:"truncated,omitempty"`
}

// MappedStatus proposes a Kura status category for a Jira status.
type MappedStatus struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	KuraName      string `json:"kura_name"`
	JiraCategory  string `json:"jira_category"`
	Category      string `json:"category"`
	UnknownCat    bool   `json:"unknown_category,omitempty"`
	Added         bool   `json:"added,omitempty"`
	NameTruncated bool   `json:"name_truncated,omitempty"`
}

// MappedPriority maps a Jira priority name to a Kura priority.
type MappedPriority struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Priority string `json:"priority"`
	Known    bool   `json:"known"`
}

// PriorityMerge reports two or more Jira priorities mapped to the same Kura priority.
type PriorityMerge struct {
	Priority string   `json:"priority"`
	Names    []string `json:"names"`
}

// MappedRelease maps a Jira version to a Kura release.
type MappedRelease struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Notes       string  `json:"notes"`
	ReleaseDate *string `json:"release_date"`
	State       string  `json:"state"`
	Truncated   bool    `json:"truncated,omitempty"`
}

// MappedSprint maps a Jira sprint to a Kura sprint.
type MappedSprint struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	Goal          string  `json:"goal"`
	JiraState     string  `json:"jira_state"`
	State         string  `json:"state"`
	StartDate     *string `json:"start_date"`
	EndDate       *string `json:"end_date"`
	ActivatedDate string  `json:"activated_date,omitempty"`
	CompleteDate  string  `json:"complete_date,omitempty"`
	Demoted       bool    `json:"demoted,omitempty"`
	Truncated     bool    `json:"truncated,omitempty"`
}

// FieldCandidate describes a Jira custom field that may be chosen as points or start date.
type FieldCandidate struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Schema string `json:"schema"`
}

// SpecialFields identifies Jira fields handled outside generic custom fields.
type SpecialFields struct {
	SprintFieldID       string           `json:"sprint_field_id,omitempty"`
	EpicLinkFieldID     string           `json:"epic_link_field_id,omitempty"`
	RankFieldID         string           `json:"rank_field_id,omitempty"`
	PointsFieldID       string           `json:"points_field_id,omitempty"`
	StartDateFieldID    string           `json:"start_date_field_id,omitempty"`
	PointsCandidates    []FieldCandidate `json:"points_candidates,omitempty"`
	StartDateCandidates []FieldCandidate `json:"start_date_candidates,omitempty"`
}

// MappedCustomField describes how one Jira custom field maps to Kura.
type MappedCustomField struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	KuraName       string `json:"kura_name"`
	SchemaType     string `json:"schema_type"`
	SchemaCustom   string `json:"schema_custom,omitempty"`
	KuraType       string `json:"kura_type,omitempty"`
	Mode           string `json:"mode"`
	IssueCount     int64  `json:"issue_count"`
	OverflowCount  int64  `json:"overflow_count,omitempty"`
	OptionCount    int    `json:"option_count,omitempty"`
	TooManyOptions bool   `json:"too_many_options,omitempty"`
}

// MappedLink is a normalized Kura link derived from a Jira issue link.
type MappedLink struct {
	SourceKey    string `json:"source_key"`
	TargetKey    string `json:"target_key"`
	Kind         string `json:"kind"`
	OriginalName string `json:"original_name"`
	CrossProject bool   `json:"cross_project"`
}

// ValidProjectKey reports whether key matches Kura's project key rule: ^[A-Z][A-Z0-9]{1,9}$.
func ValidProjectKey(key string) bool {
	return kuraProjectKeyRe.MatchString(strings.ToUpper(strings.TrimSpace(key)))
}

// ProposeKey checks sourceKey against Kura's format and isTaken, returning a
// valid free proposal when sourceKey cannot be used as-is.
func ProposeKey(sourceKey, projectName string, isTaken func(string) bool) (proposed string, valid bool, issue string) {
	if isTaken == nil {
		isTaken = func(string) bool { return false }
	}
	upper := strings.ToUpper(strings.TrimSpace(sourceKey))
	formatOK := kuraProjectKeyRe.MatchString(upper)
	if formatOK && !isTaken(upper) {
		return upper, true, KeyIssueNone
	}
	if !formatOK {
		issue = KeyIssueInvalid
	} else {
		issue = KeyIssueTaken
	}

	base := cleanKeyCandidate(upper)
	if len(base) < 2 {
		base = cleanKeyCandidate(strings.ToUpper(projectName))
	}
	if len(base) < 2 {
		base = "PRJ"
	}
	if base[0] < 'A' || base[0] > 'Z' {
		base = "P" + base
	}
	if len(base) > 10 {
		base = base[:10]
	}
	if !isTaken(base) && kuraProjectKeyRe.MatchString(base) {
		return base, false, issue
	}
	for n := 2; n < 10000; n++ {
		suffix := strconv.Itoa(n)
		prefixMax := 10 - len(suffix)
		cand := base
		if len(cand) > prefixMax {
			cand = cand[:prefixMax]
		}
		cand += suffix
		if kuraProjectKeyRe.MatchString(cand) && !isTaken(cand) {
			return cand, false, issue
		}
	}
	return "PRJ", false, issue
}

func cleanKeyCandidate(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		}
	}
	out := b.String()
	if len(out) > 0 && out[0] >= '0' && out[0] <= '9' {
		out = "P" + out
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

// ClampRunes trims whitespace and truncates s to at most maxRunes valid UTF-8 runes.
func ClampRunes(s string, maxRunes int) (string, bool) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return strings.TrimSpace(s[:i]), true
		}
		n++
	}
	return s, false
}

// MapProjectSummary derives Kura project fields from a Jira project.
// Jira imports always create private Kura projects.
func MapProjectSummary(p Project) MappedProject {
	name, _ := ClampRunes(p.Name, MaxProjectNameRunes)
	if name == "" {
		name, _ = ClampRunes(p.Key, MaxProjectNameRunes)
	}
	mp := MappedProject{
		SourceKey:   strings.TrimSpace(p.Key),
		Name:        name,
		Description: strings.TrimSpace(p.Description),
		Visibility:  "private",
		Archived:    p.Archived,
	}
	if p.Lead != nil && (strings.TrimSpace(p.Lead.DisplayName) != "" || JiraUserKey(p.Lead) != "") {
		mp.HasLead = true
		mp.LeadName = strings.TrimSpace(p.Lead.DisplayName)
	}
	return mp
}

// MapIssueTypeLevel maps a Jira issue type to Kura's level (epic, standard, subtask).
// On Cloud, hierarchyLevel >= 1 becomes epic. On self-hosted Jira, types targeted by
// epic links become epic.
func MapIssueTypeLevel(kind Kind, t IssueType, epicTypeIDs map[string]bool) string {
	if t.Subtask {
		return TypeLevelSubtask
	}
	if kind == KindCloud {
		if t.HierarchyLevel >= 1 {
			return TypeLevelEpic
		}
		return TypeLevelStandard
	}
	if t.ID != "" && epicTypeIDs[t.ID] {
		return TypeLevelEpic
	}
	return TypeLevelStandard
}

// MapStatusCategory maps a Jira status to a Kura status category.
// A status named "Backlog" always maps to backlog; otherwise Jira statusCategory
// keys "new", "indeterminate", and "done" map to todo, in_progress, and done.
func MapStatusCategory(st Status) (category string, known bool) {
	if strings.EqualFold(strings.TrimSpace(st.Name), "Backlog") {
		return StatusCategoryBacklog, true
	}
	switch strings.ToLower(strings.TrimSpace(st.StatusCategory.Key)) {
	case "new":
		return StatusCategoryTodo, true
	case "indeterminate":
		return StatusCategoryInProgress, true
	case "done":
		return StatusCategoryDone, true
	default:
		return StatusCategoryTodo, false
	}
}

// The IDs of the statuses that EnsureOpenAndDoneStatuses adds.
const (
	AddedTodoStatusID = "kura:added:todo"
	AddedDoneStatusID = "kura:added:done"
)

// EnsureOpenAndDoneStatuses guarantees at least one open (non-done) status and
// at least one done status exist, adding "Todo" and/or "Done" when missing.
func EnsureOpenAndDoneStatuses(statuses []MappedStatus) (out []MappedStatus, added []string) {
	out = slices.Clone(statuses)
	hasOpen := false
	hasDone := false
	taken := make(map[string]bool, len(out))
	for _, st := range out {
		taken[strings.ToLower(strings.TrimSpace(st.KuraName))] = true
		if st.Category == StatusCategoryDone {
			hasDone = true
		} else {
			hasOpen = true
		}
	}
	pickName := func(base string) string {
		cand := base
		for n := 2; taken[strings.ToLower(cand)]; n++ {
			cand = base + " " + strconv.Itoa(n)
		}
		taken[strings.ToLower(cand)] = true
		return cand
	}
	if !hasOpen {
		name := pickName("Todo")
		out = append(out, MappedStatus{
			ID:           AddedTodoStatusID,
			Name:         name,
			KuraName:     name,
			JiraCategory: "new",
			Category:     StatusCategoryTodo,
			Added:        true,
		})
		added = append(added, name)
	}
	if !hasDone {
		name := pickName("Done")
		out = append(out, MappedStatus{
			ID:           AddedDoneStatusID,
			Name:         name,
			KuraName:     name,
			JiraCategory: "done",
			Category:     StatusCategoryDone,
			Added:        true,
		})
		added = append(added, name)
	}
	return out, added
}

// MapPriority maps a Jira priority name to Kura's priority enum.
func MapPriority(name string) (kura string, known bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "highest", "blocker", "critical":
		return PriorityUrgent, true
	case "high":
		return PriorityHigh, true
	case "major", "medium":
		return PriorityMedium, true
	case "low", "lowest", "minor", "trivial":
		return PriorityLow, true
	default:
		return PriorityNone, false
	}
}

// ValidPriority reports whether p is a valid Kura priority value.
func ValidPriority(p string) bool {
	switch p {
	case PriorityNone, PriorityLow, PriorityMedium, PriorityHigh, PriorityUrgent:
		return true
	}
	return false
}

// ValidTypeLevel reports whether level is a valid Kura issue type level.
func ValidTypeLevel(level string) bool {
	switch level {
	case TypeLevelEpic, TypeLevelStandard, TypeLevelSubtask:
		return true
	}
	return false
}

// ValidStatusCategory reports whether cat is a valid Kura status category.
func ValidStatusCategory(cat string) bool {
	switch cat {
	case StatusCategoryBacklog, StatusCategoryTodo, StatusCategoryInProgress, StatusCategoryDone:
		return true
	}
	return false
}

// FindPriorityMerges returns Kura priority buckets that received two or more distinct Jira priorities.
func FindPriorityMerges(priorities []MappedPriority) []PriorityMerge {
	order := []string{PriorityUrgent, PriorityHigh, PriorityMedium, PriorityLow, PriorityNone}
	buckets := map[string][]string{}
	seen := map[string]map[string]bool{}
	for _, p := range priorities {
		if p.Name == "" {
			continue
		}
		if seen[p.Priority] == nil {
			seen[p.Priority] = map[string]bool{}
		}
		if !seen[p.Priority][p.Name] {
			seen[p.Priority][p.Name] = true
			buckets[p.Priority] = append(buckets[p.Priority], p.Name)
		}
	}
	var out []PriorityMerge
	for _, kura := range order {
		names := buckets[kura]
		if len(names) >= 2 {
			slices.Sort(names)
			out = append(out, PriorityMerge{Priority: kura, Names: names})
		}
	}
	return out
}

// MapResolution maps resolution name and resolutiondate.
// resolutiondate becomes the Kura finish time only when statusCategory is done.
func MapResolution(resolutionName, resolutionDate, statusCategory string) (value string, resolvedAt *int64, droppedDate bool) {
	value = strings.TrimSpace(resolutionName)
	rawDate := strings.TrimSpace(resolutionDate)
	if rawDate == "" {
		return value, nil, false
	}
	ts, ok := ParseJiraTime(rawDate)
	if !ok {
		return value, nil, false
	}
	if statusCategory != StatusCategoryDone {
		return value, nil, true
	}
	return value, &ts, false
}

// MapVersion maps a Jira version to a Kura release.
func MapVersion(v Version) MappedRelease {
	name, trunc := ClampRunes(v.Name, MaxReleaseNameRunes)
	state := ReleaseStatePlanned
	if v.Archived {
		state = ReleaseStateArchived
	} else if v.Released {
		state = ReleaseStateReleased
	}
	var relDate *string
	if d, ok := ParseJiraDate(v.ReleaseDate); ok {
		relDate = &d
	}
	return MappedRelease{
		ID:          v.ID,
		Name:        name,
		Notes:       strings.TrimSpace(v.Description),
		ReleaseDate: relDate,
		State:       state,
		Truncated:   trunc,
	}
}

// MapSprintState maps a Jira sprint state to Kura's sprint state.
func MapSprintState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "active":
		return SprintStateActive
	case "closed":
		return SprintStateClosed
	default:
		return SprintStatePlanned
	}
}

// MapSprint maps a Jira sprint struct into a MappedSprint.
func MapSprint(sp Sprint) MappedSprint {
	name, trunc := ClampRunes(sp.Name, MaxSprintNameRunes)
	var startDate, endDate *string
	if d, ok := ParseJiraDate(sp.StartDate); ok {
		startDate = &d
	}
	if d, ok := ParseJiraDate(sp.EndDate); ok {
		endDate = &d
	}
	return MappedSprint{
		ID:            sp.ID,
		Name:          name,
		Goal:          strings.TrimSpace(sp.Goal),
		JiraState:     strings.ToLower(strings.TrimSpace(sp.State)),
		State:         MapSprintState(sp.State),
		StartDate:     startDate,
		EndDate:       endDate,
		ActivatedDate: strings.TrimSpace(sp.ActivatedDate),
		CompleteDate:  strings.TrimSpace(sp.CompleteDate),
		Truncated:     trunc,
	}
}

func sprintStartOrderKey(sp MappedSprint) int64 {
	if sp.ActivatedDate != "" {
		if ts, ok := ParseJiraTime(sp.ActivatedDate); ok {
			return ts
		}
	}
	if sp.StartDate != nil {
		if ts, ok := ParseJiraTime(*sp.StartDate); ok {
			return ts
		}
	}
	return 0
}

func sprintEndOrderKey(sp MappedSprint) int64 {
	if sp.CompleteDate != "" {
		if ts, ok := ParseJiraTime(sp.CompleteDate); ok {
			return ts
		}
	}
	if sp.EndDate != nil {
		if ts, ok := ParseJiraTime(*sp.EndDate); ok {
			return ts
		}
	}
	return sprintStartOrderKey(sp)
}

// ResolveActiveSprints keeps at most one active sprint (the one started last)
// and demotes any other active sprints to planned.
func ResolveActiveSprints(sprints []MappedSprint) (out []MappedSprint, demotedIDs []int64) {
	out = slices.Clone(sprints)
	winnerIdx := -1
	for i, sp := range out {
		if sp.State != SprintStateActive {
			continue
		}
		if winnerIdx < 0 {
			winnerIdx = i
			continue
		}
		a, b := sprintStartOrderKey(sp), sprintStartOrderKey(out[winnerIdx])
		if a > b || (a == b && sp.ID > out[winnerIdx].ID) {
			winnerIdx = i
		}
	}
	for i := range out {
		if out[i].State == SprintStateActive && i != winnerIdx {
			out[i].State = SprintStatePlanned
			out[i].Demoted = true
			demotedIDs = append(demotedIDs, out[i].ID)
		}
	}
	slices.Sort(demotedIDs)
	return out, demotedIDs
}

func sprintChoiceRank(sp MappedSprint) int {
	switch sp.JiraState {
	case "active":
		return 2
	case "closed":
		return 0
	default:
		return 1 // future / planned
	}
}

// ChooseIssueSprint picks an issue's active sprint (if any, preferring the one
// started last), otherwise a future sprint, otherwise the last closed sprint.
// Earlier sprint IDs are returned for reporting.
func ChooseIssueSprint(sprintIDs []int64, sprintByID map[int64]MappedSprint) (chosen int64, earlier []int64) {
	var known []MappedSprint
	seen := map[int64]bool{}
	for _, id := range sprintIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if sp, ok := sprintByID[id]; ok {
			known = append(known, sp)
		}
	}
	if len(known) == 0 {
		return 0, nil
	}
	best := known[0]
	for _, sp := range known[1:] {
		rSp, rBest := sprintChoiceRank(sp), sprintChoiceRank(best)
		switch {
		case rSp > rBest:
			best = sp
		case rSp == rBest && rSp == 2:
			a, b := sprintStartOrderKey(sp), sprintStartOrderKey(best)
			if a > b || (a == b && sp.ID > best.ID) {
				best = sp
			}
		case rSp == rBest:
			a, b := sprintEndOrderKey(sp), sprintEndOrderKey(best)
			if a > b || (a == b && sp.ID > best.ID) {
				best = sp
			}
		}
	}
	for _, sp := range known {
		if sp.ID != best.ID {
			earlier = append(earlier, sp.ID)
		}
	}
	return best.ID, earlier
}

// IsNumericField reports whether a Jira field can map to story points / estimate.
func IsNumericField(f Field) bool {
	return f.Custom && (f.Schema.Custom == CustomSchemaFloat || f.Schema.Type == "number")
}

// IsDateField reports whether a Jira field can map to Kura's start_date.
func IsDateField(f Field) bool {
	return f.Custom && (f.Schema.Custom == CustomSchemaDatePicker ||
		f.Schema.Custom == CustomSchemaPlanStart ||
		f.Schema.Type == "date" ||
		f.Schema.Type == "datetime")
}

// FindSpecialFields locates sprint, epic link, rank, story points, and start date fields.
func FindSpecialFields(fields []Field) SpecialFields {
	var sf SpecialFields
	for _, f := range fields {
		if !f.Custom {
			continue
		}
		switch f.Schema.Custom {
		case CustomSchemaSprint:
			if sf.SprintFieldID == "" {
				sf.SprintFieldID = f.ID
			}
			continue
		case CustomSchemaEpicLink:
			if sf.EpicLinkFieldID == "" {
				sf.EpicLinkFieldID = f.ID
			}
			continue
		case CustomSchemaRank:
			if sf.RankFieldID == "" {
				sf.RankFieldID = f.ID
			}
			continue
		}
		if IsNumericField(f) {
			sf.PointsCandidates = append(sf.PointsCandidates, FieldCandidate{
				ID: f.ID, Name: f.Name, Schema: firstNonEmptyStr(f.Schema.Custom, f.Schema.Type),
			})
			lower := strings.ToLower(strings.TrimSpace(f.Name))
			if lower == "story points" {
				sf.PointsFieldID = f.ID
			} else if sf.PointsFieldID == "" && lower == "story point estimate" {
				sf.PointsFieldID = f.ID
			}
		}
		if IsDateField(f) {
			sf.StartDateCandidates = append(sf.StartDateCandidates, FieldCandidate{
				ID: f.ID, Name: f.Name, Schema: firstNonEmptyStr(f.Schema.Custom, f.Schema.Type),
			})
			lower := strings.ToLower(strings.TrimSpace(f.Name))
			if sf.StartDateFieldID == "" && lower == "start date" {
				sf.StartDateFieldID = f.ID
			} else if sf.StartDateFieldID == "" && f.Schema.Custom == CustomSchemaPlanStart {
				sf.StartDateFieldID = f.ID
			}
		}
	}
	return sf
}

// MapCustomFieldKind classifies a Jira custom field for Kura.
// mode is "direct" (same kind), "as_text" (people, datetime, cascading choice),
// or "unsupported" (reported only).
func MapCustomFieldKind(f Field) (kuraType, mode string, supported bool) {
	if !f.Custom {
		return "", FieldModeUnsupported, false
	}
	switch f.Schema.Custom {
	case CustomSchemaText, CustomSchemaTextArea, CustomSchemaReadOnly:
		return "text", FieldModeDirect, true
	case CustomSchemaFloat:
		return "number", FieldModeDirect, true
	case CustomSchemaDatePicker, CustomSchemaPlanStart:
		return "date", FieldModeDirect, true
	case CustomSchemaURL:
		return "url", FieldModeDirect, true
	case CustomSchemaSelect, CustomSchemaRadio:
		return "select", FieldModeDirect, true
	case CustomSchemaMultiSelect, CustomSchemaMultiCheckbox:
		return "multi_select", FieldModeDirect, true
	case CustomSchemaUserPicker, CustomSchemaMultiUserPicker, CustomSchemaDateTime, CustomSchemaCascadingSelect:
		return "text", FieldModeAsText, true
	}
	if f.Schema.Custom != "" {
		return "", FieldModeUnsupported, false
	}
	switch f.Schema.Type {
	case "string":
		return "text", FieldModeDirect, true
	case "number":
		return "number", FieldModeDirect, true
	case "date":
		return "date", FieldModeDirect, true
	case "url":
		return "url", FieldModeDirect, true
	case "option":
		return "select", FieldModeDirect, true
	case "datetime", "user", "option-with-child":
		return "text", FieldModeAsText, true
	case "array":
		switch f.Schema.Items {
		case "option":
			return "multi_select", FieldModeDirect, true
		case "user":
			return "text", FieldModeAsText, true
		}
	}
	return "", FieldModeUnsupported, false
}

// MapIssueLink converts one Jira issue link relative to issueKey.
// Blocks and Duplicate keep their meaning and direction; all other types become relates.
func MapIssueLink(issueKey string, link IssueLink) (MappedLink, bool) {
	issueKey = strings.ToUpper(strings.TrimSpace(issueKey))
	var source, target string
	switch {
	case link.OutwardIssue != nil && strings.TrimSpace(link.OutwardIssue.Key) != "":
		source = issueKey
		target = strings.ToUpper(strings.TrimSpace(link.OutwardIssue.Key))
	case link.InwardIssue != nil && strings.TrimSpace(link.InwardIssue.Key) != "":
		source = strings.ToUpper(strings.TrimSpace(link.InwardIssue.Key))
		target = issueKey
	default:
		return MappedLink{}, false
	}
	if source == "" || target == "" || source == target {
		return MappedLink{}, false
	}
	kind, swap := classifyLinkKind(link.Type)
	if swap {
		source, target = target, source
	}
	srcProj, _ := ProjectKeyOfIssue(source)
	tgtProj, _ := ProjectKeyOfIssue(target)
	return MappedLink{
		SourceKey:    source,
		TargetKey:    target,
		Kind:         kind,
		OriginalName: strings.TrimSpace(link.Type.Name),
		CrossProject: srcProj != "" && tgtProj != "" && srcProj != tgtProj,
	}, true
}

func classifyLinkKind(lt IssueLinkType) (kind string, swap bool) {
	// Check outward first: passive outward labels mean Jira's outward edge points
	// from target to source (e.g. "A is blocked by B" => B blocks A).
	switch strings.ToLower(strings.TrimSpace(lt.Outward)) {
	case "block", "blocks":
		return LinkKindBlocks, false
	case "is blocked by", "blocked by":
		return LinkKindBlocks, true
	case "duplicate", "duplicates":
		return LinkKindDuplicates, false
	case "is duplicated by", "duplicated by":
		return LinkKindDuplicates, true
	}
	switch strings.ToLower(strings.TrimSpace(lt.Inward)) {
	case "is blocked by", "blocked by":
		return LinkKindBlocks, false
	case "block", "blocks":
		return LinkKindBlocks, true
	case "is duplicated by", "duplicated by":
		return LinkKindDuplicates, false
	case "duplicate", "duplicates":
		return LinkKindDuplicates, true
	}
	switch strings.ToLower(strings.TrimSpace(lt.Name)) {
	case "block", "blocks":
		return LinkKindBlocks, false
	case "is blocked by", "blocked by":
		return LinkKindBlocks, true
	case "duplicate", "duplicates":
		return LinkKindDuplicates, false
	case "is duplicated by", "duplicated by":
		return LinkKindDuplicates, true
	}
	return LinkKindRelates, false
}

// MapRemoteLink validates a Jira web link for Kura (http and https only).
func MapRemoteLink(rl RemoteLink) (ok bool, reason string) {
	raw := strings.TrimSpace(rl.Object.URL)
	if raw == "" {
		return false, "empty_url"
	}
	if len(raw) > MaxURLBytes {
		return false, "url_too_long"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false, "invalid_url"
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false, "unsupported_scheme"
	}
	if u.Host == "" {
		return false, "invalid_url"
	}
	return true, ""
}

// IsMaskedEmail classifies a Jira user email address without guessing masked forms back.
// Returns (normalizedLowerEmail, state) where state is missing, masked, or present.
func IsMaskedEmail(raw string) (normalized, state string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", EmailStateMissing
	}
	if strings.ContainsAny(trimmed, "*•") || strings.Contains(trimmed, "...") || !strings.ContainsRune(trimmed, '@') {
		return "", EmailStateMasked
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address != trimmed {
		return "", EmailStateMasked
	}
	_, domain, ok := strings.Cut(addr.Address, "@")
	if !ok || domain == "" || !strings.ContainsRune(domain, '.') {
		return "", EmailStateMasked
	}
	return strings.ToLower(addr.Address), EmailStatePresent
}

// JiraUserKey returns the stable identifier for a Jira user across Cloud and Server.
func JiraUserKey(u *User) string {
	if u == nil {
		return ""
	}
	if id := strings.TrimSpace(u.AccountID); id != "" {
		return id
	}
	if k := strings.TrimSpace(u.Key); k != "" {
		return k
	}
	return strings.TrimSpace(u.Name)
}

// ParseJiraTime parses Jira ISO/RFC3339 timestamps (including +0000 offsets) into Unix milliseconds.
func ParseJiraTime(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999-0700",
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04:05.999Z0700",
		"2006-01-02T15:04:05Z0700",
		time.DateOnly,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

// ParseJiraDate extracts a validated YYYY-MM-DD calendar date from a Jira date or timestamp string.
func ParseJiraDate(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if len(s) >= 10 {
		prefix := s[:10]
		if _, err := time.Parse(time.DateOnly, prefix); err == nil {
			return prefix, true
		}
	}
	return "", false
}

// ParseIssueNumber extracts the numeric part of a Jira issue key such as OPS-12.
func ParseIssueNumber(key string) (int64, bool) {
	m := jiraIssueKeyRe.FindStringSubmatch(strings.TrimSpace(key))
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// ProjectKeyOfIssue returns the upper-cased project key prefix of a Jira issue key.
func ProjectKeyOfIssue(key string) (string, bool) {
	m := jiraIssueKeyRe.FindStringSubmatch(strings.TrimSpace(key))
	if m == nil {
		return "", false
	}
	return strings.ToUpper(m[1]), true
}

// IsRestrictedIssue reports whether raw issue fields carry a non-empty Jira security level.
func IsRestrictedIssue(fields map[string]json.RawMessage) bool {
	raw, ok := fields["security"]
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var sec map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sec); err != nil {
		return true
	}
	return len(sec) > 0
}

// ExtractRawText converts a raw Jira description, environment, comment, or worklog body to Markdown.
func ExtractRawText(kind Kind, raw json.RawMessage) TextResult {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return TextResult{}
	}
	if kind == KindCloud {
		return ConvertADF(raw)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return ConvertWiki(s)
	}
	return ConvertADF(raw)
}

// ExtractCustomFieldValue inspects one Jira custom field value for dry run and mapping.
// Text values longer than 5,000 bytes set overflow=true so they move to the description.
func ExtractCustomFieldValue(kind Kind, f Field, mode string, raw json.RawMessage) (empty, overflow bool, textRes TextResult, options []string) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == `""` || trimmed == "[]" {
		return true, false, TextResult{}, nil
	}
	if mode == FieldModeUnsupported {
		return false, false, TextResult{}, nil
	}
	switch {
	case f.Schema.Custom == CustomSchemaTextArea:
		res := ExtractRawText(kind, raw)
		if strings.TrimSpace(res.Markdown) == "" {
			return true, false, res, nil
		}
		return false, len(res.Markdown) > MaxFieldTextBytes, res, nil
	case f.Schema.Custom == CustomSchemaFloat || (f.Schema.Custom == "" && f.Schema.Type == "number"):
		var n json.Number
		if err := json.Unmarshal(raw, &n); err != nil {
			return true, false, TextResult{}, nil
		}
		return false, false, TextResult{}, nil
	case f.Schema.Custom == CustomSchemaDatePicker || f.Schema.Custom == CustomSchemaPlanStart || (f.Schema.Custom == "" && f.Schema.Type == "date"):
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || strings.TrimSpace(s) == "" {
			return true, false, TextResult{}, nil
		}
		_, ok := ParseJiraDate(s)
		return !ok, false, TextResult{}, nil
	case f.Schema.Custom == CustomSchemaDateTime || (f.Schema.Custom == "" && f.Schema.Type == "datetime"):
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || strings.TrimSpace(s) == "" {
			return true, false, TextResult{}, nil
		}
		return false, len(s) > MaxFieldTextBytes, TextResult{Markdown: s}, nil
	case f.Schema.Custom == CustomSchemaURL || (f.Schema.Custom == "" && f.Schema.Type == "url"):
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || strings.TrimSpace(s) == "" {
			return true, false, TextResult{}, nil
		}
		return false, len(s) > MaxURLBytes, TextResult{Markdown: s}, nil
	case f.Schema.Custom == CustomSchemaSelect || f.Schema.Custom == CustomSchemaRadio || (f.Schema.Custom == "" && f.Schema.Type == "option"):
		var opt struct {
			Value string `json:"value"`
			Name  string `json:"name"`
		}
		if err := json.Unmarshal(raw, &opt); err == nil {
			v := strings.TrimSpace(firstNonEmptyStr(opt.Value, opt.Name))
			if v == "" {
				return true, false, TextResult{}, nil
			}
			return false, false, TextResult{}, []string{v}
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil && strings.TrimSpace(s) != "" {
			return false, false, TextResult{}, []string{strings.TrimSpace(s)}
		}
		return true, false, TextResult{}, nil
	case f.Schema.Custom == CustomSchemaMultiSelect || f.Schema.Custom == CustomSchemaMultiCheckbox || (f.Schema.Custom == "" && f.Schema.Type == "array" && f.Schema.Items == "option"):
		var items []struct {
			Value string `json:"value"`
			Name  string `json:"name"`
		}
		if err := json.Unmarshal(raw, &items); err == nil {
			for _, it := range items {
				if v := strings.TrimSpace(firstNonEmptyStr(it.Value, it.Name)); v != "" {
					options = append(options, v)
				}
			}
			return len(options) == 0, false, TextResult{}, options
		}
		var strs []string
		if err := json.Unmarshal(raw, &strs); err == nil {
			for _, s := range strs {
				if v := strings.TrimSpace(s); v != "" {
					options = append(options, v)
				}
			}
			return len(options) == 0, false, TextResult{}, options
		}
		return true, false, TextResult{}, nil
	case f.Schema.Custom == CustomSchemaCascadingSelect || (f.Schema.Custom == "" && f.Schema.Type == "option-with-child"):
		var opt struct {
			Value string `json:"value"`
			Child *struct {
				Value string `json:"value"`
			} `json:"child"`
		}
		if err := json.Unmarshal(raw, &opt); err != nil {
			return true, false, TextResult{}, nil
		}
		s := strings.TrimSpace(opt.Value)
		if opt.Child != nil && strings.TrimSpace(opt.Child.Value) != "" {
			s += " / " + strings.TrimSpace(opt.Child.Value)
		}
		if s == "" {
			return true, false, TextResult{}, nil
		}
		return false, len(s) > MaxFieldTextBytes, TextResult{Markdown: s}, nil
	case f.Schema.Custom == CustomSchemaUserPicker || (f.Schema.Custom == "" && f.Schema.Type == "user"):
		var u User
		if err := json.Unmarshal(raw, &u); err != nil {
			return true, false, TextResult{}, nil
		}
		s := strings.TrimSpace(firstNonEmptyStr(u.DisplayName, u.Name))
		if s == "" {
			return true, false, TextResult{}, nil
		}
		return false, len(s) > MaxFieldTextBytes, TextResult{Markdown: s}, nil
	case f.Schema.Custom == CustomSchemaMultiUserPicker || (f.Schema.Custom == "" && f.Schema.Type == "array" && f.Schema.Items == "user"):
		var users []User
		if err := json.Unmarshal(raw, &users); err != nil {
			return true, false, TextResult{}, nil
		}
		var names []string
		for _, u := range users {
			if s := strings.TrimSpace(firstNonEmptyStr(u.DisplayName, u.Name)); s != "" {
				names = append(names, s)
			}
		}
		if len(names) == 0 {
			return true, false, TextResult{}, nil
		}
		s := strings.Join(names, ", ")
		return false, len(s) > MaxFieldTextBytes, TextResult{Markdown: s}, nil
	default:
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if strings.TrimSpace(s) == "" {
				return true, false, TextResult{}, nil
			}
			return false, len(s) > MaxFieldTextBytes, TextResult{Markdown: s}, nil
		}
		return false, len(trimmed) > MaxFieldTextBytes, TextResult{Markdown: trimmed}, nil
	}
}

// FindRestrictedOnlyAttachments splits an issue's attachments into kept and
// dropped. An attachment referenced by a restricted comment/worklog and NOT
// proven visible is dropped. A visible reference proves an attachment is visible
// only when it matches by attachment ID or by a filename unique on the issue.
//
// If a restricted reference matches only by name and several attachments share
// that name, every matching attachment not visible by ID is dropped and counted
// in unmatchedDropped. In Jira Cloud REST API v3, ADF media attrs.id is an
// Atlassian Media Services UUID rather than the numeric attachment ID from
// fields.attachment, and no metadata field maps between them. Any unmatched
// non-external restricted file reference is treated as unsafe: every attachment
// not proven visible is dropped and counted in unmatchedDropped.
func FindRestrictedOnlyAttachments(attachments []Attachment, visibleRefs, restrictedRefs []TextFileRef) (kept, dropped []Attachment, unmatchedDropped int) {
	if len(attachments) == 0 {
		return nil, nil, 0
	}
	attByID := make(map[string]bool, len(attachments))
	attCountByName := make(map[string]int, len(attachments))
	for _, att := range attachments {
		if id := strings.TrimSpace(string(att.ID)); id != "" {
			attByID[id] = true
		}
		if name := strings.ToLower(strings.TrimSpace(att.Filename)); name != "" {
			attCountByName[name]++
		}
	}
	visIDs, visNames, _ := resolveFileRefs(visibleRefs, attByID, attCountByName)
	resIDs, resNames, resUnmatched := resolveFileRefs(restrictedRefs, attByID, attCountByName)
	for _, att := range attachments {
		id := strings.TrimSpace(string(att.ID))
		name := strings.ToLower(strings.TrimSpace(att.Filename))
		uniqueName := name != "" && attCountByName[name] == 1
		resByID := id != "" && resIDs[id]
		resByName := name != "" && resNames[name]
		visByID := id != "" && visIDs[id]
		visByName := name != "" && visNames[name]
		inVis := visByID || (visByName && uniqueName)
		switch {
		case (resByID || (resByName && uniqueName)) && !inVis:
			dropped = append(dropped, att)
		case ((resByName && !uniqueName) || resUnmatched) && !inVis:
			dropped = append(dropped, att)
			unmatchedDropped++
		default:
			kept = append(kept, att)
		}
	}
	return kept, dropped, unmatchedDropped
}

func resolveFileRefs(refs []TextFileRef, attByID map[string]bool, attCountByName map[string]int) (matchedIDs, matchedNames map[string]bool, hasUnmatched bool) {
	matchedIDs = map[string]bool{}
	matchedNames = map[string]bool{}
	for _, ref := range refs {
		if ref.External {
			continue
		}
		id := strings.TrimSpace(ref.ID)
		if id != "" && attByID[id] {
			matchedIDs[id] = true
			continue
		}
		name := strings.ToLower(strings.TrimSpace(ref.Name))
		if name != "" && attCountByName[name] > 0 {
			matchedNames[name] = true
			continue
		}
		if id != "" || name != "" {
			hasUnmatched = true
		}
	}
	return matchedIDs, matchedNames, hasUnmatched
}

// Names hands out names that are not taken yet. It remembers where the numbers of a
// stem go on, so that many alike names cost one pass together and not one pass each.
type Names struct {
	taken map[string]bool
	next  map[nameStem]int
}

// nameStem is what stands before a number of a given length, in lower case.
type nameStem struct {
	prefix string
	digits int
}

// NewNames starts from the taken names, in lower case, and records new ones in that map.
func NewNames(taken map[string]bool) *Names {
	return &Names{taken: taken, next: map[nameStem]int{}}
}

// Unique clamps base to maxRunes and appends " (2)", " (3)", ... until the
// lower-cased result is not taken, then records it.
func (n *Names) Unique(base, fallback string, maxRunes int) (string, bool) {
	clamped, trunc := ClampRunes(base, maxRunes)
	if clamped == "" {
		clamped, _ = ClampRunes(fallback, maxRunes)
	}
	cand := clamped
	if n.taken[strings.ToLower(cand)] {
		cand = n.numbered(clamped, maxRunes)
	}
	n.taken[strings.ToLower(cand)] = true
	return cand, trunc
}

// numbered returns name with the lowest free number.
func (n *Names) numbered(name string, maxRunes int) string {
	// A longer number leaves less room for the name, so each length has a stem of its own.
	for digits, from, to := 1, 2, 10; ; digits, from, to = digits+1, to, to*10 {
		prefix, _ := ClampRunes(name, maxRunes-len(" ()")-digits)
		stem := nameStem{strings.ToLower(prefix), digits}
		for i := max(from, n.next[stem]); i < to; i++ {
			cand := prefix + " (" + strconv.Itoa(i) + ")"
			if !n.taken[strings.ToLower(cand)] {
				n.next[stem] = i + 1
				return cand
			}
		}
		n.next[stem] = to
	}
}

// UniqueName is Names.Unique for a single name.
func UniqueName(base, fallback string, maxRunes int, taken map[string]bool) (string, bool) {
	return NewNames(taken).Unique(base, fallback, maxRunes)
}

// UniqueTypeNames assigns collision-free Kura issue type names (max 40 runes).
func UniqueTypeNames(types []MappedIssueType) []MappedIssueType {
	out := slices.Clone(types)
	names := NewNames(map[string]bool{})
	for i := range out {
		var trunc bool
		out[i].KuraName, trunc = names.Unique(out[i].Name, out[i].ID, MaxTypeNameRunes)
		out[i].Truncated = out[i].Truncated || trunc
	}
	return out
}

// UniqueStatusNames assigns collision-free Kura status names (max 40 runes).
func UniqueStatusNames(statuses []MappedStatus) []MappedStatus {
	out := slices.Clone(statuses)
	names := NewNames(map[string]bool{})
	for i := range out {
		var trunc bool
		out[i].KuraName, trunc = names.Unique(out[i].Name, out[i].ID, MaxStatusNameRunes)
		out[i].NameTruncated = out[i].NameTruncated || trunc
	}
	return out
}

// UniqueReleaseNames assigns collision-free Kura release names (max 80 runes).
func UniqueReleaseNames(releases []MappedRelease) []MappedRelease {
	out := slices.Clone(releases)
	names := NewNames(map[string]bool{})
	for i := range out {
		var trunc bool
		out[i].Name, trunc = names.Unique(out[i].Name, out[i].ID, MaxReleaseNameRunes)
		out[i].Truncated = out[i].Truncated || trunc
	}
	return out
}

// UniqueFieldNames assigns collision-free Kura field names (max 60 runes)
// avoiding Kura reserved import fields and duplicate Jira field names.
func UniqueFieldNames(fields []MappedCustomField, reserved ...string) []MappedCustomField {
	out := slices.Clone(fields)
	taken := map[string]bool{}
	for _, r := range reserved {
		if r != "" {
			taken[strings.ToLower(strings.TrimSpace(r))] = true
		}
	}
	names := NewNames(taken)
	for i := range out {
		if out[i].Mode == FieldModeUnsupported {
			continue
		}
		out[i].KuraName, _ = names.Unique(out[i].Name, out[i].ID, MaxFieldNameRunes)
	}
	return out
}

// SortStringsClone returns a sorted deduplicated copy of in.
func SortStringsClone(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// CloneMap returns a shallow copy of m (or nil if empty).
func CloneMap[K comparable, V any](m map[K]V) map[K]V {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

// EscapeFilePlaceholder returns the escaped Markdown placeholder that adf.go
// and wiki.go emit for a local attachment name before the file is imported.
func EscapeFilePlaceholder(name string) string {
	return `\[` + escapeText(name, false) + `\]`
}

// SortFieldCandidates sorts candidates deterministically by name then ID.
func SortFieldCandidates(in []FieldCandidate) {
	slices.SortFunc(in, func(a, b FieldCandidate) int {
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}
