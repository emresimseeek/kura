package service

import (
	"bytes"
	imgpkg "image"
	colorpkg "image/color"
	pngpkg "image/png"
	"strings"
	"testing"
)

func testPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := imgpkg.NewRGBA(imgpkg.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, colorpkg.RGBA{R: 50, G: 100, B: 150, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := pngpkg.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProjectBrowserSettingAndRunnerScreenshot(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := e.t.Context()
		f := e.runnerSetup("BrowserHost", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)

		// New project with builds on defaults agents_browser=true; off keeps it false.
		pOff := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("NoBuild"), Key: ptr("NBD")}))(t)
		if pOff.AgentsBrowser {
			t.Fatal("expected agents_browser=false when agents_build=false")
		}
		pOn := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{
			Name: ptr("WithBuild"), Key: ptr("WBD"), AgentsBuild: ptr(true),
		}))(t)
		if !pOn.AgentsBrowser {
			t.Fatal("expected agents_browser=true when agents_build=true")
		}
		// Copy keeps agents_browser.
		pCopy := must(e.CreateProjectFrom(ctx, e.owner, e.ws.ID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy"), Key: ptr("CPB")},
			CopyFrom:     pOn.ID,
		}))(t)
		if !pCopy.AgentsBrowser {
			t.Fatal("expected copy_from to preserve agents_browser")
		}

		// API key cannot change agents_browser.
		keyActor := Actor{UserID: e.owner.UserID, KeyID: "k1", Scopes: []string{ScopeRead, ScopeWrite}}
		if _, err := e.UpdateProject(ctx, keyActor, e.p.ID, ProjectInput{AgentsBrowser: ptr(false)}); err == nil {
			t.Fatal("expected API key refused for agents_browser")
		}

		// Turn agents_build on for e.p -> agents_browser defaults to true.
		d := must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsBuild: ptr(true)}))(t)
		if !d.AgentsBrowser {
			t.Fatal("expected agents_browser enabled when turning agents_build on")
		}

		// Poll without browser_ready -> prompt omits browser rule.
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)
		is1 := e.issue("Screen change", IssueInput{AssigneeID: &f.bot.UserID})
		pOut1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)
		if len(pOut1.Jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(pOut1.Jobs))
		}
		if strings.Contains(pOut1.Jobs[0].Prompt, "browser_show") {
			t.Fatalf("expected browser rule omitted when browser_ready=false: %q", pOut1.Jobs[0].Prompt)
		}

		// Now poll with browser_ready=true and upload a screenshot strictly to the job's issue.
		j1 := pOut1.Jobs[0]
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/arm64",
			Programs:     map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Running:      []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}},
			Free:         1,
			BuildReady:   true,
			BrowserReady: true,
		}))(t)

		// Fake image content rejected.
		if _, err := e.RunnerScreenshot(ctx, f.ra, j1.ID, j1.Attempt, "bad.png", "note", "127.0.0.1", strings.NewReader("<svg></svg>")); err == nil {
			t.Fatal("expected SVG rejected")
		}
		// Stale attempt rejected.
		pngBytes := testPNGBytes(t, 64, 48)
		if _, err := e.RunnerScreenshot(ctx, f.ra, j1.ID, j1.Attempt+1, "ok.png", "note", "127.0.0.1", bytes.NewReader(pngBytes)); err == nil {
			t.Fatal("expected stale attempt rejected")
		}
		// Valid screenshot attaches to is1 with a comment containing the agent text and markdown.
		res := must(e.RunnerScreenshot(ctx, f.ra, j1.ID, j1.Attempt, "wide.png", "Wide light view", "127.0.0.1", bytes.NewReader(pngBytes)))(t)
		if res.CommentID == "" || res.FileID == "" || !strings.Contains(res.Markdown, res.FileURL) {
			t.Fatalf("unexpected screenshot result: %+v", res)
		}
		comments := must(e.Comments(ctx, e.owner, is1.ID, ""))(t)
		if len(comments) != 1 || !strings.Contains(comments[0].Body, "Wide light view") || !strings.Contains(comments[0].Body, res.FileURL) {
			t.Fatalf("unexpected issue comments: %+v", comments)
		}

		// Prompt rule appears when agents_browser=true and runner browser_ready=true.
		is2 := e.issue("Second screen", IssueInput{AssigneeID: &f.bot.UserID})
		pOut2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/arm64",
			Programs:     map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Running:      []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}},
			Free:         1,
			BuildReady:   true,
			BrowserReady: true,
		}))(t)
		if len(pOut2.Jobs) != 1 || pOut2.Jobs[0].Issue.ID != is2.ID {
			t.Fatalf("expected job for is2, got %+v", pOut2.Jobs)
		}
		if !pOut2.Jobs[0].Project.Browser || !strings.Contains(pOut2.Jobs[0].Prompt, "browser_show") {
			t.Fatalf("expected browser enabled and rule in prompt: %+v", pOut2.Jobs[0].Project)
		}

		// Turning agents_browser off refuses further uploads for running jobs.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsBrowser: ptr(false)}))(t)
		if _, err := e.RunnerScreenshot(ctx, f.ra, j1.ID, j1.Attempt, "late.png", "Late", "127.0.0.1", bytes.NewReader(pngBytes)); err == nil {
			t.Fatal("expected screenshot refused when agents_browser=false")
		}
	})
}
