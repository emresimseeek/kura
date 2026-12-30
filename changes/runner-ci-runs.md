### Added

- Runner jobs with a repository (including review, merge, and divides-only jobs) can now inspect GitHub Actions workflow runs, job and step timestamps, and sanitized failure logs by pull request (including draft PRs), commit SHA, or run ID via `ci_artifact` on the runner MCP server, backed by `POST /runner/jobs/{id}/ci`. Responses stay bounded with truncation notes, treat GitHub text and logs as untrusted data, scrub tokens, signed URLs, and private addresses, and restrict jobs handling text from outside to their own pull request.
