package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/service"
)

func TestRunnerAuthIsolationAndEndpoints(t *testing.T) {
	each(t, func(w *world) {
		var log bytes.Buffer
		w.s.Log = slog.New(slog.NewTextHandler(&log, nil))
		ctx := w.t.Context()

		// Issue pairing code via session.
		req := httptest.NewRequest("POST", prefix+"/runners/code", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("POST /runners/code: %d %s", rec.Code, rec.Body)
		}
		var codeResp service.RunnerCode
		must(0, json.Unmarshal(rec.Body.Bytes(), &codeResp))(w.t)

		// Pair via HTTP without any session or key.
		pairBody := `{"code":"` + codeResp.Code + `","name":"HTTPBox","platform":"linux/amd64","version":"2.1"}`
		req = httptest.NewRequest("POST", prefix+"/runner/pair", strings.NewReader(pairBody))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("POST /runner/pair: %d %s", rec.Code, rec.Body)
		}
		var paired service.PairedRunner
		must(0, json.Unmarshal(rec.Body.Bytes(), &paired))(w.t)
		runnerHeader := map[string]string{"Authorization": "Bearer " + paired.Token}

		// Runner token opens NO non-/runner endpoint (nor /mcp).
		for _, path := range []string{prefix + "/me", prefix + "/runners", prefix + "/workspaces/" + w.ws + "/projects", "/mcp"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Authorization", "Bearer "+paired.Token)
			out := httptest.NewRecorder()
			w.ServeHTTP(out, r)
			if out.Code != 401 {
				t.Errorf("runner token opened %s with %d %s", path, out.Code, out.Body)
			}
		}

		// Session cookie and normal API key open NO /runner/* endpoint (except /runner/pair).
		apiKey := w.key("read", "write", "delete")
		for _, ep := range []struct {
			method, path, body string
		}{
			{"POST", prefix + "/runner/poll", `{"instance":"i1","free":1}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/inputs", `{"delivered":[]}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/session", `{"attempt":1,"session":"s"}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/steps", `{"attempt":1,"steps":[]}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/end", `{"attempt":1,"outcome":"done"}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/git", `{"attempt":1,"for":"read"}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/artifacts", `{"attempt":1,"tag":"v1.0.0"}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/artifacts/download", `{"attempt":1,"tag":"v1.0.0","name":"art"}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/ci", `{"attempt":1,"pull_request":1}`},
			{"POST", prefix + "/runner/jobs/" + w.ids["jobs"] + "/pull-request", `{"attempt":1,"branch":"kura/kur-1","head":"abcdef1","title":"T","body":""}`},
		} {
			for name, hdr := range map[string]map[string]string{"session": w.session("Olga"), "api_key": apiKey} {
				r := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
				r.Header.Set("Content-Type", "application/json")
				for k, v := range hdr {
					r.Header.Set(k, v)
				}
				out := httptest.NewRecorder()
				w.ServeHTTP(out, r)
				if out.Code != 401 {
					t.Errorf("%s opened %s %s with %d %s", name, ep.method, ep.path, out.Code, out.Body)
				}
			}
		}

		// Steps body above 256 KiB is refused with 413 too_large.
		oversized := `{"attempt":1,"steps":[{"seq":0,"kind":"text","body":"` + strings.Repeat("a", maxRunnerStepsBytes) + `"}]}`
		r := httptest.NewRequest("POST", prefix+"/runner/jobs/"+w.ids["jobs"]+"/steps", strings.NewReader(oversized))
		r.Header.Set("Content-Type", "application/json")
		for k, v := range runnerHeader {
			r.Header.Set(k, v)
		}
		out := httptest.NewRecorder()
		w.ServeHTTP(out, r)
		if out.Code != 413 || !strings.Contains(out.Body.String(), "too_large") {
			t.Errorf("oversized steps answered %d %.120s", out.Code, out.Body)
		}

		// Neither runner token nor pairing code appears in logs.
		if strings.Contains(log.String(), paired.Token) || strings.Contains(log.String(), codeResp.Code) {
			t.Errorf("secret leaked into logs: %s", log.String())
		}
		_ = ctx
	})
}

