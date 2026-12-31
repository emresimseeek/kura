package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/service"
)

const (
	// maxBrief is how many bytes of JSON get_task answers with when it is asked
	// to include something.
	maxBrief = 12_000
	// notesRoom is what is kept free to name what was cut.
	notesRoom = 1040
	// minText is the shortest start of a text that is still of use.
	minText = 80
)

// included is what get_task tests request together. claimIncluded is what
// claim_task adds (linked page text comes only from get_task with include pages).
// includable adds parts fetched only on request.
var (
	included      = []string{"handover", "comments", "blockers", "pages", "code"}
	claimIncluded = []string{"handover", "comments", "blockers", "code"}
	includable    = []string{"handover", "handovers", "comments", "blockers", "pages", "code"}
)

type handover struct {
	By       string `json:"by,omitempty"`
	ByRole   string `json:"by_role,omitempty"`
	At       string `json:"at"`
	Done     string `json:"done,omitempty"`
	NotDone  string `json:"not_done,omitempty"`
	Where    string `json:"where,omitempty"`
	WatchOut string `json:"watch_out,omitempty"`
	// Outside says that a job with outside text wrote it, as for a comment.
	Outside bool `json:"outside,omitempty"`
}

func handoverView(people, roles map[string]string, h service.Handover) handover {
	v := handover{credited(people, h.AuthorID, h.Imported), authorRole(roles, h.AuthorID, h.Imported), at(h.CreatedAt), h.Done, h.NotDone, h.Location, h.WatchOut, h.Outside}
	if h.Outside {
		for _, text := range v.texts() {
			if *text != "" {
				*text = service.FenceOutsideMessage(*text)
			}
		}
	}
	return v
}

func (h *handover) texts() []*string {
	return []*string{&h.Done, &h.NotDone, &h.Where, &h.WatchOut}
}

type blocker struct {
	relation
	Description string `json:"description,omitempty"`
}

// include adds to a task what the caller asked for and shortens the answer
// until it fits.
func (c *call) include(ctx context.Context, d service.IssueDetail, workspaceID string, out *taskDetail, wanted []string) error {
	for _, name := range wanted {
		if !slices.Contains(includable, name) {
			return refuse("include can have " + strings.Join(includable, ", "))
		}
	}
	var handovers []service.Handover
	var singleHandover *service.Handover
	var comments []service.Comment
	var personIDs []string
	var err error
	if slices.Contains(wanted, "handovers") {
		out.HandoverAt = ""
		if d.HandoverCount > 0 {
			handovers, err = c.s.Handovers(ctx, c.a, d.ID)
			if err != nil {
				return err
			}
			for _, h := range handovers {
				personIDs = append(personIDs, deref(h.AuthorID))
			}
		}
	} else if h := d.Handover; h != nil && slices.Contains(wanted, "handover") {
		out.HandoverAt = ""
		singleHandover = h
		personIDs = append(personIDs, deref(h.AuthorID))
	}
	if slices.Contains(wanted, "comments") {
		list, err := c.s.Comments(ctx, c.a, d.ID, "")
		if err != nil {
			return err
		}
		for _, m := range list {
			if m.Body != "" {
				comments = append(comments, m)
				personIDs = append(personIDs, deref(m.AuthorID))
			}
		}
	}
	var people, roles map[string]string
	if len(personIDs) > 0 {
		people, err = c.peopleFor(ctx, workspaceID, personIDs...)
		if err != nil {
			return err
		}
		roles, err = c.authorRoles(ctx, workspaceID, d.ProjectID, personIDs...)
		if err != nil {
			return err
		}
	}
	for _, h := range handovers {
		out.Handovers = append(out.Handovers, handoverView(people, roles, h))
	}
	if singleHandover != nil {
		hv := handoverView(people, roles, *singleHandover)
		out.Handover = &hv
	}
	for _, m := range comments {
		out.Comments = append(out.Comments, commentView(people, roles, m))
	}
	if slices.Contains(wanted, "code") {
		if out.Code, err = c.taskCode(ctx, d); err != nil {
			return err
		}
	}
	if blockers := slices.Contains(wanted, "blockers"); blockers || slices.Contains(wanted, "pages") {
		// Longer than this no text can stay, so fit says that it is cut.
		around, pages, err := c.s.Around(ctx, c.a, d.ID, maxBrief)
		if err != nil {
			return err
		}
		if blockers {
			for i := len(d.Links) - 1; i >= 0; i-- {
				if l := d.Links[i]; l.Open() {
					out.Blockers = slices.Insert(out.Blockers, 0, blocker{out.Relations[i], around[l.Issue.ID]})
					out.Relations = slices.Delete(out.Relations, i, i+1)
				}
			}
		}
		if slices.Contains(wanted, "pages") {
			for i, p := range out.Pages {
				out.Pages[i].Body = pages[p.ID]
			}
		}
	}
	out.fit(maxBrief, wanted)
	return nil
}

