package cq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cleanupStore(t *testing.T, store *Store) {
	t.Helper()
	t.Cleanup(func() {
		assert.NoError(t, store.Close())
	})
}

func cleanupResponseBody(t *testing.T, response *http.Response) {
	t.Helper()
	body := response.Body
	t.Cleanup(func() {
		assert.NoError(t, body.Close())
	})
}

const testAPIToken = "cq-test-token"

func newTestAPI(store *Store) *API {
	return NewAPIWithTokens(store, map[string][]string{
		testAPIToken: {"public", "employee"},
	})
}

func testAPIRequest(method, target, body string) (*http.Response, error) {
	request, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+testAPIToken)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	return http.DefaultClient.Do(request)
}

func TestOntologyQueryAndSecurity(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)

	require.NoError(t, store.AddOntologyType(OntologyType{Name: "Vehicle", Properties: []string{"make"}}))
	require.NoError(t, store.AddOntologyType(OntologyType{Name: "Car", Parents: []string{"Vehicle"}, Properties: []string{"doors"}}))
	require.NoError(t, store.AddNode(Node{ID: "c1", Type: "Car", Properties: map[string]interface{}{"make": "Ford", "doors": 4}}))
	require.NoError(t, store.AddNode(Node{ID: "p1", Type: "Person", Properties: map[string]interface{}{"name": "Alice"}}))
	require.NoError(t, store.AddEdge(Edge{ID: "e1", From: "p1", To: "c1", Type: "OWNS", Security: "public&employee"}))

	result, err := store.Query("MATCH (n:Person)-[r:OWNS]->(m:Vehicle) RETURN n,r,m", []string{"public", "employee"})
	require.NoError(t, err)
	assert.Len(t, result.Nodes, 2)
	assert.Len(t, result.Edges, 1)
	assert.Len(t, result.Rows, 1)

	result, err = store.Query("MATCH (n:Person)-[r:OWNS]->(m:Vehicle) RETURN n,r,m", []string{"public"})
	require.NoError(t, err)
	assert.Empty(t, result.Rows)
}

func TestEdgeCreatesCanonicalEndpointNodesAndQueriesCompositeLabels(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)

	require.NoError(t, store.AddEdge(Edge{
		ID:   "knows-1",
		From: "Person:Individual:alice",
		To:   "Organization:Company:acme",
		Type: "KNOWS",
	}))

	person, exists := store.GetNode("Person:Individual:alice")
	require.True(t, exists)
	assert.Equal(t, "Person:Individual", person.Type)
	assert.Empty(t, person.Properties)
	assert.Contains(t, person.Labels, "Person:Individual")

	result, err := store.Query(
		"MATCH (p:Person:Individual)-[r:KNOWS]->(o:Organization:Company) RETURN p,r,o",
		nil,
	)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, "Person:Individual:alice", result.Rows[0]["p"].(Node).ID)
	assert.Equal(t, "Organization:Company:acme", result.Rows[0]["o"].(Node).ID)

	result, err = store.Query("MATCH (p:Person) RETURN p", nil)
	require.NoError(t, err)
	assert.Len(t, result.Rows, 1)

	require.NoError(t, store.AddNode(Node{
		ID:         "Person:Individual:alice",
		Type:       "Person",
		Properties: map[string]interface{}{"name": "Alice"},
	}))
	person, exists = store.GetNode("Person:Individual:alice")
	require.True(t, exists)
	assert.Equal(t, "Alice", person.Properties["name"])
	assert.Equal(t, "Person:Individual", person.Type)

	require.NoError(t, store.db.Set([]byte(bleveMappingVersionKey), []byte("1"), pebble.Sync))
	require.NoError(t, store.Close())

	store, err = NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, store)
	result, err = store.Query(
		"MATCH (p:Person:Individual) WHERE p.name = 'Alice' RETURN p",
		nil,
	)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.ErrorContains(t, store.AddNode(Node{
		ID:   "Person:Individual:bob",
		Type: "Vehicle",
	}), "conflicts with canonical ID label")
}

