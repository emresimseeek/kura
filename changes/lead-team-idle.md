### Added

- Tell a team's lead once when working agents have no running or startable job for 30 continuous minutes while planned work waits (blocked jobs, unassigned planned issues, or backlog issues in a planned release), naming the blockers holding the most issues and offering `team_idle_hold` on `update_project` to silence alerts with a reason and time; escalate to Needs you (without email) after 2 hours if nothing moves.
