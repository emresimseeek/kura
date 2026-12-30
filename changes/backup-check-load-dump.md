### Fixed

- The nightly backup check and `kura backup --check` now load PostgreSQL dumps into a temporary SQLite database in the data folder to check tables, constraints, and references, naming the affected table when a reference is broken.
- When disk space is too low or loading runs out of time, the backup check reports `unchecked` with `load` in `skipped` and the reason instead of `good`, notifies administrators, and does not repeat the load every hour for the same archive.
- The same nightly archive on disk and in the backup bucket is compared by checksum and loaded only once, and cleaning old nightly backups keeps the last archive that was proven by loading (or the previous `last_good` archive until one is loaded).
- Temporary folders from crashed backup checks are locked and cleaned up on the next check instead of waiting 24 hours, and cleaning and nightly backups run in their own background loop so a slow check does not delay reminders, lead watch, or planned work.
- Restoring on PostgreSQL now works in schemas with capital letters.
