# Standards

Standards are optional and off by default. Without them, any issue can take any
status, and nothing is checked or marked.

A standard says what an issue of one type needs: headings with a text of their
own, such as "Steps to reproduce", and fields, such as the priority. Page
templates can require headings in the same way. A workspace has them under
Settings, Workspace, Standards; a project can follow it, replace the standard of
a type or go its own way with the switch.

A standard can ask for fields only and leave the text alone. It can also hold for
new issues only: tick "Only issues created from now on", and older ones are never
marked or held back.

- With standards on, an issue must be complete to leave the backlog or to go to
  an agent, and a page to be published. This holds in the app, the API and MCP.
  The app asks for what is missing and then makes the change. The form for a new
  issue asks before it creates one, and can put it into the backlog as it is.
- Turning them on changes no status. What is incomplete is marked and needs
  completing at its next status change. Turning them off removes the marks.
- While they are off, nothing is asked for, and new issues start empty.

## Start and due dates

The calendar and the timeline can place an issue only when it has dates. To have them on every
new issue, open Settings, your project, Standards, and turn on "New issues need a start and a
due date". Issues that are there already stay as they are, and nothing else is
asked for.

- A new issue without dates waits in the backlog until it has both. Start, due and
  a duration stand together in the form: choose "1 week", and the due date follows
  from the start, or from today. Both days count, so "1 day" starts and ends on
  the same day.
- Subtasks are left out, because they happen within the dates of their parent.
  The form offers those dates. To ask for them there too, give the type a standard.
- A sub-issue typed on the page of an epic opens the form when it needs dates.
- A copy counts as new, and so does an issue from a CSV file, which is marked but
  keeps its status. An issue that repeats gets its next dates by itself.
- Issues made while standards were off do not count as new when you turn them on
  again.

How an agent works with them is in [agents](agents.md#work-with-standards).
