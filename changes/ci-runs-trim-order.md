### Fixed

- In CI run responses over 32 KiB, passing jobs are now dropped (with the count reported in `message`) before failed steps are removed or failure logs are shrunk, and both the server and the runner cut oversized logs from the front so the end is kept.
