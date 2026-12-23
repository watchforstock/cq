package cq

import (
	"bytes"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	_, durationText, found := strings.Cut(strings.TrimSpace(stdout.String()), " in ")
	require.True(t, found)
	_, err := time.ParseDuration(durationText)
	require.NoError(t, err)

	store, err := NewStore(dataDir)
	require.NoError(t, err)
	defer func() {
		assert.NoError(t, store.Close())
	}()
	node, exists := store.GetNode("user-1")
	require.True(t, exists)
	assert.Equal(t, "Person", node.Type)
}

func TestServeHTTPReportsReadyAfterListenerIsOpen(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	previousOutput := log.Writer()
	previousFlags := log.Flags()
	output := &lockedBuffer{}
	log.SetOutput(output)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	}()

	served := make(chan error, 1)
	go func() {
		served <- serveHTTP(listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ready")
		}))
	}()

	require.Eventually(t, func() bool {
		return strings.Contains(output.String(), "CQ is started and ready to receive requests")
	}, time.Second, time.Millisecond)
	response, err := http.Get("http://" + listener.Addr().String())
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.NoError(t, listener.Close())
	assert.ErrorIs(t, <-served, net.ErrClosed)
	assert.Contains(t, output.String(), listener.Addr().String())
}

func TestNewStoreReportsQueryIndexRebuildStatus(t *testing.T) {
	previousOutput := log.Writer()
	previousFlags := log.Flags()
	output := &lockedBuffer{}
	log.SetOutput(output)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	}()

	dataDir := t.TempDir()
	store, err := NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.Close())
	assert.Contains(t, output.String(), "Rebuilding Bleve query index from Pebble")

	store, err = NewStore(dataDir)
	require.NoError(t, err)
	require.NoError(t, store.Close())
	assert.Contains(t, output.String(), "Bleve query index is current; rebuild skipped")
}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}
