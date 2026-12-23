package cq

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/cockroachdb/pebble"
)

const (
	temporalIndexVersionKey = "meta:temporal-index-v1"
	temporalIndexVersion    = "1"
	temporalDayMillis       = int64(24 * 60 * 60 * 1000)
	maxTemporalIndexDays    = int64(36600)
)

type temporalChange struct {
	edge  Edge
	delta int64
}

type temporalEdgeInterval struct {
	startMillis int64
	endMillis   int64
	firstDay    int64
	endDay      int64
}

type temporalSummaryKey struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Type     string `json:"type"`
	Security string `json:"security"`
}

type temporalSummary struct {
	StartCount  int64 `json:"start_count"`
	ActiveCount int64 `json:"active_count"`
}

type temporalSummaryDelta struct {
	key    temporalSummaryKey
	start  int64
	active int64
}

type temporalQueryRange struct {
	startMillis int64
	endMillis   int64
	overlap     bool
}

type temporalAggregateSpec struct {
	startDay int64
	endDay   int64
	active   bool
}

func edgeTemporalInterval(edge *Edge) (temporalEdgeInterval, bool, error) {
	rawStart, hasStart := edge.Properties["start_time"]
	rawEnd, hasEnd := edge.Properties["end_time"]
	if !hasStart && !hasEnd {
		return temporalEdgeInterval{}, false, nil
	}
	if !hasStart || !hasEnd {
		return temporalEdgeInterval{}, false, fmt.Errorf("edge %q must provide both start_time and end_time", edge.ID)
	}
	start, ok := exactInt64(rawStart)
	if !ok {
		return temporalEdgeInterval{}, false, fmt.Errorf("edge %q start_time must be an integer Unix timestamp in milliseconds", edge.ID)
	}
	end, ok := exactInt64(rawEnd)
	if !ok {
		return temporalEdgeInterval{}, false, fmt.Errorf("edge %q end_time must be an integer Unix timestamp in milliseconds", edge.ID)
	}
	if end < start {
		return temporalEdgeInterval{}, false, fmt.Errorf("edge %q end_time must not be before start_time", edge.ID)
	}
	if !supportedTemporalTimestamp(start) || !supportedTemporalTimestamp(end) {
		return temporalEdgeInterval{}, false, fmt.Errorf("edge %q timestamp is outside the supported range", edge.ID)
	}

	firstDay := utcDayStart(start)
	lastTimestamp := start
	if end > start {
		lastTimestamp = end - 1
	}
	lastDay := utcDayStart(lastTimestamp)
	dayCount := lastDay/temporalDayMillis - firstDay/temporalDayMillis + 1
	if dayCount < 1 || dayCount > maxTemporalIndexDays || lastDay > math.MaxInt64-temporalDayMillis {
		return temporalEdgeInterval{}, false, fmt.Errorf("edge %q interval spans more than %d UTC days", edge.ID, maxTemporalIndexDays)
	}
	return temporalEdgeInterval{
		startMillis: start,
		endMillis:   end,
		firstDay:    firstDay,
		endDay:      lastDay + temporalDayMillis,
	}, true, nil
}

func exactInt64(value any) (int64, bool) {
	number, ok := numericValue(value)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
		return 0, false
	}
	if number < math.MinInt64 || number >= float64(math.MaxInt64) {
		return 0, false
	}
	result := int64(number)
	return result, float64(result) == number
}

func utcDayStart(timestamp int64) int64 {
	day := timestamp / temporalDayMillis
	if timestamp < 0 && timestamp%temporalDayMillis != 0 {
		day--
	}
	return day * temporalDayMillis
}

func supportedTemporalTimestamp(timestamp int64) bool {
	return timestamp >= math.MinInt64+temporalDayMillis &&
		timestamp <= math.MaxInt64-temporalDayMillis
}

func temporalDayRange(startMillis, endMillis int64) (int64, int64, bool) {
	if endMillis <= startMillis ||
		!supportedTemporalTimestamp(startMillis) ||
		!supportedTemporalTimestamp(endMillis) {
		return 0, 0, false
	}
	firstDay := utcDayStart(startMillis)
	lastDay := utcDayStart(endMillis - 1)
	if lastDay > math.MaxInt64-temporalDayMillis {
		return 0, 0, false
	}
	endDay := lastDay + temporalDayMillis
	dayCount := endDay/temporalDayMillis - firstDay/temporalDayMillis
	if dayCount <= 0 || dayCount > maxTemporalIndexDays {
		return 0, 0, false
	}
	return firstDay, endDay, true
}

