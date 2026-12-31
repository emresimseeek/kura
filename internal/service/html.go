package service

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	pageKindMarkdown = "markdown"
	pageKindHTML     = "html"

	// maxHTMLBody is the largest allowed standalone HTML page in bytes (2 MiB).
	maxHTMLBody = 2 << 20
)

func htmlBody(value string) (string, error) {
	if len(value) > maxHTMLBody {
		return "", fail(http.StatusRequestEntityTooLarge, "too_large", "The HTML page is too large (max 2 MB)")
	}
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return "", invalid("The HTML file must be text in UTF-8")
	}
	return value, nil
}

// HTMLText returns the readable text of an HTML document with tags, comments,
// scripts, styles, noscript and template blocks removed.
func HTMLText(src string) string {
	var b strings.Builder
	b.Grow(min(len(src), 4096))

	inTag := false
	quote := byte(0)
	skipUntil := ""
	spacePending := false
	newlinePending := false

	emitSpace := func(newline bool) {
		if b.Len() == 0 {
			return
		}
		if newline {
			newlinePending = true
		} else {
			spacePending = true
		}
	}
	flushGap := func() {
		if newlinePending {
			b.WriteByte('\n')
		} else if spacePending {
			b.WriteByte(' ')
		}
		newlinePending, spacePending = false, false
	}

	appendText := func(raw string) {
		appendCleanText(&b, raw, flushGap, &spacePending)
	}
	i := 0
	for i < len(src) {
		if skipUntil != "" {
			end := findEndTag(src[i:], skipUntil)
			if end < 0 {
				break
			}
			i += end
			skipUntil = ""
			emitSpace(true)
			continue
		}
		if inTag {
			ch := src[i]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
				i++
				continue
			}
			if ch == '"' || ch == '\'' {
				quote = ch
				i++
				continue
			}
			if ch == '>' {
				inTag = false
			}
			i++
			continue
		}

		next := strings.IndexByte(src[i:], '<')
		if next < 0 {
			appendText(src[i:])
			break
		}
		if next > 0 {
			appendText(src[i : i+next])
		}
		i += next

		if strings.HasPrefix(src[i:], "<!--") {
			if closeIdx := strings.Index(src[i+4:], "-->"); closeIdx >= 0 {
				i += 4 + closeIdx + 3
			} else {
				break
			}
			continue
		}
		if i+1 >= len(src) {
			break
		}
		// Declarations such as <!doctype html> or processing instructions <?...?>.
		if src[i+1] == '!' || src[i+1] == '?' {
			inTag = true
			i += 2
			continue
		}
		closing := src[i+1] == '/'
		nameStart := i + 1
		if closing {
			nameStart++
		}
		nameEnd := nameStart
		for nameEnd < len(src) && isTagNameByte(src[nameEnd]) {
			nameEnd++
		}
		if nameEnd == nameStart {
			// Lone '<' that does not start a tag is kept as text.
			appendText("<")
			i++
			continue
		}
		tag := strings.ToLower(src[nameStart:nameEnd])
		if isBlockTag(tag) {
			emitSpace(tag != "td" && tag != "th")
		}
		if !closing && isSkippedTag(tag) {
			tagClose := skipTagStartEnd(src[nameEnd:])
			if tagClose < 0 {
				break
			}
			endPos := nameEnd + tagClose
			if !isSelfClosing(src[nameEnd:endPos]) {
				skipUntil = tag
			}
			i = endPos + 1
			continue
		}
		inTag = true
		i = nameEnd
	}
	return strings.TrimSpace(b.String())
}

func isTagNameByte(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == ':'
}

func isSkippedTag(tag string) bool {
	switch tag {
	case "script", "style", "noscript", "template":
		return true
	}
	return false
}

func isBlockTag(tag string) bool {
	switch tag {
	case "address", "article", "aside", "blockquote", "br", "caption", "dd", "details", "dialog",
		"div", "dl", "dt", "fieldset", "figcaption", "figure", "footer", "form", "h1", "h2", "h3",
		"h4", "h5", "h6", "header", "hr", "li", "main", "nav", "ol", "p", "pre", "section",
		"summary", "table", "tbody", "td", "tfoot", "th", "thead", "title", "tr", "ul":
		return true
	}
	return false
}

