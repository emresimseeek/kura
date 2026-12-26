package repo

import (
	"cmp"
	"context"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/refs"
)

// MaxCommitSubjectRunes is the soft limit for commit subjects and PR titles.
// Longer lines are not cut mid-sentence; the runner asks the agent once for a shorter line.
const MaxCommitSubjectRunes = 72

var (
	htmlCommRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlTagRe  = regexp.MustCompile(`<[^>]+>`)
	mdImageRe  = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	mdLinkRe   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	bareURLRe  = regexp.MustCompile(`(?i)https?://\S+`)
	mentionRe  = regexp.MustCompile(`(^|[^A-Za-z0-9._%+-])@([A-Za-z0-9][A-Za-z0-9._-]*)`)
	ansiCSIRe  = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	ansiOSCRe  = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	ansiEscRe  = regexp.MustCompile(`\x1b[@-Z\\-_]`)
)

// PRText holds an explicit pull request title and/or body handed in by the agent.
type PRText struct {
	Title    string
	Body     string
	HasTitle bool
	HasBody  bool
}

// Neutral fallback texts used in public repositories when no key-free text remains.
const (
	NeutralCommitMessage = "Update changes"
	NeutralPRTitle       = "Update changes"
	NeutralMergeMessage  = "Merge branch updates"
)

// StripProjectKeys removes keys of the issue's project (present and former, with any number
// and optional retry suffix or kura/ prefix) while preserving unrelated tokens like UTF-8 or SHA-256.
func StripProjectKeys(s, issueKey string, formerKeys []string) string {
	prefixes := projectKeyPrefixes(issueKey, formerKeys)
	if len(prefixes) == 0 || s == "" {
		return s
	}
	var quoted []string
	for _, p := range prefixes {
		quoted = append(quoted, regexp.QuoteMeta(p))
	}
	re := regexp.MustCompile(`(?i)(?:kura/)?(?:` + strings.Join(quoted, "|") + `)-[0-9]+(?:-[0-9]+)?`)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = stripProjectKeysLine(line, re)
	}
	return strings.Join(lines, "\n")
}

