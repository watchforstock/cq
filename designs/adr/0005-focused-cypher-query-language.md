# ADR 0005: Focused Cypher-style query language

- Status: Accepted
- Date: 2026-12-23

## Context

Users need graph-pattern queries with familiar Cypher syntax, but implementing all of Cypher would add substantial parser, planner, and execution complexity beyond CQ's current goals.

## Decision

Implement a focused Cypher-style subset. Maintain the grammar in `grammar/Cypher.g4`, generate the Go parser with ANTLR, and convert parse trees into CQ's internal query representation. Support the documented `MATCH`, property `WHERE`, `WITH`/`count`, `RETURN`, ordering, and result-window features, along with supported directed, reverse-arrow, and undirected relationships.

Document unsupported constructs rather than accepting syntax with incomplete semantics. Keep query parsing, planning, execution, tests, and user documentation aligned.

## Consequences

- Queries use familiar pattern and predicate syntax without committing CQ to full Cypher compatibility.
- Grammar changes require generated parser updates and tests.
- New syntax must preserve boolean precedence, authorization filtering, index-planning correctness, and documented fallback behavior.
- Applications requiring unsupported Cypher features must rewrite queries or extend CQ explicitly.

## References

- [Cypher grammar](../../grammar/Cypher.g4)
- [Query guide](../../docs/content/queries.md)
- [Agent guidance](../../agents.md)
