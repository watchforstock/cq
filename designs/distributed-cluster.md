# Distributed CQ cluster with sharded data

## Status

Proposal for a future distributed CQ deployment. This is not implemented.

## Goals

- Store a graph larger than one machine's practical storage and query capacity.
- Distribute ingestion and query work across CQ nodes.
- Execute a single graph query over data owned by multiple machines.
- Preserve CQ's Cypher-style query semantics, edge visibility expressions, temporal summaries, and explainability.
- Continue using Pebble as each shard's durable store and Bleve as a rebuildable local query index where practical.

## Non-goals for the first version

- General multi-record ACID transactions across shards.
- Transparent support for every Cypher feature.
- Automatic balancing of arbitrary hot keys without a measurable benefit.
- Treating Bleve indexes or temporal summaries as the source of truth.

## Current constraints

CQ is a single process with one Pebble database and one Bleve index. Query planning selects a selective local node or edge lookup, then traverses Pebble endpoint indexes. Each edge has a unique ID, endpoints, properties, and a visibility expression. Temporal event postings and daily summaries are maintained beside raw records. None of these local indexes currently route a request to another process or coordinate distributed query work.

The main distributed challenge is graph locality: a path can cross an arbitrary number of entities, and a selective anchor may be on a different machine than its neighboring relationships. Distribution therefore needs both an ownership scheme and a coordinator that can execute and merge work across owners.

## Proposed topology

```text
                         +-------------------+
Client ---------------->| Query/API gateway |
                         +---------+---------+
                                   |
                    +--------------+---------------+
                    |              |               |
              +-----v------+ +-----v------+ +------v-----+
              | CQ shard 0 | | CQ shard 1 | | CQ shard N |
              | Pebble     | | Pebble     | | Pebble     |
              | Bleve      | | Bleve      | | Bleve      |
              +------------+ +------------+ +------------+
                    \              |               /
                     +-------------+--------------+
                          shard-map / metadata
```

The gateway parses and validates requests, authenticates once, builds a distributed plan, dispatches shard-local work, and merges results. Shards own records and local indexes; they do not independently reinterpret client-supplied authorization labels. The authorization labels come from the authenticated request context and are sent only over authenticated, mutually trusted internal connections.

The shard map is cluster metadata, not a client option. It maps partition keys to shard owners and includes a monotonically increasing map epoch. A consensus-backed metadata service or a small Raft group is recommended so nodes cannot make conflicting ownership decisions during reconfiguration. CQ should avoid embedding shard membership as an eventually consistent configuration file once writes are enabled.

## Data placement

### Nodes

Assign each node by a stable hash of its node ID:

```text
nodeShard(nodeID) = rendezvousHash(nodeID, activeShardSet)
```

Keep the ID-to-shard function deterministic for a given map epoch. The gateway needs routing metadata to retrieve or update a node by ID. Ontology is cluster-level metadata and should be replicated to every shard (or served from the metadata service); queries must plan against one consistent ontology version.

### Edges

The initial recommended ownership is by source endpoint:

```text
edgeShard(edge) = nodeShard(edge.from)
```

This makes outgoing traversal and source-centered communication queries local after resolving the source node. It also keeps all edges emitted by one source together. Since CQ supports incoming and undirected traversal, maintain a target-to-edge-shard routing directory. The directory maps a target node ID to the shards that have incoming edges for it. It can be implemented as shard-local target indexes plus a compact cluster-level directory, updated atomically with edge ownership changes.

Alternative placement policies have different costs:

| Policy | Benefit | Cost |
| --- | --- | --- |
| Hash edge ID | Even edge distribution; simple unique-ID ownership | Almost every endpoint traversal is remote or broadcast |
| Hash source node | Local outgoing traversal; good for source-oriented workloads | Reverse traversal needs target routing; high-degree sources can be hot |
| Hash unordered endpoint pair | Both directions for one pair are local; good for communication pairs | Multi-hop paths cross shards frequently; all edges for a pair can be hot |
| Configurable partition key | Can align with tenant or domain boundaries | Requires workload knowledge and can create skew |

