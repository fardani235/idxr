# Design

## Context

See `proposal.md` for the motivation. Search currently runs keyword and vector
retrieval, merges them with reciprocal rank fusion, then applies section and
file caps and maximal marginal relevance. The result exposes `Hits`, `Dropped`,
and `Candidates`; `internal/ask` re-ranks `Candidates` before applying the caps
again.

Files are compared by path and by the raw file `content_hash` in the index.
Copies of one document in DOCX, EPUB, Markdown, or PDF have different bytes and
different chunk boundaries, so the raw hash cannot identify them. The index
schema is version 5. Existing migration steps add tables and columns without
discarding stored chunks or vectors.

## Goals / Non-Goals

**Goals:**

- Suppress candidates from near-identical files before the candidate list is
  exposed, before the section and file caps, before diversity ordering, and
  before optional re-ranking.
- Work on keyword-only indexes with no stored vectors.
- Bound search-time work: compare compact file sketches, not full file text.
- Upgrade existing indexes without reading the folder again or re-embedding.
- Keep the existing `hits` and `dropped` document shapes in every transport.

**Non-Goals:**

- Deduplicate passages within one file beyond the existing section and file
  caps and diversity order.
- Group translations, revisions with substantial changes, or files that only
  share a template.
- Remove duplicate files from the folder or the index, or change their
  citations.
- Add a configuration setting for duplicate detection in this change.

## Decisions

### Store a bounded MinHash sketch per indexed file

The index gains a `file_fingerprints` table keyed by file id, with the token
count and a fixed-size MinHash signature of the file's normalized text. The
normalization keeps Unicode letters and digits, folds case, and drops
punctuation and whitespace. A 5-token shingle set is built from the file's
passages in order. The sketch uses 128 deterministic 64-bit hash functions.
Files with fewer than 100 tokens are not sketched, so short notes and headings
cannot match each other.

MinHash was chosen over comparing full text at search time because it keeps
search work bounded by the number of candidate files and not by corpus size.
It was chosen over embedding similarity because duplicate suppression must work
when the index has no vectors. It was chosen over a normalized text hash
because the same document in different formats has small formatting and
boundary differences.

The sketch is written in the same per-file transaction as the file's passages
and deleted with the file by the existing foreign-key cascade. A missing sketch
means the file is not grouped.

### Add a non-destructive schema version 6

Schema version 6 adds the `file_fingerprints` table and fills it during the
upgrade from stored chunk text. The migration reads no folder and computes no
embeddings. A failed step leaves the index at version 5, as existing migration
rules require. Files are re-sketched when their passages are rewritten on a
later indexing run.

### Suppress duplicate files after fusion and before candidates are exposed

After `Fuse`, search orders the unique candidate files by their highest-ranked
candidate and loads sketches for them. When candidates have equal rank, prefer
a file outside the managed source folders (`Web`, `Google Docs`, `Drive PDFs`,
and `Database`), then compare paths lexicographically.

The first ungrouped file with a sketch in that order becomes a group
representative. Every later ungrouped file with a sketch whose estimated
Jaccard similarity to that representative is at least 0.80 joins the group.
A file joins only when it is similar to the representative, never through a
chain through another member. The representative is therefore the file with
the highest-ranked candidate in the group, and files that are similar only to
a non-representative file stay separate.

Candidates from non-representative files are removed from the working list and
added to the dropped result. The remaining list feeds `diversify`,
`Result.Candidates`, and therefore optional re-ranking. Dropped candidates from
suppression and from the section and file caps are merged by original fused
rank so the dropped set stays in rank order.

A filter that names one file leaves only that file in the candidate set, so
grouping cannot suppress the selected copy. A file whose sketch is missing is
kept and is never used to suppress another file.

### Use fixed constants

The shingle size, minimum token count, sketch size, and similarity threshold
are fixed constants, matching the existing fixed caps and relevance rules.
They are not configuration settings in this change. If real corpora show a
need to tune them, that can become a later change with its own specification.

## Risks / Trade-offs

- **A near-duplicate revision may be grouped with the original.** → Use a high
  similarity threshold and a minimum token count. Suppressed copies remain in
  the dropped set, so the information is still visible in search results.
