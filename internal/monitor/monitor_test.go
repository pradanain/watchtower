package monitor

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testMonitor(t *testing.T, target Target) *Monitor {
	t.Helper()
	service, err := Open(Config{
		DatabasePath: filepath.Join(t.TempDir(), "watchtower.db"),
		Targets:      []Target{target},
		Interval:     time.Minute,
		Timeout:      time.Second,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func TestIncidentThresholdAndRecovery(t *testing.T) {
	target := Target{ID: "example", Name: "Example", URL: "https://example.com", Method: http.MethodGet}
	service := testMonitor(t, target)
	ctx := context.Background()
	base := time.Now().UTC().Add(-4 * time.Minute).Truncate(time.Second)
	for i := 0; i < 2; i++ {
		if event, err := service.recordProbe(ctx, target, base.Add(time.Duration(i)*time.Minute), false, http.StatusServiceUnavailable, 15); err != nil || event != nil {
			t.Fatalf("transient failure %d: event=%v err=%v", i+1, event, err)
		}
	}
	snapshot, err := service.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Targets[0].Status != "Degraded" || len(snapshot.Incidents) != 0 {
		t.Fatalf("before threshold: status=%q incidents=%d", snapshot.Targets[0].Status, len(snapshot.Incidents))
	}

	event, err := service.recordProbe(ctx, target, base.Add(2*time.Minute), false, http.StatusServiceUnavailable, 20)
	if err != nil || event == nil || event.Event != "incident" {
		t.Fatalf("third failure: event=%v err=%v", event, err)
	}
	snapshot, err = service.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Targets[0].Status != "Down" || len(snapshot.Incidents) != 1 || snapshot.Incidents[0].Status != "ongoing" {
		t.Fatalf("confirmed failure snapshot: %+v", snapshot)
	}

	event, err = service.recordProbe(ctx, target, base.Add(3*time.Minute), true, http.StatusOK, 12)
	if err != nil || event == nil || event.Event != "recovery" {
		t.Fatalf("recovery: event=%v err=%v", event, err)
	}
	snapshot, err = service.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Targets[0].Status != "Up" || snapshot.Incidents[0].Status != "recovered" || snapshot.Incidents[0].DurationSeconds == nil || *snapshot.Incidents[0].DurationSeconds != 180 {
		t.Fatalf("recovered snapshot: %+v", snapshot)
	}
	if snapshot.Targets[0].Uptime30D.Complete {
		t.Fatal("short observation must not be represented as complete 30-day coverage")
	}
}

func TestProbeFollowsSafeRedirectAndStoresNoBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("sensitive response content that must not be persisted"))
	}))
	defer server.Close()
	target := Target{ID: "redirect", Name: "Redirect", URL: server.URL + "/start", Method: http.MethodGet}
	service := testMonitor(t, target)
	service.probeOne(context.Background(), target)
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Targets[0].Status != "Up" || snapshot.Targets[0].StatusCode == nil || *snapshot.Targets[0].StatusCode != http.StatusOK {
		t.Fatalf("probe result: %+v", snapshot.Targets[0])
	}
	var columns string
	if err := service.db.QueryRow(`SELECT group_concat(name, ',') FROM pragma_table_info('probes')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(columns, "body") {
		t.Fatalf("probe schema unexpectedly stores response body: %s", columns)
	}
}

func TestPublicAvailabilityContainsNoURLOrCredentials(t *testing.T) {
	target := Target{ID: "private-id", Name: "Public Name", URL: "https://example.com/private/path?token=hidden", Method: http.MethodGet}
	service := testMonitor(t, target)
	if _, err := service.recordProbe(context.Background(), target, time.Now(), true, http.StatusOK, 10); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(payload))
	for _, forbidden := range []string{"private-id", "example.com", "token", "hidden", "url"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("public availability payload contains %q", forbidden)
		}
	}
}

func TestParseTargetsRejectsUnsafeConfiguration(t *testing.T) {
	for _, raw := range []string{
		`[{"id":"x","name":"X","url":"ftp://example.com","method":"GET"}]`,
		`[{"id":"x","name":"X","url":"https://user:pass@example.com","method":"GET"}]`,
		`[{"id":"x","name":"X","url":"https://example.com","method":"POST"}]`,
	} {
		if _, err := ParseTargets(raw); err == nil {
			t.Fatalf("unsafe targets accepted: %s", raw)
		}
	}
}

func TestDefaultTargetsUseFriendlyNamesAndExcludeRetiredService(t *testing.T) {
	targets, err := ParseTargets("")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 3 {
		t.Fatalf("default targets = %d, want 3", len(targets))
	}
	names := make(map[string]bool, len(targets))
	for _, target := range targets {
		names[target.Name] = true
	}
	if !names["Drive"] || !names["Portofolio"] || !names["Watchtower"] {
		t.Fatalf("unexpected default targets: %+v", targets)
	}
}
