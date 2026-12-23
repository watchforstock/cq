package cq

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"cq/internal/cypher"
	"github.com/antlr4-go/antlr/v4"
)

type syntaxErrors struct {
	*antlr.DefaultErrorListener
	messages []string
}

func (e *syntaxErrors) SyntaxError(_ antlr.Recognizer, _ interface{}, line, column int, message string, _ antlr.RecognitionException) {
	e.messages = append(e.messages, fmt.Sprintf("line %d:%d %s", line, column, message))
}

func parseCypher(source string) (parsedQuery, error) {
	errors := &syntaxErrors{DefaultErrorListener: antlr.NewDefaultErrorListener()}
	input := antlr.NewInputStream(source)
	lexer := cypher.NewCypherLexer(input)
	lexer.RemoveErrorListeners()
	lexer.AddErrorListener(errors)
	parser := cypher.NewCypherParser(antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel))
	parser.RemoveErrorListeners()
	parser.AddErrorListener(errors)
	tree := parser.Query()
	if len(errors.messages) > 0 {
		return parsedQuery{}, fmt.Errorf("invalid Cypher query: %s", strings.Join(errors.messages, "; "))
	}

	pattern := tree.Pattern()
	start, err := parseNodeContext(pattern.NodePattern())
	if err != nil {
		return parsedQuery{}, err
	}
	result := parsedQuery{Nodes: []nodePattern{start}}
	for _, relationshipContext := range pattern.AllRelationshipPattern() {
		relation, err := parseRelationshipContext(relationshipContext.RelationshipDetail())
		if err != nil {
			return parsedQuery{}, err
		}
		switch {
		case relationshipContext.LEFT_ARROW() != nil:
			relation.Direction = directionIncoming
		case relationshipContext.ARROW() == nil:
			relation.Direction = directionUndirected
		}
		end, err := parseNodeContext(relationshipContext.NodePattern())
		if err != nil {
			return parsedQuery{}, err
		}
		result.Relationships = append(result.Relationships, relation)
		result.Nodes = append(result.Nodes, end)
	}
	if where := tree.WhereClause(); where != nil {
		condition, err := parseOrCondition(where.OrCondition())
		if err != nil {
			return parsedQuery{}, err
		}
		result.Condition = condition
		if groups, ok := conditionDNF(condition, maxPlanningConditionGroups); ok {
			result.ConditionGroups = groups
		}
	}
	if withClause := tree.WithClause(); withClause != nil {
		for _, item := range withClause.AllWithItem() {
			variables := item.AllVariable()
			if item.COUNT() != nil {
				result.Aggregates = append(result.Aggregates, aggregateSpec{
					Variable: variables[0].GetText(),
					Alias:    variables[1].GetText(),
				})
			} else {
				result.GroupBy = append(result.GroupBy, variables[0].GetText())
			}
		}
		if having := withClause.HavingClause(); having != nil {
			for _, predicate := range having.AllAggregatePredicate() {
				result.Having = append(result.Having, aggregateCondition{
					Alias:    predicate.Variable().GetText(),
					Operator: predicate.ComparisonOperator().GetText(),
					Value:    parseLiteralContext(predicate.Literal()),
				})
			}
		}
		if len(result.Aggregates) == 0 {
			return parsedQuery{}, fmt.Errorf("WITH currently requires at least one count aggregate")
		}
	}
	for _, item := range tree.ReturnItems().AllReturnItem() {
		variables := item.AllVariable()
		projection := projectionItem{Variable: variables[0].GetText(), Alias: variables[0].GetText()}
		if item.DOT() != nil {
			projection.Property = variables[1].GetText()
			projection.Alias = projection.Property
		}
		if item.AS() != nil {
			projection.Alias = variables[len(variables)-1].GetText()
		}
		result.Projections = append(result.Projections, projection)
	}
	if orderBy := tree.OrderByClause(); orderBy != nil {
		for _, item := range orderBy.AllOrderItem() {
			variables := item.AllVariable()
			order := orderSpec{Variable: variables[0].GetText(), Descending: item.DESC() != nil}
			if item.DOT() != nil {
				order.Property = variables[1].GetText()
			}
			result.OrderBy = append(result.OrderBy, order)
		}
	}
	if skip := tree.SkipClause(); skip != nil {
		result.Skip, err = parseQueryWindowValue(skip.NUMBER().GetText(), "SKIP")
		if err != nil {
			return parsedQuery{}, err
		}
	}
	if limit := tree.LimitClause(); limit != nil {
		value, err := parseQueryWindowValue(limit.NUMBER().GetText(), "LIMIT")
		if err != nil {
			return parsedQuery{}, err
		}
		result.Limit = &value
	}
	if len(result.Aggregates) > 0 {
		if len(result.Projections) == 0 {
			return parsedQuery{}, fmt.Errorf("RETURN * is not supported with count aggregates")
		}
		if err := validateAggregation(result); err != nil {
			return parsedQuery{}, err
		}
	}
	return result, nil
}

