//go:build large

package cq

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLargeGraphWithTenThousandEdges(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	defer store.Close()

	require.NoError(t, store.AddNode(Node{ID: "person", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "hub", Type: "Hub"}))

	const edgeCount = 10_000
	edges := make([]Edge, 0, edgeCount)
	for i := 0; i < edgeCount; i++ {
		edges = append(edges, Edge{
			ID:   fmt.Sprintf("edge-%05d", i),
			From: "person",
			To:   "hub",
			Type: "LINK",
		})
	}
	indexStarted := time.Now()
	require.NoError(t, store.AddEdges(edges))
	indexDuration := time.Since(indexStarted)

	queryStarted := time.Now()
	result, err := store.Query("MATCH (p:Person)-[r:LINK]->(h:Hub) RETURN p,r,h", nil)
	require.NoError(t, err)
	queryDuration := time.Since(queryStarted)
	require.Len(t, result.Edges, edgeCount)
	require.Len(t, result.Rows, edgeCount)
	require.Len(t, result.Nodes, 2)
	t.Logf("indexed %d edges in %s; query completed in %s", edgeCount, indexDuration, queryDuration)
}

func TestLargeCommunicationSummaryAvoidsEventReads(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	defer store.Close()

	require.NoError(t, store.AddNode(Node{ID: "sender", Type: "Person"}))
	require.NoError(t, store.AddNode(Node{ID: "receiver", Type: "Person"}))

	const (
		edgeCount = 10_000
		dayStart  = int64(1735689600000)
		dayEnd    = int64(1735776000000)
	)
	edges := make([]Edge, 0, edgeCount)
	for i := range edgeCount {
		start := dayStart + int64(i)
		edges = append(edges, Edge{
			ID: "comm-" + fmt.Sprintf("%05d", i), From: "sender", To: "receiver",
			Type: "COMMUNICATION", Security: "public",
			Properties: map[string]interface{}{
				"start_time": start,
				"end_time":   start + 100,
			},
		})
	}
	indexStarted := time.Now()
	require.NoError(t, store.AddEdges(edges))
	indexDuration := time.Since(indexStarted)

	queryStarted := time.Now()
	result, err := store.Query(
		"MATCH (a:Person)-[r:COMMUNICATION]->(b:Person) "+
			"WHERE r.start_time >= 1735689600000 AND r.start_time < 1735776000000 "+
			"WITH a,b,count(r) AS calls RETURN a,b,calls",
		[]string{"public"},
	)
	queryDuration := time.Since(queryStarted)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	require.Equal(t, int64(edgeCount), result.Rows[0]["calls"])

	families, err := store.metrics.registry.Gather()
	require.NoError(t, err)
	foundScanMetric := false
	for _, family := range families {
		if family.GetName() == "cq_query_edges_scanned_total" {
			foundScanMetric = true
			for _, metric := range family.GetMetric() {
				require.Zero(t, metric.GetCounter().GetValue())
			}
		}
	}
	require.True(t, foundScanMetric)
	t.Logf("indexed %d communication events in %s; summary count query completed in %s", edgeCount, indexDuration, queryDuration)
}

func TestLargeDiverseGraphWithSelectiveQuery(t *testing.T) {
	store, err := NewStore(t.TempDir())
	require.NoError(t, err)
	defer store.Close()

	const (
		personCount  = 64
		vehicleCount = 384
		edgeCount    = 10_000
	)
	nodes := make([]Node, 0, personCount+vehicleCount)
	for i := 0; i < personCount; i++ {
		nodes = append(nodes, Node{
			ID:   fmt.Sprintf("person-%04d", i),
			Type: "Person",
			Properties: map[string]interface{}{
				"name":   fmt.Sprintf("person-%04d", i),
				"region": fmt.Sprintf("region-%02d", i%16),
			},
		})
	}
	for i := 0; i < vehicleCount; i++ {
		vehicleType := []string{"Car", "Truck", "Bike"}[i%3]
		nodes = append(nodes, Node{
			ID:   fmt.Sprintf("vehicle-%04d", i),
			Type: vehicleType,
			Properties: map[string]interface{}{
				"make": fmt.Sprintf("make-%02d", i%12),
				"year": 2000 + i%25,
			},
		})
	}
	nodeIndexStarted := time.Now()
	require.NoError(t, store.AddNodes(nodes))
	nodeIndexDuration := time.Since(nodeIndexStarted)

	relationshipTypes := []string{"OWNS", "LEASES", "SERVICES", "INSURES"}
	edges := make([]Edge, 0, edgeCount)
	expectedEdges := 0
	expectedVehicles := map[string]bool{}
	for i := 0; i < edgeCount; i++ {
		personIndex := i % personCount
		vehicleIndex := (i*37 + (i/personCount)*17 + 8) % vehicleCount
		relationshipType := relationshipTypes[(i/personCount+personIndex)%len(relationshipTypes)]
		vehicleID := fmt.Sprintf("vehicle-%04d", vehicleIndex)
		edges = append(edges, Edge{
			ID:   fmt.Sprintf("edge-%05d", i),
			From: fmt.Sprintf("person-%04d", personIndex),
			To:   vehicleID,
			Type: relationshipType,
			Properties: map[string]interface{}{
				"source":   fmt.Sprintf("feed-%02d", i%32),
				"sequence": i,
			},
		})
		if personIndex == 7 && relationshipType == "OWNS" && vehicleIndex%12 == 0 {
			expectedEdges++
			expectedVehicles[vehicleID] = true
		}
	}
	edgeIndexStarted := time.Now()
	require.NoError(t, store.AddEdges(edges))
	edgeIndexDuration := time.Since(edgeIndexStarted)

	queryStarted := time.Now()
	result, err := store.Query(
		`MATCH (p:Person)-[r:OWNS]->(c:Car) WHERE p.name = "person-0007" AND c.make = "make-00" RETURN p,r,c`,
		nil,
	)
	require.NoError(t, err)
	queryDuration := time.Since(queryStarted)
	require.Equal(t, expectedEdges, len(result.Edges))
	require.Equal(t, expectedEdges, len(result.Rows))
	require.Equal(t, 1+len(expectedVehicles), len(result.Nodes))
	require.Less(t, len(result.Edges), edgeCount/100)
	require.Less(t, len(result.Nodes), (personCount+vehicleCount)/10)
	t.Logf(
		"indexed %d nodes in %s and %d diverse edges in %s; selective query returned %d edges and %d nodes in %s",
		personCount+vehicleCount, nodeIndexDuration, edgeCount, edgeIndexDuration,
		len(result.Edges), len(result.Nodes), queryDuration,
	)
}
