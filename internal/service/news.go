package service

import (
	"context"
	"sync"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/news"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	newsScopeKey   = "key"
	newsScopeAgent = "agent"

	maxNewsToldCache = 4096
)

type newsToldKey struct {
	kind    string
	id      string
	version string
}

type newsState struct {
	mu   sync.Mutex
	told map[newsToldKey]struct{}
	// list overrides news.All() in tests that need custom version entries.
	list []news.RawEntry
}

func (n *newsState) hasTold(k newsToldKey) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	_, ok := n.told[k]
	return ok
}

func (n *newsState) markTold(k newsToldKey) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.told == nil || len(n.told) >= maxNewsToldCache {
		n.told = map[newsToldKey]struct{}{}
	}
	n.told[k] = struct{}{}
}

func (s *Service) newsEntriesUpTo(installed string) []news.RawEntry {
	if s.news.list == nil {
		return news.UpTo(installed)
	}
	clean, ok := news.IsVersion(installed)
	if !ok {
		out := make([]news.RawEntry, len(s.news.list))
		copy(out, s.news.list)
		return out
	}
	out := make([]news.RawEntry, 0, len(s.news.list))
	for _, e := range s.news.list {
		if c, valid := news.Compare(e.Version, clean); valid && c <= 0 {
			out = append(out, e)
		}
	}
	return out
}

func (s *Service) newsLatestVersion(installed string) string {
	if _, ok := news.IsVersion(installed); !ok {
		return ""
	}
	list := s.newsEntriesUpTo(installed)
	if len(list) == 0 {
		return ""
	}
	return list[0].Version
}

func (s *Service) newsLatestWithAgents(installed, prev string) (entry news.RawEntry, missedMore bool, ok bool) {
	if _, isVer := news.IsVersion(installed); !isVer {
		return news.RawEntry{}, false, false
	}
	list := s.newsEntriesUpTo(installed)
	found := false
	for _, e := range list {
		if len(e.Agents) == 0 {
			continue
		}
		if prev != "" {
			if c, valid := news.Compare(e.Version, prev); valid && c <= 0 {
				break
			}
		}
		if !found {
			entry = e
			found = true
			continue
		}
		missedMore = true
		break
	}
	return entry, missedMore, found
}

// newsVersion returns the normalized installed version, or "" for non-version builds.
func (s *Service) newsVersion() string {
	clean, ok := news.IsVersion(s.Version)
	if !ok {
		return ""
	}
	return clean
}

// markNewUserNewsSeen records the installed version for a newly created account so
// it does not see an unseen dot for releases that already existed.
func markNewUserNewsSeen(ctx context.Context, q *store.Q, userID, version string, now int64) error {
	if version == "" {
		return nil
	}
	return q.Exec(ctx, `INSERT INTO release_news_seen (user_id, version, seen_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO NOTHING`, userID, version, now)
}

// markNewsTold records the installed version for a newly created connection or runner
// agent so it does not receive an update notice for releases before it existed.
func (s *Service) markNewsTold(ctx context.Context, q *store.Q, kind, id string, now int64) error {
	ver := s.newsVersion()
	if ver == "" || id == "" {
		return nil
	}
	return q.Exec(ctx, `INSERT INTO release_news_told (scope_kind, scope_id, version, told_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope_kind, scope_id) DO NOTHING`, kind, id, ver, now)
}

func (s *Service) hasUnseenNews(ctx context.Context, q *store.Q, userID string) (bool, error) {
	latest := s.newsLatestVersion(s.Version)
	if latest == "" {
		return false, nil
	}
	var seen string
	err := q.Get(ctx, &seen, `SELECT version FROM release_news_seen WHERE user_id = ?`, userID)
	if store.NotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	c, ok := news.Compare(latest, seen)
	if !ok {
		return true, nil
	}
	return c > 0, nil
}

// ReleaseNewsEntry is one release entry returned by GET /news.
type ReleaseNewsEntry struct {
	Version string   `json:"version"`
	Date    string   `json:"date"`
	Title   string   `json:"title"`
	Lines   []string `json:"lines"`
	Agents  []string `json:"agents,omitempty"`
}

// ReleaseNews is returned by GET /news.
type ReleaseNews struct {
	CurrentVersion string             `json:"current_version"`
	HasUnseen      bool               `json:"has_unseen"`
	Items          []ReleaseNewsEntry `json:"items"`
}

// NewsSeenResult is returned by POST /me/news/seen.
type NewsSeenResult struct {
	HasUnseenNews bool `json:"has_unseen_news"`
}

// ReleaseNews returns release notes up to the installed version, newest first.
// locale may be empty (defaults to the account's locale for people or "en" for keys), "en", or "tr".
func (s *Service) ReleaseNews(ctx context.Context, a Actor, locale string) (ReleaseNews, error) {
	if a.UserID == "" {
		return ReleaseNews{}, errSignIn
	}
	lang := locale
	if lang != "" && !oneOf(lang, "en", "tr") {
		return ReleaseNews{}, invalid("Unknown language")
	}
	q := s.DB.Q()
	if lang == "" {
		lang = "en"
		if a.KeyID == "" {
			var userLocale string
			if err := q.Get(ctx, &userLocale, `SELECT locale FROM users WHERE id = ?`, a.UserID); err != nil {
				return ReleaseNews{}, err
			}
			if userLocale == "tr" {
				lang = "tr"
			}
		}
	}
	unseen := false
	if a.KeyID == "" {
		var err error
		if unseen, err = s.hasUnseenNews(ctx, q, a.UserID); err != nil {
			return ReleaseNews{}, err
		}
	}
	raw := s.newsEntriesUpTo(s.Version)
	items := make([]ReleaseNewsEntry, 0, len(raw))
	for _, e := range raw {
		title := e.Title.EN
		lines := e.Lines.EN
		if lang == "tr" {
			title = e.Title.TR
			lines = e.Lines.TR
		}
		items = append(items, ReleaseNewsEntry{
			Version: e.Version,
			Date:    e.Date,
			Title:   title,
			Lines:   orEmpty(lines),
			Agents:  e.Agents,
		})
	}
	return ReleaseNews{
		CurrentVersion: firstNonEmpty(s.newsVersion(), s.Version),
		HasUnseen:      unseen,
		Items:          items,
	}, nil
}