func parseOrCondition(context cypher.IOrConditionContext) (*conditionExpression, error) {
	terms := make([]*conditionExpression, 0, len(context.AllAndCondition()))
	for _, conjunction := range context.AllAndCondition() {
		term, err := parseAndCondition(conjunction)
		if err != nil {
			return nil, err
		}
		terms = append(terms, term)
	}
	return combineConditionExpressions("OR", terms), nil
}

func parseAndCondition(context cypher.IAndConditionContext) (*conditionExpression, error) {
	terms := make([]*conditionExpression, 0, len(context.AllBooleanPrimary()))
	for _, primary := range context.AllBooleanPrimary() {
		var term *conditionExpression
		var err error
		if primary.NOT() != nil {
			term, err = parseAndConditionBooleanPrimary(primary.BooleanPrimary())
			if err == nil {
				term = &conditionExpression{Operator: "NOT", Left: term}
			}
		} else if primary.Predicate() != nil {
			var condition queryCondition
			condition, err = parsePredicateContext(primary.Predicate())
			if err == nil {
				term = &conditionExpression{Condition: &condition}
			}
		} else {
			term, err = parseOrCondition(primary.OrCondition())
		}
		if err != nil {
			return nil, err
		}
		terms = append(terms, term)
	}
	return combineConditionExpressions("AND", terms), nil
}

func parseAndConditionBooleanPrimary(primary cypher.IBooleanPrimaryContext) (*conditionExpression, error) {
	if primary == nil {
		return nil, fmt.Errorf("NOT requires a predicate")
	}
	if primary.NOT() != nil {
		child, err := parseAndConditionBooleanPrimary(primary.BooleanPrimary())
		if err != nil {
			return nil, err
		}
		return &conditionExpression{Operator: "NOT", Left: child}, nil
	}
	if primary.Predicate() != nil {
		condition, err := parsePredicateContext(primary.Predicate())
		if err != nil {
			return nil, err
		}
		return &conditionExpression{Condition: &condition}, nil
	}
	return parseOrCondition(primary.OrCondition())
}

func combineConditionExpressions(operator string, terms []*conditionExpression) *conditionExpression {
	if len(terms) == 0 {
		return nil
	}
	result := terms[0]
	for _, term := range terms[1:] {
		result = &conditionExpression{Operator: operator, Left: result, Right: term}
	}
	return result
}

func conditionDNF(expression *conditionExpression, maxGroups int) ([][]queryCondition, bool) {
	if expression == nil {
		return nil, true
	}
	if expression.Condition != nil {
		return [][]queryCondition{{*expression.Condition}}, true
	}
	if expression.Operator == "NOT" {
		return nil, false
	}
	left, ok := conditionDNF(expression.Left, maxGroups)
	if !ok {
		return nil, false
	}
	right, ok := conditionDNF(expression.Right, maxGroups)
	if !ok {
		return nil, false
	}
	if expression.Operator == "OR" {
		if len(left)+len(right) > maxGroups {
			return nil, false
		}
		return append(left, right...), true
	}
	if len(left)*len(right) > maxGroups {
		return nil, false
	}
	result := make([][]queryCondition, 0, len(left)*len(right))
	for _, leftGroup := range left {
		for _, rightGroup := range right {
			group := make([]queryCondition, 0, len(leftGroup)+len(rightGroup))
			group = append(group, leftGroup...)
			group = append(group, rightGroup...)
			result = append(result, group)
		}
	}
	return result, true
}

