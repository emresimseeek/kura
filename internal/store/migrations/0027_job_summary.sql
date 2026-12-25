-- Record the active runner job on activity, comments, and wiki revisions, plus git diff stats per job (KUR-163).

ALTER TABLE events ADD COLUMN job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX events_job ON events (job_id, id) WHERE job_id IS NOT NULL;

ALTER TABLE comments ADD COLUMN job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX comments_job ON comments (job_id, created_at) WHERE job_id IS NOT NULL;

ALTER TABLE page_revisions ADD COLUMN job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX page_revisions_job ON page_revisions (job_id, page_id) WHERE job_id IS NOT NULL;

ALTER TABLE agent_jobs ADD COLUMN commits_count BIGINT CHECK (commits_count IS NULL OR commits_count >= 0);
ALTER TABLE agent_jobs ADD COLUMN files_changed BIGINT CHECK (files_changed IS NULL OR files_changed >= 0);
ALTER TABLE agent_jobs ADD COLUMN lines_added BIGINT CHECK (lines_added IS NULL OR lines_added >= 0);
ALTER TABLE agent_jobs ADD COLUMN lines_removed BIGINT CHECK (lines_removed IS NULL OR lines_removed >= 0);
ALTER TABLE agent_jobs ADD COLUMN work_ms BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN unpushed_commits BIGINT CHECK (unpushed_commits IS NULL OR unpushed_commits >= 0);
