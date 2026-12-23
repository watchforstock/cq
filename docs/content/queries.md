---
title: "Query syntax"
description: "Reference for CQ's supported Cypher-style MATCH query syntax."
weight: 30
---

CQ supports a focused Cypher-like query language. Keywords are case-insensitive. A query begins with `MATCH` and ends with `RETURN`; optional clauses appear in this order:

```text
MATCH pattern
  [WHERE predicate]
  [WITH grouping, count(...)]
RETURN projection
  [ORDER BY expression [ASC|DESC], ...]
  [SKIP integer]
  [LIMIT integer]
```

`WHERE` applies to the matched path before aggregation. An aggregate `WITH` can have its own `WHERE` to filter count groups. `ORDER BY`, `SKIP`, and `LIMIT` apply to the returned rows. The order of these clauses is significant.

## Match nodes and relationships

A node pattern uses parentheses, an optional variable alias, and an optional type and subtype. Node IDs use `<type>:<subtype>:<value>`; the type and subtype together are the Cypher label:

```cypher
MATCH (person:Person:Individual) RETURN person
```

For example, `Person:Individual:ada` has the label `Person:Individual`. A single-component label such as `Person` can also match all nodes with that base type.

Node and relationship aliases are used in `WHERE` and `RETURN`. Relationships can be written in the stored direction with `-[...]->`, against the stored direction with `<-[...]-`, or without constraining direction with `-[...]-`:

```cypher
MATCH (person:Person)-[owns:OWNS]->(car:Car)
RETURN person, owns, car
```

Paths may contain multiple directed relationships:

```cypher
MATCH (person:Person)-[visit:VISITS]->(hub:Hub)-[owns:OWNS]->(car:Car)
RETURN person, visit, hub, owns, car
```

Use a reverse arrow to match a stored edge from the pattern's right node to its left node:

```cypher
MATCH (car:Car)<-[owns:OWNS]-(person:Person)
RETURN car, owns, person
```

An undirected pattern matches stored edges in either orientation, with result variables following the order of the pattern. A self-loop produces one match:

```cypher
MATCH (first:Person)-[knows:KNOWS]-(second:Person)
RETURN first, knows, second
```

Node and edge patterns can include literal property maps:

```cypher
MATCH (car:Car {make: 'Example', doors: 2})-[owns:OWNS {status: 'active'}]->(person:Person)
RETURN car, owns, person
```

Properties may be strings, numbers, booleans, or `NULL`. Use single- or double-quoted strings. Optional matches, variable-length paths, multiple independent `MATCH` clauses, and pattern expressions are not supported.

## Filter properties with `WHERE`

Property predicates use an alias and property name:

```cypher
MATCH (person:Person)
WHERE person.age >= 18 AND person.status = 'active'
RETURN person
```

Comparison operators are `=`, `!=` (or `<>`), `<`, `<=`, `>`, and `>=`. Numeric comparisons are supported for numbers; equality also works with strings and booleans.

Both sides of a comparison can be property references, which is useful when comparing nodes or relationships on the same matched path:

```cypher
MATCH (older:Person)-[:KNOWS]->(younger:Person)
WHERE older.age > younger.age
RETURN older, younger
```

Supported logical operators are `AND`, `OR`, and `NOT`. `AND` binds more tightly than `OR`; `NOT` applies to the following predicate or parenthesized expression. Use parentheses to group predicates explicitly:

```cypher
MATCH (person:Person)
WHERE person.age < 18 OR person.age >= 65 AND person.status = 'retired'
RETURN person
```

This means `age < 18 OR (age >= 65 AND status = 'retired')`. Parentheses can override the default precedence, for example:

```cypher
MATCH (person:Person)
WHERE (person.age < 18 OR person.age >= 65) AND person.status = 'active'
RETURN person
```

Negation is also available on membership and string predicates:

```cypher
MATCH (person:Person)
WHERE person.status NOT IN ('inactive', 'blocked')
  AND person.name NOT CONTAINS 'test'
RETURN person
```

CQ follows Cypher-style null predicate behavior: comparisons involving a missing or null value are unknown, and `NOT` does not turn an unknown result into a match. `IS NULL` and `IS NOT NULL` explicitly test for missing or null properties.

Use `IN` to match one of a list of literal values:

```cypher
MATCH (car:Car)
WHERE car.make IN ('Example', 'Roadster')
RETURN car
```

For string-valued properties, Cypher's `CONTAINS`, `STARTS WITH`, and `ENDS WITH` operators perform case-sensitive literal substring, prefix, and suffix matches:

```cypher
MATCH (person:Person)
WHERE person.name CONTAINS 'Ada Lovelace'
  AND person.city STARTS WITH 'New'
RETURN person
```

```cypher
MATCH (car:Car)
WHERE car.description ENDS WITH 'coupe'
RETURN car
```

These predicates also work on relationship properties. CQ indexes strings as exact values for these lookups, including matches that span spaces. Search text is treated literally; characters such as `*` and `?` do not act as wildcards. Empty strings follow Cypher substring behavior and match any string property. Matching is case-sensitive, and non-string properties do not match these operators.

Use null predicates to check whether a property is missing or null:

```cypher
MATCH (person:Person)
WHERE person.nickname IS NULL
RETURN person
```

`IS NOT NULL` returns records whose property exists and is not null. The `IN` list must contain one or more literals. Regular-expression matches are not supported.

