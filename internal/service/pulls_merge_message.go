package service

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	maxSquashTitleRunes   = 256
	maxSquashMessageRunes = 4000
	defaultSquashTitle    = "Update changes"
)

var (
	squashANSIOSCRe     = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	squashANSICSIRe     = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	squashANSIEscRe     = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	squashHTMLCommRe    = regexp.MustCompile(`(?s)<!--.*?-->`)
	squashHTMLPicRe     = regexp.MustCompile(`(?is)<picture\b[^>]*>.*?</picture>`)
	squashHTMLImgRe     = regexp.MustCompile(`(?is)<img\b[^>]*>`)
	squashChecklistRe   = regexp.MustCompile(`^[ \t]*(?:[-*+]|[0-9]+\.)[ \t]+\[[ xX]\](?:[ \t]|$)`)
	squashHyphenRuleRe  = regexp.MustCompile(`^[ \t]*-{3,}[ \t]*$`)
	squashEmptyBulletRe = regexp.MustCompile(`^[ \t]*(?:[-*+]|[0-9]+\.)[ \t]*$`)
	squashEmptyLabelRe  = regexp.MustCompile(`(?i)^[ \t]*(?:[-*+]|[0-9]+\.)?[ \t]*(?:(?:issue|task|board|talk|link|ref|refs|ticket|tracking|see|url|kura):)?[ \t]*$`)
	squashMDLinkedImgRe = regexp.MustCompile(`\[!\[[^\]]*\]\([^)]*\)\]\([^)]*\)`)
	squashMDImageRe     = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	squashMDLinkRe      = regexp.MustCompile(`\[([^\]]*)\]\(([^)]+)\)`)
	squashAngleURLRe    = regexp.MustCompile(`(?i)<(https?://[^>]+)>`)
	squashBareURLRe     = regexp.MustCompile(`(?i)https?://[^\s"'<>()\[\]\x60]+`)
	squashEmptyParensRe = regexp.MustCompile(`\(\s*\)`)
	squashSpaceBeforeRe = regexp.MustCompile(`[ \t]+([.,;:!?])`)
	squashMultiSpaceRe  = regexp.MustCompile(` {2,}`)

	squashTrailerPrefixes = []string{
		"co-authored-by:",
		"signed-off-by:",
		"generated with",
		"made-by:",
		"assisted-by:",
		"reviewed-by:",
	}
)

func (s *Service) pullAuthorProgram(ctx context.Context, repoID string, prNumber int64, headSHA, issueID string) (string, error) {
	var prog string
	err := s.DB.Q().Get(ctx, &prog, `SELECT COALESCE(NULLIF(j.program, ''), u.program, '')
		FROM agent_job_pushes p
		LEFT JOIN agent_jobs j ON j.id = p.job_id
		LEFT JOIN users u ON u.id = p.agent_id
		WHERE p.repo_id = ? AND p.pr_number = ? AND p.head_sha = ?`, repoID, prNumber, headSHA)
	if err == nil {
		return prog, nil
	}
	if !store.NotFound(err) {
		return "", err
	}
	err = s.DB.Q().Get(ctx, &prog, `SELECT COALESCE(NULLIF(j.program, ''), u.program, '')
		FROM agent_job_pushes p
		LEFT JOIN agent_jobs j ON j.id = p.job_id
		LEFT JOIN users u ON u.id = p.agent_id
		WHERE p.repo_id = ? AND p.pr_number = ? AND p.issue_id = ?
		ORDER BY p.created_at DESC, p.head_sha DESC LIMIT 1`, repoID, prNumber, issueID)
	if store.NotFound(err) {
		return "", nil
	}
	return prog, err
}