// part is something in an answer that can be made shorter. cut keeps what has
// room and says how to read the rest.
type part struct {
	need int
	cut  func(room int) string
}

// fit shortens t to about limit bytes of JSON. Everything small stays whole, and
// the rest share what is left. What was asked for alone gets most of it.
func (t *taskDetail) fit(limit int, wanted []string) {
	base, all := *t, *t
	base.Description, base.Handover, base.Handovers, base.Question, base.OpenQuestions, base.Plan, base.Comments, base.Blockers, base.Pages, base.Code = "", nil, nil, nil, nil, nil, nil, nil, nil, nil
	base.Children, base.Relations, base.URLs, base.Files, base.Fields = nil, nil, nil, nil, nil

	const whole = "get_task without include has all"
	parts := map[string]part{
		"description": {textSize(all.Description), func(room int) string {
			t.Description = cutText(all.Description, room)
			return fmt.Sprintf("description: %d of %d characters. %s", utf8.RuneCountInString(t.Description), utf8.RuneCountInString(all.Description), whole)
		}},
		"comments": {listSize(all.Comments), func(room int) string {
			slices.Reverse(t.Comments)
			t.Comments = keep(t.Comments, room, func(m *comment) *string { return &m.Body })
			slices.Reverse(t.Comments)
			return fmt.Sprintf("comments: the newest %d of %d, long ones only begin here. list_task_comments has all", len(t.Comments), len(all.Comments))
		}},
		"blockers": {listSize(all.Blockers), func(room int) string {
			t.Blockers = keep(t.Blockers, room, func(b *blocker) *string { return &b.Description })
			return fmt.Sprintf("blockers: %d of %d, long ones only begin here. get_task_relations has all, get_task reads one", len(t.Blockers), len(all.Blockers))
		}},
		"pages": {listSize(all.Pages), func(room int) string {
			t.Pages = keep(t.Pages, room, func(p *pageRef) *string { return &p.Body })
			return fmt.Sprintf("pages: %d of %d, long ones only begin here. get_page reads a whole one", len(t.Pages), len(all.Pages))
		}},
		"code": {listSize(all.Code), func(room int) string {
			t.Code = keep(t.Code, room, nil)
			rest := "include code alone has more"
			if len(wanted) == 1 && wanted[0] == "code" {
				rest = "get_task without include has every pull request in urls"
			}
			return fmt.Sprintf("code: the newest %d of %d. %s", len(t.Code), len(all.Code), rest)
		}},
		"children": {listSize(all.Children), func(room int) string {
			t.Children = keep(t.Children, room, nil)
			return fmt.Sprintf("children: %d of %d. list_tasks with parent has all", len(t.Children), len(all.Children))
		}},
		"relations": {listSize(all.Relations), func(room int) string {
			t.Relations = keep(t.Relations, room, nil)
			return fmt.Sprintf("relations: %d of %d. get_task_relations has all", len(t.Relations), len(all.Relations))
		}},
		"urls": {listSize(all.URLs), func(room int) string {
			t.URLs = keep(t.URLs, room, nil)
			return fmt.Sprintf("urls: %d of %d. %s", len(t.URLs), len(all.URLs), whole)
		}},
		"open_questions": {listSize(all.OpenQuestions), func(room int) string {
			t.OpenQuestions = keep(t.OpenQuestions, room, func(x *question) *string { return &x.Question })
			return fmt.Sprintf("open_questions: %d of %d, long ones only begin here. get_task with question_id reads one", len(t.OpenQuestions), len(all.OpenQuestions))
		}},
		"files": {listSize(all.Files), func(room int) string {
			t.Files = keep(t.Files, room, nil)
			return fmt.Sprintf("files: %d of %d. %s", len(t.Files), len(all.Files), whole)
		}},
		"custom_fields": {jsonSize(all.Fields), func(room int) string {
			t.Fields = map[string]any{}
			for _, name := range slices.Sorted(maps.Keys(all.Fields)) {
				size := jsonSize(name) + jsonSize(all.Fields[name]) + 2
				if size <= room {
					t.Fields[name], room = all.Fields[name], room-size
				}
			}
			return fmt.Sprintf("custom_fields: %d of %d. %s", len(t.Fields), len(all.Fields), whole)
		}},
	}
	if len(all.Handovers) > 0 {
		parts["handovers"] = part{listSize(all.Handovers), func(room int) string {
			t.Handovers = keepHandovers(t.Handovers, room)
			rest := "get_task with include handovers alone has more"
			if len(wanted) == 1 && wanted[0] == "handovers" {
				ref := all.Key
				if ref == "" {
					ref = "{issue}"
				}
				rest = "GET /api/v1/issues/" + ref + "/handovers has all"
			}
			return fmt.Sprintf("handovers: the newest %d of %d, long ones only begin here. %s", len(t.Handovers), len(all.Handovers), rest)
		}}
	}
	if h := all.Handover; h != nil {
		note := *h
		t.Handover = &note
		parts["handover"] = part{jsonSize(h), func(room int) string {
			cutTexts(note.texts(), room-jsonSize(handover{By: h.By, At: h.At})-60)
			return "handover: long parts only begin here. get_task with include handover alone has more"
		}}
	}
	if x := all.Question; x != nil {
		shown := *x
		t.Question = &shown
		parts["question"] = part{jsonSize(x), func(room int) string {
			empty := shown
			empty.Question, empty.Explanation, empty.Answer = "", "", ""
			cutTexts(shown.texts(), room-jsonSize(empty)-40)
			return "question: long parts only begin here. " + whole
		}}
	}
	if x := all.Plan; x != nil {
		shown := *x
		t.Plan = &shown
		parts["plan"] = part{jsonSize(x), func(room int) string {
			empty := shown
			empty.Plan, empty.Answer = "", ""
			cutTexts(shown.texts(), room-jsonSize(empty)-30)
			return "plan: long parts only begin here. " + whole
		}}
	}

	if len(all.Fields) == 0 {
		delete(parts, "custom_fields")
	}
	names := slices.Sorted(maps.Keys(parts))
	room, total := limit-jsonSize(base), 0
	for _, name := range names {
		total += parts[name].need
	}
	// The names of the parts and their commas.
	room -= 150
	if total <= room {
		return
	}
	room -= notesRoom
	// Keep the description, newest handover, question and plan whole until
	// shortening every other part is no longer enough.
	var core, rest []string
	coreNeed := 0
	for _, name := range names {
		switch name {
		case "description", "handover", "question", "plan":
			core = append(core, name)
			coreNeed += parts[name].need
		default:
			rest = append(rest, name)
		}
	}
	cutGroup := func(group []string, avail int) {
		needs := make([]int, len(group))
		for i, name := range group {
			needs[i] = parts[name].need
		}
		for i, n := range share(avail, needs) {
			if n < needs[i] {
				t.Cut = append(t.Cut, parts[group[i]].cut(n))
			}
		}
	}
	restRoom := max(room-coreNeed, 0)
	if len(wanted) == 1 && slices.Contains(rest, wanted[0]) {
		first := parts[wanted[0]]
		cap := restRoom
		if slices.ContainsFunc(rest, func(name string) bool { return name != wanted[0] && parts[name].need > 0 }) {
			cap = restRoom * 4 / 5
		}
		n := min(first.need, cap)
		if restRoom -= n; n < first.need {
			t.Cut = append(t.Cut, first.cut(n))
		}
		rest = slices.DeleteFunc(rest, func(name string) bool { return name == wanted[0] })
	}
	cutGroup(rest, restRoom)
	cutGroup(core, room)
}