func TestExpressiveWherePredicates(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNodes([]Node{
		{ID: "alice", Type: "Person", Properties: map[string]interface{}{"age": 40, "name": "ALICE", "tags": []string{"friend", "colleague"}}},
		{ID: "bob", Type: "Person", Properties: map[string]interface{}{"age": 20, "name": "Bob"}},
		{ID: "no-age", Type: "Person", Properties: map[string]interface{}{"name": "Unknown"}},
		{ID: "string-age", Type: "Person", Properties: map[string]interface{}{"age": "20"}},
	}))
	require.NoError(t, store.AddEdges([]Edge{
		{ID: "knows-bob", From: "alice", To: "bob", Type: "KNOWS"},
		{ID: "knows-unknown", From: "bob", To: "no-age", Type: "KNOWS"},
		{ID: "knows-string-age", From: "bob", To: "string-age", Type: "KNOWS"},
	}))

	result, err := store.Query(
		"MATCH (a:Person)-[r:KNOWS]->(b:Person) "+
			"WHERE a.age > b.age AND toLower(a.name) = 'alice' AND "+
			"toUpper(b.name) = 'BOB' AND a.name = toUpper(a.name) AND "+
			"size(toLower(a.name)) = 5 AND size(b.name) = 3 AND size(a.tags) = 2 AND "+
			"a.name NOT CONTAINS 'unknown' AND a.name NOT IN ('Bob') "+
			"RETURN a,b",
		nil,
	)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, "alice", result.Rows[0]["a"].(Node).ID)
	assert.Equal(t, "bob", result.Rows[0]["b"].(Node).ID)

	result, err = store.Query(
		"MATCH (a:Person)-[r:KNOWS]->(b:Person) WHERE NOT (a.age > b.age) AND b.age IS NULL RETURN a,b",
		nil,
	)
	require.NoError(t, err)
	assert.Empty(t, result.Rows)
	result, err = store.Query(
		"MATCH (a:Person)-[r:KNOWS]->(b:Person) WHERE a.age = b.age RETURN a,b",
		nil,
	)
	require.NoError(t, err)
	assert.Empty(t, result.Rows)
	result, err = store.Query(
		"MATCH (p:Person) WHERE p.age NOT IN (20, NULL) RETURN p",
		nil,
	)
	require.NoError(t, err)
	assert.Empty(t, result.Rows)

	_, err = store.Query("MATCH (p:Person) WHERE size(p.age) > 0 RETURN p", nil)
	assert.ErrorContains(t, err, "size requires a string or list")
	_, err = store.Query("MATCH (p:Person) WHERE customFunction(p.name) = 'x' RETURN p", nil)
	assert.ErrorContains(t, err, `unsupported scalar function "customFunction"`)
}

func TestSecurityExpression(t *testing.T) {
	tests := []struct {
		expression string
		auth       []string
		expected   bool
	}{
		{"public", []string{"public"}, true},
		{"public&employee", []string{"public"}, false},
		{"public|(secret&classified)", []string{"public"}, true},
		{"!(secret)", []string{"public"}, true},
		{"!(secret)", []string{"secret"}, false},
	}
	for _, test := range tests {
		actual := EvaluateSecurity(test.expression, test.auth)
		assert.Equal(t, test.expected, actual, "EvaluateSecurity(%q)", test.expression)
	}
}

func TestTemporalSummaryRebuildPreservesActiveDayCounts(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNode(Node{ID: "alice", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "bob", Type: "Person"}))
	require.NoError(t, store.AddEdge(Edge{
		ID: "call-1", From: "alice", To: "bob", Type: "COMMUNICATION", Security: "public",
		Properties: map[string]interface{}{
			"start_time": int64(1735686000000),
			"end_time":   int64(1735693200000),
		},
	}))
	require.NoError(t, store.db.Delete([]byte(temporalIndexVersionKey), pebble.Sync))
	require.NoError(t, store.Close())

	store, err = NewStore(dataDir)
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, store.Close())
	}()

	query := "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) " +
		"WHERE r.start_time < 1735776000000 AND r.end_time > 1735689600000 " +
		"WITH count(r) AS calls RETURN calls"
	plan, err := store.Explain(query)
	require.NoError(t, err)
	assert.Equal(t, "pebble_temporal_summary", plan.AccessPath)

	result, err := store.Query(query, []string{"public"})
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, int64(1), result.Rows[0]["calls"])

	require.NoError(t, store.AddEdge(Edge{
		ID: "call-1", From: "alice", To: "bob", Type: "COMMUNICATION", Security: "analyst",
		Properties: map[string]interface{}{
			"start_time": int64(1735776000100),
			"end_time":   int64(1735776000200),
		},
	}))
	result, err = store.Query(query, []string{"public"})
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, int64(0), result.Rows[0]["calls"])

	nextDayQuery := "MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) " +
		"WHERE r.start_time < 1735862400000 AND r.end_time > 1735776000000 " +
		"WITH count(r) AS calls RETURN calls"
	result, err = store.Query(nextDayQuery, []string{"analyst"})
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, int64(1), result.Rows[0]["calls"])
}

