# Design

## Context

- The tool has no fetcher. `golang.org/x/net` is a direct dependency and
  includes `html` and `html/charset`, so parsing and decoding need no new
  module. `golang.org/x/text` provides the accent fold; it is an indirect
  dependency today and becomes a direct one, which moves its line in `go.mod`.
- `internal/mail` is the implemented managed source: a folder, a hidden state
  database with a version, a run record, recorded paths, and incremental work.
  Google Docs and PostgreSQL are planned but not built; this change defines
  the managed-source pattern those two can reuse.
- The indexer reads Markdown and skips hidden entries. A managed `Web` folder
  inside the workspace is the planned exception to "idxr writes nothing inside
  the indexed folder": the source writes only its own folder and state, and
  the cache, configuration, and state directories stay outside.
- A workspace is a name and a resolved folder. A folder given for one run is
  not a workspace and has no managed source.

## Goals / Non-Goals

**Goals:**

- Keep a readable local copy of each cited page, with its title and URL.
- Fetch the seed and one level of same-host links, politely.
- Rewrite only what changed, remove what is gone, and never remove a file the
  state did not record.
- Work without JavaScript and report a page whose text it cannot see.

**Non-Goals:**

- A crawler, a sitemap reader, or a depth beyond one.
- Authentication, paywalls, cookies, or a logged-in session.
- JavaScript rendering, images, video, or PDF download.
- Indexing automatically. `web sync` writes files; `idxr index` reads them.
- A full readability engine. A small, deterministic reader is enough.

## Decisions

### The folder and the state

`<workspace>/Web` holds the pages. Its state is `.idxr-web.db`, hidden: SQLite
through `modernc.org/sqlite`, a rollback journal rather than a write-ahead log
(so a read-only `status` needs no shared-memory file), busy timeout, foreign
keys on, mode 0600 in a folder created 0700. The walker skips every hidden
name, so the database, its journal, the lock, and a damaged copy are never
indexed.

The state is treated as untrusted, as the mail state is: the schema objects are
checked before use, and a damaged file is moved to
`.idxr-web.db.damaged-<stamp>` and reported, then a new state is made. A state
of a newer version is refused and named, never rewritten. Because the seed list
lives only in the state, a damaged state loses the added URLs; the run says so,
and the README says so.

```sql
meta(key TEXT PRIMARY KEY, value TEXT NOT NULL)   -- version, last_sync_ns, last_error
seeds(url TEXT PRIMARY KEY, added_ns INTEGER NOT NULL, page TEXT,
      status INTEGER NOT NULL, error TEXT NOT NULL, attempted_ns INTEGER NOT NULL)
pages(url TEXT PRIMARY KEY, file TEXT NOT NULL, title TEXT NOT NULL,
      body_hash TEXT NOT NULL, etag TEXT NOT NULL, last_modified TEXT NOT NULL,
      fetched_ns INTEGER NOT NULL, size INTEGER NOT NULL, mtime_ns INTEGER NOT NULL,
      status INTEGER NOT NULL, error TEXT NOT NULL)
links(seed TEXT NOT NULL REFERENCES seeds(url) ON DELETE CASCADE,
      url TEXT NOT NULL, final_url TEXT NOT NULL, status INTEGER NOT NULL,
      error TEXT NOT NULL, PRIMARY KEY(seed, url))
```

`pages.url` is the final URL. `seeds.page` is the final URL of the seed's own
page, so two seeds whose redirects end at one page share one row and one file.
`links.url` is the link as found; `links.final_url` is filled after its fetch.
A link row exists before the page row, so a link whose first fetch failed is
retried. A page is kept when a seed names it or a link's final URL is it.

A lock file, `.idxr-web.lock`, is taken by `add`, `remove`, and `sync`, not by
`status` or `--dry-run`. It is an exclusive, non-blocking advisory lock; the
index instead waits for its writer. A second writer exits 1 with "another web
command is writing". A sync with no `Web` folder and no state creates neither;
it reports that there is nothing to sync.

The state is version 1. A run that creates a new state sets a `rebuilt` flag.
The removal pass considers only pages the state held at the start of the run,
and a `rebuilt` run removes no page. Without that rule, a lost state would
adopt every page and then remove every page in the same run.

### Ownership of files

The tool writes only names it generates: `<slug>-<eight hex>.md`, and hidden
`.tmp-*` files that are renamed into place. It removes only a path the state
records. A generated name the state does not hold is adopted only when its
first lines name a URL and its name is exactly the name that URL would
generate; any other file in `Web` is left alone, never overwritten, and named
once in the run report.

This permits a `Web` folder the user already has, and it permits a lost state
without deleting a file the tool did not write.

### Seeds, links, and order

`web add` records a seed and writes nothing else. A sync fetches seeds in the
order they were added. From a seed's main text it takes the links whose host
equals the final URL's host, resolves them against the final URL, drops the
fragment, keeps only http and https, and lowercases the host. Links are taken
in document order, at most 50 per seed; pages are fetched in seed order, at
most 200 per run. The count considered and the count dropped are in the
summary.

A link row is written when the link is found, before its page is fetched. A
seed's rows are replaced in one transaction only after its fetch, extraction,
and page writes succeed. A seed that fails, is disallowed, or is skipped keeps
its previous rows. A seed that answers 304 keeps its rows, and the linked pages
are still fetched from them.

### Fetching

One `net/http` client, a 30-second timeout, and a `CheckRedirect` that applies
the same scheme and robots rules to every target and stops after five
redirects. The user agent is `idxr/<version> (+local archive)`. Only
`text/html` and `application/xhtml+xml` are pages.

