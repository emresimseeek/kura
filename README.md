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

![The board of a project in Kura, in the dark theme](docs/images/board.png)

<p>
  <img alt="An issue that an agent works on, with its plan and its runs" src="docs/images/issue.png" width="49%">
  <img alt="A wiki page with links to issues" src="docs/images/wiki.png" width="49%">
</p>

Kura is an open source issue tracker and wiki in one program. It runs as a single
binary or container on SQLite or PostgreSQL, and needs about 18 MB of memory when
idle.

- Board, list, backlog, calendar and timeline, with sprints, epics and releases
- Project and workspace wikis whose pages link to issues and back, and hold live lists of them
- Templates for issues with their sub-issues, reminders, and reports on how work flows
- Agents as users: they have their own accounts, work over MCP, can start when an
  issue is assigned to them, ask for approval of a plan, and stop when you say so
- Optional [standards](docs/standards.md) for what a complete issue or page has
- GitHub: its issues come along, pull requests move theirs, and releases appear with their code
- REST API, signed webhooks, import and export, in English and Turkish

## Quickstart

Download [compose.yaml](compose.yaml) into an empty folder, then:

```sh
docker compose up -d
```

Open http://localhost:8080 and create the first account. It becomes the
administrator. There are also [binaries](docs/install.md#binary) for Linux, macOS
and Windows.

## Documentation

- [Installation](docs/install.md): reverse proxy, email, PostgreSQL, backups,
  upgrading
- [Configuration](docs/configuration.md): all settings
- [Agents and MCP](docs/agents.md): connect an agent and start work from an issue
- [API](docs/api.md)
- [Changelog](CHANGELOG.md)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems
[privately](SECURITY.md).

## License

[MIT](LICENSE)
