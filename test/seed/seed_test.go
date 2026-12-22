package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

const testPassword = "made-up-password-1"

func opts(t *testing.T, url string, args ...string) options {
	t.Helper()
	o, err := parseOptions(append([]string{"-url", url}, args...), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	o.password = testPassword
	return o
}

func seed(t *testing.T, o options) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String()
}

func TestContent(t *testing.T) {
	data, err := loadContent(false)
	if err != nil {
		t.Fatal(err)
	}
	who := map[string]bool{agentRef: true}
	for _, p := range cast {
		who[p.ref] = true
	}
	known := map[string]bool{}
	for _, l := range labels {
		known[l.name] = true
	}
	statuses, priorities := map[string]bool{}, map[string]bool{}
	for _, p := range data.projects {
		if len(p.issues) != 40 {
			t.Errorf("%s has %d issues, want 40", p.key, len(p.issues))
		}
		seen := map[string]*issue{}
		for _, i := range p.issues {
			id := p.key + "/" + i.ref
			if seen[i.ref] != nil {
				t.Error(id, "is used twice")
			}
			if i.title == "" || !utf8.ValidString(i.title+i.description) {
				t.Error(id, "has no title or bad text")
			}
			if statusNames[i.status].name == "" || typeNames[i.kind].name == "" {
				t.Error(id, "has an unknown status or type")
			}
			statuses[i.status], priorities[i.priority] = true, true
			if i.assignee != "" && !who[i.assignee] {
				t.Error(id, "has an unknown assignee")
			}
			if i.parent != "" && seen[i.parent] == nil {
				t.Error(id, "comes before its parent", i.parent)
			}
			if i.sprint < 0 || i.sprint > len(p.sprints) {
				t.Error(id, "names a missing sprint")
			}
			if i.release != "" && !slices.ContainsFunc(p.releases, func(r release) bool { return r.name == i.release }) {
				t.Error(id, "names a missing release")
			}
			for _, l := range i.labels {
				if !known[l] {
					t.Error(id, "has an unknown label", l)
				}
			}
			for name := range i.fields {
				if !slices.ContainsFunc(p.fields, func(f field) bool { return f.name == name }) {
					t.Error(id, "sets an unknown field", name)
				}
			}
			for _, c := range i.comments {
				if !who[c.who] {
					t.Error(id, "has a comment by", c.who)
				}
			}
			for _, e := range i.times {
				if !who[e.who] {
					t.Error(id, "has time by", e.who)
				}
			}
			seen[i.ref] = i
		}
		for _, i := range p.issues {
			for _, ref := range append(slices.Clone(i.blocks), i.relates...) {
				if seen[ref] == nil {
					t.Error(p.key, i.ref, "links to a missing issue", ref)
				}
			}
		}
	}
	if len(statuses) != 5 || len(priorities) != 5 {
		t.Error("not every status and priority is used:", statuses, priorities)
	}
}

func TestSeedEmptyServer(t *testing.T) {
	f, srv := newFake(t)
	out := seed(t, opts(t, srv.URL))
	if strings.Contains(out, testPassword) {
		t.Error("the given password was printed")
	}
	if len(f.issues) != 120 || len(f.users) != 6 || len(f.projects) != 3 {
		t.Errorf("got %d issues, %d people, %d projects", len(f.issues), len(f.users), len(f.projects))
	}
	states := map[string]int{}
	for _, s := range f.sprints {
		states[s.state]++
	}
	if states["closed"] != 2 || states["active"] != 1 || states["planned"] != 1 {
		t.Error("sprints:", states)
	}
	// Open work of the closed sprints moved on, so what is left in them is done.
	open := 0
	for _, i := range f.issues {
		if i.sprint != "" && !f.isDone(i) {
			if f.sprints[i.sprint].state == "closed" {
				t.Error(i.key, "is still open in a closed sprint")
			}
			open++
		}
	}
	if open == 0 || f.comments == 0 || f.times == 0 || f.links == 0 || f.pageCount < 15 {
		t.Errorf("open %d, comments %d, times %d, links %d, pages %d", open, f.comments, f.times, f.links, f.pageCount)
	}
	for _, text := range f.texts {
		if strings.Contains(text, "{{") || strings.Contains(text, "an earlier issue") {
			t.Error("unresolved mention:", text)
		}
	}
	on := 0
	for _, p := range f.projects {
		if p["standards"] == "on" {
			on++
		}
	}
	if on != 1 {
		t.Errorf("standards are on in %d projects, want 1", on)
	}
	for token, live := range f.keys {
		if live {
			t.Error("key still live:", token)
		}
	}
}

