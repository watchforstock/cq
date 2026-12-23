---
title: "Get started"
description: "Start CQ and make your first authenticated request."
weight: 10
---

## Requirements

- Go 1.26.2 or newer.
- Hugo is only needed if you want to build or preview this documentation site.

## Start the server

CQ requires at least one API token. Configure tokens as a JSON object whose keys are bearer tokens and whose values are arrays of authorization labels:

```bash
export CQ_API_TOKENS='{"local-dev-token":["public"]}'
go run ./cmd/cq
```

By default, the server listens on `:8080` and stores data in `cq-data/`. Override these locations with `CQ_ADDR` and `CQ_DATA_DIR`, or pass `--data-dir` to the command. Run `go run ./cmd/cq --help` for CLI help:

```bash
export CQ_ADDR=127.0.0.1:8080
export CQ_DATA_DIR=./my-graph
# alternatively, start the server with:
go run ./cmd/cq --data-dir ./my-graph
```

At startup, CQ reports whether it is rebuilding the Bleve query index. Once the listener is open, it prints the address where it is ready to receive requests.

Keep tokens private. Do not put real tokens into source control, shell scripts shared with others, or example files.

## Open the graph explorer

Visit [http://localhost:8080/](http://localhost:8080/) and enter the configured bearer token in the explorer. The token is kept in page memory and sent with API requests. Use the query editor to run a query or request its explain plan.

The health endpoint is public:

```bash
curl http://localhost:8080/health
```

All `/v1/*` API endpoints and `/metrics` require a configured token. Include it as a bearer token:

```bash
curl http://localhost:8080/v1/ontology \
  -H 'Authorization: Bearer local-dev-token'
```

## Make a small graph

Node IDs use `<type>:<subtype>:<value>`. The first two components form the Cypher label:

```bash
curl -X POST http://localhost:8080/v1/nodes \
  -H 'Authorization: Bearer local-dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"id":"Person:Individual:ada","properties":{"name":"Ada"}}'

curl -X POST http://localhost:8080/v1/edges \
  -H 'Authorization: Bearer local-dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"id":"owns-1","from":"Person:Individual:ada","to":"Vehicle:Car:car-1","type":"OWNS","properties":{"status":"active"},"security":"public"}'
```

If a canonical endpoint such as `Vehicle:Car:car-1` does not yet exist, CQ creates it without properties; a later node write can add its properties. Legacy IDs without encoded type and subtype still require nodes to exist first. To add many edges more efficiently, use `POST /v1/edges/batch`; see [Load data]({{< relref "data.md" >}}).

Run a query with:

```bash
curl -X POST http://localhost:8080/v1/query \
  -H 'Authorization: Bearer local-dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"cypher":"MATCH (p:Person:Individual)-[r:OWNS]->(c:Vehicle:Car) RETURN p.name AS person, c.make AS make"}'
```

Read [Query syntax]({{< relref "queries.md" >}}) for predicates, ordering, pagination, and aggregation.
