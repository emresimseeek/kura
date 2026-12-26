package service

import (
	"context"
	"html"
	"io"
	"net/http"
	"slices"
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

// loadedHTML is an uploaded HTML file read before a database transaction starts.
type loadedHTML struct {
	id     string
	sha256 string
	body   string
	pageID *string
}

// readHTMLFile checks read/write rights and loads an uploaded HTML file outside
// a transaction so object storage reads never hold database locks.
func (s *Service) readHTMLFile(ctx context.Context, a Actor, workspaceID, pageID, fileID string) (loadedHTML, error) {
	if a.UserID == "" {
		return loadedHTML{}, errSignIn
	}
	q := s.DB.Q()
	var f File
	if err := q.Get(ctx, &f, `SELECT * FROM files WHERE id = ?`, fileID); err != nil {
		return loadedHTML{}, orNotFound(err)
	}
	if err := checkHTMLFileSource(ctx, q, a, f, workspaceID, pageID); err != nil {
		return loadedHTML{}, err
	}
	if f.Size > maxHTMLBody {
		return loadedHTML{}, fail(http.StatusRequestEntityTooLarge, "too_large", "The HTML page is too large (max 2 MB)")
	}
	content, err := s.openStoredFile(ctx, f)
	if err != nil {
		return loadedHTML{}, err
	}
	defer content.Close()
	raw, err := io.ReadAll(io.LimitReader(content, maxHTMLBody+1))
	if err != nil {
		return loadedHTML{}, err
	}
	if len(raw) > maxHTMLBody {
		return loadedHTML{}, fail(http.StatusRequestEntityTooLarge, "too_large", "The HTML page is too large (max 2 MB)")
	}
	if !utf8.Valid(raw) || slices.Contains(raw, 0) {
		return loadedHTML{}, invalid("The HTML file must be text in UTF-8")
	}
	return loadedHTML{id: f.ID, sha256: f.SHA256, body: string(raw), pageID: f.PageID}, nil
}

// checkHTMLFileSource ensures fileID is either a waiting upload of the caller
// in the same workspace or a file attached to the exact HTML page being updated.
func checkHTMLFileSource(ctx context.Context, q *store.Q, a Actor, f File, workspaceID, pageID string) error {
	if f.IssueID != nil || f.TemplateID != nil || f.StandardID != nil || f.WorkspaceID == nil || *f.WorkspaceID != workspaceID {
		return errNotFound
	}
	if f.PageID == nil {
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
	if pageID == "" || *f.PageID != pageID {
		return errNotFound
	}
	return nil
}

// consumeHTMLFile re-checks the uploaded HTML file inside the write transaction
// and deletes the staging file row so it does not stay listed as an attachment.
func consumeHTMLFile(ctx context.Context, q *store.Q, a Actor, workspaceID, pageID string, loaded loadedHTML) error {
	if err := q.Lock(ctx, "files", loaded.id); err != nil {
		return err
	}
	var f File
	if err := q.Get(ctx, &f, `SELECT * FROM files WHERE id = ?`, loaded.id); err != nil {
		return orNotFound(err)
	}
	if f.SHA256 != loaded.sha256 {
		return errStale
	}
	if err := checkHTMLFileSource(ctx, q, a, f, workspaceID, pageID); err != nil {
		return err
	}
	return q.Exec(ctx, `DELETE FROM files WHERE id = ?`, f.ID)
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
