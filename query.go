package cq

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxQueryRows = 10000

var errQueryWindowComplete = errors.New("query result window is complete")

type nodePattern struct {
	Alias      string
	Type       string
	Properties map[string]interface{}
}

type edgePattern struct {
	Alias      string
	Type       string
	Properties map[string]interface{}
	Direction  relationshipDirection
}

type relationshipDirection uint8

const (
	directionOutgoing relationshipDirection = iota
	directionIncoming
	directionUndirected
)

type conditionExpression struct {
	Condition *queryCondition
	Operator  string
	Left      *conditionExpression
	Right     *conditionExpression
}

type queryValueExpression struct {
	Alias     string
	Property  string
	Function  string
	Argument  *queryValueExpression
	Literal   interface{}
	IsLiteral bool
}

type queryCondition struct {
	Alias     string
	Property  string
	Operator  string
	Value     interface{}
	Values    []interface{}
	Left      *queryValueExpression
	Right     *queryValueExpression
	Negated   bool
	Indexable bool
}

type orderSpec struct {
	Variable   string
	Property   string
	Descending bool
}

type aggregateSpec struct {
	Variable string
	Alias    string
}

type aggregateCondition struct {
	Alias    string
	Operator string
	Value    interface{}
}

type projectionItem struct {
	Variable string
	Alias    string
	Property string
}

type parsedQuery struct {
	Nodes           []nodePattern
	Relationships   []edgePattern
	ConditionGroups [][]queryCondition
	Condition       *conditionExpression
	GroupBy         []string
	Aggregates      []aggregateSpec
	Having          []aggregateCondition
	Projections     []projectionItem
	OrderBy         []orderSpec
	Skip            int
	Limit           *int
}

type aggregateGroup struct {
	values map[string]any
	counts map[string]int64
}

func (s *Store) Query(cypher string, authorizations []string) (*QueryResult, error) {
	return s.QueryContext(context.Background(), cypher, authorizations)
}

func (s *Store) QueryContext(ctx context.Context, cypher string, authorizations []string) (*QueryResult, error) {
	started := time.Now()
	s.metrics.queryOperations.Inc()
	result, err := s.executeQuery(ctx, cypher, authorizations)
	s.metrics.queryDuration.Observe(time.Since(started).Seconds())
	if err != nil {
		s.metrics.queryErrors.Inc()
	}
	rows := 0
	if result != nil {
		rows = len(result.Rows)
	}
	s.metrics.queryRowsReturned.Observe(float64(rows))
	return result, err
}