func projectKeyPrefixes(issueKey string, formerKeys []string) []string {
	seen := make(map[string]bool, 1+len(formerKeys))
	var out []string
	add := func(p string) {
		p = strings.ToUpper(strings.TrimSpace(p))
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if idx := strings.LastIndexByte(issueKey, '-'); idx > 0 && issueNumberSuffix(issueKey) != "" {
		add(issueKey[:idx])
	}
	for _, fk := range formerKeys {
		add(fk)
	}
	return out
}

func isKeyWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func stripProjectKeysLine(line string, re *regexp.Regexp) string {
	locs := re.FindAllStringIndex(line, -1)
	if len(locs) == 0 {
		return line
	}
	var b strings.Builder
	b.Grow(len(line))
	cursor := 0
	changed := false
	for _, loc := range locs {
		from, to := loc[0], loc[1]
		if from < cursor {
			continue
		}
		left, _ := utf8.DecodeLastRuneInString(line[:from])
		right, _ := utf8.DecodeRuneInString(line[to:])
		if (from > 0 && isKeyWordRune(left)) || (to < len(line) && isKeyWordRune(right)) {
			continue
		}
		delFrom, delTo := from, to
		if delFrom > cursor && delTo < len(line) {
			if (line[delFrom-1] == '[' && line[delTo] == ']') || (line[delFrom-1] == '(' && line[delTo] == ')') {
				delFrom--
				delTo++
			}
		}
		if delTo < len(line) && line[delTo] == ':' {
			after := delTo + 1
			if after == len(line) || line[after] == ' ' || line[after] == '\t' {
				delTo = after
			}
		}
		b.WriteString(line[cursor:delFrom])
		cursor = delTo
		changed = true
	}
	if !changed {
		return line
	}
	b.WriteString(line[cursor:])
	cleaned := b.String()
	// Preserve leading indentation while collapsing spaces introduced by removal.
	leadLen := 0
	for leadLen < len(cleaned) && (cleaned[leadLen] == ' ' || cleaned[leadLen] == '\t') {
		leadLen++
	}
	indent := cleaned[:leadLen]
	rest := strings.TrimSpace(cleaned[leadLen:])
	for _, sep := range []string{": ", "- ", "– ", "— ", "· "} {
		if after, ok := strings.CutPrefix(rest, sep); ok {
			rest = strings.TrimSpace(after)
		}
	}
	if rest == "" || rest == ":" || rest == "-" || rest == "–" || rest == "—" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(indent) + len(rest))
	out.WriteString(indent)
	prevSpace := false
	for _, r := range rest {
		if r == ' ' || r == '\t' {
			if !prevSpace {
				out.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		out.WriteRune(r)
	}
	return strings.TrimRight(out.String(), " \t")
}

// MergeCommitMessage returns the merge commit message for label, replacing branch
// names that are runner branches or carry project keys when public is true.
func MergeCommitMessage(label string, isRemoteJobBranch bool, issueKey string, formerKeys []string, public bool) string {
	if !public {
		if strings.TrimSpace(label) == "" {
			return issueKey + " merge"
		}
		return "Merge " + label
	}
	trimmed := strings.TrimSpace(label)
	if isRemoteJobBranch || trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "kura/") || StripProjectKeys(trimmed, issueKey, formerKeys) != trimmed {
		return NeutralMergeMessage
	}
	return "Merge " + trimmed
}

// HasUncommittedChanges reports whether work/<wtKey> has staged/unstaged changes
// against refs/heads/<branch> (or an unresolved merge second parent).
func (m *Manager) HasUncommittedChanges(ctx context.Context, req CommitRequest) (bool, error) {
	if req.MergeSecondParent != "" {
		return true, nil
	}
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return false, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return false, err
	}
	wtKey := req.WorktreeKey
	if wtKey == "" {
		wtKey = WorktreeKey(req.IssueKey, req.IssueID, req.Branch, req.FormerKeys, false)
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return false, err
	}
	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkWorktreeMetaMatches(wtKey, req.IssueID, normalizeRepoID(req.RepoID, req.RepoName), req.RepoName, req.Branch); err != nil {
		return false, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return false, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return false, err
	}
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return false, err
	}
	defer wtRoot.Close()

	branchRef := "refs/heads/" + req.Branch
	parentOID, ok, err := m.revParseCommit(ctx, repoPath, branchRef)
	if err != nil || !ok {
		return false, err
	}
	parentTree, err := m.revParseTree(ctx, repoPath, parentOID)
	if err != nil {
		return false, err
	}
	idxFile, err := m.newTempIndex()
	if err != nil {
		return false, err
	}
	defer os.Remove(idxFile)

	baseOpts := gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		indexFile: idxFile,
		dir:       wtPath,
		emptyHome: m.emptyHome,
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "read-tree", parentOID); err != nil {
		return false, err
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "add", "--all", "--", "."); err != nil {
		return false, err
	}
	treeOut, _, err := m.gitRun(ctx, baseOpts, "write-tree")
	if err != nil {
		return false, err
	}
	newTree := strings.TrimSpace(treeOut)
	if !isHexOID(newTree) {
		return false, nil
	}
	return newTree != parentTree, nil
}

// ParseCommitSubjectIn extracts the last Commit: line outside code fences and
// PR-Body blocks, strips runner paths and inline trailers, and reports whether
// it exceeds MaxCommitSubjectRunes without cutting it mid-sentence.
func ParseCommitSubjectIn(answer string, workDirs, runnerDirs []string) (subject string, found, tooLong bool) {
	lines := strings.Split(answer, "\n")
	var (
		fenceChar byte
		fenceLen  int
		inPRBody  bool
	)
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if fenceChar != 0 {
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n := openingFence(line); n > 0 {
			fenceChar, fenceLen = ch, n
			continue
		}
		if inPRBody {
			if isPREndLine(line) {
				inPRBody = false
				continue
			}
			if isCommitLine(line) || isPRTitleLine(line) {
				inPRBody = false
			} else {
				continue
			}
		}
		if _, ok := cutPRBodyLine(line); ok {
			inPRBody = true
			continue
		}
		if msg, ok := cutCommitLine(line); ok {
			msg = refs.StripRunnerPathsWith(msg, workDirs, runnerDirs)
			msg = strings.TrimSpace(stripInlineTrailers(msg))
			if msg != "" && !isTrailerLine(msg) && !hasEmailOrMakerLink(msg) {
				subject = msg
				found = true
			}
		}
	}
	if !found {
		return "", false, false
	}
	subject = clampLine(subject, 512)
	return subject, true, utf8.RuneCountInString(subject) > MaxCommitSubjectRunes
}

