package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestTeamTalksProposalsAndPlannedWorkHTTP(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		p := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{
			Name: ptr("TeamProj"), Key: ptr("TM"), AgentsRun: ptr(true),
		}))(w.t)
		bot := must(w.s.CreateAgent(ctx, w.owner, w.ws, "LeadBot"))(w.t)
		code := must(w.s.CreateRunnerCode(ctx, w.owner))(w.t)
		paired := must(w.s.PairRunner(ctx, service.PairRunnerInput{Code: code.Code, Name: "Box"}, "192.0.2.1"))(w.t)
		must(w.s.SetAgentSetup(ctx, w.owner, bot.User.ID, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", WorksFor: "owner", Enabled: true,
		}))(w.t)

		// Team mutation requires browser session (API key refused).
		apiKey := w.key("read", "write", "delete")
		req := httptest.NewRequest("POST", prefix+"/projects/"+p.ID+"/team", strings.NewReader(`{"role":"Lead","agent_id":"`+bot.User.ID+`"}`))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range apiKey {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 401 && rec.Code != 403 {
			t.Fatalf("expected API key refused on POST /team, got %d %s", rec.Code, rec.Body)
		}

		// Session creates root team node.
		req = httptest.NewRequest("POST", prefix+"/projects/"+p.ID+"/team", strings.NewReader(`{"role":"Lead","agent_id":"`+bot.User.ID+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("POST /team: %d %s", rec.Code, rec.Body)
		}

		// GET /runners includes state, disk_used_bytes and memory_bytes.
		req = httptest.NewRequest("GET", prefix+"/runners", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("GET /runners: %d %s", rec.Code, rec.Body)
		}
		var runners []service.Runner
		must(0, json.Unmarshal(rec.Body.Bytes(), &runners))(w.t)
		var found *service.Runner
		for i := range runners {
			if runners[i].ID == paired.Runner.ID {
				found = &runners[i]
				break
			}
		}
		if found == nil || found.State == "" {
			t.Fatalf("expected runner %s state in GET /runners, got %+v", paired.Runner.ID, runners)
		}

		// Talk POST/GET work with session.
		req = httptest.NewRequest("POST", prefix+"/projects/"+p.ID+"/talks/"+bot.User.ID+"/messages", strings.NewReader(`{"body":"Status?"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("POST talk message: %d %s", rec.Code, rec.Body)
		}
		// GET talk returns waiting_for as an array (never null) and TalkMessage includes kind.
		req = httptest.NewRequest("GET", prefix+"/projects/"+p.ID+"/talks/"+bot.User.ID, nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"waiting_for":[]`) {
			t.Fatalf("GET talk: %d %s", rec.Code, rec.Body)
		}
		req = httptest.NewRequest("GET", prefix+"/projects/"+p.ID+"/talks/"+bot.User.ID+"/messages?limit=1", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Status?") || !strings.Contains(rec.Body.String(), `"kind":"message"`) {
			t.Fatalf("GET talk messages: %d %s", rec.Code, rec.Body)
		}
		var msgs []service.TalkMessage
		must(0, json.Unmarshal(rec.Body.Bytes(), &msgs))(w.t)
		if len(msgs) != 1 {
			t.Fatalf("expected 1 talk message, got %d", len(msgs))
		}
		req = httptest.NewRequest("GET", prefix+"/projects/"+p.ID+"/talks/"+bot.User.ID+"/messages?before="+msgs[0].ID+"&limit=10", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Fatalf("GET talk messages before first: %d %s", rec.Code, rec.Body)
		}

		// Planned work POST/GET/PATCH.
		req = httptest.NewRequest("POST", prefix+"/projects/"+p.ID+"/planned-work", strings.NewReader(`{"title":"Daily check","date":"2026-12-26","time":"09:00","recurrence":"1d"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("POST planned-work: %d %s", rec.Code, rec.Body)
		}
		var pw service.PlannedWork
		must(0, json.Unmarshal(rec.Body.Bytes(), &pw))(w.t)
		req = httptest.NewRequest("PATCH", prefix+"/projects/"+p.ID+"/planned-work/"+pw.ID, strings.NewReader(`{"enabled":false}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enabled":false`) {
			t.Fatalf("PATCH planned-work: %d %s", rec.Code, rec.Body)
		}

		// Proposals list endpoint works.
		req = httptest.NewRequest("GET", prefix+"/projects/"+p.ID+"/proposals", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("GET proposals: %d %s", rec.Code, rec.Body)
		}
	})
}
