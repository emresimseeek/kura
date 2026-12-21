=== 0 App overview
The app lets regulars order ahead and collect stamps. Current work is tracked
under {{stamps}} and {{deliv}}.

See {{page:Architecture}} and {{page:Releasing the app}}.

=== 1 Architecture
The app talks to one API. It keeps the menu and the last order on the phone.

```text
phone ──> API ──> shop database
            └──> payment provider
```

=== 2 Stamp ledger
Decision: stamps are rows, the balance is a sum. See {{ledger}}.

```sql
SELECT coalesce(sum(delta), 0) AS balance
FROM stamp_entries
WHERE account_id = ?;
```

Open points:

- [x] Corrections need a reason
- [ ] What happens to stamps when two accounts are merged

=== 1 Releasing the app
- [ ] All issues of the release are done or moved
- [ ] Try ordering on the slowest test phone ({{coldstart}} was found this way)
- [ ] Submit for store review on a Monday

| Store | Usual wait |
|---|---|
| iOS | 1 to 2 days |
| Android | a few hours |

=== 1 Ideas for later (draft)
Gift drinks ({{gift}}) and a widget ({{widget}}). Nothing is promised.