func isSelfClosing(attrs string) bool {
	trimmed := strings.TrimSpace(attrs)
	return strings.HasSuffix(trimmed, "/")
}

func skipTagStartEnd(rest string) int {
	quote := byte(0)
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '>' {
			return i
		}
	}
	return -1
}

// findEndTag finds the byte offset right after </tag...> (case-insensitive).
func findEndTag(s, tag string) int {
	offset := 0
	for offset < len(s) {
		idx := strings.IndexByte(s[offset:], '<')
		if idx < 0 {
			return -1
		}
		pos := offset + idx
		if pos+2+len(tag) <= len(s) && s[pos+1] == '/' && strings.EqualFold(s[pos+2:pos+2+len(tag)], tag) {
			after := pos + 2 + len(tag)
			if after < len(s) {
				next := s[after]
				if next == '>' {
					return after + 1
				}
				if next == ' ' || next == '\t' || next == '\n' || next == '\r' || next == '\f' || next == '/' {
					if closeIdx := strings.IndexByte(s[after:], '>'); closeIdx >= 0 {
						return after + closeIdx + 1
					}
					return -1
				}
			}
		}
		offset = pos + 1
	}
	return -1
}

func appendCleanText(b *strings.Builder, raw string, flushGap func(), spacePending *bool) {
	text := html.UnescapeString(raw)
	inSpace := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			inSpace = true
			continue
		}
		if inSpace && b.Len() > 0 {
			flushGap()
			if b.Len() > 0 {
				last := b.String()[b.Len()-1]
				if last != '\n' && last != ' ' {
					b.WriteByte(' ')
				}
			}
		} else if b.Len() > 0 {
			flushGap()
		}
		inSpace = false
		b.WriteRune(r)
	}
	if inSpace && b.Len() > 0 {
		*spacePending = true
	}
}

type htmlHeading struct {
	level        int
	text         string
	address      string
	start        int
	contentStart int
}

// htmlHeadingAddress builds the same GitHub-style slug as internal/refs for an
// already decoded HTML heading text, adding -1, -2, ... on duplicates.
func htmlHeadingAddress(used map[string]int, text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || unicode.In(r, unicode.L, unicode.M, unicode.Nd, unicode.Pc):
			b.WriteRune(unicode.ToLower(r))
		}
	}
	name := b.String()
	if strings.Trim(name, "-") == "" {
		name = "section"
	}
	out := name
	for {
		if _, taken := used[out]; !taken {
			break
		}
		used[name]++
		out = name + "-" + strconv.Itoa(used[name])
	}
	used[out] = 0
	return out
}

