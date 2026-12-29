package service

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	runnerrepo "github.com/emresimseeek/kura/internal/runner/repo"
)

func TestBuildSquashCommitMessage(t *testing.T) {
	const board = "https://board.example.test"

	t.Run("normal body and title", func(t *testing.T) {
		title, msg := buildSquashCommitMessage(42, "fix(merge): keep description", "## What changes\n- Sends PR text.\n\n## Why\nAvoids commit lists.", board, "")
		if title != "fix(merge): keep description (#42)" {
			t.Fatalf("title = %q", title)
		}
		want := "## What changes\n- Sends PR text.\n\n## Why\nAvoids commit lists."
		if msg != want {
			t.Fatalf("msg = %q, want %q", msg, want)
		}
	})

	t.Run("title deduplicates suffix and strips control chars", func(t *testing.T) {
		title, _ := buildSquashCommitMessage(7, "  feat(a):\nclean\t\x00title (#7) (#7)  ", "", board, "")
		if title != "feat(a): clean title (#7)" {
			t.Fatalf("title = %q", title)
		}
		emptyTitle, _ := buildSquashCommitMessage(9, "   \n\t ", "", board, "")
		if emptyTitle != "Update changes (#9)" {
			t.Fatalf("empty title = %q", emptyTitle)
		}
	})

	t.Run("empty and stripped-only descriptions", func(t *testing.T) {
		_, msg := buildSquashCommitMessage(1, "chore: empty", "   \n\n  ", board, "")
		if msg != "" {
			t.Fatalf("expected empty msg, got %q", msg)
		}
		raw := "## Checklist\n- [x] Done\n\n## Screenshots\n![wide](https://img.example.test/a.png)\n\nIssue: [KEY-1](" + board + "/i/abc)\n\n---------\nCo-authored-by: Bot <bot@example.test>"
		_, msg = buildSquashCommitMessage(1, "chore: stripped", raw, board, "")
		if msg != "" {
			t.Fatalf("expected stripped-only msg to be empty, got %q", msg)
		}
	})

	t.Run("strips checklists continuations pictures and empty headings", func(t *testing.T) {
		raw := strings.Join([]string{
			"## Summary",
			"Kept summary line.",
			"- Regular bullet",
			"- [ ] Unchecked item",
			"  continued detail",
			"* [x] Checked star",
			"1. [X] Ordered checked",
			"  - [ ] Nested item",
			"",
			"## Screenshots",
			"![alt](https://img.example.test/1.png)",
			"[![linked](https://img.example.test/2.png)](https://example.test/full)",
			`<img width="800" alt="shot" src="https://img.example.test/3.png" />`,
			"<img",
			`  src="https://img.example.test/4.png"`,
			">",
			"<picture><source srcset=\"a.webp\"><img src=\"a.png\"></picture>",
			"- ![bullet-img](https://img.example.test/5.png)",
			"",
			"## Checks",
			"### Manual",
			"- [x] Checked in browser",
			"",
			"## Notes",
			"Before ![inline](https://img.example.test/6.png) after.",
			"```markdown",
			"- [ ] keep inside fence",
			"![keep](https://img.example.test/fence.png)",
			"```",
		}, "\n")
		_, msg := buildSquashCommitMessage(5, "fix: ui", raw, board, "")
		want := strings.Join([]string{
			"## Summary",
			"Kept summary line.",
			"- Regular bullet",
			"",
			"## Notes",
			"Before after.",
			"```markdown",
			"- [ ] keep inside fence",
			"![keep](https://img.example.test/fence.png)",
			"```",
		}, "\n")
		if msg != want {
			t.Fatalf("msg mismatch:\ngot:\n%s\n\nwant:\n%s", msg, want)
		}
	})

	t.Run("strips board links only", func(t *testing.T) {
		raw := strings.Join([]string{
			"Fixed timeout (" + board + "/i/01a2).",
			"Issue: [KEY-404](" + board + "/i/01a2)",
			"Talk: <http://board.example.test/projects/p1/talks/t1>",
			"- " + board + "/projects/p1",
			"See https://board.example.test.evil.test/i/1 and https://docs.example.test/guide.",
			"Also https://board.example.test:9443/i/1 stays.",
			"```text",
			"board=" + board + "/i/01a2",
			"s := `" + board + "/i/01a3`",
			"```",
		}, "\n")
		_, msg := buildSquashCommitMessage(8, "fix: links", raw, board, "")
		want := strings.Join([]string{
			"Fixed timeout.",
			"See https://board.example.test.evil.test/i/1 and https://docs.example.test/guide.",
			"Also https://board.example.test:9443/i/1 stays.",
			"```text",
			"board=",
			"s := ``",
			"```",
		}, "\n")
		if msg != want {
			t.Fatalf("msg mismatch:\ngot:\n%s\n\nwant:\n%s", msg, want)
		}
	})

	t.Run("strips board links inside inline code without stray backticks", func(t *testing.T) {
		raw := strings.Join([]string{
			"See `" + board + "/i/1` for details.",
			"See `" + board + "/i/1.` for details.",
			"See ``" + board + "/i/1`` for details.",
			"See `<" + board + "/i/1>` for details.",
			"See `[KEY-1](" + board + "/i/1)` for details.",
			"See [`KEY-1`](" + board + "/i/1) for details.",
			"See `foo` and ``bar`` and ```go test ./...``` and `" + board + "/i/1`.",
			"See `" + board + "/i/1` and `https://docs.example.test/guide`.",
			"Issue: `" + board + "/i/1`",
		}, "\n")
		_, msg := buildSquashCommitMessage(11, "fix: inline board links", raw, board, "")
		want := strings.Join([]string{
			"See for details.",
			"See. for details.",
			"See for details.",
			"See for details.",
			"See for details.",
			"See for details.",
			"See `foo` and ``bar`` and ```go test ./...``` and.",
			"See and `https://docs.example.test/guide`.",
		}, "\n")
		if msg != want {
			t.Fatalf("msg mismatch:\ngot:\n%s\n\nwant:\n%s", msg, want)
		}
	})

	t.Run("inline triple backticks do not open a code fence", func(t *testing.T) {
		raw := strings.Join([]string{
			"```go test ./...```",
			"- [x] Done item",
			"![shot](https://img.example.test/inline.png)",
			"Co-authored-by: Bot <bot@example.test>",
			"~~~`tilde`",
			"- [ ] keep inside tilde fence",
			"~~~",
		}, "\n")
		_, msg := buildSquashCommitMessage(14, "fix: inline fence", raw, board, "")
		want := strings.Join([]string{
			"```go test ./...```",
			"~~~`tilde`",
			"- [ ] keep inside tilde fence",
			"~~~",
		}, "\n")
		if msg != want {
			t.Fatalf("msg mismatch:\ngot:\n%s\n\nwant:\n%s", msg, want)
		}
		if ch, _ := unclosedSquashFence(msg); ch != 0 {
			t.Fatalf("expected no unclosed fence, got %q", ch)
		}
	})

	t.Run("board matcher respects custom port and path prefix", func(t *testing.T) {
		raw := strings.Join([]string{
			"Drop http://127.0.0.1:8080/kura/i/1.",
			"Keep http://127.0.0.1:9090/kura/i/1.",
			"Keep http://127.0.0.1:8080/other/i/1.",
		}, "\n")
		_, msg := buildSquashCommitMessage(3, "fix: port", raw, "http://127.0.0.1:8080/kura", "")
		want := "Drop.\nKeep http://127.0.0.1:9090/kura/i/1.\nKeep http://127.0.0.1:8080/other/i/1."
		if msg != want {
			t.Fatalf("msg mismatch:\ngot:\n%s\n\nwant:\n%s", msg, want)
		}
	})

	t.Run("strips trailers and keeps single program coauthor", func(t *testing.T) {
		coauthor := runnerrepo.ProgramCoauthor("claude code")
		if coauthor == "" {
			t.Fatal("expected claude code coauthor line")
		}
		raw := strings.Join([]string{
			"Removes `Co-authored-by:` lines from squash commits.",
			"Generated without external tools.",
			"<!-- hidden comment -->",
			"",
			"Section A",
			"",
			"---",
			"",
			"Section B",
			"",
			"---------",
			"Co-authored-by: Bot <bot@example.test>",
			coauthor,
			"> Signed-off-by: Alice <alice@example.test>",
			"**Made-by:** Tool",
			"Assisted-by: Helper",
			"Reviewed-by: Checker",
			"⚙️ Generated with [Tool](https://example.test)",
			"```text",
			"Co-authored-by: Example <example@example.test>",
			"```",
		}, "\n")
		_, msgOff := buildSquashCommitMessage(12, "fix: trailers", raw, board, "")
		wantOff := strings.Join([]string{
			"Removes `Co-authored-by:` lines from squash commits.",
			"Generated without external tools.",
			"",
			"Section A",
			"",
			"---",
			"",
			"Section B",
			"",
			"```text",
			"Co-authored-by: Example <example@example.test>",
			"```",
		}, "\n")
		if msgOff != wantOff {
			t.Fatalf("msgOff mismatch:\ngot:\n%s\n\nwant:\n%s", msgOff, wantOff)
		}

		_, msgOn := buildSquashCommitMessage(12, "fix: trailers", raw, board, coauthor)
		wantOn := wantOff + "\n\n" + coauthor
		if msgOn != wantOn {
			t.Fatalf("msgOn mismatch:\ngot:\n%s\n\nwant:\n%s", msgOn, wantOn)
		}
		if got := strings.Count(msgOn, coauthor); got != 1 {
			t.Fatalf("expected coauthor once, got %d in %q", got, msgOn)
		}
	})

	t.Run("truncates at whole UTF-8 runes and reserves coauthor", func(t *testing.T) {
		coauthor := runnerrepo.ProgramCoauthor("codex")
		if coauthor == "" {
			t.Fatal("expected codex coauthor line")
		}
		longTitle, longMsg := buildSquashCommitMessage(99, strings.Repeat("ş", 400), strings.Repeat("ğ", maxSquashMessageRunes+500), board, coauthor)
		if !utf8.ValidString(longTitle) || utf8.RuneCountInString(longTitle) > maxSquashTitleRunes || !strings.HasSuffix(longTitle, " (#99)") {
			t.Fatalf("unexpected truncated title: len=%d valid=%v suffix=%v", utf8.RuneCountInString(longTitle), utf8.ValidString(longTitle), strings.HasSuffix(longTitle, " (#99)"))
		}
		if !utf8.ValidString(longMsg) || utf8.RuneCountInString(longMsg) > maxSquashMessageRunes {
			t.Fatalf("unexpected truncated msg: runes=%d valid=%v", utf8.RuneCountInString(longMsg), utf8.ValidString(longMsg))
		}
		if !strings.HasSuffix(longMsg, "\n\n"+coauthor) {
			t.Fatalf("expected truncated msg to preserve coauthor trailer, got tail %q", longMsg[max(len(longMsg)-120, 0):])
		}

		fenced := "```go\n" + strings.Repeat("x := \"ç\"\n", 700) + "```"
		_, fencedOut := buildSquashCommitMessage(100, "feat: fence", fenced, board, "")
		if !utf8.ValidString(fencedOut) || utf8.RuneCountInString(fencedOut) > maxSquashMessageRunes {
			t.Fatalf("fenced output out of bounds: runes=%d valid=%v", utf8.RuneCountInString(fencedOut), utf8.ValidString(fencedOut))
		}
		if ch, _ := unclosedSquashFence(fencedOut); ch != 0 {
			t.Fatalf("expected truncated code fence to be closed, tail=%q", fencedOut[max(len(fencedOut)-60, 0):])
		}
	})
}

