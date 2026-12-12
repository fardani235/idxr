# Proposal

## Why

The prompt carries the last two answers. Each answer holds citation numbers
that were local to its turn, and the current prompt numbers its sources again
from 1. The model sees both sets and can decide that an earlier answer was
wrong when its `[1]` now points at a different passage.

Validation produced this in a three-turn conversation. Turn 1 asked for the
approved budget and cited `[1]` (the budget) and `[2]` (the decisions). Turn 2
asked about Priya's workstream; its sources were `[1]` (the risks) and `[2]`
(the team). The model then wrote: "I need to correct my earlier answer. I cited
sources 1 and 2 for the 2.4 million dollar budget and the 12 February 2026
approval, but neither source mentions a budget." The earlier answer was correct
for the source list of turn 1.

## What Changes

- Strip citation markers from the previous answers before they enter the
  prompt.
- Add one sentence to the system prompt: earlier turns are context, and their
  citation numbers belong to the source list of that turn, not to the sources
  given now.
- Keep the stored answer and the transcript unchanged. The user still sees the
  markers that were correct for that answer.

## Impact

- Affected capability: `cited-chat`.
- No configuration, storage, or command changes.
- The prompt is shorter by the markers. The retrieval query and the prompt
  budget are unchanged.