func htmlHeadings(src string) []htmlHeading {
	out := []htmlHeading{}
	used := map[string]int{}
	i := 0
	headingLevel := 0
	headingStart := 0
	var heading strings.Builder
	templateDepth := 0
	skipUntil := ""

	flushHeading := func(contentStart int) {
		if headingLevel == 0 {
			return
		}
		if text := strings.Join(strings.Fields(heading.String()), " "); text != "" {
			out = append(out, htmlHeading{
				level:        headingLevel,
				text:         text,
				address:      htmlHeadingAddress(used, text),
				start:        headingStart,
				contentStart: contentStart,
			})
		}
		headingLevel = 0
		headingStart = 0
		heading.Reset()
	}
	appendHeadingText := func(raw string) {
		if headingLevel == 0 {
			return
		}
		heading.WriteString(html.UnescapeString(raw))
	}

	for i < len(src) {
		if skipUntil != "" {
			end := findEndTag(src[i:], skipUntil)
			if end < 0 {
				break
			}
			i += end
			skipUntil = ""
			continue
		}
		next := strings.IndexByte(src[i:], '<')
		if next < 0 {
			if templateDepth == 0 {
				appendHeadingText(src[i:])
			}
			break
		}
		if next > 0 && templateDepth == 0 {
			appendHeadingText(src[i : i+next])
		}
		i += next
		if strings.HasPrefix(src[i:], "<!--") {
			if closeIdx := strings.Index(src[i+4:], "-->"); closeIdx >= 0 {
				i += 4 + closeIdx + 3
			} else {
				break
			}
			continue
		}
		if i+1 >= len(src) {
			break
		}
		if src[i+1] == '!' || src[i+1] == '?' {
			end := skipTagStartEnd(src[i+2:])
			if end < 0 {
				break
			}
			i += 2 + end + 1
			continue
		}
		tagStart := i
		closing := src[i+1] == '/'
		nameStart := i + 1
		if closing {
			nameStart++
		}
		nameEnd := nameStart
		for nameEnd < len(src) && isTagNameByte(src[nameEnd]) {
			nameEnd++
		}
		if nameEnd == nameStart {
			if templateDepth == 0 {
				appendHeadingText("<")
			}
			i++
			continue
		}
		tag := strings.ToLower(src[nameStart:nameEnd])
		tagClose := skipTagStartEnd(src[nameEnd:])
		if tagClose < 0 {
			break
		}
		selfClosing := isSelfClosing(src[nameEnd : nameEnd+tagClose])
		i = nameEnd + tagClose + 1

		if tag == "template" {
			if closing {
				if templateDepth > 0 {
					templateDepth--
				}
			} else if !selfClosing {
				templateDepth++
			}
			continue
		}
		if !closing && (isSkippedTag(tag) || tag == "textarea") {
			if !selfClosing {
				skipUntil = tag
			}
			continue
		}
		if templateDepth > 0 {
			continue
		}
		if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
			lvl := int(tag[1] - '0')
			if closing {
				if headingLevel == lvl {
					flushHeading(i)
				}
			} else if !selfClosing {
				flushHeading(tagStart)
				headingLevel = lvl
				headingStart = tagStart
			}
			continue
		}
		if headingLevel > 0 && isBlockTag(tag) {
			heading.WriteByte(' ')
		}
	}
	flushHeading(len(src))
	return out
}

// HTMLOutline returns the headings (h1 to h6) of an HTML document in the same
// "# Text" form as PageDetail.Outline. Headings inside comments, script, style,
// noscript, textarea and template blocks are skipped.
func HTMLOutline(src string) []string {
	headings := htmlHeadings(src)
	out := make([]string, len(headings))
	for i, h := range headings {
		out[i] = strings.Repeat("#", h.level) + " " + h.text
	}
	return out
}

func htmlHeadingLine(h htmlHeading) string {
	return shortName(strings.Repeat("#", h.level) + " " + h.text)
}

func htmlHeadingsOf(headings []htmlHeading) string {
	if len(headings) == 0 {
		return "The text has no sections"
	}
	seen := make(map[string]struct{}, min(len(headings), maxNamed))
	out := make([]string, 0, min(len(headings), maxNamed)+1)
	more := 0
	for _, h := range headings {
		name := htmlHeadingLine(h)
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		if len(out) < maxNamed {
			out = append(out, name)
		} else {
			more++
		}
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("%d more", more))
	}
	return "The headings are " + strings.Join(out, ", ")
}

// htmlParentsFor returns, for each strictly increasing index in targets, the
// nearest preceding heading index with a lower level, or -1 when there is none.
func htmlParentsFor(headings []htmlHeading, targets []int) []int {
	out := make([]int, len(targets))
	var stack [7]int
	for l := range stack {
		stack[l] = -1
	}
	next := 0
	for i, h := range headings {
		if next == len(targets) {
			break
		}
		if i == targets[next] {
			parent := -1
			for l := h.level - 1; l >= 1; l-- {
				if stack[l] >= 0 {
					parent = stack[l]
					break
				}
			}
			out[next] = parent
			next++
		}
		stack[h.level] = i
		for l := h.level + 1; l < len(stack); l++ {
			stack[l] = -1
		}
	}
	return out
}

func htmlHeadingUnique(headings []htmlHeading, level int, text string) bool {
	matches := 0
	for _, other := range headings {
		if other.level == level && other.text == text {
			matches++
			if matches > 1 {
				return false
			}
		}
	}
	return matches == 1
}

