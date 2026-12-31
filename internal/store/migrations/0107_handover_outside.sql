-- What a job on text from outside writes and that can carry a mark keeps one, so that it is
-- shown and handed on as such: a handover note, a question or plan, and the title of a pull
-- request.
ALTER TABLE handovers ADD COLUMN outside_job BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE questions ADD COLUMN outside_job BOOLEAN NOT NULL DEFAULT FALSE;
-- A table of its own, because older releases read agent_pulls with SELECT *.
CREATE TABLE agent_pull_outside_titles (
  repo_id TEXT NOT NULL,
  pr_number BIGINT NOT NULL,
  PRIMARY KEY (repo_id, pr_number),
  FOREIGN KEY (repo_id, pr_number) REFERENCES agent_pulls (repo_id, pr_number) ON DELETE CASCADE
);
