// Package health exposes liveness and readiness for the control plane.
package health

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
)

// Check reports whether a dependency is usable. A nil error means ready.
type Check func(context.Context) error

// Registry holds the named readiness checks of a process.
type Registry struct {
	mu     sync.RWMutex
	checks map[string]Check
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{checks: make(map[string]Check)}
}

// Add registers or replaces a named check.
func (r *Registry) Add(name string, c Check) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks[name] = c
}

type result struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Handler serves /healthz (always 200 while the process runs) and /readyz
// (200 only when every check passes, 503 otherwise).
func (r *Registry) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /readyz", r.serveReady)
	return mux
}

func (r *Registry) serveReady(w http.ResponseWriter, req *http.Request) {
	r.mu.RLock()
	names := make([]string, 0, len(r.checks))
	checks := make(map[string]Check, len(r.checks))
	for name, c := range r.checks {
		names = append(names, name)
		checks[name] = c
	}
	r.mu.RUnlock()
	sort.Strings(names)

	results := make([]result, 0, len(names))
	ready := true
	for _, name := range names {
		err := checks[name](req.Context())
		results = append(results, result{Name: name, OK: err == nil, Detail: errText(err)})
		if err != nil {
			ready = false
		}
	}

	w.Header().Set("Content-Type", "application/json")
	if !ready {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ready": ready, "checks": results})
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
