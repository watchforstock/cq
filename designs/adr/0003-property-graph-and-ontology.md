# ADR 0003: Property graph with optional hierarchical ontology

- Status: Accepted
- Date: 2026-12-23

## Context

CQ must model varied entities and relationships without requiring a relational migration for each property. At the same time, applications benefit from type inheritance and validation for known node types.

## Decision

Represent graph entities as nodes and directed edges with IDs, optional types, and flexible property maps. Edges may also carry a security expression. Define an optional node ontology with parent types and allowed properties. Validate node properties against known ontology types while allowing types that have not been registered.

Resolve a query for an ontology parent type to include its registered descendants.

## Consequences

- The graph can store new property shapes without changing a global schema.
- Applications can opt into validation and inherited type matching.
- Ontology registration order matters when adding children because parents must already exist.
- The current ontology governs node properties; relationship properties are observed and indexed, but are not governed by an equivalent strict edge ontology.
- Canonical node identity and inferred edge endpoints are recorded separately in [ADR 0011](0011-canonical-node-identities.md).

## References

- [Graph model](../../model.go)
- [Ontology and loading documentation](../../docs/content/data.md)
