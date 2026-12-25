-- Track who created a page-to-issue link and freeze whether a job started on
-- an outside-source issue so confinement holds for the job's entire lifetime.

ALTER TABLE page_issues ADD COLUMN created_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE agent_jobs ADD COLUMN outside_issue BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE issues ADD COLUMN from_outside_job BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_job_inputs ADD COLUMN outside_job BOOLEAN NOT NULL DEFAULT FALSE;
