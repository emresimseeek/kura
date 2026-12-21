package main

import (
	"embed"
	"fmt"
	"strconv"
	"strings"
)

// The made-up company lives in content/. See parseProject and parsePages for
// the two formats.
//
//go:embed content
var contentFS embed.FS

// smallIssues is how many issues of each project -small keeps. The first ones
// in each file cover epics, subtasks, links and every sprint.
const smallIssues = 12

type person struct{ ref, name, email, role string }

// cast[0] is the first account; -admin-name and -admin-email replace it.
var cast = []person{
	{"nv", "Nerissa Vell", "nerissa.vell@example.com", "owner"},
	{"iq", "Idris Quennell", "idris.quennell@example.com", "admin"},
	{"sa", "Selin Arvas", "selin.arvas@example.com", "member"},
	{"dk", "Deniz Korual", "deniz.korual@example.com", "member"},
	{"mo", "Mara Ostrin", "mara.ostrin@example.com", "member"},
	{"ph", "Pim Haverly", "pim.haverly@example.com", "member"},
}

const (
	agentRef  = "ag"
	agentName = "Build Helper"
)

var labels = []struct{ name, color string }{
	{"checkout", "teal"}, {"design", "pink"}, {"performance", "orange"}, {"accessibility", "purple"},
	{"security", "red"}, {"customer report", "amber"}, {"tech debt", "gray"}, {"docs", "blue"},
	{"release", "green"}, {"payments", "indigo"},
}

type content struct {
	projects []*project
	wiki     []page // the workspace wiki
}

func (c *content) project(key string) *project {
	for _, p := range c.projects {
		if p.key == key {
			return p
		}
	}
	return nil
}

type project struct {
	key, name, description string
	sprints                []sprint
	releases               []release
	fields                 []field
	filters                []filter
	issues                 []*issue
	wiki                   []page
	standards              bool // checked in this project
}

type sprint struct {
	state, name, goal string
	start, end        int // days from today
}

type release struct {
	name, notes string
	day         int
	released    bool
}

type field struct {
	name, kind string
	options    []string
}

type filter struct {
	name   string
	shared bool
	query  map[string]string
}

type issue struct {
	ref, kind, status, priority, assignee string
	title, description, parent            string
	estimate                              float64
	due                                   *int // days from today
	sprint                                int  // 1-based; 0 is none
	release                               string
	labels, blocks, relates               []string
	fields                                map[string]string
	comments                              []comment
	times                                 []timeEntry
}

type comment struct{ who, body string }

type timeEntry struct {
	who, note string
	hours     float64
	daysAgo   int
}

type page struct {
	depth       int
	title, body string
	draft       bool
}

func loadContent(small bool) (*content, error) {
	read := func(name string) (string, error) {
		b, err := contentFS.ReadFile("content/" + name)
		return strings.ReplaceAll(string(b), "\r\n", "\n"), err
	}
	c := &content{}
	text, err := read("workspace.wiki.md")
	if err != nil {
		return nil, err
	}
	if c.wiki, err = parsePages(text); err != nil {
		return nil, fmt.Errorf("workspace.wiki.md: %w", err)
	}
	for _, name := range []string{"app", "shop", "platform"} {
		if text, err = read(name + ".txt"); err != nil {
			return nil, err
		}
		p, err := parseProject(text)
		if err != nil {
			return nil, fmt.Errorf("%s.txt: %w", name, err)
		}
		if text, err = read(name + ".wiki.md"); err != nil {
			return nil, err
		}
		if p.wiki, err = parsePages(text); err != nil {
			return nil, fmt.Errorf("%s.wiki.md: %w", name, err)
		}
		if small && len(p.issues) > smallIssues {
			p.issues = p.issues[:smallIssues]
		}
		c.projects = append(c.projects, p)
	}
	if small {
		c.wiki = c.wiki[:min(len(c.wiki), 3)]
		for _, p := range c.projects {
			p.wiki = p.wiki[:min(len(p.wiki), 3)]
		}
	}
	return c, nil
}

