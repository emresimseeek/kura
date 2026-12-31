### Fixed

- When reassigning an issue cancels an agent's queued `agent_message` job and no open non-`review`, non-`merge` job can take the unread message (for example when the new assignee only holds a `review` or `merge` job, has no open job, or the issue moves to a person or nobody), Kura marks the input handled and notifies the sender why instead of leaving it stranded.
