package service

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/store"
)

// jiraHistoryKeyRe finds what reads as an issue key.
var jiraHistoryKeyRe = regexp.MustCompile(`(?i)[A-Z][A-Z0-9_]+-[0-9]+`)

// jiraHistoryRefFields are the fields whose values are other issues, by key or
// by ID. Names are lower case without spaces.
var jiraHistoryRefFields = map[string]bool{
	"link": true, "issuelinks": true, "parent": true, "parentissue": true,
	"parentlink": true, "issueparentassociation": true, "epiclink": true, "epicchild": true,
}

// jiraHistoryFilter decides what of the change history of a visible issue is
// saved. The file hangs on a wiki page that every project member reads, and Jira
// writes the other side of a link, every upload and edits of comments into that
// history. An item that could name something the import left out is not saved.
type jiraHistoryFilter struct {
	keys         map[string]bool // keys of imported issues, upper case
	ids          map[string]bool // Jira IDs of imported issues
	files        map[string]bool // attachment IDs of files that are not restricted
	hiddenKeys   map[string]bool // keys of left-out issues, upper case
	hiddenIssues map[string]bool // Jira IDs of left-out issues
	hidden       map[string]bool // Jira IDs of left-out issues, comments, work logs and files
}

func loadJiraHistoryFilter(ctx context.Context, q *store.Q, projectID, source, site string) (*jiraHistoryFilter, error) {
	var rows []struct {
		Kind       string `db:"kind"`
		ExternalID string `db:"external_id"`
		State      string `db:"state"`
		Data       string `db:"data"`
	}
	if err := q.Select(ctx, &rows, `SELECT kind, external_id, state, data FROM import_records
		WHERE project_id = ? AND source = ? AND site = ? AND kind IN (?, ?)`,
		projectID, source, site, jiraRecordIssue, jiraRecordFile); err != nil {
		return nil, err
	}
	f := &jiraHistoryFilter{
		keys: map[string]bool{}, ids: map[string]bool{}, files: map[string]bool{},
		hiddenKeys: map[string]bool{}, hiddenIssues: map[string]bool{}, hidden: map[string]bool{},
	}
	for _, r := range rows {
		if r.Kind == jiraRecordFile {
			f.files[r.ExternalID] = true
			continue
		}
		var d jiraIssueRecordData
		if err := json.Unmarshal([]byte(r.Data), &d); err != nil {
			return nil, err
		}
		if r.State != ImportRecordDone {
			f.hiddenKeys[strings.ToUpper(d.Key)] = true
			f.hiddenIssues[r.ExternalID] = true
			f.hidden[r.ExternalID] = true
			continue
		}
		f.keys[strings.ToUpper(d.Key)] = true
		f.ids[r.ExternalID] = true
		for _, id := range d.HiddenIDs {
			f.hidden[id] = true
		}
		for _, id := range d.HiddenFileIDs {
			f.hidden[id] = true
		}
	}
	return f, nil
}

// unseenFileNames returns the names that history entries give to files that are
// not known to be visible, so that other items cannot name them either.
func (f *jiraHistoryFilter) unseenFileNames(changes []jira.Changelog) []string {
	var names []string
	for _, ch := range changes {
		for _, it := range ch.Items {
			if jiraHistoryField(it.Field) != "attachment" && jiraHistoryField(it.FieldID) != "attachment" {
				continue
			}
			if it.From != "" && !f.files[it.From] && it.FromString != "" {
				names = append(names, it.FromString)
			}
			if it.To != "" && !f.files[it.To] && it.ToString != "" {
				names = append(names, it.ToString)
			}
		}
	}
	return names
}

// items returns the items of one entry that may be saved and how many may not.
func (f *jiraHistoryFilter) items(items []jira.ChangeItem, fileNames []string) ([]jira.ChangeItem, int) {
	kept := make([]jira.ChangeItem, 0, len(items))
	for _, it := range items {
		if f.allows(it, fileNames) {
			kept = append(kept, it)
		}
	}
	return kept, len(items) - len(kept)
}

func (f *jiraHistoryFilter) allows(it jira.ChangeItem, fileNames []string) bool {
	field, fieldID := jiraHistoryField(it.Field), jiraHistoryField(it.FieldID)
	// The old text of a comment or work log: whether it was restricted is not known.
	if field == "comment" || fieldID == "comment" || strings.HasPrefix(field, "worklog") || fieldID == "worklog" {
		return false
	}
	for _, v := range []string{it.From, it.To, it.FromString, it.ToString} {
		for _, m := range jiraHistoryKeyRe.FindAllString(v, -1) {
			// A key in capitals that is not of an imported issue may be of one
			// that this account or this import does not show.
			up := strings.ToUpper(m)
			if f.hiddenKeys[up] || (m == up && !f.keys[up]) {
				return false
			}
		}
	}
	if field == "attachment" || fieldID == "attachment" {
		// By ID only: a visible file may have the name of a restricted one.
		if it.From == "" && it.To == "" {
			return false
		}
		return (it.From == "" || f.files[it.From]) && (it.To == "" || f.files[it.To])
	}
	ref := jiraHistoryRefFields[field] || jiraHistoryRefFields[fieldID]
	for _, side := range [][2]string{{it.From, it.FromString}, {it.To, it.ToString}} {
		id, text := side[0], side[1]
		if anyJiraWord(text, f.hidden) {
			return false
		}
		for _, name := range fileNames {
			if containsFileName(text, name) {
				return false
			}
		}
		switch {
		case ref:
			// Only an imported issue, named by its key: a title alone could be anybody's.
			if (id != "" && !f.ids[id] && !f.keys[strings.ToUpper(id)]) || (text != "" && !jiraHistoryKeyRe.MatchString(text)) {
				return false
			}
		case text == "" && anyJiraWord(id, f.hidden):
			// A bare ID has no name to judge it by.
			return false
		case strings.EqualFold(it.FieldType, "custom") && anyJiraWord(id, f.hiddenIssues):
			return false
		}
	}
	return true
}

func jiraHistoryField(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", ""))
}

// anyJiraWord reports whether a word of s, such as an ID inside an address, is in set.
func anyJiraWord(s string, set map[string]bool) bool {
	if len(set) == 0 {
		return false
	}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if set[w] {
			return true
		}
	}
	return false
}

// containsFileName reports whether text names the file, not only as a part of a longer word.
func containsFileName(text, name string) bool {
	text, name = strings.ToLower(text), strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return false
	}
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (start == 0 || !word(before)) && (end == len(text) || !word(after)) {
			return true
		}
		from = start + 1
	}
}