// ParsePRTextIn extracts explicit PR-Title and PR-Body...End-PR blocks from an
// agent message. Text outside those blocks (such as team notes) is ignored.
func ParsePRTextIn(answer string, workDirs, runnerDirs []string) PRText {
	var out PRText
	lines := strings.Split(answer, "\n")
	var (
		fenceChar byte
		fenceLen  int
		inPRBody  bool
		bodyLines []string
	)
	flushBody := func() {
		if !inPRBody {
			return
		}
		cleaned := CleanPRBodyIn(strings.Join(bodyLines, "\n"), workDirs, runnerDirs)
		if cleaned != "" {
			out.Body = cleaned
			out.HasBody = true
		}
		bodyLines = nil
		inPRBody = false
	}
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if fenceChar != 0 {
			if inPRBody {
				bodyLines = append(bodyLines, line)
			}
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if inPRBody {
			if isPREndLine(line) {
				flushBody()
				continue
			}
			if isCommitLine(line) || isPRTitleLine(line) {
				flushBody()
			} else {
				if ch, n := openingFence(line); n > 0 {
					fenceChar, fenceLen = ch, n
				}
				bodyLines = append(bodyLines, line)
				continue
			}
		}
		if ch, n := openingFence(line); n > 0 {
			fenceChar, fenceLen = ch, n
			continue
		}
		if titleVal, ok := cutPRTitleLine(line); ok {
			if cleaned := CleanPRTitleIn(titleVal, "", workDirs, runnerDirs); cleaned != "" {
				out.Title = cleaned
				out.HasTitle = true
			}
			continue
		}
		if first, ok := cutPRBodyLine(line); ok {
			inPRBody = true
			bodyLines = nil
			if first != "" {
				bodyLines = append(bodyLines, first)
			}
		}
	}
	flushBody()
	return out
}

// FormatCommitMessageFor behaves like FormatCommitMessageIn and, when public is true,
// strips project keys (present and former) and uses NeutralCommitMessage instead of the key.
func FormatCommitMessageFor(answer, issueKey, issueTitle string, formerKeys []string, public bool, workDirs, runnerDirs []string) string {
	if !public {
		return FormatCommitMessageIn(answer, issueKey, issueTitle, workDirs, runnerDirs)
	}
	if subject, found, _ := ParseCommitSubjectIn(answer, workDirs, runnerDirs); found {
		if clean := strings.TrimSpace(StripProjectKeys(subject, issueKey, formerKeys)); clean != "" {
			return clampLine(clean, 512)
		}
	}
	title := strings.TrimSpace(StripProjectKeys(issueTitle, issueKey, formerKeys))
	if title == "" {
		return NeutralCommitMessage
	}
	fallback := refs.StripRunnerPathsWith(title, workDirs, runnerDirs)
	fallback = strings.TrimSpace(StripProjectKeys(fallback, issueKey, formerKeys))
	if fallback == "" {
		return NeutralCommitMessage
	}
	return clampLine(fallback, 256)
}

// FormatCommitMessageIn extracts the last valid Commit: line using workDirs and
// runnerDirs to rewrite runner paths, falling back to the title of the issue. Its
// key means nothing to the readers of a repository; Kura finds the work by its branch.
// It never truncates a subject at 72 characters; only a 512-byte safety cap applies.
func FormatCommitMessageIn(answer, issueKey, issueTitle string, workDirs, runnerDirs []string) string {
	if subject, found, _ := ParseCommitSubjectIn(answer, workDirs, runnerDirs); found {
		return subject
	}
	fallback := refs.StripRunnerPathsWith(cmp.Or(strings.TrimSpace(issueTitle), issueKey), workDirs, runnerDirs)
	return clampLine(strings.TrimSpace(fallback), 256)
}

// CleanPRTitleFor behaves like CleanPRTitleIn and, when public is true, strips project keys
// from both title and fallback and uses NeutralPRTitle when nothing remains.
func CleanPRTitleFor(title, fallback, issueKey string, formerKeys []string, public bool, workDirs, runnerDirs []string) string {
	if !public {
		return CleanPRTitleIn(title, fallback, workDirs, runnerDirs)
	}
	t := strings.TrimSpace(StripProjectKeys(title, issueKey, formerKeys))
	fb := strings.TrimSpace(StripProjectKeys(fallback, issueKey, formerKeys))
	if fb == "" {
		fb = NeutralPRTitle
	}
	cleaned := CleanPRTitleIn(t, fb, workDirs, runnerDirs)
	cleaned = strings.TrimSpace(StripProjectKeys(cleaned, issueKey, formerKeys))
	if cleaned == "" {
		return NeutralPRTitle
	}
	return clampLine(cleaned, 256)
}

