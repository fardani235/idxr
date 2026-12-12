# Design

## The history is context, not evidence

The source numbers in a prompt are resolved against the sources of that
prompt. The history answers were written against an earlier source list, and
the current prompt numbers its sources again from 1. Carrying the old markers
invites the model to audit an earlier answer against the wrong list. The answer
text is still useful for a follow-up; the numbers are not.

## Removing the markers

`llm.BuildMessages` removes bracketed numbers such as `[1]`, `[2]`, and
`[1, 2]` from each previous answer before it adds the answer as an assistant
turn, and tidies the space left before punctuation. The stored answer is not
changed, so the transcript and `sessions.db` keep it.

## A second guard in the system prompt

The system prompt gains one sentence: earlier turns are context, and their
citation numbers belong to the sources of that turn, not to the sources given
now. A model that still sees a number in prose then knows it is not current.

## What is not changed

- The previous questions still feed the retrieval query.
- The last two exchanges are still in the prompt.
- A genuine correction is still possible when an answer's content conflicts
  with the current sources. Only the stale numbers are removed.

## Risks

A previous answer that quotes a bracketed number in code or in quoted text
loses it. The history is context, and the current answer is what is cited, so
the trade-off is accepted. Renumbering is not possible: the earlier sources
are not in the prompt.
