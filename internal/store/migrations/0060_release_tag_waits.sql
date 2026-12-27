-- Pending release tag requests waiting for CI on the head commit before announcing.
-- Add-only in a new table so Kura 2.4.5 keeps running against this schema during changeover.

CREATE TABLE release_tag_waits (
  release_id TEXT PRIMARY KEY REFERENCES releases (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  tag_name TEXT NOT NULL,
  commit_sha TEXT NOT NULL,
  default_branch TEXT NOT NULL,
  requested_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  requested_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX release_tag_waits_project ON release_tag_waits (project_id);
