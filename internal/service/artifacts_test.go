package service

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
)

func buildArtifactZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRunnerArtifactsListDownloadAndSafety(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		// Public repository followed by the job's own project, plus a second repo in the same project,
		// a secret repo in another project, and an outside fork.
		mainRepo := fake.NewRepo("nova-works/app", false)
		toolsRepo := fake.NewRepo("nova-works/tools", false)
		otherRepo := fake.NewRepo("other-org/secret", false)
		forkRepo := fake.NewRepo("outsider/app", false)

		app := fake.NewApp("nova-works")
		instID := app.Install(mainRepo, toolsRepo, otherRepo)
		accID, mainRepoID, _ := e.connected(app, instID, mainRepo)
		e.connectRepoToProject(e.p.ID, accID, toolsRepo, e.clock().UnixMilli())
		otherProj := e.project("Other", "OTH")
		e.connectRepoToProject(otherProj.ID, accID, otherRepo, e.clock().UnixMilli())

		// Redirect downloads through /_artifacts/{id}?sig=fake-artifact-sig
		// (rejects forwarded Authorization or X-GitHub-Api-Version headers).
		mainRepo.SetArtifactRedirect(true)

		gzData := []byte{0x1f, 0x8b, 0x08, 0x00, 0xde, 0xad, 0xbe, 0xef, 0x00, 0x7f}
		zipBytes := buildArtifactZip(t, map[string][]byte{
			"internal/store/testdata/2.5.7.sqlite.jsonl.gz": gzData,
		})
		toolsZip := buildArtifactZip(t, map[string][]byte{"tool.bin": {0x01, 0x02, 0x03}})

		commitSHA := mainRepo.Commit("main", "alice", "Release 2.5.7")
		mainRepo.Tag("v2.5.7", commitSHA)
		toolsSHA := toolsRepo.Commit("main", "alice", "Tools v1")
		toolsRepo.Tag("tools-v1", toolsSHA)
		onlyForkSHA := mainRepo.Commit("main", "alice", "Only fork PR")
		mainRepo.Tag("v-fork-only", onlyForkSHA)

		// Allowed completed run (workflow_dispatch).
		goodSuite := mainRepo.AddCheckSuite(commitSHA, "completed", "success")
		goodRun := mainRepo.AddWorkflowRunFor(goodSuite, 10, "Release dump", "workflow_dispatch", "v2.5.7", commitSHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(goodRun, "workflow_dispatch", ".github/workflows/release-dump.yml", mainRepo.ID(), mainRepo.ID(), mainRepo.Name(), mainRepo.Name())
		mainRepo.AddArtifact(goodRun, "upgrade-data", zipBytes, false)
		mainRepo.AddArtifact(goodRun, "old-dump", zipBytes, true)

		// Artifact with mismatched workflow_run.head_repository_id on an otherwise allowed run.
		mainRepo.AddArtifactWith(githubtest.ArtifactInput{
			RunID:      goodRun,
			Name:       "spoofed-art",
			Zip:        zipBytes,
			HeadRepoID: forkRepo.ID(),
		})
		// Artifact without workflow_run metadata.
		mainRepo.AddArtifactWith(githubtest.ArtifactInput{
			RunID:           goodRun,
			Name:            "no-meta-art",
			Zip:             zipBytes,
			OmitWorkflowRun: true,
		})
		// Artifact whose download returns 410 Gone.
		mainRepo.AddArtifactWith(githubtest.ArtifactInput{
			RunID:          goodRun,
			Name:           "gone-410",
			Zip:            zipBytes,
			DownloadStatus: http.StatusGone,
		})
		// Artifact with mismatched digest.
		mainRepo.AddArtifactWith(githubtest.ArtifactInput{
			RunID:  goodRun,
			Name:   "bad-digest",
			Zip:    zipBytes,
			Digest: "sha256:" + strings.Repeat("f", 64),
		})
		// Artifact exceeding archive size limit.
		mainRepo.AddArtifactWith(githubtest.ArtifactInput{
			RunID:       goodRun,
			Name:        "huge-art",
			Zip:         zipBytes,
			SizeInBytes: MaxArtifactArchiveBytes + 1,
		})
		// Artifact redirecting to a disallowed host.
		mainRepo.AddArtifactWith(githubtest.ArtifactInput{
			RunID:            goodRun,
			Name:             "evil-redirect",
			Zip:              zipBytes,
			RedirectLocation: "https://evil.example/payload?sig=secret-redir-val",
		})

		// Unfinished run on the same tag commit.
		wipRun := mainRepo.AddWorkflowRunFor(goodSuite, 11, "CI", "push", "v2.5.7", commitSHA, "in_progress", "")
		mainRepo.SetWorkflowRunSource(wipRun, "push", ".github/workflows/ci.yml", mainRepo.ID(), mainRepo.ID(), mainRepo.Name(), mainRepo.Name())

		// Fork PR run with the same SHA.
		forkPRRun := mainRepo.AddWorkflowRunFor(goodSuite, 12, "PR", "pull_request", "evil-branch", commitSHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(forkPRRun, "pull_request", ".github/workflows/release-dump.yml", mainRepo.ID(), forkRepo.ID(), mainRepo.Name(), forkRepo.Name())
		mainRepo.AddArtifact(forkPRRun, "fork-only", zipBytes, false)

		// Tag whose only workflow run is a fork PR with the same artifact name.
		forkOnlySuite := mainRepo.AddCheckSuite(onlyForkSHA, "completed", "success")
		forkOnlyRun := mainRepo.AddWorkflowRunFor(forkOnlySuite, 12, "PR", "pull_request", "evil-branch", onlyForkSHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(forkOnlyRun, "pull_request", ".github/workflows/release-dump.yml", mainRepo.ID(), forkRepo.ID(), mainRepo.Name(), forkRepo.Name())
		mainRepo.AddArtifact(forkOnlyRun, "upgrade-data", zipBytes, false)

		// push run whose head_repository is a fork.
		forkHeadRun := mainRepo.AddWorkflowRunFor(goodSuite, 13, "Push", "push", "v2.5.7", commitSHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(forkHeadRun, "push", ".github/workflows/release-dump.yml", mainRepo.ID(), forkRepo.ID(), mainRepo.Name(), forkRepo.Name())
		mainRepo.AddArtifact(forkHeadRun, "fork-head-only", zipBytes, false)

		// pull_request_target run from the same repo (still disallowed event).
		prtRun := mainRepo.AddWorkflowRunFor(goodSuite, 14, "PRT", "pull_request_target", "v2.5.7", commitSHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(prtRun, "pull_request_target", ".github/workflows/release-dump.yml", mainRepo.ID(), mainRepo.ID(), mainRepo.Name(), mainRepo.Name())
		mainRepo.AddArtifact(prtRun, "prt-only", zipBytes, false)

		// Run with empty workflow path.
		noPathRun := mainRepo.AddWorkflowRunFor(goodSuite, 15, "NoPath", "push", "v2.5.7", commitSHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(noPathRun, "push", "", mainRepo.ID(), mainRepo.ID(), mainRepo.Name(), mainRepo.Name())

		// Second repo artifact (allowed because toolsRepo is enabled on e.p.ID).
		toolsSuite := toolsRepo.AddCheckSuite(toolsSHA, "completed", "success")
		toolsRun := toolsRepo.AddWorkflowRunFor(toolsSuite, 20, "Tools", "push", "tools-v1", toolsSHA, "completed", "success")
		toolsRepo.SetWorkflowRunSource(toolsRun, "push", ".github/workflows/tools.yml", toolsRepo.ID(), toolsRepo.ID(), toolsRepo.Name(), toolsRepo.Name())
		toolsRepo.AddArtifact(toolsRun, "tools-bundle", toolsZip, false)

		// Tag whose older matching workflow run finished and newer matching run is unfinished.
		v258SHA := mainRepo.Commit("main", "alice", "Release 2.5.8")
		mainRepo.Tag("v2.5.8", v258SHA)
		v258Suite := mainRepo.AddCheckSuite(v258SHA, "completed", "success")
		oldV258Run := mainRepo.AddWorkflowRunFor(v258Suite, 30, "Release dump", "workflow_dispatch", "v2.5.8", v258SHA, "completed", "success")
		mainRepo.SetWorkflowRunSource(oldV258Run, "workflow_dispatch", ".github/workflows/release-dump.yml", mainRepo.ID(), mainRepo.ID(), mainRepo.Name(), mainRepo.Name())
		mainRepo.AddArtifact(oldV258Run, "upgrade-data", zipBytes, false)
		fake.Pass(time.Minute)
		newV258Run := mainRepo.AddWorkflowRunFor(v258Suite, 31, "Release dump", "workflow_dispatch", "v2.5.8", v258SHA, "in_progress", "")
		mainRepo.SetWorkflowRunSource(newV258Run, "workflow_dispatch", ".github/workflows/release-dump.yml", mainRepo.ID(), mainRepo.ID(), mainRepo.Name(), mainRepo.Name())

		e.issue("Fetch upgrade data", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &mainRepoID})
		rj := f.handoffOne("inst-1")

		// List by tag returns only safe artifacts (never fork, spoofed, or missing-meta artifacts)
		// and reports the unfinished run alongside them.
		listed := must(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{
			Attempt: rj.Attempt, Tag: "v2.5.7",
		}))(t)
		if listed.Repo != mainRepo.Name() || listed.CommitSHA != commitSHA {
			t.Fatalf("unexpected list header: %+v", listed)
		}
		if len(listed.UnfinishedRuns) != 1 || listed.UnfinishedRuns[0].ID != wipRun {
			t.Fatalf("expected unfinished run %d, got %+v", wipRun, listed.UnfinishedRuns)
		}
		gotNames := map[string]bool{}
		for _, a := range listed.Artifacts {
			gotNames[a.Name] = true
			if a.Name == "old-dump" && !a.Expired {
				t.Fatalf("expected old-dump marked expired: %+v", a)
			}
			if a.Name == "upgrade-data" && (a.Expired || a.SizeInBytes != int64(len(zipBytes)) || a.Run.ID != goodRun) {
				t.Fatalf("unexpected upgrade-data metadata: %+v", a)
			}
		}
		for _, want := range []string{"upgrade-data", "old-dump"} {
			if !gotNames[want] {
				t.Fatalf("missing %q in %+v", want, listed.Artifacts)
			}
		}
		for _, forbid := range []string{"spoofed-art", "no-meta-art", "fork-only", "fork-head-only", "prt-only"} {
			if gotNames[forbid] {
				t.Fatalf("disallowed artifact %q leaked into listing", forbid)
			}
		}

		// Download by tag (through 302 redirect) returns exact bytes and verified digest.
		dl := must(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{
			Attempt: rj.Attempt, Tag: "v2.5.7", Name: "upgrade-data",
		}))(t)
		gotZip, err := io.ReadAll(dl)
		_ = dl.Close()
		if err != nil || !bytes.Equal(gotZip, zipBytes) || !strings.HasPrefix(dl.Digest, "sha256:") {
			t.Fatalf("download mismatch: err=%v digest=%q equal=%v", err, dl.Digest, bytes.Equal(gotZip, zipBytes))
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())

		// Workflow filter matches full path and file name, excludes other workflows' unfinished runs.
		for _, wf := range []string{".github/workflows/release-dump.yml", "release-dump.yml"} {
			wfList := must(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{
				Attempt: rj.Attempt, Tag: "v2.5.7", Workflow: wf,
			}))(t)
			if len(wfList.UnfinishedRuns) != 0 {
				t.Fatalf("workflow=%q should exclude ci.yml unfinished run, got %+v", wf, wfList.UnfinishedRuns)
			}
			if len(wfList.Artifacts) == 0 {
				t.Fatalf("workflow=%q returned no artifacts", wf)
			}
			for _, a := range wfList.Artifacts {
				if a.Run.ID != goodRun {
					t.Fatalf("workflow=%q returned unexpected run %d", wf, a.Run.ID)
				}
			}
			wfDL := must(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{
				Attempt: rj.Attempt, Tag: "v2.5.7", Workflow: wf, Name: "upgrade-data",
			}))(t)
			gotWF, wfErr := io.ReadAll(wfDL)
			_ = wfDL.Close()
			if wfErr != nil || !bytes.Equal(gotWF, zipBytes) {
				t.Fatalf("workflow=%q download mismatch: err=%v", wf, wfErr)
			}
			assertNoTempFiles(t, e.Cfg.FilesDir())
		}

		// Workflow filter mismatches return 404 on tag and 403 on run_id.
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v2.5.7", Workflow: "missing.yml"})), "not_found")
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v2.5.7", Workflow: "missing.yml", Name: "upgrade-data"})), "not_found")
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Workflow: "ci.yml"})), "forbidden")
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Workflow: "ci.yml", Name: "upgrade-data"})), "forbidden")

		// Tag with workflow filter whose newest matching run is unfinished returns 409 on list and download.
		for _, wf := range []string{".github/workflows/release-dump.yml", "release-dump.yml"} {
			_, err = e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v2.5.8", Workflow: wf})
			e.refused(err, "wrong_state")
			if !strings.Contains(err.Error(), "not finished") {
				t.Fatalf("workflow=%q list expected unfinished message, got %v", wf, err)
			}
			_, err = e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v2.5.8", Workflow: wf, Name: "upgrade-data"})
			e.refused(err, "wrong_state")
			if !strings.Contains(err.Error(), "not finished") {
				t.Fatalf("workflow=%q download expected unfinished message, got %v", wf, err)
			}
		}

		// Download from second repository followed by the same project succeeds.
		dlTools := must(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{
			Attempt: rj.Attempt, Repo: toolsRepo.Name(), Tag: "tools-v1", Name: "tools-bundle",
		}))(t)
		gotTools, err := io.ReadAll(dlTools)
		_ = dlTools.Close()
		if err != nil || !bytes.Equal(gotTools, toolsZip) {
			t.Fatalf("tools download mismatch: err=%v equal=%v", err, bytes.Equal(gotTools, toolsZip))
		}

		// Validation refusals (neither / both tag & run_id).
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt})), "invalid")
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v2.5.7", RunID: goodRun})), "invalid")
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun})), "invalid")

		// Another project's repository is unreachable (404), as is a fork or unknown repo.
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Repo: otherRepo.Name(), RunID: toolsRun})), "not_found")
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Repo: forkRepo.Name(), Tag: "v2.5.7"})), "not_found")

		// Wrong attempt / wrong runner refused.
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt + 1, RunID: goodRun})), codeStopped)
		otherRunner := RunnerActor{RunnerID: "other-runner", UserID: f.ra.UserID}
		e.refused(skip(e.RunnerListArtifacts(ctx, otherRunner, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun})), codeStopped)

		// Fork PR run, fork head_repository run, pull_request_target run, and empty-path run all refused.
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v-fork-only"})), "not_found")
		for _, badRun := range []int64{forkPRRun, forkHeadRun, prtRun, noPathRun} {
			e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: badRun, Name: "upgrade-data"})), "forbidden")
		}

		// Spoofed / missing workflow_run artifact metadata refused.
		for _, badArt := range []string{"spoofed-art", "no-meta-art"} {
			e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: badArt})), "forbidden")
		}

		// Unfinished run returns 409 wrong_state clearly.
		_, err = e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: wipRun})
		e.refused(err, "wrong_state")
		if !strings.Contains(err.Error(), "not finished") {
			t.Fatalf("expected unfinished message, got %v", err)
		}

		// Expired artifact (flag and 410 response) returns 410 expired.
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: "old-dump"})), "expired")
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: "gone-410"})), "expired")

		// Missing artifact returns 404 not_found.
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: "does-not-exist"})), "not_found")

		// Digest mismatch, oversized archive, and disallowed redirect refused without leaking URL or leaving temp files.
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: "bad-digest"})), "artifact_invalid")
		assertNoTempFiles(t, e.Cfg.FilesDir())
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: "huge-art"})), "too_large")
		_, err = e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun, Name: "evil-redirect"})
		e.refused(err, "artifact_invalid")
		if strings.Contains(err.Error(), "evil.example") || strings.Contains(err.Error(), "secret-redir-val") {
			t.Fatalf("error leaked redirect target: %v", err)
		}

		// Missing actions:read permission is refused cleanly with git_permissions.
		app.SetPermissions(map[string]string{"metadata": "read", "contents": "write", "pull_requests": "write", "checks": "read", "statuses": "read", "issues": "read"})
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: goodRun})), codeGitPermissions)
	})
}

func TestRunnerArtifactsRefusesReviewJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &f.bot.UserID}))(t)

		is := e.issue("Review target", IssueInput{AssigneeID: &f.bot.UserID})
		j1ID := f.jobID(is.ID)
		e.sql(`UPDATE agent_jobs SET reason = ? WHERE id = ?`, jobReasonReview, j1ID)
		rj := f.handoffOne("inst-rev")
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v1.0.0"})), "forbidden")
	})
}

func TestRunnerArtifactsOfAJobOnOutsideTextKeepToItsRepository(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		own := fake.NewRepo("nova-works/app", false)
		other := fake.NewRepo("nova-works/private-core", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(own, other)
		accID, ownID, _ := e.connected(app, instID, own)
		e.connectRepoToProject(e.p.ID, accID, other, e.clock().UnixMilli())
		for repo, bundle := range map[*githubtest.Repo]string{own: "app-bundle", other: "core-bundle"} {
			sha := repo.Commit("main", "alice", "v1")
			repo.Tag("v1", sha)
			run := repo.AddWorkflowRunFor(repo.AddCheckSuite(sha, "completed", "success"), 20, "Build", "push", "v1", sha, "completed", "success")
			repo.SetWorkflowRunSource(run, "push", ".github/workflows/build.yml", repo.ID(), repo.ID(), repo.Name(), repo.Name())
			repo.AddArtifact(run, bundle, buildArtifactZip(t, map[string][]byte{"file.txt": []byte("x")}), false)
		}

		is := e.issue("Report", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &ownID})
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, f.jobID(is.ID))
		rj := f.handoffOne("inst-1")

		in := RunnerArtifactsInput{Attempt: rj.Attempt, Repo: other.Name(), Tag: "v1"}
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, in)), "outside_scope")
		in.Name = "core-bundle"
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, in)), "outside_scope")

		for _, repo := range []string{"", own.Name()} {
			listed := must(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Repo: repo, Tag: "v1"}))(t)
			if listed.Repo != own.Name() || len(listed.Artifacts) != 1 || listed.Artifacts[0].Name != "app-bundle" {
				t.Fatalf("own repository as %q: %+v", repo, listed)
			}
		}
		dl := must(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v1", Name: "app-bundle"}))(t)
		e.ok(dl.Close())
	})
}

func TestRunnerArtifactsRefusesDividesJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", Duty: dutyDivides, AgentID: f.bot.UserID,
		}))(t)

		e.issue("Divide work", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		rj := f.handoffOne("inst-div")
		if rj.Reason == jobReasonReview {
			t.Fatalf("expected non-review job for divides node, got reason %q", rj.Reason)
		}
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v1.0.0"})), "forbidden")
		e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, Tag: "v1.0.0", Name: "upgrade-data"})), "forbidden")
	})
}

func TestRunnerArtifactsUsesDataDirWithoutTMPDIR(t *testing.T) {
	ctx := t.Context()
	dbDir := t.TempDir()
	dataDir := t.TempDir()
	missingTmp := filepath.Join(t.TempDir(), "does-not-exist")
	t.Setenv("TMPDIR", missingTmp)

	db, err := store.Open(ctx, "", dbDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DataDir: dataDir, BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20,
		SecretKey: bytes.Repeat([]byte{7}, 32), AllowPrivateWebhooks: true, BackupKeep: 3,
	}
	s, err := New(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	s.hashMemory = 64
	s.HTTP = servicetest.LocalHTTP(t)
	e := &env{Service: s, t: t}
	e.owner = e.person("Olga Owner")
	e.ws = must(s.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Nova Works")}))(t)
	e.p = e.project("Nova", "NOVA")

	fake := githubtest.New()
	e.HTTP = fake.Client()
	f := e.runnerSetup("Box", worksForOwner)
	e.clock = fake.Now
	repo := fake.NewRepo("nova-works/app", false)
	repo.SetArtifactRedirect(true)
	app := fake.NewApp("nova-works")
	instID := app.Install(repo)
	_, repoID, _ := e.connected(app, instID, repo)

	zipBytes := buildArtifactZip(t, map[string][]byte{"data.gz": {0x1f, 0x8b, 0x08, 0x00, 0xaa, 0xbb}})
	commitSHA := repo.Commit("main", "alice", "Release 2.5.8")
	repo.Tag("v2.5.8", commitSHA)
	suite := repo.AddCheckSuite(commitSHA, "completed", "success")
	runID := repo.AddWorkflowRunFor(suite, 10, "Release dump", "workflow_dispatch", "v2.5.8", commitSHA, "completed", "success")
	repo.SetWorkflowRunSource(runID, "workflow_dispatch", ".github/workflows/release-dump.yml", repo.ID(), repo.ID(), repo.Name(), repo.Name())
	repo.AddArtifact(runID, "upgrade-data", zipBytes, false)
	repo.AddArtifactWith(githubtest.ArtifactInput{
		RunID: runID, Name: "bad-digest", Zip: zipBytes, Digest: "sha256:" + strings.Repeat("e", 64),
	})

	e.issue("Fetch without TMPDIR", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
	rj := f.handoffOne("inst-notmp")

	dl := must(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{
		Attempt: rj.Attempt, Tag: "v2.5.8", Name: "upgrade-data",
	}))(t)
	got, err := io.ReadAll(dl)
	if closeErr := dl.Close(); closeErr != nil {
		t.Fatalf("close download: %v", closeErr)
	}
	if err != nil || !bytes.Equal(got, zipBytes) {
		t.Fatalf("download mismatch: err=%v equal=%v", err, bytes.Equal(got, zipBytes))
	}
	if _, err := os.Stat(missingTmp); !os.IsNotExist(err) {
		t.Fatalf("expected missing TMPDIR to stay untouched, stat err=%v", err)
	}
	assertNoTempFiles(t, e.Cfg.FilesDir())

	e.refused(skip(e.RunnerDownloadArtifact(ctx, f.ra, rj.ID, RunnerArtifactsInput{
		Attempt: rj.Attempt, RunID: runID, Name: "bad-digest",
	})), "artifact_invalid")
	assertNoTempFiles(t, e.Cfg.FilesDir())
}
