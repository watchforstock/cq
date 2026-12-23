Design
======

System description
------------------

CQ is a structured graph store designed to store data and answer queries from users. Key features:
- Queryable using Cypher
- Each edge in the graph contains a security expression (using the Accumulo security model) allowing data to be filtered based on a user's permissions
- Node labels and node/edge properties are indexed for candidate lookup; edge traversal uses on-disk endpoint indexes and applies security expressions
- A query optimisation engine can select the most discriminating part of the Cypher query to start with
- Node types are defined through an hierarchal ontology meaning that a cypher query for a vehicle node could match a car or van node using the ontology to expand the query to the options (noting that there could be concrete vehicle nodes as well as car or van present). The ontology also defines the acceptable properties for each entity type

Architecture
------------

CQ is an application that runs as a single Go executable. It accepts queries over a REST API and serves a React/Material UI graph explorer from `/`.

The frontend is built with Vite into static assets and embedded in the Go executable with `go:embed`; serving the UI does not require Node.js at runtime. `/v1/query` is used for both query execution and explain-plan requests, while `/api` provides endpoint discovery.

Node and edge records are stored in Pebble; node labels and node/edge properties are indexed in Bleve for candidate selection. Queries read records from disk rather than keeping the graph in memory. `AddNodes` and `AddEdges` batch durable Pebble writes, and both node and edge batches are submitted to Bleve as single indexing batches. Existing edge documents are reindexed from Pebble on startup.

The `cq import` command loads JSON files containing ontology, node, and edge arrays in dependency order. It rereads the file in streaming passes and commits nodes and edges in bounded batches.

Query planning uses Bleve cardinality estimates to choose a selective node pattern or indexed edge-property predicate as the traversal anchor. A selective edge lookup can seed a path at any relationship, after which the planner walks both sides of the path through Pebble's on-disk indexes. Supported edge property equality and numeric range predicates are included in candidate lookups; remaining predicates and security expressions are checked before a result is emitted. Pebble maintains outgoing and incoming edge indexes alongside each canonical edge record. These indexes are updated in the same durable batch as edge writes, and existing stores rebuild them on startup when the index-version marker is absent. A persisted edge count supports traversal selection: when an endpoint's adjacency covers at least 80% of the graph, the query uses a sequential edge scan rather than many individual record reads.

Edges with integer `start_time` and `end_time` Unix-millisecond properties also participate in a versioned UTC-day temporal index. Pebble stores event-ID postings for each active day and daily per-pair counts partitioned by direction, relationship type, and exact security expression. Temporal metadata is updated atomically with canonical edge writes and rebuilt from edge records when its version marker is absent. The planner uses bucket cardinalities for time-filtered candidates and can answer eligible complete-day grouped counts from summaries without reading the raw communication edges. Exact timestamp predicates and authorization expressions are still applied; partial-day and unsupported aggregate queries fall back to raw records.

Godog scenarios verify selective edge-property planning and assert that a query scans at most 1 of 1,000 edges when the property index yields one candidate. Performance tests are also opt-in with the `large` build tag. They cover both a 10,000-edge hub graph and a diverse graph with 448 nodes and 10,000 edges, where a selective query returns only a small subset. These workloads report indexing and query durations and are used with CPU and allocation profiles to guide optimization.