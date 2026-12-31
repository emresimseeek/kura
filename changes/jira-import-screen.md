### Added

- Move a Jira project into Kura from one screen under Import and export (`/settings/w/<slug>/transfer/jira`), from connection and project selection through dry run, mapping, people matching, background progress, stop/resume, token replacement, and the final report.
- List saved import connections (without tokens) and workspace import runs (`GET /workspaces/{id}/import-connections`, `GET /workspaces/{id}/imports`, `GET /import-connections/{id}`), replace a connection token after verifying it against Jira (`PUT /import-connections/{id}/token`), and delete a connection (`DELETE /import-connections/{id}`).
