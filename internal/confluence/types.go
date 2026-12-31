// Package confluence reads spaces, page trees, storage-format page bodies,
// labels, authors, dates, view restrictions, counts, and attachments from
// Confluence Cloud (REST API v2, with v1 where v2 has no endpoint) and
// self-hosted Confluence Data Center / Server (REST API v1). It only reads.
package confluence

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/outbound"
)

// Kind identifies the Confluence deployment flavor.
type Kind string

const (
	// KindCloud targets Confluence Cloud REST API v2 (/wiki/api/v2) with Basic auth (email + API token).
	KindCloud Kind = "cloud"
	// KindServer targets self-hosted Confluence Data Center / Server REST API v1 (/rest/api) with a Bearer PAT.
	KindServer Kind = "server"
)

// Reading and safety limits shared with the Jira import client.
const (
	MaxPages         = 100_000
	MaxItems         = outbound.DefaultMaxItems
	MaxJSONBytes     = outbound.DefaultMaxJSONBytes
	MaxTextBytes     = 500_000
	MaxTreeDepth     = 100
	DefaultPageSize  = 50
	MaxCloudPageSize = 250
	RequestTimeout   = outbound.DefaultRequestTimeout
	FileTimeout      = outbound.DefaultFileTimeout
	NearLimitPause   = outbound.DefaultNearLimitPause
	MaxInlineWait    = outbound.DefaultMaxInlineWait
	BackoffBase      = outbound.DefaultBackoffBase
	MaxRetries       = outbound.DefaultMaxRetries
	FallbackWait     = outbound.DefaultFallbackWait
	MaxUserBulk      = 100
)

// FlexID decodes JSON IDs that Confluence returns as either strings or integers.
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

// FlexOptionalInt decodes an integer position that Confluence may omit, send as
// null, or (on Data Center) return as the string "none".
type FlexOptionalInt struct {
	Value int
	Valid bool
}

func (v *FlexOptionalInt) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*v = FlexOptionalInt{}
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		str = strings.TrimSpace(str)
		if str == "" || strings.EqualFold(str, "none") {
			*v = FlexOptionalInt{}
			return nil
		}
		n, err := strconv.Atoi(str)
		if err != nil {
			return err
		}
		*v = FlexOptionalInt{Value: n, Valid: true}
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	*v = FlexOptionalInt{Value: n, Valid: true}
	return nil
}

// Ptr returns a pointer to Value when Valid is true, or nil otherwise.
func (v FlexOptionalInt) Ptr() *int {
	if !v.Valid {
		return nil
	}
	n := v.Value
	return &n
}

// User represents a Confluence Cloud or self-hosted user reference.
type User struct {
	AccountID     string `json:"accountId,omitempty"`
	Username      string `json:"username,omitempty"`
	UserKey       string `json:"userKey,omitempty"`
	DisplayName   string `json:"displayName,omitempty"`
	PublicName    string `json:"publicName,omitempty"`
	Email         string `json:"email,omitempty"`
	AccountType   string `json:"accountType,omitempty"`
	AccountStatus string `json:"accountStatus,omitempty"`
	TimeZone      string `json:"timeZone,omitempty"`
}

// Space represents a Confluence space.
type Space struct {
	ID          FlexID `json:"id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Status      string `json:"status,omitempty"`
	Description string `json:"description,omitempty"`
	HomepageID  FlexID `json:"homepageId,omitempty"`
	AuthorID    string `json:"authorId,omitempty"`
	OwnerID     string `json:"ownerId,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
	WebURL      string `json:"webUrl,omitempty"`
}

