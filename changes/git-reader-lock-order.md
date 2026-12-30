### Fixed

- Avoid PostgreSQL deadlocks (`SQLSTATE 40P01`) when reading repositories concurrently with pull request updates, draft promotions, merges, follow merges, head syncs, build status reads, and changed-path reads by locking `issues`, `git_changes`, `agent_pulls`, `agent_merge_wakes`, `work_paths`, and `git_repos` in one consistent order.
