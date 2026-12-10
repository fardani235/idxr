# web-source Specification

## Purpose

Defines the web pages idxr keeps: the managed folder and state, the page list,
the fetching rules, the main-text extraction, the Markdown file form, updates
and removals, and the commands that manage them.

## Requirements

### Requirement: The managed folder and the state

The tool SHALL keep fetched pages in a `Web` folder inside the selected
workspace's folder and SHALL record them in a hidden database there. The
database SHALL record a schema version, the last sync time, and the last error,
and SHALL be mode 0600 in a folder created mode 0700. A state of a newer
version SHALL be refused and named; a state that cannot be read SHALL be moved
aside and reported. The indexer SHALL skip the hidden state.

#### Scenario: The folder and its state

- **WHEN** the first page is written
- **THEN** the page is a Markdown file under `<workspace>/Web` and the state
  database is hidden beside it

#### Scenario: A state from a newer build

- **WHEN** the state records a version this build does not know
- **THEN** it is refused, named, and not changed

#### Scenario: A damaged state

- **WHEN** the state cannot be read as a database
- **THEN** it is moved aside, the move is reported, and a new state is made

#### Scenario: The indexer skips the state

- **WHEN** the workspace is indexed
- **THEN** the hidden state database, its log, and its lock are not read

### Requirement: The seed list lives in the state

The seed list SHALL live in the state. Deleting the `Web` folder, or losing the
state to damage or deletion, SHALL lose the added URLs; the run that finds it
so SHALL report that they must be added again, and the README SHALL say so.

#### Scenario: The folder is deleted

- **WHEN** the `Web` folder is removed
- **THEN** the next sync reports that its added URLs are gone and fetches
  nothing

#### Scenario: The state is damaged

- **WHEN** the state is moved aside
- **THEN** the report says the added URLs must be added again

#### Scenario: The state file is gone

- **WHEN** the state file is deleted while the `Web` folder remains, and
  `web add` runs before any sync
- **THEN** a new state is made and the report says any URLs added before are
  gone and must be added again

### Requirement: Only generated names are written or removed

The tool SHALL write only a file whose name it generated, and SHALL remove only
a file the state records. A file with a generated name that the state does not
hold SHALL be adopted only when its header names a URL and its name is the name
that URL would generate; any other file SHALL be left alone and reported once.
The tool SHALL NOT overwrite a file it did not record.

#### Scenario: A note already in the folder

- **WHEN** `Web` already holds a note the user wrote
- **THEN** it is not removed, not overwritten, and named once in the report

#### Scenario: The state was lost

- **WHEN** the state is gone and page files with generated names remain
- **THEN** the sync adopts the ones whose header and name agree and removes
  none

#### Scenario: A generated name is taken

- **WHEN** a page's generated name is held by a file with no header, or a
  header naming another URL
- **THEN** the page is reported and the file is not overwritten

### Requirement: Writes stay inside a real Web folder

The `Web` folder SHALL be a real folder: a symbolic link or a file of that name
SHALL be refused. Every file operation SHALL be confined to it. A page record
that names anything but a generated file name SHALL be dropped without touching
a file. A recorded file SHALL be replaced or removed only while its header
names the record's URL.

#### Scenario: Web is a link

- **WHEN** `Web` is a symbolic link to another folder
- **THEN** the command refuses it and writes nothing through it

#### Scenario: An edited state names another file

- **WHEN** a page record names a file that is not a generated page file
- **THEN** the record is dropped, the file is not touched, and the run reports
  it

#### Scenario: A page file was replaced by a link

- **WHEN** a recorded page file is a symbolic link to a file outside `Web`
- **THEN** the link is left alone and reported, and the file outside is not
  touched

#### Scenario: A record claims a note

- **WHEN** an edited state records a note of the user's whose name has the
  generated form
- **THEN** the note is not removed or overwritten, and the record is dropped

### Requirement: A page is a seed and its links

`idxr web add <url>` SHALL record one seed. A sync SHALL fetch the seed and the
links found in its main text whose host equals the host of the final URL, one
level deep; a link found on a linked page SHALL NOT be followed. A link SHALL
be absolute, use http or https, and carry no fragment. A link row SHALL be
recorded when the link is found, before its page is fetched, so a failed link
is tried again. Two seeds that end at one final URL SHALL share one page.

#### Scenario: One level on one host

- **WHEN** a seed links to three same-host pages and one page on another host
- **THEN** the three same-host pages are fetched and the other is not

#### Scenario: A link is not followed further

- **WHEN** a linked page links to another page
- **THEN** that page is not fetched

#### Scenario: A failed link is tried again

- **WHEN** a link fails on one run
- **THEN** the next run fetches it again

