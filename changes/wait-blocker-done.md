### Fixed

- In projects with `agents_stack` enabled, when a job ends without a pull request (`done`, `failed`, or `time`) while its blocker has an open green pull request, Kura queues a `resume` job waiting for the blocker to finish instead of restarting on that green pull request or stopping silently.
