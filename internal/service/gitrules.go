package service

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github"
)

// The rules for code and releases of a repository. Nothing here reads a database or
// a network, so each of them can be tried with every case there is.

// Versions

// version is a name such as v1.4.0-rc.1, taken apart.
type version struct {
	// numbers have no zeros at the end: 1.4 and 1.4.0 are the same.
	numbers []int64
	// pre are the parts behind the dash, in lower case.
	pre   []string
	build string
}

var versionRe = regexp.MustCompile(`^v?([0-9]{1,15}(?:\.[0-9]{1,15})*)(?:-([0-9a-z-]+(?:\.[0-9a-z-]+)*))?(?:\+([0-9a-z.-]+))?$`)

func parseVersion(name string) (version, bool) {
	m := versionRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(name)))
	if m == nil {
		return version{}, false
	}
	v := version{build: m[3]}
	for _, part := range strings.Split(m[1], ".") {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return version{}, false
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

// compare tells which version is the later one. A version with something behind the
// dash comes before the one without.
func (v version) compare(other version) int {
	if n := slices.Compare(v.numbers, other.numbers); n != 0 {
		return n
	}
	if len(v.pre) == 0 || len(other.pre) == 0 {
		return cmp.Compare(len(other.pre), len(v.pre))
	}
	return slices.CompareFunc(v.pre, other.pre, func(a, b string) int {
		// Numbers come before words, and rc.10 after rc.9.
		x, noX := strconv.ParseInt(a, 10, 64)
		y, noY := strconv.ParseInt(b, 10, 64)
		switch {
		case noX == nil && noY == nil:
			return cmp.Compare(x, y)
		case noX == nil:
			return -1
		case noY == nil:
			return 1
		}
		return strings.Compare(a, b)
	})
}

// sameVersion ignores a v in front, upper and lower case and zeros that are missing
// at the end. Nothing else is guessed.
func sameVersion(a, b string) bool {
	v, ok := parseVersion(a)
	w, also := parseVersion(b)
	return ok && also && v.build == w.build && v.compare(w) == 0
}

// isVersionTag tells whether a tag without a release counts as one. It needs two
// numbers, because tags such as v1 are moved.
func isVersionTag(tag string) bool {
	_, ok := parseVersion(tag)
	numbers, _, _ := strings.Cut(tag, "-")
	numbers, _, _ = strings.Cut(numbers, "+")
	return ok && strings.Contains(numbers, ".")
}

// isPreTag tells whether a tag without a release is one before the final one.
func isPreTag(tag string) bool {
	v, ok := parseVersion(tag)
	return ok && len(v.pre) > 0
}

// Which release is which

// releaseName is a release of a project that no release of the repository is linked
// to yet, whatever its state.
type releaseName struct {
	ID   string `db:"id"`
	Name string `db:"name"`
}

// matchRelease finds the release in Kura that one at GitHub means, or "" for none:
// the one named like the tag, then the only one of the same version, then the one
// named like the title. Of two with the same version neither is it. A pre-release
// does not go by its title, which often names the final version. A release can be in
// own with several names.
func matchRelease(tag, title string, prerelease bool, own []releaseName) string {
	named := func(name string) string {
		name = strings.TrimSpace(name)
		if i := slices.IndexFunc(own, func(r releaseName) bool { return name != "" && r.Name == name }); i >= 0 {
			return own[i].ID
		}
		return ""
	}
	if id := named(tag); id != "" {
		return id
	}
	var same []string
	for _, r := range own {
		if sameVersion(r.Name, tag) && !slices.Contains(same, r.ID) {
			same = append(same, r.ID)
		}
	}
	switch {
	case len(same) == 1:
		return same[0]
	case len(same) > 1 || prerelease:
		return ""
	}
	return named(title)
}

// releaseSource tells what a repository says its versions with: releases when it
// has any, otherwise tags.
func releaseSource(releases []github.Release, tags []github.Tag) string {
	if len(releases) == 0 && slices.ContainsFunc(tags, func(t github.Tag) bool { return isVersionTag(t.Name) }) {
		return "tags"
	}
	return "releases"
}

// previewReleases counts what following a repository would do to the releases of a
// project.
func previewReleases(source string, releases []github.Release, tags []github.Tag, own []releaseName) (out RepoPreview) {
	out.ReleaseSource = source
	if source == "tags" {
		releases = nil
		for _, t := range tags {
			if isVersionTag(t.Name) {
				releases = append(releases, github.Release{Tag: t.Name, Prerelease: isPreTag(t.Name)})
			}
		}
	}
	own = slices.Clone(own)
	for _, r := range releases {
		out.Releases++
		if r.Draft {
			out.Drafts++
		}
		if r.Prerelease {
			out.Prereleases++
		}
		id := matchRelease(r.Tag, r.Title, r.Prerelease, own)
		if id == "" {
			out.Added++
			continue
		}
		out.Matched++
		// The next one cannot mean it too.
		own = slices.DeleteFunc(own, func(o releaseName) bool { return o.ID == id })
	}
	return out
}

// Which side wins

// verdict is what a release from GitHub does to what is known about it.
type verdict string

const (
	// ignoreIt is older than what is known, or no more than a rumor.
	ignoreIt verdict = "ignore"
	takeIt   verdict = "take"
	// markGone keeps everything and marks the release as no longer there.
	markGone verdict = "gone"
)

// weighRelease decides about one release. known is nil for a new one. listed says
// that it comes from a list, which is the truth. A message can be old, repeated or
// out of order, and counts only for a draft, which the lists may not show. What was
// published once is never a draft again here.
func weighRelease(known *gitRelease, now github.Release, listed bool) verdict {
	switch {
	case listed && known != nil && !known.Draft && now.Draft:
		return markGone
	case listed:
		return takeIt
	case !now.Draft:
		return ignoreIt
	case known == nil:
		return takeIt
	case !known.Draft || unixMilli(now.Changed()) < known.ChangedAt:
		return ignoreIt
	case known.GoneAt != nil && unixMilli(now.Changed()) == known.ChangedAt:
		// The same message again, after the draft was deleted.
		return ignoreIt
	}
	return takeIt
}

// missingReleases returns the IDs of those that a list no longer has. Only a
// complete list proves that. GitHub shows drafts only to some, so one that is
// missing says nothing unless the list has another one.
func missingReleases(known []gitRelease, list []github.Release, complete bool) (ids []string) {
	if !complete {
		return nil
	}
	there, drafts := map[int64]bool{}, false
	for _, r := range list {
		there[r.ID] = true
		drafts = drafts || r.Draft
	}
	for _, k := range known {
		if k.ExternalID != nil && k.GoneAt == nil && !there[*k.ExternalID] && (!k.Draft || drafts) {
			ids = append(ids, k.ID)
		}
	}
	return ids
}

// settled is a release in Kura after GitHub had its say. Its name, its issues and
// an archived state are never touched.
type settled struct {
	State       string
	ReleaseDate *string
	ReleasedAt  *int64
	Notes       string
	NotesFrom   string
	// OtherNotes says that somebody wrote notes here that differ from those at GitHub.
	OtherNotes bool
}

// settleRelease decides who wins. Tag, address, date and the mark of a pre-release
// are always those of GitHub. It ships a planned release, but nothing takes one
// back. Notes that somebody wrote here stay. Others follow GitHub, but an empty text
// there does not replace what Kura put together.
func settleRelease(own Release, at gitRelease) settled {
	out := settled{State: own.State, ReleaseDate: own.ReleaseDate, ReleasedAt: own.ReleasedAt, Notes: own.Notes, NotesFrom: own.NotesFrom}
	if !at.Draft && at.PublishedAt != nil {
		if own.State == "planned" {
			out.State = "released"
		}
		out.ReleasedAt = at.PublishedAt
		if at.PublishedDay != nil {
			out.ReleaseDate = at.PublishedDay
		}
	}
	notes := strings.ReplaceAll(at.Notes, "\r\n", "\n")
	theirs := strings.TrimSpace(notes)
	switch {
	case own.NotesFrom == "github":
		out.Notes = notes
	case own.NotesFrom == "own" && strings.TrimSpace(own.Notes) != "":
		out.OtherNotes = theirs != "" && theirs != strings.TrimSpace(own.Notes)
	case theirs != "":
		out.Notes, out.NotesFrom = notes, "github"
	}
	return out
}

// publishedDay is the date of a release: the day on which it came out where the person
// lives who connected the repository. It is decided once and then kept in the row, so
// that no old date moves when that person changes the time zone or somebody else connects
// the repository again. Only another time at GitHub decides it anew. known is what row
// was before, or nil.
func publishedDay(known *gitRelease, row gitRelease, zone string) *string {
	if row.PublishedAt == nil {
		return nil
	}
	if known != nil && known.PublishedDay != nil && known.PublishedAt != nil && *known.PublishedAt == *row.PublishedAt {
		return known.PublishedDay
	}
	return new(dayIn(time.UnixMilli(*row.PublishedAt), zone))
}

// correctedDate is the date of a release here once the day of the leading row at is
// known, for one that got the day in UTC from Kura 1.4. A date that is not that one was
// chosen by somebody and stays, and so does that of a planned release.
func correctedDate(own Release, at gitRelease) *string {
	if own.State == "planned" || at.PublishedAt == nil || deref(own.ReleaseDate) != dayIn(time.UnixMilli(*at.PublishedAt), "UTC") {
		return own.ReleaseDate
	}
	return at.PublishedDay
}

// unixMilli is a time as it is stored, and 0 for none.
func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// What code belongs to a release

// shipped is a version that came out.
type shipped struct {
	Tag string
	At  int64
	Pre bool
}

// before returns the tag that the code of a release is counted from, or "" when it
// is the first one. It goes by the number of the version and not by the date, so
// v1.3.1 is compared with v1.3.0 also after v1.4.0 came out. A final version counts
// from the last final one, a pre-release from whatever came before it. Names without
// a version go by the date.
func before(r shipped, all []shipped) string {
	mine, numbered := parseVersion(r.Tag)
	return latest(all, func(o shipped, v version, ok bool) bool {
		if o.Tag == r.Tag || o.Pre && !r.Pre || ok != numbered {
			return false
		}
		if numbered {
			return v.compare(mine) < 0
		}
		return o.At < r.At
	})
}

// lastFinal returns the tag that everything "not yet released" is counted from.
func lastFinal(all []shipped) string {
	final := func(numbered bool) string {
		return latest(all, func(o shipped, _ version, ok bool) bool { return !o.Pre && ok == numbered })
	}
	return firstNonEmpty(final(true), final(false))
}

// latest picks the highest version that wanted accepts, or the last by date when
// they have none.
func latest(all []shipped, wanted func(o shipped, v version, ok bool) bool) string {
	var best shipped
	var bestVersion version
	for _, o := range all {
		v, ok := parseVersion(o.Tag)
		if !wanted(o, v, ok) {
			continue
		}
		newer := best.Tag == ""
		if !newer {
			newer = cmp.Or(v.compare(bestVersion), cmp.Compare(o.At, best.At), strings.Compare(o.Tag, best.Tag)) > 0
		}
		if newer {
			best, bestVersion = o, v
		}
	}
	return best.Tag
}

// isSettled tells whether the commits that name no pull request really came without one.
// GitHub learns that only some seconds after a merge, for the commits behind a merge commit
// last of all. start is when the round began. A commit can be made while it goes on, but one
// with a date far ahead must not keep it waiting.
func isSettled(commits []github.Commit, branch string, start time.Time) bool {
	alone, fresh := false, false
	for _, c := range commits {
		single := !c.Merge && pullOf(c, branch) == 0
		alone = alone || single
		if (single || c.Merge) && isFresh(c.At, start) {
			fresh = true
		}
	}
	return !alone || !fresh
}

// isFresh tells whether something happened so shortly before a round that GitHub may not
// say everything about it yet.
func isFresh(at, start time.Time) bool {
	age := start.Sub(at)
	return age < gitSettles && age > -gitRoundTime
}

// How code finds its issue

// foundKey is a key of an issue in a pull request or commit.
type foundKey struct {
	Key string
	// FoundIn is title, branch or text.
	FoundIn string
	// Moves is false when the code only refers to the issue.
	Moves bool
}

// maxKeys bounds what one pull request can touch.
const maxKeys = 50

var (
	titleKeyRe  = regexp.MustCompile(`[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,8}`)
	branchKeyRe = regexp.MustCompile(`(?i)[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,8}`)
	textKeyRe   = regexp.MustCompile(`(?i:\b(closes|fixes|resolves|refs):?)((?:[ \t]*(?:,|&|\band\b)?[ \t]*\b[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,8}\b)+)`)
	// Templates keep their hints in comments, and code only quotes.
	notSaidRe = regexp.MustCompile("(?s)<!--.*?(?:-->|$)|```.*?(?:```|$)|`[^`\n]*`")
	revertRe  = regexp.MustCompile(`(?i)^revert\b`)
)

// keysIn returns the keys that re finds as words of their own. In the name of a
// branch an underscore divides words too.
func keysIn(re *regexp.Regexp, text string) (keys []string) {
	word := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' && re != branchKeyRe
	}
	for at := 0; at < len(text); {
		loc := re.FindStringIndex(text[at:])
		if loc == nil {
			return keys
		}
		from, to := at+loc[0], at+loc[1]
		// At an end of the text these are no letters.
		left, _ := utf8.DecodeLastRuneInString(text[:from])
		right, _ := utf8.DecodeRuneInString(text[to:])
		if word(left) || word(right) {
			at = from + 1
			continue
		}
		keys = append(keys, strings.ToUpper(text[from:to]))
		at = to
	}
	return keys
}