func (s *Store) executeQuery(ctx context.Context, cypher string, authorizations []string) (*QueryResult, error) {
	parsed, err := parseCypher(cypher)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.indexDirty {
		return nil, fmt.Errorf("query index is dirty; close and reopen the store to rebuild it")
	}

	plan, lookups, edgeLookups, err := s.planQuery(parsed)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	result := &QueryResult{Nodes: []Node{}, Edges: []Edge{}, Rows: []map[string]any{}, Plan: plan.String()}
	if plan.summaryAggregation {
		return s.executeTemporalSummaryAggregate(ctx, parsed, authorizations, plan)
	}
	if parsed.Limit != nil && *parsed.Limit == 0 {
		return result, nil
	}
	nodeSeen := map[string]bool{}
	edgeSeen := map[string]bool{}
	skipDuringTraversal := len(parsed.OrderBy) == 0 && len(parsed.Aggregates) == 0
	skippedRows := 0
	var cachedNodeID string
	var cachedNode *Node
	getNode := func(id string) (*Node, bool) {
		if cachedNode != nil && cachedNodeID == id {
			return cachedNode, true
		}
		node, exists := s.getNode(id)
		if exists {
			cachedNodeID = id
			cachedNode = node
		}
		return node, exists
	}
	groups := map[string]*aggregateGroup{}
	if len(parsed.Aggregates) > 0 && len(parsed.GroupBy) == 0 {
		groups[""] = newAggregateGroup(parsed.Aggregates, nil)
	}
	var walkAnchoredPath func([]*Node, []*Edge, int, int) error
	processPath := func(anchorIndex int, anchorNode *Node, anchorEdgeIndex int, anchorEdge *Edge) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		nodes := make([]*Node, len(parsed.Nodes))
		edges := make([]*Edge, len(parsed.Relationships))
		if anchorEdgeIndex >= 0 {
			relation := parsed.Relationships[anchorEdgeIndex]
			if (relation.Type != "" && anchorEdge.Type != relation.Type) ||
				!s.edgeMatches(anchorEdge, &relation) ||
				!EvaluateSecurity(anchorEdge.Security, authorizations) {
				return nil
			}
			fromNode, fromExists := getNode(anchorEdge.From)
			toNode, toExists := getNode(anchorEdge.To)
			s.metrics.queryNodesScanned.Add(2)
			if !fromExists || !toExists {
				return nil
			}
			return forEachRelationshipOrientation(relation.Direction, func(leftNode, rightNode *Node) error {
				if !s.nodeMatches(leftNode, &parsed.Nodes[anchorEdgeIndex]) ||
					!s.nodeMatches(rightNode, &parsed.Nodes[anchorEdgeIndex+1]) {
					return nil
				}
				nodes[anchorEdgeIndex] = leftNode
				nodes[anchorEdgeIndex+1] = rightNode
				edges[anchorEdgeIndex] = anchorEdge
				err := walkAnchoredPath(nodes, edges, anchorIndex, anchorEdgeIndex)
				nodes[anchorEdgeIndex] = nil
				nodes[anchorEdgeIndex+1] = nil
				edges[anchorEdgeIndex] = nil
				return err
			}, fromNode, toNode)
		} else {
			nodes[anchorIndex] = anchorNode
			if !s.nodeMatches(anchorNode, &parsed.Nodes[anchorIndex]) {
				return nil
			}
		}

		return walkAnchoredPath(nodes, edges, anchorIndex, anchorEdgeIndex)
	}

	walkAnchoredPath = func(nodes []*Node, edges []*Edge, anchorIndex, anchorEdgeIndex int) error {
		var walkRight func(int) error
		walkRight = func(index int) error {
			if index == len(parsed.Nodes)-1 {
				row := make(map[string]any, len(nodes)+len(edges))
				for i, node := range nodes {
					row[parsed.Nodes[i].Alias] = *node
				}
				for i, edge := range edges {
					row[parsed.Relationships[i].Alias] = *edge
				}
				matches, err := conditionExpressionMatches(parsed.Condition, row)
				if err != nil {
					return err
				}
				if !matches {
					return nil
				}
				if skipDuringTraversal && skippedRows < parsed.Skip {
					skippedRows++
					return nil
				}
				if len(parsed.Aggregates) > 0 {
					if err := accumulateAggregate(groups, parsed, row); err != nil {
						return err
					}
				} else {
					if len(result.Rows) >= maxQueryRows {
						return fmt.Errorf("query exceeded the %d-row result limit; add a LIMIT clause", maxQueryRows)
					}
					for _, node := range nodes {
						addNodeResult(result, node, nodeSeen)
					}
					for _, edge := range edges {
						addEdgeResult(result, edge, edgeSeen)
					}
					result.Rows = append(result.Rows, row)
					if skipDuringTraversal && parsed.Limit != nil && len(result.Rows) >= *parsed.Limit {
						return errQueryWindowComplete
					}
				}
				return nil
			}

			relation := parsed.Relationships[index]
			return s.forEachRelationshipFrom(relation.Direction, nodes[index].ID, true, func(edge *Edge, nextID string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				s.metrics.queryEdgesScanned.Inc()
				if (relation.Type != "" && edge.Type != relation.Type) ||
					!s.edgeMatches(edge, &relation) ||
					!EvaluateSecurity(edge.Security, authorizations) {
					return nil
				}
				nextNode, exists := getNode(nextID)
				if !exists || !s.nodeMatches(nextNode, &parsed.Nodes[index+1]) {
					return nil
				}
				nodes[index+1] = nextNode
				edges[index] = edge
				err := walkRight(index + 1)
				nodes[index+1] = nil
				edges[index] = nil
				return err
			})
		}

		var walkLeft func(int) error
		walkLeft = func(index int) error {
			if index == 0 {
				if anchorEdgeIndex >= 0 {
					return walkRight(anchorEdgeIndex + 1)
				}
				return walkRight(anchorIndex)
			}
			relationIndex := index - 1
			relation := parsed.Relationships[relationIndex]
			return s.forEachRelationshipFrom(relation.Direction, nodes[index].ID, false, func(edge *Edge, previousID string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				s.metrics.queryEdgesScanned.Inc()
				if (relation.Type != "" && edge.Type != relation.Type) ||
					!s.edgeMatches(edge, &relation) ||
					!EvaluateSecurity(edge.Security, authorizations) {
					return nil
				}
				previousNode, exists := getNode(previousID)
				if !exists || !s.nodeMatches(previousNode, &parsed.Nodes[index-1]) {
					return nil
				}
				nodes[index-1] = previousNode
				edges[relationIndex] = edge
				err := walkLeft(index - 1)
				nodes[index-1] = nil
				edges[relationIndex] = nil
				return err
			})
		}

		if anchorEdgeIndex >= 0 {
			return walkLeft(anchorEdgeIndex)
		}
		if anchorIndex == 0 {
			return walkRight(anchorIndex)
		}
		return walkLeft(anchorIndex)
	}

	if plan.anchorEdgeIndex >= 0 {
		lookup := edgeLookups[plan.anchorEdgeIndex]
		if err := s.forEachLookupEdge(lookup, func(anchorEdge *Edge) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.metrics.queryEdgesScanned.Inc()
			return processPath(plan.anchorIndex, nil, plan.anchorEdgeIndex, anchorEdge)
		}); err != nil && !errors.Is(err, errQueryWindowComplete) {
			return nil, err
		}
	} else if err := s.forEachLookupNode(lookups[plan.anchorIndex], func(anchorNode *Node) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.metrics.queryNodesScanned.Inc()
		return processPath(plan.anchorIndex, anchorNode, -1, nil)
	}); err != nil && !errors.Is(err, errQueryWindowComplete) {
		return nil, err
	}
	if len(parsed.Aggregates) > 0 {
		if err := s.appendAggregateResults(result, groups, parsed, nodeSeen, edgeSeen); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if skipDuringTraversal {
		parsed.Skip = 0
	}
	applyQueryWindow(result, parsed)
	rebuildResultEntities(result, parsed)
	return result, nil
}

