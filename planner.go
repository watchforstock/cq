package cq

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/blevesearch/bleve/v2"
	blevequery "github.com/blevesearch/bleve/v2/search/query"
)

const nodeLookupPageSize = 256
const maxPlanningConditionGroups = 256

type nodeLookup struct {
	alias     string
	pattern   *nodePattern
	query     blevequery.Query
	estimated uint64
	filters   []string
}

type edgeLookup struct {
	alias            string
	pattern          *edgePattern
	query            blevequery.Query
	estimated        uint64
	filters          []string
	temporal         bool
	useTemporal      bool
	temporalStartDay int64
	temporalEndDay   int64
}

func (s *Store) Explain(cypher string) (*ExplainPlan, error) {
	parsed, err := parseCypher(cypher)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.indexDirty {
		return nil, fmt.Errorf("query index is dirty; close and reopen the store to rebuild it")
	}
	plan, _, _, err := s.planQuery(parsed)
	if err != nil {
		return nil, err
	}
	return plan, nil
}

func (s *Store) planQuery(parsed parsedQuery) (*ExplainPlan, []*nodeLookup, []*edgeLookup, error) {
	if summary, ok := temporalAggregateSpecForQuery(parsed); ok {
		dayCount := uint64(summary.endDay/temporalDayMillis - summary.startDay/temporalDayMillis)
		filter := "UTC communication start-day buckets"
		if summary.active {
			filter = "UTC active-communication day"
		}
		return &ExplainPlan{
			Strategy:            "temporal_summary_aggregate",
			AccessPath:          "pebble_temporal_summary",
			Anchor:              parsed.Relationships[0].Alias,
			EstimatedCandidates: dayCount,
			Filters: []string{
				fmt.Sprintf("%s [%d,%d)", filter, summary.startDay, summary.endDay),
			},
			Reason:             "uses security-partitioned daily counts; candidate estimate reports bucket count, not protected event counts",
			summaryAggregation: true,
		}, nil, nil, nil
	}
	totalNodes, err := s.indexDocumentCount("kind.node")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read node index statistics: %w", err)
	}
	lookups := make([]*nodeLookup, 0, len(parsed.Nodes))
	anchorIndex := 0
	for i := range parsed.Nodes {
		lookup, err := s.planNodeLookup(&parsed.Nodes[i], parsed.ConditionGroups, totalNodes)
		if err != nil {
			return nil, nil, nil, err
		}
		lookups = append(lookups, lookup)
		if lookup.estimated < lookups[anchorIndex].estimated {
			anchorIndex = i
		}
	}

	bestEstimate := lookups[anchorIndex].estimated
	edgeLookups := make([]*edgeLookup, len(parsed.Relationships))
	anchorEdgeIndex := -1
	for i := range parsed.Relationships {
		lookup, err := s.planEdgeLookup(&parsed.Relationships[i], parsed.ConditionGroups, parsed.Condition)
		if err != nil {
			return nil, nil, nil, err
		}
		edgeLookups[i] = lookup
		if lookup != nil && (lookup.query != nil || lookup.temporal) && lookup.estimated <= bestEstimate {
			bestEstimate = lookup.estimated
			anchorEdgeIndex = i
		}
	}

	reason := "only one node pattern is present"
	var endEstimate *uint64
	if len(lookups) > 1 {
		endEstimateValue := lookups[len(lookups)-1].estimated
		endEstimate = &endEstimateValue
		reason = fmt.Sprintf("selected %q because it has the lowest estimated cardinality of %d path nodes", lookups[anchorIndex].alias, len(lookups))
		if anchorIndex == 0 || anchorIndex == len(lookups)-1 {
			otherEndpoint := lookups[len(lookups)-1]
			if anchorIndex == len(lookups)-1 {
				otherEndpoint = lookups[0]
			}
			reason = fmt.Sprintf("selected %q because its estimated cardinality is no greater than endpoint %q", lookups[anchorIndex].alias, otherEndpoint.alias)
		}
	}

	accessPath := "pebble_scan"
	strategy := "node_scan"
	anchor := lookups[anchorIndex]
	anchorName := anchor.alias
	anchorFilters := anchor.filters
	estimatedCandidates := anchor.estimated
	if anchorEdgeIndex >= 0 {
		edgeAnchor := edgeLookups[anchorEdgeIndex]
		anchorName = edgeAnchor.alias
		anchorFilters = edgeAnchor.filters
		estimatedCandidates = edgeAnchor.estimated
		if edgeAnchor.useTemporal {
			accessPath = "pebble_temporal_index"
			strategy = "temporal_index_seek_then_node_scan"
			estimatedCandidates = uint64((edgeAnchor.temporalEndDay - edgeAnchor.temporalStartDay) / temporalDayMillis)
			reason = fmt.Sprintf("selected relationship %q using UTC time buckets; estimate reports bucket count, not protected event counts", edgeAnchor.alias)
		} else {
			accessPath = "bleve_index"
			strategy = "edge_index_seek_then_node_scan"
			reason = fmt.Sprintf("selected relationship %q because its estimated cardinality is no greater than the most selective node pattern", edgeAnchor.alias)
		}
	} else if anchor.query != nil {
		accessPath = "bleve_index"
		strategy = "index_seek"
	}
	if len(parsed.Relationships) > 0 && anchorEdgeIndex < 0 {
		strategy += "_then_edge_scan"
	}
	if len(parsed.Aggregates) > 0 {
		strategy += "_aggregate"
	}

	nodeEstimates := make([]NodeEstimate, len(lookups))
	for i, lookup := range lookups {
		nodeEstimates[i] = NodeEstimate{Alias: lookup.alias, EstimatedCandidates: lookup.estimated}
	}
	plan := &ExplainPlan{
		Strategy:                 strategy,
		AccessPath:               accessPath,
		Anchor:                   anchorName,
		EstimatedCandidates:      estimatedCandidates,
		StartEstimatedCandidates: lookups[0].estimated,
		EndEstimatedCandidates:   endEstimate,
		NodeEstimates:            nodeEstimates,
		Filters:                  append([]string(nil), anchorFilters...),
		Reason:                   reason,
		anchorIndex:              anchorIndex,
		anchorEdgeIndex:          anchorEdgeIndex,
	}
	return plan, lookups, edgeLookups, nil
}

