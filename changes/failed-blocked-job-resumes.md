### Fixed

- Queue a waiting `resume` job (moving non-exempt undelivered inputs to it and suppressing `agent.job_failed`, `lead_stuck`, and `child_failed` notices) when a job ends `failed` or `time` on an issue with a holding blocker, while keeping the ended job `failed` with its original text and leaving stopped/canceled jobs and failures with undelivered no-blocker inputs alone.
