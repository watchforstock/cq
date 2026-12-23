# ADR 0006: Endpoint-indexed traversal and selective planning

- Status: Accepted
- Date: 2026-12-23

## Context

Scanning every edge for each graph traversal becomes expensive as edge counts grow. CQ also needs to use selective node or relationship predicates rather than always starting at the first node in a query pattern.

## Decision

Maintain outgoing and incoming Pebble indexes alongside each canonical edge. Use Bleve cardinality estimates to choose a selective node candidate set or indexed relationship-property candidate set as a query anchor. A query anchored at a relationship expands both sides through endpoint indexes. Use a sequential scan when an endpoint's adjacency covers at least 80% of the graph, avoiding excessive random reads.

## Consequences

- Selective traversals can inspect a small candidate set and only the adjacent edges needed to complete paths.
- Edge writes maintain multiple indexes and must remove old endpoint entries when replacing an existing ID.
- Endpoint-heavy or unselective patterns can still require broad scans.
- Planner estimates are local heuristics; `EXPLAIN` is available to show the selected plan.

## References

- [Planner implementation](../../planner.go)
- [Traversal implementation](../../query.go)
- [System design](../../design.md)
