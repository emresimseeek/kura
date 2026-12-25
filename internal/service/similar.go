package service

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// SimilarIssue is an open issue that may say the same as a new one.
type SimilarIssue struct {
	ID       string `db:"id" json:"id"`
	Key      string `db:"key" json:"key"`
	Title    string `db:"title" json:"title"`
	StatusID string `db:"status_id" json:"status_id"`
}

const (
	maxSimilar = 3
	// maxCompared bounds the work in a project of any size. The newest ones count.
	maxCompared = 5000
	// maxTitleWords is more than titles have that say one thing.
	maxTitleWords = 20
)

// similarCandidate has at least one word in common with a title.
type similarCandidate struct {
	SimilarIssue
	Number int64 `db:"number"`
	// Words is the title as the index has it.
	Words string `db:"words"`
}

// openHere are the conditions for issues i of a project that are not finished, with
// status st.
const openHere = `i.project_id = ? AND i.deleted_at IS NULL AND i.archived_at IS NULL AND st.category <> 'done'`

// SimilarIssues returns up to three open issues of a project whose title is close to
// this one, the closest first. It is a hint and never refuses anything. except are IDs
// to leave out, such as the issue that has the title.
func (s *Service) SimilarIssues(ctx context.Context, a Actor, projectID, title string, except ...string) ([]SimilarIssue, error) {
	q := s.DB.Q()
	if _, err := s.anyProject(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	out := []SimilarIssue{}
	words := titleWords(store.Normalize(title))
	join, match, arg, ok := q.TitleClause(similarStarts(words))
	if !ok {
		return out, nil
	}
	f := filter{args: []any{arg}}
	f.add("m.kind = 'issue'")
	f.add(openHere, projectID)
	if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
		return nil, err
	}
	var left filter
	if except = slices.DeleteFunc(slices.Clone(except), func(id string) bool { return id == "" }); len(except) > 0 {
		left.in("i.id", except)
		f.add("NOT ("+left.String()+")", left.args...)
	}
	// The index goes first. Otherwise a database may ask it once for each issue.
	var found []similarCandidate
	if err := q.Select(ctx, &found, `WITH m AS MATERIALIZED (SELECT d.kind, d.issue_id, d.title FROM search_documents d `+join+` WHERE `+match+`)
		SELECT i.id, p.key || '-' || i.number AS key, i.title, i.status_id, i.number, m.title AS words
		FROM m JOIN issues i ON i.id = m.issue_id
		JOIN statuses st ON st.id = i.status_id
		JOIN projects p ON p.id = i.project_id
		WHERE `+f.String()+` ORDER BY i.number DESC LIMIT ?`, append(f.args, maxCompared)...); err != nil || len(found) == 0 {
		return out, err
	}
	others := filter{}
	others.add(openHere, projectID)
	if err := s.outsideIssueFilter(ctx, q, a, &others, "i.id"); err != nil {
		return nil, err
	}
	if len(except) > 0 {
		others.add("NOT ("+left.String()+")", left.args...)
	}
	var open int
	if err := q.Get(ctx, &open, `SELECT COUNT(*) FROM issues i JOIN statuses st ON st.id = i.status_id WHERE `+others.String(), others.args...); err != nil {
		return nil, err
	}
	for _, c := range closest(words, open, found) {
		out = append(out, c.SimilarIssue)
	}
	return out, nil
}

// fillWords stand in titles of every kind, as the index writes them.
var fillWords = func() map[string]bool {
	out := map[string]bool{}
	for w := range strings.FieldsSeq(`a an the and or of in on at to for from by with as is are be it its this that not no when if
		ve veya ya ile icin bir bu su o da de ki mi her ne gibi olarak olan degil`) {
		out[w] = true
	}
	return out
}()

// taskWords say what is to be done and hardly ever what it is about, as the index writes
// them. They count next to nothing.
var taskWords = func() map[string]bool {
	out := map[string]bool{}
	for w := range strings.FieldsSeq(`add build change check create fix implement improve make move remove rename show support test update use write
		ekle eklensin degistir degissin duzelt duzelsin goster guncelle iyilestir kaldir kontrol olustur sil tasi yap yapilsin yaz yazilsin`) {
		out[w] = true
	}
	return out
}()