func parsePredicateContext(predicate cypher.IPredicateContext) (queryCondition, error) {
	left, err := parseValueExpression(predicate.ValueExpression(0))
	if err != nil {
		return queryCondition{}, err
	}
	condition := queryCondition{Left: left}
	if left.Alias != "" {
		condition.Alias = left.Alias
		condition.Property = left.Property
	}
	switch {
	case predicate.ComparisonOperator() != nil:
		condition.Operator = predicate.ComparisonOperator().GetText()
		right, err := parseValueExpression(predicate.ValueExpression(1))
		if err != nil {
			return queryCondition{}, err
		}
		condition.Right = right
		condition.Indexable = left.Alias != "" && right.IsLiteral
		if right.IsLiteral {
			condition.Value = right.Literal
		}
	case predicate.IN() != nil:
		condition.Operator = "IN"
		condition.Negated = predicate.NOT() != nil
		for _, literal := range predicate.AllLiteral() {
			condition.Values = append(condition.Values, parseLiteralContext(literal))
		}
		condition.Indexable = left.Alias != "" && !condition.Negated
	case predicate.IS() != nil && predicate.NOT() != nil:
		condition.Operator = "IS NOT NULL"
	case predicate.IS() != nil:
		condition.Operator = "IS NULL"
	case predicate.CONTAINS() != nil:
		condition.Operator = "CONTAINS"
		condition.Negated = predicate.NOT() != nil
		condition.Right, err = parseValueExpression(predicate.ValueExpression(1))
	case predicate.STARTS() != nil:
		condition.Operator = "STARTS WITH"
		condition.Negated = predicate.NOT() != nil
		condition.Right, err = parseValueExpression(predicate.ValueExpression(1))
	case predicate.ENDS() != nil:
		condition.Operator = "ENDS WITH"
		condition.Negated = predicate.NOT() != nil
		condition.Right, err = parseValueExpression(predicate.ValueExpression(1))
	default:
		return queryCondition{}, fmt.Errorf("unsupported predicate %q", predicate.GetText())
	}
	if err != nil {
		return queryCondition{}, err
	}
	if condition.Right != nil && condition.Right.IsLiteral {
		condition.Value = condition.Right.Literal
	}
	if condition.Operator == "CONTAINS" || condition.Operator == "STARTS WITH" || condition.Operator == "ENDS WITH" {
		if condition.Right == nil {
			return queryCondition{}, fmt.Errorf("%s requires a value expression", condition.Operator)
		}
		if condition.Right.IsLiteral {
			if _, isString := condition.Right.Literal.(string); !isString {
				return queryCondition{}, fmt.Errorf("%s requires a string literal or string-valued expression", condition.Operator)
			}
			condition.Indexable = left.Alias != "" && !condition.Negated
		}
	}
	return condition, nil
}

func parseValueExpression(context cypher.IValueExpressionContext) (*queryValueExpression, error) {
	if property := context.PropertyReference(); property != nil {
		variables := property.AllVariable()
		return &queryValueExpression{
			Alias:    variables[0].GetText(),
			Property: variables[1].GetText(),
		}, nil
	}
	if function := context.FunctionCall(); function != nil {
		name := strings.ToLower(function.IDENTIFIER().GetText())
		switch name {
		case "tolower", "toupper", "size":
		default:
			return nil, fmt.Errorf("unsupported scalar function %q", function.IDENTIFIER().GetText())
		}
		argument, err := parseValueExpression(function.ValueExpression())
		if err != nil {
			return nil, err
		}
		return &queryValueExpression{Function: name, Argument: argument}, nil
	}
	if literal := context.Literal(); literal != nil {
		return &queryValueExpression{
			Literal:   parseLiteralContext(literal),
			IsLiteral: true,
		}, nil
	}
	return nil, fmt.Errorf("invalid predicate value expression %q", context.GetText())
}

func parseQueryWindowValue(raw, clause string) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", clause)
	}
	if value > maxQueryRows {
		return 0, fmt.Errorf("%s cannot exceed %d", clause, maxQueryRows)
	}
	return value, nil
}

func validateAggregation(query parsedQuery) error {
	pathVariables := make(map[string]bool, len(query.Nodes)+len(query.Relationships))
	for _, node := range query.Nodes {
		pathVariables[node.Alias] = true
	}
	for _, relationship := range query.Relationships {
		pathVariables[relationship.Alias] = true
	}
	scope := make(map[string]bool, len(query.GroupBy)+len(query.Aggregates))
	for _, variable := range query.GroupBy {
		if !pathVariables[variable] {
			return fmt.Errorf("WITH grouping variable %q is not present in the MATCH path", variable)
		}
		scope[variable] = true
	}
	aggregateAliases := make(map[string]bool, len(query.Aggregates))
	for _, aggregate := range query.Aggregates {
		if !pathVariables[aggregate.Variable] {
			return fmt.Errorf("COUNT variable %q is not present in the MATCH path", aggregate.Variable)
		}
		if scope[aggregate.Alias] {
			return fmt.Errorf("aggregate alias %q conflicts with a grouping variable", aggregate.Alias)
		}
		scope[aggregate.Alias] = true
		aggregateAliases[aggregate.Alias] = true
	}
	for _, condition := range query.Having {
		if !aggregateAliases[condition.Alias] {
			return fmt.Errorf("WITH WHERE variable %q is not a count aggregate", condition.Alias)
		}
	}
	for _, projection := range query.Projections {
		if !scope[projection.Variable] {
			return fmt.Errorf("RETURN variable %q is not present in the WITH projection", projection.Variable)
		}
	}
	return nil
}

