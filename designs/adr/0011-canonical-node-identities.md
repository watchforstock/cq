# ADR 0011: Canonical node identities and inferred endpoints

- Status: Accepted
- Date: 2026-12-23

## Context

Edges may arrive before the system has complete node records. Requiring placeholder node writes before edge ingestion adds coordination and ingestion steps, even when the endpoint's type information is already available.

## Decision

Canonical node IDs use `<type>:<subtype>:<value>`. The first two components form the composite node label and the remaining value identifies the node. Cypher node patterns can name the composite label as `(:Type:Subtype)`. The node's type and label are derived from the canonical ID; a supplied type must agree with the ID.

When an edge references a missing endpoint with a canonical ID, create a property-less node with that identity as part of the edge write. A later node write with the same ID may add properties. IDs that do not encode a type and subtype remain supported, but their nodes must exist before an edge can reference them.

Persist inferred endpoint nodes and their query-index documents atomically with edge records and indexes. Rebuild Bleve indexes when the node-label index format version changes.

## Consequences

- Edges can be ingested before endpoint properties are known, while queries can still match those endpoints by label.
- Inferred nodes are visible through normal node reads and can be enriched by later writes.
- Legacy identifiers remain compatible but cannot be used to infer absent nodes.
- A label's first component remains queryable as a broad base type; the composite label provides the exact type/subtype match.
- The index migration may rebuild Bleve from Pebble at startup.

## References

- [Node identity normalization and model](../../model.go)
- [Edge and node persistence](../../store.go)
- [Cypher grammar](../../grammar/Cypher.g4)
- [Loading data guide](../../docs/content/data.md)
- [Query syntax guide](../../docs/content/queries.md)
