-- A handover note keeps whether a job on text from outside wrote it, so that it is shown and
-- handed on as such.
ALTER TABLE handovers ADD COLUMN outside_job BOOLEAN NOT NULL DEFAULT FALSE;
