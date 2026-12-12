# Proposal

## Why

The terminal reports the mouse wheel as Up and Down arrow keys when the
alternate screen is on and the tool does not enable mouse reporting. The
question field uses Up and Down to recall earlier questions, so a wheel turn
recalls a question instead of scrolling the page. That surprises a person who
is reading a long answer.

## What Changes

- Enable mouse reporting for the terminal screen (cell motion).
- Handle a wheel message as a scroll: the transcript in the chat, and the
  source text in the source view.
- Keep the wheel out of the question field, so it never recalls a question.

## Impact

- Affected capability: `cited-chat`.
- No configuration, storage, or command changes.
- The terminal now captures the mouse, so selecting text with the mouse needs
  the terminal's bypass key, usually Shift. The tool's own copy keys still
  work.
