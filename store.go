package cq

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/cockroachdb/pebble"
)

const edgeIndexVersionKey = "meta:edge-index-v1"
const edgeCountKey = "meta:edge-count"
const indexDirtyKey = "meta:index-dirty"
const bleveMappingVersionKey = "meta:bleve-mapping-v1"
const bleveMappingVersion = "2"
const edgeSchemaVersionKey = "meta:edge-schema-version"
const edgeSchemaVersion = "1"
const edgeSchemaStateKey = "meta:edge-schema-state"
const indexRebuildBatchSize = 500

type edgeSchemaState struct {
	TypeCounts     map[string]int            `json:"type_counts"`
	PropertyCounts map[string]map[string]int `json:"property_counts"`
}

type Store struct {
	mu                 sync.RWMutex
	db                 *pebble.DB
	index              bleve.Index
	ontology           map[string]*OntologyType
	edgeTypeCounts     map[string]int
	edgePropertyCounts map[string]map[string]int
	metrics            *storeMetrics
	edgeCount          uint64
	indexDirty         bool
}

func NewStore(dataDir string) (*Store, error) {
	if dataDir == "" {
		dataDir = "cq-data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	db, err := pebble.Open(filepath.Join(dataDir, "pebble"), &pebble.Options{})
	if err != nil {
		return nil, err
	}
	indexPath := filepath.Join(dataDir, "bleve")
	indexDirty, err := readIndexDirty(db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	mappingCurrent, err := readBleveMappingVersion(db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	_, statErr := os.Stat(indexPath)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		_ = db.Close()
		return nil, fmt.Errorf("check Bleve index path: %w", statErr)
	}
	rebuildIndex := indexDirty || !mappingCurrent || errors.Is(statErr, os.ErrNotExist)
	rebuildReasons := make([]string, 0, 3)
	if indexDirty {
		rebuildReasons = append(rebuildReasons, "dirty marker is set")
	}
	if !mappingCurrent {
		rebuildReasons = append(rebuildReasons, "Bleve mapping version is outdated or missing")
	}
	if errors.Is(statErr, os.ErrNotExist) {
		rebuildReasons = append(rebuildReasons, "Bleve index is missing")
	}
	if rebuildIndex {
		log.Printf("Rebuilding Bleve query index from Pebble: %s", strings.Join(rebuildReasons, "; "))
		if !indexDirty {
			if err := db.Set([]byte(indexDirtyKey), []byte{1}, pebble.Sync); err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("mark query index dirty before rebuild: %w", err)
			}
			indexDirty = true
		}
		if err := os.RemoveAll(indexPath); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("remove Bleve index before rebuild: %w", err)
		}
	} else {
		log.Printf("Bleve query index is current; rebuild skipped")
	}
	var index bleve.Index
	if rebuildIndex {
		index, err = bleve.New(indexPath, newStoreIndexMapping())
	} else {
		index, err = bleve.New(indexPath, newStoreIndexMapping())
		if err != nil {
			if _, openErr := os.Stat(indexPath); openErr == nil {
				index, err = bleve.Open(indexPath)
			}
		}
	}
	if err != nil {
		if !rebuildIndex {
			if _, openErr := os.Stat(indexPath); openErr == nil {
				_ = db.Close()
				return nil, err
			}
		}
		_ = db.Close()
		return nil, err
	}
	store := &Store{
		db:                 db,
		index:              index,
		ontology:           map[string]*OntologyType{},
		edgeTypeCounts:     map[string]int{},
		edgePropertyCounts: map[string]map[string]int{},
		metrics:            newStoreMetrics(),
		indexDirty:         indexDirty,
	}
	if err := store.load(rebuildIndex); err != nil {
		_ = index.Close()
		_ = db.Close()
		return nil, err
	}
	if indexDirty {
		if err := store.completeIndexedWrite(); err != nil {
			_ = index.Close()
			_ = db.Close()
			return nil, fmt.Errorf("clear recovered index dirty marker: %w", err)
		}
	}
	if !mappingCurrent {
		if err := db.Set([]byte(bleveMappingVersionKey), []byte(bleveMappingVersion), pebble.Sync); err != nil {
			_ = index.Close()
			_ = db.Close()
			return nil, fmt.Errorf("save Bleve mapping version: %w", err)
		}
	}
	return store, nil
}

func newStoreIndexMapping() *mapping.IndexMappingImpl {
	indexMapping := bleve.NewIndexMapping()
	exactStringMapping := bleve.NewDocumentMapping()
	exactStringMapping.DefaultAnalyzer = bleve.NewKeywordFieldMapping().Analyzer
	indexMapping.DefaultMapping.AddSubDocumentMapping("propertyExact", exactStringMapping)
	return indexMapping
}

