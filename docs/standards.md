# Standards

Standards are optional and off by default. Without them, any issue can take any
status, and nothing is checked or marked.

A standard says what an issue of one type needs: headings with a text of their
own, such as "Steps to reproduce", and fields, such as the priority. Page
templates can require headings in the same way. A workspace has them under
Settings, Workspace, Standards; a project can follow it, replace the standard of
a type or go its own way with the switch.

- With standards on, an issue must be complete to leave the backlog or to go to
  an agent, and a page to be published. This holds in the app, the API and MCP.
  The app asks for what is missing and then makes the change.
- Turning them on changes no status. What is incomplete is marked and needs
  completing at its next status change. Turning them off removes the marks.
- While they are off, nothing is asked for, and new issues start empty.

How an agent works with them is in [agents](agents.md#work-with-standards).
