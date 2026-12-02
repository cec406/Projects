// Package server exposes Field Journal over a same-origin HTTP API and UI.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cec406/Projects/field-journal/internal/journal"
)

const maxRequestBody = 64 * 1024

//go:embed web/index.html web/app.js web/style.css
var webFiles embed.FS

// Handler serves the API and embedded browser dashboard.
type Handler struct {
	store *journal.Store
}

func NewHandler(store *journal.Store) http.Handler {
	return &Handler{store: store}
}

// NewHTTPServer applies conservative timeouts suitable for a local service.
func NewHTTPServer(address string, store *journal.Store) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           NewHandler(store),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setCommonHeaders(w)
	switch {
	case r.URL.Path == "/healthz":
		h.requireMethod(w, r, http.MethodGet, h.health)
	case r.URL.Path == "/api/v1/entries":
		switch r.Method {
		case http.MethodGet:
			h.list(w, r)
		case http.MethodPost:
			h.create(w, r)
		default:
			h.methodNotAllowed(w, http.MethodGet, http.MethodPost)
		}
	case strings.HasPrefix(r.URL.Path, "/api/v1/entries/"):
		h.entryRoute(w, r)
	case r.URL.Path == "/":
		h.asset(w, r, "web/index.html", "text/html; charset=utf-8")
	case r.URL.Path == "/app.js":
		h.asset(w, r, "web/app.js", "text/javascript; charset=utf-8")
	case r.URL.Path == "/style.css":
		h.asset(w, r, "web/style.css", "text/css; charset=utf-8")
	case r.URL.Path == "/favicon.ico":
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
	}
}

func setCommonHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
}

func (h *Handler) requireMethod(w http.ResponseWriter, r *http.Request, method string, next http.HandlerFunc) {
	if r.Method != method {
		h.methodNotAllowed(w, method)
		return
	}
	next(w, r)
}

func (h *Handler) methodNotAllowed(w http.ResponseWriter, methods ...string) {
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
}

func (h *Handler) asset(w http.ResponseWriter, r *http.Request, name, contentType string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.methodNotAllowed(w, http.MethodGet, http.MethodHead)
		return
	}
	contents, err := webFiles.ReadFile(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "asset_error", "embedded asset unavailable")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(contents)
	}
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	stats, err := h.store.Stats()
	if err != nil {
		h.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "time": time.Now().UTC(), "journal": stats,
	})
}

type createRequest struct {
	ClientEventID string `json:"client_event_id"`
	Timestamp     string `json:"timestamp"`
	Site          string `json:"site"`
	Author        string `json:"author"`
	Category      string `json:"category"`
	Summary       string `json:"summary"`
	Details       string `json:"details"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var request createRequest
	if err := decodeRequest(w, r, &request); err != nil {
		writeDecodeError(w, err)
		return
	}
	timestamp, err := parseTimestamp(request.Timestamp)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	entry, created, err := h.store.Create(journal.CreateInput{
		ClientEventID: request.ClientEventID, Timestamp: timestamp,
		Site: request.Site, Author: request.Author, Category: request.Category,
		Summary: request.Summary, Details: request.Details,
	})
	if err != nil {
		h.storeError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"entry": entry, "created": created})
}

func (h *Handler) entryRoute(w http.ResponseWriter, r *http.Request) {
	remainder := strings.TrimPrefix(r.URL.Path, "/api/v1/entries/")
	if remainder == "" {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if strings.HasSuffix(remainder, "/resolve") {
		id := strings.TrimSuffix(remainder, "/resolve")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, http.StatusNotFound, "not_found", "resource not found")
			return
		}
		h.requireMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
			h.resolve(w, r, id)
		})
		return
	}
	if strings.Contains(remainder, "/") {
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	h.requireMethod(w, r, http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		entry, err := h.store.Get(remainder)
		if err != nil {
			h.storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entry": entry})
	})
}

func (h *Handler) resolve(w http.ResponseWriter, r *http.Request, id string) {
	var request struct {
		ResolvedAt string `json:"resolved_at"`
	}
	if err := decodeRequest(w, r, &request); err != nil {
		writeDecodeError(w, err)
		return
	}
	var resolvedAt time.Time
	if request.ResolvedAt != "" {
		var err error
		resolvedAt, err = time.Parse(time.RFC3339, request.ResolvedAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", "resolved_at must be an RFC 3339 timestamp")
			return
		}
	}
	entry, err := h.store.Resolve(id, resolvedAt)
	if err != nil {
		h.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": entry})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	opts := journal.ListOptions{
		Query: query.Get("q"), Site: query.Get("site"), Author: query.Get("author"),
		Category: strings.ToLower(strings.TrimSpace(query.Get("category"))),
		Status:   strings.ToLower(strings.TrimSpace(query.Get("status"))),
	}
	if opts.Category != "" && !oneOf(opts.Category, journal.CategoryNote, journal.CategoryIssue, journal.CategoryMaintenance, journal.CategoryHandoff) {
		writeError(w, http.StatusBadRequest, "validation_error", "category must be one of note, issue, maintenance, handoff")
		return
	}
	if opts.Status != "" && !oneOf(opts.Status, journal.StatusOpen, journal.StatusResolved) {
		writeError(w, http.StatusBadRequest, "validation_error", "status must be open or resolved")
		return
	}
	var err error
	if opts.Limit, err = parseNonNegative(query.Get("limit"), "limit", 500); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if opts.Offset, err = parseNonNegative(query.Get("offset"), "offset", 1000000); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if opts.Since, err = parseOptionalTime(query.Get("since"), "since"); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if opts.Until, err = parseOptionalTime(query.Get("until"), "until"); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if opts.Since != nil && opts.Until != nil && opts.Since.After(*opts.Until) {
		writeError(w, http.StatusBadRequest, "validation_error", "since must not be after until")
		return
	}
	result, err := h.store.List(opts)
	if err != nil {
		h.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseNonNegative(raw, name string, max int) (int, error) {
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 || value > max {
		return 0, fmt.Errorf("%s must be an integer between 0 and %d", name, max)
	}
	return value, nil
}

func parseOptionalTime(raw, name string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC 3339 timestamp", name)
	}
	value = value.UTC()
	return &value, nil
}

func parseTimestamp(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, errors.New("timestamp is required and must be an RFC 3339 timestamp")
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, errors.New("timestamp must be an RFC 3339 timestamp")
	}
	return value, nil
}

func decodeRequest(w http.ResponseWriter, r *http.Request, destination any) error {
	contentType := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/json" {
		return errUnsupportedMediaType
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

var errUnsupportedMediaType = errors.New("Content-Type must be application/json")

func writeDecodeError(w http.ResponseWriter, err error) {
	var maxBytesError *http.MaxBytesError
	switch {
	case errors.Is(err, errUnsupportedMediaType):
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", errUnsupportedMediaType.Error())
	case errors.As(err, &maxBytesError):
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds 64 KiB")
	case errors.Is(err, io.EOF):
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain one JSON object")
	default:
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request: "+err.Error())
	}
}

func (h *Handler) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, journal.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "entry not found")
	case errors.Is(err, journal.ErrConflict):
		writeError(w, http.StatusConflict, "id_conflict", "client_event_id already exists with a different payload")
	case errors.Is(err, journal.ErrStoreClosed), errors.Is(err, journal.ErrStoreUnavailable):
		writeError(w, http.StatusServiceUnavailable, "storage_unavailable", "journal storage is unavailable")
	default:
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(value)
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}
