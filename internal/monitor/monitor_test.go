package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"watchtower/internal/model"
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

func TestProbeIncidentRecoveryWebhookAndAvailabilityAPI(t *testing.T) {
	var targetMu sync.RWMutex
	targetUp := false
	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetMu.RLock()
		up := targetUp
		targetMu.RUnlock()
		if !up {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer targetServer.Close()

	var webhookMu sync.Mutex
	var webhookEvents []notificationEvent
	webhookSecret := "webhook-secret-must-not-be-logged"
	webhookServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+webhookSecret || r.Method != http.MethodPost {
			t.Errorf("unexpected webhook request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		var event notificationEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode webhook event: %v", err)
			return
		}
		webhookMu.Lock()
		webhookEvents = append(webhookEvents, event)
		webhookMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhookServer.Close()

	target := Target{ID: "mock", Name: "Mock Service", URL: targetServer.URL, Method: http.MethodGet}
	var logs bytes.Buffer
	service, err := Open(Config{
		DatabasePath: filepath.Join(t.TempDir(), "watchtower.db"),
		Targets:      []Target{target},
		Interval:     time.Minute,
		Timeout:      time.Second,
		WebhookURL:   webhookServer.URL + "/" + webhookSecret,
	}, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	ctx := context.Background()
	service.probeOne(ctx, target)
	service.probeOne(ctx, target)
	webhookMu.Lock()
	if len(webhookEvents) != 0 {
		t.Fatalf("transient failures sent %d notifications, want 0", len(webhookEvents))
	}
	webhookMu.Unlock()

	service.probeOne(ctx, target)
	targetMu.Lock()
	targetUp = true
	targetMu.Unlock()
	service.probeOne(ctx, target)

	webhookMu.Lock()
	if len(webhookEvents) != 2 || webhookEvents[0].Event != "incident" || webhookEvents[1].Event != "recovery" {
		t.Fatalf("webhook events = %+v, want incident then recovery", webhookEvents)
	}
	webhookMu.Unlock()

	recorder := httptest.NewRecorder()
	service.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/availability", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("availability API status = %d, body=%q", recorder.Code, recorder.Body.String())
	}
	var snapshot model.AvailabilitySnapshot
	if err := json.NewDecoder(recorder.Body).Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Incidents) != 1 || snapshot.Incidents[0].Status != "recovered" || snapshot.Incidents[0].DurationSeconds == nil {
		t.Fatalf("availability incidents = %+v", snapshot.Incidents)
	}
	if strings.Contains(logs.String(), webhookSecret) || strings.Contains(logs.String(), webhookServer.URL) {
		t.Fatal("webhook URL or secret appeared in logs")
	}
}

func TestProbeCanEvaluateInitialRedirectResponse(t *testing.T) {
	challenge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "interactive challenge", http.StatusForbidden)
	}))
	defer challenge.Close()
	root := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, challenge.URL, http.StatusFound)
	}))
	defer root.Close()

	target := Target{
		ID:                     "redirect",
		Name:                   "Redirecting service",
		URL:                    root.URL,
		Method:                 http.MethodGet,
		StopAfterFirstResponse: true,
	}
	service := testMonitor(t, target)
	service.probeOne(context.Background(), target)
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Targets[0].Status != "Up" || snapshot.Targets[0].StatusCode == nil || *snapshot.Targets[0].StatusCode != http.StatusFound {
		t.Fatalf("initial redirect probe = %+v, want Up with HTTP %d", snapshot.Targets[0], http.StatusFound)
	}
}

func TestUptimeWindowsReportRealCoverage(t *testing.T) {
	target := Target{ID: "coverage", Name: "Coverage", URL: "https://example.com", Method: http.MethodGet}
	service := testMonitor(t, target)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if _, err := service.recordProbe(ctx, target, now.Add(-2*time.Hour), false, http.StatusServiceUnavailable, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := service.recordProbe(ctx, target, now, true, http.StatusOK, 10); err != nil {
		t.Fatal(err)
	}
	partial, err := service.uptimeWindow(ctx, target.ID, now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if partial.Complete || partial.Percent == nil || *partial.Percent != 50 || partial.ObservedSeconds != int64((2*time.Hour)/time.Second) {
		t.Fatalf("partial 24h window = %+v", partial)
	}

	if _, err := service.recordProbe(ctx, target, now.Add(-24*time.Hour+time.Minute), true, http.StatusOK, 10); err != nil {
		t.Fatal(err)
	}
	complete24H, err := service.uptimeWindow(ctx, target.ID, now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !complete24H.Complete {
		t.Fatalf("24h window should be complete: %+v", complete24H)
	}
	week, err := service.uptimeWindow(ctx, target.ID, now, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	month, err := service.uptimeWindow(ctx, target.ID, now, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if week.Complete || month.Complete {
		t.Fatalf("long windows must still be collecting: 7d=%+v 30d=%+v", week, month)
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

func TestDefaultTargetsMatchProductionEndpoints(t *testing.T) {
	targets, err := ParseTargets("")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 3 {
		t.Fatalf("default targets = %d, want 3", len(targets))
	}
	want := map[string]string{
		"portofolio": "https://pradanain.id",
		"seafile":    "https://drive.pradanain.id",
		"watchtower": "https://watchtower.pradanain.id",
	}
	for _, target := range targets {
		if target.URL != want[target.ID] {
			t.Errorf("default target %q URL = %q, want %q", target.ID, target.URL, want[target.ID])
		}
		if target.ID == "seafile" && !target.StopAfterFirstResponse {
			t.Error("Drive target must evaluate the root response before its interactive login redirect")
		}
	}
}
