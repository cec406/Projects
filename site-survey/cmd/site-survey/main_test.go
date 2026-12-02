package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCLI(t *testing.T) {
	var out, err bytes.Buffer
	if n := run(context.Background(), nil, &out, &err); n != 3 {
		t.Fatal(n)
	}
	if n := run(context.Background(), []string{"-help"}, &out, &err); n != 0 {
		t.Fatal(n)
	}
	p := filepath.Join(t.TempDir(), "plan.json")
	data := `{"checks":[{"id":"dns","name":"test","required":true,"type":"dns","host":"invalid..example","timeout":"1s"}]}`
	os.WriteFile(p, []byte(data), 0600)
	out.Reset()
	if n := run(context.Background(), []string{"-plan", p}, &out, &err); n != 3 {
		t.Fatal(n)
	}
	if strings.Contains(out.String(), "Site Survey") {
		t.Fatal("executed invalid plan")
	}
}

func TestInvalidPlanNeverProbesOrLeaksDiagnostics(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	for _, plan := range []string{
		fmt.Sprintf(`{"checks":[{"id":"a","name":"a","required":true,"Required":false,"type":"http","url":%q,"timeout":"1s"}]}`, server.URL),
		fmt.Sprintf(`{"checks":[{"id":"a","name":"a","required":true,"type":"http","url":%q,"SECRET_FIELD_DO_NOT_PRINT":"secret","timeout":"1s"}]}`, server.URL),
	} {
		path := filepath.Join(t.TempDir(), "SECRET_FILENAME_DO_NOT_PRINT.json")
		if err := os.WriteFile(path, []byte(plan), 0600); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		if code := run(context.Background(), []string{"-plan", path}, &out, &diag); code != 3 {
			t.Fatalf("code %d", code)
		}
		if calls.Load() != 0 || out.Len() != 0 {
			t.Fatal("invalid plan executed")
		}
		if strings.Contains(diag.String(), "SECRET_") || strings.Contains(diag.String(), server.URL) {
			t.Fatalf("diagnostic leaked plan data: %s", diag.String())
		}
	}
	var out, diag bytes.Buffer
	if code := run(context.Background(), []string{"-plan", filepath.Join(t.TempDir(), "SECRET_FILENAME_DO_NOT_PRINT")}, &out, &diag); code != 3 {
		t.Fatal(code)
	}
	if strings.Contains(diag.String(), "SECRET_") {
		t.Fatalf("diagnostic leaked path: %s", diag.String())
	}
}

func TestOperationalExitCodes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(503)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		path     string
		required bool
		code     int
	}{{"/ok", true, 0}, {"/fail", false, 1}, {"/fail", true, 2}} {
		t.Run(fmt.Sprintf("%d", tc.code), func(t *testing.T) {
			plan := fmt.Sprintf(`{"checks":[{"id":"test","name":"service","required":%t,"type":"http","url":%q,"timeout":"1s"}]}`, tc.required, server.URL+tc.path)
			path := filepath.Join(t.TempDir(), "plan.json")
			if e := os.WriteFile(path, []byte(plan), 0600); e != nil {
				t.Fatal(e)
			}
			var out, diag bytes.Buffer
			got := run(context.Background(), []string{"-plan", path, "-format", "json"}, &out, &diag)
			if got != tc.code {
				t.Fatalf("got %d: %s %s", got, out.String(), diag.String())
			}
			if strings.Contains(out.String(), server.URL) {
				t.Fatal("endpoint leaked in redacted output")
			}
		})
	}
}
