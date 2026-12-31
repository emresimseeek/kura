### When you update

- Migration `0108` is new. It only adds two columns and a table, filled from the jobs there are, so on PostgreSQL `deploy/changeover.sh` can change over while the old version keeps serving.
- Update your runners and builders to 2.7.1 too: the homes of jobs on text from outside are made by them. Older ones keep one home per project.

### Security

- A job on text from outside has its own home, session folder and build home, shared with the other such jobs of its issue only. Reviews and builds of a branch that it wrote run there too, with the same narrowed access. Its builds start with cold caches.
- Such a job does not run with OpenCode, which keeps the sign-in and all transcripts in one database. It waits and says so; give the agent another program.