// buildSquashCommitMessage builds the commit_title and commit_message sent on a
// squash merge. It drops checklists, images, links into boardBaseURL, and trailer
// lines from the PR description, cuts at whole UTF-8 characters within
// maxSquashMessageRunes, and appends coauthor once when non-empty.
func buildSquashCommitMessage(number int64, title, body, boardBaseURL, coauthor string) (commitTitle, commitMessage string) {
	commitTitle = cleanSquashTitle(number, title)
	commitMessage = cleanSquashBody(body, boardBaseURL, strings.TrimSpace(coauthor))
	return commitTitle, commitMessage
}

func cleanSquashTitle(number int64, raw string) string {
	s := sanitizeSquashText(raw)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.Join(strings.Fields(s), " ")
	suffix := fmt.Sprintf(" (#%d)", number)
	for strings.HasSuffix(s, suffix) {
		s = strings.TrimSpace(strings.TrimSuffix(s, suffix))
	}
	if s == "" {
		s = defaultSquashTitle
	}
	maxTitle := maxSquashTitleRunes - utf8.RuneCountInString(suffix)
	if maxTitle > 0 && utf8.RuneCountInString(s) > maxTitle {
		s = strings.TrimSpace(cutRunes(s, maxTitle))
	}
	return s + suffix
}

type squashLine struct {
	text      string
	fenced    bool
	removed   bool
	isTrailer bool
}

type boardMatcher struct {
	hostname      string
	port          string
	hasCustomPort bool
	basePath      string
}

func parseBoardMatcher(rawBase string) *boardMatcher {
	rawBase = strings.TrimSpace(rawBase)
	if rawBase == "" {
		return nil
	}
	u, err := url.Parse(rawBase)
	if err != nil {
		return nil
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil
	}
	port := u.Port()
	return &boardMatcher{
		hostname:      host,
		port:          port,
		hasCustomPort: !isDefaultPort(scheme, port),
		basePath:      strings.TrimSuffix(u.Path, "/"),
	}
}

func isDefaultPort(scheme, port string) bool {
	return port == "" || (scheme == "http" && port == "80") || (scheme == "https" && port == "443")
}

