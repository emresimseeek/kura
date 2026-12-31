# Reading without an account

Kura can show single wiki pages, whole wikis, release notes and the issues of a project to people who
have no account. Each has its own switch, and each is off until a person switches it on. An update
never switches one on.

## Make one page public

1. Open the page and its menu ("…"), in the list of pages or above the page, and choose **Public
   page**. Only who manages the wiki sees the entry.
2. Choose **Sub-pages too** when the pages below are meant as well. The number says how many pages
   become readable.
3. Choose **Preview what visitors see**. The preview is what a visitor gets after the switch: links to
   pages that stay private already say that they need a sign-in.
4. Switch on **This page**. The public address appears below, with a button to copy it.

To end it, switch **This page** off in the same place. It takes effect at once.

- With **Sub-pages too**, a page that is added or moved below it later is public at once. An agent or
  an API key can add a new page there, but cannot move an existing page to where people without an
  account read it, whether below such a page or into a public wiki: a signed-in person does that. The
  dialog to move a page says so when the new place is public, and dragging a page there in the list
  asks first. The audit log keeps who made pages public by a move.
- A draft can be switched on. It is read once it is published. A draft or archived page between the
  switched page and a sub-page does not hide that sub-page, and is not read itself.
- Putting a page into the trash ends its switch, so that restoring it does not publish it again.
  Moving it to another wiki ends it too. A page that is restored or moved below a page with
  **Sub-pages too** is public like any other page there.
- Where only single pages are public, visitors do not learn what the wiki is called, or anything about
  its other pages.

## The switches

| What | Where the switch is | Who may change it | Public address |
|---|---|---|---|
| One page, with or without its sub-pages | The menu of the page, Public page | Who manages the wiki | `/public/spaces/<wiki ID>/pages/<page ID>` |
| The wiki of a project | Project settings, Access | Who manages the project | `/public/spaces/<wiki ID>` |
| The wiki of the workspace | Workspace settings, General | Owners and admins of the workspace | `/public/spaces/<wiki ID>` |
| Release notes | Project settings, Access | Who manages the project | `/public/<project ID>/releases` |
| The issues | Project settings, Access, Visibility "Public" | Who manages the project | `/public/<project ID>` |

The switches of pages, wikis and release notes can be changed only by a signed-in person, never
by an agent or with an API key. The settings show the public address once a switch is on.

A page is read without an account when its wiki is public, when it is switched on itself, or when a
page above it is switched on with its sub-pages.

**Switching a wiki off does not switch its pages off.** Pages with a switch of their own, and the
sub-pages it includes, stay public. Where there are such pages, switching the wiki off asks first and
names their number, and the settings say next to the switch how many pages are public by themselves,
with the way to the wiki. To end it for them, switch each one off in its menu.

## See it before you switch it on

Under each switch of a wiki and of release notes stands how much becomes readable, and a button that
opens the preview. The preview is what a visitor gets: the server works it out the same way as for
them, while the switch is still off. Read it, then switch on.

## What a visitor reads

- **Wiki:** published pages with their tree, text and the pictures and files shown in the text, the
  name of who edited a page last, and the text of each page as Markdown.
- **Single pages:** the same for those pages alone, without the name of the wiki.
- **Release notes:** released versions with name, date and notes, and each version as Markdown. When
  the project follows the releases of a repository, the notes of a version published there are public
  at once, without a step in Kura.

## What stays hidden

- Drafts, archived pages, the trash, comments, earlier versions, linked issues, and files that no
  public page shows.
- Planned and archived versions, the list of issues in a version, and notes that Kura drafted and
  nobody edited.
- A link to a private issue, page or file, and an issue key in a text, say only that signing in is
  needed, without title, status or file name. A line of a list that begins with a private issue
  becomes that notice as a whole.

**HTML pages are not filtered.** They are shown exactly as saved, in the same sandbox as for members.
Look at their links and comments before you switch a wiki or a page on.

A public page asks search engines not to list it. Somebody who read it can still have kept a copy:
switching off stops the reading from then on, not what was read before.

## Links

Each page that visitors can read carries the mark "Public" for members, on the page and, where only
single pages are public, in the list of pages. A wiki that is public as a whole carries the mark above
the list. The mark leads to the page as visitors see it. A visitor who opens a wiki, page or release
notes that are not public is offered the sign-in; the answer does not say whether something is there.

For programs, the routes are in [api.md](api.md).
