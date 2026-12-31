// Package jira reads projects, metadata, issues, comments, work logs,
// remote links, sprints, history, and attachments from Jira Cloud (/rest/api/3)
// and self-hosted Jira Data Center / Server (/rest/api/2). It only reads.
package jira

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Kind identifies the Jira deployment flavor.
type Kind string

const (
	// KindCloud targets Jira Cloud REST API v3 with Basic auth (email + API token).
	KindCloud Kind = "cloud"
	// KindServer targets self-hosted Jira Data Center / Server REST API v2 with a Bearer PAT.
	KindServer Kind = "server"
)

// Reading and safety limits from the Jira import design.
const (
	MaxIssues       = 100_000
	MaxItems        = 1_000_000
	MaxJSONBytes    = 32 << 20
	MaxTextBytes    = 500_000
	MaxTextDepth    = 100
	RequestTimeout  = 60 * time.Second
	FileTimeout     = 10 * time.Minute
	DefaultPageSize = 50
	NearLimitPause  = time.Second
	MaxInlineWait   = 60 * time.Second
	BackoffBase     = 2 * time.Second
	MaxRetries      = 4
	FallbackWait    = 5 * time.Minute
	MaxPrevKeys     = 50
	MaxBulkIssues   = 1000
)

// FlexID decodes JSON IDs that Jira returns as either strings or integers.
type FlexID string

func (id *FlexID) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*id = ""
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		*id = FlexID(str)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(data, &num); err != nil {
		return err
	}
	*id = FlexID(num.String())
	return nil
}

func (id FlexID) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(id))
}

// ServerInfo is returned by GET /rest/api/{2,3}/serverInfo.
type ServerInfo struct {
	BaseURL        string `json:"baseUrl"`
	Version        string `json:"version"`
	DeploymentType string `json:"deploymentType"`
	ServerTitle    string `json:"serverTitle"`
	ServerTimeZone string `json:"serverTimeZone"`
}

// User represents a Jira Cloud or self-hosted user reference.
type User struct {
	AccountID    string  `json:"accountId,omitempty"`
	AccountType  string  `json:"accountType,omitempty"`
	Name         string  `json:"name,omitempty"`
	Key          string  `json:"key,omitempty"`
	DisplayName  string  `json:"displayName,omitempty"`
	EmailAddress *string `json:"emailAddress,omitempty"`
	Active       bool    `json:"active"`
	TimeZone     string  `json:"timeZone,omitempty"`
}

// Project represents a Jira project.
type Project struct {
	ID             string      `json:"id"`
	Key            string      `json:"key"`
	Name           string      `json:"name"`
	Description    string      `json:"description,omitempty"`
	ProjectTypeKey string      `json:"projectTypeKey,omitempty"`
	Style          string      `json:"style,omitempty"`
	Archived       bool        `json:"archived,omitempty"`
	Lead           *User       `json:"lead,omitempty"`
	IssueTypes     []IssueType `json:"issueTypes,omitempty"`
}

// Field describes a Jira system or custom field.
type Field struct {
	ID          string      `json:"id"`
	Key         string      `json:"key,omitempty"`
	Name        string      `json:"name"`
	Custom      bool        `json:"custom"`
	Schema      FieldSchema `json:"schema"`
	ClauseNames []string    `json:"clauseNames,omitempty"`
}

// FieldSchema describes a field's Jira type metadata.
type FieldSchema struct {
	Type     string `json:"type"`
	Items    string `json:"items,omitempty"`
	System   string `json:"system,omitempty"`
	Custom   string `json:"custom,omitempty"`
	CustomID int64  `json:"customId,omitempty"`
}

// IssueTypeWithStatuses is returned by GET /rest/api/{2,3}/project/{key}/statuses.
type IssueTypeWithStatuses struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Subtask  bool     `json:"subtask"`
	Statuses []Status `json:"statuses"`
}

// Status describes a Jira workflow status.
type Status struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Description    string         `json:"description,omitempty"`
	StatusCategory StatusCategory `json:"statusCategory"`
}

