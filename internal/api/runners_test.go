package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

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
