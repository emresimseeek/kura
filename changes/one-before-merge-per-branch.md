### Changed

- Queue at most one automatic `before_merge` update merge per repository and target branch at a time, picking the oldest-approved pull request and advancing when it merges or falls out (red check, conflict, `changes` verdict, hold, stop, refusal, close, or 60 minutes without progress). Held pull requests do not block the line, and explicit `merge_pull_request` calls may still update any pull request.
