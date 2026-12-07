# Design

## Context

See `proposal.md` for the motivation.

Retrieval today: `search.Engine.Search` runs keyword search and, when an
embedder is configured, vector search, fuses the two lists with reciprocal
rank fusion (`Fuse`), and returns the first `TopK` hits (6 by default) out of
`Candidates` (20). `internal/ask` turns the hits into `llm.Source` values and
fits them to the model's window with `llm.BuildPrompt`; the sources that fit
are the cited ones.

A passage is a `chunk.Chunk`: text, heading path, line or page range, and
character range. The index stores passages and vectors (schema version 3). It
does not store sections, even though the chunker knows them: a Markdown
section is `extract.Section` (heading path, byte range, code blocks), and a
PDF page is a section.

The source view reads the file from disk, through the folder root, and shows
the passage's lines or page. It already handles a file that changed since
indexing. `ask.New(searcher, chat)` builds the answering service; the two call
sites are `internal/tui/chat.go` and `cmd/idxr/ask.go`.

## Goals / Non-Goals

**Goals:**

- Store sections and let every passage name its section.
- Apply section and file caps and a diversity order before the prompt.
- Offer an optional, bounded re-ranking call.
- Show the enclosing section and offer its text to the prompt, while the
  citation stays the passage.

**Non-Goals:**

- A cross-encoder, a separate re-ranking model, or a learned ranker.
- Per-question settings.
- Section summaries.
- Changing chunk boundaries, embeddings, or the fusion rule.
- Moving the citation or the JSON citation to the section.

## Decisions

### Sections are stored, and passages name them

Schema version 4 adds:

```sql
CREATE TABLE chunk_sections(
  id           INTEGER PRIMARY KEY,
  file_id      INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  ordinal      INTEGER NOT NULL,
  heading_path TEXT NOT NULL DEFAULT '',
  first_line   INTEGER NOT NULL DEFAULT 0,
  last_line    INTEGER NOT NULL DEFAULT 0,
  page         INTEGER NOT NULL DEFAULT 0,
  char_start   INTEGER NOT NULL,
  char_end     INTEGER NOT NULL
);
CREATE INDEX chunk_sections_file ON chunk_sections(file_id, ordinal);

ALTER TABLE chunks ADD COLUMN section_id INTEGER
  REFERENCES chunk_sections(id) ON DELETE CASCADE;
CREATE INDEX chunks_section ON chunks(section_id, ordinal);
```

The table is named `chunk_sections`, not `sections`, because the migration,
session, and command tests create a fake `sections` table to exercise an
upgrade step; a real table of that name would collide with those nine
fixtures.

A Markdown section is one `extract.Section`; a PDF section is one page. A
section with no usable text has no chunks and no row. The chunker gains a
`Section int` field on `chunk.Chunk`: Markdown counts the non-empty sections
in order, and PDF uses the page number.

**A new index.** `baseSchema` and `Store.create` gain the same table, indexes,
and column, so a fresh file has them before the first run. The write path
inserts the section rows for a file, then its passages with the section id; on
a re-index it deletes the file's passages before its sections, so the cascade
never removes passages a later insert needs. The section's range is the union
of its passages' character ranges; its lines and page come from those
passages.

**An existing index.** Step 4 is **not destructive**: it creates the table and
the column, then walks each file's passages in ordinal order, starting a new
section when the heading path or the page changes, and fills the ranges from
the passages. Nothing is read from the corpus and no vector is computed again.

The test fixtures that build an old index from a current file must remove the
new objects, in this order:

```sql
DROP INDEX chunks_section;
ALTER TABLE chunks DROP COLUMN section_id;
DROP TABLE chunk_sections;
```

Dropping the table first would fire the cascade into `chunks` and empty the
fixture. `makeVersion1`, `makeVersion2`, and a new `makeVersion3` do this, or
the real step 4 fails on a table that is already there. The session and
command lifecycle tests that create their own fake `sections` table do not
need to change: the real table is `chunk_sections`.

The tests that pin the version and the step count are updated with it:
`TestVersion1IndexUpgradesInPlace`, `TestVersion2IndexUpgradesInPlace`,
`TestShippedMigrations`, `TestNewerIndexIsRefused` (the newer probe becomes
version 5, the build version 4), `internal/index/tokenizer_test.go`, and the
doctor's "this build uses" line.

Limitation: the backfill cannot tell two adjacent headings with the same path
apart, so it merges them. A file indexed after this change carries the exact
sections from the chunker; for an old file that was merged, the user touches
the file or rebuilds the index, because an unchanged file is skipped.

