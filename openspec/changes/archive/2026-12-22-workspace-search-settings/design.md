# Design

## Context

See `proposal.md` for motivation. `config.Config` holds one global `Search`
section and one global `OCR` section, and `config.Workspace` holds only `name`
and `folder`. `config.Apply` layers environment variables and flags over the
file. Non-interactive commands and the HTTP API/MCP server use `config.Apply`;
`internal/session.Open` and `internal/doctor` select a workspace separately
when they receive a configuration already loaded.

The index records its tokenizer, embedding model/backend, and OCR language per
folder, so a workspace's index already has the metadata needed to detect and
apply a change. Workspace entries are stored in the configuration file and
`mergeWorkspaces` preserves unknown keys inside them.

## Goals / Non-Goals

**Goals:**

- Add optional per-workspace search and OCR overrides in workspace entries.
- Validate overrides with the same rules as global settings.
- Apply the selected workspace's overrides between global file values and
  environment/flags for every run path.
- Keep `config` output, `config set`, setup saves, and workspace JSON
  documents coherent with stored overrides.
- Reuse existing index metadata and rebuild, re-embedding, and re-OCR rules.

**Non-Goals:**

- Add a new CLI subcommand for editing workspace overrides; they are edited in
  the configuration file in this change.
- Add per-workspace chat, mail, Google, database, redaction, chunking, or
  interface settings.
- Change the configuration file version or the index schema.
- Change global setting behavior when no workspace override is set.

## Decisions

### Add optional override objects to each workspace entry

Extend `config.Workspace` with optional `search` and `ocr` objects. The
`search` object accepts the same keys as the global search section:
`mode`, `embedding_backend`, `embedding_model`, `remote_embedding_model`,
`tokenizer`, `rerank`, `min_cosine`, and `embedding_price_per_million`. The
`ocr` object accepts `language`.

Absent, empty-object, and empty-string values inherit the global setting.
Explicit values, including `0` for a numeric setting and `"off"` for
re-ranking, override the global value. Null sections and null keys are refused
as wrong shapes, consistent with the global OCR rule. Numeric fields use a
presence-aware representation so an explicit zero is distinguishable from an
absent key. Keys are matched ignoring case like other configuration keys, and
saving writes canonical lowercase keys. Two keys differing only in case are
refused rather than choosing one value. Unknown keys inside either override
object keep their spelling and are preserved by the existing workspace merge on
save. Empty-string keys and empty override objects are omitted from saved and
JSON documents.

These fields are additive and inherit by default, so `CurrentVersion` stays 2.
Older builds ignore them and preserve them as unknown workspace keys when they
save the file.

### Validate every override during normalization

Normalization checks each workspace's overrides with the same validators as the
corresponding global fields, including model names and OCR language rules.
Wrong shapes, null sections or keys, duplicate case spellings, and
whitespace-only strings are refused; empty and empty-string values inherit. An
invalid value refuses the configuration and names the workspace and setting in
a safe, single-line, bounded message, such as
`workspaces: workspace work: search.tokenizer ...`. An invalid override in any
workspace, selected or not, refuses loading. Validation contacts no model
service, reads no keyring, and sends nothing. Unknown keys are ignored by
validation and preserved on save.

### Resolve effective settings in one place

Add a config helper that returns a copy of the configuration with the selected
workspace's overrides applied to the top-level search and OCR fields. It must
not mutate the stored workspace entries or the original global values.

Effective precedence is:

1. defaults;
2. global configuration file;
3. selected workspace override (part of the file layer);
4. environment variables;
5. flags.

The selected workspace is determined from `--workspace`/`IDXR_WORKSPACE`, the
active workspace, or a server default workspace. A folder given for one run
always suppresses workspace overrides and uses global settings, including for
`idxr config --workspace NAME --folder FOLDER` and when `IDXR_FOLDER` is set
with a workspace. This also applies to positional folders for `index` and
`watch` and a terminal folder argument. If that folder is also named by a
workspace, the folder-only run uses global settings and the next workspace run
applies its overrides; the existing rebuild, re-embedding, or re-OCR rule
applies when the effective settings differ.

`config.Apply` and the paths that select a workspace directly (`session.Open`,
`doctor`, and the terminal workspace switch) use the same helper so every
consumer gets the same effective values.

### Keep write paths and effective display separate

`idxr config set` is a write path: it writes global settings from its flags and
environment over the stored file and preserves stored workspace override
objects. It must not copy an effective workspace override into the global
section. Its remote warning is based on the written global settings, not a
workspace override.

