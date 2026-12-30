### Fixed

- Automatic updates no longer show an already-running or older version as ready to install on the System page or in the API, show when an update is running or being watched (with automatic rollback if unhealthy), reflect `installed`, `rolled-back`, and `failed` reports without waiting for the next check, and reuse the updater's newer successful release check for the version check time.