#### Scenario: Two seeds, one final URL

- **WHEN** two seeds redirect to the same final URL
- **THEN** they share one page and one file

### Requirement: Link rows change only after a successful seed

A seed's link rows SHALL be replaced only after its fetch, extraction, and page
writes succeed. A 304 SHALL keep its previous rows, and they SHALL still be
fetched. A failed seed SHALL keep its rows, so a page that only it links to is
not removed.

#### Scenario: A failed seed keeps its links

- **WHEN** a seed answers a server error on a later run
- **THEN** a page only that seed links to is not removed

#### Scenario: An unchanged seed

- **WHEN** a seed answers 304
- **THEN** its previous links are kept and their pages are still fetched

### Requirement: Fetching follows the site's rules

A fetch SHALL use http or https, follow at most five redirects, and record the
final URL. It SHALL check `robots.txt` for every request, including each
redirect target, obey the longest matching `Allow` or `Disallow`, and wait the
`Crawl-delay`, at most ten seconds, or one second. A 404 SHALL allow; a 401 or
403 SHALL refuse the host and keep its pages; a 5xx SHALL skip it and keep its
pages. It SHALL send a user agent that names idxr and accept
only `text/html` and `application/xhtml+xml`.

#### Scenario: robots.txt allows

- **WHEN** robots.txt answers 404
- **THEN** the page is fetched

#### Scenario: robots.txt refuses

- **WHEN** robots.txt answers 403 or disallows the path
- **THEN** nothing is fetched from that host for the run, its pages are kept,
  and the reason is reported

#### Scenario: robots.txt fails

- **WHEN** robots.txt answers 500
- **THEN** the host is skipped, its pages are kept, and the reason is reported

#### Scenario: A redirect to a disallowed path

- **WHEN** an allowed page redirects to a path robots.txt disallows
- **THEN** the target is not fetched and the reason is reported

### Requirement: A fetch reaches only public addresses

A fetch SHALL connect only to a public address, and SHALL apply that rule
where the connection is made, to the address that is connected to, for the
page, for `robots.txt`, and for every redirect target. It SHALL NOT use a
proxy and SHALL NOT keep cookies. A URL that carries a user name or a password
SHALL be refused. `web add` SHALL refuse a URL whose host is `localhost` or an
address that is not public.

#### Scenario: A redirect to this machine

- **WHEN** a page redirects to a loopback, private, link-local, or metadata
  address
- **THEN** no connection is made to it, the reason is reported, and the copy
  that is held is kept

#### Scenario: A host name that resolves to a private address

- **WHEN** the host of a URL resolves to an address that is not public
- **THEN** no connection is made to it and the reason is reported

#### Scenario: A local URL is added

- **WHEN** `web add` is given a URL on `localhost` or a private address
- **THEN** the status is 2 and nothing is recorded

#### Scenario: A URL with a password

- **WHEN** a URL carries a user name or a password
- **THEN** it is refused and not stored

### Requirement: A fetch is bounded

A fetch SHALL stop at 5 MiB or 30 seconds, parse at most 200,000 nodes,
consider at most 50 links per seed, and fetch at most 200 pages per run. A
state SHALL hold at most 1000 seeds. It SHALL make one request at a time. A
page past a limit SHALL be reported and keep its old file; a link or page past
a cap SHALL be counted and reported.

#### Scenario: A page past the size

- **WHEN** a page is larger than 5 MiB
- **THEN** it is reported and its old file is kept

#### Scenario: A page past the node limit

- **WHEN** a page parses to more than 200,000 nodes
- **THEN** it is reported and its old file is kept

#### Scenario: A page past the time

- **WHEN** a page takes longer than 30 seconds
- **THEN** it is reported and its old file is kept

#### Scenario: A link past the cap

- **WHEN** a seed holds more than 50 links
- **THEN** the rest are counted as dropped and reported

#### Scenario: A run past the page cap

- **WHEN** a run reaches 200 pages
- **THEN** the rest are reported as not fetched

#### Scenario: A state past the seed cap

- **WHEN** `web add` runs and the state already holds 1000 seeds
- **THEN** the status is 1, the message says the list is full, and nothing is
  recorded

#### Scenario: One request at a time

- **WHEN** two pages are ready to fetch
- **THEN** the second request starts only after the first ends

### Requirement: The main text is found

The extraction SHALL decode the declared character set, remove scripts,
styles, navigation, forms, frames, and hidden nodes, and choose the page's one
`article`, else its `main`, else its `[role=main]`, else the deepest container
that still holds two thirds of the text that is not link text. No
JavaScript SHALL run. A page whose text is empty after the scripts are removed
SHALL be reported and not written.

