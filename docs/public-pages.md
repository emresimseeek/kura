# Reading without an account

Kura can show wikis, release notes and the issues of a project to people who have no account. Each
has its own switch, and each is off until a person switches it on. An update never switches one on.

| What | Where the switch is | Who may change it | Public address |
|---|---|---|---|
| The wiki of a project | Project settings, Access | Who manages the project | `/public/spaces/<wiki ID>` |
| The wiki of the workspace | Workspace settings, General | Owners and admins of the workspace | `/public/spaces/<wiki ID>` |
| Release notes | Project settings, Access | Who manages the project | `/public/<project ID>/releases` |
| The issues | Project settings, Access, Visibility "Public" | Who manages the project | `/public/<project ID>` |

The switches of the wiki and of the release notes can be changed only by a signed-in person, never
by an agent or with an API key. The settings show the public address once a switch is on.

## See it before you switch it on

Under each switch of a wiki and of release notes stands how much becomes readable, and a button that
opens the preview. The preview is what a visitor gets: the server works it out the same way as for
them, while the switch is still off. Read it, then switch on.

## What a visitor reads

- **Wiki:** published pages with their tree, text and the pictures and files shown in the text, the
  name of who edited a page last, and the text of each page as Markdown.
- **Release notes:** released versions with name, date and notes, and each version as Markdown.

## What stays hidden

- Drafts, archived pages, the trash, comments, earlier versions, linked issues, and files that no
  public page shows.
- Planned and archived versions, the list of issues in a version, and notes that Kura drafted and
  nobody edited.
- A link to a private issue, page or file, and an issue key in a text, say only that signing in is
  needed, without title, status or file name. A line of a list that begins with a private issue
  becomes that notice as a whole.

**HTML pages are not filtered.** They are shown exactly as saved, in the same sandbox as for members.
Look at their links and comments before you switch a wiki on.

A public page asks search engines not to list it. Somebody who read it can still have kept a copy:
switching off stops the reading from then on, not what was read before.

## Links

A wiki that anyone can read carries the mark "Public" for its members, on the list of pages and on
each published page. It leads to the page as visitors see it. A visitor who opens a wiki or release
notes that are not public is offered the sign-in; the answer does not say whether something is there.

For programs, the routes are in [api.md](api.md).
