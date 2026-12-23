# ADR 0001: Single-process Go service

- Status: Accepted
- Date: 2026-12-23

## Context

CQ needs a deployable graph store with a query API and browser explorer, while keeping its first implementation understandable and operable without a distributed control plane.

## Decision

Implement CQ as a Go application that runs as one process and owns a local Pebble/Bleve data directory. Serve the REST API and graph explorer from that process. Keep HTTP handlers and the storage/query implementation in the same application rather than introducing separate services.

## Consequences

- Installation and deployment are simple, with one executable and one local data directory.
- Local durable writes and index maintenance can be coordinated without distributed transactions.
- A single process and storage device limit available write and query throughput and provide no built-in high availability.
- Cluster sharding and read replicas are future architectural proposals, not capabilities of the current system.

## References

- [System design](../../design.md)
- [Cluster proposal](../distributed-cluster.md)
- [Read-satellite proposal](../primary-and-read-satellites.md)
