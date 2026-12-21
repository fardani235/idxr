# Tasks

## 1. Shared API contents read

- [ ] 1.1 Add the contents document type and `Service.Contents` in `internal/api`, using workspace target resolution, read-only `openIndex`, `Store.Outline`, and `contents.Build`; verify the document matches `idxr contents --json` key for key and value for value, tree node fields and `children` lists, empty nodes as `[]`, workspace selection, missing/unfilled/older-schema `no_index`, pending/newer/concurrent-change `conflict`, other read failures `internal`, ended-context errors, unknown/missing/unresolvable workspace `not_found`, workspace folder holding idxr directories `conflict`, no model or egress use, and no writes with `go test ./internal/api -run 'Test.*Contents'`.
- [ ] 1.2 Register `GET /v1/contents` with the existing workspace-only query handling, access-log workspace, and error envelope; verify 200 document keys and tree, empty index, workspace query and default workspace, body/folder/unknown/repeated parameter and malformed query 400, access-log workspace, and error statuses with `go test ./internal/httpapi -run 'Test.*Contents'`.

## 2. MCP contents tool and documentation

- [ ] 2.1 Add the read-only `contents` MCP tool immediately after `workspaces`, with optional `workspace` input, recursive node output schema covering document and node fields, read-only/idempotent/local annotations, and the full service document in `structuredContent`; verify catalog order and seventeen-tool count, schemas, annotations, text content as compact JSON, success, empty index, unconfirmed remote configuration proceeding without egress, and tool errors for missing, unfilled, older, pending, newer, unknown, and unreadable indexes with `go test ./internal/mcp -run 'Test.*Contents|Test.*Tools|Test.*Schema|Test.*Catalog'`.
- [ ] 2.2 Update README (including the HTTP route table and MCP tool table), `idxr serve --help` route list, MCP help, documented tool count, and existing tool-list and documentation assertions for the new `contents` tool; verify documentation and help tests with `go test ./cmd/idxr -run 'TestReadme|TestAPIDocuments|TestServe'`.

## 3. Integration and verification

- [ ] 3.1 Add integration coverage showing the HTTP endpoint and MCP tool return the same contents document as `idxr contents --json`, key for key and value for value, for one indexed workspace, including folders, files, sections, and empty `children` lists; verify with `go test ./internal/api ./internal/httpapi ./internal/mcp ./cmd/idxr -run 'Contents'`.
- [ ] 3.2 Run full verification: `gofmt -l cmd internal`, `go vet ./...`, `go test ./...`, race tests for `internal/api`, `internal/httpapi`, `internal/mcp`, and `cmd/idxr`, `openspec validate contents-api-mcp --strict`, and `openspec validate --all --strict`; all commands must exit 0.

## Workflow follow-up

- Archive the change after implementation and review are complete.
