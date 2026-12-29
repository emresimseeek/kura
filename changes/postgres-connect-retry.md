### Fixed

- Opening a new PostgreSQL connection now retries transient DNS lookup and dial failures for up to one second before failing. If the database is still unreachable, the API returns 503 `database_unavailable` with a `Retry-After` header (and MCP tools return the same code and message), logs the error on the server, and does not open an automated error issue. Wrong passwords, unknown databases, TLS failures, lost queries, and errors from other hosts are unchanged.
