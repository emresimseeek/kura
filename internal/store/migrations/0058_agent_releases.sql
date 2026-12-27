-- Release tagging by the top team agent: settings, ready wake tracking,
-- tag announcement state, and failed tag-run tracking.
-- Add-only in new tables so Kura 2.4.2 keeps running against this schema during changeover.

CREATE TABLE project_release_settings (
  project_id TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
  who TEXT NOT NULL DEFAULT 'person' CHECK (who IN ('person', 'top_agent')),
  wait_minutes INTEGER NOT NULL DEFAULT 30 CHECK (wait_minutes >= 0 AND wait_minutes <= 1440),
  updated_at BIGINT NOT NULL
);

CREATE TABLE release_ready_state (
  release_id TEXT PRIMARY KEY REFERENCES releases (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  dirty BOOLEAN NOT NULL DEFAULT TRUE,
  is_ready BOOLEAN NOT NULL DEFAULT FALSE,
  ready_seq BIGINT NOT NULL DEFAULT 0,
  woken_seq BIGINT NOT NULL DEFAULT 0,
  updated_at BIGINT NOT NULL
);
CREATE INDEX release_ready_state_project ON release_ready_state (project_id);

CREATE TABLE release_ready_wakes (
  id TEXT PRIMARY KEY,
  release_id TEXT NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  woken_at BIGINT NOT NULL
);
CREATE INDEX release_ready_wakes_release ON release_ready_wakes (release_id, woken_at);

CREATE TABLE release_tags (
  release_id TEXT PRIMARY KEY REFERENCES releases (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  tag_name TEXT NOT NULL,
  commit_sha TEXT NOT NULL,
  default_branch TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('announced', 'tagging', 'done', 'stopped', 'cancelled', 'workflow_blocked', 'refused')),
  requested_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  requested_at BIGINT NOT NULL,
  tag_at BIGINT NOT NULL,
  claim_id TEXT,
  claimed_at BIGINT,
  ended_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  ended_at BIGINT,
  end_reason TEXT NOT NULL DEFAULT '',
  end_note TEXT NOT NULL DEFAULT '',
  tag_object_sha TEXT NOT NULL DEFAULT '',
  tagged_at BIGINT,
  lead_notice TEXT NOT NULL DEFAULT '',
  lead_notice_at BIGINT,
  ref_attempted BOOLEAN NOT NULL DEFAULT FALSE,
  runs_checked_at BIGINT,
  runs_settled BOOLEAN NOT NULL DEFAULT FALSE,
  updated_at BIGINT NOT NULL
);
CREATE INDEX release_tags_active ON release_tags (state, tag_at) WHERE state IN ('announced', 'tagging');
CREATE INDEX release_tags_project ON release_tags (project_id, state);
CREATE INDEX release_tags_repo ON release_tags (repo_id, tag_name) WHERE state = 'done';
CREATE INDEX release_tags_notice ON release_tags (project_id) WHERE lead_notice <> '';
CREATE INDEX release_tags_watch ON release_tags (tagged_at) WHERE state = 'done' AND NOT runs_settled;

CREATE TABLE release_tag_failures (
  release_id TEXT NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
  run_id BIGINT NOT NULL,
  workflow_id BIGINT NOT NULL DEFAULT 0,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  tag_name TEXT NOT NULL,
  commit_sha TEXT NOT NULL,
  run_url TEXT NOT NULL DEFAULT '',
  failed_jobs TEXT NOT NULL DEFAULT '[]',
  woken_at BIGINT,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  needs_you BOOLEAN NOT NULL DEFAULT FALSE,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (release_id, run_id)
);
CREATE INDEX release_tag_failures_release ON release_tag_failures (release_id, woken_at);
CREATE INDEX release_tag_failures_needs ON release_tag_failures (project_id) WHERE needs_you = TRUE;