// titleWords returns the words of a normalized title that say something, each once.
func titleWords(title string) []string {
	var out []string
	for w := range strings.FieldsSeq(title) {
		if (len(w) > 1 || isNumber(w)) && !fillWords[w] && !slices.Contains(out, w) {
			if out = append(out, w); len(out) == maxTitleWords {
				break
			}
		}
	}
	return out
}

func isNumber(w string) bool { return strings.Trim(w, "0123456789") == "" }

// leastStem is how many letters two forms of a word share at least.
const leastStem = 4

// similarStarts returns what the index has to look for, so that it finds every word that
// sameWord takes for one of words. A * stands for any ending.
func similarStarts(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		letters := []rune(w)
		if out[i] = w; len(letters) >= leastStem && !strings.ContainsAny(w, "0123456789") {
			out[i] = string(letters[:max(leastStem, (len(letters)+1)/2)]) + "*"
		}
	}
	return out
}

// sameWord tells whether two words look like forms of one, such as page and pages or
// giris and girisi. The index knows no grammar, so this goes by how they begin.
func sameWord(one, two string) bool {
	if one == two {
		return true
	}
	if strings.ContainsAny(one+two, "0123456789") {
		return false
	}
	a, b := []rune(one), []rune(two)
	short, long := min(len(a), len(b)), max(len(a), len(b))
	shared := 0
	for shared < short && a[shared] == b[shared] {
		shared++
	}
	switch {
	case shared < leastStem:
		return false
	case shared == short:
		return 2*shared >= long
	}
	return 3*shared >= 2*long
}

// closest picks the candidates that are close enough to a title with these words. open is
// how many other open issues there are. None is better than a wrong one, so two words in
// common have to say a good part of one of the titles, and words that many titles have say
// little: tasks of one form, such as one for each page, are not the same. One word is
// enough when hardly any other issue has it and the titles are short.
func closest(words []string, open int, found []similarCandidate) []similarCandidate {
	type match struct {
		candidate similarCandidate
		// of are the words in common, and rest those that only the candidate has.
		of          []int
		rest        []string
		length      int
		mine, other float64
	}
	matches := make([]match, 0, len(found))
	having, written := make([]int, len(words)), map[string]int{}
	for _, c := range found {
		all := titleWords(c.Words)
		m := match{candidate: c, rest: slices.Clone(all), length: len(all)}
		for i, w := range words {
			if at := slices.IndexFunc(m.rest, func(o string) bool { return sameWord(w, o) }); at >= 0 {
				m.of = append(m.of, i)
				having[i]++
				// Each word stands for one.
				m.rest = slices.Delete(m.rest, at, at+1)
			}
		}
		for _, w := range all {
			written[w]++
		}
		if len(m.of) > 0 && !otherNumbers(words, all) {
			matches = append(matches, m)
		}
	}
	// A word that few titles have says more. The new one is a title too.
	titles := open + 1
	weight := func(word string, in int) float64 {
		if taskWords[word] {
			// Not zero, because a title can have nothing else.
			return 0.01
		}
		return math.Log(float64(titles+1) / float64(min(in, titles)))
	}
	total := 0.0
	for i, w := range words {
		total += weight(w, having[i]+1)
	}
	for i := range matches {
		m := &matches[i]
		common, rest := 0.0, 0.0
		for _, i := range m.of {
			common += weight(words[i], having[i]+1)
		}
		for _, w := range m.rest {
			rest += weight(w, written[w])
		}
		m.mine, m.other = common/total, common/(common+rest)
	}
	matches = slices.DeleteFunc(matches, func(m match) bool {
		n := len(m.of)
		if n == len(words) && n == m.length {
			return false
		}
		if n > 1 {
			return max(m.mine, m.other) < 0.5
		}
		word := words[m.of[0]]
		rare := having[m.of[0]] <= maxSimilar && having[m.of[0]]*10 <= open && len([]rune(word)) >= leastStem && !taskWords[word]
		return !rare || max(len(words), m.length) > 2
	})
	slices.SortFunc(matches, func(x, y match) int {
		// What was typed counts more than what the other title says besides.
		return cmp.Or(cmp.Compare(2*y.mine+y.other, 2*x.mine+x.other), cmp.Compare(y.candidate.Number, x.candidate.Number))
	})
	var out []similarCandidate
	for _, m := range matches[:min(len(matches), maxSimilar)] {
		out = append(out, m.candidate)
	}
	return out
}

