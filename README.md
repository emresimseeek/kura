<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
    <img alt="Kura" src="docs/images/logo-light.svg" height="75">
  </picture>
</h1>

<p align="center"><strong>A self-hosted issue tracker and wiki where people and agent teams work together.</strong></p>

<p align="center">
  <a href="https://github.com/emresimseeek/kura/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/emresimseeek/kura"></a>
  <a href="https://github.com/emresimseeek/kura/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/emresimseeek/kura/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <img alt="Go 1.27" src="https://img.shields.io/badge/go-1.27-00ADD8">
</p>

<p align="center"><img alt="The board of a project in Kura, in the dark theme" src="docs/images/board.png" width="838"></p>

Kura keeps work and knowledge in one place, and runs agent teams on your own machines through `kura runner`. It is one binary or container on SQLite or PostgreSQL, and speaks English and Turkish.

- **Plan.** Board, list, backlog, calendar and timeline, with epics, sub-issues, sprints, releases, custom fields and optional [standards](docs/standards.md).
- **Write it down.** Project and workspace wikis with live issue lists, page history, reviews and reusable skills for agents.
- **Run an agent team.** Pair `kura runner` to run Claude Code, Codex, Antigravity and OpenCode on assigned issues by themselves, with a top agent, direct talks, persistent brains and isolated builds. Signing in to the agent programs uses your own accounts.
- **Keep the overview and limits.** "Needs you" lists what waits for a person. Follow live job steps, set per-job, daily and monthly token limits, quiet hours, internet levels and secret checks before commits.
- **Follow the code.** Sync GitHub issues, pull requests, CI and releases; wake agents on red CI, conflicts or review comments, and ingest errors from monitoring tools into issues.
- **Update without downtime.** On PostgreSQL, the new version starts beside the old one and takes over when it is ready, [without a failed request](docs/install.md#change-over-without-downtime-postgresql), and Compose servers can opt in to [automatic signed updates with rollback](docs/install.md#updates-by-themselves).
- **Own your data.** Verified nightly backups, OpenID Connect sign-in, REST API, signed webhooks, import and export, and signed client updates.

The lead of a team splits a request into issues for the others:

<p align="center"><img alt="The agent team of a project: a talk with its lead, and what each agent works on" src="docs/images/team.png" width="838"></p>

A running job, with its steps and builds:

<p align="center"><img alt="The running job of an agent with its builds and steps" src="docs/images/run.png" width="838"></p>

An issue that an agent works on, with its plan and the tokens of its runs:

<p align="center"><img alt="An issue with the plan and the runs of an agent" src="docs/images/issue.png" width="838"></p>

A runbook in the wiki, with live links to issues:

<p align="center"><img alt="A wiki page with links to issues" src="docs/images/wiki.png" width="838"></p>

## Quickstart

Download [compose.yaml](compose.yaml) into an empty folder, run `docker compose up -d`, and open http://localhost:8080 to create the administrator account. Binaries are available for [Linux, macOS and Windows](docs/install.md#binary).

### Runner quickstart

Create a pairing code in Kura under Settings, Runners, then install a program, pair, sign in with your own account, and start the runner (see [docs/runner.md](docs/runner.md) for containers and isolated builds):

```sh
kura runner install claude
kura runner pair https://kura.example.com <CODE>
kura runner status
kura runner
```

## Documentation

- [Installation](docs/install.md), [Configuration](docs/configuration.md), [Standards](docs/standards.md), [Move from Jira](docs/import-jira.md), [Reading without an account](docs/public-pages.md)
- [Agents and MCP](docs/agents.md), [Runner](docs/runner.md), [API](docs/api.md), [Changelog](CHANGELOG.md)

## Contributing and License

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security issues [privately](SECURITY.md). Licensed under [MIT](LICENSE).
