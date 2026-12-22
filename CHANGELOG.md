# Changelog

All notable changes are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow
[Semantic Versioning](https://semver.org/).

## [1.0.0] - Unreleased

### Added

- Projects with board, list, backlog, calendar and timeline views, epics,
  sprints, releases, custom fields, time tracking and saved filters.
- Issues with comments, attached files, links to other issues and to the web,
  history and a trash.
- Light and dark theme and a command palette.
- Choice of what cards and rows show, sorting on the board, subtasks nested in
  the list, filters remembered per project, and changes to a whole column.
- Project and workspace wikis with nested pages, templates, revisions and links
  between pages and issues.
- Standards, optional and off by default: required sections and fields that an
  issue has before it leaves the backlog or goes to an agent, and a page before
  it is published, with a count of what is incomplete.
- A start page for each workspace with what is next and what is due this week.
- One menu of actions for issues, by right click, long press or key, and
  keyboard shortcuts for issues, screens and the inbox, listed on `?`.
- Markdown editor with underline, tables, task lists, mentions, images that can
  be resized, code with colors and Mermaid diagrams.
- Search over issues, pages and comments.
- Email and password sign-in, email verification, optional Google and GitHub
  sign-in and optional two-factor sign-in.
- Workspace roles, invitations and limits to chosen projects.
- Public read-only projects.
- Notifications in the app and by email, live updates and a calendar feed.
- Burndown and velocity reports, status transition rules and recurring issues.
- Administration: users, workspaces, settings, audit log and system state.
- REST API, MCP server, scoped API keys, agent users and signed webhooks for
  issues, comments, mentions, pages, sprints and releases.
- Export to CSV, JSON and Markdown, and import from CSV and JSON.
- Backup, restore and nightly backups; command line account recovery.
- Nightly backups to any S3-compatible bucket, besides or instead of a folder;
  `kura backup --to s3`, `kura backup --list` and `kura restore --from s3`.
- English and Turkish interface.
- Files in the data folder or in any S3-compatible bucket, and
  `kura files copy` to move them.
- SQLite or PostgreSQL, one binary and a container image.

[1.0.0]: https://github.com/emresimseeek/kura/releases/tag/v1.0.0
