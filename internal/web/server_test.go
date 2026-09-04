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
		if _, err := New(address, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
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
		_, _ = w.Write([]byte(`{"services":[{"name":"Example","state":"running","health":"healthy"}]}`))
	}))
	defer collector.Close()

	server, err := New(collector.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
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

	server, err := New(collector.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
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
	server, err := New("http://collector:9090", slog.New(slog.NewTextHandler(io.Discard, nil)))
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
