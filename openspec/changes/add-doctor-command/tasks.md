# Tasks

## 1. Report and command shell

- [ ] 1.1 Create `internal/doctor` with `Status`, `Check`, `Report`, `OK`, `Options`, and a `Probes` set whose fields default to the real implementations. Verify with a test that builds a report from fakes and that `OK` is false only when a check fails.
- [ ] 1.2 Render the text report and the versioned JSON document. Verify with tests: one line per check, an indented hint, a summary line, the exact JSON key set, and `error` empty exactly when the status is 0.
- [ ] 1.3 Wire `doctor` into the command dispatch with `--json` and `--folder`, help, usage errors, and the exit mapping. Verify with tests for dispatch, help, usage, and each status, including 130 and 143 by signal.

## 2. Machine checks

- [ ] 2.1 Implement the runtime, configuration, folder, and `pdftotext` checks. Verify with fakes: missing configuration fails and the dependent checks are skipped; a missing or unreadable folder fails; an empty folder warns; a missing `pdftotext` warns with the Markdown note; the version string is parsed from `-v`.
- [ ] 2.2 Implement the index check: add `index.OpenReadOnly` and `Store.QuickCheck`, then report presence, schema, counts, and integrity. Verify with a temporary index (ok), no index (warn), another schema version (warn, file unchanged), a corrupted file (fail), and a pending write-ahead log where the read-only open fails (warn). Verify with a hash of the index file taken before and after that doctor changes nothing.
- [ ] 2.3 Implement the disk check: `statfs` on the nearest existing ancestor with a platform fallback, 1 MiB as the minimum and 256 MiB as the recommended level. Verify the threshold decisions with injected free bytes and the fallback with a skipped platform.

## 3. Backend checks

- [ ] 3.1 Implement the local service check: one model-list request with a three second timeout, exact model names, and severity by backend use. Verify with the fake service: everything present; a missing chat model fails; a missing embedding model warns; an unreachable service fails when chat is local and warns when only embeddings are local.
- [ ] 3.2 Implement the chat model check for none, local, and remote, with the key source from `llm.ResolveKey` and `Remote.Check`. Verify with the fake service and the fake keyring: a key from the environment, a key from the keyring, a missing key, a failing endpoint, and a request body that holds no note text.
- [ ] 3.3 Implement the embedding model check: keyword mode skips it; hybrid checks the model and `search.VectorState`, and a changed model or a stale index warns with the `idxr index` hint. Verify with a temporary store.

## 4. Documentation and verification

- [ ] 4.1 Add a README section: what doctor checks, the text and JSON forms, the exit status, and that it writes nothing.
- [ ] 4.2 Add a process test that needs no terminal: run the built binary with no configuration and expect status 1 and the report; configure a fake local service with both models and expect status 0; check the JSON key set and `error` empty on success.
- [ ] 4.3 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `openspec validate add-doctor-command --strict`. Verify all pass.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change adds command-line configuration. Do not add it here, and do not add a repair mode.
