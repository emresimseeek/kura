-- Record the Kura version on error issues so self-reported errors reopen only in newer versions.
ALTER TABLE error_issues ADD COLUMN version TEXT NOT NULL DEFAULT '';