func TestMergeCommitMessageSentToGitHub(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
		}))(t)
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		mergePR := func(title, body, prog string, squash, merge, rebase bool, coauthor bool) githubtest.MergedCommit {
			t.Helper()
			repo.SetMergeMethods(squash, merge, rebase)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsCoauthor: ptr(coauthor)}))(t)
			e.issue(title, IssueInput{AssigneeID: &f.bot.UserID})
			rj := f.handoffOne("inst-1")
			e.sql(`UPDATE agent_jobs SET program = ? WHERE id = ?`, prog, rj.ID)
			e.sql(`UPDATE users SET program = ? WHERE id = ?`, prog, f.bot.UserID)
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: title, Body: body,
			}))(t)
			repo.EditPull(pr.Number, title, body, false)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			suite := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(suite, "test", "completed", "success", "")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			mc := repo.MergedCommit(pr.Number)
			if mc.Method == "" {
				t.Fatalf("expected PR #%d (%q) to be merged", pr.Number, title)
			}
			return mc
		}

		// Normal squash: strips checklists, pictures, board links, and trailers.
		rawNormal := strings.Join([]string{
			"## Changes",
			"Added the squash message builder.",
			"",
			"## Checklist",
			"- [x] Tests run",
			"",
			"![shot](https://img.example.test/screen.png)",
			"Issue: [KEY-1](" + e.Cfg.BaseURL + "/i/issue-1)",
			"---------",
			"Co-authored-by: Bot <bot@example.test>",
		}, "\n")
		mcNormal := mergePR("feat(merge): normal", rawNormal, "claude code", true, true, true, false)
		if mcNormal.Method != "squash" || !mcNormal.HasTitle || !mcNormal.HasMessage {
			t.Fatalf("unexpected normal squash metadata: %+v", mcNormal)
		}
		if !strings.HasPrefix(mcNormal.Title, "feat(merge): normal (#") || !strings.HasSuffix(mcNormal.Title, ")") {
			t.Fatalf("unexpected normal squash title: %q", mcNormal.Title)
		}
		wantNormal := "## Changes\nAdded the squash message builder."
		if mcNormal.Message != wantNormal {
			t.Fatalf("normal squash message = %q, want %q", mcNormal.Message, wantNormal)
		}

		// Empty description: commit_message is still explicitly sent as "".
		mcEmpty := mergePR("chore: empty", "", "codex", true, true, true, false)
		if mcEmpty.Method != "squash" || !mcEmpty.HasTitle || !mcEmpty.HasMessage || mcEmpty.Message != "" {
			t.Fatalf("empty squash must send commit_message=\"\", got %+v", mcEmpty)
		}

		// Too-long description: cut at whole UTF-8 runes.
		mcLong := mergePR("feat: long", strings.Repeat("ş", maxSquashMessageRunes+400), "antigravity", true, true, true, false)
		if !mcLong.HasMessage || !utf8.ValidString(mcLong.Message) || utf8.RuneCountInString(mcLong.Message) > maxSquashMessageRunes {
			t.Fatalf("long squash not safely truncated: runes=%d valid=%v", utf8.RuneCountInString(mcLong.Message), utf8.ValidString(mcLong.Message))
		}

		// Trailers with agents_coauthor on for Claude Code: foreign & duplicate removed, program line kept once.
		claudeCoauthor := runnerrepo.ProgramCoauthor("claude code")
		if claudeCoauthor == "" {
			t.Fatal("expected claude code coauthor line")
		}
		rawTrailers := "Body line.\n\nCo-authored-by: Evil <e@e>\n" + claudeCoauthor + "\nSigned-off-by: X <x@e>"
		mcCoauthorOn := mergePR("feat: coauthor on", rawTrailers, "claude code", true, true, true, true)
		wantCoauthor := "Body line.\n\n" + claudeCoauthor
		if mcCoauthorOn.Message != wantCoauthor {
			t.Fatalf("coauthor on message = %q, want %q", mcCoauthorOn.Message, wantCoauthor)
		}

		// agents_coauthor on for Antigravity (no documented trailer): no co-author line added.
		mcAntigravity := mergePR("feat: antigravity", rawTrailers, "antigravity", true, true, true, true)
		if mcAntigravity.Message != "Body line." {
			t.Fatalf("antigravity message = %q, want %q", mcAntigravity.Message, "Body line.")
		}

		// merge and rebase omit commit_title and commit_message.
		mcMerge := mergePR("feat: merge commit", rawNormal, "claude code", false, true, true, true)
		if mcMerge.Method != "merge" || mcMerge.HasTitle || mcMerge.HasMessage {
			t.Fatalf("merge must omit commit_title and commit_message, got %+v", mcMerge)
		}
		mcRebase := mergePR("feat: rebase commit", rawNormal, "claude code", false, false, true, true)
		if mcRebase.Method != "rebase" || mcRebase.HasTitle || mcRebase.HasMessage {
			t.Fatalf("rebase must omit commit_title and commit_message, got %+v", mcRebase)
		}
	})
}
