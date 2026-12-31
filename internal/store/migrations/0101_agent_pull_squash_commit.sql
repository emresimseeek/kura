-- Record the merge method, squash commit SHA, and squashed pull request head
-- in a separate table so merging the default branch into a stacked branch can
-- use the narrow --merge-base rule without altering agent_pulls, which the
-- previous release reads with SELECT * during changeover.

CREATE TABLE agent_pull_merges (
  repo_id TEXT NOT NULL,
  pr_number BIGINT NOT NULL,
  merge_method TEXT NOT NULL DEFAULT '',
  merge_commit_sha TEXT NOT NULL DEFAULT '',
  merged_head_sha TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (repo_id, pr_number),
  FOREIGN KEY (repo_id, pr_number) REFERENCES agent_pulls (repo_id, pr_number) ON DELETE CASCADE
);