func TestTemporalEdgesRequireValidTimestampIntervals(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNode(Node{ID: "alice"}))
	require.NoError(t, store.AddNode(Node{ID: "bob"}))

	for _, properties := range []map[string]interface{}{
		{"start_time": int64(1735689600000)},
		{"end_time": int64(1735689600000)},
		{"start_time": "not-a-timestamp", "end_time": int64(1735689600000)},
		{"start_time": int64(1735689600100), "end_time": int64(1735689600000)},
	} {
		err := store.AddEdge(Edge{
			ID: "invalid", From: "alice", To: "bob", Type: "COMMUNICATION", Properties: properties,
		})
		require.Error(t, err)
	}

	require.NoError(t, store.AddEdge(Edge{
		ID: "valid", From: "alice", To: "bob", Type: "COMMUNICATION",
		Properties: map[string]interface{}{
			"start_time": int64(1735689600000),
			"end_time":   int64(1735689600000),
		},
	}))
}

func TestRESTAPI(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)

	api := newTestAPI(store)
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	response, err := testAPIRequest(http.MethodPost, server.URL+"/v1/nodes", `{"id":"n1","type":"Person","properties":{"name":"Alice"}}`)
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusCreated, response.StatusCode)

	response, err = http.Get(server.URL + "/health")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
}

func TestListEndpointsPaginateWithExclusiveCursors(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	for _, id := range []string{"a", "b", "c"} {
		require.NoError(t, store.AddNode(Node{ID: id, Type: "Person"}))
	}
	for _, id := range []string{"edge-a", "edge-b", "edge-c"} {
		require.NoError(t, store.AddEdge(Edge{ID: id, From: "a", To: "b", Type: "LINK"}))
	}
	server := httptest.NewServer(newTestAPI(store).Handler())
	defer server.Close()

	for _, collection := range []struct {
		path  string
		key   string
		first []string
		last  string
		ids   func([]byte) ([]string, string)
	}{
		{
			path:  "/v1/nodes",
			key:   "nodes",
			first: []string{"a", "b"},
			last:  "c",
			ids: func(body []byte) ([]string, string) {
				var page nodePageResponse
				_ = json.Unmarshal(body, &page)
				ids := make([]string, len(page.Nodes))
				for i := range page.Nodes {
					ids[i] = page.Nodes[i].ID
				}
				return ids, page.NextCursor
			},
		},
		{
			path:  "/v1/edges",
			key:   "edges",
			first: []string{"edge-a", "edge-b"},
			last:  "edge-c",
			ids: func(body []byte) ([]string, string) {
				var page edgePageResponse
				_ = json.Unmarshal(body, &page)
				ids := make([]string, len(page.Edges))
				for i := range page.Edges {
					ids[i] = page.Edges[i].ID
				}
				return ids, page.NextCursor
			},
		},
	} {
		t.Run(collection.key, func(t *testing.T) {
			response, err := testAPIRequest(http.MethodGet, server.URL+collection.path+"?limit=2", "")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			firstIDs, cursor := collection.ids(body)
			assert.Equal(t, collection.first, firstIDs)
			require.NotEmpty(t, cursor)

			response, err = testAPIRequest(http.MethodGet, server.URL+collection.path+"?limit=2&after="+cursor, "")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			body, err = io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			secondIDs, nextCursor := collection.ids(body)
			assert.Equal(t, []string{collection.last}, secondIDs)
			assert.Empty(t, nextCursor)

			response, err = testAPIRequest(http.MethodGet, server.URL+collection.path+"?after="+collection.last, "")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			body, err = io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			emptyIDs, emptyCursor := collection.ids(body)
			assert.Empty(t, emptyIDs)
			assert.Empty(t, emptyCursor)
		})
	}
}

func TestListEndpointsRejectInvalidPageLimits(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	server := httptest.NewServer(newTestAPI(store).Handler())
	defer server.Close()

	for _, limit := range []string{"0", "-1", "1001", "invalid"} {
		for _, path := range []string{"/v1/nodes", "/v1/edges"} {
			response, err := testAPIRequest(http.MethodGet, server.URL+path+"?limit="+limit, "")
			require.NoError(t, err)
			assert.Equal(t, http.StatusBadRequest, response.StatusCode)
			require.NoError(t, response.Body.Close())
		}
	}
}

