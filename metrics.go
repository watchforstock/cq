package cq

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type storeMetrics struct {
	registry          *prometheus.Registry
	indexOperations   prometheus.Counter
	indexErrors       prometheus.Counter
	indexDuration     prometheus.Histogram
	queryOperations   prometheus.Counter
	queryErrors       prometheus.Counter
	queryDuration     prometheus.Histogram
	queryNodesScanned prometheus.Counter
	queryEdgesScanned prometheus.Counter
	queryRowsReturned prometheus.Histogram
}

func newStoreMetrics() *storeMetrics {
	metrics := &storeMetrics{
		registry: prometheus.NewRegistry(),
		indexOperations: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cq_index_operations_total",
			Help: "Total number of node and edge indexing operations.",
		}),
		indexErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cq_index_errors_total",
			Help: "Total number of failed node and edge indexing operations.",
		}),
		indexDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "cq_index_duration_seconds",
			Help:    "Time spent indexing nodes and edges.",
			Buckets: prometheus.DefBuckets,
		}),
		queryOperations: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cq_query_operations_total",
			Help: "Total number of graph query operations.",
		}),
		queryErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cq_query_errors_total",
			Help: "Total number of failed graph query operations.",
		}),
		queryDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "cq_query_duration_seconds",
			Help:    "Time spent executing graph queries.",
			Buckets: prometheus.DefBuckets,
		}),
		queryNodesScanned: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cq_query_nodes_scanned_total",
			Help: "Total number of nodes examined by graph queries.",
		}),
		queryEdgesScanned: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "cq_query_edges_scanned_total",
			Help: "Total number of edges examined by graph queries.",
		}),
		queryRowsReturned: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "cq_query_rows_returned",
			Help:    "Number of rows returned per graph query.",
			Buckets: []float64{0, 1, 5, 10, 50, 100, 500, 1000, 5000},
		}),
	}
	metrics.registry.MustRegister(
		metrics.indexOperations,
		metrics.indexErrors,
		metrics.indexDuration,
		metrics.queryOperations,
		metrics.queryErrors,
		metrics.queryDuration,
		metrics.queryNodesScanned,
		metrics.queryEdgesScanned,
		metrics.queryRowsReturned,
	)
	return metrics
}

func (m *storeMetrics) handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
