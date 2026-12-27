-- Keep unpushed changed files reported by an ended job so a merge after stop still notifies.
-- Add-only with defaults so the previous release keeps running against this schema.

ALTER TABLE agent_jobs ADD COLUMN unpushed_files TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agent_jobs ADD COLUMN unpushed_files_more BIGINT NOT NULL DEFAULT 0 CHECK (unpushed_files_more >= 0);

-- Every reading of a repository looks for reports that wait for a merge.
CREATE INDEX agent_jobs_unpushed_files ON agent_jobs (repo_id) WHERE unpushed_files <> '[]';
