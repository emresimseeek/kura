### Fixed

- Merge wake and stuck-work sweeps now page through all matching rows (200 per page using keyset cursors) and stop when the context ends, so 200 or more unchanged holds or stuck events no longer keep later retries and resolutions from running.