func newAggregateGroup(aggregates []aggregateSpec, values map[string]any) *aggregateGroup {
	counts := make(map[string]int64, len(aggregates))
	for _, aggregate := range aggregates {
		counts[aggregate.Alias] = 0
	}
	return &aggregateGroup{values: values, counts: counts}
}

func accumulateAggregate(groups map[string]*aggregateGroup, query parsedQuery, row map[string]any) error {
	return accumulateAggregateCount(groups, query, row, 1)
}

func accumulateAggregateCount(groups map[string]*aggregateGroup, query parsedQuery, row map[string]any, count int64) error {
	var key strings.Builder
	values := make(map[string]any, len(query.GroupBy))
	for _, variable := range query.GroupBy {
		value, exists := row[variable]
		if !exists {
			return fmt.Errorf("grouping variable %q is missing from matched path", variable)
		}
		values[variable] = value
		identity := aggregateValueIdentity(value)
		key.WriteString(strconv.Itoa(len(identity)))
		key.WriteByte(':')
		key.WriteString(identity)
	}
	groupKey := key.String()
	group, exists := groups[groupKey]
	if !exists {
		if len(groups) >= maxQueryRows {
			return fmt.Errorf("query exceeded the %d-group aggregation limit", maxQueryRows)
		}
		group = newAggregateGroup(query.Aggregates, values)
		groups[groupKey] = group
	}
	for _, aggregate := range query.Aggregates {
		if value, exists := row[aggregate.Variable]; exists && value != nil {
			group.counts[aggregate.Alias] += count
		}
	}
	return nil
}

