### Fixed

- Allow Antigravity and OpenCode ACP permission checks to read files inside the job worktree when the tool passes `Path` (capital `P`), a `file://` URI, or omits fields from a `ToolCallUpdate`, while keeping paths outside the worktree (including `file:///...` URIs) refused.
- Do not end an issue job silently as `done` right after a refused permission without a code change, comment, handover, question, or review verdict: fail it, retry once with the refusal reason, and notify the lead (or Needs you) if it stops on a refused permission again.
