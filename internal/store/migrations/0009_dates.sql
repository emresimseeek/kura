-- A project or its whole workspace can ask new issues for a start and a due date,
-- and for nothing else. Projects come first, as in 0008.

-- on is a project that asks by itself, off one that is left out where the workspace asks.
ALTER TABLE projects ADD COLUMN dates TEXT NOT NULL DEFAULT 'inherit' CHECK (dates IN ('inherit', 'on', 'off'));
-- Since when the project has asked, or has gone along with its workspace. Issues from before are not new.
ALTER TABLE projects ADD COLUMN dates_since BIGINT;

-- Since when the workspace asks. Null while it does not.
ALTER TABLE workspaces ADD COLUMN dates_from BIGINT;

-- Until now a project asked for dates by turning standards on and giving every
-- type an empty standard with the two dates, which hid the text of the workspace.
-- Where that is all there is, only the dates stay, since the same time.
-- Subtasks got an empty standard, or none. The rows are as old as the switch or
-- older. A standard that says anything else was written by a person and stays.
UPDATE projects SET dates = 'on', dates_since = (
    SELECT CASE WHEN MAX(st.asks_from) > projects.standards_from THEN MAX(st.asks_from) ELSE projects.standards_from END
    FROM issue_standards st JOIN issue_types t ON t.id = st.type_id WHERE t.project_id = projects.id AND t.level <> 'subtask')
  WHERE standards = 'on' AND standards_from IS NOT NULL
  AND EXISTS (SELECT 1 FROM issue_types t WHERE t.project_id = projects.id AND t.level <> 'subtask')
  AND NOT EXISTS (SELECT 1 FROM issue_types t LEFT JOIN issue_standards st ON st.type_id = t.id
    WHERE t.project_id = projects.id AND CASE
      WHEN st.id IS NULL THEN t.level <> 'subtask'
      WHEN st.body <> '' OR st.required_sections <> '[]' OR st.asks_from IS NULL OR st.created_at > projects.standards_from THEN TRUE
      WHEN t.level = 'subtask' THEN st.required_fields <> '[]'
      ELSE st.required_fields NOT IN ('["start_date","due_date"]', '["due_date","start_date"]') END);
DELETE FROM issue_standards WHERE type_id IN (SELECT t.id FROM issue_types t JOIN projects p ON p.id = t.project_id WHERE p.dates = 'on');
-- Neither the sections of the workspace nor those of page templates may join in.
UPDATE projects SET standards = CASE WHEN EXISTS (SELECT 1 FROM workspaces w WHERE w.id = projects.workspace_id AND w.standards_enabled)
    THEN 'off' ELSE 'inherit' END WHERE dates = 'on';
UPDATE pages SET standard_missing = NULL WHERE standard_missing IS NOT NULL
  AND space_id IN (SELECT sp.id FROM spaces sp JOIN projects p ON p.id = sp.project_id WHERE p.dates = 'on');
UPDATE issues SET standard_missing = NULL WHERE standard_missing IS NOT NULL
  AND EXISTS (SELECT 1 FROM projects p WHERE p.id = issues.project_id AND p.dates = 'on' AND p.dates_since > issues.created_at);
