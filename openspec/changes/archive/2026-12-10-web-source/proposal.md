# Proposal

## Why

A person cites web pages beside their notes, but idxr has no copy of those
pages. A citation then depends on a site that changes or disappears, and the
notes corpus does not contain the page at all. Keeping a readable local copy
of each cited page lets a question cite the page next to a note, and keeps the
text when the site changes.

## What Changes

- Add `idxr web add <url>`, `idxr web remove <url>`, `idxr web sync`, and
  `idxr web status`.
- A managed `Web` folder inside the selected workspace holds one Markdown file
  per page, with the title and the final URL in a small header.
- A hidden state database in that folder records the seeds, the pages one
  level of same-host links found, the content hash, the final URL, and the
  last fetch. The seed list lives there, so deleting the folder or losing the
  state loses the list; the report says so. The indexer already skips hidden
  entries.
- Fetching follows redirects, reads `robots.txt`, makes one request at a
  time with the site's delay, sends a clear user agent, and stops at size and
  time limits. Pages are static HTML; no JavaScript is run.
- A fetch reaches only public addresses: a connection to a loopback, private,
  link-local, or metadata address is refused for the page, for `robots.txt`,
  and for every redirect target. No proxy and no cookies are used, and a URL
  that carries a user name or a password is refused.
- A built-in reader finds the main text, drops navigation and scripts, keeps
  the common Markdown structure, and rewrites relative links to absolute ones.
  Page text is escaped so Markdown reads it as text, and a page cannot forge
  its header or a link in the file.
- A page that is unchanged is not rewritten. A page that is gone is removed
  with its record. A page that fails temporarily keeps its file and records
  the error; the run continues. A page file adopted after a lost state is
  kept until its URL is fetched.
- `sync --dry-run` reports what would change and writes nothing.
- The list holds at most 1000 URLs, a URL is at most 2048 bytes, and one run
  writes at most 200 pages.

## Capabilities

### New Capabilities

- `web-source`: the page list, the managed folder and state, fetching rules,
  extraction, the file form, updates and removals, and the commands.

### Modified Capabilities

- `headless-commands`: `web` joins the non-interactive entry points, and its
  text form is a result on standard output; the "write nothing inside the
  folder" rule gains the managed-source exception, and a source command that
  sends no note to a model does not apply the egress refusal.
- `corpus-indexing`: the index rule "never write inside the indexed folder"
  gains the managed-source exception for the folder and its hidden state.

## Impact

- A new `internal/web` package: the state, the fetcher, the robots reader, the
  extractor, and the Markdown writer.
- `cmd/idxr/web.go`: the four subcommands, their help, and their JSON forms;
  `dispatch` gains `web`.
- The indexer needs no change: it reads Markdown and skips hidden entries; the
  `Web` folder is inside the workspace, which is the planned managed-source
  exception to "idxr writes nothing inside the indexed folder".
- Tests for the state, the fetcher, robots, extraction, the file form,
  updates, removals, the dry run, and the commands.
- The README section on sources, and `idxr web --help`.
- No new module: `golang.org/x/net/html` and its charset package are already
  dependencies.

Items 19 and 20 in the backlog plan the same managed folder and hidden state.
They are not built, so this change defines the pattern; those sources can
reuse it when they land.
