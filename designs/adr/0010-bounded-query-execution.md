# ADR 0010: Bounded query execution and cancellation

- Status: Accepted
- Date: 2026-12-23

## Context

Unbounded graph traversals and aggregations can consume excessive memory, CPU, and request time. API clients also need query work to stop when the request is no longer useful.

## Decision

Cap query results and aggregation groups at 10,000. Support `LIMIT` and `SKIP` with bounded non-negative integer values and stop unordered traversal early when a limit is satisfied. The HTTP query API applies a 30-second deadline and propagates request cancellation into query execution.

If a result exceeds a hard cap, fail explicitly rather than silently returning a truncated result.

## Consequences

- A query cannot use CQ as an unbounded export mechanism; callers should page or narrow queries.
- Some valid large result sets require more selective predicates or a separate export workflow.
- Cancellation improves resource reclamation after client disconnects but does not replace server-side capacity management.

## References

- [Query execution](../../query.go)
- [API timeout](../../api.go)
- [Query guide](../../docs/content/queries.md)
