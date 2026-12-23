# CQ primary with read-only satellites

## Status

Proposal for a future replicated CQ deployment. This is not implemented.

## Goals

- Preserve one authoritative writer and a simple write-consistency model.
- Scale read/query throughput by routing reads to independent CQ satellites.
- Keep existing local storage technology: Pebble is canonical state, while Bleve and temporal summaries are derived/query structures.
- Make replication lag and read consistency explicit to clients and operators.
- Keep edge visibility expressions enforced identically on primary and satellites.

## Non-goals

- Sharding the graph across machines. Every satellite holds a complete replica.
- Multi-primary writes or automatic conflict resolution.
- Claiming zero replication lag or linearizable reads from an asynchronous satellite.
- Using satellites as independent ingestion targets.

## Proposed topology

```text
             Writes + reads                     Reads
Client -----------------------> +----------+ <-------------------+
                                | Primary  |                     |
                                | Pebble   |                     |
                                | Bleve    |                     |
                                +----+-----+                     |
                                     | ordered change stream     |
                      +--------------+----------------+          |
                      |                               |          |
                 +----v---------+                +----v---------+
                 | Satellite 1  |                | Satellite N  |
                 | full replica |                | full replica |
                 +--------------+                +--------------+
```

The primary accepts all mutations and can continue serving reads. Satellites serve read-only APIs and queries from replicated state. A load balancer or client-side router distributes eligible reads across healthy satellites. Writes attempted against a satellite fail explicitly; a satellite must not silently forward writes unless a later product decision introduces a dedicated gateway role.

## Replication model

### Replicate canonical changes, not Bleve files

Use an ordered, durable change log on the primary. A committed mutation should contain:

- A cluster-wide monotonically increasing sequence number.
- A stable mutation ID for retry deduplication.
- The mutation type and canonical node, edge, or ontology payload.
- The primary's shard/store epoch and a checksum.

Append the change record in the same Pebble batch as the canonical update and any local endpoint/temporal indexes. A write is acknowledged only after the durable batch containing both the record and log entry commits. The primary's Bleve update can remain rebuildable and should continue to use CQ's dirty-marker/recovery approach; satellite correctness must not depend on copying a live Bleve index directory.

Satellites consume changes in sequence order, apply them idempotently to local Pebble, update local endpoint and temporal indexes, then update or rebuild Bleve. A satellite publishes an applied watermark only after canonical state and all query structures required by its readiness policy are consistent through that sequence. If a derived index update fails, it must stop advertising the affected capability and recover from Pebble before serving queries that rely on it.

### Snapshot plus stream bootstrap

For a new or badly lagging satellite:

1. Create a consistent Pebble snapshot at sequence `S`.
2. Transfer and verify the snapshot and metadata.
3. Rebuild Bleve and any temporal summary indexes locally, or transfer a verified versioned snapshot of those structures.
4. Replay the primary change log starting at `S+1`.
5. Mark the satellite ready once it reaches the configured lag/watermark target.

The change log needs retention management. Do not truncate records that any registered satellite still needs; require an expired satellite to bootstrap from a fresh snapshot. Log compaction and snapshot transfer should be bounded and resumable.

### Changes that must replicate

Replicate all canonical state affecting query results: node and edge create/replace operations, ontology changes, schema/version metadata, and any future authorization-relevant graph data. API bearer-token configuration may remain deployment-local, but operators must distribute equivalent token-to-label mappings to primary and satellites. Do not replicate secrets through the graph change log.

## Read routing and consistency contract

Keep the primary eligible for reads so it can serve strong reads and act as a fallback. Satellites are selected only when their health, index readiness, and lag satisfy the request's read policy.

Recommended read policies:

| Policy | Routing | Guarantee |
| --- | --- | --- |
| `primary` | Primary only | Read-your-writes and primary-local consistency |
| `bounded_staleness` | Satellite whose lag is below a configured bound; otherwise primary or explicit error | Result may omit recent writes within the stated bound |
| `at_least(sequence)` | Any satellite with applied watermark at least the requested sequence | Includes all writes through that sequence |
| `eventual` | Any ready satellite | May be stale; response reports its applied watermark |

The primary can return the acknowledged write sequence in mutation responses. A caller that needs read-your-writes can pass that sequence on a later query; the router waits for a satellite to catch up or routes the query to the primary. The default should remain `primary` until clients can observe and request watermarks; silently routing an ordinary query to a stale replica is surprising.

For queries that hold a store read lock, capture the satellite's applied watermark once at query start. All local scans, Bleve lookups, and temporal summaries must describe that same applied state. Return the watermark and serving node in response metadata or headers. `EXPLAIN` should state whether it will use primary or satellite data and include the selected replica watermark and lag.

## API and deployment roles

Add an explicit deployment role, for example:

```text
CQ_ROLE=primary
CQ_ROLE=satellite
CQ_PRIMARY_URL=https://cq-primary.internal
CQ_REPLICATION_TOKEN=...
```

Exact configuration names are open; role behavior is not:

- **Primary:** serves current API routes, accepts all writes/imports, serves reads, and publishes the durable replication stream.
- **Satellite:** opens its own data directory, accepts the internal replication stream, serves read-only queries and reads, rejects mutation and import commands, and exposes replication status.
- **Router/load balancer:** directs writes to the primary and distributes reads according to their requested consistency. This can be a separate service or a deployment layer; it should not be conflated with a satellite's storage process.

