### Added

- Add optional `repair_model` and `repair_effort` settings per agent (empty by default, also accepted on `propose_agent` and carried over on accept) so the first try of a `conflict` or `ci` job uses a cheaper choice and later or consecutive tries for the same cause run with the normal choice, showing `choice_reason` (`repair` or `repair_after_fail`) on the job.
