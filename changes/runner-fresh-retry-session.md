### Fixed

- Clear the saved session on the runner when it takes over leftover local state for a new attempt of the same job whose server-sent session is empty (for example after retrying a waiting job with `fresh`), while keeping the session when the same attempt is handed out again.
