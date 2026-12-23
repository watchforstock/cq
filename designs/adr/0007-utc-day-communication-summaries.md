# ADR 0007: UTC-day temporal indexes and communication summaries

- Status: Accepted
- Date: 2026-12-23

## Context

Communication data can contain very large numbers of edges with time intervals. Exact event queries should avoid reading unrelated records, and common complete-day aggregates should avoid reading the raw event records entirely. Summary use must not reduce visibility enforcement or event-level fidelity.

## Decision

Represent temporal edge properties `start_time` and `end_time` as integer Unix milliseconds in UTC. Require both properties, use half-open intervals `[start_time, end_time)`, reject reversed bounds, and cap a single event's temporal-index fan-out at 36,600 UTC days.

Maintain versioned Pebble event-ID postings for each UTC day an event is active. Maintain daily counts by ordered `(from, to)`, relationship type, and exact security expression. Store both start-day event counts and active-day counts:

- Start-day counts count an event on the UTC day it begins.
- Active-day counts count it on every UTC day overlapped by its interval.

Use postings to narrow raw event queries, then check exact timestamps and edge visibility. Use summaries only for eligible complete-day grouped counts. Evaluate each summary's security expression before combining counts. Unsupported or partial-day aggregate shapes fall back to raw events, not approximate results. Rebuild the versioned temporal index from canonical edges when required.

Communication event IDs are expected to be unique and stable and not reused by loaders. CQ's existing store behavior still replaces a record if an existing ID is written again.

## Consequences

- Full-day communication aggregates can avoid raw edge reads while remaining exact for the defined start-day or one-day active-day semantics.
- Partial-day and unsupported aggregates retain exactness at the cost of reading candidate events.
- Every timed-edge write has additional Pebble index and summary write amplification.
- A long event may create many day postings, bounded by the configured maximum.
- Security expressions become a summary dimension; frequently changing expressions can increase summary cardinality.

## References

- [Temporal index implementation](../../temporal.go)
- [Communication data contract](../../docs/content/data.md)
- [Temporal query syntax](../../docs/content/queries.md)
