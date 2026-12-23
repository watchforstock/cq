# ADR 0004: Edge-level visibility expressions

- Status: Accepted
- Date: 2026-12-23

## Context

Different callers may be permitted to see different relationships in the same graph. Filtering only at an API endpoint would be unsafe because queries, aggregates, and direct edge reads all need consistent visibility behavior.

## Decision

Store an optional Accumulo-style visibility expression on each edge. Support conjunction, disjunction, negation, and parentheses. Configure bearer tokens on the server as mappings to authorization labels; derive labels from the authenticated token and never accept caller-supplied labels as authorization.

Evaluate edge visibility during path traversal and edge reads. In summary-backed temporal queries, partition summaries by the exact visibility expression and evaluate each expression against the caller's labels before including its counts.

## Consequences

- Visibility is enforced at the record boundary for every query path.
- An empty edge expression is visible to every authenticated caller.
- Token and label configuration must be distributed consistently wherever CQ serves reads.
- Aggregations and explain output must not expose protected data by bypassing edge-level checks.

## References

- [Security implementation](../../security.go)
- [Authentication implementation](../../auth.go)
- [Security and API documentation](../../docs/content/api.md)