func readBleveMappingVersion(db *pebble.DB) (bool, error) {
	value, closer, err := db.Get([]byte(bleveMappingVersionKey))
	if errors.Is(err, pebble.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	closeErr := closer.Close()
	if closeErr != nil {
		return false, closeErr
	}
	return string(value) == bleveMappingVersion, nil
}

func readIndexDirty(db *pebble.DB) (bool, error) {
	_, closer, err := db.Get([]byte(indexDirtyKey))
	if errors.Is(err, pebble.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	closeErr := closer.Close()
	if closeErr != nil {
		return false, closeErr
	}
	return true, nil
}

func (s *Store) beginIndexedWrite() error {
	if s.indexDirty {
		return fmt.Errorf("query index is dirty; close and reopen the store to rebuild it")
	}
	if err := s.db.Set([]byte(indexDirtyKey), []byte{1}, pebble.Sync); err != nil {
		return fmt.Errorf("mark query index dirty: %w", err)
	}
	s.indexDirty = true
	return nil
}

func (s *Store) completeIndexedWrite() error {
	if err := s.db.Delete([]byte(indexDirtyKey), pebble.Sync); err != nil {
		return err
	}
	s.indexDirty = false
	return nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	indexErr := s.index.Close()
	dbErr := s.db.Close()
	if indexErr != nil {
		return indexErr
	}
	return dbErr
}

func (s *Store) load(rebuildIndex bool) error {
	schemaCurrent, err := s.loadEdgeSchema()
	if err != nil {
		return err
	}
	var indexBatch *bleve.Batch
	pendingIndexDocuments := 0
	if rebuildIndex {
		indexBatch = s.index.NewBatch()
	}
	flushIndexBatch := func() error {
		if pendingIndexDocuments == 0 {
			return nil
		}
		started := time.Now()
		if err := s.index.Batch(indexBatch); err != nil {
			s.metrics.indexErrors.Inc()
			return fmt.Errorf("rebuild Bleve index batch: %w", err)
		}
		s.metrics.indexOperations.Add(float64(pendingIndexDocuments))
		s.metrics.indexDuration.Observe(time.Since(started).Seconds())
		indexBatch = s.index.NewBatch()
		pendingIndexDocuments = 0
		return nil
	}
	indexDocument := func(id string, document map[string]interface{}) error {
		if !rebuildIndex {
			return nil
		}
		if err := indexBatch.Index(id, document); err != nil {
			s.metrics.indexErrors.Inc()
			return err
		}
		pendingIndexDocuments++
		if pendingIndexDocuments >= indexRebuildBatchSize {
			return flushIndexBatch()
		}
		return nil
	}
	loadPrefix := func(prefix string, consume func([]byte) error) (resultErr error) {
		lowerBound := []byte(prefix)
		iter, err := s.db.NewIter(&pebble.IterOptions{
			LowerBound: lowerBound,
			UpperBound: prefixUpperBound(lowerBound),
		})
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := iter.Close(); resultErr == nil {
				resultErr = closeErr
			}
		}()
		for iter.First(); iter.Valid(); iter.Next() {
			if err := consume(iter.Value()); err != nil {
				return err
			}
		}
		return iter.Error()
	}

	if rebuildIndex {
		if err := loadPrefix("node:", func(value []byte) error {
			var node Node
			if err := json.Unmarshal(value, &node); err != nil {
				return fmt.Errorf("decode node for Bleve rebuild: %w", err)
			}
			normalizeNodeIdentity(&node)
			return indexDocument("node:"+node.ID, nodeIndexDocument(&node))
		}); err != nil {
			return err
		}
	}
	if rebuildIndex || !schemaCurrent {
		if err := loadPrefix("edge:", func(value []byte) error {
			var edge Edge
			if err := json.Unmarshal(value, &edge); err != nil {
				return fmt.Errorf("decode edge during startup: %w", err)
			}
			if !schemaCurrent {
				s.updateEdgeSchema(edge, 1)
			}
			return indexDocument("edge:"+edge.ID, edgeIndexDocument(&edge))
		}); err != nil {
			return err
		}
	}
	if !schemaCurrent {
		if err := s.saveEdgeSchema(); err != nil {
			return fmt.Errorf("persist rebuilt edge schema: %w", err)
		}
	}
	if err := loadPrefix("ontology:", func(value []byte) error {
		var ontology OntologyType
		if err := json.Unmarshal(value, &ontology); err != nil {
			return fmt.Errorf("decode ontology type during startup: %w", err)
		}
		s.ontology[ontology.Name] = &ontology
		return nil
	}); err != nil {
		return err
	}
	if err := flushIndexBatch(); err != nil {
		return err
	}
	if err := s.ensureEdgeIndexes(); err != nil {
		return err
	}
	return s.ensureTemporalIndexes()
}

func (s *Store) loadEdgeSchema() (bool, error) {
	version, versionCloser, err := s.db.Get([]byte(edgeSchemaVersionKey))
	if errors.Is(err, pebble.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read edge schema version: %w", err)
	}
	versionValue := string(version)
	if err := versionCloser.Close(); err != nil {
		return false, fmt.Errorf("close edge schema version: %w", err)
	}
	if versionValue != edgeSchemaVersion {
		return false, nil
	}

	value, closer, err := s.db.Get([]byte(edgeSchemaStateKey))
	if err != nil {
		if errors.Is(err, pebble.ErrNotFound) {
			return false, fmt.Errorf("edge schema version %q has no stored state", edgeSchemaVersion)
		}
		return false, fmt.Errorf("read edge schema state: %w", err)
	}
	data := append([]byte(nil), value...)
	if err := closer.Close(); err != nil {
		return false, fmt.Errorf("close edge schema state: %w", err)
	}
	var state edgeSchemaState
	if err := json.Unmarshal(data, &state); err != nil {
		return false, fmt.Errorf("decode edge schema state: %w", err)
	}
	if state.TypeCounts == nil {
		state.TypeCounts = map[string]int{}
	}
	if state.PropertyCounts == nil {
		state.PropertyCounts = map[string]map[string]int{}
	}
	for edgeType, count := range state.TypeCounts {
		if count < 1 {
			return false, fmt.Errorf("edge schema type %q has invalid count %d", edgeType, count)
		}
	}
	for edgeType, properties := range state.PropertyCounts {
		for property, count := range properties {
			if count < 1 {
				return false, fmt.Errorf("edge schema property %q for type %q has invalid count %d", property, edgeType, count)
			}
		}
	}
	s.edgeTypeCounts = state.TypeCounts
	s.edgePropertyCounts = state.PropertyCounts
	return true, nil
}

func setEdgeSchema(batch *pebble.Batch, typeCounts map[string]int, propertyCounts map[string]map[string]int) error {
	data, err := json.Marshal(edgeSchemaState{TypeCounts: typeCounts, PropertyCounts: propertyCounts})
	if err != nil {
		return fmt.Errorf("encode edge schema state: %w", err)
	}
	if err := batch.Set([]byte(edgeSchemaStateKey), data, nil); err != nil {
		return err
	}
	return batch.Set([]byte(edgeSchemaVersionKey), []byte(edgeSchemaVersion), nil)
}

func (s *Store) saveEdgeSchema() (resultErr error) {
	batch := s.db.NewBatch()
	defer func() {
		resultErr = errors.Join(resultErr, batch.Close())
	}()
	if err := setEdgeSchema(batch, s.edgeTypeCounts, s.edgePropertyCounts); err != nil {
		return err
	}
	return batch.Commit(pebble.Sync)
}

func (s *Store) ensureEdgeIndexes() (resultErr error) {
	_, closer, err := s.db.Get([]byte(edgeIndexVersionKey))
	if err == nil {
		if err := closer.Close(); err != nil {
			return err
		}
		return s.loadEdgeCount()
	}
	if !errors.Is(err, pebble.ErrNotFound) {
		return err
	}

	batch := s.db.NewBatch()
	defer func() {
		if closeErr := batch.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()
	var edgeCount uint64
	if err := s.forEachEdge(func(edge *Edge) error {
		edgeCount++
		return setEdgeIndexEntries(batch, edge)
	}); err != nil {
		return err
	}
	if err := batch.Set([]byte(edgeIndexVersionKey), []byte{1}, nil); err != nil {
		return err
	}
	if err := batch.Set([]byte(edgeCountKey), []byte(strconv.FormatUint(edgeCount, 10)), nil); err != nil {
		return err
	}
	if err := batch.Commit(pebble.Sync); err != nil {
		return err
	}
	s.edgeCount = edgeCount
	return nil
}

func (s *Store) loadEdgeCount() error {
	value, closer, err := s.db.Get([]byte(edgeCountKey))
	if err == nil {
		edgeCount, parseErr := strconv.ParseUint(string(value), 10, 64)
		closeErr := closer.Close()
		if parseErr != nil {
			return fmt.Errorf("read edge count: %w", parseErr)
		}
		if closeErr != nil {
			return closeErr
		}
		s.edgeCount = edgeCount
		return nil
	}
	if !errors.Is(err, pebble.ErrNotFound) {
		return err
	}

	var edgeCount uint64
	if err := s.forEachEdge(func(*Edge) error {
		edgeCount++
		return nil
	}); err != nil {
		return err
	}
	if err := s.db.Set([]byte(edgeCountKey), []byte(strconv.FormatUint(edgeCount, 10)), pebble.Sync); err != nil {
		return err
	}
	s.edgeCount = edgeCount
	return nil
}

func nodeIndexDocument(node *Node) map[string]interface{} {
	documentType := node.Type
	baseType, label, canonical := canonicalNodeIdentity(node.ID)
	if canonical {
		documentType = label
	}
	document := map[string]interface{}{"id": node.ID, "type": documentType, "kind.node": true}
	exactStringProperties := map[string]interface{}{}
	for key, value := range node.Properties {
		document["property."+key] = value
		if text, ok := value.(string); ok {
			exactStringProperties[exactStringPropertyKey(key)] = text
		}
	}
	if len(exactStringProperties) > 0 {
		document["propertyExact"] = exactStringProperties
	}
	for _, label := range node.Labels {
		document["label."+label] = true
	}
	if canonical {
		document["label."+baseType] = true
		document["label."+label] = true
	} else if node.Type != "" {
		document["label."+node.Type] = true
	}
	return document
}

func edgeIndexDocument(edge *Edge) map[string]interface{} {
	document := map[string]interface{}{"id": edge.ID, "type": edge.Type, "kind.edge": true}
	exactStringProperties := map[string]interface{}{}
	if edge.Type != "" {
		document["edgeType."+edge.Type] = true
	}
	for key, value := range edge.Properties {
		document["property."+key] = value
		if text, ok := value.(string); ok {
			exactStringProperties[exactStringPropertyKey(key)] = text
		}
	}
	if len(exactStringProperties) > 0 {
		document["propertyExact"] = exactStringProperties
	}
	return document
}

func (s *Store) updateEdgeSchema(edge Edge, change int) {
	updateEdgeSchemaCounts(s.edgeTypeCounts, s.edgePropertyCounts, edge, change)
}

func updateEdgeSchemaCounts(typeCounts map[string]int, propertyCountsByType map[string]map[string]int, edge Edge, change int) {
	properties, exists := propertyCountsByType[edge.Type]
	if !exists {
		if change < 0 {
			return
		}
		properties = map[string]int{}
		propertyCountsByType[edge.Type] = properties
	}
	if edge.Type != "" {
		typeCounts[edge.Type] += change
		if typeCounts[edge.Type] <= 0 {
			delete(typeCounts, edge.Type)
		}
	}
	for property := range edge.Properties {
		properties[property] += change
		if properties[property] <= 0 {
			delete(properties, property)
		}
	}
	if len(properties) == 0 && typeCounts[edge.Type] == 0 {
		delete(propertyCountsByType, edge.Type)
	}
}

func cloneEdgeSchemaCounts(typeCounts map[string]int, propertyCountsByType map[string]map[string]int) (map[string]int, map[string]map[string]int) {
	typeCountsCopy := make(map[string]int, len(typeCounts))
	for edgeType, count := range typeCounts {
		typeCountsCopy[edgeType] = count
	}
	propertyCountsCopy := make(map[string]map[string]int, len(propertyCountsByType))
	for edgeType, properties := range propertyCountsByType {
		propertyCopy := make(map[string]int, len(properties))
		for property, count := range properties {
			propertyCopy[property] = count
		}
		propertyCountsCopy[edgeType] = propertyCopy
	}
	return typeCountsCopy, propertyCountsCopy
}

func (s *Store) AddNode(node Node) error {
	return s.AddNodes([]Node{node})
}

func (s *Store) AddNodes(nodes []Node) (resultErr error) {
	if len(nodes) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pebbleBatch := s.db.NewBatch()
	defer func() {
		if closeErr := pebbleBatch.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()
	indexBatch := s.index.NewBatch()
	for _, node := range nodes {
		if node.ID == "" {
			return fmt.Errorf("node id is required")
		}
		if baseType, label, canonical := canonicalNodeIdentity(node.ID); canonical &&
			node.Type != "" && node.Type != baseType && node.Type != label {
			return fmt.Errorf("node type %q conflicts with canonical ID label %q", node.Type, label)
		}
		normalizeNodeIdentity(&node)
		labels := append([]string(nil), node.Labels...)
		if node.Type != "" {
			found := false
			for _, label := range labels {
				if label == node.Type {
					found = true
				}
			}
			if !found {
				labels = append(labels, node.Type)
			}
		}
		node.Labels = labels
		node.Properties = cloneProperties(node.Properties)
		if err := s.validateProperties(node); err != nil {
			return err
		}
		data, err := json.Marshal(node)
		if err != nil {
			return err
		}
		if err := pebbleBatch.Set([]byte("node:"+node.ID), data, nil); err != nil {
			return err
		}
		if err := indexBatch.Index("node:"+node.ID, nodeIndexDocument(&node)); err != nil {
			return err
		}
	}
	if err := s.beginIndexedWrite(); err != nil {
		return err
	}
	if err := pebbleBatch.Commit(pebble.Sync); err != nil {
		return err
	}

	s.metrics.indexOperations.Add(float64(len(nodes)))
	started := time.Now()
	defer func() {
		s.metrics.indexDuration.Observe(time.Since(started).Seconds())
	}()
	if err := s.index.Batch(indexBatch); err != nil {
		s.metrics.indexErrors.Inc()
		return err
	}
	if err := s.completeIndexedWrite(); err != nil {
		s.metrics.indexErrors.Inc()
		return fmt.Errorf("clear query index dirty marker: %w", err)
	}
	return nil
}

func (s *Store) validateProperties(node Node) error {
	labels := node.Labels
	if baseType, compositeLabel, canonical := canonicalNodeIdentity(node.ID); canonical {
		if _, exists := s.ontology[compositeLabel]; !exists {
			labels = append(append([]string(nil), labels...), baseType)
		}
	}
	for _, label := range labels {
		if _, exists := s.ontology[label]; !exists {
			continue
		}
		allowed := map[string]bool{}
		s.collectAllowedProperties(label, allowed)
		for property := range node.Properties {
			if !allowed[property] {
				return fmt.Errorf("property %q is not accepted by ontology type %q", property, label)
			}
		}
	}
	return nil
}

func (s *Store) collectAllowedProperties(typeName string, allowed map[string]bool) {
	ontology, exists := s.ontology[typeName]
	if !exists {
		return
	}
	for _, property := range ontology.Properties {
		allowed[property] = true
	}
	for _, parent := range ontology.Parents {
		s.collectAllowedProperties(parent, allowed)
	}
}

func (s *Store) nodeExists(id string) bool {
	value, closer, err := s.db.Get([]byte("node:" + id))
	if err != nil {
		return false
	}
	if err := closer.Close(); err != nil {
		return false
	}
	return value != nil
}

func (s *Store) forEachNode(fn func(*Node) error) (resultErr error) {
	iter, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("node:"),
		UpperBound: []byte("node;"),
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := iter.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()
	for iter.First(); iter.Valid(); iter.Next() {
		var node Node
		if err := json.Unmarshal(iter.Value(), &node); err != nil {
			return err
		}
		normalizeNodeIdentity(&node)
		if err := fn(&node); err != nil {
			return err
		}
	}
	return iter.Error()
}

func (s *Store) forEachEdge(fn func(*Edge) error) (resultErr error) {
	iter, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("edge:"),
		UpperBound: []byte("edge;"),
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := iter.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()
	for iter.First(); iter.Valid(); iter.Next() {
		var edge Edge
		if err := json.Unmarshal(iter.Value(), &edge); err != nil {
			return err
		}
		if err := fn(&edge); err != nil {
			return err
		}
	}
	return iter.Error()
}

func (s *Store) forEachEdgeFrom(nodeID string, fn func(*Edge) error) error {
	return s.forEachIndexedEdge("from", nodeID, fn)
}

func (s *Store) forEachEdgeTo(nodeID string, fn func(*Edge) error) error {
	return s.forEachIndexedEdge("to", nodeID, fn)
}

func (s *Store) forEachIndexedEdge(direction, nodeID string, fn func(*Edge) error) (resultErr error) {
	prefix := edgeIndexPrefix(direction, nodeID)
	upperBound := append([]byte(nil), prefix...)
	for i := len(upperBound) - 1; i >= 0; i-- {
		if upperBound[i] < 0xff {
			upperBound[i]++
			upperBound = upperBound[:i+1]
			break
		}
	}
	iter, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: prefix,
		UpperBound: upperBound,
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := iter.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()
	var degree uint64
	for iter.First(); iter.Valid(); iter.Next() {
		degree++
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if s.edgeCount > 0 && degree*5 >= s.edgeCount*4 {
		return s.forEachEdge(fn)
	}
	for iter.First(); iter.Valid(); iter.Next() {
		edgeID := string(iter.Value())
		value, closer, err := s.db.Get([]byte("edge:" + edgeID))
		if err != nil {
			return fmt.Errorf("read edge %q from endpoint index: %w", edgeID, err)
		}
		var edge Edge
		decodeErr := json.Unmarshal(value, &edge)
		closeErr := closer.Close()
		if decodeErr != nil {
			return decodeErr
		}
		if closeErr != nil {
			return closeErr
		}
		if err := fn(&edge); err != nil {
			return err
		}
	}
	return iter.Error()
}

func (s *Store) AddEdge(edge Edge) error {
	return s.AddEdges([]Edge{edge})
}

func edgeIndexPrefix(direction, nodeID string) []byte {
	return []byte(fmt.Sprintf("edge-%s:%d:%s:", direction, len(nodeID), nodeID))
}

func edgeIndexKey(direction, nodeID, edgeID string) []byte {
	return append(edgeIndexPrefix(direction, nodeID), edgeID...)
}

func setEdgeIndexEntries(batch *pebble.Batch, edge *Edge) error {
	if err := batch.Set(edgeIndexKey("from", edge.From, edge.ID), []byte(edge.ID), nil); err != nil {
		return err
	}
	return batch.Set(edgeIndexKey("to", edge.To, edge.ID), []byte(edge.ID), nil)
}

func deleteEdgeIndexEntries(batch *pebble.Batch, edge *Edge) error {
	if err := batch.Delete(edgeIndexKey("from", edge.From, edge.ID), nil); err != nil {
		return err
	}
	return batch.Delete(edgeIndexKey("to", edge.To, edge.ID), nil)
}

func (s *Store) AddEdges(edges []Edge) (resultErr error) {
	if len(edges) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	batch := s.db.NewBatch()
	defer func() {
		if closeErr := batch.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()
	indexBatch := s.index.NewBatch()
	normalized := make([]Edge, 0, len(edges))
	edgeIndexes := make(map[string]int, len(edges))
	missingCanonicalNodes := make(map[string]Node)
	for _, edge := range edges {
		if edge.ID == "" {
			edge.ID = edge.From + "-" + edge.Type + "-" + edge.To
		}
		if edge.From == "" || edge.To == "" {
			return fmt.Errorf("edge from and to are required")
		}
		if !s.nodeExists(edge.From) {
			if _, _, ok := canonicalNodeIdentity(edge.From); !ok {
				return fmt.Errorf("source node %q does not exist and its ID does not encode a type and subtype", edge.From)
			}
			node := Node{ID: edge.From}
			normalizeNodeIdentity(&node)
			missingCanonicalNodes[edge.From] = node
		}
		if !s.nodeExists(edge.To) {
			if _, _, ok := canonicalNodeIdentity(edge.To); !ok {
				return fmt.Errorf("target node %q does not exist and its ID does not encode a type and subtype", edge.To)
			}
			node := Node{ID: edge.To}
			normalizeNodeIdentity(&node)
			missingCanonicalNodes[edge.To] = node
		}
		edge.Properties = cloneProperties(edge.Properties)
		if _, _, err := edgeTemporalInterval(&edge); err != nil {
			return err
		}
		if position, exists := edgeIndexes[edge.ID]; exists {
			normalized[position] = edge
		} else {
			edgeIndexes[edge.ID] = len(normalized)
			normalized = append(normalized, edge)
		}
	}

	implicitNodes := make(map[string]Node)
	for _, edge := range normalized {
		for _, endpoint := range []string{edge.From, edge.To} {
			if node, exists := missingCanonicalNodes[endpoint]; exists {
				implicitNodes[endpoint] = node
			}
		}
	}

	var newEdges uint64
	replacedEdges := make([]Edge, 0, len(normalized))
	for _, node := range implicitNodes {
		data, err := json.Marshal(node)
		if err != nil {
			return err
		}
		if err := batch.Set([]byte("node:"+node.ID), data, nil); err != nil {
			return err
		}
		if err := indexBatch.Index("node:"+node.ID, nodeIndexDocument(&node)); err != nil {
			return err
		}
	}
	for i := range normalized {
		edge := &normalized[i]
		data, err := json.Marshal(edge)
		if err != nil {
			return err
		}
		primaryKey := []byte("edge:" + edge.ID)
		oldValue, closer, err := s.db.Get(primaryKey)
		if err == nil {
			var oldEdge Edge
			decodeErr := json.Unmarshal(oldValue, &oldEdge)
			closeErr := closer.Close()
			if decodeErr != nil {
				return decodeErr
			}
			if closeErr != nil {
				return closeErr
			}
			replacedEdges = append(replacedEdges, oldEdge)
			if err := deleteEdgeIndexEntries(batch, &oldEdge); err != nil {
				return err
			}
		} else {
			if !errors.Is(err, pebble.ErrNotFound) {
				return err
			}
			newEdges++
		}
		if err := batch.Set(primaryKey, data, nil); err != nil {
			return err
		}
		if err := setEdgeIndexEntries(batch, edge); err != nil {
			return err
		}
		if err := indexBatch.Index("edge:"+edge.ID, edgeIndexDocument(edge)); err != nil {
			return err
		}
	}
	temporalChanges := make([]temporalChange, 0, len(replacedEdges)+len(normalized))
	for _, edge := range replacedEdges {
		temporalChanges = append(temporalChanges, temporalChange{edge: edge, delta: -1})
	}
	for _, edge := range normalized {
		temporalChanges = append(temporalChanges, temporalChange{edge: edge, delta: 1})
	}
	if err := s.applyTemporalChanges(batch, temporalChanges); err != nil {
		return err
	}
	nextEdgeTypeCounts, nextEdgePropertyCounts := cloneEdgeSchemaCounts(s.edgeTypeCounts, s.edgePropertyCounts)
	for _, edge := range replacedEdges {
		updateEdgeSchemaCounts(nextEdgeTypeCounts, nextEdgePropertyCounts, edge, -1)
	}
	for _, edge := range normalized {
		updateEdgeSchemaCounts(nextEdgeTypeCounts, nextEdgePropertyCounts, edge, 1)
	}
	if err := setEdgeSchema(batch, nextEdgeTypeCounts, nextEdgePropertyCounts); err != nil {
		return err
	}
	newCount := s.edgeCount + newEdges
	if err := batch.Set([]byte(edgeCountKey), []byte(strconv.FormatUint(newCount, 10)), nil); err != nil {
		return err
	}
	if err := s.beginIndexedWrite(); err != nil {
		return err
	}
	if err := batch.Commit(pebble.Sync); err != nil {
		return err
	}
	s.edgeCount = newCount
	s.edgeTypeCounts = nextEdgeTypeCounts
	s.edgePropertyCounts = nextEdgePropertyCounts
	s.metrics.indexOperations.Add(float64(len(normalized) + len(implicitNodes)))
	started := time.Now()
	defer func() {
		s.metrics.indexDuration.Observe(time.Since(started).Seconds())
	}()
	if err := s.index.Batch(indexBatch); err != nil {
		s.metrics.indexErrors.Inc()
		return err
	}
	if err := s.completeIndexedWrite(); err != nil {
		s.metrics.indexErrors.Inc()
		return fmt.Errorf("clear query index dirty marker: %w", err)
	}
	return nil
}

func (s *Store) AddOntologyType(ontology OntologyType) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ontology.Name == "" {
		return fmt.Errorf("ontology type name is required")
	}
	for _, parent := range ontology.Parents {
		if _, exists := s.ontology[parent]; !exists {
			return fmt.Errorf("parent ontology type %q does not exist", parent)
		}
	}
	data, err := json.Marshal(ontology)
	if err != nil {
		return err
	}
	if err := s.db.Set([]byte("ontology:"+ontology.Name), data, pebble.Sync); err != nil {
		return err
	}
	copy := ontology
	s.ontology[ontology.Name] = &copy
	return nil
}

func (s *Store) GetNode(id string) (*Node, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getNode(id)
}

func (s *Store) getNode(id string) (*Node, bool) {
	value, closer, err := s.db.Get([]byte("node:" + id))
	if err != nil {
		return nil, false
	}
	var node Node
	decodeErr := json.Unmarshal(value, &node)
	closeErr := closer.Close()
	if decodeErr != nil {
		return nil, false
	}
	if closeErr != nil {
		return nil, false
	}
	normalizeNodeIdentity(&node)
	copy := node
	copy.Properties = cloneProperties(node.Properties)
	copy.Labels = append([]string(nil), node.Labels...)
	return &copy, true
}

func (s *Store) GetEdge(id string) (*Edge, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getEdge(id)
}

func (s *Store) getEdge(id string) (*Edge, bool) {
	value, closer, err := s.db.Get([]byte("edge:" + id))
	if err != nil {
		return nil, false
	}
	var edge Edge
	decodeErr := json.Unmarshal(value, &edge)
	closeErr := closer.Close()
	if decodeErr != nil {
		return nil, false
	}
	if closeErr != nil {
		return nil, false
	}
	copy := edge
	copy.Properties = cloneProperties(edge.Properties)
	return &copy, true
}

func (s *Store) ListNodes() []Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nodes := make([]Node, 0)
	_ = s.forEachNode(func(node *Node) error {
		copy := *node
		copy.Properties = cloneProperties(node.Properties)
		copy.Labels = append([]string(nil), node.Labels...)
		nodes = append(nodes, copy)
		return nil
	})
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	return nodes
}

func (s *Store) ListNodesPage(after string, limit int) (result []Node, nextCursor string, resultErr error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit < 1 {
		return nil, "", fmt.Errorf("page limit must be greater than zero")
	}
	iter, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("node:"),
		UpperBound: []byte("node;"),
	})
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if closeErr := iter.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()

	start := []byte("node:")
	if after != "" {
		start = []byte("node:" + after)
	}
	nodes := make([]Node, 0, limit+1)
	for iter.SeekGE(start); iter.Valid() && len(nodes) <= limit; iter.Next() {
		if !strings.HasPrefix(string(iter.Key()), "node:") {
			break
		}
		var node Node
		if err := json.Unmarshal(iter.Value(), &node); err != nil {
			return nil, "", err
		}
		normalizeNodeIdentity(&node)
		if node.ID <= after {
			continue
		}
		copy := node
		copy.Properties = cloneProperties(node.Properties)
		copy.Labels = append([]string(nil), node.Labels...)
		nodes = append(nodes, copy)
	}
	if err := iter.Error(); err != nil {
		return nil, "", err
	}
	if len(nodes) <= limit {
		return nodes, "", nil
	}
	return nodes[:limit], nodes[limit-1].ID, nil
}

func (s *Store) ListEdges() []Edge {
	s.mu.RLock()
	defer s.mu.RUnlock()
	edges := make([]Edge, 0)
	_ = s.forEachEdge(func(edge *Edge) error {
		copy := *edge
		copy.Properties = cloneProperties(edge.Properties)
		edges = append(edges, copy)
		return nil
	})
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
	return edges
}

func (s *Store) ListEdgesPage(after string, limit int) (result []Edge, nextCursor string, resultErr error) {
	return s.ListEdgesPageForAuthorizations(after, limit, nil)
}

func (s *Store) ListEdgesPageForAuthorizations(after string, limit int, authorizations []string) (result []Edge, nextCursor string, resultErr error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit < 1 {
		return nil, "", fmt.Errorf("page limit must be greater than zero")
	}
	iter, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("edge:"),
		UpperBound: []byte("edge;"),
	})
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if closeErr := iter.Close(); resultErr == nil {
			resultErr = closeErr
		}
	}()

	start := []byte("edge:")
	if after != "" {
		start = []byte("edge:" + after)
	}
	edges := make([]Edge, 0, limit+1)
	for iter.SeekGE(start); iter.Valid() && len(edges) <= limit; iter.Next() {
		if !strings.HasPrefix(string(iter.Key()), "edge:") {
			break
		}
		var edge Edge
		if err := json.Unmarshal(iter.Value(), &edge); err != nil {
			return nil, "", err
		}
		if edge.ID <= after {
			continue
		}
		if !EvaluateSecurity(edge.Security, authorizations) {
			continue
		}
		copy := edge
		copy.Properties = cloneProperties(edge.Properties)
		edges = append(edges, copy)
	}
	if err := iter.Error(); err != nil {
		return nil, "", err
	}
	if len(edges) <= limit {
		return edges, "", nil
	}
	return edges[:limit], edges[limit-1].ID, nil
}