// StatusCategory groups statuses into new, indeterminate, or done.
type StatusCategory struct {
	ID        int64  `json:"id"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	ColorName string `json:"colorName,omitempty"`
}

// IssueType describes a Jira issue type.
type IssueType struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Subtask        bool   `json:"subtask"`
	HierarchyLevel int    `json:"hierarchyLevel,omitempty"`
}

// Priority describes a Jira issue priority.
type Priority struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Resolution describes a Jira issue resolution.
type Resolution struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Component describes a Jira project component.
type Component struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Lead        *User  `json:"lead,omitempty"`
	Archived    bool   `json:"archived,omitempty"`
	Deleted     bool   `json:"deleted,omitempty"`
}

// Version describes a Jira project version (release).
type Version struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	StartDate   string `json:"startDate,omitempty"`
	ReleaseDate string `json:"releaseDate,omitempty"`
	Released    bool   `json:"released,omitempty"`
	Archived    bool   `json:"archived,omitempty"`
	ProjectID   int64  `json:"projectId,omitempty"`
}

// Sprint describes a Jira Software sprint from /rest/agile/1.0/sprint/{id}
// or from a Jira Cloud sprint custom field.
type Sprint struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	State         string `json:"state"`
	Goal          string `json:"goal,omitempty"`
	BoardID       int64  `json:"boardId,omitempty"`
	OriginBoardID int64  `json:"originBoardId,omitempty"`
	StartDate     string `json:"startDate,omitempty"`
	EndDate       string `json:"endDate,omitempty"`
	CompleteDate  string `json:"completeDate,omitempty"`
	ActivatedDate string `json:"activatedDate,omitempty"`
}

// Issue holds raw Jira issue fields alongside optional changelog and metadata maps.
type Issue struct {
	ID        string                     `json:"id"`
	Key       string                     `json:"key"`
	Self      string                     `json:"self,omitempty"`
	Fields    map[string]json.RawMessage `json:"fields,omitempty"`
	Changelog *ChangelogPage             `json:"changelog,omitempty"`
	Names     map[string]string          `json:"names,omitempty"`
	Schema    map[string]FieldSchema     `json:"schema,omitempty"`
}

// CommentPage is a page of Jira issue comments.
type CommentPage struct {
	StartAt    int       `json:"startAt"`
	MaxResults int       `json:"maxResults"`
	Total      int       `json:"total"`
	Comments   []Comment `json:"comments"`
}

// Comment is a single Jira issue comment. Body is ADF JSON on Cloud and wiki markup on Server.
type Comment struct {
	ID           string          `json:"id"`
	Author       *User           `json:"author,omitempty"`
	UpdateAuthor *User           `json:"updateAuthor,omitempty"`
	Body         json.RawMessage `json:"body,omitempty"`
	Created      string          `json:"created,omitempty"`
	Updated      string          `json:"updated,omitempty"`
	JSDPublic    *bool           `json:"jsdPublic,omitempty"`
	Visibility   *Visibility     `json:"visibility,omitempty"`
}

// WorklogPage is a page of Jira issue work logs.
type WorklogPage struct {
	StartAt    int       `json:"startAt"`
	MaxResults int       `json:"maxResults"`
	Total      int       `json:"total"`
	Worklogs   []Worklog `json:"worklogs"`
}

// Worklog is a single Jira time tracking work log. Comment is ADF JSON on Cloud and text on Server.
type Worklog struct {
	ID               string          `json:"id"`
	IssueID          string          `json:"issueId,omitempty"`
	Author           *User           `json:"author,omitempty"`
	UpdateAuthor     *User           `json:"updateAuthor,omitempty"`
	Comment          json.RawMessage `json:"comment,omitempty"`
	Created          string          `json:"created,omitempty"`
	Updated          string          `json:"updated,omitempty"`
	Started          string          `json:"started,omitempty"`
	TimeSpent        string          `json:"timeSpent,omitempty"`
	TimeSpentSeconds int64           `json:"timeSpentSeconds,omitempty"`
	Visibility       *Visibility     `json:"visibility,omitempty"`
}

// Visibility marks a restricted comment or work log.
type Visibility struct {
	Type       string `json:"type"`
	Value      string `json:"value"`
	Identifier string `json:"identifier,omitempty"`
}

// Attachment describes a file attached to a Jira issue.
type Attachment struct {
	ID        FlexID `json:"id"`
	Filename  string `json:"filename"`
	Author    *User  `json:"author,omitempty"`
	Created   string `json:"created,omitempty"`
	Size      int64  `json:"size"`
	MimeType  string `json:"mimeType,omitempty"`
	Content   string `json:"content,omitempty"`
	Thumbnail string `json:"thumbnail,omitempty"`
}

// RemoteLink describes an external web link attached to a Jira issue.
type RemoteLink struct {
	ID           int64        `json:"id"`
	GlobalID     string       `json:"globalId,omitempty"`
	Relationship string       `json:"relationship,omitempty"`
	Application  *RemoteApp   `json:"application,omitempty"`
	Object       RemoteObject `json:"object"`
}

// RemoteApp names the remote system of a RemoteLink.
type RemoteApp struct {
	Type string `json:"type,omitempty"`
	Name string `json:"name,omitempty"`
}

// RemoteObject holds the linked URL and display text.
type RemoteObject struct {
	URL     string `json:"url"`
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// ChangelogPage holds a page of issue change histories.
// Both "histories" (embedded/Server) and "values" (Cloud issue changelog endpoint) are accepted.
type ChangelogPage struct {
	StartAt    int         `json:"startAt"`
	MaxResults int         `json:"maxResults"`
	Total      int         `json:"total"`
	IsLast     bool        `json:"isLast,omitempty"`
	Histories  []Changelog `json:"histories"`
}

func (p *ChangelogPage) UnmarshalJSON(data []byte) error {
	var raw struct {
		StartAt    int         `json:"startAt"`
		MaxResults int         `json:"maxResults"`
		Total      int         `json:"total"`
		IsLast     bool        `json:"isLast"`
		Histories  []Changelog `json:"histories"`
		Values     []Changelog `json:"values"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.StartAt = raw.StartAt
	p.MaxResults = raw.MaxResults
	p.Total = raw.Total
	p.IsLast = raw.IsLast
	if len(raw.Histories) > 0 {
		p.Histories = raw.Histories
	} else {
		p.Histories = raw.Values
	}
	return nil
}

