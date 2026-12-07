# Proposal

## Why

Retrieval returns the best passages by keyword rank, by cosine, or by a fusion
of the two. Three limits follow from that:

- **A long section can fill the prompt.** Six adjacent passages from one
  heading can outrank six different notes, so the answer sees one part of the
  corpus.
- **The order is not judged against the question.** Fusion ranks by two
  independent scores; neither looks at whether a passage actually answers the
  question.
- **A passage is shown alone.** The model and the source view see a window of
  text with its heading path, not the section it belongs to, so a passage that
  starts mid-argument is hard to use and hard to check.

## What Changes

- **Re-ranking, off by default.** When `search.rerank` is `on`, one extra call
  to the configured chat model scores the retrieved passages against the
  question and reorders them. It is bounded by a timeout and a candidate
  count; a failure, a timeout, or an unreadable answer keeps the fused order
  and adds a notice. The call is not counted in the answer's prompt cost.
- **Diversity, always on.** Before the prompt is filled, at most 2 passages
  from one section and 3 from one file are kept. The rest are set aside and
  reported in the search result's dropped set. The remaining candidates are
  ordered by maximal marginal relevance over their stored vectors, with the
  fused score as relevance, so near-duplicates give way to different material.
  When vectors are missing, the fused order stays.
- **Parent expansion, for display and the prompt.** The index stores each
  section, and each passage names its section. The source view opens the whole
  section and marks the cited passage; the prompt offers the section text,
  capped, instead of the bare passage when it fits. A section too large for the
  cap falls back to the passage.
- **A small, non-destructive schema change.** Version 4 adds a
  `chunk_sections` table and a section reference on each passage. The upgrade
  backfills both from the passages already stored; no file is read again and
  no vector is computed again.

Out of scope: a dedicated cross-encoder or a separate re-ranking endpoint, a
learned or fine-tuned ranker, per-question settings, section summaries,
changing how passages are chunked or embedded, and moving the citation or the
JSON citation to the section.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: passages name their section, the section text can be
  reconstructed, and retrieval applies section and file caps plus a diversity
  order.
- `configuration`: `search.rerank` is a setting, off by default.
- `cited-chat`: the source view opens the enclosing section and names it.
- `headless-commands`: the `ask` document reports whether re-ranking ran and
  why it fell back.

## Impact

- `internal/chunk`: a section ordinal on each passage, set for Markdown and
  for each PDF page.
- `internal/index`: the `chunk_sections` table, `chunks.section_id`, schema
  version 4 with a backfilling step, the section write path, and a method that
  reconstructs a section's text from its passages.
- `internal/search`: section and file caps, MMR ordering over stored vectors,
  and section fields on a hit.
- `internal/ask`: the re-ranking stage, the section text in the prompt, and
  the dropped set.
- `internal/config`, `internal/config/overlay.go`, `cmd/idxr/config.go`: the
  `search.rerank` setting, its flag, variable, show, set, and validation.
- `internal/tui`: the source view opens a section and marks the cited passage.
- `cmd/idxr/ask.go`: the document fields for re-ranking.
- `README.md`: the three behaviors and their limits.
- The stored passages and vectors are kept across the upgrade; only the
  section table and the reference are added and filled.