// parseProject reads a project file. Header lines:
//
//	project KEY | name | description
//	sprint closed|active|planned | start | end | name | goal
//	release released|planned | day | name | notes
//	field type | name | option, option
//	filter shared|private | name | key=value&key=value
//	standards on
//
// Then one block per issue:
//
//	@ ref type status priority assignee estimate due [key=value ...]
//	# Title
//	description lines
//	> who: comment
//	~ who hours daysAgo note
//
// Days are counted from today and "-" means empty. The keys are labels,
// parent, sprint, release, blocks, relates and f.<Field>; "_" stands for a
// space in values.
func parseProject(text string) (*project, error) {
	p := &project{}
	var cur *issue
	var desc []string
	flush := func() {
		if cur != nil {
			cur.description = strings.TrimSpace(strings.Join(desc, "\n"))
		}
		desc = nil
	}
	for n, line := range strings.Split(text, "\n") {
		fail := func(msg string) (*project, error) { return nil, fmt.Errorf("line %d: %s: %q", n+1, msg, line) }
		switch {
		case strings.HasPrefix(line, "@ "):
			flush()
			i, err := parseIssueLine(line[2:])
			if err != nil {
				return fail(err.Error())
			}
			cur = i
			p.issues = append(p.issues, i)
		case cur == nil:
			if strings.TrimSpace(line) == "" {
				continue
			}
			word, rest, _ := strings.Cut(line, " ")
			parts := strings.Split(rest, "|")
			for i := range parts {
				parts[i] = strings.TrimSpace(parts[i])
			}
			want := map[string]int{"project": 3, "sprint": 5, "release": 4, "field": 3, "filter": 3, "standards": 1}[word]
			if want == 0 || len(parts) != want {
				return fail("bad header line")
			}
			switch word {
			case "project":
				p.key, p.name, p.description = parts[0], parts[1], parts[2]
			case "sprint":
				start, err1 := strconv.Atoi(parts[1])
				end, err2 := strconv.Atoi(parts[2])
				if err1 != nil || err2 != nil {
					return fail("bad day")
				}
				p.sprints = append(p.sprints, sprint{state: parts[0], start: start, end: end, name: parts[3], goal: parts[4]})
			case "release":
				day, err := strconv.Atoi(parts[1])
				if err != nil {
					return fail("bad day")
				}
				p.releases = append(p.releases, release{released: parts[0] == "released", day: day, name: parts[2], notes: parts[3]})
			case "field":
				f := field{kind: parts[0], name: parts[1]}
				if parts[2] != "" {
					for _, o := range strings.Split(parts[2], ",") {
						f.options = append(f.options, strings.TrimSpace(o))
					}
				}
				p.fields = append(p.fields, f)
			case "standards":
				p.standards = parts[0] == "on"
			case "filter":
				f := filter{shared: parts[0] == "shared", name: parts[1], query: map[string]string{}}
				for _, kv := range strings.Split(parts[2], "&") {
					k, v, ok := strings.Cut(kv, "=")
					if !ok {
						return fail("bad filter")
					}
					f.query[k] = v
				}
				p.filters = append(p.filters, f)
			}
		case strings.HasPrefix(line, "# ") && cur.title == "":
			cur.title = strings.TrimSpace(line[2:])
		case strings.HasPrefix(line, "> "):
			who, body, ok := strings.Cut(line[2:], ": ")
			if !ok {
				return fail("bad comment")
			}
			cur.comments = append(cur.comments, comment{who, body})
		case strings.HasPrefix(line, "~ "):
			f := strings.SplitN(line[2:], " ", 4)
			if len(f) != 4 {
				return fail("bad time entry")
			}
			hours, err1 := strconv.ParseFloat(f[1], 64)
			days, err2 := strconv.Atoi(f[2])
			if err1 != nil || err2 != nil || hours <= 0 || days < 1 {
				return fail("bad time entry")
			}
			cur.times = append(cur.times, timeEntry{who: f[0], hours: hours, daysAgo: days, note: f[3]})
		default:
			desc = append(desc, line)
		}
	}
	flush()
	return p, nil
}

func parseIssueLine(line string) (*issue, error) {
	f := strings.Fields(line)
	if len(f) < 7 {
		return nil, fmt.Errorf("want at least 7 columns")
	}
	dash := func(s string) string {
		if s == "-" {
			return ""
		}
		return s
	}
	i := &issue{ref: f[0], kind: f[1], status: f[2], priority: f[3], assignee: dash(f[4]), fields: map[string]string{}}
	var err error
	if f[5] != "-" {
		if i.estimate, err = strconv.ParseFloat(f[5], 64); err != nil {
			return nil, fmt.Errorf("bad estimate")
		}
	}
	if f[6] != "-" {
		d, err := strconv.Atoi(f[6])
		if err != nil {
			return nil, fmt.Errorf("bad due day")
		}
		i.due = &d
	}
	list := func(v string) []string {
		out := strings.Split(v, ",")
		for k := range out {
			out[k] = strings.ReplaceAll(out[k], "_", " ")
		}
		return out
	}
	for _, kv := range f[7:] {
		k, v, ok := strings.Cut(kv, "=")
		switch {
		case !ok:
			return nil, fmt.Errorf("bad column %q", kv)
		case k == "labels":
			i.labels = list(v)
		case k == "blocks":
			i.blocks = strings.Split(v, ",")
		case k == "relates":
			i.relates = strings.Split(v, ",")
		case k == "parent":
			i.parent = v
		case k == "release":
			i.release = strings.ReplaceAll(v, "_", " ")
		case k == "sprint":
			if i.sprint, err = strconv.Atoi(v); err != nil {
				return nil, fmt.Errorf("bad sprint")
			}
		case strings.HasPrefix(k, "f."):
			i.fields[strings.ReplaceAll(k[2:], "_", " ")] = strings.ReplaceAll(v, "_", " ")
		default:
			return nil, fmt.Errorf("unknown column %q", k)
		}
	}
	return i, nil
}

// parsePages reads wiki pages. Each starts with "=== depth Title", with
// " (draft)" after the title for a draft; the rest is the Markdown body.
func parsePages(text string) ([]page, error) {
	var out []page
	var body []string
	flush := func() {
		if len(out) > 0 {
			out[len(out)-1].body = strings.TrimSpace(strings.Join(body, "\n"))
		}
		body = nil
	}
	for n, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, "=== ")
		if !ok {
			body = append(body, line)
			continue
		}
		flush()
		d, title, _ := strings.Cut(rest, " ")
		depth, err := strconv.Atoi(d)
		if err != nil || title == "" || depth < 0 || (len(out) == 0 && depth != 0) || (len(out) > 0 && depth > out[len(out)-1].depth+1) {
			return nil, fmt.Errorf("line %d: bad page heading: %q", n+1, line)
		}
		title, draft := strings.CutSuffix(title, " (draft)")
		out = append(out, page{depth: depth, title: title, draft: draft})
	}
	flush()
	return out, nil
}