Potential operational endpoints/metrics include:

- `GET /replication/status`: role, primary identity, applied sequence, primary head, lag, last apply time, and readiness.
- Replication apply throughput, bytes, errors, retries, snapshot duration, queue depth, and index rebuild status.
- Query count/latency by serving role and consistency policy.

Protect the replication stream with mutual TLS or equivalent authenticated transport. A satellite must authenticate the primary and reject sequence gaps, checksum mismatches, and unrecognized protocol versions.

## Index and summary handling

Pebble remains authoritative. Satellites can receive canonical changes and maintain their own Bleve index, edge endpoint indexes, and temporal event postings/security-partitioned daily summaries. This lets the existing local query planner run without remote fan-out.

There are two derived-state strategies:

1. **Recompute on apply:** deterministically update indexes and summaries from each canonical change. This minimizes replication bandwidth and keeps derived data rebuildable, but adds satellite CPU and write amplification.
2. **Replicate derived deltas:** include versioned Bleve-independent index/summary operations with each change. This can reduce satellite computation but couples the wire format to index schema and makes recovery/versioning more complex.

Prefer recompute-on-apply initially. If a satellite is behind, bound apply batch size and expose readiness accurately. Do not serve a query against a partially applied edge batch: the canonical edge, endpoint indexes, and temporal summary updates must become visible as one replica sequence boundary.

## Security and privacy

- Run the same bearer-token-to-authorization-label policy on primary and satellites.
- A satellite evaluates edge visibility locally for every query, edge read, and summary aggregation.
- Replication service credentials are separate from client API tokens and grant no client query access.
- Replicate visibility expressions as canonical edge data; never pre-filter replication based on a subscriber's labels.
- Do not expose protected summary counts, lag diagnostics tied to sensitive tenants, or raw replication payloads to ordinary API callers.
- Audit which node served a query and which consistency policy was used, without logging bearer tokens or protected record payloads.

## Failover and split-brain prevention

The primary is the only writer. A satellite must not become writable just because it cannot reach the primary. The simplest first release requires an operator to promote one satellite after fencing the old primary (power/network isolation, storage fencing, or a consensus-backed lease). Promotion records a new cluster epoch. Every write includes the epoch; old-epoch primaries reject writes after they regain connectivity.

Automatic failover requires a quorum or external lease/fencing service. A health check alone cannot safely distinguish a failed primary from a network partition. If automatic promotion is not implemented, document manual recovery and accept that primary failure makes writes unavailable until an operator acts.

Promotion may lose writes acknowledged by the old primary but not yet replicated. Report the promoted watermark and the possible loss window. If zero acknowledged-write loss is a requirement, primary acknowledgement must wait for a synchronous replica quorum, reducing write availability and latency; that is a separate consistency mode and operational trade-off.

## Failure behavior

- A satellite that falls outside its configured lag bound is removed from eligible read pools.
- If no satellite meets an `at_least` watermark, wait up to the query deadline, then route to primary if permitted or return an explicit consistency-unavailable error.
- A replication gap or checksum error pauses that satellite; never skip ahead and mark it ready.
- A Bleve or temporal-index failure makes the satellite unready for affected query plans until rebuilt.
- Primary writes fail if the durable local commit or change-log append fails.
- Read-only satellite write attempts return a clear `405` or `409` response with the configured role; they do not pretend to succeed.
- Backpressure slow satellites or require snapshot bootstrap rather than retaining an unbounded change log forever.

## Migration path

1. Add a durable, ordered mutation log to the primary in the same Pebble batch as canonical writes.
2. Add an internal replication protocol with checksums, watermarks, idempotent apply, and a status endpoint.
3. Bootstrap one satellite from a consistent snapshot; rebuild its Bleve, endpoint, and temporal indexes.
4. Verify replication after each mutation type, restart, log gap, and index rebuild.
5. Add an external read router with primary, bounded-staleness, and at-least-watermark policies.
6. Benchmark query throughput and replication lag with realistic writes; add replicas only when their catch-up capacity is sufficient.
7. Add operator-fenced promotion. Add automatic failover only with a tested quorum/lease design.

## Acceptance criteria

- Every satellite reports an applied watermark that advances only after all local query indexes are consistent through it.
- A query with `at_least(S)` never returns data older than acknowledged sequence `S`.
- A stale satellite is excluded from bounded-staleness routing and is not silently treated as current.
- Summary-backed temporal counts match primary results for each authorization set and replica watermark.
- Satellite writes are rejected; primary writes remain durable and replayable after a restart.
- Tests cover replay duplicates, restart during apply, snapshot-to-stream handoff, checksum/gap failure, and primary fencing.
- Load tests show improved aggregate query throughput while measuring replication lag and the impact of writes on satellites.

## Open decisions

- Whether replication initially uses an embedded log in Pebble or a separate durable log service.
- Whether primary acknowledgements are local-durable or require one or more synchronous satellite acknowledgements.
- Whether the read router is a CQ process, a separate proxy, or an external load balancer with watermark-aware client support.
- How many hours of log to retain before requiring snapshot bootstrap.
- Whether satellites serve list/read APIs as well as queries, and how cache or HTTP response metadata exposes watermarks.