### Section text is reconstructed from passages

`Store.SectionText(ctx, id, maxRunes) (text string, complete bool, err error)`
reads the section's passages in order and appends each passage's text beyond
the overlap already written, using their character ranges. The result is the
section's text, with the overlap between adjacent passages counted once.
`complete` is false when the section is longer than `maxRunes`; it stops at the
cap. An over-cap section falls back to the passage, so the prompt is never
silently truncated.

The text is not stored twice: the passages already hold it, and the character
ranges make the joins exact.

### Hits carry their section

`index.Hit` gains the section id, heading path, line or page range, and
character range. `hitColumns` gains the section columns, so both the keyword
query and `HitsByID` (the vector hit loader) use a `LEFT JOIN chunk_sections`,
and `scanHit` reads them through `sql.NullInt64`/`sql.NullString`; a zero or
NULL section means "no section", which reaches the same fallback as an old
passage. `search.Hit` embeds it.

### Retrieval applies caps and MMR

After fusion, before the result is cut to `TopK`:

1. Walk the merged candidates in fused order and keep at most 2 per section
   and 3 per file. A passage with no section (a NULL or zero section id) is
   not grouped under the section cap: each counts alone, and the file cap
   still applies. A candidate over a cap is set aside in `Result.Dropped`.
2. Order the kept candidates by maximal marginal relevance: repeatedly take
   the candidate with the best `0.7 * relevance - 0.3 * maxSimilarity` to the
   ones already chosen. Relevance is the fused score normalized to 0..1 over
   the candidate set; when every score is equal, the fused order is kept.
   Similarity is the cosine clamped to 0..1, so a passage opposite in meaning
   is not rewarded. A candidate without a stored vector contributes similarity
   0; its fused rank still sets its relevance. If the vector read fails or a
   vector is unreadable, MMR is skipped and the fused order is kept; the
   search does not fail, as the damaged-vector test already requires. A tie is
   broken by fused rank, then chunk id.
3. Cut to `TopK`.

The default `Candidates` rises from 20 to 60, so the caps still have other
files to draw from when one file dominates the rankings. It is still a
bounded fetch from each ranking.

The caps are constants, not settings: they are the point of the change, and a
user who wants one section to dominate already has the source view.

Alternative: MMR before caps. Rejected: MMR would spend its diversity budget
on passages from the same section before the cap ever applied.

The over-cap passages are reported in `Result.Dropped`; `internal/ask` carries
them in the `Retrieved` event's dropped set. The budget-dropped count in the
document (`sources_dropped`) keeps its current meaning: passages the prompt
window left out. The two are different reasons and are not added together.

### The vector read for MMR is bounded

`Store.VectorsByID(ctx, ids []int64)` reads only the candidate vectors, in one
query, and builds a `*vec.Set` with the same quantization the index uses. The
existing `Store.Vectors` loads every vector, which is not acceptable per
question; the existing `ReadVectors` takes a contiguous range, not an id list.
Pairwise cosine for MMR is computed from the `Set` rows with `vec.Dequantize`;
the per-vector scale cancels in the cosine.

### Re-ranking is one bounded call, in `ask`

`search.rerank` is `off` or `on`, default `off`. When on and a chat model is
configured, `internal/ask` re-orders the `TopK` hits after retrieval and before
the prompt:

- one chat call with the question and the numbered passages, each cut to 600
  characters, asking for a JSON permutation of the numbers;
- a 2-minute timeout, because a cold local model can take longer than a warm
  one; the backend's own first-token allowance is longer, and a timeout falls
  back rather than blocking the question;
- a strict parse: every number once, within range;
- on any failure the fused order stays. `Outcome.Reranked` is true when the
  call ran successfully, whether or not the order changed; `Outcome.RerankNotice`
  is one of `timeout`, `failed`, or `unreadable`, and empty when the call ran
  or re-ranking is off. With re-ranking on and no chat model, it is treated as
  off: `Reranked` is false and the notice is empty.

The call happens after the diversity stage, so it orders what the caps and MMR
kept; it can change which sources fit the prompt, not which passages were
retrieved. Its cost is not part of the answer's prompt cost and is not
reported: it is bounded by the candidate count and the timeout.

### `ask` has options, and the reason stays a code

`ask.New` gains an options value:

```go
type Options struct {
    Rerank   bool
    Expander Expander
}
func New(searcher Searcher, chat llm.Chat, opts Options) *Service
```

`internal/tui/chat.go` and `cmd/idxr/ask.go` pass the setting and the engine.
`Outcome` carries `Reranked` and `RerankNotice`; the notice is a code, never a
backend sentence, so `ask` keeps its boundary rule. The command and the TUI
turn a code into a sentence with `safetext`.