func parseNodeContext(context cypher.INodePatternContext) (nodePattern, error) {
	variables := context.AllVariable()
	alias := ""
	typeName := ""
	if context.COLON(0) != nil {
		switch len(variables) {
		case 3:
			alias = variables[0].GetText()
			typeName = variables[1].GetText() + ":" + variables[2].GetText()
		case 2:
			if variables[0].GetStart().GetTokenIndex() < context.COLON(0).GetSymbol().GetTokenIndex() {
				alias = variables[0].GetText()
				typeName = variables[1].GetText()
			} else {
				typeName = variables[0].GetText() + ":" + variables[1].GetText()
			}
		case 1:
			typeName = variables[0].GetText()
		}
	} else if len(variables) == 1 {
		alias = variables[0].GetText()
	}
	if alias == "" {
		return nodePattern{}, fmt.Errorf("node pattern requires an alias")
	}
	properties, err := parsePropertyContext(context.PropertyMap())
	if err != nil {
		return nodePattern{}, err
	}
	return nodePattern{Alias: alias, Type: typeName, Properties: properties}, nil
}

func parseRelationshipContext(context cypher.IRelationshipDetailContext) (edgePattern, error) {
	result := edgePattern{Alias: "r"}
	if context == nil {
		return result, nil
	}
	variables := context.AllVariable()
	if context.COLON() != nil {
		if len(variables) == 2 {
			result.Alias = variables[0].GetText()
			result.Type = variables[1].GetText()
		} else if len(variables) == 1 {
			result.Type = variables[0].GetText()
		}
	} else if len(variables) == 1 {
		result.Alias = variables[0].GetText()
	}
	properties, err := parsePropertyContext(context.PropertyMap())
	if err != nil {
		return edgePattern{}, err
	}
	result.Properties = properties
	return result, nil
}

func parsePropertyContext(context cypher.IPropertyMapContext) (map[string]interface{}, error) {
	properties := map[string]interface{}{}
	if context == nil {
		return properties, nil
	}
	for _, entry := range context.AllPropertyEntry() {
		keyContext := entry.PropertyKey()
		key := ""
		if keyContext.Variable() != nil {
			key = keyContext.Variable().GetText()
		} else if keyContext.STRING() != nil {
			key = unquoteCypherString(keyContext.STRING().GetText())
		}
		if key == "" {
			return nil, fmt.Errorf("property key cannot be empty")
		}
		properties[key] = parseLiteralContext(entry.Literal())
	}
	return properties, nil
}

func parseLiteralContext(context cypher.ILiteralContext) interface{} {
	switch {
	case context.STRING() != nil:
		return unquoteCypherString(context.STRING().GetText())
	case context.NUMBER() != nil:
		text := context.NUMBER().GetText()
		if integer, err := strconv.ParseInt(text, 10, 64); err == nil {
			return integer
		}
		number, _ := strconv.ParseFloat(text, 64)
		return number
	case context.TRUE() != nil:
		return true
	case context.FALSE() != nil:
		return false
	default:
		return nil
	}
}

func unquoteCypherString(value string) string {
	if len(value) < 2 {
		return value
	}
	value = value[1 : len(value)-1]
	return strings.NewReplacer(`\'`, `'`, `\"`, `"`, `\\`, `\`).Replace(value)
}

func compareQueryValues(actual, expected interface{}, operator string) bool {
	if operator == "=" || operator == "!=" || operator == "<>" {
		equal := valuesEqual(actual, expected)
		if operator == "!=" || operator == "<>" {
			return !equal
		}
		return equal
	}

	if actualNumber, ok := numericValue(actual); ok {
		expectedNumber, expectedOK := numericValue(expected)
		if !expectedOK {
			return false
		}
		switch operator {
		case "<":
			return actualNumber < expectedNumber
		case "<=":
			return actualNumber <= expectedNumber
		case ">":
			return actualNumber > expectedNumber
		case ">=":
			return actualNumber >= expectedNumber
		}
	}
	actualString, actualOK := actual.(string)
	expectedString, expectedOK := expected.(string)
	if actualOK && expectedOK {
		switch operator {
		case "<":
			return actualString < expectedString
		case "<=":
			return actualString <= expectedString
		case ">":
			return actualString > expectedString
		case ">=":
			return actualString >= expectedString
		}
	}
	return false
}

func valuesEqual(actual, expected interface{}) bool {
	actualNumber, actualIsNumber := numericValue(actual)
	expectedNumber, expectedIsNumber := numericValue(expected)
	if actualIsNumber || expectedIsNumber {
		return actualIsNumber && expectedIsNumber && actualNumber == expectedNumber
	}
	return reflect.DeepEqual(actual, expected)
}

func numericValue(value interface{}) (float64, bool) {
	switch number := value.(type) {
	case int:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case float32:
		return float64(number), true
	case float64:
		return number, true
	default:
		return 0, false
	}
}