func (s *Store) executeTemporalSummaryAggregate(ctx context.Context, query parsedQuery, authorizations []string, plan *ExplainPlan) (*QueryResult, error) {
	spec, ok := temporalAggregateSpecForQuery(query)
	if !ok {
		return nil, fmt.Errorf("temporal summary plan is no longer applicable")
	}
	result := &QueryResult{Nodes: []Node{}, Edges: []Edge{}, Rows: []map[string]any{}, Plan: plan.String()}
	if query.Limit != nil && *query.Limit == 0 {
		return result, nil
	}
	groups := make(map[string]*aggregateGroup)
	if len(query.GroupBy) == 0 {
		groups[""] = newAggregateGroup(query.Aggregates, nil)
	}
	relation := query.Relationships[0]
	err := s.forEachTemporalSummary(spec.startDay, spec.endDay, func(key temporalSummaryKey, summary temporalSummary) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if (relation.Type != "" && relation.Type != key.Type) ||
			!EvaluateSecurity(key.Security, authorizations) {
			return nil
		}
		count := summary.StartCount
		if spec.active {
			count = summary.ActiveCount
		}
		if count == 0 {
			return nil
		}
		fromNode, fromExists := s.getNode(key.From)
		toNode, toExists := s.getNode(key.To)
		s.metrics.queryNodesScanned.Add(2)
		if !fromExists || !toExists {
			return nil
		}
		return forEachTemporalSummaryOrientation(relation.Direction, fromNode, toNode, func(leftNode, rightNode *Node) error {
			if !s.nodeMatches(leftNode, &query.Nodes[0]) ||
				!s.nodeMatches(rightNode, &query.Nodes[1]) {
				return nil
			}
			row := map[string]any{
				query.Nodes[0].Alias: *leftNode,
				query.Nodes[1].Alias: *rightNode,
				relation.Alias:       Edge{},
			}
			return accumulateAggregateCount(groups, query, row, count)
		})
	})
	if err != nil {
		return nil, err
	}
	if err := s.appendAggregateResults(result, groups, query, map[string]bool{}, map[string]bool{}); err != nil {
		return nil, err
	}
	applyQueryWindow(result, query)
	rebuildResultEntities(result, query)
	return result, nil
}

func forEachTemporalSummaryOrientation(direction relationshipDirection, from, to *Node, fn func(*Node, *Node) error) error {
	switch direction {
	case directionIncoming:
		return fn(to, from)
	case directionUndirected:
		if err := fn(from, to); err != nil {
			return err
		}
		if from.ID != to.ID {
			return fn(to, from)
		}
		return nil
	default:
		return fn(from, to)
	}
}

func aggregateValueIdentity(value any) string {
	switch entity := value.(type) {
	case Node:
		return "node:" + entity.ID
	case Edge:
		return "edge:" + entity.ID
	default:
		return fmt.Sprintf("%T:%v", value, value)
	}
}

func (s *Store) appendAggregateResults(result *QueryResult, groups map[string]*aggregateGroup, query parsedQuery, nodeSeen, edgeSeen map[string]bool) error {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		group := groups[key]
		if !aggregateConditionsMatch(group, query.Having) {
			continue
		}
		if len(result.Rows) >= maxQueryRows {
			return fmt.Errorf("query exceeded the %d-row result limit", maxQueryRows)
		}
		row := make(map[string]any, len(query.Projections))
		for _, projection := range query.Projections {
			var value any
			if count, exists := group.counts[projection.Variable]; exists {
				value = count
			} else {
				value = group.values[projection.Variable]
			}
			if projection.Property != "" {
				value = projectedProperty(value, projection.Property)
			}
			row[projection.Alias] = value
			switch entity := value.(type) {
			case Node:
				addNodeResult(result, &entity, nodeSeen)
			case Edge:
				addEdgeResult(result, &entity, edgeSeen)
			}
		}
		result.Rows = append(result.Rows, row)
	}
	return nil
}

func aggregateConditionsMatch(group *aggregateGroup, conditions []aggregateCondition) bool {
	for _, condition := range conditions {
		count, exists := group.counts[condition.Alias]
		if !exists || !compareQueryValues(count, condition.Value, condition.Operator) {
			return false
		}
	}
	return true
}

func projectedProperty(value any, property string) any {
	switch entity := value.(type) {
	case Node:
		return entity.Properties[property]
	case Edge:
		return entity.Properties[property]
	default:
		return nil
	}
}

func (s *Store) nodeMatchesPattern(node *Node, pattern *nodePattern) bool {
	if pattern.Type != "" && !s.matchesType(node, pattern.Type) {
		return false
	}
	for key, expected := range pattern.Properties {
		if actual, exists := node.Properties[key]; !exists || fmt.Sprint(actual) != fmt.Sprint(expected) {
			return false
		}
	}
	return true
}

