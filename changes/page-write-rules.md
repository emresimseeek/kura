### Security

- Only a signed-in person moves an existing page to where it becomes readable without an account,
  below a page that is public with its sub-pages or into a public wiki. Agents and API keys can
  still create new pages there. The audit log records a move by a person that makes pages public.
- An API key without the right to delete keeps an attached file whose text it uses with `file_id`.