Use source ownership for an initial implementation, but keep the ownership abstraction replaceable. If a customer's query workload is overwhelmingly pair- and time-oriented, pair ownership may be a better configured policy. Do not silently choose a policy that causes edge IDs or node IDs to have inconsistent owners.

Each shard stores the canonical edge record and all local derived structures in one Pebble write batch: outgoing/incoming endpoint indexes, Bleve document, temporal event postings, and per-pair security-partitioned summaries. Edge IDs are globally unique, so an ID lookup should route to exactly one owner. If nodes are replicated to simplify edge validation or result assembly, designate one authoritative owner and treat replicas as caches, not additional writers.

### Skew and rebalancing

Monitor bytes, edge counts, query load, and endpoint degree per shard. Rendezvous hashing limits remapping when shard membership changes, but it does not solve a single high-degree or high-volume source. Handle that later with virtual partitions or a salted hot-key scheme; such schemes require the query router to fan out across the salts. Rebalancing should be an explicit copy, verify, cutover, and cleanup workflow:

1. Copy a shard range to the destination and record a snapshot watermark.
2. Stream subsequent mutations while the original remains authoritative.
3. Verify record counts, checksums, local-index versions, and temporal summary totals.
4. Update the shard map atomically to a new epoch.
5. Fence the old owner from accepting writes for the moved range.
6. Retain the old copy for a bounded rollback window, then remove it.

## Distributed query execution

### Planning

The coordinator parses a query once into a validated logical plan. Each shard supplies or maintains local cardinality estimates for its owned records and index selectivity. The coordinator compares estimated work across candidate anchors instead of assuming that a local cardinality is a cluster-wide count.

For an indexed candidate lookup, dispatch the predicate to relevant shards in parallel. If the coordinator can derive a restricted shard set from a node ID, tenant, edge owner, or partition key, route directly. Otherwise, broadcast only to shards that can contain the requested record type. Merge local candidate streams, then perform path expansion.

For path queries, use batched frontier expansion:

1. Start from the globally most selective candidate anchor.
2. Group frontier entities by owner shard.
3. Ask those owners for matching adjacent edge IDs and endpoint IDs.
4. Route the next frontier by endpoint ownership.
5. Repeat until the path is complete, applying edge type, time, property, and authorization predicates as early as possible.
6. Merge duplicate paths and enforce global `ORDER BY`, `SKIP`, `LIMIT`, and result caps at the coordinator.

Use request IDs, bounded batches, cancellation propagation, and per-query deadlines. Avoid one RPC per edge: adjacency requests must accept a batch of endpoint IDs and return bounded result streams. A shard that owns a selective edge candidate can return its adjacent endpoint IDs and edge payloads in one response.

### Temporal queries and summaries

Keep temporal postings and summaries local to the edge owner and update them atomically with the raw edge. The coordinator can use shard-level UTC-day bucket counts to estimate which shards are relevant, but those estimates must not expose protected counts to a caller. Exact summary aggregation is possible by asking each relevant shard for its authorization-filtered partial count and summing partials at the coordinator.

For summary-backed counts, each shard evaluates the authenticated labels against its exact security-expression partitions before returning a partial. Never sum unfiltered per-expression counts centrally. Raw event queries return raw records only after each shard checks exact timestamps and the event's security expression. A query that combines a summary-eligible aggregate with unsupported filters must fall back to raw events or reject the plan; it must not silently omit predicates.

### Result and aggregation merge

Each shard returns typed partial results, not API-shaped final JSON. The coordinator performs global grouping, aggregate combination, sorting, windowing, and deduplication. `COUNT` partials are additive only when each raw edge has exactly one owner and a path is not duplicated by replicated node or index data. `ORDER BY` requires a global merge of sorted shard streams or a coordinator-side sort under a configured memory bound.

`EXPLAIN` should show the coordinator plan, selected anchor and owner fan-out, local access paths, estimated remote round trips, shard map epoch, and whether the plan is exact, summary-backed, or approximate. A missing or stale shard estimate must be reported as unknown or conservative, never a success-shaped zero.

## Consistency and writes