func TestOntologyEndpointIncludesEdgePropertySchema(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "car", Type: "Car"}))
	require.NoError(t, store.AddEdge(Edge{
		ID: "owns", From: "person", To: "car", Type: "OWNS",
		Properties: map[string]interface{}{"price": 150, "status": "approved"},
	}))
	require.NoError(t, store.AddEdge(Edge{
		ID: "owns-2", From: "person", To: "car", Type: "OWNS",
		Properties: map[string]interface{}{"price": 100},
	}))
	require.NoError(t, store.AddEdge(Edge{
		ID: "owns", From: "person", To: "car", Type: "OWNS",
		Properties: map[string]interface{}{"model": "classic", "price": 150},
	}))

	server := httptest.NewServer(newTestAPI(store).Handler())
	defer server.Close()
	response, err := testAPIRequest(http.MethodGet, server.URL+"/v1/ontology", "")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	require.Equal(t, http.StatusOK, response.StatusCode)

	var payload struct {
		EdgeTypes      []EdgeType `json:"edgeTypes"`
		EdgeProperties []string   `json:"edgeProperties"`
	}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&payload))
	assert.Equal(t, []EdgeType{{Name: "OWNS", Properties: []string{"model", "price"}}}, payload.EdgeTypes)
	assert.Equal(t, []string{"model", "price"}, payload.EdgeProperties)
}

func TestEmbeddedFrontendAndEndpointDiscovery(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)

	server := httptest.NewServer(newTestAPI(store).Handler())
	defer server.Close()

	response, err := http.Get(server.URL + "/")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Contains(t, response.Header.Get("Content-Type"), "text/html")
	page, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Contains(t, string(page), "CQ Graph Explorer")
	scriptStart := strings.Index(string(page), `src="`)
	require.NotEqual(t, -1, scriptStart)
	scriptPath := strings.SplitN(string(page[scriptStart+5:]), `"`, 2)[0]
	require.NotEmpty(t, scriptPath)
	response, err = http.Get(server.URL + scriptPath)
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	script, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Contains(t, string(script), "Query editor")

	response, err = http.Get(server.URL + "/api")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	var discovery map[string]interface{}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&discovery))
	assert.Equal(t, "CQ Graph Store", discovery["name"])
}

func TestEdgeBatchAPI(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNode(Node{ID: "from", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "to", Type: "Hub"}))

	server := httptest.NewServer(newTestAPI(store).Handler())
	defer server.Close()

	response, err := testAPIRequest(http.MethodPost, server.URL+"/v1/edges/batch",
		`{"edges":[{"id":"e1","from":"from","to":"to","type":"LINK"},{"id":"e2","from":"from","to":"to","type":"LINK"}]}`)
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusCreated, response.StatusCode)
	var payload struct {
		Created int `json:"created"`
	}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&payload))
	assert.Equal(t, 2, payload.Created)
	assert.Len(t, store.ListEdges(), 2)
}

func TestDataIsReadFromPebbleAfterReopen(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNode(Node{
		ID: "disk-node", Type: "Person", Properties: map[string]interface{}{"name": "On Disk"},
	}))
	require.NoError(t, store.db.Delete([]byte(bleveMappingVersionKey), pebble.Sync))
	require.NoError(t, store.Close())

	reopened, err := NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, reopened)

	node, exists := reopened.GetNode("disk-node")
	require.True(t, exists)
	assert.Equal(t, "On Disk", node.Properties["name"])

	result, err := reopened.Query("MATCH (n:Person) RETURN n", nil)
	require.NoError(t, err)
	assert.Len(t, result.Nodes, 1)
	assert.Equal(t, "disk-node", result.Nodes[0].ID)
	result, err = reopened.Query("MATCH (n:Person) WHERE n.name CONTAINS 'n Di' RETURN n", nil)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, "disk-node", result.Nodes[0].ID)
}

func TestCleanBleveIndexIsNotRebuiltOnStartup(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNodes([]Node{
		{ID: "person", Type: "Person", Properties: map[string]interface{}{"name": "Ada"}},
		{ID: "car", Type: "Car", Properties: map[string]interface{}{"make": "Example"}},
	}))
	require.NoError(t, store.AddEdge(Edge{ID: "owns", From: "person", To: "car", Type: "OWNS"}))
	require.NoError(t, store.Close())

	reopened, err := NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, reopened)

	families, err := reopened.metrics.registry.Gather()
	require.NoError(t, err)
	var indexOperations float64
	for _, family := range families {
		if family.GetName() == "cq_index_operations_total" {
			indexOperations = family.GetMetric()[0].GetCounter().GetValue()
		}
	}
	assert.Zero(t, indexOperations)

	result, err := reopened.Query(
		"MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE p.name = 'Ada' RETURN p,r,c",
		nil,
	)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
}

