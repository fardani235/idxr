# Backups

How the production database is backed up.

## Schedule

A full backup runs every night at two in the morning, UTC. An incremental
backup runs every hour between the full backups.

## Storage

Backups are encrypted and copied to a second region. Only the platform team
holds the keys to read them.

## Restore test

A restore is tested on the first Monday of every month. The test restores the
latest full backup into an empty database and compares row counts.

## How long backups are kept

Backups are kept for thirty-five days and then deleted. A backup under a
legal hold is kept until the hold ends.

## Ownership

The platform team owns backups. A failed backup pages the on-call engineer
as a severity two incident.
