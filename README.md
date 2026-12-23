# CQ

CQ is a single-process graph store with Cypher-style `MATCH` queries, ontology-aware node types, edge visibility expressions, and a REST API.

## Run

```bash
export CQ_API_TOKENS='{"dev-token":["public"]}'
go run ./cmd/cq
```

The server listens on `:8080` by default. Set `CQ_ADDR` to change it and `CQ_DATA_DIR` to change the Pebble/Bleve data directory; alternatively, pass `--data-dir` to the command. `CQ_API_TOKENS` is a required JSON object mapping bearer tokens to authorization labels. `/health`, `/api`, and the embedded frontend are public; `/v1/*` and `/metrics` require a configured bearer token. The frontend keeps the token in page memory and sends it only in the `Authorization` header. Run `go run ./cmd/cq --help` for command help.

Open `http://localhost:8080/` for the React and Material UI graph explorer. The production frontend is embedded in the Go executable. To rebuild it after frontend changes:

```bash
cd web
npm ci
npm run build
```

The query editor suggests ontology node types and inherited node properties, plus observed relationship types and their edge properties.

User-facing guides for getting started, loading data, query syntax, and the HTTP API are in [`docs/`](docs/). Build the Hugo site with `task docs:build` or preview it locally with `task docs:serve` (Hugo must be installed).

Architecture proposals for future multi-node deployments are in [`designs/`](designs/): [distributed sharded cluster](designs/distributed-cluster.md) and [primary with read-only satellites](designs/primary-and-read-satellites.md). Current architecture decisions are recorded in the [ADR index](designs/adr/README.md).

The development server is available with `npm run dev` from `web/` and proxies API requests to CQ on `localhost:8080`.

Common development commands use Task:

```bash
task build
task run
task import FILE=graph.json
task test
task test:large
task lint:install
task lint
```

The lint task type-checks the frontend and runs `golangci-lint`; generated ANTLR sources are excluded.

### Import JSON data

Import a graph file into the Pebble/Bleve store selected by `CQ_DATA_DIR` (or `cq-data` by default). `--data-dir` can be specified before or after the `import` subcommand:

```bash
go run ./cmd/cq --data-dir ./my-graph import graph.json
# equivalently:
go run ./cmd/cq import --data-dir ./my-graph graph.json
```

The import command reports the number of imported records and the time taken.

Use `go run ./cmd/cq import --help` to see the import command's arguments.

The file is a JSON object with optional `ontology`, `nodes`, and `edges` arrays:

```json
{
  "ontology": [{"name": "Vehicle", "properties": ["make"]}],
  "nodes": [
    {"id": "Person:Individual:person-1", "properties": {"name": "Ada"}},
    {"id": "Vehicle:Car:car-1", "properties": {"make": "Example"}}
  ],
  "edges": [{"id": "owns-1", "from": "Person:Individual:person-1", "to": "Vehicle:Car:car-1", "type": "OWNS"}]
}
```

Node IDs can encode their label as `<type>:<subtype>:<value>`. Edges can reference these IDs before node records are added; CQ infers property-less endpoints that can be enriched later. The importer streams the file in passes and writes nodes and edges in batches, so the entire graph is not held in memory. Ontology parents must appear before their children in the ontology array. If an import fails, already committed batches remain in the store; the command reports the completed counts.

Run the large graph performance tests explicitly with:

```bash
go test -tags=large .
```

The tagged tests cover a 10,000-edge hub graph and a diverse graph with a selective traversal query.

## REST API

The API is described in [openapi.yaml](openapi.yaml) (OpenAPI 3.1).

- `GET /health`
- `GET|POST /v1/nodes`
- `GET /v1/nodes/{id}`
- `GET|POST /v1/edges`
- `POST /v1/edges/batch` (durable batched edge writes)
- `GET /v1/edges/{id}`
- `GET|POST /v1/ontology`
- `POST /v1/query`
- `GET /metrics` (Prometheus exposition format)
- `GET /` (embedded graph explorer)
- `GET /api` (endpoint discovery)

`GET /v1/ontology` returns node types and observed relationship types and properties for editor completion.

`GET /v1/nodes` and `GET /v1/edges` are bounded, ID-ordered reads. They accept `limit` (default 100, maximum 1,000) and `after` (the last ID returned by the preceding page); responses include `next_cursor` when another page is available. Edge list and lookup endpoints omit edges whose visibility expressions are not satisfied by the bearer token's labels.

Metrics include node and edge indexing operation counts, errors and latency, plus query operation counts, errors, latency, nodes/edges scanned, and rows returned.

Use the edge batch endpoint to amortize Pebble's durable commit cost when ingesting many edges at once.

Set `"explain": true` in a `/v1/query` request (or pass `?explain=true`) to return the planned access path, estimated candidate counts, selected node or relationship anchor, and planning rationale without executing the graph query. The planner uses Bleve cardinality statistics to choose a selective node or indexed edge-property lookup. Pebble endpoint indexes avoid scanning unrelated edges during traversal.

The supported query subset includes directed, reverse-arrow, and undirected relationship patterns; `AND`/`OR`/`NOT` predicates with parenthesized grouping; property-to-property comparisons; `IN`, `IS NULL`/`IS NOT NULL`, the string operators `CONTAINS`, `STARTS WITH`, and `ENDS WITH`; and the scalar functions `toLower`, `toUpper`, and `size`. `ORDER BY` supports optional `ASC`/`DESC`, `SKIP`, and `LIMIT`. Communication edges can use Unix-millisecond `start_time` and `end_time` properties, with exact grouped counts for complete UTC days served from security-partitioned summaries. String matching is case-sensitive and treats the query text literally unless a case-conversion function is used. `AND` binds more tightly than `OR`; null predicate results follow three-valued logic. Query results and aggregate groups are bounded at 10,000; larger unbounded result sets fail with an instruction to add `LIMIT`. API query execution also observes client cancellation and has a 30-second deadline.

Pebble is the source of truth. Indexed writes set a durable dirty marker before committing graph records and clear it only after Bleve updates succeed. If indexing fails, queries are rejected for that process; close and reopen the store to rebuild Bleve from Pebble before querying again. Startup performs this rebuild automatically when it finds the marker.

Count related matches with `WITH` and filter the aggregate:

```cypher
MATCH (person:Person)-[:OWNS]->(car:Car)
WITH person, count(car) AS cars
WHERE cars >= 3
RETURN person, cars
```

## Example

```bash
curl -X POST localhost:8080/v1/nodes \
  -H 'Authorization: Bearer dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"id":"Person:Individual:alice","properties":{"name":"Alice"}}'

curl -X POST localhost:8080/v1/query \
  -H 'Authorization: Bearer dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"cypher":"MATCH (n:Person) RETURN n"}'
```

Authorization labels are assigned by the configured token; clients cannot select labels in query requests.

Visibility expressions use Accumulo-style labels and operators: `&`, `|`, `!`, and parentheses.

Cypher query syntax is defined in [grammar/Cypher.g4](grammar/Cypher.g4) and parsed by generated ANTLR4 Go sources in `internal/cypher`. To regenerate them with ANTLR 4.13.2:

```bash
antlr -Dlanguage=Go -package cypher -no-listener -Xexact-output-dir \
  -o internal/cypher grammar/Cypher.g4
```
