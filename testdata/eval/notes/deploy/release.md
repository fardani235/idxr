# Release process

How a change reaches production.

## Schedule

We release on Tuesday and Thursday mornings. Nothing is released on a Friday
or on the day before a public holiday.

## Freeze

There is a release freeze in the last week of every quarter. Only a fix for
an open incident may be released during the freeze.

## Canary

Every release starts as a canary that takes five percent of the traffic for
thirty minutes. The release continues to all traffic when the canary error
rate stays level with the previous version.

## Approvals

A release needs two reviewers on the change and a green build. The release
owner for the day presses the button.

## Announcements

The release owner posts the change list in the engineering channel before
the canary starts and again when the release is complete.