Alternative: a notice string built in `ask`. Rejected: it would carry model
or network text into a screen, which the package's boundary rule forbids.

### The prompt uses the section; the citation stays the passage

`internal/ask` gains an optional `Expander`:

```go
type Expander interface {
    Section(ctx context.Context, h search.Hit) (text, locator, heading string, complete bool, err error)
}
```

`search.Engine` implements it with `Store.SectionText`, asked for 2000 runes.
A source with a complete section uses the section text, the section's locator,
and the section heading; a passage without a section, or a section over the
cap, falls back to the passage. The budget still decides how many sources fit,
so a large section can reduce the number of sources, which is the intended
trade.

The citation is not moved: `cmd/idxr/ask.go` keeps building it from the
passage, so `locator`, `first_line`, `last_line`, `page`, and `text` keep their
current meaning. The model sees the section, the user cites the passage, and
the source view opens the section with the passage marked.

### The source view opens the section

The source view still loads and scrolls the whole file. The header names the
section heading, and the body is scrolled to the marked passage, so a section
taller than the terminal still reads normally; `g` returns to the mark. For a
PDF it opens the page the passage belongs to, marks the passage's lines, and
states the page number. A stale file keeps today's behavior: the stored
passage is shown as it was indexed, with the stale notice.

`TestSourceViewGolden` pins `source_markdown.golden`,
`source_markdown_scrolled.golden`, and `source_pdf.golden`; the Markdown
screens change, and the PDF screen changes only if its header gains a section
name, which a page does not have. `TestStaleCitationIsDisclosed` uses inline
strings and changes only if the stale header changes.

### Reporting

- `ask --json` gains `reranked` and `rerank_notice`; both exist whether the
  setting is on or off.
- The TUI shows a short note when re-ranking fell back, built from the code.
- `README.md` states the caps, the MMR rule, the rerank timeout and fallback,
  the section text cap, that the citation stays the passage, and that
  `sources_dropped` counts only the budget drops.

## Risks / Trade-offs

- **The upgrade touches every passage.** It is one pass over `chunks` in one
  transaction; on a very large index it takes time, but it reads no file and
  computes no vector.
- **Duplicate adjacent headings.** The backfill merges them; a new index does
  not, and an old file must be touched or the index rebuilt.
- **MMR needs vectors and a wider candidate pool.** Missing vectors keep the
  fused order; `Candidates` rises from 20 to 60, a larger but still bounded
  fetch.
- **Re-ranking adds one model call.** Off by default, bounded, and it falls
  back to a working answer; a cold local model may time out at 2 minutes.
- **Section text can crowd the prompt.** Capped at 2000 runes and used only
  when complete, and the budget still applies.
- **Citations stay at the passage while the model reads the section.** The
  source view opens the section and marks the passage, so the two agree on the
  screen.

## Testing

- Chunker: section ordinals for Markdown and PDF, an empty section, and a
  split section.
- Schema: a version 3 index upgrades in place with files, passages, and
  vectors unchanged, sections filled, and the next run re-embeds nothing; a
  version 2 index takes steps 3 and 4; a version 1 index takes all steps; a
  newer index is refused. `makeVersion1`, `makeVersion2`, and `makeVersion3`
  drop the index, the column, and the table in that order, and
  `TestShippedMigrations`, `TestNewerIndexIsRefused`, and the doctor's build
  version are updated.
- Section text: overlap counted once, order, cap and `complete`, a passage
  with no section.
- Diversity: one section capped at 2, one file at 3 with another file in the
  wider pool, MMR prefers a different passage, all-equal scores, ties, no
  vectors, a damaged or unreadable vector read that keeps the fused order
  without failing the search, and the dropped set.
- Re-ranking: order change, unchanged order, timeout, parse failure, error,
  off, no chat model, the codes, and the document fields.
- Expansion: the prompt uses the section text and locator, fallback over the
  cap, a NULL section, the budget dropping, and the citation fields unchanged.
- TUI: source view opens the section for Markdown and PDF, marks the passage,
  names the heading, stale file, the rerank-fallback note, the three source
  goldens, and the program and rail goldens with their header waits.
- Configuration: default, `on`, an unknown value, flag, environment, overlay
  map, the pinned config rows, the README config and ask examples, and the
  placeholder unknown key in `config_test.go`.
- Verification: `gofmt`, `go vet`, build, `go test ./...`, end-to-end, race,
  and the OpenSpec validation.