var day = regexp.MustCompile(`\d{4}-\d\d-\d\d`)

func TestSmallIsRepeatable(t *testing.T) {
	logs := func(seedValue string) []string {
		f, srv := newFake(t)
		seed(t, opts(t, srv.URL, "-small", "-seed", seedValue))
		if len(f.issues) != 3*smallIssues || len(f.sprints) != 4 {
			t.Errorf("got %d issues and %d sprints", len(f.issues), len(f.sprints))
		}
		// Dates are counted from today, and a day can end between two runs.
		for i, line := range f.issueLog {
			f.issueLog[i] = day.ReplaceAllString(line, "day")
		}
		return f.issueLog
	}
	a := logs("7")
	if !slices.Equal(a, logs("7")) {
		t.Error("the same seed gave different issues")
	}
	if slices.Equal(a, logs("8")) {
		t.Error("another seed gave the same issues")
	}
}

func TestSetUpServer(t *testing.T) {
	f, srv := newFake(t)
	f.setup = true
	o := opts(t, srv.URL, "-small")
	f.users[o.adminEmail], f.passwords[o.adminEmail], f.members[o.adminEmail] = f.id("user"), testPassword, true
	f.newWorkspace("Something else")

	bare := o
	bare.password = ""
	if err := run(context.Background(), bare, io.Discard); err == nil || !strings.Contains(err.Error(), passwordEnv) {
		t.Fatal("want a hint about the password variable, got", err)
	}
	seed(t, o)
	if len(f.workspaces) != 2 {
		t.Error("want a new workspace beside the existing one, got", len(f.workspaces))
	}
	if err := run(context.Background(), o, io.Discard); err == nil || !strings.Contains(err.Error(), "already has project") {
		t.Fatal("a second run should refuse, got", err)
	}
}

func TestGeneratedPasswordIsPrintedOnce(t *testing.T) {
	f, srv := newFake(t)
	o := opts(t, srv.URL, "-small")
	o.password = ""
	out := seed(t, o)
	password := f.passwords[o.adminEmail]
	if len(password) < 20 || strings.Count(out, password) != 1 {
		t.Errorf("password %q is not printed exactly once in:\n%s", password, out)
	}
}

func TestLoadIssues(t *testing.T) {
	f, srv := newFake(t)
	seed(t, opts(t, srv.URL, "-small", "-issues", "250", "-concurrency", "16"))
	if want := 3*smallIssues + 250; len(f.issues) != want {
		t.Errorf("got %d issues, want %d", len(f.issues), want)
	}
}

func TestFailureNamesTheRequest(t *testing.T) {
	f, srv := newFake(t)
	f.failOn = "POST /api/v1/setup"
	err := run(context.Background(), opts(t, srv.URL, "-small"), io.Discard)
	for _, part := range []string{"POST", "/api/v1/setup", "500", "boom"} {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("error %v does not mention %s", err, part)
		}
	}
}

func TestRetriesRateLimit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.do(context.Background(), "POST", "/x", nil, nil); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
}

func TestOptions(t *testing.T) {
	for _, args := range [][]string{{"-issues", "-1"}, {"-concurrency", "0"}, {"extra"}} {
		if _, err := parseOptions(args, io.Discard); err == nil {
			t.Error(args, "was accepted")
		}
	}
	o := opts(t, "http://127.0.0.1:1", "-issues", "1", "-load-project", "NOPE")
	if err := run(context.Background(), o, io.Discard); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Error("unknown load project:", err)
	}
}
