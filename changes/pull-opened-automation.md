### Added

- Automations can trigger on `pull.opened` with an optional GitHub `author` filter (such as `dependabot[bot]` for a `Bot` account only), ignoring forks and outside pull requests. Each same-repository pull request triggers once when its changed files are first read, attaches the link, any `.github/workflows/` paths touched, and scrubbed untrusted title/branch/description text, and marks created issues as `from_outside_job`.