#### Scenario: A non-UTF-8 page

- **WHEN** a page declares `windows-1252`
- **THEN** its text is decoded to UTF-8 before it is written

#### Scenario: Navigation is dropped

- **WHEN** a page has a menu, a footer, and an article
- **THEN** the file holds the article and not the menu or the footer

#### Scenario: Two articles and no main

- **WHEN** a page holds two `article` elements and no `main`
- **THEN** both are written and neither one is taken as the whole page

#### Scenario: The text is a table

- **WHEN** the main text is a table whose first row or one cell holds most of
  the words
- **THEN** the whole table is written, with its other rows and its links

#### Scenario: An empty script-only page

- **WHEN** the body holds only a script and an empty container
- **THEN** the page is reported as empty and no file is written

### Requirement: The page becomes Markdown

The writer SHALL write headings, paragraphs, lists, quotes, code, tables,
links, emphasis, line breaks, and images as Markdown. Links SHALL be absolute
http or https. The title SHALL be one line, control characters removed, at
most 200 characters, from `title`, the first heading, or the URL.

#### Scenario: Common structure

- **WHEN** a page holds a heading, a list, a link, and a code block
- **THEN** each is written in its Markdown form and the link is absolute

#### Scenario: A link that is not http

- **WHEN** a link uses `javascript:`
- **THEN** it is not written as a link

#### Scenario: A very long title

- **WHEN** a page title holds a newline and 10,000 characters
- **THEN** the file's heading is one line of at most 200 characters

### Requirement: Page text is written as text

Text from a page SHALL be written so that Markdown reads it as text: control
characters SHALL be removed and every character Markdown acts on SHALL be
escaped. Only an anchor or an image whose target is http or https SHALL be
written as a link or an image. An element a browser would not show SHALL NOT
be copied. The title and the URL of the header SHALL follow the same rule,
and the URL SHALL read back exactly.

#### Scenario: Text that looks like a link

- **WHEN** a paragraph holds the text `[click](javascript:alert(1))`
- **THEN** the file holds it escaped, and it is not a link

#### Scenario: A character reference in text

- **WHEN** the text of a page holds `&#27;` as characters
- **THEN** the file holds it escaped, so a renderer does not decode it

#### Scenario: Hidden text

- **WHEN** an element is hidden with `hidden`, `aria-hidden`, or
  `display:none`
- **THEN** its text is not in the file

#### Scenario: A URL that looks like a link

- **WHEN** the final URL's path holds `[x](javascript:alert(1))`
- **THEN** the `Source` line is not a link to it, and the line reads back as
  the URL

### Requirement: The file form

A page file SHALL hold the title as a first heading, the final URL on one line
under it, and the Markdown body. Its name SHALL be a folded ASCII slug of the
title of at most 60 characters and eight hexadecimal digits of the normalized
final URL; an empty slug SHALL become `page`. Two final URLs with one title
SHALL get different names. A title change SHALL rename the file and remove the
old one. The file SHALL be written through a hidden temporary file, renamed
into place, and mode 0600.

#### Scenario: A page file

- **WHEN** a page titled "Pricing" is written
- **THEN** the file starts with `# Pricing` and the final URL, then the text

#### Scenario: Two final URLs with one title

- **WHEN** two final URLs have the title "Pricing"
- **THEN** their files have different names

#### Scenario: An accented title

- **WHEN** the title is `Café`
- **THEN** the name starts with `cafe-` and ends with the URL hash and `.md`

#### Scenario: A title with no ASCII

- **WHEN** a page's title holds no ASCII letter or digit
- **THEN** the name starts with `page-` and ends with the URL hash and `.md`

#### Scenario: A changed title

- **WHEN** a page's title changes on a sync
- **THEN** the file has the new name and the old file is gone

### Requirement: Updates and removals

The state SHALL record a content hash, the file size, and the modification
time. A page whose body, title, and file agree SHALL NOT be rewritten; an
edited or deleted file SHALL be written again. A page that answers 404 or 410
SHALL be removed with its file and record. A page the state held at the start
that no seed and no link keeps SHALL be removed; a run that makes a new state
SHALL remove none. A temporary failure SHALL keep the
old file. A dry run SHALL write no file, row, folder, or lock.

#### Scenario: An unchanged page

- **WHEN** a sync finds the same text and an intact file
- **THEN** the file's modification time is unchanged

#### Scenario: A file edited by hand

- **WHEN** the page file was changed or deleted after the last sync
- **THEN** the next sync writes it again

#### Scenario: A gone page

- **WHEN** a page answers 404
- **THEN** its file and record are removed

#### Scenario: A page no seed keeps