// CleanPRTitleIn applies path stripping and commit-message cleaning rules to a
// pull request title, falling back to cleaned fallback when empty or rejected.
func CleanPRTitleIn(title, fallback string, workDirs, runnerDirs []string) string {
	title = refs.StripRunnerPathsWith(title, workDirs, runnerDirs)
	cleaned := strings.TrimSpace(stripInlineTrailers(clampLine(title, 256)))
	if cleaned != "" && !isTrailerLine(cleaned) && !hasEmailOrMakerLink(cleaned) {
		return cleaned
	}
	fb := refs.StripRunnerPathsWith(strings.TrimSpace(fallback), workDirs, runnerDirs)
	return clampLine(strings.TrimSpace(fb), 256)
}

// CleanPRBodyFor behaves like CleanPRBodyIn and, when public is true, strips project keys
// while preserving Markdown indentation and blank lines.
func CleanPRBodyFor(msg, issueKey string, formerKeys []string, public bool, workDirs, runnerDirs []string) string {
	cleaned := CleanPRBodyIn(msg, workDirs, runnerDirs)
	if !public || cleaned == "" {
		return cleaned
	}
	return CleanPRBodyIn(StripProjectKeys(cleaned, issueKey, formerKeys), workDirs, runnerDirs)
}

// CleanPRBodyIn removes runner paths, Commit:/PR marker lines outside code fences,
// authorship/tool trailers, emails, and agent-maker links while keeping Markdown
// indentation and blank lines.
func CleanPRBodyIn(msg string, workDirs, runnerDirs []string) string {
	msg = refs.StripRunnerPathsWith(msg, workDirs, runnerDirs)
	var (
		kept      []string
		prevBlank = true
		fenceChar byte
		fenceLen  int
	)
	for _, raw := range strings.Split(msg, "\n") {
		line := strings.TrimRight(raw, "\r")
		if fenceChar != 0 {
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			kept = append(kept, line)
			prevBlank = false
			continue
		}
		if ch, n := openingFence(line); n > 0 {
			fenceChar, fenceLen = ch, n
			kept = append(kept, line)
			prevBlank = false
			continue
		}
		if strings.HasPrefix(line, "Commit:") || isPRTitleLine(line) || isPREndLine(line) {
			continue
		}
		if _, ok := cutPRBodyLine(line); ok {
			continue
		}
		if strings.TrimSpace(line) == "" {
			if !prevBlank {
				kept = append(kept, "")
				prevBlank = true
			}
			continue
		}
		if isTrailerLine(line) {
			continue
		}
		cleaned := stripInlineTrailers(line)
		if cleaned != line && strings.TrimSpace(cleaned) == "" {
			continue
		}
		if hasEmailOrMakerLink(cleaned) {
			continue
		}
		kept = append(kept, cleaned)
		prevBlank = false
	}
	for len(kept) > 0 && kept[len(kept)-1] == "" {
		kept = kept[:len(kept)-1]
	}
	return strings.Join(kept, "\n")
}

// FormatFallbackPRBodyFor behaves like FormatFallbackPRBody and, when public is true,
// strips project keys from title and description and uses NeutralPRTitle when empty.
func FormatFallbackPRBodyFor(issueKey, issueTitle, issueDesc string, formerKeys []string, outside, public bool, workDirs, runnerDirs []string) string {
	if !public {
		return FormatFallbackPRBody(issueKey, issueTitle, issueDesc, outside, workDirs, runnerDirs)
	}
	title := CleanPRTitleFor(issueTitle, "", issueKey, formerKeys, true, workDirs, runnerDirs)
	desc := CleanFallbackDescription(issueDesc, outside, workDirs, runnerDirs)
	if desc != "" {
		desc = CleanPRBodyIn(StripProjectKeys(desc, issueKey, formerKeys), workDirs, runnerDirs)
	}
	var parts []string
	if title != "" {
		parts = append(parts, title)
	}
	if desc != "" && !strings.EqualFold(strings.TrimSpace(desc), strings.TrimSpace(title)) {
		parts = append(parts, desc)
	}
	if len(parts) == 0 {
		return NeutralPRTitle
	}
	return strings.Join(parts, "\n\n")
}

