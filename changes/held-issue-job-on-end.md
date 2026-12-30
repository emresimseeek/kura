### Fixed

- Queue a job when a runner job ends for each open issue it gave itself or claimed beside its own, waiting for blockers, free slots, limits, and quiet hours, honoring project approval rules, skipping issues that are in backlog, in review, stopped, waiting, or from outside (and jobs that were stopped, paused, or worked on outside text), and running at most once until someone else changes or writes on the issue.
