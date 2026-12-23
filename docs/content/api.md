---
title: "HTTP API"
description: "Authentication, core API endpoints, and bounded list reads."
weight: 40
---

The HTTP API listens on `:8080` by default. Change the listen address with `CQ_ADDR` and the Pebble/Bleve data directory with `CQ_DATA_DIR`.

## Authentication and visibility

Configure one or more bearer tokens in the `CQ_API_TOKENS` environment variable. Its value must be a non-empty JSON object mapping token strings to arrays of authorization labels:

```bash
export CQ_API_TOKENS='{"reader-token":["public"],"staff-token":["public","employee"]}'
```

Send a token in the standard Authorization header:

```http
Authorization: Bearer reader-token
```

Every `/v1/*` endpoint and `/metrics` requires a configured token. Requests without one, or with an unknown token, receive `401 Unauthorized`. `/health`, `/api`, and the embedded frontend are public. The frontend itself requires a token for protected API requests.

For edge visibility expressions, CQ uses labels assigned to the request's bearer token. A client cannot add labels in query JSON or an authorization header. A restricted edge that is not visible is omitted from query results and edge list responses; a direct lookup of an absent or invisible edge returns `404`.

Visibility expressions use `&` (AND), `|` (OR), `!` (NOT), and parentheses:

```text
public&employee
public|(secret&classified)
```

An edge with no expression is visible to any configured token.

## Endpoints

| Method and path | Description |
| --- | --- |
| `GET /health` | Public health check. |
| `GET /api` | Public endpoint discovery. |
| `POST /v1/nodes` | Create or replace one node. |
| `GET /v1/nodes?limit=100&after=...` | List a bounded page of nodes. |
| `GET /v1/nodes/{id}` | Get a node by ID. |
| `POST /v1/edges` | Create or replace one edge. |
| `POST /v1/edges/batch` | Create or replace a batch of edges. |
| `GET /v1/edges?limit=100&after=...` | List a bounded page of visible edges. |
| `GET /v1/edges/{id}` | Get a visible edge by ID. |
| `GET /v1/ontology` | Read node ontology and observed edge properties. |
| `POST /v1/ontology` | Create or replace an ontology type. |
| `POST /v1/query` | Execute a query or request its explain plan. |
| `GET /metrics` | Prometheus metrics. |

The repository root contains `openapi.yaml`, the OpenAPI 3.1 schema for these endpoints.

## Paginated lists

Node and edge list endpoints return at most 100 records by default. Set `limit` to a value from 1 through 1,000. If more records are available, the response includes `next_cursor`; pass its value as `after` to fetch the next page:

```bash
curl 'http://localhost:8080/v1/nodes?limit=2' \
  -H 'Authorization: Bearer reader-token'
```

Example response:

```json
{
  "nodes": [{"id": "node-a"}, {"id": "node-b"}],
  "next_cursor": "node-b"
}
```

Continue with `GET /v1/nodes?limit=2&after=node-b`. The cursor is exclusive and based on entity ID ordering. Edge pagination applies visibility filtering for the current token.

## Query requests

Send the Cypher-style query in the JSON request body:

```bash
curl -X POST http://localhost:8080/v1/query \
  -H 'Authorization: Bearer reader-token' \
  -H 'Content-Type: application/json' \
  -d '{"cypher":"MATCH (n:Person) RETURN n"}'
```

Use `"explain": true` to return the plan instead of executing the query. Query language support and constraints are described in [Query syntax]({{< relref "queries.md" >}}).

## Data durability and index recovery

Pebble is the source of truth; Bleve provides query indexing. CQ marks the index dirty before an indexed write and clears the marker only after the index update succeeds. If the index update fails, queries are rejected until the store is reopened. On startup, CQ rebuilds a dirty Bleve index from Pebble before serving queries.

Import data using `go run ./cmd/cq import graph.json`; the Cobra import command writes directly to the configured data directory and does not require the HTTP server to be running. Select the directory with `CQ_DATA_DIR` or `--data-dir` (before or after `import`). See [Load data]({{< relref "data.md" >}}).