// share divides room so that small needs are met in full and the others get
// equal parts of the rest.
func share(room int, needs []int) []int {
	order := make([]int, len(needs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(needs[a], needs[b]) })
	out := make([]int, len(needs))
	for n, i := range order {
		out[i] = min(needs[i], max(room, 0)/(len(order)-n))
		room -= out[i]
	}
	return out
}

// cutTexts makes texts shorter until they have room together.
func cutTexts(texts []*string, room int) {
	needs := make([]int, len(texts))
	for i, s := range texts {
		needs[i] = textSize(*s)
	}
	for i, n := range share(room, needs) {
		*texts[i] = cutText(*texts[i], n)
	}
}

// keep returns the first items that have room. text is the part of an item that
// can be cut: a long one takes at most half of what is left, unless it is the last
// or nothing would be left of its text.
func keep[T any](items []T, room int, text func(*T) *string) []T {
	var out []T
	for i, item := range items {
		size, most := jsonSize(item)+1, room
		if i < len(items)-1 && text != nil && size > room/4 {
			most = room / 2
		}
		if size > most {
			if text == nil {
				break
			}
			long := text(&item)
			fixed := size - textSize(*long)
			left := max(most-fixed, min(room-fixed, minText))
			if left < minText {
				break
			}
			*long = cutText(*long, left)
			size = jsonSize(item) + 1
		}
		out, room = append(out, item), room-size
	}
	return out
}

