package cq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPageLimit = 100
	maxPageLimit     = 1000
	queryTimeout     = 30 * time.Second
)

type queryRequest struct {
	Cypher  string `json:"cypher"`
	Query   string `json:"query"`
	Explain bool   `json:"explain"`
}

type edgeBatchRequest struct {
	Edges []Edge `json:"edges"`
}

type nodePageResponse struct {
	Nodes      []Node `json:"nodes"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type edgePageResponse struct {
	Edges      []Edge `json:"edges"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type API struct {
	store  *Store
	tokens map[string][]string
}

func NewAPI(store *Store) *API {
	return NewAPIWithTokens(store, nil)
}

func NewAPIWithTokens(store *Store, tokens map[string][]string) *API {
	copiedTokens := make(map[string][]string, len(tokens))
	for token, labels := range tokens {
		copiedTokens[token] = append([]string(nil), labels...)
	}
	return &API{store: store, tokens: copiedTokens}
}

func (api *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", api.health)
	mux.HandleFunc("/v1/nodes", api.nodes)
	mux.HandleFunc("/v1/nodes/", api.node)
	mux.HandleFunc("/v1/edges", api.edges)
	mux.HandleFunc("/v1/edges/batch", api.edgeBatch)
	mux.HandleFunc("/v1/edges/", api.edge)
	mux.HandleFunc("/v1/ontology", api.ontology)
	mux.HandleFunc("/v1/query", api.query)
	mux.Handle("/metrics", api.metrics())
	mux.HandleFunc("/api", api.index)
	mux.Handle("/", frontendHandler())
	return api.authenticate(mux)
}

func (api *API) metrics() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		api.store.metrics.handler().ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target interface{}) bool {
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return false
	}
	return true
}

func (api *API) index(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"name":    "CQ Graph Store",
		"version": "0.1.0",
		"endpoints": []string{
			"GET /health",
			"POST /v1/nodes",
			"GET /v1/nodes",
			"POST /v1/edges",
			"POST /v1/edges/batch",
			"GET /v1/edges",
			"POST /v1/ontology",
			"GET /v1/ontology",
			"POST /v1/query",
			"GET /metrics",
		},
	})
}

func (api *API) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (api *API) nodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit, after, err := pageParameters(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		nodes, nextCursor, err := api.store.ListNodesPage(after, limit)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read nodes"})
			return
		}
		writeJSON(w, http.StatusOK, nodePageResponse{Nodes: nodes, NextCursor: nextCursor})
	case http.MethodPost:
		var node Node
		if !decodeJSON(w, r, &node) {
			return
		}
		if err := api.store.AddNode(node); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, node)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (api *API) node(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/v1/nodes/")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	node, exists := api.store.GetNode(id)
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "node not found"})
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (api *API) edges(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit, after, err := pageParameters(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		edges, nextCursor, err := api.store.ListEdgesPageForAuthorizations(
			after,
			limit,
			authorizationLabels(r.Context()),
		)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read edges"})
			return
		}
		writeJSON(w, http.StatusOK, edgePageResponse{Edges: edges, NextCursor: nextCursor})
	case http.MethodPost:
		var edge Edge
		if !decodeJSON(w, r, &edge) {
			return
		}
		if err := api.store.AddEdge(edge); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, edge)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func pageParameters(r *http.Request) (int, string, error) {
	limit := defaultPageLimit
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return 0, "", fmt.Errorf("limit must be an integer")
		}
		if parsed < 1 || parsed > maxPageLimit {
			return 0, "", fmt.Errorf("limit must be between 1 and %d", maxPageLimit)
		}
		limit = parsed
	}
	return limit, r.URL.Query().Get("after"), nil
}

func (api *API) edgeBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var request edgeBatchRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	if len(request.Edges) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "at least one edge is required"})
		return
	}
	if err := api.store.AddEdges(request.Edges); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int{"created": len(request.Edges)})
}

func (api *API) edge(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/v1/edges/")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	edge, exists := api.store.GetEdge(id)
	if !exists || !EvaluateSecurity(edge.Security, authorizationLabels(r.Context())) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "edge not found"})
		return
	}
	writeJSON(w, http.StatusOK, edge)
}

func (api *API) ontology(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"types":          api.store.ListOntology(),
			"edgeTypes":      api.store.ListEdgeTypes(),
			"edgeProperties": api.store.ListEdgeProperties(),
		})
	case http.MethodPost:
		var ontology OntologyType
		if !decodeJSON(w, r, &ontology) {
			return
		}
		if err := api.store.AddOntologyType(ontology); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, ontology)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (api *API) query(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var request queryRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	cypher := request.Cypher
	if cypher == "" {
		cypher = request.Query
	}
	if cypher == "" {
		cypher = r.URL.Query().Get("q")
	}
	if cypher == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cypher or query is required"})
		return
	}
	if request.Explain || strings.EqualFold(r.URL.Query().Get("explain"), "true") {
		plan, err := api.store.Explain(cypher)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, plan)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	result, err := api.store.QueryContext(ctx, cypher, authorizationLabels(r.Context()))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			status = http.StatusRequestTimeout
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func Run(addr string, store *Store) error {
	if addr == "" {
		addr = os.Getenv("CQ_ADDR")
	}
	if addr == "" {
		addr = ":8080"
	}
	tokens, err := LoadAPITokens(os.Getenv("CQ_API_TOKENS"))
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	return serveHTTP(listener, NewAPIWithTokens(store, tokens).Handler())
}

func serveHTTP(listener net.Listener, handler http.Handler) error {
	log.Printf("CQ is started and ready to receive requests at %s", listener.Addr())
	return http.Serve(listener, handler)
}
