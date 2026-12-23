---
title: "CQ Graph Store"
description: "User guide for running CQ, loading graph data, and querying it."
---

CQ is a single-process graph store. It stores nodes and directed edges, indexes properties for selective lookups, and provides a Cypher-style query API and browser-based graph explorer.

## Find your way around

- [Get started]({{< relref "getting-started.md" >}}): run the server and make your first request.
- [Load data]({{< relref "data.md" >}}): import a JSON graph or write records through the API.
- [Query syntax]({{< relref "queries.md" >}}): learn the supported `MATCH`, `WHERE`, aggregation, and result-window clauses.
- [HTTP API]({{< relref "api.md" >}}): endpoints, authentication, and response behavior.

CQ implements a focused Cypher-like subset; it is not a general-purpose Cypher implementation. The query guide describes the supported syntax and its current limitations.