func readHTMLHeading(name string) (level int, text string) {
	name = strings.TrimSpace(name)
	n := 0
	for n < len(name) && n < 6 && name[n] == '#' {
		n++
	}
	if n > 0 && n < len(name) && (name[n] == ' ' || name[n] == '\t') {
		return n, strings.Join(strings.Fields(name[n+1:]), " ")
	}
	return 0, strings.Join(strings.Fields(name), " ")
}

func findHTMLSection(headings []htmlHeading, name string) (int, error) {
	level, text := readHTMLHeading(name)
	if text == "" {
		return 0, invalid("Give the heading of the section")
	}
	wantKey := typeKey(text)
	var same, alike []int
	for i, h := range headings {
		if level != 0 && h.level != level {
			continue
		}
		if h.text == text {
			same = append(same, i)
		} else if len(same) == 0 && typeKey(h.text) == wantKey {
			alike = append(alike, i)
		}
	}
	if len(same) == 0 {
		same = alike
	}
	address, marked := strings.CutPrefix(strings.TrimSpace(name), "#")
	if level == 0 && (marked || len(same) == 0) {
		if i := slices.IndexFunc(headings, func(h htmlHeading) bool { return h.address == address }); i >= 0 {
			return i, nil
		}
	}
	switch len(same) {
	case 0:
		return 0, invalid("No section has the heading " + shortName(name) + " (0 matches). " + htmlHeadingsOf(headings))
	case 1:
		return same[0], nil
	}
	shown := same[:min(len(same), maxNamed)]
	parents := htmlParentsFor(headings, shown)
	places := make([]string, len(shown), len(shown)+1)
	for n, i := range shown {
		h := headings[i]
		place := fmt.Sprintf("%s at offset %d", htmlHeadingLine(h), h.start)
		if p := parents[n]; p >= 0 {
			place += " under " + htmlHeadingLine(headings[p])
		}
		places[n] = place + " as #" + h.address
	}
	if more := len(same) - len(shown); more > 0 {
		places = append(places, fmt.Sprintf("%d more", more))
	}
	return 0, invalid(fmt.Sprintf("%d sections have the heading %s: %s. Name the one you mean by its address, such as #%s", len(same), shortName(name), strings.Join(places, ", "), headings[same[len(same)-1]].address))
}

func htmlSectionEnd(headings []htmlHeading, idx, total int) int {
	lvl := headings[idx].level
	for _, next := range headings[idx+1:] {
		if next.level <= lvl {
			return next.start
		}
	}
	return total
}

// HTMLSection returns the readable text below one heading of an HTML document,
// up to the next heading of the same or higher level. Duplicate headings are
// refused with each offset, parent heading and address (#slug, #slug-1).
func HTMLSection(src, heading string) (TextSection, error) {
	headings := htmlHeadings(src)
	i, err := findHTMLSection(headings, heading)
	if err != nil {
		return TextSection{}, err
	}
	h := headings[i]
	end := htmlSectionEnd(headings, i, len(src))
	name := strings.Repeat("#", h.level) + " " + h.text
	if !htmlHeadingUnique(headings, h.level, h.text) {
		// One of several with this text on the same level. What is read names it unambiguously.
		name = "#" + h.address
	}
	return TextSection{Heading: name, Text: HTMLText(src[h.contentStart:end])}, nil
}

// loadedTextFile is an uploaded text or HTML file read before a database transaction starts.
type loadedTextFile struct {
	id     string
	sha256 string
	body   string
}

