-- Covering indexes for IssueFilter.ActivitySince (`activity_since`).
CREATE INDEX issues_project_updated ON issues (project_id, updated_at, id);
CREATE INDEX events_project_issue_created ON events (project_id, created_at, issue_id) WHERE issue_id IS NOT NULL;
