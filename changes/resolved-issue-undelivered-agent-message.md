### Fixed

- When resolving an issue cancels a job with an unread `agent_message` (including when the assignee changes in the same update), Kura marks the message handled and tells the sender that the issue was resolved before it was read. A sender on a finished issue receives an inbox-only notice without starting a new job.