func extractTemporalQueryRange(expression *conditionExpression, alias string) (temporalQueryRange, bool) {
	conditions := make([]queryCondition, 0, 2)
	if !flattenAndConditions(expression, &conditions) || len(conditions) != 2 {
		return temporalQueryRange{}, false
	}
	var lower, upper *int64
	var overlapLower, overlapUpper *int64
	for _, condition := range conditions {
		if condition.Alias != alias {
			return temporalQueryRange{}, false
		}
		value, ok := exactInt64(condition.Value)
		if !ok {
			return temporalQueryRange{}, false
		}
		switch {
		case condition.Property == "start_time" && condition.Operator == ">=":
			lower = &value
		case condition.Property == "start_time" && condition.Operator == "<":
			upper = &value
			overlapUpper = &value
		case condition.Property == "end_time" && condition.Operator == ">":
			overlapLower = &value
		default:
			return temporalQueryRange{}, false
		}
	}
	if lower != nil && upper != nil && *upper > *lower {
		return temporalQueryRange{startMillis: *lower, endMillis: *upper}, true
	}
	if overlapLower != nil && overlapUpper != nil && *overlapUpper > *overlapLower {
		return temporalQueryRange{startMillis: *overlapLower, endMillis: *overlapUpper, overlap: true}, true
	}
	return temporalQueryRange{}, false
}

func flattenAndConditions(expression *conditionExpression, conditions *[]queryCondition) bool {
	if expression == nil {
		return false
	}
	if expression.Condition != nil {
		*conditions = append(*conditions, *expression.Condition)
		return true
	}
	if expression.Operator != "AND" {
		return false
	}
	return flattenAndConditions(expression.Left, conditions) &&
		flattenAndConditions(expression.Right, conditions)
}

func temporalAggregateSpecForQuery(query parsedQuery) (temporalAggregateSpec, bool) {
	if len(query.Nodes) != 2 || len(query.Relationships) != 1 || len(query.Aggregates) == 0 {
		return temporalAggregateSpec{}, false
	}
	relation := query.Relationships[0]
	if len(relation.Properties) != 0 {
		return temporalAggregateSpec{}, false
	}
	timeRange, ok := extractTemporalQueryRange(query.Condition, relation.Alias)
	if !ok || timeRange.startMillis%temporalDayMillis != 0 ||
		timeRange.endMillis%temporalDayMillis != 0 {
		return temporalAggregateSpec{}, false
	}
	dayCount := timeRange.endMillis/temporalDayMillis - timeRange.startMillis/temporalDayMillis
	if dayCount <= 0 || dayCount > maxTemporalIndexDays {
		return temporalAggregateSpec{}, false
	}
	startDay, endDay, ok := temporalDayRange(timeRange.startMillis, timeRange.endMillis)
	if !ok || startDay != timeRange.startMillis || endDay != timeRange.endMillis {
		return temporalAggregateSpec{}, false
	}
	if timeRange.overlap && dayCount != 1 {
		return temporalAggregateSpec{}, false
	}
	groupVariables := make(map[string]bool, len(query.Nodes))
	pathAliases := make(map[string]bool, len(query.Nodes)+len(query.Relationships))
	for _, node := range query.Nodes {
		if pathAliases[node.Alias] {
			return temporalAggregateSpec{}, false
		}
		pathAliases[node.Alias] = true
		groupVariables[node.Alias] = true
	}
	for _, pathRelation := range query.Relationships {
		if pathAliases[pathRelation.Alias] {
			return temporalAggregateSpec{}, false
		}
		pathAliases[pathRelation.Alias] = true
	}
	for _, variable := range query.GroupBy {
		if !groupVariables[variable] {
			return temporalAggregateSpec{}, false
		}
	}
	for _, aggregate := range query.Aggregates {
		if pathAliases[aggregate.Alias] {
			return temporalAggregateSpec{}, false
		}
	}
	return temporalAggregateSpec{
		startDay: startDay,
		endDay:   endDay,
		active:   timeRange.overlap,
	}, true
}

func sortableTemporalDay(dayStart int64) string {
	day := dayStart / temporalDayMillis
	return fmt.Sprintf("%020d", uint64(day)^(uint64(1)<<63))
}

func temporalEventPrefix(dayStart int64) []byte {
	return []byte("temporal:event:" + sortableTemporalDay(dayStart) + ":")
}

func temporalSummaryPrefix(dayStart int64) []byte {
	return []byte("temporal:summary:" + sortableTemporalDay(dayStart) + ":")
}

func temporalDayTotalKey(dayStart int64) []byte {
	return []byte("temporal:total:" + sortableTemporalDay(dayStart))
}

func temporalEventKey(dayStart int64, edgeID string) []byte {
	return []byte(string(temporalEventPrefix(dayStart)) + base64.RawURLEncoding.EncodeToString([]byte(edgeID)))
}

