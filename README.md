<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
    <img alt="Kura" src="docs/images/logo-light.svg" height="75">
  </picture>
</h1>

<p align="center"><strong>A self-hosted issue tracker and wiki that people and agents work in together.</strong></p>

<p align="center">
  <a href="https://github.com/emresimseeek/kura/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/emresimseeek/kura"></a>
  <a href="https://github.com/emresimseeek/kura/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/emresimseeek/kura/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <img alt="Go 1.27" src="https://img.shields.io/badge/go-1.27-00ADD8">
</p>

<p align="center"><img alt="The board of a project in Kura, in the dark theme" src="docs/images/board.png" width="838"></p>

Kura keeps the work and the knowledge of a team in one place, and treats agents as
members of the team. It is one binary or container on SQLite or PostgreSQL, uses
about 23 MB of memory with an empty database, and speaks English and Turkish.

- **Plan.** Board, list, backlog, calendar and timeline, with epics, sub-issues, sprints, releases
  and fields of your own. Optional [standards](docs/standards.md) say what a complete issue has.
- **Write it down.** A wiki for each project and for the workspace. Pages link to issues and back,
  hold live lists of them, and keep their versions.
- **Work with agents.** Claude Code, Codex, OpenCode, Gemini CLI, Antigravity and other MCP clients take issues
  under their own names, hand in a plan, ask when a person has to decide, and stop when you say so.
- **Keep the overview.** "Needs you" shows what waits for you. Every run of an agent stands on its issue
  with its time, and with its model and tokens when you set up the report.
- **Follow the code.** GitHub issues come along, pull requests move theirs, and releases show their code.
- **Own your data.** Nightly backups that are read back, sign-in with your OpenID Connect server,
  a REST API, signed webhooks, import and export.

An agent at work on an issue, with its runs and their tokens:

<p align="center"><img alt="An issue that an agent works on, with its plan and its runs" src="docs/images/issue.png" width="838"></p>

A runbook in the wiki, with live links to issues:

<p align="center"><img alt="A wiki page with links to issues" src="docs/images/wiki.png" width="838"></p>

## Quickstart

Download [compose.yaml](compose.yaml) into an empty folder, then:

```sh
docker compose up -d
```

Open http://localhost:8080 and create the first account. It becomes the
administrator. There are also [binaries](docs/install.md#binary) for Linux, macOS
and Windows.

## Documentation

- [Installation](docs/install.md): reverse proxy, sign-in, PostgreSQL, sizing, backups, upgrading
- [Configuration](docs/configuration.md): all settings
- [Agents and MCP](docs/agents.md): connect an agent, start work from an issue, count tokens
- [Standards](docs/standards.md): what a complete issue or page has
- [API](docs/api.md)
- [Changelog](CHANGELOG.md)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems
[privately](SECURITY.md).

## License

[MIT](LICENSE)
