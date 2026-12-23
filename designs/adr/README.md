# CQ Architecture Decision Records

This directory records architectural decisions reflected in CQ's current implementation and user-facing contracts. These ADRs document the current system; they are not a roadmap and do not imply support for unimplemented features.

## Decisions

1. [Single-process Go service](0001-single-process-go-service.md) — keep the server and local graph store in one Go application.
2. [Pebble source of truth and rebuildable indexes](0002-pebble-source-of-truth.md) — persist canonical records in Pebble and derive search indexes.
3. [Property graph with ontology validation](0003-property-graph-and-ontology.md) — use flexible properties with optional hierarchical node ontology.
4. [Edge-level visibility expressions](0004-edge-visibility-expressions.md) — evaluate Accumulo-style labels per edge using server-configured bearer tokens.
5. [Focused Cypher-style query language](0005-focused-cypher-query-language.md) — implement a documented subset with ANTLR and explicit planning.
6. [Endpoint indexes and selective traversal](0006-endpoint-indexed-traversal.md) — traverse local adjacency indexes and start from selective candidates.
7. [UTC-day temporal indexes and summaries](0007-utc-day-communication-summaries.md) — index timestamped edges and answer eligible daily counts from security-partitioned summaries.
8. [Streaming JSON import and bounded writes](0008-streaming-json-import.md) — ingest in dependency order and bounded durable batches.
9. [Embedded React graph explorer](0009-embedded-react-explorer.md) — compile the frontend and embed it in the executable.
10. [Bounded queries and explicit cancellation](0010-bounded-query-execution.md) — cap result growth and respect request cancellation and deadlines.
11. [Canonical node identities and inferred endpoints](0011-canonical-node-identities.md) — derive composite labels from node IDs and infer missing edge endpoints.

Future multi-node architecture proposals are separate from these accepted current-state records: [sharded cluster](../distributed-cluster.md) and [primary with read-only satellites](../primary-and-read-satellites.md).
