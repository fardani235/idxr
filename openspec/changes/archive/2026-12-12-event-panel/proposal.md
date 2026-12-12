# Proposal

## Why

Pressing `ctrl+r` several times fills the transcript with indexing summaries
that say the same thing. Each run appends a notice exchange: "Indexed ... 0
read, 6 unchanged, 0 removed", and sometimes an embedding or tidy line. The
transcript is for questions and answers, so the repeats push the conversation
out of view.

## What Changes

- Keep the indexing summary, settings notes, and backend notes in a docked
  event panel instead of the transcript.
- Hide the panel by default. `ctrl+x` hides and shows it.
- While it is hidden, the hint row shows how many events are unread.
- Keep a session disclosure, such as "this conversation is kept" or "the
  answer was not saved", in the transcript, because it belongs to that answer.

## Impact

- Affected capability: `cited-chat`.
- No configuration, storage, or command changes.
- The transcript no longer holds the tool's run summaries. The event panel
  holds the newest ones and says how many earlier lines it does not show.
