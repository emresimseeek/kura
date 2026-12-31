### Added

- Add optional `repair_model` and `repair_effort` settings per agent (empty by default, also accepted on `propose_agent`, shown on the proposal card and accept dialog, and carried over on accept) so the first try of a `conflict` or `ci` job uses a cheaper choice and later unresolved or same-check tries for the same cause run with the normal choice, keeping repair state across requeues, limiting `repair_model` per model, and showing `choice_reason` (`repair` or `repair_after_fail`) on the issue Runs tab and Run screen.
