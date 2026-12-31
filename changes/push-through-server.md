### When you update

- Update your runners too. Kura now passes their pushes on itself, and a runner of an older version is told to update when it wants to push something that the updated server handed out; its commits stay on the runner until then. Jobs and actions that were handed out before the update finish as before.
- A reverse proxy in front of Kura has to allow requests as large as a push. With nginx set `client_max_body_size 2g`; a CDN such as Cloudflare limits a request to 100 MB on its smaller plans ([docs/install.md](docs/install.md#reverse-proxy)).
- Migration `0109` is new. It only adds a column and two tables, so on PostgreSQL `deploy/changeover.sh` can change over while the old version keeps serving.

### Security

- Runners no longer get a token that can write to a repository. A runner reads with a token that only reads and pushes to the Kura server, which lets through only the branch of that job or action and passes it on to GitHub.
