package cq

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type authorizationContextKey struct{}

func LoadAPITokens(raw string) (map[string][]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("CQ_API_TOKENS must contain a JSON object mapping bearer tokens to authorization labels")
	}
	var tokens map[string][]string
	if err := json.Unmarshal([]byte(raw), &tokens); err != nil {
		return nil, fmt.Errorf("parse CQ_API_TOKENS: %w", err)
	}
	if len(tokens) == 0 {
		return nil, fmt.Errorf("CQ_API_TOKENS must configure at least one bearer token")
	}
	for token, labels := range tokens {
		if strings.TrimSpace(token) == "" {
			return nil, fmt.Errorf("CQ_API_TOKENS contains an empty bearer token")
		}
		if strings.TrimSpace(token) != token || strings.ContainsAny(token, "\r\n\t ") {
			return nil, fmt.Errorf("CQ_API_TOKENS bearer tokens cannot contain whitespace")
		}
		normalized := make([]string, 0, len(labels))
		seen := make(map[string]bool, len(labels))
		for _, label := range labels {
			label = strings.TrimSpace(label)
			if label == "" {
				return nil, fmt.Errorf("CQ_API_TOKENS contains an empty authorization label")
			}
			if !seen[label] {
				normalized = append(normalized, label)
				seen[label] = true
			}
		}
		tokens[token] = normalized
	}
	return tokens, nil
}

func authorizationLabels(ctx context.Context) []string {
	labels, _ := ctx.Value(authorizationContextKey{}).([]string)
	return labels
}

func (api *API) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/") && r.URL.Path != "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeUnauthorized(w)
			return
		}
		labels, ok := api.authorizationLabels(token)
		if !ok {
			writeUnauthorized(w)
			return
		}
		ctx := context.WithValue(r.Context(), authorizationContextKey{}, labels)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func bearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

func (api *API) authorizationLabels(token string) ([]string, bool) {
	provided := []byte(token)
	var labels []string
	matched := 0
	for candidate, candidateLabels := range api.tokens {
		if subtle.ConstantTimeCompare(provided, []byte(candidate)) == 1 {
			labels = candidateLabels
			matched = 1
		}
	}
	return append([]string(nil), labels...), matched == 1
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
}