// keepHandovers keeps the newest handover notes that fit in room. A long note
// takes at most half of what is left, unless it is the last or nothing else fits.
func keepHandovers(items []handover, room int) []handover {
	var out []handover
	for i, h := range items {
		size, most := jsonSize(h)+1, room
		if i < len(items)-1 && size > room/4 {
			most = room / 2
		}
		if size > most {
			fixed := jsonSize(handover{By: h.By, At: h.At}) + 60
			left := max(most-fixed, min(room-fixed, minText))
			if left < minText {
				if len(out) == 0 && room > fixed {
					cutTexts(h.texts(), room-fixed)
					out = append(out, h)
				}
				break
			}
			cutTexts(h.texts(), left)
			size = jsonSize(h) + 1
		}
		if size > room && len(out) > 0 {
			break
		}
		out, room = append(out, h), room-size
	}
	return out
}

// listSize is the size of items within JSON. A list without any is left out.
func listSize[T any](items []T) int {
	if len(items) == 0 {
		return 0
	}
	return jsonSize(items)
}

func jsonSize(v any) int {
	raw, _ := json.Marshal(v)
	return len(raw)
}

// textSize is the size of s within JSON, without the quotes.
func textSize(s string) int { return jsonSize(s) - 2 }

// cutText returns the start of s that takes up to size bytes in JSON, if
// possible up to the end of a word.
func cutText(s string, size int) string {
	if textSize(s) <= size {
		return s
	}
	const more = "…"
	size -= len(more)
	end, word := 0, 0
	for i, r := range s {
		if unicode.IsSpace(r) {
			word = i
		}
		if size -= textSize(string(r)); size < 0 {
			end = i
			break
		}
	}
	if word > end*3/4 {
		end = word
	}
	return strings.TrimSpace(s[:end]) + more
}
