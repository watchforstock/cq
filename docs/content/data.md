---
title: "Load data"
description: "Import a graph from JSON or write nodes and edges through the HTTP API."
weight: 20
---

CQ accepts graph data from a JSON file using the import command, or incrementally through its HTTP API.

## Import a JSON file

Create a JSON object containing one or more of `ontology`, `nodes`, and `edges`:

```json
{
  "ontology": [
    {"name": "Vehicle", "properties": ["make", "model"]},
    {"name": "Car", "parents": ["Vehicle"], "properties": ["doors"]}
  ],
  "nodes": [
    {
      "id": "Person:Individual:person-1",
      "properties": {"name": "Ada"}
    },
    {
      "id": "Vehicle:Car:car-1",
      "properties": {"make": "Example", "model": "Roadster", "doors": 2}
    }
  ],
  "edges": [
    {
      "id": "owns-1",
      "from": "Person:Individual:person-1",
      "to": "Vehicle:Car:car-1",
      "type": "OWNS",
      "properties": {"since": 2024},
      "security": "public"
    }
  ]
}
```

Import into the configured data directory (defaults to `cq-data`):

```bash
go run ./cmd/cq import graph.json
```

Stop the CQ server before importing into its data directory; the server and importer cannot open the same store at the same time.

Use `CQ_DATA_DIR` to select a directory, or pass `--data-dir` before or after the `import` subcommand:

```bash
CQ_DATA_DIR=./my-graph go run ./cmd/cq import graph.json
# alternatively, either placement is accepted:
go run ./cmd/cq --data-dir ./my-graph import graph.json
go run ./cmd/cq import --data-dir ./my-graph graph.json
```

Run `go run ./cmd/cq --help` or `go run ./cmd/cq import --help` for generated command help.
The import command reports record counts and elapsed import time.

The importer reads the JSON file in passes and writes nodes and edges in batches rather than loading the full graph into memory. Ontology parents must appear before their child types in the `ontology` array. Nodes are imported before edges, regardless of the order of those sections in the JSON document.

Node IDs can use the form `<type>:<subtype>:<value>`, for example `Person:Individual:person-1`. The Cypher label is the first two components (`Person:Individual`). An edge can reference a canonical ID before a node record is added; CQ creates a property-less node with that label. Add the node later to attach properties. IDs that do not encode a type and subtype remain supported, but their nodes must be created before an edge references them.

When writing a canonical node, CQ infers its `type` and label from the ID. If you supply the optional `type` field, it must match either the first ID component or the composite label.

If an import fails, already committed batches remain stored. The command reports completed counts; correct the input and run the import again. Records with the same IDs are replaced.

## Add records through the HTTP API

Use `POST /v1/nodes` and `POST /v1/edges` for individual records. Each request must include the bearer token and JSON content type:

```bash
curl -X POST http://localhost:8080/v1/nodes \
  -H 'Authorization: Bearer local-dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"id":"Person:Individual:person-2","properties":{"name":"Grace"}}'
```

To insert multiple edges in one durable batch, call `POST /v1/edges/batch`:

```bash
curl -X POST http://localhost:8080/v1/edges/batch \
  -H 'Authorization: Bearer local-dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"edges":[
    {"id":"owns-2","from":"Person:Individual:person-2","to":"Vehicle:Car:car-1","type":"OWNS","security":"public"},
    {"id":"owns-3","from":"Person:Individual:ada","to":"Vehicle:Car:car-2","type":"OWNS","security":"public"}
  ]}'
```

Canonical endpoint nodes are inferred when absent; endpoints with legacy IDs must already exist. If `id` is omitted, CQ derives the edge ID from its source, type, and target. Batch requests must include at least one edge.

## Communication event times

For communication records, use a unique, stable edge ID for every event. Repeated events between the same entities must not share an ID; CQ treats an existing ID as a record replacement.

Add integer `start_time` and `end_time` properties as Unix timestamps in milliseconds. CQ interprets the event interval as UTC `[start_time, end_time)`, requires both values together, and rejects an end time before the start. An event with identical start and end times is treated as an instantaneous event in its start-time day. To bound index fan-out, a single event may span at most 36,600 UTC days.

CQ maintains versioned Pebble indexes and summaries for these timed edges as they are written. It rebuilds the temporal indexes from stored edges if the summary version is missing or outdated.

## Ontology

Ontology types describe permitted node properties and optional parent types. Create a parent before its child using `POST /v1/ontology`, or include them in parent-first order in an import file. If a node has a type known to the ontology, its properties must be accepted by that type or one of its ancestors. Types not defined in the ontology can still be used without this schema validation.

`GET /v1/ontology` returns the node ontology plus observed relationship types and their properties. The graph explorer uses this information for query completion.

## Visibility labels

An edge can have a `security` visibility expression, such as `public&employee`. The labels available to a request come from its bearer token configuration; callers cannot supply or override them. An edge is returned by a query or edge-read endpoint only when the token satisfies the edge's expression. An empty expression is visible to every configured token.

See [Security and API access]({{< relref "api.md#authentication-and-visibility" >}}) for token configuration.
