Feature: CQ key indexing and querying
  CQ should index node properties and apply ontology and security rules when answering queries.

  Scenario: Node properties are available through the Bleve index
    Given I have an empty CQ store
    And I add node "car-1" of type "Car" with properties "make=Ford"
    When I search the Bleve index for property "make" with value "Ford"
    Then the index contains node "car-1"

  Scenario: Edges infer missing nodes from canonical IDs
    Given I have an empty CQ store
    And I add edge "knows-1" from "Person:Individual:alice" to "Organization:Company:acme" of type "KNOWS" with security ""
    When I query "MATCH (p:Person:Individual)-[r:KNOWS]->(o:Organization:Company) RETURN p,r,o"
    Then the query result has 1 rows
    And a query row contains nodes "p=Person:Individual:alice,o=Organization:Company:acme" and edges "r=knows-1"

  Scenario: Nodes are filtered by property values
    Given I have an empty CQ store
    And I add person nodes with ages "20,30,40"
    When I query "MATCH (p:Person) WHERE p.age >= 30 RETURN p"
    Then the query result has 2 rows
    And the query result contains node "person-1"
    And the query result contains node "person-2"

  Scenario: Partial string predicates match node and edge properties
    Given I have an empty CQ store
    And I add node "person-ada" of type "Person" with properties "name=Ada Lovelace,city=New York"
    And I add node "person-grace" of type "Person" with properties "name=Grace Hopper,city=Arlington"
    And I add node "person-alan" of type "Person" with properties "name=Alan Turing,city=York"
    And I add node "car-1" of type "Car" with properties ""
    And I add edge "owns-1" from "person-ada" to "car-1" of type "OWNS" with properties "description=classic red coupe" and security ""
    When I query "MATCH (p:Person) WHERE p.name CONTAINS 'a Lo' RETURN p"
    Then the query result has 1 rows
    And the query result contains node "person-ada"
    When I query "MATCH (p:Person) WHERE p.name STARTS WITH 'Grace' RETURN p"
    Then the query result has 1 rows
    And the query result contains node "person-grace"
    When I query "MATCH (p:Person) WHERE p.city ENDS WITH 'York' RETURN p"
    Then the query result has 2 rows
    And the query result contains node "person-ada"
    And the query result contains node "person-alan"
    When I explain query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.description CONTAINS 'red co' RETURN p,r,c"
    Then the plan anchors on relationship "r" using "bleve_index" with 1 candidates
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.description CONTAINS 'red co' RETURN p,r,c"
    Then the query result has 1 rows
    And a query row contains nodes "p=person-ada,c=car-1" and edges "r=owns-1"

  Scenario: Boolean predicates and bounded ordered query results
    Given I have an empty CQ store
    And I add person nodes with ages "20,30,40"
    And I add node "person-no-age" of type "Person" with properties "name=Unknown"
    When I query "MATCH (p:Person) WHERE p.age IN (20, 40) OR p.age IS NULL RETURN p ORDER BY p.age DESC SKIP 1 LIMIT 2"
    Then the query result has 2 rows
    And the query result contains node "person-0"
    And the query result contains node "person-no-age"

  Scenario: Parentheses group WHERE predicates
    Given I have an empty CQ store
    And I add person nodes with ages "20,30,40"
    When I query "MATCH (p:Person) WHERE (p.age = 20 OR p.age = 40) AND p.age >= 30 RETURN p"
    Then the query result has 1 rows
    And the query result contains node "person-2"

  Scenario: Negation, property comparisons, and scalar functions filter paths
    Given I have an empty CQ store
    And I add node "alice" of type "Person" with properties "age=40,name=ALICE"
    And I add node "bob" of type "Person" with properties "age=20,name=Bob"
    And I add node "no-age" of type "Person" with properties "name=Unknown"
    And I add edge "knows-bob" from "alice" to "bob" of type "KNOWS" with security ""
    And I add edge "knows-unknown" from "bob" to "no-age" of type "KNOWS" with security ""
    When I query "MATCH (a:Person)-[r:KNOWS]->(b:Person) WHERE a.age > b.age AND toLower(a.name) = 'alice' AND toUpper(b.name) = 'BOB' AND a.name = toUpper(a.name) AND size(toLower(a.name)) = 5 AND size(b.name) = 3 AND a.name NOT CONTAINS 'unknown' AND b.name NOT STARTS WITH 'A' AND b.name NOT ENDS WITH 'xyz' AND a.name NOT IN ('Bob') RETURN a,r,b"
    Then the query result has 1 rows
    And a query row contains nodes "a=alice,b=bob" and edges "r=knows-bob"
    When I query "MATCH (a:Person)-[r:KNOWS]->(b:Person) WHERE NOT (a.age > b.age) RETURN a,b"
    Then the query result has no rows

  Scenario: Reverse-arrow and undirected relationship patterns
    Given I have an empty CQ store
    And I add node "person-1" of type "Person" with properties ""
    And I add node "car-1" of type "Car" with properties ""
    And I add node "car-2" of type "Car" with properties ""
    And I add edge "owns-1" from "person-1" to "car-1" of type "OWNS" with properties "price=150" and security ""
    When I explain query "MATCH (c:Car)<-[r:OWNS]-(p:Person) WHERE r.price = 150 RETURN c,r,p"
    Then the plan anchors on relationship "r" using "bleve_index" with 1 candidates
    When I query "MATCH (c:Car)<-[r:OWNS]-(p:Person) WHERE r.price = 150 RETURN c,r,p"
    Then the query result has 1 rows
    And a query row contains nodes "c=car-1,p=person-1" and edges "r=owns-1"
    When I query "MATCH (c)<-[r:OWNS]-(p) RETURN c,r,p"
    Then the query result has 1 rows
    And a query row contains nodes "c=car-1,p=person-1" and edges "r=owns-1"
    When I query "MATCH (c:Car)<-[r:OWNS]-(p:Person) RETURN c,r,p"
    Then the query result has 1 rows
    And a query row contains nodes "c=car-1,p=person-1" and edges "r=owns-1"

  Scenario: Undirected relationship matches both orientations and self-loops once
    Given I have an empty CQ store
    And I add node "person-1" of type "Person" with properties ""
    And I add node "person-2" of type "Person" with properties ""
    And I add node "person-3" of type "Person" with properties ""
    And I add edge "knows-1" from "person-1" to "person-2" of type "KNOWS" with properties "score=5" and security ""
    And I add edge "knows-self" from "person-3" to "person-3" of type "KNOWS" with properties "score=5" and security ""
    When I explain query "MATCH (a:Person)-[r:KNOWS]-(b:Person) WHERE r.score = 5 RETURN a,r,b"
    Then the plan anchors on relationship "r" using "bleve_index" with 2 candidates
    When I query "MATCH (a:Person)-[r:KNOWS]-(b:Person) WHERE r.score = 5 RETURN a,r,b"
    Then the query result has 3 rows
    And a query row contains nodes "a=person-1,b=person-2" and edges "r=knows-1"
    And a query row contains nodes "a=person-2,b=person-1" and edges "r=knows-1"
    And a query row contains nodes "a=person-3,b=person-3" and edges "r=knows-self"

  Scenario: Edge property filters compose with node predicates
    Given I have an empty CQ store
    And I add node "person-1" of type "Person" with properties ""
    And I add node "person-2" of type "Person" with properties ""
    And I add node "car-1" of type "Car" with properties "model=other"
    And I add node "car-2" of type "Car" with properties "model=selected"
    And I add edge "owns-1" from "person-1" to "car-1" of type "OWNS" with properties "price=50,status=pending" and security ""
    And I add edge "owns-2" from "person-1" to "car-2" of type "OWNS" with properties "price=150,status=approved" and security ""
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.price >= 100 AND c.model = 'selected' RETURN p,r,c"
    Then the query result has 1 rows
    And a query row contains nodes "p=person-1,c=car-2" and edges "r=owns-2"
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.price >= 100 RETURN p,r,c"
    Then the query result has 1 rows
    And a query row contains nodes "p=person-1,c=car-2" and edges "r=owns-2"
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.status = 'approved' RETURN p,r,c"
    Then the query result has 1 rows
    And a query row contains nodes "p=person-1,c=car-2" and edges "r=owns-2"

  Scenario: Planner starts from a selective edge property index
    Given I have an empty CQ store
    And I add a graph with 100 people, 100 cars, and 1000 OWNS edges where one edge has price 150
    When I explain query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.price >= 100 RETURN p,r,c"
    Then the plan anchors on relationship "r" using "bleve_index" with 1 candidates
    And the plan estimates 1 candidates and includes filter "price >= 100"
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.price >= 100 RETURN p,r,c"
    Then the query result has 1 rows
    And a query row contains nodes "p=person-0,c=car-0" and edges "r=owns-0"
    And the query scans at most 1 of 1000 edges

  Scenario: Communication time filters preserve exact boundaries and edge security
    Given I have an empty CQ store
    And I add node "sender" of type "Person" with properties ""
    And I add node "receiver" of type "Person" with properties ""
    And I add edge "call-before" from "sender" to "receiver" of type "COMMUNICATION" with properties "start_time=1735689600100,end_time=1735689600150" and security "public"
    And I add edge "call-in-range" from "sender" to "receiver" of type "COMMUNICATION" with properties "start_time=1735689600200,end_time=1735689600250" and security "public&analyst"
    And I add edge "call-next-day" from "sender" to "receiver" of type "COMMUNICATION" with properties "start_time=1735776000100,end_time=1735776000150" and security "employee"
    When I explain query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 RETURN a,r,b"
    Then the plan anchors on relationship "r" using "pebble_temporal_index" with 1 candidates
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 RETURN a,r,b" with authorizations "public,analyst"
    Then the query result has 2 rows
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600150 AND r.start_time < 1735776000000 RETURN a,r,b" with authorizations "public"
    Then the query result has no rows
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600150 AND r.start_time < 1735776000000 RETURN a,r,b" with authorizations "public,analyst"
    Then the query result has 1 rows
    And a query row contains nodes "a=sender,b=receiver" and edges "r=call-in-range"
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600150 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "public,analyst"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 1
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600150 AND r.start_time < 1735776000000 RETURN a,r,b" with authorizations "employee"
    Then the query result has no rows

  Scenario: Daily communication summaries are exact and partitioned by security expression
    Given I have an empty CQ store
    And I add node "alice" of type "Person" with properties ""
    And I add node "bob" of type "Person" with properties ""
    And I add edge "comm-public" from "alice" to "bob" of type "COMMUNICATION" with properties "start_time=1735689600100,end_time=1735689600200" and security "public"
    And I add edge "comm-joint" from "alice" to "bob" of type "COMMUNICATION" with properties "start_time=1735689600300,end_time=1735689600400" and security "public&analyst"
    And I add edge "comm-employee" from "alice" to "bob" of type "COMMUNICATION" with properties "start_time=1735689600500,end_time=1735689600600" and security "employee"
    And I add edge "comm-either" from "alice" to "bob" of type "COMMUNICATION" with properties "start_time=1735689600700,end_time=1735689600800" and security "public|employee"
    And I add edge "comm-open" from "alice" to "bob" of type "COMMUNICATION" with properties "start_time=1735689600900,end_time=1735689601000" and security ""
    And I add edge "comm-spans-day" from "alice" to "bob" of type "COMMUNICATION" with properties "start_time=1735686000000,end_time=1735689600100" and security "public&analyst"
    When I explain query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls"
    Then the plan anchors on relationship "r" using "pebble_temporal_summary" with 1 candidates
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "public"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 3
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "public,analyst"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 4
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "employee"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 3
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "manager"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 1
    When I explain query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time < 1735776000000 AND r.end_time > 1735689600000 WITH a,b,count(r) AS calls RETURN a,b,calls"
    Then the plan anchors on relationship "r" using "pebble_temporal_summary" with 1 candidates
    When I query "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) WHERE r.start_time < 1735776000000 AND r.end_time > 1735689600000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "public,analyst"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 5
    When I query "MATCH (b:Person)<-[r:COMMUNICATION]-(a:Person) WHERE r.start_time < 1735776000000 AND r.end_time > 1735689600000 WITH b,a,count(r) AS calls RETURN b,a,calls" with authorizations "public,analyst"
    Then the query result has 1 rows
    And the query result has aggregate "calls" equal to 5
    When I query "MATCH (a:Person)-[r:COMMUNICATION]-(b:Person) WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 WITH a,b,count(r) AS calls RETURN a,b,calls" with authorizations "public,analyst"
    Then the query result has 2 rows
    And the query result has aggregate "calls" equal to 4
    And the query scans at most 0 of 6 edges

  Scenario: Planner expands both sides from a selective middle edge
    Given I have an empty CQ store
    And I add node "person-1" of type "Person" with properties ""
    And I add node "person-2" of type "Person" with properties ""
    And I add node "hub-1" of type "Hub" with properties ""
    And I add node "hub-2" of type "Hub" with properties ""
    And I add node "hub-3" of type "Hub" with properties ""
    And I add node "hub-4" of type "Hub" with properties ""
    And I add node "car-1" of type "Car" with properties ""
    And I add node "car-2" of type "Car" with properties ""
    And I add edge "visit-1" from "person-1" to "hub-1" of type "VISITS" with security ""
    And I add edge "visit-2" from "person-2" to "hub-3" of type "VISITS" with security ""
    And I add edge "link-1" from "hub-1" to "hub-2" of type "LINK" with properties "score=150" and security ""
    And I add edge "link-2" from "hub-3" to "hub-4" of type "LINK" with properties "score=50" and security ""
    And I add edge "owns-1" from "hub-2" to "car-1" of type "OWNS" with security ""
    And I add edge "owns-2" from "hub-4" to "car-2" of type "OWNS" with security ""
    When I explain query "MATCH (p:Person)-[v:VISITS]->(h:Hub)-[r:LINK]->(h2:Hub)-[o:OWNS]->(c:Car) WHERE r.score >= 100 RETURN p,v,h,r,h2,o,c"
    Then the plan anchors on relationship "r" using "bleve_index" with 1 candidates
    When I query "MATCH (p:Person)-[v:VISITS]->(h:Hub)-[r:LINK]->(h2:Hub)-[o:OWNS]->(c:Car) WHERE r.score >= 100 RETURN p,v,h,r,h2,o,c"
    Then the query result has 1 rows
    And a query row contains nodes "p=person-1,h=hub-1,h2=hub-2,c=car-1" and edges "v=visit-1,r=link-1,o=owns-1"

  Scenario: A vehicle query includes ontology child types
    Given I have an empty CQ store
    And ontology type "Vehicle" accepts properties "make"
    And ontology type "Car" extends "Vehicle" and accepts properties "doors"
    And I add node "car-1" of type "Car" with properties "make=Ford,doors=4"
    When I query "MATCH (n:Vehicle) RETURN n"
    Then the query result contains node "car-1"

  Scenario: Edges are filtered using security expressions
    Given I have an empty CQ store
    And I add node "alice" of type "Person" with properties "name=Alice"
    And I add node "car-1" of type "Car" with properties "make=Ford"
    And I add edge "owns" from "alice" to "car-1" of type "OWNS" with security "public&employee"
    When I query "MATCH (n:Person)-[r:OWNS]->(m:Car) RETURN n,r,m" with authorizations "public"
    Then the query result has no rows

  Scenario: Planner anchors traversal on the more selective indexed endpoint
    Given I have an empty CQ store
    And I add person nodes with ages "20,30,40"
    And I add node "car-1" of type "Car" with properties ""
    And I add edge "owns-1" from "person-0" to "car-1" of type "OWNS" with security ""
    When I explain query "MATCH (p:Person)-[r:OWNS]->(c:Car) RETURN p,r,c"
    Then the plan anchors on "c" using "bleve_index" with 1 candidates (start 3, end 1)
    And I execute query "MATCH (p:Person)-[r:OWNS]->(c:Car) RETURN p,r,c"
    And the query result has 1 row with alias "p" containing node "person-0"

  Scenario: Planner uses property statistics for candidate estimates
    Given I have an empty CQ store
    And I add person nodes with ages "20,30,40"
    When I explain query "MATCH (p:Person) WHERE p.age > 30 RETURN p"
    Then the plan estimates 1 candidates and includes filter "age > 30"

  Scenario: Query endpoint returns an explain plan without executing
    Given I have an empty CQ store
    And I add node "person-1" of type "Person" with properties ""
    When I request an explain plan for query "MATCH (n:Person) RETURN n"
    Then the explain response uses "bleve_index" with anchor "n"
    And the query execution counter is 0

  Scenario: Planner traverses a multi-step path from its most selective middle node
    Given I have an empty CQ store
    And I add node "person-1" of type "Person" with properties ""
    And I add node "person-2" of type "Person" with properties ""
    And I add node "person-3" of type "Person" with properties ""
    And I add node "hub-1" of type "Hub" with properties ""
    And I add node "car-1" of type "Car" with properties ""
    And I add node "car-2" of type "Car" with properties ""
    And I add edge "visit-1" from "person-1" to "hub-1" of type "VISITS" with security ""
    And I add edge "owns-1" from "hub-1" to "car-1" of type "OWNS" with security ""
    And I add edge "owns-2" from "hub-1" to "car-2" of type "OWNS" with security ""
    When I explain query "MATCH (p:Person)-[r1:VISITS]->(h:Hub)-[r2:OWNS]->(c:Car) RETURN p,r1,h,r2,c"
    Then the planner anchors on "h" with node estimates "p=3,h=1,c=2"
    And I execute query "MATCH (p:Person)-[r1:VISITS]->(h:Hub)-[r2:OWNS]->(c:Car) RETURN p,r1,h,r2,c"
    And the query result has 2 rows
    And a query row contains nodes "p=person-1,h=hub-1,c=car-1" and edges "r1=visit-1,r2=owns-1"
    And a query row contains nodes "p=person-1,h=hub-1,c=car-2" and edges "r1=visit-1,r2=owns-2"

  Scenario: Count related nodes and filter groups by multiplicity
    Given I have an empty CQ store
    And I add node "person-many" of type "Person" with properties ""
    And I add node "person-few" of type "Person" with properties ""
    And I add node "car-1" of type "Car" with properties ""
    And I add node "car-2" of type "Car" with properties ""
    And I add node "car-3" of type "Car" with properties ""
    And I add node "car-4" of type "Car" with properties ""
    And I add node "car-5" of type "Car" with properties ""
    And I add edge "owns-many-1" from "person-many" to "car-1" of type "OWNS" with security ""
    And I add edge "owns-many-2" from "person-many" to "car-2" of type "OWNS" with security ""
    And I add edge "owns-many-3" from "person-many" to "car-3" of type "OWNS" with security ""
    And I add edge "owns-few-1" from "person-few" to "car-4" of type "OWNS" with security ""
    And I add edge "owns-few-2" from "person-few" to "car-5" of type "OWNS" with security ""
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WITH p, count(c) AS cars WHERE cars >= 3 RETURN p,cars"
    Then the query result has 1 rows
    And the query result has 1 row with alias "p" containing node "person-many"
    And the query result has aggregate "cars" equal to 3

  Scenario: Multiplicity counts only edges visible to the caller
    Given I have an empty CQ store
    And I add node "person-many" of type "Person" with properties ""
    And I add node "car-1" of type "Car" with properties ""
    And I add node "car-2" of type "Car" with properties ""
    And I add node "car-3" of type "Car" with properties ""
    And I add edge "owns-1" from "person-many" to "car-1" of type "OWNS" with security "public"
    And I add edge "owns-2" from "person-many" to "car-2" of type "OWNS" with security "public"
    And I add edge "owns-3" from "person-many" to "car-3" of type "OWNS" with security "public&employee"
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WITH p, count(c) AS cars WHERE cars >= 3 RETURN p,cars" with authorizations "public"
    Then the query result has no rows
    When I query "MATCH (p:Person)-[r:OWNS]->(c:Car) WITH p, count(c) AS cars WHERE cars >= 3 RETURN p,cars" with authorizations "public,employee"
    Then the query result has 1 rows
    And the query result has aggregate "cars" equal to 3
