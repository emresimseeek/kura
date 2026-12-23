// Package contract tests the HTTP API of a running Kura server against
// docs/api.md: every endpoint as every kind of caller, the shape of every
// answer, and what the document promises about each area. An endpoint that is
// in the document but not in the table of this suite is a failure.
//
// Only that last check runs by default. With KURA_CONTRACT=sqlite the suite
// builds and starts Kura itself; KURA_CONTRACT=postgres does the same with
// databases it makes and drops on the server in KURA_TEST_POSTGRES_URL.
// KURA_CONTRACT_BINARY names a program to test instead of building one.
package contract

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// documentPath is relative to this folder, which is where go test runs.
const documentPath = "../../docs/api.md"

// document is what the suite reads out of docs/api.md.
type document struct {
	endpoints []docEndpoint
	shapes    map[string]*shape
	order     []string // shape names in the order of the document
}

// docEndpoint is one method and path. Path keeps the parameter names of the
// document and has no query string.
type docEndpoint struct {
	method, path string
	line         int
	answer       string // the raw answer cell, "" when the table has none
}

func (e docEndpoint) key() string { return e.method + " " + e.path }

func readDocument(path string) (*document, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseDocument(string(raw))
}

func parseDocument(text string) (*document, error) {
	doc := &document{shapes: map[string]*shape{}}
	lines := strings.Split(text, "\n")
	var header []string // cells of the current endpoint table
	inTable, inKinds := false, false
	kinds := &shape{kind: kindUnion}
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "```") {
			lang := strings.TrimLeft(line, "`")
			fence := line[:len(line)-len(lang)]
			start := i + 1
			// A longer fence holds an example with a fence of its own.
			for i++; i < len(lines) && !closesFence(strings.TrimSpace(lines[i]), fence); i++ {
			}
			if lang != "ts" {
				continue
			}
			names, shapes, err := parseShapes(strings.Join(lines[start:min(i, len(lines))], "\n"))
			if err != nil {
				return nil, fmt.Errorf("types starting at line %d: %w", start+1, err)
			}
			for _, name := range names {
				if doc.shapes[name] != nil {
					return nil, fmt.Errorf("type %s is defined twice", name)
				}
				doc.shapes[name] = shapes[name]
				doc.order = append(doc.order, name)
			}
			continue
		}
		if !strings.HasPrefix(line, "|") {
			inTable, inKinds, header = false, false, nil
			continue
		}
		cells := tableCells(line)
		if !inTable {
			inTable = true
			if strings.EqualFold(cells[0], "Method and path") {
				header = cells
			}
			inKinds = cells[0] == "Kind" && cells[1] == "Sent when"
			continue
		}
		if inKinds {
			for _, m := range codeSpan.FindAllStringSubmatch(cells[0], -1) {
				kinds.parts = append(kinds.parts, &shape{kind: kindLiteral, name: m[1]})
			}
		}
		if header == nil || strings.Trim(cells[0], "-: ") == "" {
			continue
		}
		found, err := rowEndpoints(cells)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		answer := ""
		if last := len(header) - 1; last < len(cells) && strings.HasSuffix(strings.ToLower(header[last]), "answer") {
			answer = cells[last]
			// In administration one cell has the body and the answer.
			if _, after, ok := strings.Cut(answer, "answers "); ok {
				answer = after
			}
		}
		for _, e := range found {
			e.line, e.answer = i+1, answer
			if !slices.ContainsFunc(doc.endpoints, func(o docEndpoint) bool { return o.key() == e.key() }) {
				doc.endpoints = append(doc.endpoints, e)
			}
		}
	}
	doc.shapes["WebhookKind"] = kinds
	doc.order = append(doc.order, "WebhookKind")
	return doc, nil
}

// closesFence tells whether a line ends the code that began with this fence.
func closesFence(line, fence string) bool {
	return strings.HasPrefix(line, fence) && strings.Trim(line, "`") == ""
}

// tableCells splits a Markdown table row. A pipe written as \| is text.
func tableCells(line string) []string {
	const pipe = "\x00"
	line = strings.ReplaceAll(line, `\|`, pipe)
	line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(strings.ReplaceAll(cells[i], pipe, "|"))
	}
	return cells
}

var endpointToken = regexp.MustCompile("\\b(GET|POST|PUT|PATCH|DELETE)\\b|`((?:/|\\.\\.\\.)[^`]*)`")

// rowEndpoints reads the first cell of a row. Methods apply to the paths after
// them until other methods follow. Several methods before the same number of
// paths are pairs: "GET, PATCH `/a`, `/a/{id}`" is GET /a and PATCH /a/{id}.
// A path starting with "..." exists for issues and for pages.
func rowEndpoints(cells []string) ([]docEndpoint, error) {
	type group struct{ methods, paths []string }
	var groups []group
	for _, m := range endpointToken.FindAllStringSubmatch(cells[0], -1) {
		if m[1] != "" {
			if len(groups) == 0 || len(groups[len(groups)-1].paths) > 0 {
				groups = append(groups, group{})
			}
			g := &groups[len(groups)-1]
			g.methods = append(g.methods, m[1])
			continue
		}
		if len(groups) == 0 {
			return nil, fmt.Errorf("path %s has no method", m[2])
		}
		path, _, _ := strings.Cut(m[2], "?")
		g := &groups[len(groups)-1]
		g.paths = append(g.paths, path)
	}
	if len(groups) == 0 {
		return nil, fmt.Errorf("no endpoint in %q", cells[0])
	}

	var out []docEndpoint
	add := func(method, path string) {
		if rest, ok := strings.CutPrefix(path, "..."); ok {
			out = append(out, docEndpoint{method: method, path: "/issues/{issue}" + rest},
				docEndpoint{method: method, path: "/pages/{id}" + rest})
			return
		}
		out = append(out, docEndpoint{method: method, path: path})
	}
	for _, g := range groups {
		if len(g.paths) == 0 {
			return nil, fmt.Errorf("%s has no path", strings.Join(g.methods, ", "))
		}
		if len(g.paths) > 1 && len(g.paths) == len(g.methods) {
			for i := range g.paths {
				add(g.methods[i], g.paths[i])
			}
			continue
		}
		for _, path := range g.paths {
			for _, method := range g.methods {
				add(method, path)
			}
		}
	}
	return out, nil
}

var codeSpan = regexp.MustCompile("`([^`]+)`")

// inlineAnswer returns the shape written directly into an answer cell, such as
// `{active, url?}`, or nil when the cell names a type or only talks about it.
func inlineAnswer(cell string) *shape {
	m := codeSpan.FindStringSubmatchIndex(cell)
	if m == nil || m[0] != 0 {
		return nil
	}
	s, err := parseShape(cell[m[2]:m[3]])
	if err != nil || (s.kind != kindObject && s.kind != kindArray) {
		return nil
	}
	return s
}