func TestMissingBleveIndexIsRebuiltOnStartup(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))
	require.NoError(t, store.Close())
	require.NoError(t, os.RemoveAll(filepath.Join(dataDir, "bleve")))

	reopened, err := NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, reopened)
	result, err := reopened.Query("MATCH (p:Person) RETURN p", nil)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	dirty, err := readIndexDirty(reopened.db)
	require.NoError(t, err)
	assert.False(t, dirty)
}

func TestEdgeSchemaCountersPersistAndRebuildFromEdges(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNodes([]Node{{ID: "from"}, {ID: "to"}}))
	require.NoError(t, store.AddEdges([]Edge{
		{ID: "edge-1", From: "from", To: "to", Type: "OWNS", Properties: map[string]interface{}{"status": "active", "price": 10}},
		{ID: "edge-2", From: "from", To: "to", Type: "OWNS", Properties: map[string]interface{}{"status": "pending"}},
	}))

	require.NoError(t, store.AddEdge(Edge{
		ID: "edge-1", From: "from", To: "to", Type: "LINK", Properties: map[string]interface{}{"score": 5},
	}))
	assert.Equal(t, 1, store.edgeTypeCounts["OWNS"])
	assert.Equal(t, 1, store.edgeTypeCounts["LINK"])
	assert.Equal(t, 1, store.edgePropertyCounts["OWNS"]["status"])
	assert.NotContains(t, store.edgePropertyCounts["OWNS"], "price")
	assert.Equal(t, 1, store.edgePropertyCounts["LINK"]["score"])

	require.NoError(t, store.db.Delete([]byte(edgeSchemaVersionKey), pebble.Sync))
	require.NoError(t, store.db.Delete([]byte(edgeSchemaStateKey), pebble.Sync))
	require.NoError(t, store.Close())

	reopened, err := NewStore(dataDir)
	require.NoError(t, err)
	assert.Equal(t, 1, reopened.edgeTypeCounts["OWNS"])
	assert.Equal(t, 1, reopened.edgeTypeCounts["LINK"])
	assert.Equal(t, 1, reopened.edgePropertyCounts["OWNS"]["status"])
	assert.NotContains(t, reopened.edgePropertyCounts["OWNS"], "price")
	assert.Equal(t, 1, reopened.edgePropertyCounts["LINK"]["score"])
	require.NoError(t, reopened.Close())

	reopened, err = NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, reopened)
	assert.Equal(t, 1, reopened.edgeTypeCounts["OWNS"])
	assert.Equal(t, 1, reopened.edgeTypeCounts["LINK"])
}

func TestDirtyQueryIndexIsRebuiltFromPebbleOnReopen(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNode(Node{ID: "persisted", Type: "Person"}))
	require.NoError(t, store.index.Index("node:stale", nodeIndexDocument(&Node{
		ID: "stale", Type: "Person",
	})))
	require.NoError(t, store.db.Set([]byte(indexDirtyKey), []byte{1}, pebble.Sync))
	store.indexDirty = true

	_, err = store.Query("MATCH (n:Person) RETURN n", nil)
	require.ErrorContains(t, err, "query index is dirty")
	require.NoError(t, store.Close())

	reopened, err := NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, reopened)
	count, err := reopened.index.DocCount()
	require.NoError(t, err)
	assert.Equal(t, uint64(1), count)
	result, err := reopened.Query("MATCH (n:Person) RETURN n", nil)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, "persisted", result.Nodes[0].ID)
	dirty, err := readIndexDirty(reopened.db)
	require.NoError(t, err)
	assert.False(t, dirty)
}

func TestEdgeEndpointIndexesTrackUpdatesAndRebuild(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "old", Type: "OldHub"}))
	require.NoError(t, store.AddNode(Node{ID: "current", Type: "Hub"}))
	require.NoError(t, store.AddEdge(Edge{ID: "edge", From: "person", To: "old", Type: "LINK"}))
	require.NoError(t, store.AddEdge(Edge{ID: "edge", From: "person", To: "current", Type: "LINK"}))

	oldResult, err := store.Query("MATCH (p:Person)-[r:LINK]->(h:OldHub) RETURN p,r,h", nil)
	require.NoError(t, err)
	assert.Empty(t, oldResult.Rows)
	newResult, err := store.Query("MATCH (p:Person)-[r:LINK]->(h:Hub) RETURN p,r,h", nil)
	require.NoError(t, err)
	require.Len(t, newResult.Rows, 1)

	batch := store.db.NewBatch()
	require.NoError(t, batch.Delete(edgeIndexKey("from", "person", "edge"), nil))
	require.NoError(t, batch.Delete(edgeIndexKey("to", "current", "edge"), nil))
	require.NoError(t, batch.Delete([]byte(edgeIndexVersionKey), nil))
	require.NoError(t, batch.Commit(pebble.Sync))
	require.NoError(t, batch.Close())
	require.NoError(t, store.Close())

	store, err = NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, store)
	newResult, err = store.Query("MATCH (p:Person)-[r:LINK]->(h:Hub) RETURN p,r,h", nil)
	require.NoError(t, err)
	assert.Len(t, newResult.Rows, 1)
}