func (s *Store) nodeMatches(node *Node, pattern *nodePattern) bool {
	return s.nodeMatchesPattern(node, pattern)
}

func (s *Store) matchesType(node *Node, requested string) bool {
	if baseType, _, canonical := canonicalNodeIdentity(node.ID); canonical && baseType == requested {
		return true
	}
	for _, nodeLabel := range node.Labels {
		if s.isSubtypeOf(nodeLabel, requested, map[string]bool{}) {
			return true
		}
		if nodeLabel == requested {
			return true
		}
	}
	return node.Type == requested
}

func (s *Store) isSubtypeOf(nodeType, requested string, visited map[string]bool) bool {
	if nodeType == requested {
		return true
	}
	if visited[nodeType] {
		return false
	}
	visited[nodeType] = true
	ontology, exists := s.ontology[nodeType]
	if !exists {
		return false
	}
	for _, parent := range ontology.Parents {
		if s.isSubtypeOf(parent, requested, visited) {
			return true
		}
	}
	return false
}

func (s *Store) edgeMatches(edge *Edge, pattern *edgePattern) bool {
	for key, expected := range pattern.Properties {
		actual, exists := edge.Properties[key]
		if !exists || fmt.Sprint(actual) != fmt.Sprint(expected) {
			return false
		}
	}
	return true
}

type predicateTruth uint8

const (
	predicateUnknown predicateTruth = iota
	predicateFalse
	predicateTrue
)

func conditionExpressionMatches(expression *conditionExpression, row map[string]any) (bool, error) {
	result, err := evaluateConditionExpression(expression, row)
	return result == predicateTrue, err
}

func evaluateConditionExpression(expression *conditionExpression, row map[string]any) (predicateTruth, error) {
	if expression == nil {
		return predicateTrue, nil
	}
	switch expression.Operator {
	case "NOT":
		result, err := evaluateConditionExpression(expression.Left, row)
		if err != nil {
			return predicateUnknown, err
		}
		return negatePredicateTruth(result), nil
	case "AND":
		left, err := evaluateConditionExpression(expression.Left, row)
		if err != nil {
			return predicateUnknown, err
		}
		if left == predicateFalse {
			return predicateFalse, nil
		}
		right, err := evaluateConditionExpression(expression.Right, row)
		if err != nil {
			return predicateUnknown, err
		}
		if right == predicateFalse {
			return predicateFalse, nil
		}
		if left == predicateUnknown || right == predicateUnknown {
			return predicateUnknown, nil
		}
		return predicateTrue, nil
	case "OR":
		left, err := evaluateConditionExpression(expression.Left, row)
		if err != nil {
			return predicateUnknown, err
		}
		if left == predicateTrue {
			return predicateTrue, nil
		}
		right, err := evaluateConditionExpression(expression.Right, row)
		if err != nil {
			return predicateUnknown, err
		}
		if right == predicateTrue {
			return predicateTrue, nil
		}
		if left == predicateUnknown || right == predicateUnknown {
			return predicateUnknown, nil
		}
		return predicateFalse, nil
	default:
		if expression.Condition == nil {
			return predicateFalse, nil
		}
		return queryConditionTruth(*expression.Condition, row)
	}
}

func negatePredicateTruth(value predicateTruth) predicateTruth {
	switch value {
	case predicateTrue:
		return predicateFalse
	case predicateFalse:
		return predicateTrue
	default:
		return predicateUnknown
	}
}