The first sharded release should make each record write atomic on its owning shard and explicitly avoid claiming a cross-shard transaction. A node and an edge may be written to different shards. Canonical IDs can provide endpoint type information without pre-creating the node, but the coordinator must ensure any inferred endpoint is resolvable before accepting the edge. For legacy opaque IDs, provide a coordinator operation that creates required nodes before edges or use a two-phase reservation protocol for node existence.

For edge IDs, the metadata/routing layer must ensure one owner per unique ID. An edge upsert routes to that owner; an update that changes `from` must move ownership via a fenced migration, not update only the old shard. Since loaded IDs are unique and will not be reused, immutable event IDs can simplify communication ingestion, but the API must still define whether duplicate delivery is idempotent or an error.

Recommended initial consistency contract:

- A successful write is durable on its owning shard before acknowledgement.
- Reads routed after the write use a shard-map epoch at least as new as the write's owner epoch.
- Cross-shard queries are snapshot-consistent only if all shards can serve a common logical timestamp; otherwise document them as per-shard consistent and expose the observed watermarks.
- No global snapshot guarantee is claimed until a distributed snapshot/barrier mechanism is implemented.

If users require atomic graph updates across shards, add a distributed transaction protocol only after defining the failure and recovery model. Avoid a best-effort coordinator that reports success after only some shard writes.

## Security

- Authenticate external requests at the gateway; use mutually authenticated shard-to-shard transport.
- Derive authorization labels only from trusted token configuration.
- Preserve edge-level visibility checks on every shard, including summaries and list/read APIs.
- Do not use raw protected counts as public cost estimates or leak them in `EXPLAIN`.
- Treat shard RPC requests as untrusted inputs and validate query fragments, bounds, and authorization context.
- Audit query IDs, caller identity, shard owners, and filtered-result counts without logging credentials or protected payloads.

## Failure handling and operations

- A shard timeout should fail the distributed query explicitly unless a documented partial-results mode is requested. Do not present a partial graph as complete.
- Retry only idempotent reads or writes with stable idempotency keys.
- Maintain per-shard health, write availability, replication/rebuild state, query latency, queue depth, and temporal-index lag.
- Shard startup must validate Pebble data, local index versions, temporal summaries, and the current shard-map epoch before becoming query-ready.
- Back up both canonical shard data and the cluster metadata needed to locate it. Local Bleve indexes are rebuildable; ownership metadata is not.
- Apply backpressure when a shard is overloaded instead of allowing gateway fan-out to multiply its load.

## Migration path

1. Add a shard interface around local `Store` operations and a coordinator that can run against one local shard. Preserve single-process behavior as the one-shard deployment.
2. Add stable node/edge ownership, metadata epochs, internal RPCs, and explicit placement for writes.
3. Add local statistics and distributed `EXPLAIN`; validate routing with exact-ID reads and writes.
4. Implement parallel indexed lookup and batched frontier expansion for the existing query subset.
5. Add coordinator aggregation, ordering, and global limits; include security and temporal summary cases in distributed feature tests.
6. Add snapshot-based rebalancing and shard recovery before claiming production cluster availability.

## Acceptance criteria

- A query across two or more shards returns the same rows as the equivalent single-store graph for supported patterns.
- A selective lookup contacts only shards that could own its candidates.
- Directed, reverse, and undirected traversal return correct paths without duplicate self-loops or replicated-edge duplication.
- Security expressions produce identical visibility on single-shard and distributed queries, including summary-backed counts.
- Timeouts, stale map epochs, missing shard responses, and partial writes are surfaced explicitly.
- Benchmarks report coordinator overhead, shard fan-out, network bytes, and query latency against a single-node baseline.

## Open decisions

- Whether node ownership and edge ownership should be independent, or nodes should be replicated to simplify traversal.
- Whether the initial API promises only per-shard consistency or adds a global snapshot token.
- Whether the metadata control plane is embedded Raft or an external consensus service.
- Which placement policy best matches initial customer workloads and how hot endpoints are split.
- Whether the public API exposes partial results as a separate, opt-in contract.
