-- Track which release news each account has opened and which version each
-- connection or runner agent has already heard about.
-- Add-only in new tables so Kura 2.4.1 keeps running against this schema during changeover.
CREATE TABLE release_news_seen (
  user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  version TEXT NOT NULL,
  seen_at BIGINT NOT NULL
);

CREATE TABLE release_news_told (
  scope_kind TEXT NOT NULL CHECK (scope_kind IN ('key', 'agent')),
  scope_id TEXT NOT NULL,
  version TEXT NOT NULL,
  told_at BIGINT NOT NULL,
  PRIMARY KEY (scope_kind, scope_id)
);
