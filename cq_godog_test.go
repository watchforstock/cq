package cq

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/cucumber/godog"
)

type cqFeatureState struct {
	store   *Store
	result  *QueryResult
	index   bleve.SearchResult
	dataDir string
	plan    *ExplainPlan
	server  *httptest.Server
}

func TestCQFeatures(t *testing.T) {
	suite := godog.TestSuite{
		Name:                "CQ key indexing and querying",
		ScenarioInitializer: initializeCQFeatures,
		Options: &godog.Options{
			Paths:    []string{"features"},
			TestingT: t,
			Format:   "pretty",
		},
	}
	if suite.Run() != 0 {
		t.Fatal("a CQ feature scenario failed")
	}
}

func initializeCQFeatures(ctx *godog.ScenarioContext) {
	state := &cqFeatureState{}

	ctx.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		var cleanupErr error
		if state.server != nil {
			state.server.Close()
			state.server = nil
		}
		if state.store != nil {
			cleanupErr = errors.Join(cleanupErr, state.store.Close())
			state.store = nil
		}
		if state.dataDir != "" {
			cleanupErr = errors.Join(cleanupErr, os.RemoveAll(state.dataDir))
			state.dataDir = ""
		}
		return ctx, cleanupErr
	})

	ctx.Step(`^I have an empty CQ store$`, func() error {
		if state.store != nil {
			return nil
		}
		dataDir, err := os.MkdirTemp("", "cq-godog-*")
		if err != nil {
			return err
		}
		store, err := NewStore(dataDir)
		if err != nil {
			return errors.Join(err, os.RemoveAll(dataDir))
		}
		state.store = store
		state.dataDir = dataDir
		state.result = nil
		state.index = bleve.SearchResult{}
		state.plan = nil
		return nil
	})

	ctx.Step(`^ontology type "([^"]*)" accepts properties "([^"]*)"$`, func(name, properties string) error {
		return state.store.AddOntologyType(OntologyType{Name: name, Properties: splitProperties(properties)})
	})

	ctx.Step(`^ontology type "([^"]*)" extends "([^"]*)" and accepts properties "([^"]*)"$`, func(name, parent, properties string) error {
		return state.store.AddOntologyType(OntologyType{
			Name: name, Parents: []string{parent}, Properties: splitProperties(properties),
		})
	})

	ctx.Step(`^I add node "([^"]*)" of type "([^"]*)" with properties "([^"]*)"$`, func(id, typeName, properties string) error {
		return state.store.AddNode(Node{ID: id, Type: typeName, Properties: parseProperties(properties)})
	})

	ctx.Step(`^I add person nodes with ages "([^"]*)"$`, func(ages string) error {
		for i, rawAge := range splitCSV(ages) {
			age, err := strconv.Atoi(rawAge)
			if err != nil {
				return fmt.Errorf("parse person age %q: %w", rawAge, err)
			}
			node := Node{
				ID:         fmt.Sprintf("person-%d", i),
				Type:       "Person",
				Properties: map[string]interface{}{"age": age},
			}
			if err := state.store.AddNode(node); err != nil {
				return err
			}
		}
		return nil
	})

	ctx.Step(`^I add a graph with (\d+) people, (\d+) cars, and (\d+) OWNS edges where one edge has price (\d+)$`, func(personCount, carCount, edgeCount, selectedPrice string) error {
		people, err := strconv.Atoi(personCount)
		if err != nil {
			return err
		}
		cars, err := strconv.Atoi(carCount)
		if err != nil {
			return err
		}
		edgesCount, err := strconv.Atoi(edgeCount)
		if err != nil {
			return err
		}
		price, err := strconv.Atoi(selectedPrice)
		if err != nil {
			return err
		}
		if people < 1 || cars < 1 || edgesCount < 1 {
			return fmt.Errorf("people, cars, and edges must all be greater than zero")
		}

		nodes := make([]Node, 0, people+cars)
		for i := range people {
			nodes = append(nodes, Node{ID: fmt.Sprintf("person-%d", i), Type: "Person"})
		}
		for i := range cars {
			nodes = append(nodes, Node{ID: fmt.Sprintf("car-%d", i), Type: "Car"})
		}
		if err := state.store.AddNodes(nodes); err != nil {
			return err
		}

		edges := make([]Edge, 0, edgesCount)
		for i := range edgesCount {
			edgePrice := 50
			if i == 0 {
				edgePrice = price
			}
			edges = append(edges, Edge{
				ID:         fmt.Sprintf("owns-%d", i),
				From:       fmt.Sprintf("person-%d", i%people),
				To:         fmt.Sprintf("car-%d", i%cars),
				Type:       "OWNS",
				Properties: map[string]interface{}{"price": edgePrice},
			})
		}
		return state.store.AddEdges(edges)
	})

	ctx.Step(`^I add edge "([^"]*)" from "([^"]*)" to "([^"]*)" of type "([^"]*)" with security "([^"]*)"$`, func(id, from, to, typeName, security string) error {
		return state.store.AddEdge(Edge{ID: id, From: from, To: to, Type: typeName, Security: security})
	})

	ctx.Step(`^I add edge "([^"]*)" from "([^"]*)" to "([^"]*)" of type "([^"]*)" with properties "([^"]*)" and security "([^"]*)"$`, func(id, from, to, typeName, properties, security string) error {
		return state.store.AddEdge(Edge{
			ID: id, From: from, To: to, Type: typeName, Properties: parseProperties(properties), Security: security,
		})
	})

	ctx.Step(`^I search the Bleve index for property "([^"]*)" with value "([^"]*)"$`, func(property, value string) error {
		query := bleve.NewMatchQuery(value)
		query.SetField("property." + property)
		search := bleve.NewSearchRequest(query)
		search.Size = 100
		result, err := state.store.index.Search(search)
		if err != nil {
			return err
		}
		state.index = *result
		return nil
	})

	ctx.Step(`^I query "([^"]*)"$`, func(cypher string) error {
		result, err := state.store.Query(cypher, nil)
		state.result = result
		return err
	})

	ctx.Step(`^I query "([^"]*)" with authorizations "([^"]*)"$`, func(cypher, authorizations string) error {
		result, err := state.store.Query(cypher, splitCSV(authorizations))
		state.result = result
		return err
	})

	ctx.Step(`^I explain query "([^"]*)"$`, func(cypher string) error {
		plan, err := state.store.Explain(cypher)
		state.plan = plan
		return err
	})

	ctx.Step(`^I execute query "([^"]*)"$`, func(cypher string) error {
		result, err := state.store.Query(cypher, nil)
		state.result = result
		return err
	})

	ctx.Step(`^I request an explain plan for query "([^"]*)"$`, func(cypher string) (resultErr error) {
		state.server = httptest.NewServer(newTestAPI(state.store).Handler())
		body, err := json.Marshal(queryRequest{Cypher: cypher, Explain: true})
		if err != nil {
			return err
		}
		request, err := http.NewRequest(http.MethodPost, state.server.URL+"/v1/query", strings.NewReader(string(body)))
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+testAPIToken)
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return err
		}
		defer func() {
			resultErr = errors.Join(resultErr, response.Body.Close())
		}()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("explain endpoint returned status %d", response.StatusCode)
		}
		var plan ExplainPlan
		if err := json.NewDecoder(response.Body).Decode(&plan); err != nil {
			return err
		}
		state.plan = &plan
		return nil
	})

	ctx.Step(`^the index contains node "([^"]*)"$`, func(id string) error {
		for _, hit := range state.index.Hits {
			if hit.ID == "node:"+id {
				return nil
			}
		}
		return fmt.Errorf("index does not contain node %q", id)
	})

	ctx.Step(`^the query result contains node "([^"]*)"$`, func(id string) error {
		if state.result == nil {
			return fmt.Errorf("query has no result")
		}
		for _, node := range state.result.Nodes {
			if node.ID == id {
				return nil
			}
		}
		return fmt.Errorf("query result does not contain node %q", id)
	})

	ctx.Step(`^the query result has no rows$`, func() error {
		if state.result == nil {
			return fmt.Errorf("query has no result")
		}
		if len(state.result.Rows) != 0 {
			return fmt.Errorf("query result unexpectedly has %d rows", len(state.result.Rows))
		}
		return nil
	})

	ctx.Step(`^the plan anchors on "([^"]*)" using "([^"]*)" with (\d+) candidates \(start (\d+), end (\d+)\)$`, func(anchor, accessPath, candidates, startEstimate, endEstimate string) error {
		if state.plan == nil {
			return fmt.Errorf("query has no explain plan")
		}
		values := []struct {
			name     string
			actual   uint64
			expected string
		}{
			{"candidate estimate", state.plan.EstimatedCandidates, candidates},
			{"start estimate", state.plan.StartEstimatedCandidates, startEstimate},
		}
		for _, value := range values {
			expected, err := strconv.ParseUint(value.expected, 10, 64)
			if err != nil {
				return err
			}
			if value.actual != expected {
				return fmt.Errorf("%s = %d, want %d", value.name, value.actual, expected)
			}
		}
		if state.plan.EndEstimatedCandidates == nil {
			return fmt.Errorf("plan has no end-node estimate")
		}
		expectedEnd, err := strconv.ParseUint(endEstimate, 10, 64)
		if err != nil {
			return err
		}
		if *state.plan.EndEstimatedCandidates != expectedEnd {
			return fmt.Errorf("end estimate = %d, want %d", *state.plan.EndEstimatedCandidates, expectedEnd)
		}
		if state.plan.Anchor != anchor || state.plan.AccessPath != accessPath {
			return fmt.Errorf("plan anchor/access path = %q/%q, want %q/%q", state.plan.Anchor, state.plan.AccessPath, anchor, accessPath)
		}
		return nil
	})

	ctx.Step(`^the plan estimates (\d+) candidates and includes filter "([^"]*)"$`, func(candidates, filter string) error {
		if state.plan == nil {
			return fmt.Errorf("query has no explain plan")
		}
		expected, err := strconv.ParseUint(candidates, 10, 64)
		if err != nil {
			return err
		}
		if state.plan.EstimatedCandidates != expected {
			return fmt.Errorf("candidate estimate = %d, want %d", state.plan.EstimatedCandidates, expected)
		}
		for _, actual := range state.plan.Filters {
			if actual == filter {
				return nil
			}
		}
		return fmt.Errorf("plan filters %v do not include %q", state.plan.Filters, filter)
	})

	ctx.Step(`^the plan anchors on relationship "([^"]*)" using "([^"]*)" with (\d+) candidates$`, func(anchor, accessPath, candidates string) error {
		if state.plan == nil {
			return fmt.Errorf("query has no explain plan")
		}
		expected, err := strconv.ParseUint(candidates, 10, 64)
		if err != nil {
			return err
		}
		if state.plan.Anchor != anchor || state.plan.AccessPath != accessPath || state.plan.EstimatedCandidates != expected {
			return fmt.Errorf("plan anchor/access path/candidates = %q/%q/%d, want %q/%q/%d", state.plan.Anchor, state.plan.AccessPath, state.plan.EstimatedCandidates, anchor, accessPath, expected)
		}
		return nil
	})

	ctx.Step(`^the query scans at most (\d+) of (\d+) edges$`, func(maxScanned, totalEdges string) error {
		maximum, err := strconv.ParseFloat(maxScanned, 64)
		if err != nil {
			return err
		}
		expectedTotal, err := strconv.ParseUint(totalEdges, 10, 64)
		if err != nil {
			return err
		}
		if state.store.edgeCount != expectedTotal {
			return fmt.Errorf("store contains %d edges, want %d", state.store.edgeCount, expectedTotal)
		}
		var scanned float64
		families, err := state.store.metrics.registry.Gather()
		if err != nil {
			return err
		}
		for _, family := range families {
			if family.GetName() == "cq_query_edges_scanned_total" {
				for _, metric := range family.GetMetric() {
					scanned += metric.GetCounter().GetValue()
				}
			}
		}
		if scanned > maximum {
			return fmt.Errorf("query scanned %.0f edges, maximum is %.0f", scanned, maximum)
		}
		return nil
	})

	ctx.Step(`^the planner anchors on "([^"]*)" with node estimates "([^"]*)"$`, func(anchor, estimates string) error {
		if state.plan == nil {
			return fmt.Errorf("query has no explain plan")
		}
		if state.plan.Anchor != anchor {
			return fmt.Errorf("plan anchor = %q, want %q", state.plan.Anchor, anchor)
		}
		actual := make(map[string]uint64, len(state.plan.NodeEstimates))
		for _, estimate := range state.plan.NodeEstimates {
			actual[estimate.Alias] = estimate.EstimatedCandidates
		}
		for _, pair := range strings.Split(estimates, ",") {
			parts := strings.SplitN(strings.TrimSpace(pair), "=", 2)
			if len(parts) != 2 {
				return fmt.Errorf("invalid node estimate %q", pair)
			}
			expected, err := strconv.ParseUint(parts[1], 10, 64)
			if err != nil {
				return err
			}
			if value, exists := actual[parts[0]]; !exists || value != expected {
				return fmt.Errorf("estimate for %q = %d (present=%v), want %d", parts[0], value, exists, expected)
			}
		}
		return nil
	})

	ctx.Step(`^the query result has (\d+) row with alias "([^"]*)" containing node "([^"]*)"$`, func(rowCount, alias, nodeID string) error {
		if state.result == nil {
			return fmt.Errorf("query has no result")
		}
		expected, err := strconv.Atoi(rowCount)
		if err != nil {
			return err
		}
		if len(state.result.Rows) != expected {
			return fmt.Errorf("query returned %d rows, want %d", len(state.result.Rows), expected)
		}
		if expected != 1 {
			return fmt.Errorf("this step expects exactly one row, got %d", expected)
		}
		node, ok := state.result.Rows[0][alias].(Node)
		if !ok {
			return fmt.Errorf("row alias %q is not a node", alias)
		}
		if node.ID != nodeID {
			return fmt.Errorf("row alias %q has node %q, want %q", alias, node.ID, nodeID)
		}
		return nil
	})

	ctx.Step(`^the query result has (\d+) rows$`, func(rowCount string) error {
		if state.result == nil {
			return fmt.Errorf("query has no result")
		}
		expected, err := strconv.Atoi(rowCount)
		if err != nil {
			return err
		}
		if len(state.result.Rows) != expected {
			return fmt.Errorf("query returned %d rows, want %d", len(state.result.Rows), expected)
		}
		return nil
	})

	ctx.Step(`^the query result has aggregate "([^"]*)" equal to (\d+)$`, func(alias, expected string) error {
		if state.result == nil {
			return fmt.Errorf("query has no result")
		}
		expectedCount, err := strconv.ParseFloat(expected, 64)
		if err != nil {
			return err
		}
		for _, row := range state.result.Rows {
			actualCount, ok := numericValue(row[alias])
			if ok && actualCount == expectedCount {
				return nil
			}
		}
		return fmt.Errorf("no result row has aggregate %q equal to %s", alias, expected)
	})

	ctx.Step(`^a query row contains nodes "([^"]*)" and edges "([^"]*)"$`, func(expectedNodes, expectedEdges string) error {
		if state.result == nil {
			return fmt.Errorf("query has no result")
		}
		for _, row := range state.result.Rows {
			if rowContainsEntities(row, expectedNodes, expectedEdges) {
				return nil
			}
		}
		return fmt.Errorf("no query row contains nodes %q and edges %q", expectedNodes, expectedEdges)
	})

	ctx.Step(`^the explain response uses "([^"]*)" with anchor "([^"]*)"$`, func(accessPath, anchor string) error {
		if state.plan == nil {
			return fmt.Errorf("query has no explain plan")
		}
		if state.plan.AccessPath != accessPath || state.plan.Anchor != anchor {
			return fmt.Errorf("explain response access path/anchor = %q/%q, want %q/%q", state.plan.AccessPath, state.plan.Anchor, accessPath, anchor)
		}
		return nil
	})

	ctx.Step(`^the query execution counter is (\d+)$`, func(expectedValue string) (resultErr error) {
		if state.server == nil {
			return fmt.Errorf("metrics server is not available")
		}
		request, err := http.NewRequest(http.MethodGet, state.server.URL+"/metrics", nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+testAPIToken)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return err
		}
		defer func() {
			resultErr = errors.Join(resultErr, response.Body.Close())
		}()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("metrics endpoint returned status %d", response.StatusCode)
		}
		var actual string
		scanner := bufio.NewScanner(response.Body)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) == 2 && fields[0] == "cq_query_operations_total" {
				actual = fields[1]
				break
			}
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		expected, err := strconv.ParseFloat(expectedValue, 64)
		if err != nil {
			return err
		}
		actualValue, err := strconv.ParseFloat(actual, 64)
		if err != nil {
			return fmt.Errorf("query operation metric not found: %w", err)
		}
		if actualValue != expected {
			return fmt.Errorf("query operation counter = %v, want %v", actualValue, expected)
		}
		return nil
	})
}

func rowContainsEntities(row map[string]any, expectedNodes, expectedEdges string) bool {
	for _, pair := range strings.Split(expectedNodes, ",") {
		parts := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(parts) != 2 {
			return false
		}
		node, ok := row[parts[0]].(Node)
		if !ok || node.ID != parts[1] {
			return false
		}
	}
	for _, pair := range strings.Split(expectedEdges, ",") {
		parts := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(parts) != 2 {
			return false
		}
		edge, ok := row[parts[0]].(Edge)
		if !ok || edge.ID != parts[1] {
			return false
		}
	}
	return true
}

func splitProperties(value string) []string {
	properties := splitCSV(value)
	if len(properties) == 1 && properties[0] == "" {
		return nil
	}
	return properties
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}

func parseProperties(value string) map[string]interface{} {
	result := map[string]interface{}{}
	for _, item := range splitCSV(value) {
		parts := strings.SplitN(item, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		raw := strings.TrimSpace(parts[1])
		if integer, err := strconv.Atoi(raw); err == nil {
			result[key] = integer
		} else {
			result[key] = raw
		}
	}
	return result
}
