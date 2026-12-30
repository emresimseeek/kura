### Fixed

- Moving an issue to review while the reviewer agent already has another open job on the issue (such as a message or merge job) now notes the owed review in `next` and automatically starts one review job for the current head after that job (and any follow-up job of the same agent) ends, however it ends.
