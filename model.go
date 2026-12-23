package cq

import (
	"encoding/json"
	"strings"
)

type Node struct {
	ID         string                 `json:"id"`
	Type       string                 `json:"type,omitempty"`
	Labels     []string               `json:"labels,omitempty"`
	Properties map[string]interface{} `json:"properties,omitempty"`
}

func canonicalNodeIdentity(id string) (nodeType, label string, ok bool) {
	parts := strings.SplitN(id, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[0], parts[0] + ":" + parts[1], true
}

func normalizeNodeIdentity(node *Node) {
	_, label, ok := canonicalNodeIdentity(node.ID)
	if !ok {
		return
	}
	node.Type = label
	found := false
	for _, existing := range node.Labels {
		if existing == label {
			found = true
			break
		}
	}
	if !found {
		node.Labels = append(node.Labels, label)
	}
}

type Edge struct {
	ID         string                 `json:"id"`
	From       string                 `json:"from"`
	To         string                 `json:"to"`
	Type       string                 `json:"type,omitempty"`
	Properties map[string]interface{} `json:"properties,omitempty"`
	Security   string                 `json:"security,omitempty"`
}

type OntologyType struct {
	Name       string   `json:"name"`
	Parents    []string `json:"parents,omitempty"`
	Properties []string `json:"properties,omitempty"`
}

type EdgeType struct {
	Name       string   `json:"name"`
	Properties []string `json:"properties,omitempty"`
}

type QueryResult struct {
	Nodes []Node           `json:"nodes"`
	Edges []Edge           `json:"edges"`
	Rows  []map[string]any `json:"rows"`
	Plan  string           `json:"plan"`
}

type ExplainPlan struct {
	Strategy                 string         `json:"strategy"`
	AccessPath               string         `json:"access_path"`
	Anchor                   string         `json:"anchor"`
	EstimatedCandidates      uint64         `json:"estimated_candidates"`
	StartEstimatedCandidates uint64         `json:"start_estimated_candidates"`
	EndEstimatedCandidates   *uint64        `json:"end_estimated_candidates,omitempty"`
	NodeEstimates            []NodeEstimate `json:"node_estimates"`
	Filters                  []string       `json:"filters"`
	Reason                   string         `json:"reason"`
	anchorIndex              int
	anchorEdgeIndex          int
	summaryAggregation       bool
}

type NodeEstimate struct {
	Alias               string `json:"alias"`
	EstimatedCandidates uint64 `json:"estimated_candidates"`
}

func cloneProperties(input map[string]interface{}) map[string]interface{} {
	if input == nil {
		return map[string]interface{}{}
	}
	data, _ := json.Marshal(input)
	var output map[string]interface{}
	_ = json.Unmarshal(data, &output)
	return output
}