// Changelog is one timestamped group of item changes on an issue.
type Changelog struct {
	ID      string       `json:"id"`
	Author  *User        `json:"author,omitempty"`
	Created string       `json:"created"`
	Items   []ChangeItem `json:"items"`
}

// ChangeItem is one field change within a Changelog entry.
type ChangeItem struct {
	Field      string `json:"field"`
	FieldID    string `json:"fieldId,omitempty"`
	FieldType  string `json:"fieldtype,omitempty"`
	From       string `json:"from,omitempty"`
	FromString string `json:"fromString,omitempty"`
	To         string `json:"to,omitempty"`
	ToString   string `json:"toString,omitempty"`
}

// BulkChangelogPage is returned by Cloud POST /rest/api/3/changelog/bulkfetch.
type BulkChangelogPage struct {
	IssueChangeLogs []IssueChangelog `json:"issueChangeLogs"`
	NextPageToken   string           `json:"nextPageToken,omitempty"`
}

// IssueChangelog groups changelogs for one issue ID in a bulkfetch response.
type IssueChangelog struct {
	IssueID         string      `json:"issueId"`
	ChangeHistories []Changelog `json:"changeHistories"`
}

// SecurityLevel represents an issue-level security restriction.
type SecurityLevel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// IssueLink represents a link between two Jira issues.
type IssueLink struct {
	ID           string        `json:"id"`
	Type         IssueLinkType `json:"type"`
	InwardIssue  *LinkedIssue  `json:"inwardIssue,omitempty"`
	OutwardIssue *LinkedIssue  `json:"outwardIssue,omitempty"`
}

// IssueLinkType describes the name and direction labels of an issue link.
type IssueLinkType struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Inward  string `json:"inward"`
	Outward string `json:"outward"`
}

// LinkedIssue identifies the other end of an IssueLink.
type LinkedIssue struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

// SearchRequest configures one page read from SearchPage.
type SearchRequest struct {
	ProjectKey string
	// JQL overrides the default `project = "ProjectKey" ORDER BY key ASC` query.
	// Key-cursor continuation only applies when JQL is empty and ProjectKey is set.
	JQL      string
	Fields   []string
	Expand   []string
	PageSize int
	Cursor   Cursor
}