func TestEdgePropertyPlannerIndexTracksUpdatesAndRebuild(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "other-person", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "car", Type: "Car"}))
	require.NoError(t, store.AddNode(Node{ID: "other-car", Type: "Car"}))
	require.NoError(t, store.AddEdge(Edge{
		ID: "owns", From: "person", To: "car", Type: "OWNS",
		Properties: map[string]interface{}{"price": 50},
	}))

	cypher := "MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE r.price >= 100 RETURN p,r,c"
	result, err := store.Query(cypher, nil)
	require.NoError(t, err)
	assert.Empty(t, result.Rows)

	require.NoError(t, store.AddEdge(Edge{
		ID: "owns", From: "person", To: "car", Type: "OWNS",
		Properties: map[string]interface{}{"price": 150},
	}))
	plan, err := store.Explain(cypher)
	require.NoError(t, err)
	assert.Equal(t, "r", plan.Anchor)
	assert.Equal(t, uint64(1), plan.EstimatedCandidates)

	result, err = store.Query(cypher, nil)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	require.NoError(t, store.Close())

	reopened, err := NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, reopened)
	plan, err = reopened.Explain(cypher)
	require.NoError(t, err)
	assert.Equal(t, "r", plan.Anchor)
	assert.Equal(t, uint64(1), plan.EstimatedCandidates)
	result, err = reopened.Query(cypher, nil)
	require.NoError(t, err)
	assert.Len(t, result.Rows, 1)
}

func TestPrometheusMetricsReportIndexAndQueryActivity(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)

	require.NoError(t, store.AddNode(Node{ID: "metric-node", Type: "Person"}))
	_, err = store.Query("MATCH (n:Person) RETURN n", nil)
	require.NoError(t, err)

	server := httptest.NewServer(newTestAPI(store).Handler())
	defer server.Close()

	response, err := testAPIRequest(http.MethodGet, server.URL+"/metrics", "")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Contains(t, response.Header.Get("Content-Type"), "text/plain")

	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	metrics := string(body)
	assert.Contains(t, metrics, "cq_index_operations_total")
	assert.Contains(t, metrics, "cq_index_duration_seconds")
	assert.Contains(t, metrics, "cq_query_operations_total")
	assert.Contains(t, metrics, "cq_query_duration_seconds")
	assert.Contains(t, metrics, "cq_query_nodes_scanned_total")
	assert.Contains(t, metrics, "cq_query_rows_returned")
}

