# Postmortem: the March checkout outage

## Summary

On the fourteenth of March checkout failed for all customers for forty-seven
minutes. It was a severity one incident.

## Cause

The outage was caused by an expired TLS certificate on the payments gateway.
The renewal job had been failing silently for three weeks.

## Timeline

The first page arrived at 09:12. The primary engineer acknowledged it in four
minutes. A rollback of the morning release was tried first and changed
nothing, which cost twelve minutes.

## What went well

Paging and escalation worked as written. Customer support had a status page
update out within ten minutes.

## Actions

Certificate expiry now raises an alert thirty days ahead. The renewal job
reports a failure to the on-call channel. The rollback guide says to check
certificates before rolling back.
