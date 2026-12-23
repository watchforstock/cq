# ADR 0008: Streaming JSON import with bounded batches

- Status: Accepted
- Date: 2026-12-23

## Context

Graph imports can exceed available memory if the entire file is decoded before writing. Ontology children depend on parent types, and legacy opaque edge endpoint IDs do not provide enough information to infer missing nodes.

## Decision

Accept graph files with optional `ontology`, `nodes`, and `edges` arrays. Read the JSON file in streaming passes and apply data in dependency order: ontology, nodes, then edges. Write nodes and edges in bounded batches (currently 500 records per batch). A missing endpoint with a canonical `type:subtype:value` ID is inferred as a property-less node when its edge is inserted; missing legacy-ID endpoints are rejected.

The import is incremental rather than all-or-nothing: previously committed batches remain if a later batch fails. Re-importing records with existing IDs replaces those records.

## Consequences

- Large import files do not need to be held entirely in memory.
- Batch writes amortize durable storage and index costs.
- Canonical IDs allow edges to be ingested before endpoint properties are available.
- A failed import may leave a valid partial graph and reports completed work; operators should correct input and resume/re-run intentionally.
- The server and importer cannot concurrently open the same data directory.

## References

- [Import implementation](../../import.go)
- [Loading data guide](../../docs/content/data.md)
