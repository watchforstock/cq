package cq

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCobraImportCommandUsesDataDirectoryFlag(t *testing.T) {
	rootDir := t.TempDir()
	importPath := filepath.Join(rootDir, "graph.json")
	require.NoError(t, os.WriteFile(importPath, []byte(`{"nodes":[{"id":"user-1","type":"Person"}]}`), 0o600))
	dataDir := filepath.Join(rootDir, "store")

	root := newRootCommand()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"import", "--data-dir", dataDir, importPath})
	require.NoError(t, root.Execute())
	assert.Contains(t, stdout.String(), "Imported 0 ontology types, 1 nodes, 0 edges")

	store, err := NewStore(dataDir)
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, store.Close())
	}()
	node, exists := store.GetNode("user-1")
	require.True(t, exists)
	assert.Equal(t, "Person", node.Type)
}
