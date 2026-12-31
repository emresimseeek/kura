-- What a job on text from outside writes and that can carry a mark keeps one, so that it is
-- shown and handed on as such: a handover note, a question or plan, and the title of a pull
-- request.
ALTER TABLE handovers ADD COLUMN outside_job BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE questions ADD COLUMN outside_job BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_pulls ADD COLUMN title_outside BOOLEAN NOT NULL DEFAULT FALSE;