- **A chain of similar files could group unrelated files.** → Group only by
  similarity to the chosen representative, never by connected components. A
  file that is similar only to a non-representative member stays separate.
- **MinHash approximation can miss or misjudge a pair near the threshold.** →
  Use 128 hashes to reduce variance and test both identical-format copies and
  different-format copies. A missed group leaves the old behavior, not a wrong
  citation.
- **Existing large indexes pay a one-time upgrade cost.** → The migration reads
  stored chunk text only, with no folder reads or embedding calls. A failed
  migration leaves the old index usable at its previous version.
- **The representative can be a generated copy when it ranks higher.** → The
  rule follows relevance first. A later change can add an explicit source
  preference setting if users want generated copies always behind originals.
- **Schema version 6 makes older builds refuse the index.** → Existing
  migration behavior already refuses newer indexes safely instead of
  corrupting them. Users run an indexing command to upgrade, or remove the
  index to rebuild.

## Migration Plan

Raise `SchemaVersion` to `"6"` and add one non-destructive migration step that
creates `file_fingerprints` and fills it from stored passages. Update schema
version assertions in tests and the migration documentation. No configuration
or transport document change is required; the existing `dropped` list carries
suppressed candidates.

A rollback to the previous build makes it report the index as written by a
newer build. Removing the index and indexing again rebuilds it with the older
schema.

## Implementation Decisions

Decisions taken during implementation where the design left a choice open.

- **Sketch input.** A file's passages are joined into one token stream using
  their character ranges, so the overlap between adjacent passages is hashed
  once and the sketch does not depend on chunk boundaries. A passage on
  another page or chapter, or whose text does not fill its range, starts a
  new token. Indexing and the version 6 migration share this code, and the
  migrated sketches equal the indexed ones byte for byte.
- **Normalization.** Text is NFKC-normalized (ligatures, full-width forms,
  composed accents) and lower-cased. Normalization streams across passage
  joins, so a base character and its combining mark split at a chunk boundary
  normalize together. Combining marks written on a letter stay in its token.
  In scripts written without spaces (Han, Hiragana, Katakana, Thai, Lao,
  Khmer) each letter is one token and counts as half a word toward the
  100-word minimum, so a long document in those scripts is sketched and a
  short note is not. A letter from another script that directly follows one
  of these letters starts a new token, and digits of these scripts are one
  run of digits.
- **Hash family.** Each shingle is hashed once with a full 64-bit mix; the
  128 functions are `(h ^ seed_i) * odd_i` over fixed splitmix64 constants.
  This is about three times faster than a full mix per function. A
  statistical test checks that the estimate is unbiased and has binomial
  variance, and a pinned test detects any change to the hash rules.
- **Threshold.** Near-identical means at least 103 of 128 equal minimums
  (0.80 × 128 rounded up).
- **Sketch version.** Each row stores a sketch version. A row of another
  version, size, or column type is treated as missing, so a later change of
  the rules cannot compare incompatible sketches, and a damaged row cannot
  fail a search.
- **Write lock.** The sketch is computed before the per-file transaction
  begins, so hashing does not hold the write lock.
- **Read failure.** If the sketches cannot be read, every candidate is kept
  and the search proceeds, matching how the diversity order treats
  unreadable vectors. Only an ended context is an error.
- **Result shape.** `search.Result` gains `Duplicates`, the suppressed
  passages in fused order, which are also in `Dropped`. When re-ranking
  re-applies the caps, `internal/ask` sets `Dropped` to the passages the caps
  set aside, in re-ranked order, followed by `Duplicates` in fused order.
- **Equal rank.** Rank is the fused score. Equal scores prefer a file outside
  `Web`, `Google Docs`, `Drive PDFs`, and `Database`, judged by the first
  path component (case-sensitive, using the constants of those packages),
  then the lexicographically smaller path.
- **Templates.** Files of at least 100 words made from one template, which
  differ in only a few words, are near-identical by these rules and are
  grouped. An existing diversity test fixture built that way was given
  distinct texts per file.
- **Pre-existing table.** A version 5 index that already holds a hand-made
  `file_fingerprints` table fails the upgrade and is left at version 5;
  the table is not silently adopted.