func TestAPIAuthenticationUsesConfiguredAuthorizationLabels(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "car", Type: "Car"}))
	require.NoError(t, store.AddEdge(Edge{
		ID: "owns", From: "person", To: "car", Type: "OWNS", Security: "public&employee",
	}))

	server := httptest.NewServer(NewAPIWithTokens(store, map[string][]string{
		"public-token":   {"public"},
		"employee-token": {"public", "employee"},
	}).Handler())
	defer server.Close()

	response, err := http.Get(server.URL + "/v1/nodes")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusUnauthorized, response.StatusCode)
	assert.Equal(t, "Bearer", response.Header.Get("WWW-Authenticate"))
	response, err = http.Get(server.URL + "/metrics")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusUnauthorized, response.StatusCode)

	request, err := http.NewRequest(http.MethodGet, server.URL+"/v1/nodes", nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer invalid-token")
	response, err = http.DefaultClient.Do(request)
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusUnauthorized, response.StatusCode)

	response, err = http.Get(server.URL + "/health")
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	assert.Equal(t, http.StatusOK, response.StatusCode)

	body := `{"cypher":"MATCH (p:Person)-[r:OWNS]->(c:Car) RETURN p,r,c","authorizations":["employee"]}`
	request, err = http.NewRequest(http.MethodPost, server.URL+"/v1/query", strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer public-token")
	request.Header.Set("Content-Type", "application/json")
	response, err = http.DefaultClient.Do(request)
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var publicResult QueryResult
	require.NoError(t, json.NewDecoder(response.Body).Decode(&publicResult))
	assert.Empty(t, publicResult.Rows)

	request, err = http.NewRequest(http.MethodPost, server.URL+"/v1/query", strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer employee-token")
	request.Header.Set("Content-Type", "application/json")
	response, err = http.DefaultClient.Do(request)
	require.NoError(t, err)
	cleanupResponseBody(t, response)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var employeeResult QueryResult
	require.NoError(t, json.NewDecoder(response.Body).Decode(&employeeResult))
	assert.Len(t, employeeResult.Rows, 1)

	for _, tokenCase := range []struct {
		token string
		count int
	}{
		{token: "public-token", count: 0},
		{token: "employee-token", count: 1},
	} {
		request, err = http.NewRequest(http.MethodGet, server.URL+"/v1/edges?limit=10", nil)
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer "+tokenCase.token)
		response, err = http.DefaultClient.Do(request)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode)
		var edgePage edgePageResponse
		require.NoError(t, json.NewDecoder(response.Body).Decode(&edgePage))
		require.NoError(t, response.Body.Close())
		assert.Len(t, edgePage.Edges, tokenCase.count)

		request, err = http.NewRequest(http.MethodGet, server.URL+"/v1/edges/owns", nil)
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer "+tokenCase.token)
		response, err = http.DefaultClient.Do(request)
		require.NoError(t, err)
		if tokenCase.count == 0 {
			assert.Equal(t, http.StatusNotFound, response.StatusCode)
		} else {
			assert.Equal(t, http.StatusOK, response.StatusCode)
		}
		require.NoError(t, response.Body.Close())
	}
}

func TestLoadAPITokensValidatesAndDeduplicatesLabels(t *testing.T) {
	tokens, err := LoadAPITokens(`{"token":[" public ","employee","public"]}`)
	require.NoError(t, err)
	assert.Equal(t, []string{"public", "employee"}, tokens["token"])

	for _, input := range []string{"", "{}", "not-json", `{"":["public"]}`, `{"token":[" "]}`, `{"token with space":["public"]}`} {
		_, err := LoadAPITokens(input)
		assert.Error(t, err, "input %q", input)
	}
}

func TestANTLRQueryParserAndPredicates(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNode(Node{
		ID: "adult", Type: "Person",
		Properties: map[string]interface{}{"name": "Alice", "age": 34},
	}))
	require.NoError(t, store.AddNode(Node{
		ID: "minor", Type: "Person",
		Properties: map[string]interface{}{"name": "Bob", "age": 16},
	}))

	result, err := store.Query(`match (person:Person) where person.age >= 18 and person.name = 'Alice' return person`, nil)
	require.NoError(t, err)
	require.Len(t, result.Nodes, 1)
	assert.Equal(t, "adult", result.Nodes[0].ID)

	_, err = store.Query("MATCH (n:Person WHERE n.age > 18 RETURN n", nil)
	assert.Error(t, err)
}

func TestCypherPartialStringPredicatesUseLiteralSubstringSemantics(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNodes([]Node{
		{ID: "ada", Type: "Person", Properties: map[string]interface{}{"name": "Ada Lovelace"}},
		{ID: "grace", Type: "Person", Properties: map[string]interface{}{"name": "Grace Hopper"}},
		{ID: "symbol", Type: "Person", Properties: map[string]interface{}{"name": "Unit * Test?"}},
		{ID: "numeric", Type: "Person", Properties: map[string]interface{}{"name": 42}},
	}))
	plan, err := store.Explain("MATCH (n:Person) WHERE n.name CONTAINS 'a Lo' RETURN n")
	require.NoError(t, err)
	assert.Equal(t, "bleve_index", plan.AccessPath)
	assert.Equal(t, uint64(1), plan.EstimatedCandidates)

	for _, test := range []struct {
		name  string
		query string
		want  []string
	}{
		{name: "contains across token boundaries", query: "MATCH (n:Person) WHERE n.name CONTAINS 'a Lo' RETURN n", want: []string{"ada"}},
		{name: "starts with", query: "MATCH (n:Person) WHERE n.name STARTS WITH 'Grace' RETURN n", want: []string{"grace"}},
		{name: "ends with", query: "MATCH (n:Person) WHERE n.name ENDS WITH 'Lovelace' RETURN n", want: []string{"ada"}},
		{name: "literal wildcard character", query: "MATCH (n:Person) WHERE n.name CONTAINS '*' RETURN n", want: []string{"symbol"}},
		{name: "literal question mark", query: "MATCH (n:Person) WHERE n.name ENDS WITH '?' RETURN n", want: []string{"symbol"}},
		{name: "empty substring", query: "MATCH (n:Person) WHERE n.name CONTAINS '' RETURN n", want: []string{"ada", "grace", "symbol"}},
		{name: "case sensitive", query: "MATCH (n:Person) WHERE n.name CONTAINS 'ada' RETURN n", want: []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := store.Query(test.query, nil)
			require.NoError(t, err)
			ids := make([]string, len(result.Nodes))
			for i, node := range result.Nodes {
				ids[i] = node.ID
			}
			assert.ElementsMatch(t, test.want, ids)
		})
	}

	_, err = store.Query("MATCH (n:Person) WHERE n.name CONTAINS 42 RETURN n", nil)
	require.ErrorContains(t, err, "CONTAINS requires a string literal")
}

