package cq

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const importBatchSize = 500

type ImportSummary struct {
	OntologyTypes int
	Nodes         int
	Edges         int
}

func (s *Store) ImportJSONFile(path string) (ImportSummary, error) {
	var summary ImportSummary
	if path == "" {
		return summary, fmt.Errorf("JSON import path is required")
	}

	foundSections := false
	found, err := readJSONSection(path, "ontology", func(decoder *json.Decoder) error {
		var ontology OntologyType
		if err := decoder.Decode(&ontology); err != nil {
			return fmt.Errorf("decode ontology type %d: %w", summary.OntologyTypes+1, err)
		}
		if err := s.AddOntologyType(ontology); err != nil {
			return fmt.Errorf("add ontology type %q: %w", ontology.Name, err)
		}
		summary.OntologyTypes++
		return nil
	})
	if err != nil {
		return summary, fmt.Errorf("import ontology: %w", err)
	}
	foundSections = foundSections || found

	nodes := make([]Node, 0, importBatchSize)
	flushNodes := func() error {
		if len(nodes) == 0 {
			return nil
		}
		if err := s.AddNodes(nodes); err != nil {
			return fmt.Errorf("add node batch: %w", err)
		}
		summary.Nodes += len(nodes)
		nodes = make([]Node, 0, importBatchSize)
		return nil
	}
	found, err = readJSONSection(path, "nodes", func(decoder *json.Decoder) error {
		var node Node
		if err := decoder.Decode(&node); err != nil {
			return fmt.Errorf("decode node: %w", err)
		}
		nodes = append(nodes, node)
		if len(nodes) == importBatchSize {
			return flushNodes()
		}
		return nil
	})
	if err != nil {
		return summary, fmt.Errorf("import nodes: %w", err)
	}
	if err := flushNodes(); err != nil {
		return summary, fmt.Errorf("import nodes: %w", err)
	}
	foundSections = foundSections || found

	edges := make([]Edge, 0, importBatchSize)
	flushEdges := func() error {
		if len(edges) == 0 {
			return nil
		}
		if err := s.AddEdges(edges); err != nil {
			return fmt.Errorf("add edge batch: %w", err)
		}
		summary.Edges += len(edges)
		edges = make([]Edge, 0, importBatchSize)
		return nil
	}
	found, err = readJSONSection(path, "edges", func(decoder *json.Decoder) error {
		var edge Edge
		if err := decoder.Decode(&edge); err != nil {
			return fmt.Errorf("decode edge: %w", err)
		}
		edges = append(edges, edge)
		if len(edges) == importBatchSize {
			return flushEdges()
		}
		return nil
	})
	if err != nil {
		return summary, fmt.Errorf("import edges: %w", err)
	}
	if err := flushEdges(); err != nil {
		return summary, fmt.Errorf("import edges: %w", err)
	}
	foundSections = foundSections || found

	if !foundSections {
		return summary, fmt.Errorf("JSON import must contain at least one of ontology, nodes, or edges")
	}
	return summary, nil
}

func readJSONSection(path, section string, consume func(*json.Decoder) error) (found bool, resultErr error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, file.Close())
	}()

	decoder := json.NewDecoder(file)
	token, err := decoder.Token()
	if err != nil {
		return false, err
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '{' {
		return false, fmt.Errorf("JSON import root must be an object")
	}

	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return false, err
		}
		key, ok := token.(string)
		if !ok {
			return false, fmt.Errorf("JSON object contains a non-string key")
		}
		if key != section {
			if err := skipJSONValue(decoder); err != nil {
				return false, fmt.Errorf("skip JSON field %q: %w", key, err)
			}
			continue
		}
		if found {
			return false, fmt.Errorf("JSON import contains duplicate %q fields", section)
		}
		found = true
		token, err = decoder.Token()
		if err != nil {
			return false, err
		}
		if delimiter, ok := token.(json.Delim); !ok || delimiter != '[' {
			return false, fmt.Errorf("JSON field %q must be an array", section)
		}
		for decoder.More() {
			if err := consume(decoder); err != nil {
				return false, err
			}
		}
		token, err = decoder.Token()
		if err != nil {
			return false, err
		}
		if delimiter, ok := token.(json.Delim); !ok || delimiter != ']' {
			return false, fmt.Errorf("JSON field %q has an invalid array terminator", section)
		}
	}

	token, err = decoder.Token()
	if err != nil {
		return false, err
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '}' {
		return false, fmt.Errorf("JSON import object has an invalid terminator")
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return false, fmt.Errorf("JSON import contains trailing data")
		}
		return false, err
	}
	return found, nil
}

func skipJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}

	switch delimiter {
	case '{':
		for decoder.More() {
			if _, err := decoder.Token(); err != nil {
				return err
			}
			if err := skipJSONValue(decoder); err != nil {
				return err
			}
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		if token != json.Delim('}') {
			return fmt.Errorf("invalid JSON object terminator")
		}
	case '[':
		for decoder.More() {
			if err := skipJSONValue(decoder); err != nil {
				return err
			}
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		if token != json.Delim(']') {
			return fmt.Errorf("invalid JSON array terminator")
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delimiter)
	}
	return nil
}