The setup screen shows and edits stored global settings and preserves stored
workspace overrides when it saves. It does not display effective workspace
overrides as global values. The terminal workspace switch opens the chosen
corpus with that workspace's effective overrides and does not carry the
previous workspace's overrides into global or another workspace's settings.

`idxr config` is a display path and shows effective values for the selected
workspace. The `overrides` row continues to name environment variables and flags
only. `idxr config --json` keeps effective top-level `search` and `ocr` fields
and includes each workspace's stored override objects in `config.workspaces`,
omitting empty objects. Every workspace subcommand's `--json` document lists
the workspaces after the command and includes stored non-empty override objects
for each listed workspace, omitting empty objects.

### Use effective settings through existing index and egress rules

The effective tokenizer, search mode, embedding backend/model, relevance floor,
re-ranking, embedding price, and OCR language feed the existing session,
indexer, doctor, API, and MCP paths. Search uses the recorded index tokenizer
and does not re-rank; ask uses the recorded index tokenizer and re-ranks.
Doctor examines the effective folder, search mode, embedding backend and model,
relevance floor, and egress settings, and reads the recorded tokenizer from the
index. Changing a workspace override triggers the existing per-folder keyword
rebuild, re-embedding, or OCR retry rules; no index schema change is needed.
Egress identity and confirmation use the effective remote settings, so enabling
remote embeddings for one workspace requires that folder's confirmation as
before, while a workspace override that disables remote embeddings needs none.

Workspace-scoped HTTP and MCP operations use the selected workspace's effective
settings: the named workspace, the active workspace when `workspace` is
omitted, or the server default workspace. `GET /v1/models` and the MCP `models`
tool continue to report global models, and `GET /v1/workspaces` and the MCP
`workspaces` tool continue to report names and folders only. Here "global"
means the top-level configuration with environment variables and no workspace
overrides. MCP `openWorldHint` for `search` and `index_start` is true when the
effective settings of the global configuration or any workspace use remote
embeddings, because the annotation is tool-level.

### Removing and adding a workspace keeps its index but may change settings

Removing a workspace drops its overrides but keeps its folder and index.
Adding the same folder again finds that index. If the re-added workspace's
effective settings match the recorded index, no corpus is read again; if an
override change altered the effective tokenizer, embedding model, or OCR
language, the existing rebuild, re-embedding, or re-OCR rule applies.

## Risks / Trade-offs

- **Older builds ignore the new overrides.** → The keys are additive and
  preserved by `mergeWorkspaces`; documentation notes that per-workspace
  overrides require this build.
- **`config set` or setup could flatten a workspace override into global
  settings.** → Keep write paths separate from effective-resolution display and
  test saves with overrides present.
- **A folder-only run on a workspace folder can flip its effective settings.**
  → Document the rule and test that the next workspace run applies the
  workspace overrides and the existing rebuild, re-embedding, or re-OCR rule.
- **Per-workspace remote embeddings need separate confirmations.** → Reuse the
  existing egress identity and per-folder confirmation behavior.

## Migration Plan

No configuration version bump, index migration, or stored data migration is
needed. Existing workspace entries without override objects behave exactly as
before. Rollback leaves unknown override keys in place because the existing
save path preserves unknown keys.

## Implementation Decisions

Decided while applying the change, where the design left a choice open.

- **Two entry points, one overlay.** `Config.Effective` is the helper: it
  returns a copy with the selected (else active) workspace's overrides laid
  over the top-level `search` and `ocr`, and never writes into the stored
  entries or the global `ocr` section, which it replaces. `config.Apply`
  lays the same overlay under the environment and the flags. `ApplyGlobal`
  is `Apply` without it, for the write path (`config set`) and the global
  views (API and MCP `models`, the global half of `openWorldHint`).
  `session.Open` calls `Effective` for the terminal, which passes the stored
  settings; `doctor` and the API go through `Apply`.
- **A folder suppresses the overlay wherever the folder is given.** `Apply`
  skips it when `IDXR_FOLDER` is set or the folder flag is given, also with a
  workspace named. `session.Open` uses `ApplyGlobal`, or skips `Effective`,
  when `Options.Folder` is set, which is how `--folder`, the folder argument
  of `index` and `watch`, and the terminal's folder argument arrive.
  `doctor` does the same for its `Folder` option, and for a workspace name
  the file does not hold, so the other checks still run on the global
  settings.