func effectivePort(scheme, port string) string {
	if port != "" {
		return port
	}
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func (b *boardMatcher) matches(rawURL string) bool {
	if b == nil {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if !strings.EqualFold(u.Hostname(), b.hostname) {
		return false
	}
	if b.hasCustomPort {
		if effectivePort(scheme, u.Port()) != b.port {
			return false
		}
	} else if !isDefaultPort(scheme, u.Port()) {
		return false
	}
	if b.basePath != "" && u.Path != b.basePath && !strings.HasPrefix(u.Path, b.basePath+"/") {
		return false
	}
	return true
}

func cleanSquashBody(raw, boardBaseURL, coauthor string) string {
	s := sanitizeSquashText(raw)
	if strings.TrimSpace(s) == "" {
		return coauthor
	}
	board := parseBoardMatcher(boardBaseURL)
	rawLines := strings.Split(s, "\n")
	lines := make([]squashLine, len(rawLines))
	var (
		fenceChar byte
		fenceLen  int
	)
	for i, line := range rawLines {
		if fenceChar != 0 {
			lines[i] = squashLine{text: line, fenced: true}
			if isClosingSquashFence(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n := openingSquashFence(line); n > 0 {
			fenceChar, fenceLen = ch, n
			lines[i] = squashLine{text: line, fenced: true}
			continue
		}
		lines[i] = squashLine{text: line}
	}

	// Strip HTML comments, <picture>...</picture>, and <img> tags across contiguous
	// non-fenced runs while keeping line indices aligned 1-to-1.
	htmlChanged := make([]bool, len(lines))
	for i := 0; i < len(lines); {
		if lines[i].fenced {
			i++
			continue
		}
		j := i
		for j < len(lines) && !lines[j].fenced {
			j++
		}
		chunk := make([]string, j-i)
		for k := i; k < j; k++ {
			chunk[k-i] = lines[k].text
		}
		joined := strings.Join(chunk, "\n")
		cleaned := stripHTMLPreservingLines(joined)
		if cleaned != joined {
			after := strings.Split(cleaned, "\n")
			for k := 0; k < len(chunk) && k < len(after); k++ {
				if after[k] != chunk[k] {
					lines[i+k].text = after[k]
					htmlChanged[i+k] = true
				}
			}
		}
		i = j
	}

	skipIndent := -1
	for i := range lines {
		line := lines[i].text
		if lines[i].fenced {
			if board != nil {
				lines[i].text, _ = stripBoardURLs(line, board, false)
			}
			continue
		}
		if skipIndent >= 0 {
			if strings.TrimSpace(line) == "" {
				skipIndent = -1
				lines[i].text = ""
				continue
			}
			if leadingIndent(line) > skipIndent && squashHeadingLevel(line) == 0 {
				lines[i].removed = true
				lines[i].text = ""
				continue
			}
			skipIndent = -1
		}
		if squashChecklistRe.MatchString(line) {
			lines[i].removed = true
			lines[i].text = ""
			skipIndent = leadingIndent(line)
			continue
		}
		if isSquashTrailerLine(line) {
			lines[i].removed = true
			lines[i].isTrailer = true
			lines[i].text = ""
			continue
		}
		hadRemoval := htmlChanged[i]
		hadBoardRemoval := false
		if stripped := squashMDLinkedImgRe.ReplaceAllString(line, ""); stripped != line {
			line = stripped
			hadRemoval = true
		}
		if stripped := squashMDImageRe.ReplaceAllString(line, ""); stripped != line {
			line = stripped
			hadRemoval = true
		}
		if board != nil {
			var removedBoard bool
			line, removedBoard = stripBoardURLs(line, board, true)
			if removedBoard {
				hadRemoval = true
				hadBoardRemoval = true
			}
		}
		if hadRemoval {
			line = cleanupAfterStrip(line)
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || squashEmptyBulletRe.MatchString(line) || !hasLetterOrDigit(trimmed) || (hadBoardRemoval && squashEmptyLabelRe.MatchString(line)) {
				lines[i].removed = true
				lines[i].text = ""
				continue
			}
		}
		lines[i].text = strings.TrimRight(line, " \t")
	}

	// Remove GitHub-style "---------" separators immediately preceding removed trailers.
	for i := range lines {
		if lines[i].removed || lines[i].fenced || !squashHyphenRuleRe.MatchString(lines[i].text) {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if lines[j].isTrailer {
				lines[i].removed = true
				lines[i].isTrailer = true
				lines[i].text = ""
				break
			}
			if !lines[j].removed && strings.TrimSpace(lines[j].text) != "" {
				break
			}
		}
	}

	// Drop ATX headings whose sections became empty because lines inside them were removed.
	changed := true
	for changed {
		changed = false
		for i := range lines {
			if lines[i].removed || lines[i].fenced {
				continue
			}
			lvl := squashHeadingLevel(lines[i].text)
			if lvl == 0 {
				continue
			}
			hasContent := false
			sectionRemoved := false
			for j := i + 1; j < len(lines); j++ {
				if !lines[j].fenced && !lines[j].removed {
					if nextLvl := squashHeadingLevel(lines[j].text); nextLvl > 0 && nextLvl <= lvl {
						break
					}
				}
				if lines[j].removed {
					sectionRemoved = true
					continue
				}
				if strings.TrimSpace(lines[j].text) != "" {
					hasContent = true
					break
				}
			}
			if sectionRemoved && !hasContent {
				lines[i].removed = true
				lines[i].text = ""
				changed = true
			}
		}
	}

	var kept []string
	prevBlank := true
	for _, l := range lines {
		if l.removed {
			continue
		}
		if !l.fenced && strings.TrimSpace(l.text) == "" {
			if !prevBlank {
				kept = append(kept, "")
				prevBlank = true
			}
			continue
		}
		kept = append(kept, l.text)
		prevBlank = false
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}

	body := strings.Join(kept, "\n")
	if body == "" {
		return coauthor
	}
	limit := maxSquashMessageRunes
	if coauthor != "" {
		limit -= utf8.RuneCountInString(coauthor) + 2
	}
	body = cutSquashBody(body, limit)
	if body == "" {
		return coauthor
	}
	if coauthor != "" {
		return body + "\n\n" + coauthor
	}
	return body
}

func sanitizeSquashText(raw string) string {
	s := strings.ToValidUTF8(raw, "")
	s = squashANSIOSCRe.ReplaceAllString(s, "")
	s = squashANSICSIRe.ReplaceAllString(s, "")
	s = squashANSIEscRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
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
	return b.String()
}

func stripHTMLPreservingLines(s string) string {
	preserveLines := func(m string) string {
		if n := strings.Count(m, "\n"); n > 0 {
			return strings.Repeat("\n", n)
		}
		return ""
	}
	s = squashHTMLCommRe.ReplaceAllStringFunc(s, preserveLines)
	s = squashHTMLPicRe.ReplaceAllStringFunc(s, preserveLines)
	s = squashHTMLImgRe.ReplaceAllStringFunc(s, preserveLines)
	return s
}

type textRange struct{ start, end int }

type backtickSpan struct {
	openStart  int
	openEnd    int
	closeStart int
	closeEnd   int
}

func findBacktickSpans(line string) []backtickSpan {
	var spans []backtickSpan
	for i := 0; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		openEnd := i
		for openEnd < len(line) && line[openEnd] == '`' {
			openEnd++
		}
		n := openEnd - i
		matched := false
		for j := openEnd; j < len(line); {
			if line[j] != '`' {
				j++
				continue
			}
			closeEnd := j
			for closeEnd < len(line) && line[closeEnd] == '`' {
				closeEnd++
			}
			if closeEnd-j == n {
				spans = append(spans, backtickSpan{openStart: i, openEnd: openEnd, closeStart: j, closeEnd: closeEnd})
				i = closeEnd
				matched = true
				break
			}
			j = closeEnd
		}
		if !matched {
			i = openEnd
		}
	}
	return spans
}

func applyBoardMDLinks(line string, board *boardMatcher) (string, bool) {
	matches := squashMDLinkRe.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return line, false
	}
	var drops []textRange
	for _, idx := range matches {
		fields := strings.Fields(line[idx[4]:idx[5]])
		if len(fields) == 0 {
			continue
		}
		target := strings.TrimPrefix(strings.TrimSuffix(fields[0], ">"), "<")
		if board.matches(target) {
			drops = append(drops, textRange{idx[0], idx[1]})
		}
	}
	if len(drops) == 0 {
		return line, false
	}
	for _, sp := range findBacktickSpans(line) {
		touched := false
		for _, d := range drops {
			if d.start >= sp.openEnd && d.end <= sp.closeStart {
				touched = true
				break
			}
		}
		if !touched {
			continue
		}
		hasOther := false
		pos := sp.openEnd
		for _, d := range drops {
			if d.end <= sp.openEnd || d.start >= sp.closeStart {
				continue
			}
			if d.start > pos && strings.Trim(line[pos:d.start], " \t") != "" {
				hasOther = true
				break
			}
			if d.end > pos {
				pos = d.end
			}
		}
		if !hasOther && pos < sp.closeStart && strings.Trim(line[pos:sp.closeStart], " \t") != "" {
			hasOther = true
		}
		if !hasOther {
			drops = append(drops, textRange{sp.openStart, sp.closeEnd})
		}
	}
	slices.SortFunc(drops, func(a, b textRange) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	var b strings.Builder
	b.Grow(len(line))
	pos := 0
	for _, d := range drops {
		if d.end <= pos {
			continue
		}
		if d.start > pos {
			b.WriteString(line[pos:d.start])
		}
		if d.end > pos {
			pos = d.end
		}
	}
	if pos < len(line) {
		b.WriteString(line[pos:])
	}
	return b.String(), true
}

func stripBoardURLsPlain(line string, board *boardMatcher) (string, bool) {
	removed := false
	line = squashAngleURLRe.ReplaceAllStringFunc(line, func(m string) string {
		sub := squashAngleURLRe.FindStringSubmatch(m)
		if len(sub) == 2 && board.matches(sub[1]) {
			removed = true
			return ""
		}
		return m
	})
	line = squashBareURLRe.ReplaceAllStringFunc(line, func(raw string) string {
		core, tail := splitSquashTrailingPunct(raw)
		if board.matches(core) {
			removed = true
			return tail
		}
		return raw
	})
	return line, removed
}

func stripBoardURLs(line string, board *boardMatcher, mdLinks bool) (string, bool) {
	if !mdLinks {
		return stripBoardURLsPlain(line, board)
	}
	line, removed := applyBoardMDLinks(line, board)
	spans := findBacktickSpans(line)
	if len(spans) == 0 {
		rest, r := stripBoardURLsPlain(line, board)
		return rest, removed || r
	}
	var b strings.Builder
	b.Grow(len(line))
	pos := 0
	for _, sp := range spans {
		if sp.openStart > pos {
			seg, r := stripBoardURLsPlain(line[pos:sp.openStart], board)
			b.WriteString(seg)
			removed = removed || r
		}
		inner, r := stripBoardURLsPlain(line[sp.openEnd:sp.closeStart], board)
		if r {
			removed = true
			if strings.Trim(inner, " \t") == "" {
				pos = sp.closeEnd
				continue
			}
			if strings.Trim(inner, ".,;:!? \t") == "" {
				b.WriteString(strings.Trim(inner, " \t"))
				pos = sp.closeEnd
				continue
			}
		}
		b.WriteString(line[sp.openStart:sp.openEnd])
		b.WriteString(inner)
		b.WriteString(line[sp.closeStart:sp.closeEnd])
		pos = sp.closeEnd
	}
	if pos < len(line) {
		seg, r := stripBoardURLsPlain(line[pos:], board)
		b.WriteString(seg)
		removed = removed || r
	}
	return b.String(), removed
}

func splitSquashTrailingPunct(raw string) (core, tail string) {
	end := len(raw)
	for end > 0 {
		switch raw[end-1] {
		case '.', ',', ';', '!', '?', ':':
			end--
		default:
			return raw[:end], raw[end:]
		}
	}
	return "", raw
}

func cleanupAfterStrip(line string) string {
	indent := leadingPrefix(line)
	rest := line[len(indent):]
	cleanOutside := func(s string) string {
		s = squashEmptyParensRe.ReplaceAllString(s, "")
		s = squashMultiSpaceRe.ReplaceAllString(s, " ")
		return squashSpaceBeforeRe.ReplaceAllString(s, "$1")
	}
	spans := findBacktickSpans(rest)
	if len(spans) == 0 {
		rest = cleanOutside(rest)
	} else {
		var b strings.Builder
		b.Grow(len(rest))
		pos := 0
		for _, sp := range spans {
			if sp.openStart > pos {
				b.WriteString(cleanOutside(rest[pos:sp.openStart]))
			}
			b.WriteString(rest[sp.openStart:sp.closeEnd])
			pos = sp.closeEnd
		}
		if pos < len(rest) {
			b.WriteString(cleanOutside(rest[pos:]))
		}
		rest = b.String()
	}
	rest = strings.TrimRight(rest, " \t")
	if strings.TrimSpace(rest) == "" {
		return ""
	}
	return indent + strings.TrimLeft(rest, " ")
}

func leadingPrefix(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func leadingIndent(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			n++
		case '\t':
			n += 4 - (n % 4)
		default:
			return n
		}
	}
	return n
}

func hasLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func squashHeadingLevel(line string) int {
	trimmed := strings.TrimLeft(line, " \t")
	n := 0
	for n < len(trimmed) && n < 6 && trimmed[n] == '#' {
		n++
	}
	if n == 0 || n >= len(trimmed) || (trimmed[n] != ' ' && trimmed[n] != '\t') {
		return 0
	}
	return n
}

func stripSquashLeadingDecor(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return true
		}
		return (r >= 0xFE00 && r <= 0xFE0F) || r == 0x200D || (r >= 0x1F3FB && r <= 0x1F3FF)
	})
}

