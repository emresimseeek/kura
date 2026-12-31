### When you update

- Runners have to be 2.7.1: until then a job that may push waits and says so, and after a day the team lead hears of it; jobs that only read go on, and work handed out before the update finishes as before. A runner with automatic updates does it within a day; on others run `kura update` and restart it, or pull the new image of its container.
- A proxy in front of Kura has to let a push through: with nginx set `client_max_body_size 2g;`, and see [docs/install.md](docs/install.md#reverse-proxy) for proxies and CDNs with a fixed limit.
- Migration `0109` is new. It only adds columns and two tables, so on PostgreSQL `deploy/changeover.sh` can change over while the old version keeps serving.

### Security

- Runners no longer get a token that can write to a repository. A runner reads with a token that only reads and pushes to the Kura server, which lets through only the branch of that job or action and passes it on to GitHub.