// PageVersion holds version metadata for a Confluence page or attachment.
type PageVersion struct {
	Number    int    `json:"number,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	Message   string `json:"message,omitempty"`
	MinorEdit bool   `json:"minorEdit,omitempty"`
	AuthorID  string `json:"authorId,omitempty"`
	Author    *User  `json:"author,omitempty"`
}

// Page represents a Confluence page with metadata and optional storage body.
type Page struct {
	ID                FlexID      `json:"id"`
	SpaceID           FlexID      `json:"spaceId,omitempty"`
	SpaceKey          string      `json:"spaceKey,omitempty"`
	Title             string      `json:"title"`
	Status            string      `json:"status,omitempty"`
	ParentID          FlexID      `json:"parentId,omitempty"`
	ParentType        string      `json:"parentType,omitempty"`
	AncestorIDs       []FlexID    `json:"ancestorIds,omitempty"`
	Position          *int        `json:"position,omitempty"`
	Subtype           string      `json:"subtype,omitempty"`
	AuthorID          string      `json:"authorId,omitempty"`
	Author            *User       `json:"author,omitempty"`
	OwnerID           string      `json:"ownerId,omitempty"`
	CreatedAt         string      `json:"createdAt,omitempty"`
	Version           PageVersion `json:"version"`
	BodyStorage       string      `json:"bodyStorage,omitempty"`
	WebURL            string      `json:"webUrl,omitempty"`
	ViewRestricted    bool        `json:"viewRestricted,omitempty"`
	RestrictionsKnown bool        `json:"restrictionsKnown,omitempty"`
}

// ChildPage represents a direct child entry in a page's ordered content tree.
type ChildPage struct {
	ID       FlexID `json:"id"`
	SpaceID  FlexID `json:"spaceId,omitempty"`
	Title    string `json:"title"`
	Status   string `json:"status,omitempty"`
	Type     string `json:"type,omitempty"`
	Position *int   `json:"position,omitempty"`
}

// Label describes a label attached to a Confluence page.
type Label struct {
	ID     FlexID `json:"id"`
	Prefix string `json:"prefix,omitempty"`
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
}

// Attachment describes a file attached to a Confluence page.
type Attachment struct {
	ID           FlexID      `json:"id"`
	PageID       FlexID      `json:"pageId,omitempty"`
	Title        string      `json:"title"`
	Status       string      `json:"status,omitempty"`
	MediaType    string      `json:"mediaType,omitempty"`
	Comment      string      `json:"comment,omitempty"`
	FileID       string      `json:"fileId,omitempty"`
	Size         int64       `json:"size"`
	CreatedAt    string      `json:"createdAt,omitempty"`
	Version      PageVersion `json:"version"`
	DownloadLink string      `json:"downloadLink,omitempty"`
	WebURL       string      `json:"webUrl,omitempty"`
}

// RestrictionState classifies a page's direct or inherited restriction state.
type RestrictionState string

const (
	RestrictionOpen RestrictionState = "OPEN"
	RestrictionEdit RestrictionState = "EDIT_RESTRICTED"
	RestrictionView RestrictionState = "VIEW_RESTRICTED"
)

// RestrictionInfo reports whether a page or parent container has view restrictions.
type RestrictionInfo struct {
	State     RestrictionState `json:"state"`
	Inherited bool             `json:"inherited,omitempty"`
	SourceID  FlexID           `json:"sourceId,omitempty"`
	Known     bool             `json:"known"`
}

// SkippedReason explains why a space or page is left out of an import.
type SkippedReason string

const (
	// SkipUnreadable means the space or page returned 404/410 or lacked read permission.
	SkipUnreadable SkippedReason = "unreadable"
	// SkipViewRestricted means the page has a direct or inherited view restriction.
	SkipViewRestricted SkippedReason = "view_restricted"
	// SkipRestrictionUnknown means restrictions could not be verified, so the page was skipped fail-closed.
	SkipRestrictionUnknown SkippedReason = "restriction_unknown"
)

// SkippedItem names a space or page that was left out and why.
type SkippedItem struct {
	Kind     string        `json:"kind"`
	ID       FlexID        `json:"id,omitempty"`
	Key      string        `json:"key,omitempty"`
	Title    string        `json:"title,omitempty"`
	ParentID FlexID        `json:"parentId,omitempty"`
	Reason   SkippedReason `json:"reason"`
	Detail   string        `json:"detail,omitempty"`
}

// PageCount reports a dry-run page count obtained without reading page bodies.
type PageCount struct {
	Total    int64  `json:"total"`
	HasTotal bool   `json:"hasTotal"`
	Exact    bool   `json:"exact"`
	Source   string `json:"source,omitempty"`
}

// Cursor tracks pagination state across Confluence page reads.
type Cursor struct {
	// Token is used by Confluence Cloud REST API v2 cursor pagination.
	Token string `json:"token,omitempty"`
	// Start is used by self-hosted Confluence REST API v1 offset pagination.
	Start int `json:"start,omitempty"`
}

// PageCursorRequest configures a paginated read with optional cursor and page size.
type PageCursorRequest struct {
	PageSize int
	Cursor   Cursor
}

// SpaceRequest configures a paginated space listing.
type SpaceRequest struct {
	// Status filters spaces ("current", "archived", "trashed", or "all"). Defaults to "current".
	Status   string
	PageSize int
	Cursor   Cursor
}

// SpacesPage holds one page of Confluence spaces.
type SpacesPage struct {
	Spaces []Space
	IsLast bool
	Next   Cursor
}

// PageListRequest configures a paginated list of pages in a space.
type PageListRequest struct {
	SpaceID     FlexID
	SpaceKey    string
	Status      string
	Depth       string
	IncludeBody bool
	PageSize    int
	Cursor      Cursor
}

// PagesPage holds one page of Confluence pages.
type PagesPage struct {
	Pages  []Page
	IsLast bool
	Next   Cursor
	// HalvedTo is non-zero when ListPagesPage reduced the requested page size to fit MaxAnswerBytes.
	HalvedTo int
}

// ChildPagesPage holds one page of direct child pages.
type ChildPagesPage struct {
	Children []ChildPage
	IsLast   bool
	Next     Cursor
}

// LabelsPage holds one page of labels for a page.
type LabelsPage struct {
	Labels []Label
	IsLast bool
	Next   Cursor
}

// AttachmentsPage holds one page of attachments for a page.
type AttachmentsPage struct {
	Attachments []Attachment
	IsLast      bool
	Next        Cursor
}

// PageTreeOptions configures PageTree traversal.
// PageTree reads metadata only so large spaces do not accumulate unbounded page
// bodies in memory; read bodies page by page with ListPagesPage or Page.
type PageTreeOptions struct {
	// Status filters pages (defaults to "current").
	Status string
	// PageSize overrides DefaultPageSize when > 0.
	PageSize int
}

// PageNode represents one readable, unrestricted page or Cloud container node
// (folder, whiteboard, database, or embed) and its ordered children.
type PageNode struct {
	// Kind is "page", "folder", "whiteboard", "database", or "embed".
	Kind     string
	Page     Page
	Children []*PageNode
}

// PageTree holds the ordered readable page tree for a space alongside excluded items.
// Roots preserves the full ordered hierarchy (including Cloud container nodes);
// Pages contains only the readable, unrestricted pages in tree order.
type PageTree struct {
	Space                Space
	Roots                []*PageNode
	Pages                []Page
	Skipped              []SkippedItem
	OlderVersionsSkipped bool
}