func TestQueryBooleanPredicatesAndWindowClauses(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	nodes := []Node{
		{ID: "age-10", Type: "Person", Properties: map[string]interface{}{"age": 10, "nickname": "ten"}},
		{ID: "age-20", Type: "Person", Properties: map[string]interface{}{"age": 20, "nickname": "twenty"}},
		{ID: "age-30", Type: "Person", Properties: map[string]interface{}{"age": 30, "nickname": "thirty"}},
		{ID: "age-40", Type: "Person", Properties: map[string]interface{}{"age": 40, "nickname": nil}},
		{ID: "age-50", Type: "Person", Properties: map[string]interface{}{"age": 50}},
	}
	require.NoError(t, store.AddNodes(nodes))

	plan, err := store.Explain("MATCH (n:Person) WHERE n.age IN (10, 30) RETURN n")
	require.NoError(t, err)
	assert.Equal(t, "bleve_index", plan.AccessPath)
	assert.Equal(t, uint64(2), plan.EstimatedCandidates)

	result, err := store.Query(
		"MATCH (n:Person) WHERE n.age IN (10, 30) OR n.nickname IS NULL RETURN n ORDER BY n.age DESC SKIP 1 LIMIT 2",
		nil,
	)
	require.NoError(t, err)
	require.Len(t, result.Rows, 2)
	assert.Equal(t, "age-40", result.Rows[0]["n"].(Node).ID)
	assert.Equal(t, "age-30", result.Rows[1]["n"].(Node).ID)
	assert.Equal(t, []string{"age-40", "age-30"}, []string{result.Nodes[0].ID, result.Nodes[1].ID})

	result, err = store.Query(
		"MATCH (n:Person) WHERE n.age = 10 OR n.age = 30 AND n.nickname = 'thirty' RETURN n ORDER BY n.age ASC",
		nil,
	)
	require.NoError(t, err)
	require.Len(t, result.Rows, 2)
	assert.Equal(t, "age-10", result.Rows[0]["n"].(Node).ID)
	assert.Equal(t, "age-30", result.Rows[1]["n"].(Node).ID)

	result, err = store.Query("MATCH (n:Person) WHERE n.nickname IS NOT NULL RETURN n", nil)
	require.NoError(t, err)
	assert.Len(t, result.Rows, 3)
}

func TestQueryWindowClausesRejectInvalidBoundsAndHonorCancellation(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))

	for _, query := range []string{
		"MATCH (n:Person) RETURN n LIMIT -1",
		"MATCH (n:Person) RETURN n SKIP 1.5",
		"MATCH (n:Person) RETURN n LIMIT 10001",
	} {
		_, err := store.Query(query, nil)
		assert.Error(t, err, "query %q", query)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = store.QueryContext(ctx, "MATCH (n:Person) RETURN n", nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestQueryLimitBoundsLargeUnorderedResults(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	cleanupStore(t, store)
	nodes := make([]Node, maxQueryRows+1)
	for i := range nodes {
		nodes[i] = Node{ID: fmt.Sprintf("person-%05d", i), Type: "Person"}
	}
	require.NoError(t, store.AddNodes(nodes))

	result, err := store.Query("MATCH (n:Person) RETURN n LIMIT 3", nil)
	require.NoError(t, err)
	assert.Len(t, result.Rows, 3)

	_, err = store.Query("MATCH (n:Person) RETURN n", nil)
	require.ErrorContains(t, err, "exceeded the 10000-row result limit")
}