// otherNumbers tells whether two titles are about different numbers, such as two versions
// or sprints.
func otherNumbers(one, two []string) bool {
	numbers := func(words []string) []string {
		out := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return !isNumber(w) })
		slices.Sort(out)
		return out
	}
	a, b := numbers(one), numbers(two)
	return len(a) > 0 && len(b) > 0 && !slices.Equal(a, b)
}

// CloseDuplicate links an issue to another one that says the same, and finishes the
// duplicate in the same step. kind is duplicates when ref is the duplicate, or
// duplicated_by. Neither the rules before done nor missing dates stand in the way.
func (s *Service) CloseDuplicate(ctx context.Context, a Actor, ref, kind, target string) (IssueLink, error) {
	if !oneOf(kind, "duplicates", "duplicated_by") {
		return IssueLink{}, invalid("Only a duplicate can be closed with its link")
	}
	var out IssueLink
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		self, selfAcc, err := s.issue(ctx, q, a, ref, canRead)
		if err != nil {
			return err
		}
		if target, err = s.issueID(ctx, q, a, selfAcc.Project.WorkspaceID, target); err != nil {
			return err
		}
		duplicate, original := self.ID, target
		if kind == "duplicated_by" {
			duplicate, original = original, duplicate
		}
		if _, err := s.lockOrder(ctx, q, a, duplicate); err != nil {
			return err
		}
		is, acc, err := s.issue(ctx, q, a, duplicate, canWrite)
		if err != nil {
			return err
		}
		other, _, err := s.issue(ctx, q, a, original, canRead)
		if err != nil {
			return err
		}
		if other.DeletedAt != nil {
			return fail(409, "deleted", "The other issue is in the trash")
		}
		var linkID string
		err = q.Get(ctx, &linkID, `SELECT id FROM issue_links WHERE kind = 'duplicates' AND source_id = ? AND target_id = ?`, is.ID, original)
		if err != nil && !store.NotFound(err) {
			return err
		}
		open := is.ResolvedAt == nil
		// A link that is there already is kept, as long as there is something left to do.
		if linkID == "" || !open {
			if linkID, err = s.link(ctx, q, a, is, acc, "duplicates", original); err != nil {
				return err
			}
		}
		if open {
			if circle, err := goesOnIn(ctx, q, other.ID, is.ID); err != nil {
				return err
			} else if circle {
				return fail(409, "duplicate_circle", other.Key+" was itself finished as a duplicate, and its work goes on in "+is.Key)
			}
			status, err := firstStatus(ctx, q, acc, is.StatusID, "done")
			if err != nil {
				return err
			}
			if status == "" {
				return fail(409, "transition", "The project has no status for finished work")
			}
			// The next one of a series would be a duplicate again.
			if err := s.changeIssue(ctx, q, a, acc, &is, IssueInput{StatusID: &status, Recurrence: new(string), AsDuplicate: true}); err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE issue_links SET resolved_at = ? WHERE id = ?`, is.ResolvedAt, linkID); err != nil {
				return err
			}
		} else if err := s.agentWorked(ctx, q, a, &is); err != nil {
			return err
		}
		out, err = s.linkOf(ctx, q, a, self.ID, linkID)
		return err
	})
	return out, err
}

// goesOnIn tells whether the work of an issue goes on in another one, because it was
// finished as a duplicate of that, or of one that was itself finished so.
func goesOnIn(ctx context.Context, q *store.Q, issueID, other string) (goes bool, err error) {
	return goes, q.Get(ctx, &goes, `WITH RECURSIVE later (id) AS (SELECT ? UNION SELECT l.target_id FROM later JOIN issue_links l ON l.source_id = later.id AND l.kind = 'duplicates'
			JOIN issues i ON i.id = l.source_id AND i.resolved_at = l.resolved_at)
		SELECT EXISTS (SELECT 1 FROM later WHERE id = ?)`, issueID, other)
}