func (s *Store) planNodeLookup(pattern *nodePattern, conditionGroups [][]queryCondition, totalNodes uint64) (*nodeLookup, error) {
	lookup := &nodeLookup{
		alias:   pattern.Alias,
		pattern: pattern,
	}
	filters := make([]blevequery.Query, 0, len(pattern.Properties)+2)

	if pattern.Type != "" {
		typeQuery, typeNames := s.typeIndexQuery(pattern.Type)
		if typeQuery != nil {
			filters = append(filters, typeQuery)
			lookup.filters = append(lookup.filters, "ontology type "+strings.Join(typeNames, " or "))
		}
	}
	properties := make([]string, 0, len(pattern.Properties))
	for property := range pattern.Properties {
		properties = append(properties, property)
	}
	sort.Strings(properties)
	for _, property := range properties {
		value := pattern.Properties[property]
		if query, ok := indexValueQuery(value, "=", "property."+property); ok {
			filters = append(filters, query)
			lookup.filters = append(lookup.filters, fmt.Sprintf("%s = %s", property, formatQueryValue(value)))
		}
	}
	if query, queryFilters, ok := indexedConditionGroups(conditionGroups, pattern.Alias); ok {
		filters = append(filters, query)
		lookup.filters = append(lookup.filters, queryFilters...)
	}

	lookup.estimated = totalNodes
	if len(filters) == 0 {
		return lookup, nil
	}
	filters = append(filters, boolFieldQuery("kind.node"))
	lookup.query = bleve.NewConjunctionQuery(filters...)
	request := bleve.NewSearchRequest(lookup.query)
	request.Size = 1
	result, err := s.index.Search(request)
	if err != nil {
		return nil, fmt.Errorf("estimate query cardinality for node %q: %w", pattern.Alias, err)
	}
	lookup.estimated = result.Total
	return lookup, nil
}

