### Security

- Long texts are prepared for visitors without an account, on public wiki pages, release notes and public boards, in time that grows with their length. The work ends when the reader leaves or the server stops, and only a few texts are prepared at once, after which the answer is `busy`.
- A link or address longer than 8192 bytes reads as `Sign in to view` for visitors.
- One request for a public page shows files of at most 10 other pages, and a long list of public release notes ends early and is read on with the next request, so that one request cannot take all memory.
