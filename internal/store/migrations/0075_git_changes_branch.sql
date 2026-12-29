-- Partial index for stacked pull request default-branch lookups in pullLandedSQL.
CREATE INDEX git_changes_branch ON git_changes (repo_id, branch, number) WHERE number > 0 AND NOT fork;