// codeKeys finds the issues that a pull request or commit names. title is the title
// or the first line, branch is empty for a commit, and text is the rest. In a title
// and in a branch every key counts, in a text only behind closes, fixes, resolves or
// refs. What is only referred to does not move, also when the title names it, unless
// the text closes it too. A revert moves nothing. Whether there is such an issue, in
// a project of the repository, is for the caller to find out.
func codeKeys(title, branch, text string) []foundKey {
	var out []foundKey
	add := func(key, in string, moves bool) {
		if i := slices.IndexFunc(out, func(k foundKey) bool { return k.Key == key }); i >= 0 {
			if in == "text" {
				out[i].Moves = moves
			}
		} else if len(out) < maxKeys {
			out = append(out, foundKey{key, in, moves})
		}
	}
	for _, key := range keysIn(titleKeyRe, title) {
		add(key, "title", true)
	}
	for _, key := range keysIn(branchKeyRe, branch) {
		add(key, "branch", true)
	}
	said := textKeyRe.FindAllStringSubmatch(notSaidRe.ReplaceAllString(text, " "), -1)
	// First what is referred to, so that closing wins.
	for _, closing := range []bool{false, true} {
		for _, m := range said {
			if strings.EqualFold(m[1], "refs") != closing {
				for _, key := range keysIn(titleKeyRe, m[2]) {
					add(key, "text", closing)
				}
			}
		}
	}
	if revertRe.MatchString(strings.TrimSpace(title)) {
		for i := range out {
			out[i].Moves = false
		}
	}
	return out
}