- **The terminal keeps the stored settings.** `App.cfg` is never an
  effective configuration: it is what the setup screen shows and saves. The
  session holds the effective one. After a save in setup that keeps the
  folder, the session is given the effective settings again, and the index
  is marked for a rebuild only when the effective embedding identity
  changed, so a workspace that sets its own embedding model is not
  re-embedded because the global one changed.
- **The setup screen discloses what it confirms.** The screen shows the
  global choices, and saving it records the confirmation of what leaves the
  machine for the active workspace's folder, which is decided on the
  effective settings. Without more, a workspace entry that turns remote
  embeddings on would be confirmed by a person who was shown only global
  choices that send nothing. So when the active workspace has overrides, the
  screen names the workspace and its effective search mode, embedding
  backend and model when meaning-based search is on, tokenizer, re-ranking,
  relevance floor, and OCR language right above the button, and warns, with
  the endpoint's host, when they send the folder's text for embedding. With
  the button in focus the part of the screen shown runs from the warning to
  the button at least, and from the start of the notice when the rows allow.
  On a screen with no room for the whole warning and the button, the warning
  is shown, a line says to make the terminal taller, and enter does not
  confirm. Below the minimum terminal size the screen is not drawn at all,
  and enter does not confirm. The screen still does not edit the overrides.
- **Section keys are matched ignoring case too.** `search` and `ocr` in a
  workspace entry are found in any letter case, like the keys inside them,
  and two spellings of a section in one entry are refused like two spellings
  of a key. On save the section is written under its lowercase key and the
  other spelling is removed, so the saved file never holds two.
- **Known keys come from memory on save; unknown keys from the file.**
  `mergeWorkspaceEntry` writes the keys this build knows from the workspace
  in memory only, so an empty-string key, an empty object, and a cleared
  override are not written back by the generic merge. Keys it does not know
  are kept with their spelling, and a section left with only such keys is
  kept. An older build keeps the whole object as an unknown key of the entry.
- **The setup screen does not write over, or confirm, overrides it did not
  show.** It holds the workspaces it read when it opened, and overrides are
  edited in the file. Before it saves, it reads the file again; when the
  file's workspaces or their own settings are not the ones it holds, or the
  file cannot be read, nothing is saved, the screen says so and shows the
  file's, and the next save keeps them.
  Writing its own would undo the edit (an independent review found this:
  known keys come from memory), and taking the file's silently would record
  a confirmation for settings the notice never showed.
- **White space.** A value of only white space is refused. A value with
  white space around it is held to the global rule for that key, which
  refuses it for every key but `remote_embedding_model`.
- **The endpoint address is checked when a workspace brings it into use.**
  Global settings that use the API endpoint are refused when `remote.url` is
  not usable. A workspace whose overrides turn remote embeddings on, over
  global settings that do not use the endpoint, is held to the same rule,
  with the workspace named: `workspaces: workspace NAME: remote.url: ...`.
  The check runs in `Load` and `Save`, not in `Normalize`: `Normalize` also
  runs on settings the environment was laid over, where the top level is no
  longer the global file, and there the selected workspace's use of the
  endpoint is already checked by the existing rule.
- **Messages.** Every override message starts
  `workspaces: workspace NAME: search.KEY` or `ocr.language`. A wrong shape,
  a null, and a duplicate never show the value. A name that is not a valid
  workspace name is quoted and shortened. Override messages shorten a quoted
  value; global setting messages keep their previous form and length.
- **`openWorldHint` stays true while the global settings are remote**, also
  when every workspace turns remote embeddings off: the spec says "the
  global configuration or any workspace", and a folder-less view of the
  global settings can still be asked for.
- **Tests beyond the tasks.** `FuzzLoad` has seeds with overrides, and a
  one-minute run of it found nothing: what loads saves, and loads again to
  the same workspaces. The setup screen is tested at every size from 40x4 to
  120x40, with and without an error under the button: the button is never on
  screen without the whole warning, and enter confirms only then. Below the
  minimum size, and after a concurrent edit to the file's workspaces or an
  unreadable file, enter does not save.
- **Review.** An independent review of the product diff found no egress
  bypass, no flattening, and no precedence error. Its three findings are
  fixed and tested: the stale save above, the short-screen warning above,
  and the comparison after a save in setup, which now uses the settings the
  session ran with (`App.running`) as the old side.

## Open Questions

None.
