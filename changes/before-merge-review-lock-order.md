### Fixed

- Avoid PostgreSQL deadlocks (`SQLSTATE 40P01`) between a `changes` review verdict and a runner's git action result on the same runner and repository by waking the author (and locking the issue first) before asking `git_repos` to be read, and keep `askGitReposForIssue` after parent-issue updates when resolving an issue.
- Keep an approved pull request's place in the single `before_merge` update line when a newer queued update merge is canceled as `covered by merge` or `already up to date`, so the next pull request waits while its checks run.
