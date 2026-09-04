package collector

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"watchtower/internal/model"
)

func TestOverallStatus(t *testing.T) {
	services := []model.Service{{Name: "One", State: "running", Health: "healthy"}, {Name: "Two", State: "running", Health: "not configured"}}
	if got := overallStatus(services); got.State != "operational" {
		t.Fatalf("state = %q, want operational", got.State)
	}
	services[1].State = "exited"
	if got := overallStatus(services); got.State != "unavailable" {
		t.Fatalf("state = %q, want unavailable", got.State)
	}
}

func TestStatsValues(t *testing.T) {
	var stats dockerStats
	stats.CPUStats.CPUUsage.TotalUsage = 300
	stats.PreCPUStats.CPUUsage.TotalUsage = 100
	stats.CPUStats.SystemUsage = 2000
	stats.PreCPUStats.SystemUsage = 1000
	stats.CPUStats.OnlineCPUs = 4
	stats.MemoryStats.Usage = 1000
	stats.MemoryStats.Limit = 4000
	stats.MemoryStats.Stats = map[string]uint64{"inactive_file": 200}
	cpu, memory, memoryPercent := statsValues(stats)
	if cpu != 80 || memory != 800 || memoryPercent != 20 {
		t.Fatalf("got cpu=%v memory=%v memoryPercent=%v", cpu, memory, memoryPercent)
	}
}

func TestExactPaths(t *testing.T) {
	handler := exactPaths(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), map[string]bool{"/snapshot": true})
	tests := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/snapshot", http.StatusNoContent},
		{http.MethodPost, "/snapshot", http.StatusMethodNotAllowed},
		{http.MethodGet, "/containers/abc", http.StatusNotFound},
	}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, nil))
		if recorder.Code != test.want {
			t.Errorf("%s %s = %d, want %d", test.method, test.path, recorder.Code, test.want)
		}
	}
}

func TestSnapshotSchemaContainsNoSensitiveFields(t *testing.T) {
	value := 1.5
	bytes := uint64(1024)
	payload, err := json.Marshal(model.Snapshot{
		System:   model.System{Hostname: "watchtower-host", CPUPercent: &value},
		Storage:  []model.Storage{{Name: "NVMe /", Mount: "/", TotalBytes: bytes}},
		Services: []model.Service{{Name: "Example", State: "running", CPUPercent: &value, MemoryBytes: &bytes}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(payload))
	for _, forbidden := range []string{"password", "token", "secret", "environment", "mount_source", "private_key", "credentials", "command", "labels"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("snapshot schema contains forbidden term %q", forbidden)
		}
	}
}

func TestCollectorRoutesAreFixed(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	collector := New("/definitely/not/a/docker/socket", "/proc", "/sys", "/etc/os-release", logger)
	handler := collector.Handler()
	tests := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/healthz", http.StatusServiceUnavailable},
		{http.MethodGet, "/snapshot", http.StatusServiceUnavailable},
		{http.MethodGet, "/snapshot?container=anything", http.StatusBadRequest},
		{http.MethodPost, "/snapshot", http.StatusMethodNotAllowed},
		{http.MethodGet, "/containers/json", http.StatusNotFound},
		{http.MethodGet, "/metrics", http.StatusNotFound},
	}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, nil))
		if recorder.Code != test.want {
			t.Errorf("%s %s = %d, want %d", test.method, test.path, recorder.Code, test.want)
		}
	}
}
