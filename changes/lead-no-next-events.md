### Added

- Record open agent issues that have had no next event for 30 minutes in `lead_no_next_events` during `SweepLeadWatch` (with one warning log line per new find and without waking anyone or showing them in the interface yet), plus a read-only check helper and skipped-by-default inspection test.