- **WHEN** a seed stops linking to a page and no other seed does
- **THEN** the page is removed

#### Scenario: A new state removes nothing

- **WHEN** the state was deleted and the sync makes a new one
- **THEN** the page files it finds are adopted and none are removed

#### Scenario: A dry run with no folder

- **WHEN** `web sync --dry-run` runs and there is no `Web` folder
- **THEN** the folder is not created and the state is not created

### Requirement: An adopted page is kept until it is fetched

A page that was adopted and never fetched by the state that adopted it SHALL
NOT be removed by a sync while its file exists. Once a seed or a link fetches
it, it SHALL be a page like any other.

#### Scenario: The URL is not added again

- **WHEN** a page file was adopted by a new state and its URL is not added
  again
- **THEN** later syncs do not remove it

#### Scenario: The URL is added again and then removed

- **WHEN** an adopted page's URL is added again, synced, and removed
- **THEN** the next sync removes the page

### Requirement: The web command

`idxr web` SHALL accept `add <url>`, `remove <url>`, `sync`, and `status`. Each
SHALL accept `--workspace` and `--json`; `sync` SHALL also accept `--dry-run`;
`--folder` and a positional argument SHALL be usage errors. A subcommand SHALL
use the workspace named by `--workspace` or `IDXR_WORKSPACE`, or the active
one; it SHALL ignore `IDXR_FOLDER` and SHALL open neither the index nor a
model. It SHALL not apply the egress refusal, because it sends no note to a
model.

#### Scenario: Add and sync

- **WHEN** a URL is added and `web sync` runs
- **THEN** the page is fetched and written, and the summary names it

#### Scenario: An unconfirmed remote model

- **WHEN** the workspace uses a remote model whose egress was not confirmed
- **THEN** `web sync` runs, because the source sends no note to a model

#### Scenario: No index is touched

- **WHEN** `web sync` completes
- **THEN** no index file was created or changed

#### Scenario: A folder or a positional argument

- **WHEN** `web` is given `--folder` or a positional argument
- **THEN** the status is 2 and nothing runs

#### Scenario: An unknown workspace

- **WHEN** `--workspace` names a workspace that does not exist
- **THEN** the status is 1 and the message names `idxr workspace list`

#### Scenario: Another run is writing

- **WHEN** a second `web add`, `remove`, or `sync` starts while another holds
  the lock
- **THEN** the status is 1 and the message says another run is writing

### Requirement: The web documents

Every JSON document SHALL carry `version`, `command`, `action`, `ok`, `folder`,
`problems`, and `error`; `sync` SHALL add `fetched`, `unchanged`, `written`,
`removed`, `considered`, `dropped`, and `dry_run`; `status` SHALL add `seeds`, `pages`, `last_sync`, and
`last_error`; `add` and `remove` SHALL add `seeds` and `pages`. `seeds` SHALL
be a list of objects with `url`, `page`, `last_fetch`, and `error`, and `pages`
a count.

#### Scenario: A status document

- **WHEN** `web status --json` runs
- **THEN** the document holds `seeds`, `pages`, `last_sync`, `last_error`, and
  the shared keys

#### Scenario: A sync document

- **WHEN** `web sync --json` runs
- **THEN** the document holds `fetched`, `unchanged`, `written`, `removed`,
  `considered`, `dropped`, `dry_run`, and the shared keys

### Requirement: Exit status of the web commands

The status SHALL be 0 when the command completes, 1 when the configuration,
workspace, folder, state, or lock cannot be used, and 2 on a usage error,
including a URL longer than 2048 bytes. The summary SHALL go to standard
output; progress and one line per problem SHALL go to standard error. `status`
SHALL create no folder, state, or lock.

#### Scenario: Status before the first sync

- **WHEN** `web status` runs on a workspace with no state
- **THEN** it prints zero counts, creates nothing, and exits 0

#### Scenario: An invalid URL

- **WHEN** `web add` is given a URL that is not http or https
- **THEN** the status is 2 and nothing is recorded

#### Scenario: A URL that is too long

- **WHEN** `web add` is given a URL longer than 2048 bytes
- **THEN** the status is 2, the message names the limit, and nothing is
  recorded

#### Scenario: A remove of a non-seed

- **WHEN** `web remove` names a URL that is not a seed
- **THEN** the status is 1 and the message names the URL

#### Scenario: No configuration

- **WHEN** `web status` runs with no configuration file
- **THEN** the status is 1 and the message names the setup screen

#### Scenario: No workspace

- **WHEN** there is no workspace and none is named
- **THEN** the status is 1 and the message names the setup screen

#### Scenario: A page error

- **WHEN** a page fails during a sync
- **THEN** the problem is on standard error and the status is 0