// FormatFallbackPRBody builds a short pull request body from the issue title and
// description (never from the agent's last message).
func FormatFallbackPRBody(issueKey, issueTitle, issueDesc string, outside bool, workDirs, runnerDirs []string) string {
	title := CleanPRTitleIn(issueTitle, issueKey, workDirs, runnerDirs)
	desc := CleanFallbackDescription(issueDesc, outside, workDirs, runnerDirs)
	var parts []string
	if title != "" {
		parts = append(parts, title)
	}
	if desc != "" && !strings.EqualFold(strings.TrimSpace(desc), strings.TrimSpace(title)) {
		parts = append(parts, desc)
	}
	return strings.Join(parts, "\n\n")
}

// CleanFallbackDescription sanitizes and shortens an issue description for use
// as a fallback pull request body. Outside descriptions are stripped to short
// plain text without HTML, links, images, or @mentions.
func CleanFallbackDescription(desc string, outside bool, workDirs, runnerDirs []string) string {
	if strings.TrimSpace(desc) == "" {
		return ""
	}
	s := strings.ToValidUTF8(desc, "")
	s = ansiOSCRe.ReplaceAllString(s, "")
	s = ansiCSIRe.ReplaceAllString(s, "")
	s = ansiEscRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = refs.StripRunnerPathsWith(s, workDirs, runnerDirs)
	s = htmlCommRe.ReplaceAllString(s, "")

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r), r == 0x200b, r == 0x200c, r == 0x200d, r == 0x200e, r == 0x200f,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0xfeff:
			continue
		default:
			b.WriteRune(r)
		}
	}
	s = b.String()

	maxRunes := 600
	if outside {
		maxRunes = 300
		s = mdImageRe.ReplaceAllString(s, "$1")
		s = mdLinkRe.ReplaceAllString(s, "$1")
		s = htmlTagRe.ReplaceAllString(s, "")
		s = bareURLRe.ReplaceAllString(s, "")
	}
	s = mentionRe.ReplaceAllString(s, "$1$2")

	s = CleanPRBodyIn(s, workDirs, runnerDirs)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return shortenCleanly(s, maxRunes)
}

func shortenCleanly(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	cut := min(maxRunes, len(runes))
	window := string(runes[:cut])
	if idx := strings.LastIndex(window, "\n\n"); idx > len(window)/3 {
		return strings.TrimSpace(window[:idx])
	}
	if idx := strings.LastIndexByte(window, '\n'); idx > len(window)/2 {
		return strings.TrimSpace(window[:idx])
	}
	if idx := strings.LastIndexAny(window, ".!?"); idx > len(window)/2 {
		return strings.TrimSpace(window[:idx+1])
	}
	if idx := strings.LastIndexFunc(window, unicode.IsSpace); idx > 0 {
		return strings.TrimRight(window[:idx], ".,;: ") + "..."
	}
	return strings.TrimSpace(window) + "..."
}

func openingFence(line string) (byte, int) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	return ch, n
}

func isClosingFence(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < minLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

func cutCommitLine(line string) (string, bool) {
	if strings.HasPrefix(line, "Commit: ") {
		return strings.TrimSpace(strings.TrimPrefix(line, "Commit: ")), true
	}
	return "", false
}

func isCommitLine(line string) bool {
	_, ok := cutCommitLine(line)
	return ok
}

func cutPRTitleLine(line string) (string, bool) {
	low := strings.ToLower(line)
	for _, p := range []string{"pr-title:", "pr title:"} {
		if strings.HasPrefix(low, p) {
			return strings.TrimSpace(line[len(p):]), true
		}
	}
	return "", false
}

func isPRTitleLine(line string) bool {
	_, ok := cutPRTitleLine(line)
	return ok
}

func cutPRBodyLine(line string) (string, bool) {
	low := strings.ToLower(line)
	for _, p := range []string{"pr-body:", "pr body:"} {
		if strings.HasPrefix(low, p) {
			return strings.TrimSpace(line[len(p):]), true
		}
	}
	return "", false
}

func isPREndLine(line string) bool {
	low := strings.ToLower(strings.TrimSpace(line))
	return low == "end-pr" || low == "end pr"
}
