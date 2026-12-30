### Fixed

- In CI run responses over 32 KiB, non-failed jobs (such as passing, skipped, cancelled, or unfinished jobs) are now dropped and counted as non-failed jobs in `message` before failed steps are removed or failure logs are shrunk, and both the server and the runner cut oversized logs from the front so the end is kept.