// Cursor tracks pagination state across SearchPage calls.
type Cursor struct {
	// NextPageToken is used by Jira Cloud /rest/api/3/search/jql.
	NextPageToken string `json:"next_page_token,omitempty"`
	// StartAt is used by self-hosted /rest/api/2/search when continuing within a window.
	StartAt int `json:"start_at,omitempty"`
	// AfterKey continues self-hosted searches with `key > AfterKey ORDER BY key ASC`.
	AfterKey string `json:"after_key,omitempty"`
	// PrevKeys stores recent seen keys (oldest to newest, at most MaxPrevKeys) so
	// self-hosted searches can step back if AfterKey was deleted or moved.
	PrevKeys []string `json:"prev_keys,omitempty"`
}

// SearchPage holds one page of search results and the cursor for the next page.
type SearchPage struct {
	Issues          []Issue
	Names           map[string]string
	Schema          map[string]FieldSchema
	Total           int
	MaxResultWindow int
	IsLast          bool
	Next            Cursor
	// HalvedTo reports the smaller page size used after a response exceeded MaxJSONBytes.
	HalvedTo int
}

// SprintIDsFromRaw extracts sprint IDs (and any structured sprint objects from Cloud)
// from a Jira sprint custom field value (schema.custom == "com.pyxis.greenhopper.jira:gh-sprint").
func SprintIDsFromRaw(raw json.RawMessage) (ids []int64, sprints []Sprint) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, nil
	}
	seen := map[int64]bool{}
	addID := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, it := range items {
		t := strings.TrimSpace(string(it))
		if t == "" || t == "null" {
			continue
		}
		if t[0] == '{' {
			var sp Sprint
			if json.Unmarshal(it, &sp) == nil && sp.ID > 0 {
				if sp.BoardID == 0 && sp.OriginBoardID != 0 {
					sp.BoardID = sp.OriginBoardID
				}
				if sp.OriginBoardID == 0 && sp.BoardID != 0 {
					sp.OriginBoardID = sp.BoardID
				}
				if !seen[sp.ID] {
					seen[sp.ID] = true
					ids = append(ids, sp.ID)
					sprints = append(sprints, sp)
				}
			}
			continue
		}
		if t[0] == '"' {
			var s string
			if json.Unmarshal(it, &s) == nil {
				if sp, ok := ParseSprintString(s); ok {
					addID(sp.ID)
				}
			}
			continue
		}
		if id, err := strconv.ParseInt(t, 10, 64); err == nil {
			addID(id)
		}
	}
	return ids, sprints
}

// ParseSprintString extracts fields from a Jira Data Center GreenHopper Sprint.toString() value.
func ParseSprintString(s string) (Sprint, bool) {
	start := strings.IndexByte(s, '[')
	end := strings.LastIndexByte(s, ']')
	if start < 0 || end <= start {
		return Sprint{}, false
	}
	body := s[start+1 : end]
	kv := parseGreenHopperFields(body)
	idStr := kv["id"]
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		return Sprint{}, false
	}
	sp := Sprint{
		ID:           id,
		Name:         kv["name"],
		State:        strings.ToLower(kv["state"]),
		Goal:         kv["goal"],
		StartDate:    kv["startDate"],
		EndDate:      kv["endDate"],
		CompleteDate: kv["completeDate"],
	}
	if bid, err := strconv.ParseInt(kv["rapidViewId"], 10, 64); err == nil && bid > 0 {
		sp.BoardID = bid
		sp.OriginBoardID = bid
	}
	return sp, true
}

func parseGreenHopperFields(body string) map[string]string {
	known := []string{
		"id", "rapidViewId", "state", "name", "startDate", "endDate",
		"completeDate", "activatedDate", "sequence", "goal", "synced",
		"autoStartStop", "incompleteIssuesDestinationId",
	}
	isKnown := make(map[string]bool, len(known))
	for _, k := range known {
		isKnown[k] = true
	}
	out := map[string]string{}
	parts := strings.Split(body, ",")
	lastKey := ""
	for _, part := range parts {
		if k, v, ok := strings.Cut(part, "="); ok && isKnown[k] {
			if v == "<null>" {
				v = ""
			}
			out[k] = v
			lastKey = k
			continue
		}
		if lastKey != "" {
			out[lastKey] += "," + part
		}
	}
	return out
}