func queryConditionTruth(condition queryCondition, row map[string]any) (predicateTruth, error) {
	actual, hasActual, err := evaluateQueryValue(condition.Left, row)
	if err != nil {
		return predicateUnknown, err
	}
	var result predicateTruth
	switch condition.Operator {
	case "IS NULL":
		if !hasActual || actual == nil {
			result = predicateTrue
		} else {
			result = predicateFalse
		}
	case "IS NOT NULL":
		if hasActual && actual != nil {
			result = predicateTrue
		} else {
			result = predicateFalse
		}
	case "IN":
		if !hasActual || actual == nil {
			result = predicateUnknown
			break
		}
		hasNullCandidate := false
		for _, candidate := range condition.Values {
			if candidate == nil {
				hasNullCandidate = true
				continue
			}
			if valuesEqual(actual, candidate) {
				result = predicateTrue
				break
			}
		}
		if result != predicateTrue {
			if hasNullCandidate {
				result = predicateUnknown
			} else {
				result = predicateFalse
			}
		}
	case "CONTAINS", "STARTS WITH", "ENDS WITH":
		expected, hasExpected, err := evaluateQueryValue(condition.Right, row)
		if err != nil {
			return predicateUnknown, err
		}
		actualString, actualIsString := actual.(string)
		expectedString, expectedIsString := expected.(string)
		if !hasActual || actual == nil || !hasExpected || expected == nil {
			result = predicateUnknown
			break
		}
		if !actualIsString || !expectedIsString {
			result = predicateFalse
			break
		}
		switch condition.Operator {
		case "CONTAINS":
			if strings.Contains(actualString, expectedString) {
				result = predicateTrue
			} else {
				result = predicateFalse
			}
		case "STARTS WITH":
			if strings.HasPrefix(actualString, expectedString) {
				result = predicateTrue
			} else {
				result = predicateFalse
			}
		default:
			if strings.HasSuffix(actualString, expectedString) {
				result = predicateTrue
			} else {
				result = predicateFalse
			}
		}
	default:
		expected, hasExpected, err := evaluateQueryValue(condition.Right, row)
		if err != nil {
			return predicateUnknown, err
		}
		if !hasActual || actual == nil || !hasExpected || expected == nil {
			result = predicateUnknown
		} else if compareQueryValues(actual, expected, condition.Operator) {
			result = predicateTrue
		} else {
			result = predicateFalse
		}
	}
	if condition.Negated {
		result = negatePredicateTruth(result)
	}
	return result, nil
}

func evaluateQueryValue(expression *queryValueExpression, row map[string]any) (interface{}, bool, error) {
	if expression == nil {
		return nil, false, fmt.Errorf("missing predicate value expression")
	}
	if expression.IsLiteral {
		return expression.Literal, true, nil
	}
	if expression.Alias != "" {
		entity, exists := row[expression.Alias]
		if !exists {
			return nil, false, nil
		}
		properties, isEntity := entityProperties(entity)
		if !isEntity {
			return nil, false, nil
		}
		value, exists := properties[expression.Property]
		return value, exists, nil
	}
	argument, exists, err := evaluateQueryValue(expression.Argument, row)
	if err != nil {
		return nil, false, err
	}
	if !exists || argument == nil {
		return nil, true, nil
	}
	switch expression.Function {
	case "tolower":
		value, ok := argument.(string)
		if !ok {
			return nil, false, fmt.Errorf("toLower requires a string, got %T", argument)
		}
		return strings.ToLower(value), true, nil
	case "toupper":
		value, ok := argument.(string)
		if !ok {
			return nil, false, fmt.Errorf("toUpper requires a string, got %T", argument)
		}
		return strings.ToUpper(value), true, nil
	case "size":
		switch value := argument.(type) {
		case string:
			return int64(utf8.RuneCountInString(value)), true, nil
		case []any:
			return int64(len(value)), true, nil
		default:
			return nil, false, fmt.Errorf("size requires a string or list, got %T", argument)
		}
	default:
		return nil, false, fmt.Errorf("unsupported scalar function %q", expression.Function)
	}
}

func forEachRelationshipOrientation(direction relationshipDirection, fn func(*Node, *Node) error, from, to *Node) error {
	switch direction {
	case directionIncoming:
		return fn(to, from)
	case directionUndirected:
		if err := fn(from, to); err != nil {
			return err
		}
		if from.ID != to.ID {
			return fn(to, from)
		}
		return nil
	default:
		return fn(from, to)
	}
}

