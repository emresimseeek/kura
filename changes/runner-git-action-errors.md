### Fixed

- Classify runner git follow action failure details (`server answered`, proxy answers, `git` step failures and timeouts, `git not found`, missing default branch, invalid commit ID, invalid or failed server requests, response read errors, and file system errors) using fixed texts without passing on branch names, paths, addresses, or git output, making future failure reasons visible in self-error reports.
- Stop reporting normal `RunnerGitActionToken` races (issue no longer open, pull request closed or from a fork, or pull request moved since the action was queued) as self-error issues while still marking those git actions `failed` with their stored detail.
