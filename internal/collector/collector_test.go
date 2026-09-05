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
		System:  model.System{CPUPercent: &value, CPUThermalState: "Good", CPUModel: "Intel Core i3-7020U", CPUCores: 2, CPUThreads: 4, MemoryType: "DDR4"},
		Storage: []model.Storage{{Name: "System", Hardware: "M.2 NVMe · V-GEN 256 GB", TotalBytes: bytes, UsedBytes: bytes, Percent: value}},
		Stacks:  []model.Stack{{Name: "Example", Status: "Running", CPUPercent: &value, MemoryBytes: &bytes}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(payload))
	for _, forbidden := range []string{
		"password", "token", "secret", "environment", "private_key", "credential",
		"command", "labels", "hostname", "network", "tailscale", "ip_address",
		"mac_address", "interface", "mount source", "available_bytes", "restart_count",
		"docker", "socket", "operating_system", "swap", `"os"`, `"id"`, "filesystem_path",
	} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("snapshot schema contains forbidden term %q", forbidden)
		}
	}

	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		t.Fatal(err)
	}
	assertJSONKeys(t, document, "system", "storage", "stacks")
	assertJSONKeys(t, document["system"].(map[string]any), "uptime_seconds", "cpu_percent", "cpu_temperature_c", "cpu_thermal_state", "cpu_model", "cpu_cores", "cpu_threads", "load_average", "memory", "memory_type")
	assertJSONKeys(t, document["system"].(map[string]any)["memory"].(map[string]any), "total_bytes", "used_bytes", "percent")
	assertJSONKeys(t, document["storage"].([]any)[0].(map[string]any), "name", "hardware", "total_bytes", "used_bytes", "percent")
	assertJSONKeys(t, document["stacks"].([]any)[0].(map[string]any), "name", "status", "cpu_percent", "memory_bytes")
}

func TestThermalStateThresholds(t *testing.T) {
	tests := []struct {
		value float64
		want  string
	}{
		{69.9, "Good"},
		{70, "Warm"},
		{79.9, "Warm"},
		{80, "Hot"},
		{89.9, "Hot"},
		{90, "Critical"},
	}
	for _, test := range tests {
		if got := thermalState(&test.value); got != test.want {
			t.Errorf("thermalState(%v) = %q, want %q", test.value, got, test.want)
		}
	}
	if got := thermalState(nil); got != "Unavailable" {
		t.Errorf("thermalState(nil) = %q", got)
	}
}

func TestAllowedStacksMatchActiveHomelab(t *testing.T) {
	want := []string{"Drive", "Portofolio", "Traefik", "Cloudflared", "Watchtower"}
	if len(allowedStacks) != len(want) {
		t.Fatalf("allowed stacks = %d, want %d", len(allowedStacks), len(want))
	}
	for index, name := range want {
		if allowedStacks[index].friendly != name {
			t.Errorf("allowed stack %d = %q, want %q", index, allowedStacks[index].friendly, name)
		}
	}
}

func TestAggregateStackHealthAndMetrics(t *testing.T) {
	cpuA, cpuB := 1.25, 0.5
	memoryA, memoryB := uint64(800), uint64(200)
	components := []collectedComponent{
		{spec: componentSpec{friendly: "App", required: true}, state: "running", health: "healthy", cpuPercent: &cpuA, memoryBytes: &memoryA},
		{spec: componentSpec{friendly: "Cache", required: false}, state: "running", health: "not configured", cpuPercent: &cpuB, memoryBytes: &memoryB},
	}
	stack := aggregateStack("Drive", components)
	if stack.Status != "Healthy" || stack.CPUPercent == nil || *stack.CPUPercent != 1.75 || stack.MemoryBytes == nil || *stack.MemoryBytes != 1000 {
		t.Fatalf("healthy aggregate = %+v", stack)
	}
	components[1].state = "exited"
	if got := aggregateStack("Drive", components).Status; got != "Degraded" {
		t.Fatalf("optional component failure = %q, want Degraded", got)
	}
	components[0].health = "unhealthy"
	if got := aggregateStack("Drive", components).Status; got != "Degraded" {
		t.Fatalf("running unhealthy component = %q, want Degraded", got)
	}
	components[0].state = "exited"
	if got := aggregateStack("Drive", components).Status; got != "Down" {
		t.Fatalf("stopped required component = %q, want Down", got)
	}
}

func assertJSONKeys(t *testing.T, object map[string]any, expected ...string) {
	t.Helper()
	if len(object) != len(expected) {
		t.Fatalf("JSON keys = %v, want exactly %v", object, expected)
	}
	for _, key := range expected {
		if _, ok := object[key]; !ok {
			t.Errorf("JSON key %q is missing", key)
		}
	}
}

func TestCollectorRoutesAreFixed(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	collector := New("/definitely/not/a/docker/socket", "/proc", "/sys", Metadata{}, logger)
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