// Movement

// Movements of an issue by a pull request.
const (
	moveOpened = "opened"
	moveMerged = "merged"
)

// isShown tells whether a pull request appears in Kura. One from outside has to be
// merged first, however many keys it has.
func isShown(p github.Pull) bool { return !p.Outside() || p.State == github.Merged }

// movementOf tells which movement a pull request causes. was is its state when it
// was read last, or empty when it is new. branch is the one that is read, and since
// when the repository was connected: what happened before moves nothing. Closing and
// opening again move nothing either.
func movementOf(was string, now github.Pull, branch string, since int64) string {
	switch {
	case !isShown(now):
	case now.State == github.Merged && was != github.Merged && now.Base == branch && unixMilli(now.MergedAt) >= since:
		return moveMerged
	case now.State == github.Open && (was == github.Draft || was == "" && unixMilli(now.CreatedAt) >= since):
		return moveOpened
	}
	return ""
}

// movesForward tells whether to is further on than from: in a later category, or
// behind it in the same one. Code never moves an issue back.
func movesForward(from, to Status) bool {
	order := []string{"backlog", "todo", "in_progress", "done"}
	return cmp.Or(cmp.Compare(slices.Index(order, from.Category), slices.Index(order, to.Category)), strings.Compare(from.Rank, to.Rank)) < 0
}

// Rounds

const (
	gitRound = 5 * time.Minute
	// gitPause is the least time between two rounds of a repository.
	gitPause = 10 * time.Second
	// gitLag is how long after a message the lists of GitHub may still not have what it is
	// about. A new release takes up to 2 seconds, a new or changed issue up to 6.
	gitLag = 10 * time.Second
	// gitSettles is how long after a merge GitHub may still not name the pull request of a
	// commit. It takes up to 6 seconds.
	gitSettles = 30 * time.Second
	// gitClosed is how long to wait when the way is barred, which only a person can change.
	gitClosed = time.Hour
)

// nextRound tells when to read a repository again. err is why the last round failed,
// and failures how many did in a row, with that one.
func nextRound(err error, failures int, now time.Time) time.Time {
	if err == nil {
		return now.Add(gitRound)
	}
	switch github.KindOf(err) {
	case github.Limited:
		if until := github.UntilOf(err); until.After(now) {
			return until
		}
	case github.SignIn, github.NoAccess, github.Gone:
		return now.Add(gitClosed)
	}
	waits := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}
	return now.Add(waits[min(max(failures, 1), len(waits))-1])
}
