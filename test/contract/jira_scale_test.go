package contract

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
)

// TestJiraScale moves 10,000 issues with 33,000 comments from an invented Jira Cloud into a
// server and prints what that took, for a person to read. It takes long, so it runs only when
// asked: KURA_JIRA_SCALE=1 KURA_CONTRACT=sqlite go test -v -run TestJiraScale ./test/contract
// It does not run beside other tests, so that nothing else slows what it measures.
func TestJiraScale(t *testing.T) {
	if os.Getenv("KURA_JIRA_SCALE") == "" {
		t.Skip("set KURA_JIRA_SCALE to move 10,000 issues")
	}
	needServer(t)
	const issues, comments = 10_000, 33_000

	fake := jiratest.New(jira.KindCloud)
	jiraServer := httptest.NewServer(fake)
	t.Cleanup(jiraServer.Close)
	fake.SetBaseURL(jiraServer.URL)
	fillScale(t, fake, issues, comments)

	srv, err := startServer(map[string]string{"KURA_IMPORT_PRIVATE_HOSTS": strings.TrimPrefix(jiraServer.URL, "http://")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.stop)
	o := srv.client("owner")
	o.setup(t, "owner@example.com")
	ws := str(o.object(t, "POST", "/workspaces", obj{"name": "Large"}, "Workspace"), "id")
	conn := str(o.object(t, "POST", "/workspaces/"+ws+"/import-connections", obj{
		"kind": "jira_cloud", "address": jiraServer.URL, "account": fake.Email(), "token": fake.Token(),
	}, "ImportConnection"), "id")

	// done asks for the import until it has ended, and calls meanwhile between two questions.
	// Once a second is how often a person might look, so that asking is not itself the load.
	done := func(id string, meanwhile func(run obj)) {
		t.Helper()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			run := o.object(t, "GET", "/imports/"+id, nil, "ImportRun")
			switch str(run, "state") {
			case "done":
				return
			case "stopped", "failed":
				t.Fatalf("the import is %s %s\n%s", str(run, "state"), str(run, "stop_reason"), srv.log.tail(30))
			}
			meanwhile(run)
			<-tick.C
		}
	}

	began := time.Now()
	id := str(o.object(t, "POST", "/import-connections/"+conn+"/check", obj{"source_key": "BIG"}, "ImportRun"), "id")
	done(id, func(obj) {})
	checkTime, checkRequests := time.Since(began), len(fake.Calls())

	var board, search scaleAnswers
	timed := func(path string, into *scaleAnswers) {
		t.Helper()
		asked := time.Now()
		o.send(t, "GET", path, nil).want(t, 200)
		into.longest = max(into.longest, time.Since(asked))
		into.asked++
	}
	began = time.Now()
	id = str(o.object(t, "POST", "/imports/"+id+"/start", obj{}, "ImportRun"), "id")
	done(id, func(run obj) {
		project := str(run, "project_id")
		if project == "" {
			return
		}
		// The board asks for as much as the web app does, and every issue has the word.
		timed("/workspaces/"+ws+"/issues?limit=5000&project_id="+project, &board)
		timed("/workspaces/"+ws+"/search?q=invented", &search)
	})
	importTime, importRequests := time.Since(began), len(fake.Calls())-checkRequests

	var report struct {
		Rows []struct {
			Kind     string `json:"kind"`
			Imported int64  `json:"imported_count"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(o.send(t, "GET", "/imports/"+id+"/report", nil).want(t, 200).body, &report); err != nil {
		t.Fatal(err)
	}
	imported := map[string]int64{}
	for _, row := range report.Rows {
		imported[row.Kind] = row.Imported
	}
	if imported["issues"] != issues || imported["comments"] != comments {
		t.Errorf("imported %d issues and %d comments, want %d and %d", imported["issues"], imported["comments"], issues, comments)
	}

	var database int64
	for _, name := range []string{"kura.db", "kura.db-wal", "kura.db-shm"} {
		if info, err := os.Stat(filepath.Join(srv.dir, "data", name)); err == nil {
			database += info.Size()
		}
	}
	t.Logf("machine: %s/%s, %d CPUs, %s, memory %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(),
		procLine("/proc/cpuinfo", "model name"), procLine("/proc/meminfo", "MemTotal"))
	t.Logf("data: %d issues, %d comments, database %s", issues, comments, os.Getenv("KURA_CONTRACT"))
	t.Logf("time: check %s, import %s", checkTime.Round(time.Second), importTime.Round(time.Second))
	t.Logf("requests to Jira: check %d, import %d", checkRequests, importRequests)
	t.Logf("highest memory of the server process: %s", procLine("/proc/"+strconv.Itoa(srv.cmd.Process.Pid)+"/status", "VmHWM"))
	t.Logf("size of the SQLite files: %.1f MiB", float64(database)/(1<<20))
	t.Logf("longest answer during the import: board %s of %d, search %s of %d",
		board.longest.Round(time.Millisecond), board.asked, search.longest.Round(time.Millisecond), search.asked)
}

// scaleAnswers is how often something was asked, and the longest time until it was answered.
type scaleAnswers struct {
	longest time.Duration
	asked   int
}

// fillScale makes one project with the issues and, spread over them, the comments.
func fillScale(t *testing.T, fake *jiratest.Fake, issues, comments int) {
	task := jira.IssueType{ID: "2", Name: "Task"}
	todo := jira.Status{ID: "s1", Name: "To Do", StatusCategory: jira.StatusCategory{Key: "new"}}
	author := &jira.User{AccountID: "u-mia", DisplayName: "Mia Jira", Active: true}
	text := func(words string) json.RawMessage {
		raw, err := json.Marshal(obj{"type": "doc", "version": 1, "content": []any{
			obj{"type": "paragraph", "content": []any{obj{"type": "text", "text": words}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	fake.AddProject(jira.Project{ID: "p-big", Key: "BIG", Name: "Large"})
	fake.SetIssueTypes("BIG", []jira.IssueType{task})
	fake.SetStatuses("BIG", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{todo}}})

	written := 0
	for n := 1; n <= issues; n++ {
		issue := jiratest.FakeIssue{ID: strconv.Itoa(100_000 + n), Key: "BIG-" + strconv.Itoa(n), Fields: map[string]any{
			"summary": fmt.Sprintf("Invented task %d", n), "issuetype": task, "status": todo,
			"description": text(fmt.Sprintf("What the invented task %d is about, in a sentence or two.", n)),
			"reporter":    author, "created": "2026-01-10T08:00:00.000+0000", "updated": "2026-01-11T08:00:00.000+0000",
		}}
		// Each issue gets its share of what is left, so that the sum comes out exactly.
		for range (comments - written) / (issues - n + 1) {
			written++
			issue.Comments = append(issue.Comments, jira.Comment{
				ID: "c" + strconv.Itoa(written), Author: author, Created: "2026-01-11T09:00:00.000+0000",
				Body: text(fmt.Sprintf("Comment %d: looked at it, the next step is agreed.", written)),
			})
		}
		issue.Changelogs = []jira.Changelog{{ID: "h" + strconv.Itoa(n), Author: author, Created: "2026-01-11T08:00:00.000+0000",
			Items: []jira.ChangeItem{{Field: "summary", FromString: "Draft", ToString: "Invented task"}}}}
		fake.AddIssue("BIG", issue)
	}
}

// procLine is the value of a line of a file below /proc, which only Linux has.
func procLine(path, name string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	for line := range strings.Lines(string(raw)) {
		if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == name {
			return strings.TrimSpace(value)
		}
	}
	return "unknown"
}