// readTextFile checks read/write rights and loads an uploaded HTML or Markdown
// file outside a transaction so object storage reads never hold database locks.
func (s *Service) readTextFile(ctx context.Context, a Actor, workspaceID, pageID, issueID, fileID string, markdown bool) (loadedTextFile, error) {
	if a.UserID == "" {
		return loadedTextFile{}, errSignIn
	}
	q := s.DB.Q()
	var f File
	if err := q.Get(ctx, &f, `SELECT * FROM files WHERE id = ?`, fileID); err != nil {
		return loadedTextFile{}, orNotFound(err)
	}
	if err := checkTextFileSource(ctx, q, a, f, workspaceID, pageID, issueID); err != nil {
		return loadedTextFile{}, err
	}
	if err := checkTextFileKind(f, markdown); err != nil {
		return loadedTextFile{}, err
	}
	limit := maxHTMLBody
	tooLargeMsg := "The HTML page is too large (max 2 MB)"
	badUTF8Msg := "The HTML file must be text in UTF-8"
	if markdown {
		limit = maxBody
		tooLargeMsg = "The text file is too large (max 500,000 bytes)"
		badUTF8Msg = "The text file must be text in UTF-8"
	}
	if f.Size > int64(limit) {
		return loadedTextFile{}, fail(http.StatusRequestEntityTooLarge, "too_large", tooLargeMsg)
	}
	content, err := s.openStoredFile(ctx, f)
	if err != nil {
		return loadedTextFile{}, err
	}
	defer content.Close()
	raw, err := io.ReadAll(io.LimitReader(content, int64(limit)+1))
	if err != nil {
		return loadedTextFile{}, err
	}
	if len(raw) > limit {
		return loadedTextFile{}, fail(http.StatusRequestEntityTooLarge, "too_large", tooLargeMsg)
	}
	if !utf8.Valid(raw) || slices.Contains(raw, 0) {
		return loadedTextFile{}, invalid(badUTF8Msg)
	}
	if markdown {
		raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	}
	return loadedTextFile{id: f.ID, sha256: f.SHA256, body: string(raw)}, nil
}

// checkTextFileKind checks the filename extension for Markdown file_id imports.
func checkTextFileKind(f File, markdown bool) error {
	if !markdown {
		return nil
	}
	switch strings.ToLower(path.Ext(f.Name)) {
	case ".md", ".markdown", ".txt":
		return nil
	}
	return invalid("file_id must refer to a .md, .markdown or .txt file")
}

// checkTextFileSource ensures fileID is either a waiting upload of the caller
// in the same workspace or a file attached to the exact page or issue being updated.
func checkTextFileSource(ctx context.Context, q *store.Q, a Actor, f File, workspaceID, pageID, issueID string) error {
	if f.TemplateID != nil || f.StandardID != nil || f.WorkspaceID == nil || *f.WorkspaceID != workspaceID {
		return errNotFound
	}
	if f.PageID == nil && f.IssueID == nil {
		own, err := a.owns(ctx, q, f.UploadedBy)
		if err != nil {
			return err
		}
		if !own {
			return errNotFound
		}
		if !a.allows(ScopeWrite) {
			return errForbidden
		}
		return nil
	}
	if f.PageID != nil {
		if f.IssueID != nil || pageID == "" || *f.PageID != pageID {
			return errNotFound
		}
		return nil
	}
	if issueID == "" || *f.IssueID != issueID {
		return errNotFound
	}
	return nil
}

// consumeTextFile re-checks the uploaded file inside the write transaction
// and deletes the staging file row so it does not stay listed as an attachment.
// A file that is attached already stays for a key that may not delete.
func consumeTextFile(ctx context.Context, q *store.Q, a Actor, workspaceID, pageID, issueID string, loaded loadedTextFile, markdown bool) (detached bool, err error) {
	if err := q.Lock(ctx, "files", loaded.id); err != nil {
		return false, err
	}
	var f File
	if err := q.Get(ctx, &f, `SELECT * FROM files WHERE id = ?`, loaded.id); err != nil {
		return false, orNotFound(err)
	}
	if f.SHA256 != loaded.sha256 {
		return false, errStale
	}
	if err := checkTextFileSource(ctx, q, a, f, workspaceID, pageID, issueID); err != nil {
		return false, err
	}
	if err := checkTextFileKind(f, markdown); err != nil {
		return false, err
	}
	if (f.PageID != nil || f.IssueID != nil) && a.mayDelete() != nil {
		return false, nil
	}
	return f.PageID != nil || f.IssueID != nil, q.Exec(ctx, `DELETE FROM files WHERE id = ?`, f.ID)
}

// HTMLPage returns the raw HTML document of an HTML page after checking the
// same read rights as Page. Markdown pages answer 404.
func (s *Service) HTMLPage(ctx context.Context, a Actor, id string) (string, error) {
	p, _, err := s.page(ctx, s.DB.Q(), a, id, canRead)
	if err != nil {
		return "", err
	}
	if p.Kind != pageKindHTML {
		return "", errNotFound
	}
	return p.Body, nil
}
