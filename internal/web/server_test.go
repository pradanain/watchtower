package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewRejectsCollectorPaths(t *testing.T) {
	for _, address := range []string{"https://collector:9090", "http://collector:9090/snapshot", "http://user:pass@collector:9090"} {
		if _, err := New(address, "http://monitor:9091", slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
			t.Errorf("New(%q) succeeded", address)
		}
	}
}

func TestProxyAndSecurityHeaders(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/snapshot" || r.URL.RawQuery != "" {
			t.Fatalf("unexpected collector request: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"stacks":[{"name":"Example","status":"Running"}]}`))
	}))
	defer collector.Close()
	monitor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"generated_at":"2026-01-01T00:00:00Z","targets":[],"incidents":[]}`))
	}))
	defer monitor.Close()

	server, err := New(collector.URL, monitor.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "Example") {
		t.Fatalf("response code=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing content security policy")
	}
}

func TestProxyRejectsUnknownSnapshotFields(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"system":{},"environment":["SECRET=value"]}`))
	}))
	defer collector.Close()
	monitor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"targets":[],"incidents":[]}`)) }))
	defer monitor.Close()

	server, err := New(collector.URL, monitor.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/snapshot", nil))
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("response code=%d, want %d", recorder.Code, http.StatusBadGateway)
	}
	if strings.Contains(recorder.Body.String(), "SECRET") {
		t.Fatal("proxy leaked rejected collector content")
	}
}

func TestWebAPIRoutesAreReadOnly(t *testing.T) {
	server, err := New("http://collector:9090", "http://monitor:9091", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, httptest.NewRequest(method, "/api/snapshot", nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/snapshot = %d, want %d", method, recorder.Code, http.StatusMethodNotAllowed)
		}
	}
}

func TestHTMLDisablesCacheAndVersionsAssets(t *testing.T) {
	server, err := New("http://collector:9090", "http://monitor:9091", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("index response code=%d cache=%q", recorder.Code, recorder.Header().Get("Cache-Control"))
	}
	if !strings.Contains(recorder.Body.String(), "app.js?v=") || !strings.Contains(recorder.Body.String(), "styles.css?v=") {
		t.Fatal("index does not use versioned static assets")
	}
	body := recorder.Body.String()
	for _, required := range []string{"favicon.png?v=", "Drive", "Portofolio", "© pradanain.id", "Novanni Indi Pradana"} {
		if !strings.Contains(body, required) {
			t.Errorf("index is missing %q", required)
		}
	}
	for _, removed := range []string{"Uptime Kuma", "read-only homelab telemetry"} {
		if strings.Contains(body, removed) {
			t.Errorf("index unexpectedly contains %q", removed)
		}
	}
}