func isSquashTrailerLine(line string) bool {
	low := strings.ToLower(stripSquashLeadingDecor(line))
	for _, p := range squashTrailerPrefixes {
		if !strings.HasPrefix(low, p) {
			continue
		}
		rest := low[len(p):]
		if rest == "" {
			return true
		}
		if p == "generated with" {
			if rest[0] == ' ' || rest[0] == '\t' {
				return true
			}
			continue
		}
		if rest[0] == ' ' || rest[0] == '\t' || rest[0] == '*' || rest[0] == '_' {
			return true
		}
	}
	return false
}

func openingSquashFence(line string) (byte, int) {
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
	if ch == '`' && strings.IndexByte(trimmed[n:], '`') >= 0 {
		return 0, 0
	}
	return ch, n
}

func isClosingSquashFence(line string, ch byte, minLen int) bool {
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

func unclosedSquashFence(s string) (byte, int) {
	var (
		fenceChar byte
		fenceLen  int
	)
	for _, line := range strings.Split(s, "\n") {
		if fenceChar != 0 {
			if isClosingSquashFence(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n := openingSquashFence(line); n > 0 {
			fenceChar, fenceLen = ch, n
		}
	}
	return fenceChar, fenceLen
}

func cutSquashBody(body string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(body) <= maxRunes {
		return body
	}
	const dots = "..."
	if maxRunes <= len(dots) {
		return cutRunes(body, maxRunes)
	}
	runes := []rune(body)
	budget := maxRunes - len(dots)
	window := string(runes[:budget])
	var (
		cut        string
		lineBroken bool
	)
	if idx := strings.LastIndex(window, "\n\n"); idx > len(window)/3 {
		cut = strings.TrimRight(window[:idx], " \t\n")
		lineBroken = true
	} else if idx := strings.LastIndexByte(window, '\n'); idx > len(window)/2 {
		cut = strings.TrimRight(window[:idx], " \t\n")
		lineBroken = true
	} else if idx := strings.LastIndexFunc(window, unicode.IsSpace); idx > 0 {
		cut = strings.TrimRight(window[:idx], " \t\n")
	} else {
		cut = strings.TrimRight(window, " \t\n")
	}
	if cut == "" {
		cut = string(runes[:budget])
	}
	suffix := dots
	if lineBroken && utf8.RuneCountInString(cut)+2+len(dots) <= maxRunes {
		suffix = "\n\n" + dots
	}
	if ch, n := unclosedSquashFence(cut); ch != 0 {
		closer := "\n" + strings.Repeat(string(ch), n)
		fenceSuffix := "\n\n" + dots
		if utf8.RuneCountInString(cut)+utf8.RuneCountInString(closer)+utf8.RuneCountInString(fenceSuffix) > maxRunes {
			fenceSuffix = "\n" + dots
		}
		target := max(maxRunes-utf8.RuneCountInString(closer)-utf8.RuneCountInString(fenceSuffix), 0)
		cutRunesSlice := []rune(cut)
		if len(cutRunesSlice) > target {
			cut = strings.TrimRight(string(cutRunesSlice[:target]), " \t\n")
		}
		out := cut + closer + fenceSuffix
		if utf8.RuneCountInString(out) > maxRunes {
			return cutRunes(cut, maxRunes)
		}
		return out
	}
	return cut + suffix
}
