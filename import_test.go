package cq

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImportJSONFileLoadsOntologyNodesAndEdges(t *testing.T) {
	dataDir := t.TempDir()
	importPath := filepath.Join(t.TempDir(), "graph.json")
	data := `{
		"edges": [{"id":"owns-1","from":"person-1","to":"car-1","type":"OWNS"}],
		"nodes": [
			{"id":"person-1","type":"Person","properties":{"name":"Ada"}},
			{"id":"car-1","type":"Car","properties":{"make":"Example","doors":4}}
		],
		"ontology": [
			{"name":"Vehicle","properties":["make"]},
			{"name":"Car","parents":["Vehicle"],"properties":["doors"]}
		]
	}`
	require.NoError(t, os.WriteFile(importPath, []byte(data), 0o600))

	store, err := NewStore(dataDir)
	require.NoError(t, err)
	cleanupStore(t, store)

	summary, err := store.ImportJSONFile(importPath)
	require.NoError(t, err)
	assert.Equal(t, ImportSummary{OntologyTypes: 2, Nodes: 2, Edges: 1}, summary)
	dirty, err := readIndexDirty(store.db)
	require.NoError(t, err)
	assert.False(t, dirty)

	result, err := store.Query("MATCH (p:Person)-[r:OWNS]->(v:Vehicle) RETURN p,r,v", nil)
	require.NoError(t, err)
	require.Len(t, result.Rows, 1)
	assert.Equal(t, "car-1", result.Rows[0]["v"].(Node).ID)
}
