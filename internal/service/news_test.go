package service

import (
	"sync"
	"testing"

	"github.com/emresimseeek/kura/internal/news"
)

func TestReleaseNewsSeenAndVersionCap(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Version = "2.4.1"

		// Simulate an account created before 2.4.1 (no release_news_seen row).
		e.sql(`DELETE FROM release_news_seen WHERE user_id = ?`, e.owner.UserID)
		me := must(e.Me(ctx, e.owner))(t)
		if !me.HasUnseenNews {
			t.Fatal("expected existing account without seen row to have unseen news")
		}

		// Only versions up to 2.4.1 are returned.
		got := must(e.ReleaseNews(ctx, e.owner, "en"))(t)
		if len(got.Items) == 0 || got.Items[0].Version != "2.4.1" {
			t.Fatalf("expected newest entry to be 2.4.1, got %+v", got.Items)
		}
		if got.CurrentVersion != "2.4.1" || !got.HasUnseen {
			t.Fatalf("unexpected ReleaseNews header: %+v", got)
		}

		// Marking seen clears the dot across reads of the account.
		res := must(e.MarkNewsSeen(ctx, e.owner))(t)
		if res.HasUnseenNews {
			t.Fatal("expected has_unseen_news false after MarkNewsSeen")
		}
		if must(e.Me(ctx, e.owner))(t).HasUnseenNews {
			t.Fatal("expected dot cleared on Me after MarkNewsSeen")
		}

		// Jumping over multiple versions shows one dot again, and marking seen clears it.
		e.Version = "2.4.2"
		if !must(e.Me(ctx, e.owner))(t).HasUnseenNews {
			t.Fatal("expected unseen dot after upgrading to 2.4.2")
		}
		must(e.MarkNewsSeen(ctx, e.owner))(t)
		if must(e.Me(ctx, e.owner))(t).HasUnseenNews {
			t.Fatal("expected dot cleared after marking 2.4.2 seen")
		}

		// A new account created on 2.4.2 starts with no dot.
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		e.owner.IsAdmin = true
		created := must(e.AdminCreateUser(ctx, e.owner, "Yeni", "yeni@example.com", false))(t)
		newActor := Actor{UserID: created.User.ID, Name: created.User.Name, Kind: "human", Via: "web", SessionID: "s-new"}
		if must(e.Me(ctx, newActor))(t).HasUnseenNews {
			t.Fatal("expected newly created account to have no unseen dot")
		}

		// Non-version builds report no unseen dot.
		e.Version = "test"
		e.sql(`DELETE FROM release_news_seen WHERE user_id = ?`, e.owner.UserID)
		if must(e.Me(ctx, e.owner))(t).HasUnseenNews {
			t.Fatal("expected non-version build to have no unseen dot")
		}

		// Turkish locale returns Turkish title and lines.
		e.Version = "2.4.2"
		trNews := must(e.ReleaseNews(ctx, e.owner, "tr"))(t)
		enNews := must(e.ReleaseNews(ctx, e.owner, "en"))(t)
		if trNews.Items[0].Title == enNews.Items[0].Title {
			t.Fatal("expected Turkish and English titles to differ")
		}
	})
}

func TestReleaseNewsAgentNotices(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Version = "2.4.1"
		_, oldTok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Old key", Scopes: []string{ScopeRead}})
		must(oldTok, err)(t)
		oldKey := must(e.KeyActor(ctx, oldTok, "mcp", ""))(t)

		// Upgrade to 2.4.2: the key created on 2.4.1 hears 2.4.2 once, even under concurrent calls.
		e.Version = "2.4.2"
		var (
			wg    sync.WaitGroup
			mu    sync.Mutex
			heard []string
		)
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if msg := e.ReleaseNewsNotice(ctx, oldKey); msg != "" {
					mu.Lock()
					heard = append(heard, msg)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(heard) != 1 {
			t.Fatalf("expected exactly 1 notice across concurrent calls, got %d: %v", len(heard), heard)
		}
		if len(heard[0]) > news.MaxAgentNoticeBytes {
			t.Fatalf("notice too long (%d bytes): %s", len(heard[0]), heard[0])
		}
		if again := e.ReleaseNewsNotice(ctx, oldKey); again != "" {
			t.Fatalf("expected no repeat notice, got %q", again)
		}

		// A new connection made on 2.4.2 hears nothing for 2.4.2.
		_, newTok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "New key", Scopes: []string{ScopeRead}})
		must(newTok, err)(t)
		newKey := must(e.KeyActor(ctx, newTok, "mcp", ""))(t)
		if msg := e.ReleaseNewsNotice(ctx, newKey); msg != "" {
			t.Fatalf("expected new connection to hear nothing, got %q", msg)
		}

		// Custom entries: version without agent lines says nothing; skipping multiple versions
		// emits only the newest version with agent lines plus where to read the rest.
		e.news.list = []news.RawEntry{
			{Version: "2.4.5", Date: "2026-12-29", Title: news.LocalizedText{EN: "Empty", TR: "Bos"}},
			{Version: "2.4.4", Date: "2026-12-28", Title: news.LocalizedText{EN: "Four", TR: "Dort"}, Agents: []string{"feature four"}},
			{Version: "2.4.3", Date: "2026-12-27", Title: news.LocalizedText{EN: "Three", TR: "Uc"}, Agents: []string{"feature three"}},
		}
		e.Version = "2.4.5"
		msg := e.ReleaseNewsNotice(ctx, newKey)
		if msg != "Kura 2.4.4: feature four. Earlier notes: whoami with news: true." {
			t.Fatalf("unexpected skipped-version notice: %q", msg)
		}
		// Next version with no agent lines says nothing.
		e.news.list = append([]news.RawEntry{
			{Version: "2.4.6", Date: "2026-12-30", Title: news.LocalizedText{EN: "Six", TR: "Alti"}},
		}, e.news.list...)
		e.Version = "2.4.6"
		if msg := e.ReleaseNewsNotice(ctx, newKey); msg != "" {
			t.Fatalf("expected version without agent lines to say nothing, got %q", msg)
		}

		// Runner jobs hear at most once per agent across distinct jobs/keys.
		e.news.list = nil
		e.Version = "2.4.1"
		runnerAgent := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "RunnerBot", Type: agentRunner}))(t)
		e.Version = "2.4.2"
		job1 := Actor{UserID: runnerAgent.User.ID, AgentID: runnerAgent.User.ID, Kind: "agent", KeyID: "job-key-1", JobID: "job-1", Scopes: []string{ScopeRead}}
		job2 := Actor{UserID: runnerAgent.User.ID, AgentID: runnerAgent.User.ID, Kind: "agent", KeyID: "job-key-2", JobID: "job-2", Scopes: []string{ScopeRead}}
		if first := e.ReleaseNewsNotice(ctx, job1); first == "" {
			t.Fatal("expected runner agent's first job after update to hear news")
		}
		if second := e.ReleaseNewsNotice(ctx, job2); second != "" {
			t.Fatalf("expected runner agent's second job not to repeat news, got %q", second)
		}
	})
}