`robots.txt` is fetched once per host per run and cached. The reader takes the
`idxr` group when there is one, otherwise `*`, and applies the longest matching
`Allow` or `Disallow`. A 404 allows everything. A 401 or 403 refuses the host
for the run: a protected `robots.txt` is not permission. A 5xx skips the host.
In every refusal the pages already held are kept. A `Crawl-delay` is obeyed up
to ten seconds; otherwise the wait is one second. Requests are serialized
globally, one at a time.

The body is read through a counter that stops at 5 MiB, and the parse stops at
200,000 nodes. A page past a limit is a problem and keeps its old file. The
5 MiB is the bytes read, not only the declared length.

Conditional requests send the recorded `ETag` and `Last-Modified`; a 304 is an
unchanged page, subject to the file check below.

### Extraction

The body is decoded with the declared character set via `x/net/html/charset`,
then parsed. Scripts, styles, `noscript`, forms, `iframe`, `svg`, and nodes
with `hidden` or `aria-hidden` are removed. The main text is, in order: an
`article`, a `main`, a `[role=main]`, or the candidate with the highest text
length minus its link text length.

The writer handles headings, paragraphs, lists, quotes, `pre` and code, tables,
links, emphasis, line breaks, and images as their alt text and absolute URL.
Unknown elements contribute their text. The title is `title`, then the first
heading, then the URL; it is one line, control characters are removed, and it
is at most 200 characters.

No JavaScript runs. A page whose main text is empty after the scripts are
removed is reported and not written; its old file is kept. The mail HTML
converter is a text-only tokenizer for mail bodies; the web reader does not
reuse it because this form keeps structure, but the same hostile-input bounds
apply through the byte and node limits.

### The file form

```
# Title

Source: https://example.com/final

<body>
```

There is no fetched time in the file; it would rewrite an unchanged page. The
name is a slug of the title: accents folded to ASCII, lowercase letters,
digits, and hyphens, at most 60 characters; an empty slug becomes `page`. The
eight hex digits are the first of the SHA-256 of the normalized final URL.
`Café` becomes `cafe-<hash>.md`, and a title in a script without ASCII letters
becomes `page-<hash>.md`. A title change renames the file and removes the old
one.

Writes go to a hidden `.tmp-*` file in the same folder, are renamed into
place, and are mode 0600. A leftover temporary file from an interrupted run is
removed at the start of the next sync.

### Updates and removals

`body_hash` is the SHA-256 of the Markdown body. The state also records the
file size and modification time. A page is skipped only when the body, the
title, and the file agree; a file that was edited or deleted is written again.

A page that answers 404 or 410 is removed with its file and record. A page
that the state held at the start of the run and that no seed and no link keeps
is removed; a `rebuilt` run removes none. A page that answers 429, 403, a 5xx,
or times out, or that is disallowed, keeps its old file and records the error.
Only a path in the state is ever removed, and every path is checked against
`Web` through `os.Root`.

`--dry-run` fetches and extracts as a normal sync does, reports the additions,
updates, and removals, and writes no file, no row, no folder, and no lock.

### The commands

```
idxr web add <url> [--workspace NAME] [--json]
idxr web remove <url> [--workspace NAME] [--json]
idxr web sync [--dry-run] [--workspace NAME] [--json]
idxr web status [--workspace NAME] [--json]
```

The commands do not use `session.Open`: that applies the model egress rule and
opens or upgrades the index, and `web` does neither. They load the
configuration, lay the workspace selection over it, resolve the workspace's
folder, and run `session.CheckFolder`. They create no index and build no model
client. A remote model without confirmation does not stop `web`, because no
note is sent to a model. `IDXR_FOLDER` is not used; the workspace folder is the
one. A positional argument is a usage error.

`add` validates the URL, records the seed, and reports a duplicate as a note,
not an error; a URL already kept as a link becomes a seed. `remove` removes a
seed and its links; a URL that is not a seed is an error. `sync` prints its
summary on standard output, with progress and one line per problem on standard
error. `status` opens the state read-only, creates nothing, and prints the
seeds, the page count, the last sync, and the last error.

Every JSON document carries `version`, `command`, `action`, `ok`, `folder`,
`problems`, and `error` (this run's failure). `sync` adds `fetched`,
`unchanged`, `written`, `removed`, `considered`, `dropped`, and `dry_run`; `status` adds `seeds`,
`pages`, `last_sync`, and `last_error`; `add` and `remove` add `seeds` and
`pages`.

The statuses are 0 when the command completes, 1 when the configuration,
workspace, folder, state, or lock cannot be used, and 2 on a usage error. A
page error keeps status 0, as an index run treats a file it cannot read.

`web` joins the command names in the help, and a folder named `web` is written
as `./web`.

## Risks / Trade-offs

- **Extraction quality varies by site.** → The reader is deterministic and
  tested on the common shapes; a page it reads badly is still readable text,
  and the source URL is in the file.
- **A site can change or disappear.** → The copy survives; a 404 removes the
  copy only when the site says it is gone, and a temporary failure keeps it.
- **The seed list lives only in the state.** → Deleting `Web` or losing the
  state loses the list; the report and the README say so. The copies remain
  until the folder is deleted.
- **A one-level crawl can still be many requests.** → Same-host links only,
  from the main text only, 50 per seed and 200 per run, one request at a time.
- **robots.txt is advisory and imperfect.** → The reader follows the common
  rules and reports a page it does not fetch; the user is still responsible
  for the pages they add.
- **A managed folder is an exception to "write nothing inside the folder".** →
  Only `Web` and the hidden files it owns; the index, cache, configuration,
  and state directories stay outside, and every path is checked.
- **A shared `Web` folder can hold user files.** → Only generated names are
  written or removed; every other file is left and reported.

## Migration Plan

None. A new folder and state are created on the first add and sync; the state
records version 1. Deleting `Web` removes the copies and the seed list, not the
notes or the index.
