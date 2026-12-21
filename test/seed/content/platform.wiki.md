=== 0 Platform notes
Start with {{page:Runbooks}} when something is on fire.

=== 1 Runbooks
One page per failure. Keep them short enough to read at three in the morning.

=== 2 Database switch
Issue: {{cutover}}. Rehearsed in {{rehearsal}}.

```sh
# 1. make the shop read only
shopctl readonly on
# 2. copy the last changes and compare counts
shopctl db sync --verify
# 3. point the app at the new server
shopctl db use new
```

- [ ] Backup restored and checked
- [ ] Billing job stopped
- [ ] Rollback command ready in a second terminal

=== 2 Disk is full
1. Find the large folder
2. Rotate logs, never delete the database folder
3. Write down what filled it. Last time: {{disk}}

=== 1 Services
| Service | Runs on | Owner |
|---|---|---|
| Shop | two web servers | Deniz |
| App API | one web server | Idris |
| Mail worker | the job server | Deniz |

=== 1 Incident template (draft)
## What happened

## How we noticed

## What we change
- [ ]
