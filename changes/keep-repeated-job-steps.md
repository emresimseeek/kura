### Fixed

- Continue job step numbering from the server's `next_seq` when a repeated attempt starts without local state or with state behind the server, so steps are no longer dropped silently. Requires both server and runner 2.6.2 or newer; conflicting dropped steps log a warning without titles or bodies.
