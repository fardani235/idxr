# Rollback

What to do when a release goes wrong.

## When to roll back

Roll back when the error rate stays above two percent for five minutes after
a release, or when checkout fails for any customer. Do not wait for a fix.

## How to roll back

Run `deployctl rollback` to redeploy the previous tag. The command takes
about four minutes and needs no approval.

```sh
deployctl rollback --to previous
```

## Database migrations

Migrations are forward only. A rollback never reverts a migration: schema
changes follow the expand and contract pattern, so the previous version runs
against the new schema.

## After a rollback

The release owner opens an incident note within one hour and pauses the
release schedule until the cause is known.
