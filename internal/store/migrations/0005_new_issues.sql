-- Set where a standard asks only for issues created from this moment on.
ALTER TABLE issue_standards ADD COLUMN asks_from BIGINT;

-- When standards began to hold in the project the last time. Issues made while
-- they were off are not new for a standard that asks only for new ones.
ALTER TABLE projects ADD COLUMN standards_from BIGINT;
