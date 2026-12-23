# ADR 0002: Pebble source of truth and rebuildable indexes

- Status: Accepted
- Date: 2026-12-23

## Context

Queries need indexed candidate selection and efficient adjacency traversal, but secondary indexes must not become the only copy of graph data. CQ also needs a clear recovery path when a derived index write is interrupted.

## Decision

Store canonical node, edge, ontology, and local index records in Pebble. Use Bleve for property/type candidate lookups. Maintain endpoint and temporal indexes as derived Pebble keyspaces. Treat canonical entity records as authoritative and make derived query indexes versioned and rebuildable.

For a write that updates both Pebble and Bleve, persist the canonical change with a durable dirty marker before applying the Bleve batch. If the process restarts with a dirty marker, rebuild Bleve from Pebble before serving queries. Version additional persisted index formats and rebuild them from canonical records when the format changes.

## Consequences

- Query indexes can be recreated without losing canonical graph data.
- Writes may require recovery work after a secondary-index failure; queries fail closed while Bleve is dirty.
- Rebuild time grows with the graph size and requires operational capacity.
- Pebble batches keep canonical edge updates and Pebble-resident endpoint/temporal indexes atomic; Bleve remains a separately maintained derived index.

## References

- [Store implementation](../../store.go)
- [Temporal index implementation](../../temporal.go)
- [Data durability documentation](../../docs/content/api.md)
