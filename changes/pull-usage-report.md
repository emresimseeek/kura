### Added

- Add per-merged-pull-request token usage reporting by model and job kind (`build`, `review`, `review_changes`, `conflict`, `ci`, `merge`, `messages`, `lead_watch`, `other`) on **Reports**, `GET /api/v1/projects/{id}/usage/pulls`, and MCP `get_usage_report`, keeping standalone work (such as lead chat and lead watch) separate and noting runner 2.5.4 (`2026-12-28`) as the point from which resumed-chat counts hold.