func temporalSummaryStorageKey(dayStart int64, key temporalSummaryKey) ([]byte, error) {
	data, err := json.Marshal(key)
	if err != nil {
		return nil, err
	}
	return []byte(string(temporalSummaryPrefix(dayStart)) + base64.RawURLEncoding.EncodeToString(data)), nil
}

func (s *Store) applyTemporalChanges(batch *pebble.Batch, changes []temporalChange) error {
	deltas := make(map[string]temporalSummaryDelta)
	totalDeltas := make(map[int64]int64)
	for _, change := range changes {
		interval, indexed, err := edgeTemporalInterval(&change.edge)
		if err != nil {
			return err
		}
		if !indexed {
			continue
		}
		key := temporalSummaryKey{
			From:     change.edge.From,
			To:       change.edge.To,
			Type:     change.edge.Type,
			Security: change.edge.Security,
		}
		for day := interval.firstDay; day < interval.endDay; day += temporalDayMillis {
			eventKey := temporalEventKey(day, change.edge.ID)
			if change.delta < 0 {
				if err := batch.Delete(eventKey, nil); err != nil {
					return err
				}
			} else {
				if err := batch.Set(eventKey, []byte(change.edge.ID), nil); err != nil {
					return err
				}
			}
			storageKey, err := temporalSummaryStorageKey(day, key)
			if err != nil {
				return err
			}
			deltaKey := string(storageKey)
			summaryDelta := deltas[deltaKey]
			summaryDelta.key = key
			summaryDelta.active += change.delta
			if day == utcDayStart(interval.startMillis) {
				summaryDelta.start += change.delta
			}
			deltas[deltaKey] = summaryDelta
			totalDeltas[day] += change.delta
		}
	}

	for storageKey, delta := range deltas {
		summary, err := s.readTemporalSummary([]byte(storageKey))
		if err != nil {
			return err
		}
		summary.StartCount += delta.start
		summary.ActiveCount += delta.active
		if summary.StartCount < 0 || summary.ActiveCount < 0 {
			return fmt.Errorf("temporal summary count became negative for edge type %q", delta.key.Type)
		}
		if summary.StartCount == 0 && summary.ActiveCount == 0 {
			if err := batch.Delete([]byte(storageKey), nil); err != nil {
				return err
			}
			continue
		}
		data, err := json.Marshal(summary)
		if err != nil {
			return err
		}
		if err := batch.Set([]byte(storageKey), data, nil); err != nil {
			return err
		}
	}

	for day, delta := range totalDeltas {
		total, err := s.readTemporalDayTotal(day)
		if err != nil {
			return err
		}
		total += delta
		if total < 0 {
			return fmt.Errorf("temporal event count became negative for day %d", day)
		}
		key := temporalDayTotalKey(day)
		if total == 0 {
			if err := batch.Delete(key, nil); err != nil {
				return err
			}
			continue
		}
		if err := batch.Set(key, []byte(strconv.FormatInt(total, 10)), nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) readTemporalSummary(key []byte) (temporalSummary, error) {
	data, closer, err := s.db.Get(key)
	if errors.Is(err, pebble.ErrNotFound) {
		return temporalSummary{}, nil
	}
	if err != nil {
		return temporalSummary{}, err
	}
	value := append([]byte(nil), data...)
	if err := closer.Close(); err != nil {
		return temporalSummary{}, err
	}
	var summary temporalSummary
	if err := json.Unmarshal(value, &summary); err != nil {
		return temporalSummary{}, err
	}
	return summary, nil
}

func (s *Store) readTemporalDayTotal(dayStart int64) (int64, error) {
	value, closer, err := s.db.Get(temporalDayTotalKey(dayStart))
	if errors.Is(err, pebble.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	raw := string(append([]byte(nil), value...))
	if err := closer.Close(); err != nil {
		return 0, err
	}
	total, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("read temporal day count: %w", err)
	}
	return total, nil
}

func (s *Store) ensureTemporalIndexes() (resultErr error) {
	version, closer, err := s.db.Get([]byte(temporalIndexVersionKey))
	if err == nil {
		currentVersion := string(append([]byte(nil), version...))
		closeErr := closer.Close()
		if closeErr != nil {
			return closeErr
		}
		if currentVersion == temporalIndexVersion {
			return nil
		}
	} else if err != pebble.ErrNotFound {
		return err
	}
	if err := s.clearTemporalIndexes(); err != nil {
		return err
	}

	batch := s.db.NewBatch()
	defer func() {
		resultErr = errors.Join(resultErr, batch.Close())
	}()
	changes := make([]temporalChange, 0, 512)
	flush := func() error {
		if len(changes) == 0 {
			return nil
		}
		if err := s.applyTemporalChanges(batch, changes); err != nil {
			return err
		}
		if err := batch.Commit(pebble.Sync); err != nil {
			return err
		}
		if err := batch.Close(); err != nil {
			return err
		}
		batch = s.db.NewBatch()
		changes = changes[:0]
		return nil
	}
	if err := s.forEachEdge(func(edge *Edge) error {
		if _, indexed, err := edgeTemporalInterval(edge); err != nil {
			return err
		} else if indexed {
			changes = append(changes, temporalChange{edge: *edge, delta: 1})
			if len(changes) == cap(changes) {
				return flush()
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if err := batch.Set([]byte(temporalIndexVersionKey), []byte(temporalIndexVersion), nil); err != nil {
		return err
	}
	return batch.Commit(pebble.Sync)
}

func (s *Store) clearTemporalIndexes() (resultErr error) {
	prefix := []byte("temporal:")
	iter, err := s.db.NewIter(nil)
	if err != nil {
		return err
	}
	batch := s.db.NewBatch()
	defer func() {
		resultErr = errors.Join(resultErr, iter.Close())
		resultErr = errors.Join(resultErr, batch.Close())
	}()
	deleted := 0
	for valid := iter.SeekGE(prefix); valid && strings.HasPrefix(string(iter.Key()), string(prefix)); valid = iter.Next() {
		if err := batch.Delete(append([]byte(nil), iter.Key()...), nil); err != nil {
			return err
		}
		deleted++
		if deleted == 512 {
			if err := batch.Commit(pebble.Sync); err != nil {
				return err
			}
			if err := batch.Close(); err != nil {
				return err
			}
			batch = s.db.NewBatch()
			deleted = 0
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if deleted > 0 {
		return batch.Commit(pebble.Sync)
	}
	return nil
}

func (s *Store) forEachTemporalSummary(startDay, endDay int64, fn func(temporalSummaryKey, temporalSummary) error) error {
	for day := startDay; day < endDay; day += temporalDayMillis {
		prefix := temporalSummaryPrefix(day)
		upperBound := prefixUpperBound(prefix)
		iter, err := s.db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upperBound})
		if err != nil {
			return err
		}
		for valid := iter.First(); valid; valid = iter.Next() {
			encoded := strings.TrimPrefix(string(iter.Key()), string(prefix))
			keyData, err := base64.RawURLEncoding.DecodeString(encoded)
			if err != nil {
				return errors.Join(fmt.Errorf("decode temporal summary key: %w", err), iter.Close())
			}
			var key temporalSummaryKey
			if err := json.Unmarshal(keyData, &key); err != nil {
				return errors.Join(fmt.Errorf("decode temporal summary dimensions: %w", err), iter.Close())
			}
			var summary temporalSummary
			if err := json.Unmarshal(iter.Value(), &summary); err != nil {
				return errors.Join(fmt.Errorf("decode temporal summary: %w", err), iter.Close())
			}
			if err := fn(key, summary); err != nil {
				return errors.Join(err, iter.Close())
			}
		}
		iterErr := iter.Error()
		closeErr := iter.Close()
		if iterErr != nil {
			return iterErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func (s *Store) temporalCandidateEstimate(startDay, endDay int64) (uint64, error) {
	var total uint64
	for day := startDay; day < endDay; day += temporalDayMillis {
		count, err := s.readTemporalDayTotal(day)
		if err != nil {
			return 0, err
		}
		if count > 0 {
			total += uint64(count)
		}
	}
	return total, nil
}

func (s *Store) forEachTemporalEdge(startDay, endDay int64, fn func(*Edge) error) error {
	seen := make(map[string]bool)
	for day := startDay; day < endDay; day += temporalDayMillis {
		prefix := temporalEventPrefix(day)
		upperBound := prefixUpperBound(prefix)
		iter, err := s.db.NewIter(&pebble.IterOptions{LowerBound: prefix, UpperBound: upperBound})
		if err != nil {
			return err
		}
		for valid := iter.First(); valid; valid = iter.Next() {
			edgeID := string(iter.Value())
			if seen[edgeID] {
				continue
			}
			seen[edgeID] = true
			edge, exists := s.getEdge(edgeID)
			if !exists {
				continue
			}
			if err := fn(edge); err != nil {
				return errors.Join(err, iter.Close())
			}
		}
		iterErr := iter.Error()
		closeErr := iter.Close()
		if iterErr != nil {
			return iterErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func prefixUpperBound(prefix []byte) []byte {
	upperBound := append([]byte(nil), prefix...)
	for i := len(upperBound) - 1; i >= 0; i-- {
		if upperBound[i] < 0xff {
			upperBound[i]++
			return upperBound[:i+1]
		}
	}
	return nil
}
