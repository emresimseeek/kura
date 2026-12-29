// Package news holds the embedded release notes shown to people and agents inside Kura.
package news

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed news.json
var raw []byte

// MaxAgentNoticeBytes is the maximum length of the one-line update notice for agents.
const MaxAgentNoticeBytes = 400

// LocalizedText holds a short text in English and Turkish.
type LocalizedText struct {
	EN string `json:"en"`
	TR string `json:"tr"`
}

// LocalizedLines holds bullet lines in English and Turkish.
type LocalizedLines struct {
	EN []string `json:"en"`
	TR []string `json:"tr"`
}

// RawEntry is one release entry stored in news.json.
type RawEntry struct {
	Version string         `json:"version"`
	Date    string         `json:"date"`
	Title   LocalizedText  `json:"title"`
	Lines   LocalizedLines `json:"lines"`
	Agents  []string       `json:"agents"`
}

var entries = mustLoad()

func mustLoad() []RawEntry {
	var list []RawEntry
	if err := json.Unmarshal(raw, &list); err != nil {
		panic("invalid embedded news.json: " + err.Error())
	}
	return list
}

var (
	fromSource    = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+)?(-dirty)?$`)
	pseudoVersion = regexp.MustCompile(`^v?0\.0\.0-[0-9]{14}-[0-9a-f]{12}(\+dirty)?$`)
	versionRe     = regexp.MustCompile(`^v?([0-9]{1,15}(?:\.[0-9]{1,15})*)(?:-([0-9a-z-]+(?:\.[0-9a-z-]+)*))?(?:\+([0-9a-z.-]+))?$`)
)

type parsedVersion struct {
	numbers []int64
	pre     []string
}

func parseVersion(name string) (parsedVersion, bool) {
	name = fromSource.ReplaceAllString(strings.TrimSpace(name), "")
	m := versionRe.FindStringSubmatch(strings.ToLower(name))
	if m == nil {
		return parsedVersion{}, false
	}
	var v parsedVersion
	for part := range strings.SplitSeq(m[1], ".") {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return parsedVersion{}, false
		}
		v.numbers = append(v.numbers, n)
	}
	for len(v.numbers) > 1 && v.numbers[len(v.numbers)-1] == 0 {
		v.numbers = v.numbers[:len(v.numbers)-1]
	}
	if m[2] != "" {
		v.pre = strings.Split(m[2], ".")
	}
	return v, true
}

// IsVersion reports whether name is a released or pre-release version tag with a dot (e.g. 2.4.2),
// excluding Go VCS pseudo-versions stamped on untagged builds.
func IsVersion(name string) (string, bool) {
	clean := fromSource.ReplaceAllString(strings.TrimSpace(name), "")
	if pseudoVersion.MatchString(strings.ToLower(clean)) {
		return "", false
	}
	numbers, _, _ := strings.Cut(clean, "-")
	numbers, _, _ = strings.Cut(numbers, "+")
	if !strings.Contains(numbers, ".") {
		return "", false
	}
	if _, ok := parseVersion(clean); !ok {
		return "", false
	}
	return strings.TrimPrefix(clean, "v"), true
}

// Compare compares two semantic version strings, ignoring leading "v" and trailing ".0".
// It returns -1 if a < b, 0 if a == b, and 1 if a > b. If either fails to parse, it falls
// back to returning 0 when equal and -1/1 otherwise only when valid.
func Compare(a, b string) (int, bool) {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	if c := slices.Compare(va.numbers, vb.numbers); c != 0 {
		return c, true
	}
	if len(va.pre) == 0 || len(vb.pre) == 0 {
		return cmp.Compare(len(vb.pre), len(va.pre)), true
	}
	return slices.CompareFunc(va.pre, vb.pre, func(x, y string) int {
		nx, errX := strconv.ParseInt(x, 10, 64)
		ny, errY := strconv.ParseInt(y, 10, 64)
		switch {
		case errX == nil && errY == nil:
			return cmp.Compare(nx, ny)
		case errX == nil:
			return -1
		case errY == nil:
			return 1
		}
		return strings.Compare(x, y)
	}), true
}

// All returns a copy of all embedded entries, newest first.
func All() []RawEntry {
	out := make([]RawEntry, len(entries))
	copy(out, entries)
	return out
}

// UpTo returns entries whose version is less than or equal to installedVersion, newest first.
// When installedVersion is not a version tag (such as "dev", "test", or a Go VCS pseudo-version),
// all entries are returned so local development and CI builds can preview the screen.
func UpTo(installedVersion string) []RawEntry {
	clean, ok := IsVersion(installedVersion)
	if !ok {
		return All()
	}
	out := make([]RawEntry, 0, len(entries))
	for _, e := range entries {
		if c, valid := Compare(e.Version, clean); valid && c <= 0 {
			out = append(out, e)
		}
	}
	return out
}

// LatestVersion returns the newest version in UpTo(installedVersion), or "" if none exists
// or installedVersion is not a version tag.
func LatestVersion(installedVersion string) string {
	if _, ok := IsVersion(installedVersion); !ok {
		return ""
	}
	list := UpTo(installedVersion)
	if len(list) == 0 {
		return ""
	}
	return list[0].Version
}

// LatestWithAgents returns the newest entry <= installedVersion that has at least one agent line,
// and reports whether earlier versions with agent lines exist strictly after prevVersion (when
// prevVersion is non-empty). Returns false when installedVersion is not a version tag or no entry
// with agent lines is strictly newer than prevVersion.
func LatestWithAgents(installedVersion, prevVersion string) (entry RawEntry, missedMore bool, ok bool) {
	if _, isVer := IsVersion(installedVersion); !isVer {
		return RawEntry{}, false, false
	}
	list := UpTo(installedVersion)
	found := false
	for _, e := range list {
		if len(e.Agents) == 0 {
			continue
		}
		if prevVersion != "" {
			c, valid := Compare(e.Version, prevVersion)
			if valid && c <= 0 {
				break
			}
		}
		if !found {
			entry = e
			found = true
			continue
		}
		missedMore = true
		break
	}
	return entry, missedMore, found
}

// FormatAgentNotice formats a single factual line for an agent, capped at MaxAgentNoticeBytes.
func FormatAgentNotice(e RawEntry, missedMore bool) string {
	if len(e.Agents) == 0 {
		return ""
	}
	parts := make([]string, 0, len(e.Agents))
	for _, line := range e.Agents {
		trimmed := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line), "."))
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	suffix := "."
	if missedMore {
		suffix = ". Earlier notes: whoami with news: true."
	}
	prefix := "Kura " + e.Version + ": "
	budget := MaxAgentNoticeBytes - len(prefix) - len(suffix)
	body := strings.Join(parts, "; ")
	if len(body) > budget {
		body = body[:budget]
		if cut := strings.LastIndexAny(body, "; "); cut > 0 {
			body = strings.TrimRight(body[:cut], "; ")
		}
	}
	if body == "" {
		return ""
	}
	return prefix + body + suffix
}
