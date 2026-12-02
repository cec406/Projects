package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cec406/Projects/field-journal/internal/journal"
)

func newTestHandler(t *testing.T) (*journal.Store, http.Handler) {
	t.Helper()
	store, err := journal.Open(t.TempDir() + "/journal.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, NewHandler(store)
}

func apiRequest(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func validCreateBody(id string) string {
	return fmt.Sprintf(`{"client_event_id":%q,"timestamp":"2026-10-14T07:30:00Z","site":"Ridge Relay 4","author":"Caleb Clark","category":"issue","summary":"Backup link intermittent","details":"Three receive-noise bursts."}`, id)
}

func decodeBody[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode response %q: %v", response.Body.String(), err)
	}
	return value
}

func TestHealthAndEmbeddedDashboard(t *testing.T) {
	_, handler := newTestHandler(t)
	response := apiRequest(t, handler, http.MethodGet, "/healthz", "")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("health = %d, headers %v", response.Code, response.Header())
	}
	health := decodeBody[struct {
		Status  string        `json:"status"`
		Journal journal.Stats `json:"journal"`
	}](t, response)
	if health.Status != "ok" || health.Journal.Entries != 0 {
		t.Fatalf("health = %+v", health)
	}

	response = apiRequest(t, handler, http.MethodGet, "/", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "The record stays") || !strings.Contains(response.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("dashboard = %d, body %q", response.Code, response.Body.String())
	}
	for _, path := range []string{"/app.js", "/style.css"} {
		response := apiRequest(t, handler, http.MethodGet, path, "")
		if response.Code != http.StatusOK || response.Body.Len() < 100 {
			t.Errorf("asset %s = %d, %d bytes", path, response.Code, response.Body.Len())
		}
	}
	request := httptest.NewRequest(http.MethodHead, "/", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.Len() != 0 {
		t.Fatalf("HEAD / = %d, %d bytes", response.Code, response.Body.Len())
	}
}

func TestCreateGetResolveAndIdempotentHTTPFlow(t *testing.T) {
	store, handler := newTestHandler(t)
	response := apiRequest(t, handler, http.MethodPost, "/api/v1/entries", validCreateBody("http-001"))
	if response.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", response.Code, response.Body.String())
	}
	created := decodeBody[struct {
		Entry   journal.Entry `json:"entry"`
		Created bool          `json:"created"`
	}](t, response)
	if !created.Created || created.Entry.Status != journal.StatusOpen {
		t.Fatalf("create response = %+v", created)
	}

	response = apiRequest(t, handler, http.MethodPost, "/api/v1/entries", validCreateBody("http-001"))
	if response.Code != http.StatusOK {
		t.Fatalf("retry = %d: %s", response.Code, response.Body.String())
	}
	retry := decodeBody[struct {
		Entry   journal.Entry `json:"entry"`
		Created bool          `json:"created"`
	}](t, response)
	if retry.Created || !retry.Entry.CreatedAt.Equal(created.Entry.CreatedAt) {
		t.Fatalf("retry response = %+v", retry)
	}

	conflict := strings.Replace(validCreateBody("http-001"), "Backup link intermittent", "Changed summary", 1)
	response = apiRequest(t, handler, http.MethodPost, "/api/v1/entries", conflict)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "id_conflict") {
		t.Fatalf("conflict = %d: %s", response.Code, response.Body.String())
	}

	response = apiRequest(t, handler, http.MethodGet, "/api/v1/entries/http-001", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Backup link intermittent") {
		t.Fatalf("get = %d: %s", response.Code, response.Body.String())
	}
	response = apiRequest(t, handler, http.MethodPost, "/api/v1/entries/http-001/resolve", `{"resolved_at":"2026-10-14T08:00:00Z"}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"resolved"`) {
		t.Fatalf("resolve = %d: %s", response.Code, response.Body.String())
	}
	response = apiRequest(t, handler, http.MethodPost, "/api/v1/entries/http-001/resolve", `{}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "2026-10-14T08:00:00Z") {
		t.Fatalf("idempotent resolve = %d: %s", response.Code, response.Body.String())
	}
	stats, err := store.Stats()
	if err != nil || stats.Entries != 1 || stats.Resolved != 1 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
}

func TestListFiltersAndPagination(t *testing.T) {
	_, handler := newTestHandler(t)
	for i, body := range []string{
		validCreateBody("list-001"),
		strings.Replace(validCreateBody("list-002"), `"issue"`, `"handoff"`, 1),
		strings.Replace(validCreateBody("list-003"), `"Ridge Relay 4"`, `"North Depot"`, 1),
	} {
		body = strings.Replace(body, "2026-10-14T07:30:00Z", fmt.Sprintf("2026-10-14T07:%02d:00Z", 30+i), 1)
		if response := apiRequest(t, handler, http.MethodPost, "/api/v1/entries", body); response.Code != http.StatusCreated {
			t.Fatalf("seed create = %d: %s", response.Code, response.Body.String())
		}
	}
	response := apiRequest(t, handler, http.MethodGet, "/api/v1/entries?site=North%20Depot", "")
	result := decodeBody[journal.ListResult](t, response)
	if response.Code != http.StatusOK || result.Total != 1 || result.Entries[0].ClientEventID != "list-003" {
		t.Fatalf("site list = %d, %+v", response.Code, result)
	}
	response = apiRequest(t, handler, http.MethodGet, "/api/v1/entries?category=handoff", "")
	result = decodeBody[journal.ListResult](t, response)
	if result.Total != 1 || result.Entries[0].ClientEventID != "list-002" {
		t.Fatalf("category list = %+v", result)
	}
	response = apiRequest(t, handler, http.MethodGet, "/api/v1/entries?limit=1&offset=1", "")
	result = decodeBody[journal.ListResult](t, response)
	if result.Total != 3 || len(result.Entries) != 1 || result.Entries[0].ClientEventID != "list-002" || result.Limit != 1 || result.Offset != 1 {
		t.Fatalf("pagination = %+v", result)
	}
}

func TestHTTPValidationAndErrors(t *testing.T) {
	_, handler := newTestHandler(t)
	tests := []struct {
		name, method, path, body, contentType string
		wantStatus                            int
		wantCode                              string
	}{
		{"missing content type", http.MethodPost, "/api/v1/entries", validCreateBody("bad"), "", http.StatusUnsupportedMediaType, "unsupported_media_type"},
		{"wrong content type", http.MethodPost, "/api/v1/entries", validCreateBody("bad"), "text/plain", http.StatusUnsupportedMediaType, "unsupported_media_type"},
		{"malformed JSON", http.MethodPost, "/api/v1/entries", "{", "application/json", http.StatusBadRequest, "invalid_json"},
		{"empty JSON", http.MethodPost, "/api/v1/entries", "", "application/json", http.StatusBadRequest, "invalid_json"},
		{"unknown JSON field", http.MethodPost, "/api/v1/entries", `{"unexpected":true}`, "application/json", http.StatusBadRequest, "invalid_json"},
		{"multiple objects", http.MethodPost, "/api/v1/entries", `{}+{}`, "application/json", http.StatusBadRequest, "invalid_json"},
		{"missing fields", http.MethodPost, "/api/v1/entries", `{}`, "application/json", http.StatusBadRequest, "validation_error"},
		{"bad timestamp", http.MethodPost, "/api/v1/entries", strings.Replace(validCreateBody("bad"), "2026-10-14T07:30:00Z", "yesterday", 1), "application/json", http.StatusBadRequest, "validation_error"},
		{"bad category", http.MethodPost, "/api/v1/entries", strings.Replace(validCreateBody("bad"), `"issue"`, `"alert"`, 1), "application/json", http.StatusBadRequest, "validation_error"},
		{"bad status filter", http.MethodGet, "/api/v1/entries?status=closed", "", "", http.StatusBadRequest, "validation_error"},
		{"negative limit", http.MethodGet, "/api/v1/entries?limit=-1", "", "", http.StatusBadRequest, "validation_error"},
		{"large limit", http.MethodGet, "/api/v1/entries?limit=501", "", "", http.StatusBadRequest, "validation_error"},
		{"bad since", http.MethodGet, "/api/v1/entries?since=today", "", "", http.StatusBadRequest, "validation_error"},
		{"backwards range", http.MethodGet, "/api/v1/entries?since=2026-10-15T00:00:00Z&until=2026-10-14T00:00:00Z", "", "", http.StatusBadRequest, "validation_error"},
		{"missing entry", http.MethodGet, "/api/v1/entries/missing", "", "", http.StatusNotFound, "not_found"},
		{"missing resolve", http.MethodPost, "/api/v1/entries/missing/resolve", `{}`, "application/json", http.StatusNotFound, "not_found"},
		{"unknown route", http.MethodGet, "/api/v1/nope", "", "", http.StatusNotFound, "not_found"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			if test.contentType != "" {
				request.Header.Set("Content-Type", test.contentType)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus || !strings.Contains(response.Body.String(), test.wantCode) {
				t.Fatalf("response = %d, %s; want %d, %s", response.Code, response.Body.String(), test.wantStatus, test.wantCode)
			}
		})
	}
}

func TestHTTPRejectsOversizedBody(t *testing.T) {
	_, handler := newTestHandler(t)
	body := strings.Replace(validCreateBody("large"), "Three receive-noise bursts.", strings.Repeat("x", maxRequestBody+1), 1)
	response := apiRequest(t, handler, http.MethodPost, "/api/v1/entries", body)
	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), "body_too_large") {
		t.Fatalf("oversized body = %d: %s", response.Code, response.Body.String())
	}
}

func TestHTTPMethodNotAllowed(t *testing.T) {
	_, handler := newTestHandler(t)
	response := apiRequest(t, handler, http.MethodDelete, "/api/v1/entries", "")
	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("DELETE collection = %d, Allow %q", response.Code, response.Header().Get("Allow"))
	}
	response = apiRequest(t, handler, http.MethodPost, "/healthz", `{}`)
	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET" {
		t.Fatalf("POST health = %d, Allow %q", response.Code, response.Header().Get("Allow"))
	}
}

func TestHTTPConcurrentAccess(t *testing.T) {
	store, handler := newTestHandler(t)
	server := httptest.NewServer(handler)
	defer server.Close()
	const workers = 32
	body := validCreateBody("http-concurrent")
	start := make(chan struct{})
	statuses := make(chan int, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			response, err := http.Post(server.URL+"/api/v1/entries", "application/json", strings.NewReader(body))
			if err != nil {
				errs <- err
				return
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			statuses <- response.StatusCode
			response, err = http.Get(server.URL + "/api/v1/entries?q=Backup&limit=100")
			if err != nil {
				errs <- err
				return
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}()
	}
	close(start)
	wg.Wait()
	close(statuses)
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	created, existing := 0, 0
	for status := range statuses {
		switch status {
		case http.StatusCreated:
			created++
		case http.StatusOK:
			existing++
		default:
			t.Errorf("unexpected concurrent status %d", status)
		}
	}
	if created != 1 || existing != workers-1 {
		t.Fatalf("created = %d, existing = %d", created, existing)
	}
	stats, err := store.Stats()
	if err != nil || stats.Entries != 1 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
}

func TestHealthAfterStoreCloseIsUnavailable(t *testing.T) {
	store, handler := newTestHandler(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	response := apiRequest(t, handler, http.MethodGet, "/healthz", "")
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "storage_unavailable") {
		t.Fatalf("closed health = %d: %s", response.Code, response.Body.String())
	}
}

func TestListTimeFilters(t *testing.T) {
	_, handler := newTestHandler(t)
	if response := apiRequest(t, handler, http.MethodPost, "/api/v1/entries", validCreateBody("time-filter")); response.Code != http.StatusCreated {
		t.Fatal(response.Body.String())
	}
	params := url.Values{"since": {"2026-10-14T07:30:00Z"}, "until": {"2026-10-14T07:30:00Z"}}
	response := apiRequest(t, handler, http.MethodGet, "/api/v1/entries?"+params.Encode(), "")
	result := decodeBody[journal.ListResult](t, response)
	if result.Total != 1 {
		t.Fatalf("inclusive time filter = %+v", result)
	}
}

func TestAPIResponseContentTypeOnErrors(t *testing.T) {
	_, handler := newTestHandler(t)
	response := apiRequest(t, handler, http.MethodGet, "/not-found", "")
	if response.Header().Get("Content-Type") != "application/json; charset=utf-8" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("error headers = %v", response.Header())
	}
	if bytes.Contains(response.Body.Bytes(), []byte("<html")) {
		t.Fatal("API error returned HTML")
	}
}

func TestResolveTimestampValidation(t *testing.T) {
	_, handler := newTestHandler(t)
	response := apiRequest(t, handler, http.MethodPost, "/api/v1/entries/missing/resolve", `{"resolved_at":"not-a-time"}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid resolve time = %d: %s", response.Code, response.Body.String())
	}
}

func TestCreateTimestampWithOffsetCanonicalizes(t *testing.T) {
	_, handler := newTestHandler(t)
	body := strings.Replace(validCreateBody("offset"), "2026-10-14T07:30:00Z", "2026-10-14T00:30:00-07:00", 1)
	response := apiRequest(t, handler, http.MethodPost, "/api/v1/entries", body)
	created := decodeBody[struct{ Entry journal.Entry }](t, response)
	if response.Code != http.StatusCreated || !created.Entry.Timestamp.Equal(time.Date(2026, 10, 14, 7, 30, 0, 0, time.UTC)) {
		t.Fatalf("offset timestamp = %d, %+v", response.Code, created)
	}
}