func (s *Store) forEachRelationshipFrom(direction relationshipDirection, nodeID string, movingRight bool, fn func(*Edge, string) error) error {
	if direction == directionUndirected {
		seen := make(map[string]bool)
		visit := func(edge *Edge, endpointIsFrom bool) error {
			if seen[edge.ID] {
				return nil
			}
			seen[edge.ID] = true
			if endpointIsFrom && edge.From == nodeID {
				return fn(edge, edge.To)
			}
			if !endpointIsFrom && edge.To == nodeID {
				return fn(edge, edge.From)
			}
			return nil
		}
		if err := s.forEachEdgeFrom(nodeID, func(edge *Edge) error { return visit(edge, true) }); err != nil {
			return err
		}
		return s.forEachEdgeTo(nodeID, func(edge *Edge) error { return visit(edge, false) })
	}
	endpointIsFrom := (direction == directionOutgoing) == movingRight
	if endpointIsFrom {
		return s.forEachEdgeFrom(nodeID, func(edge *Edge) error {
			return fn(edge, edge.To)
		})
	}
	return s.forEachEdgeTo(nodeID, func(edge *Edge) error {
		return fn(edge, edge.From)
	})
}

func entityProperties(value any) (map[string]any, bool) {
	switch entity := value.(type) {
	case Node:
		return entity.Properties, true
	case Edge:
		return entity.Properties, true
	default:
		return nil, false
	}
}

func applyQueryWindow(result *QueryResult, query parsedQuery) {
	if len(query.OrderBy) > 0 {
		sort.SliceStable(result.Rows, func(i, j int) bool {
			for _, order := range query.OrderBy {
				left := orderedValue(result.Rows[i], order)
				right := orderedValue(result.Rows[j], order)
				comparison := compareOrderedValues(left, right)
				if comparison != 0 {
					if order.Descending {
						return comparison > 0
					}
					return comparison < 0
				}
			}
			return false
		})
	}
	start := min(query.Skip, len(result.Rows))
	end := len(result.Rows)
	if query.Limit != nil {
		end = min(end, start+*query.Limit)
	}
	result.Rows = result.Rows[start:end]
}

func orderedValue(row map[string]any, order orderSpec) any {
	value := row[order.Variable]
	if order.Property == "" {
		return value
	}
	properties, ok := entityProperties(value)
	if !ok {
		return nil
	}
	return properties[order.Property]
}

func compareOrderedValues(left, right any) int {
	if left == nil && right == nil {
		return 0
	}
	if left == nil {
		return -1
	}
	if right == nil {
		return 1
	}
	if leftNumber, ok := numericValue(left); ok {
		if rightNumber, ok := numericValue(right); ok {
			switch {
			case leftNumber < rightNumber:
				return -1
			case leftNumber > rightNumber:
				return 1
			default:
				return 0
			}
		}
	}
	if leftString, ok := left.(string); ok {
		if rightString, ok := right.(string); ok {
			return strings.Compare(leftString, rightString)
		}
	}
	return strings.Compare(fmt.Sprint(left), fmt.Sprint(right))
}

func rebuildResultEntities(result *QueryResult, query parsedQuery) {
	result.Nodes = []Node{}
	result.Edges = []Edge{}
	nodesSeen := map[string]bool{}
	edgesSeen := map[string]bool{}
	for _, row := range result.Rows {
		if len(query.Aggregates) > 0 {
			for _, value := range row {
				switch entity := value.(type) {
				case Node:
					addNodeResult(result, &entity, nodesSeen)
				case Edge:
					addEdgeResult(result, &entity, edgesSeen)
				}
			}
			continue
		}
		for _, pattern := range query.Nodes {
			if entity, ok := row[pattern.Alias].(Node); ok {
				addNodeResult(result, &entity, nodesSeen)
			}
		}
		for _, pattern := range query.Relationships {
			if entity, ok := row[pattern.Alias].(Edge); ok {
				addEdgeResult(result, &entity, edgesSeen)
			}
		}
	}
}

func addNodeResult(result *QueryResult, node *Node, seen map[string]bool) {
	if !seen[node.ID] {
		copy := *node
		copy.Properties = cloneProperties(node.Properties)
		result.Nodes = append(result.Nodes, copy)
		seen[node.ID] = true
	}
}

func addEdgeResult(result *QueryResult, edge *Edge, seen map[string]bool) {
	if !seen[edge.ID] {
		copy := *edge
		copy.Properties = cloneProperties(edge.Properties)
		result.Edges = append(result.Edges, copy)
		seen[edge.ID] = true
	}
}