Scalar functions can be used as predicate values. CQ currently supports `toLower(value)`, `toUpper(value)`, and `size(value)`. The case-conversion functions require strings. `size` returns the number of Unicode code points in a string or the number of elements in a list. Functions propagate null values; passing a non-null value of an unsupported type returns an error.

```cypher
MATCH (person:Person)
WHERE toLower(person.name) = 'ada lovelace'
  AND size(person.aliases) > 1
RETURN person
```

Function calls accept value expressions, so they can be nested. Arithmetic, arbitrary functions, and non-literal `IN` lists are not supported.

Property predicates can target node or relationship aliases. Direct property-to-literal predicates can use the indexes; comparisons between properties and function-based predicates are evaluated during matching. Use `EXPLAIN` to inspect the chosen plan. String matching remains case-sensitive unless a case-conversion function is applied explicitly.

## Query communication records by time

Timed edges use integer Unix-millisecond `start_time` and `end_time` properties. Compare timestamps as numbers. This query returns the exact matching event records whose start times fall in the requested half-open range:

```cypher
MATCH (sender:Person)-[event:COMMUNICATION]->(receiver:Person)
WHERE event.start_time >= 1735689600000
  AND event.start_time < 1735776000000
RETURN sender, event, receiver
```

For interval-overlap semantics, use both bounds:

```cypher
MATCH (sender:Person)-[event:COMMUNICATION]->(receiver:Person)
WHERE event.start_time < 1735776000000
  AND event.end_time > 1735689600000
RETURN sender, event, receiver
```

Intervals are interpreted as UTC `[start_time, end_time)`. CQ stores event-ID postings and per-pair daily summaries in Pebble. Time-filtered event queries still read and check the matching raw records so exact timestamps and edge visibility are honored.

For grouped counts, a complete UTC-day start-time range can use stored summaries instead of reading the underlying event records:

```cypher
MATCH (sender:Person)-[event:COMMUNICATION]->(receiver:Person)
WHERE event.start_time >= 1735689600000
  AND event.start_time < 1735776000000
WITH sender, receiver, count(event) AS events
RETURN sender, receiver, events
```

The summary counts events on the UTC day they start. A one-day interval-overlap query using `start_time < dayEnd AND end_time > dayStart` can instead use the daily active-event count, including events that started before the day. Both summary paths are exact at the requested day granularity. Partial-day counts, multi-day overlap counts, and other query shapes fall back to raw events rather than returning an approximation.

Daily summaries are partitioned by the exact edge visibility expression. CQ applies the caller's authorizations to each expression before combining counts; an aggregate does not include events the caller cannot see. `EXPLAIN` identifies the `pebble_temporal_summary` access path when a query can be answered from summaries. Its candidate estimate is the number of day buckets, not a protected event count.

## Return values and properties

Return an alias to include the full node or edge value, or return an individual property:

```cypher
MATCH (person:Person)-[owns:OWNS]->(car:Car)
RETURN person.name AS owner, car.make AS vehicle
```

Without `AS`, a property projection uses the property name as its output key. `RETURN *` returns all variables in a non-aggregate matched path. Aliases on projections are supported.

## Order and bound results

Sort rows with `ORDER BY`. Each sort key may be a path alias or an alias followed by a property. Sort direction defaults to ascending:

```cypher
MATCH (person:Person)
WHERE person.active = true
RETURN person.name AS name, person.age AS age
ORDER BY person.age DESC, person.name ASC
SKIP 10
LIMIT 25
```

`SKIP` and `LIMIT` accept non-negative integers up to 10,000. For ordered queries, sorting happens before the window is applied. For unordered queries, CQ can stop traversal once it has enough rows.

CQ caps a query at 10,000 rows and an aggregation at 10,000 groups. Queries that exceed these caps fail rather than returning a truncated result. Add a selective filter, `LIMIT`, or a narrower pattern. The API also cancels a query when its client disconnects and enforces a 30-second execution deadline.

## Count related matches

`WITH` supports grouping by matched variables and one or more `count(variable) AS alias` aggregates. A `WHERE` after `WITH` filters the aggregate aliases:

```cypher
MATCH (person:Person)-[:OWNS]->(car:Car)
WITH person, count(car) AS cars
WHERE cars >= 3
RETURN person, cars
ORDER BY cars DESC
```

The count is over rows visible to the caller, so security-filtered edges do not contribute. The `WITH` clause must include at least one count aggregate. `RETURN` may only use variables included in the `WITH` grouping or aggregate output. `RETURN *` is not supported for aggregate queries.

## Explain a query

The explorer's **Explain plan** action previews the plan without executing the query. The API accepts `{"explain":true}` alongside the query:

```bash
curl -X POST http://localhost:8080/v1/query \
  -H 'Authorization: Bearer local-dev-token' \
  -H 'Content-Type: application/json' \
  -d '{"cypher":"MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.price >= 100 RETURN p,r,c","explain":true}'
```

The response describes the access path, selected node or relationship anchor, estimated candidates, filters, and planning rationale. Explain requests still require a valid API token.

## API result shape

Query responses contain:

- `rows`: each matched path as an object keyed by query aliases or projection names.
- `nodes` and `edges`: distinct entities referenced by the returned rows.
- `plan`: a short description of the executed query plan.

For grouped queries, `rows` contains the `WITH` projections and aggregate values; entity collections contain the projected entities.