func (s *Store) ListOntology() []OntologyType {
	s.mu.RLock()
	defer s.mu.RUnlock()
	types := make([]OntologyType, 0, len(s.ontology))
	for _, ontology := range s.ontology {
		types = append(types, *ontology)
	}
	sort.Slice(types, func(i, j int) bool { return types[i].Name < types[j].Name })
	return types
}

func (s *Store) ListEdgeTypes() []EdgeType {
	s.mu.RLock()
	defer s.mu.RUnlock()
	types := make([]EdgeType, 0, len(s.edgeTypeCounts))
	for name := range s.edgeTypeCounts {
		properties := make([]string, 0, len(s.edgePropertyCounts[name]))
		for property := range s.edgePropertyCounts[name] {
			properties = append(properties, property)
		}
		sort.Strings(properties)
		types = append(types, EdgeType{Name: name, Properties: properties})
	}
	sort.Slice(types, func(i, j int) bool { return types[i].Name < types[j].Name })
	return types
}

func (s *Store) ListEdgeProperties() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	for _, properties := range s.edgePropertyCounts {
		for property := range properties {
			seen[property] = true
		}
	}
	result := make([]string, 0, len(seen))
	for property := range seen {
		result = append(result, property)
	}
	sort.Strings(result)
	return result
}