// MarkNewsSeen records that the signed-in person has opened the latest release news.
func (s *Service) MarkNewsSeen(ctx context.Context, a Actor) (NewsSeenResult, error) {
	if err := a.Person(); err != nil {
		return NewsSeenResult{}, err
	}
	latest := s.newsLatestVersion(s.Version)
	if latest == "" {
		return NewsSeenResult{HasUnseenNews: false}, nil
	}
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		var seen string
		err := q.Get(ctx, &seen, `SELECT version FROM release_news_seen WHERE user_id = ?`, a.UserID)
		if store.NotFound(err) {
			if err := q.Exec(ctx, `INSERT INTO release_news_seen (user_id, version, seen_at) VALUES (?, ?, ?)
				ON CONFLICT (user_id) DO NOTHING`, a.UserID, latest, now); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if c, ok := news.Compare(latest, seen); !ok || c > 0 {
			if err := q.Exec(ctx, `UPDATE release_news_seen SET version = ?, seen_at = ? WHERE user_id = ?`, latest, now, a.UserID); err != nil {
				return err
			}
		} else {
			return nil
		}
		q.AfterCommit(func() {
			s.Live.Publish(live.Message{Kind: "news.seen", ActorID: a.UserID}, func(userID string) bool {
				return userID == a.UserID
			})
		})
		return nil
	})
	if err != nil {
		return NewsSeenResult{}, err
	}
	return NewsSeenResult{HasUnseenNews: false}, nil
}

// AgentNewsEntry is one concise English entry returned by whoami when news: true.
type AgentNewsEntry struct {
	Version string   `json:"version"`
	Date    string   `json:"date"`
	Title   string   `json:"title"`
	Lines   []string `json:"lines"`
}

// AgentNews returns English agent-facing release notes up to the installed version, newest first.
func (s *Service) AgentNews() []AgentNewsEntry {
	raw := s.newsEntriesUpTo(s.Version)
	out := make([]AgentNewsEntry, 0, len(raw))
	for _, e := range raw {
		if len(e.Agents) == 0 {
			continue
		}
		out = append(out, AgentNewsEntry{
			Version: e.Version,
			Date:    e.Date,
			Title:   e.Title.EN,
			Lines:   e.Agents,
		})
	}
	return out
}

// ReleaseNewsNotice returns a one-line notice (at most 400 bytes) once for each connection
// and version (or once for each runner agent and version, across all of its jobs).
// It uses atomic conditional writes so concurrent sessions and side-by-side servers deliver
// the notice at most once.
func (s *Service) ReleaseNewsNotice(ctx context.Context, a Actor) string {
	if a.KeyID == "" || a.UserID == "" {
		return ""
	}
	kind, id := newsScopeKey, a.KeyID
	if a.JobID != "" {
		if a.AgentID == "" {
			return ""
		}
		kind, id = newsScopeAgent, a.AgentID
	}
	target, _, ok := s.newsLatestWithAgents(s.Version, "")
	if !ok {
		return ""
	}
	ck := newsToldKey{kind: kind, id: id, version: target.Version}
	if s.news.hasTold(ck) {
		return ""
	}
	readCtx := withoutSubject(ctx)
	q := s.DB.Q()
	var prev string
	err := q.Get(readCtx, &prev, `SELECT version FROM release_news_told WHERE scope_kind = ? AND scope_id = ?`, kind, id)
	notFound := store.NotFound(err)
	if err != nil && !notFound {
		s.Log.WarnContext(ctx, "release news state could not be read", "err", err)
		return ""
	}
	if !notFound {
		target, missed, hasNew := s.newsLatestWithAgents(s.Version, prev)
		if !hasNew {
			s.news.markTold(ck)
			return ""
		}
		n, err := q.ExecN(readCtx, `UPDATE release_news_told SET version = ?, told_at = ?
			WHERE scope_kind = ? AND scope_id = ? AND version = ?`, target.Version, s.clock().UnixMilli(), kind, id, prev)
		if err != nil {
			s.Log.WarnContext(ctx, "release news state could not be updated", "err", err)
			return ""
		}
		s.news.markTold(ck)
		if n == 0 {
			return ""
		}
		return news.FormatAgentNotice(target, missed)
	}
	target, missed, ok := s.newsLatestWithAgents(s.Version, "")
	if !ok {
		return ""
	}
	n, err := q.ExecN(readCtx, `INSERT INTO release_news_told (scope_kind, scope_id, version, told_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope_kind, scope_id) DO NOTHING`, kind, id, target.Version, s.clock().UnixMilli())
	if err != nil {
		s.Log.WarnContext(ctx, "release news state could not be written", "err", err)
		return ""
	}
	s.news.markTold(ck)
	if n == 0 {
		return ""
	}
	return news.FormatAgentNotice(target, missed)
}
