# Agent guidance

Use this guide when making changes to CQ. Keep changes focused, preserve existing behavior unless the task calls for a change, and inspect the relevant code and tests before editing.

## Project map

- `cmd/cq/` is the executable entry point; the main application and graph store live in the root `cq` package.
- `store.go` owns Pebble persistence and Bleve indexing. Pebble is the source of truth; index writes use a durable dirty marker and recover by rebuilding Bleve from Pebble.
- `query.go`, `planner.go`, and `cypher_parser.go` implement query execution, planning, and parsing. `grammar/Cypher.g4` is the grammar source.
- `internal/cypher/` contains generated ANTLR parser and lexer code.
- `api.go` and `auth.go` implement the HTTP API and bearer-token authorization.
- `features/` contains Godog scenarios; `cq_test.go` and `import_test.go` contain Go tests.
- `web/src/` contains the React/TypeScript frontend. `web/dist/` is embedded into the executable by `web_embed.go`.
- `docs/` is the Hugo user documentation. `openapi.yaml` describes the HTTP API.

## Repository conventions

- Follow the existing Go formatting, naming, error-handling, and package patterns. Run `gofmt` on changed Go files.
- Keep generated files generated: change `grammar/Cypher.g4` and regenerate `internal/cypher/` with ANTLR 4.13.2 rather than editing generated Go files by hand:

  ```bash
  antlr -Dlanguage=Go -package cypher -no-listener -Xexact-output-dir \
    -o internal/cypher grammar/Cypher.g4
  ```

- Add focused Go tests for Go behavior, using `stretchr/testify` assertions and requirements as in the existing tests. Add or update Godog scenarios in `features/` when demonstrating user-visible query or indexing behavior.
- Keep the supported query language aligned across the grammar, parser, planner, execution, tests, Hugo query guide, README, and OpenAPI description when relevant. Do not imply support for general Cypher features that CQ does not implement.
- Canonical node IDs use `<type>:<subtype>:<value>`; the composite `<type>:<subtype>` is the Cypher label. Edges may create missing canonical endpoints as property-less nodes, so keep this inference atomic with edge persistence and indexing.
- Index changes must cover both node and edge documents as applicable. If an index mapping or persisted index format changes, add a versioned migration/rebuild path and a recovery test; do not rely on an in-place index mapping change.
- Communication edges with `start_time` and `end_time` use Unix milliseconds and UTC-day summaries in Pebble. Update temporal postings and security-expression-partitioned counts in the same Pebble batch as edge writes; preserve authorization filtering in summary-backed execution and add recovery tests when changing the temporal index format.
- API authorization labels come from configured Bearer tokens, not request-supplied labels. Preserve protected-route behavior and edge visibility checks. Never add real tokens or credentials to the repository.
- Update `openapi.yaml` when API behavior or schemas change, and update relevant `docs/content/` pages for user-facing behavior. Keep examples consistent with the implementation.
- When changing frontend code, run the frontend build so the TypeScript checks pass and the embedded `web/dist/` assets are refreshed.
- Avoid editing `web/node_modules/` or generated ANTLR files directly.

## Validation

Use the smallest relevant check while iterating, then run the checks appropriate to the completed change:

```bash
go test ./...
go test -tags=large ./...
task lint
task docs:build
```

`go test -tags=large ./...` includes the opt-in large-graph tests. `task lint` also builds and type-checks the frontend. `task docs:build` requires Hugo. For a full application build, use `task build`.

Before editing, inspect the worktree and preserve unrelated user changes. Do not commit unless explicitly asked.