func (s *Store) planEdgeLookup(pattern *edgePattern, conditionGroups [][]queryCondition, condition *conditionExpression) (*edgeLookup, error) {
	lookup := &edgeLookup{alias: pattern.Alias, pattern: pattern}
	if temporalRange, ok := extractTemporalQueryRange(condition, pattern.Alias); ok {
		lookup.temporalStartDay, lookup.temporalEndDay, lookup.temporal = temporalDayRange(temporalRange.startMillis, temporalRange.endMillis)
		if lookup.temporal {
			lookup.filters = append(lookup.filters, fmt.Sprintf("UTC temporal buckets [%d,%d)", lookup.temporalStartDay, lookup.temporalEndDay))
		}
	}
	filters := make([]blevequery.Query, 0, len(pattern.Properties)+2)
	properties := make([]string, 0, len(pattern.Properties))
	for property := range pattern.Properties {
		properties = append(properties, property)
	}
	sort.Strings(properties)
	for _, property := range properties {
		value := pattern.Properties[property]
		if query, ok := indexValueQuery(value, "=", "property."+property); ok {
			filters = append(filters, query)
			lookup.filters = append(lookup.filters, fmt.Sprintf("%s = %s", property, formatQueryValue(value)))
		}
	}
	if query, queryFilters, ok := indexedConditionGroups(conditionGroups, pattern.Alias); ok {
		filters = append(filters, query)
		lookup.filters = append(lookup.filters, queryFilters...)
	}
	if len(filters) == 0 && !lookup.temporal {
		return nil, nil
	}
	if len(filters) > 0 {
		filters = append(filters, boolFieldQuery("kind.edge"))
		if pattern.Type != "" {
			filters = append(filters, boolFieldQuery("edgeType."+pattern.Type))
			lookup.filters = append(lookup.filters, "relationship type "+pattern.Type)
		}
		lookup.query = bleve.NewConjunctionQuery(filters...)
		request := bleve.NewSearchRequest(lookup.query)
		request.Size = 1
		result, err := s.index.Search(request)
		if err != nil {
			return nil, fmt.Errorf("estimate query cardinality for relationship %q: %w", pattern.Alias, err)
		}
		lookup.estimated = result.Total
	}
	if lookup.temporal {
		estimate, err := s.temporalCandidateEstimate(lookup.temporalStartDay, lookup.temporalEndDay)
		if err != nil {
			return nil, fmt.Errorf("estimate temporal candidates for relationship %q: %w", pattern.Alias, err)
		}
		if lookup.query == nil || estimate <= lookup.estimated {
			lookup.estimated = estimate
			lookup.useTemporal = true
		}
	}
	return lookup, nil
}

func (s *Store) indexDocumentCount(field string) (uint64, error) {
	request := bleve.NewSearchRequest(boolFieldQuery(field))
	request.Size = 1
	result, err := s.index.Search(request)
	if err != nil {
		return 0, err
	}
	return result.Total, nil
}

func boolFieldQuery(field string) blevequery.Query {
	query := bleve.NewBoolFieldQuery(true)
	query.SetField(field)
	return query
}

func (s *Store) typeIndexQuery(requested string) (blevequery.Query, []string) {
	typeNames := []string{requested}
	for name := range s.ontology {
		if name != requested && s.isSubtypeOf(name, requested, map[string]bool{}) {
			typeNames = append(typeNames, name)
		}
	}
	sort.Strings(typeNames)
	queries := make([]blevequery.Query, 0, len(typeNames))
	for _, name := range typeNames {
		query := bleve.NewBoolFieldQuery(true)
		query.SetField("label." + name)
		queries = append(queries, query)
	}
	if len(queries) == 1 {
		return queries[0], typeNames
	}
	return bleve.NewDisjunctionQuery(queries...), typeNames
}

func indexedConditionGroups(groups [][]queryCondition, alias string) (blevequery.Query, []string, bool) {
	if len(groups) == 0 {
		return nil, nil, false
	}
	alternatives := make([]blevequery.Query, 0, len(groups))
	filters := make([]string, 0)
	for _, group := range groups {
		conjunction := make([]blevequery.Query, 0)
		for _, condition := range group {
			if condition.Alias != alias || !condition.Indexable {
				continue
			}
			if condition.Operator == "IN" {
				members := make([]blevequery.Query, 0, len(condition.Values))
				for _, value := range condition.Values {
					if query, ok := indexValueQuery(value, "=", "property."+condition.Property); ok {
						members = append(members, query)
					}
				}
				if len(members) > 0 {
					var memberQuery blevequery.Query
					if len(members) == 1 {
						memberQuery = members[0]
					} else {
						memberQuery = bleve.NewDisjunctionQuery(members...)
					}
					conjunction = append(conjunction, memberQuery)
					filters = append(filters, fmt.Sprintf("%s IN (%s)", condition.Property, formatQueryValues(condition.Values)))
				}
				continue
			}
			field := "property." + condition.Property
			if condition.Operator == "CONTAINS" || condition.Operator == "STARTS WITH" || condition.Operator == "ENDS WITH" {
				field = exactStringPropertyField(condition.Property)
			}
			if query, ok := indexValueQuery(condition.Value, condition.Operator, field); ok {
				conjunction = append(conjunction, query)
				filters = append(filters, fmt.Sprintf("%s %s %s", condition.Property, condition.Operator, formatQueryValue(condition.Value)))
			}
		}
		if len(conjunction) == 0 {
			return nil, nil, false
		}
		if len(conjunction) == 1 {
			alternatives = append(alternatives, conjunction[0])
		} else {
			alternatives = append(alternatives, bleve.NewConjunctionQuery(conjunction...))
		}
	}
	if len(alternatives) == 1 {
		return alternatives[0], filters, true
	}
	return bleve.NewDisjunctionQuery(alternatives...), filters, true
}

func formatQueryValues(values []interface{}) string {
	formatted := make([]string, len(values))
	for i, value := range values {
		formatted[i] = formatQueryValue(value)
	}
	return strings.Join(formatted, ", ")
}

