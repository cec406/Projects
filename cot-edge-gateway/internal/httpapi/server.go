// Package httpapi serves the REST diagnostics API and embedded dashboard.
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/forwarder"
	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
	"github.com/cec406/Projects/cot-edge-gateway/internal/web"
)

type Server struct {
	store       *store.Store
	forwarder   *forwarder.Forwarder
	processor   *gateway.Processor
	startedAt   time.Time
	indexHTML   []byte
	allowedHost string
}

func New(s *store.Store, f *forwarder.Forwarder, p *gateway.Processor) (*Server, error) {
	indexHTML, err := web.Static.ReadFile("static/index.html")
	if err != nil {
		return nil, err
	}
	return &Server{store: s, forwarder: f, processor: p, startedAt: time.Now().UTC(), indexHTML: indexHTML}, nil
}

// SetAllowedHost must be called before serving, with the exact configured
// authority (including the actual port). It prevents DNS rebinding via Host.
func (s *Server) SetAllowedHost(host string) { s.allowedHost = host }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /v1/metrics", s.handleMetrics)
	mux.HandleFunc("GET /v1/events", s.handleListEvents)
	mux.HandleFunc("GET /v1/events/{id}", s.handleGetEvent)
	mux.HandleFunc("GET /v1/export", s.handleExport)
	mux.HandleFunc("POST /v1/queue/drain", s.handleDrain)
	return securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.allowedHost == "" || !strings.EqualFold(r.Host, s.allowedHost) {
			http.Error(w, "invalid Host", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.indexHTML)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "alive", "synthetic": true, "time": time.Now().UTC(), "uptime": time.Since(s.startedAt).Round(time.Millisecond).String()})
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	q := s.store.Stats()
	u := s.forwarder.Stats()
	status := readinessStatus(q, u, s.processor.Stats())
	ready := status == "ready" || status == "degraded_upstream"
	code := http.StatusOK
	if !ready {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{"ready": ready, "status": status, "synthetic": true, "queue_pending": q.Pending, "queue_capacity": q.PendingCapacity, "upstream_state": u.State})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	q := s.store.Stats()
	u := s.forwarder.Stats()
	i := s.processor.Stats()
	status := readinessStatus(q, u, i)
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "synthetic": true, "time": time.Now().UTC(), "uptime": time.Since(s.startedAt).Round(time.Millisecond).String(), "queue": q, "upstream": u, "ingest": i})
}

func readinessStatus(q store.Stats, u forwarder.Stats, i gateway.IngestStats) string {
	if !q.Durable {
		return "storage_failure"
	}
	if i.TerminalError != "" {
		return "server_failure"
	}
	if q.Pending >= q.PendingCapacity {
		return "queue_full"
	}
	if u.Enabled && u.ConsecutiveFailures > 0 {
		return "degraded_upstream"
	}
	return "ready"
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 10000 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 10000")
			return
		}
		limit = v
	}
	state := q.Get("state")
	if state != "" && state != "pending" && state != "delivered" {
		writeError(w, http.StatusBadRequest, "state must be pending or delivered")
		return
	}
	events := s.store.List(store.ListOptions{Limit: limit, State: state, UID: q.Get("uid")})
	writeJSON(w, http.StatusOK, map[string]any{"synthetic": true, "count": len(events), "events": events})
}

func (s *Server) handleGetEvent(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "event id is required")
		return
	}
	event, err := s.store.Get(id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"synthetic": true, "event": event})
}

func (s *Server) handleExport(w http.ResponseWriter, _ *http.Request) {
	events := s.store.Export()
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"cot-events-synthetic.jsonl\"")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	for _, e := range events {
		_ = enc.Encode(e)
	}
}

func (s *Server) handleDrain(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Cot-Edge-Request") != "drain" {
		writeError(w, http.StatusForbidden, "X-Cot-Edge-Request: drain required")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "http://"+s.allowedHost) {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}
	s.forwarder.Drain()
	writeJSON(w, http.StatusAccepted, map[string]any{"requested": true, "synthetic": true, "queue": s.store.Stats(), "upstream": s.forwarder.Stats()})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