func TestRunnerArtifactDownloadHTTP(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		fake := githubtest.New()
		w.s.HTTP = fake.Client()
		repo := fake.NewRepo("orbit-labs/artifacts", false)
		repo.SetArtifactRedirect(true)

		gzBytes := []byte{0x1f, 0x8b, 0x08, 0x00, 0xde, 0xad, 0xbe, 0xef, 0x00, 0x7f}
		var zipBuf bytes.Buffer
		zw := zip.NewWriter(&zipBuf)
		fw, err := zw.Create("internal/store/testdata/2.5.8.sqlite.jsonl.gz")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(gzBytes); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		zipBytes := zipBuf.Bytes()
		sum := sha256.Sum256(zipBytes)
		wantDigest := "sha256:" + hex.EncodeToString(sum[:])

		commitSHA := repo.Commit("main", "alice", "Release 2.5.8")
		repo.Tag("v2.5.8", commitSHA)
		suiteID := repo.AddCheckSuite(commitSHA, "completed", "success")
		runID := repo.AddWorkflowRunFor(suiteID, 42, "Release dump", "workflow_dispatch", "v2.5.8", commitSHA, "completed", "success")
		repo.SetWorkflowRunSource(runID, "workflow_dispatch", ".github/workflows/release-dump.yml", repo.ID(), repo.ID(), repo.Name(), repo.Name())
		artID := repo.AddArtifact(runID, "upgrade-data", zipBytes, false)

		// Align the fake clock with real time after fixture ticks so JWT exp stays valid.
		fake.Pass(time.Since(fake.Now()))

		form, cookie, err := w.s.StartGitApp(ctx, w.owner, w.ws, service.GitAppInput{Organization: "orbit-labs"})
		must(form, err)(t)
		actionURL, err := url.Parse(form.Action)
		must(actionURL, err)(t)
		code, app := fake.Code("orbit-labs", form.Manifest)

		olga := w.session("Olga")
		olga["Cookie"] += "; " + gitCookie + "=" + cookie
		createdReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+gitPath+"created?state="+url.QueryEscape(actionURL.Query().Get("state"))+"&code="+url.QueryEscape(code), nil)
		for k, v := range olga {
			createdReq.Header.Set(k, v)
		}
		createdRec := httptest.NewRecorder()
		w.ServeHTTP(createdRec, createdReq)
		if createdRec.Code != http.StatusFound {
			t.Fatalf("GET created: %d %s", createdRec.Code, createdRec.Header().Get("Location"))
		}
		installURL, err := url.Parse(createdRec.Header().Get("Location"))
		must(installURL, err)(t)
		instID := app.Install(repo)
		installedReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+gitPath+"installed?state="+url.QueryEscape(installURL.Query().Get("state"))+"&installation_id="+strconv.FormatInt(instID, 10), nil)
		for k, v := range w.session("Olga") {
			installedReq.Header.Set(k, v)
		}
		installedRec := httptest.NewRecorder()
		w.ServeHTTP(installedRec, installedReq)
		if installedRec.Code != http.StatusFound {
			t.Fatalf("GET installed: %d %s", installedRec.Code, installedRec.Header().Get("Location"))
		}
		doneURL, err := url.Parse(installedRec.Header().Get("Location"))
		must(doneURL, err)(t)
		accountID := doneURL.Query().Get("account")
		if accountID == "" {
			t.Fatalf("missing account in redirect %s", doneURL)
		}

		proj := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{
			Name: ptr("Artifacts"), Key: ptr("ART"), AgentsRun: ptr(true), AgentsRights: ptr("pull_request"),
		}))(t)
		projRepo := must(w.s.ConnectProjectRepo(ctx, w.owner, proj.ID, service.ProjectRepoInput{
			AccountID: accountID, ExternalID: repo.ID(),
		}))(t)

		bot := must(w.s.CreateAgentWith(ctx, w.owner, w.ws, service.CreateAgentInput{Name: "ArtBot", Type: "runner"}))(t)
		rcode := must(w.s.CreateRunnerCode(ctx, w.owner))(t)
		paired := must(w.s.PairRunner(ctx, service.PairRunnerInput{Code: rcode.Code, Name: "ArtBox", Platform: "linux/amd64", Version: "2.5.8"}, "192.0.2.1"))(t)
		ra := must(w.s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
		must(w.s.SetAgentSetup(ctx, w.owner, bot.User.ID, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", WorksFor: "owner", AtOnce: 1, Enabled: true,
		}))(t)

		must(w.s.CreateIssue(ctx, w.owner, proj.ID, service.IssueInput{
			Title: ptr("Fetch artifact"), AssigneeID: &bot.User.ID, RepoID: &projRepo.RepoID,
		}))(t)
		poll := must(w.s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "inst-http", Version: "2.5.8", Platform: "linux/amd64", Free: 1,
		}))(t)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected 1 handed job, got %d", len(poll.Jobs))
		}
		job := poll.Jobs[0]
		must(w.s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "inst-http", Version: "2.5.8", Platform: "linux/amd64",
			Running: []service.RunnerRunningRef{{Job: job.ID, Attempt: job.Attempt}}, Free: 0,
		}))(t)

		body := `{"attempt":` + strconv.FormatInt(job.Attempt, 10) + `,"tag":"v2.5.8","name":"upgrade-data"}`
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, prefix+"/runner/jobs/"+job.ID+"/artifacts/download", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+paired.Token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("POST artifacts/download: %d %s", rec.Code, rec.Body.String())
		}
		if enc := rec.Header().Get("Content-Encoding"); enc != "" {
			t.Fatalf("expected uncompressed artifact response, got Content-Encoding %q", enc)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
			t.Fatalf("expected application/zip, got %q", ct)
		}
		if cl := rec.Header().Get("Content-Length"); cl != strconv.Itoa(len(zipBytes)) {
			t.Fatalf("Content-Length = %q, want %d", cl, len(zipBytes))
		}
		if !bytes.Equal(rec.Body.Bytes(), zipBytes) {
			t.Fatalf("downloaded bytes mismatch: got %d bytes, want %d", rec.Body.Len(), len(zipBytes))
		}
		if got := rec.Header().Get("X-Kura-Artifact-Digest"); got != wantDigest {
			t.Fatalf("X-Kura-Artifact-Digest = %q, want %q", got, wantDigest)
		}
		rawMeta := rec.Header().Get("X-Kura-Artifact-Meta")
		if rawMeta == "" {
			t.Fatal("missing X-Kura-Artifact-Meta header")
		}
		decodedMeta, err := base64.RawURLEncoding.DecodeString(rawMeta)
		if err != nil {
			t.Fatalf("decode X-Kura-Artifact-Meta: %v", err)
		}
		var meta struct {
			Repo      string                 `json:"repo"`
			Tag       string                 `json:"tag"`
			CommitSHA string                 `json:"commit_sha"`
			Size      int64                  `json:"size"`
			Digest    string                 `json:"digest"`
			Artifact  service.RunnerArtifact `json:"artifact"`
		}
		if err := json.Unmarshal(decodedMeta, &meta); err != nil {
			t.Fatalf("unmarshal X-Kura-Artifact-Meta: %v", err)
		}
		if meta.Repo != repo.Name() || meta.Tag != "v2.5.8" || meta.CommitSHA != commitSHA ||
			meta.Size != int64(len(zipBytes)) || meta.Digest != wantDigest ||
			meta.Artifact.ID != artID || meta.Artifact.Name != "upgrade-data" || meta.Artifact.Run.ID != runID {
			t.Fatalf("unexpected X-Kura-Artifact-Meta: %+v", meta)
		}
	})
}
