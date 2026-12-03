# Tasks

## 1. Version and migration

- [x] 1.1 Add `Version` to `Config`, `CurrentVersion`, a `*NewerConfigError`, and migration steps that work on the raw JSON document. `Load` reads the version, applies the steps from the recorded version to the current one, sets the version, then unmarshals and normalizes. Verify: a file without a version loads and reports version 1; a file with a newer version is refused and names it; a version that is not a whole number is refused; unknown keys survive the next save.
- [x] 1.2 Make `Save` record the current version and keep unknown keys at every level. Verify with the existing unknown-key tests extended to check the version, and that an older file gains it on the next save.

## 2. Effective settings

- [x] 2.1 Add `Overrides` and `Apply(cfg, getenv, overrides)` with the ten documented environment variables, the environment applied before the flags, an empty variable treated as unset, and a normalization pass at the end. Verify each precedence case and a bad value being rejected.
- [x] 2.2 Apply the overlay where a command loads the file itself: `session.Open` for the non-interactive path and the doctor. Keep the terminal on the configuration it loaded or saved. Verify that an `IDXR_FOLDER` changes the folder for `index`, `ask`, and `doctor`, and that the setup screen still shows the file's values.

## 3. The config command

- [x] 3.1 Dispatch `config` and `config set`, with the flags that mirror the fields and `--json`, per-command help, and usage errors. Verify dispatch, help, unknown flags, and stray arguments.
- [x] 3.2 Implement the show and validate form: the effective settings on standard output, one problem per line on standard error, exit 0 or 1, `--json` with one document carrying `version`, `command`, `ok`, `config`, `problems`, and `error`. A missing file shows the defaults and the missing folder as the problem. Verify the text, the document keys, and each status.
- [x] 3.3 Implement `config set`: start from the file or the defaults, overlay the environment and flags, normalize, validate the folder with `session.CheckFolder`, then write through `config.Save`. Refuse and write nothing on a problem, keep unknown keys, and warn when the result sends data off the machine without confirming it. Verify mode 0600, the version, unknown keys, a refused write, and the remote warning.

## 4. Documentation and verification

- [x] 4.1 Add the configuration section to `README.md`: the version and migration, the environment and flag table, `idxr config` and `idxr config set`, the folder rule, and the remote warning. Update the no-configuration message in the headless commands to name `idxr config set` as well as the setup screen.
- [x] 4.2 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `openspec validate configuration-as-data --strict`. Verify all pass.

## 5. Review fixes

- [x] 5.1 Name the variable or flag that set an unused remote address when `config` rejects it, as the checks inside `Apply` do. Verify with `IDXR_REMOTE_URL` and `--remote-url` cases.
- [x] 5.2 Show the version the file records, with `read as N` for a file migrated in memory, and the written version after a successful `config set`. Verify with a version 0 file shown, written, and shown again.
- [x] 5.3 Update the README and the design for both.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change is W1.7, backend resilience. Do not add retries or key management here.