func exactStringPropertyField(property string) string {
	return "propertyExact." + exactStringPropertyKey(property)
}

func exactStringPropertyKey(property string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(property))
}

func indexValueQuery(value interface{}, operator, field string) (blevequery.Query, bool) {
	if text, ok := value.(string); ok {
		if text == "" {
			return nil, false
		}
		var pattern string
		literal := regexp.QuoteMeta(text)
		switch operator {
		case "CONTAINS":
			pattern = "(?s).*" + literal + ".*"
		case "STARTS WITH":
			pattern = "(?s)" + literal + ".*"
		case "ENDS WITH":
			pattern = "(?s).*" + literal
		default:
			pattern = ""
		}
		if pattern != "" {
			query := bleve.NewRegexpQuery(pattern)
			query.SetField(field)
			return query, true
		}
	}
	if number, ok := numericValue(value); ok {
		var min, max *float64
		var minInclusive, maxInclusive *bool
		switch operator {
		case "=":
			min, max = &number, &number
			minInclusive, maxInclusive = boolPointer(true), boolPointer(true)
		case ">":
			min, minInclusive = &number, boolPointer(false)
		case ">=":
			min, minInclusive = &number, boolPointer(true)
		case "<":
			max, maxInclusive = &number, boolPointer(false)
		case "<=":
			max, maxInclusive = &number, boolPointer(true)
		default:
			return nil, false
		}
		query := bleve.NewNumericRangeInclusiveQuery(min, max, minInclusive, maxInclusive)
		query.SetField(field)
		return query, true
	}
	if boolean, ok := value.(bool); ok && operator == "=" {
		query := bleve.NewBoolFieldQuery(boolean)
		query.SetField(field)
		return query, true
	}
	if text, ok := value.(string); ok && operator == "=" && text != "" {
		query := bleve.NewMatchQuery(text)
		query.SetField(field)
		return query, true
	}
	return nil, false
}

func (s *Store) forEachLookupNode(lookup *nodeLookup, fn func(*Node) error) error {
	if lookup.query == nil {
		return s.forEachNode(fn)
	}

	for offset := 0; ; {
		request := bleve.NewSearchRequest(lookup.query)
		request.From = offset
		request.Size = nodeLookupPageSize
		result, err := s.index.Search(request)
		if err != nil {
			return fmt.Errorf("read node candidates from index: %w", err)
		}
		if len(result.Hits) == 0 {
			return nil
		}
		for _, hit := range result.Hits {
			if !strings.HasPrefix(hit.ID, "node:") {
				return fmt.Errorf("unexpected document id %q in node index", hit.ID)
			}
			node, exists := s.getNode(strings.TrimPrefix(hit.ID, "node:"))
			if !exists {
				continue
			}
			if err := fn(node); err != nil {
				return err
			}
		}
		offset += len(result.Hits)
		if uint64(offset) >= result.Total {
			return nil
		}
	}
}

func (s *Store) forEachLookupEdge(lookup *edgeLookup, fn func(*Edge) error) error {
	if lookup.useTemporal {
		return s.forEachTemporalEdge(lookup.temporalStartDay, lookup.temporalEndDay, fn)
	}
	for offset := 0; ; {
		request := bleve.NewSearchRequest(lookup.query)
		request.From = offset
		request.Size = nodeLookupPageSize
		result, err := s.index.Search(request)
		if err != nil {
			return fmt.Errorf("read relationship candidates from index: %w", err)
		}
		if len(result.Hits) == 0 {
			return nil
		}
		for _, hit := range result.Hits {
			if !strings.HasPrefix(hit.ID, "edge:") {
				return fmt.Errorf("unexpected document id %q in relationship index", hit.ID)
			}
			edge, exists := s.getEdge(strings.TrimPrefix(hit.ID, "edge:"))
			if !exists {
				continue
			}
			if err := fn(edge); err != nil {
				return err
			}
		}
		offset += len(result.Hits)
		if uint64(offset) >= result.Total {
			return nil
		}
	}
}

func (p *ExplainPlan) String() string {
	var builder strings.Builder
	builder.WriteString(p.AccessPath)
	builder.WriteString(" ")
	builder.WriteString(p.Strategy)
	builder.WriteString(" on ")
	builder.WriteString(p.Anchor)
	builder.WriteString(" (estimated candidates: ")
	builder.WriteString(strconv.FormatUint(p.EstimatedCandidates, 10))
	builder.WriteString(")")
	return builder.String()
}

func formatQueryValue(value interface{}) string {
	if text, ok := value.(string); ok {
		return strconv.Quote(text)
	}
	return fmt.Sprint(value)
}

func boolPointer(value bool) *bool {
	return &value
}
