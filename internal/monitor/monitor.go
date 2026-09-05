package monitor

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"watchtower/internal/model"
)

const (
	defaultInterval   = 60 * time.Second
	defaultTimeout    = 10 * time.Second
	failureThreshold  = 3
	probeRetention    = 90 * 24 * time.Hour
	incidentRetention = 365 * 24 * time.Hour
)

type Target struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	URL                    string `json:"url"`
	Method                 string `json:"method"`
	StopAfterFirstResponse bool   `json:"stop_after_first_response,omitempty"`
}

var DefaultTargets = []Target{
	{ID: "portofolio", Name: "Portofolio", URL: "https://pradanain.id", Method: http.MethodGet},
	{ID: "seafile", Name: "Drive", URL: "https://drive.pradanain.id", Method: http.MethodGet, StopAfterFirstResponse: true},
	{ID: "watchtower", Name: "Watchtower", URL: "https://watchtower.pradanain.id", Method: http.MethodGet},
}

type Config struct {
	DatabasePath string
	Targets      []Target
	Interval     time.Duration
	Timeout      time.Duration
	WebhookURL   string
}

type Monitor struct {
	db       *sql.DB
	targets  []Target
	interval time.Duration
	client   *http.Client
	notify   *notifier
	log      *slog.Logger
	probeMu  sync.Mutex
}

func ParseTargets(raw string) ([]Target, error) {
	if strings.TrimSpace(raw) == "" {
		return append([]Target(nil), DefaultTargets...), nil
	}
	var targets []Target
	if err := json.Unmarshal([]byte(raw), &targets); err != nil {
		return nil, fmt.Errorf("parse configured targets: %w", err)
	}
	if len(targets) == 0 {
		return nil, errors.New("at least one monitor target is required")
	}
	seen := make(map[string]bool, len(targets))
	for i := range targets {
		targets[i].ID = strings.TrimSpace(targets[i].ID)
		targets[i].Name = strings.TrimSpace(targets[i].Name)
		targets[i].Method = strings.ToUpper(strings.TrimSpace(targets[i].Method))
		if targets[i].Method == "" {
			targets[i].Method = http.MethodGet
		}
		u, err := url.Parse(targets[i].URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
			return nil, fmt.Errorf("target %q has an invalid HTTP(S) URL", targets[i].Name)
		}
		if targets[i].ID == "" || targets[i].Name == "" || seen[targets[i].ID] {
			return nil, fmt.Errorf("target identities and names must be non-empty and identities unique")
		}
		if targets[i].Method != http.MethodGet && targets[i].Method != http.MethodHead {
			return nil, fmt.Errorf("target %q method must be GET or HEAD", targets[i].Name)
		}
		seen[targets[i].ID] = true
	}
	return targets, nil
}

func Open(config Config, logger *slog.Logger) (*Monitor, error) {
	if config.DatabasePath == "" {
		return nil, errors.New("database path is required")
	}
	if config.Interval <= 0 {
		config.Interval = defaultInterval
	}
	if config.Timeout <= 0 {
		config.Timeout = defaultTimeout
	}
	if len(config.Targets) == 0 {
		config.Targets = append([]Target(nil), DefaultTargets...)
	}
	if err := os.MkdirAll(filepath.Dir(config.DatabasePath), 0o750); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	dsn := "file:" + config.DatabasePath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	m := &Monitor{
		db:       db,
		targets:  append([]Target(nil), config.Targets...),
		interval: config.Interval,
		client: &http.Client{
			Timeout: config.Timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
					return errors.New("redirect scheme is not HTTP(S)")
				}
				if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
					return errors.New("HTTPS downgrade redirect refused")
				}
				return nil
			},
		},
		notify: newNotifier(config.WebhookURL, logger),
		log:    logger,
	}
	if err := m.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := m.syncTargets(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return m, nil
}

func (m *Monitor) Close() error { return m.db.Close() }

func (m *Monitor) migrate(ctx context.Context) error {
	const schema = `
CREATE TABLE IF NOT EXISTS targets (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  method TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  consecutive_failures INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS probes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  target_id TEXT NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
  probed_at INTEGER NOT NULL,
  success INTEGER NOT NULL CHECK (success IN (0, 1)),
  status_code INTEGER,
  latency_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS probes_target_time ON probes(target_id, probed_at DESC);
CREATE TABLE IF NOT EXISTS incidents (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  target_id TEXT NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
  started_at INTEGER NOT NULL,
  recovered_at INTEGER,
  duration_seconds INTEGER,
  status TEXT NOT NULL CHECK (status IN ('ongoing', 'recovered'))
);
CREATE INDEX IF NOT EXISTS incidents_target_time ON incidents(target_id, started_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS incidents_one_ongoing ON incidents(target_id) WHERE status = 'ongoing';`
	if _, err := m.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("initialize monitor database: %w", err)
	}
	return nil
}

func (m *Monitor) syncTargets(ctx context.Context) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE targets SET enabled = 0`); err != nil {
		return err
	}
	now := time.Now().UTC().UnixMilli()
	for index, target := range m.targets {
		_, err := tx.ExecContext(ctx, `INSERT INTO targets(id, name, url, method, enabled, sort_order, created_at)
VALUES (?, ?, ?, ?, 1, ?, ?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, url=excluded.url, method=excluded.method, enabled=1, sort_order=excluded.sort_order`,
			target.ID, target.Name, target.URL, target.Method, index, now)
		if err != nil {
			return fmt.Errorf("synchronize target %q: %w", target.Name, err)
		}
	}
	return tx.Commit()
}

func (m *Monitor) Run(ctx context.Context) {
	m.probeAll(ctx)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.probeAll(ctx)
		}
	}
}

func (m *Monitor) probeAll(ctx context.Context) {
	if !m.probeMu.TryLock() {
		return
	}
	defer m.probeMu.Unlock()
	var wg sync.WaitGroup
	for _, configured := range m.targets {
		target := configured
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.probeOne(ctx, target)
		}()
	}
	wg.Wait()
	if _, err := m.db.ExecContext(ctx, `DELETE FROM probes WHERE probed_at < ?`, time.Now().Add(-probeRetention).UnixMilli()); err != nil {
		m.log.Warn("probe retention cleanup failed", "error", err)
	}
	if _, err := m.db.ExecContext(ctx, `DELETE FROM incidents WHERE status = 'recovered' AND recovered_at < ?`, time.Now().Add(-incidentRetention).UnixMilli()); err != nil {
		m.log.Warn("incident retention cleanup failed", "error", err)
	}
}

func (m *Monitor) probeOne(ctx context.Context, target Target) {
	started := time.Now().UTC()
	req, err := http.NewRequestWithContext(ctx, target.Method, target.URL, nil)
	var statusCode int
	success := false
	if err == nil {
		req.Header.Set("User-Agent", "Watchtower-Monitor/1.0")
		client := m.client
		if target.StopAfterFirstResponse {
			client = &http.Client{
				Timeout: m.client.Timeout,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
		}
		resp, requestErr := client.Do(req)
		if requestErr == nil {
			statusCode = resp.StatusCode
			success = statusCode >= 200 && statusCode < 400
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	}
	latency := time.Since(started).Milliseconds()
	event, recordErr := m.recordProbe(ctx, target, started, success, statusCode, latency)
	if recordErr != nil {
		m.log.Error("probe result persistence failed", "service", target.Name, "error", recordErr)
		return
	}
	if event != nil {
		m.notify.send(ctx, *event)
	}
}

type notificationEvent struct {
	Event           string `json:"event"`
	Service         string `json:"service"`
	Status          string `json:"status"`
	StartedAt       string `json:"started_at"`
	RecoveredAt     string `json:"recovered_at,omitempty"`
	DurationSeconds int64  `json:"duration_seconds,omitempty"`
}

func (m *Monitor) recordProbe(ctx context.Context, target Target, at time.Time, success bool, statusCode int, latencyMS int64) (*notificationEvent, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var code any
	if statusCode > 0 {
		code = statusCode
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO probes(target_id, probed_at, success, status_code, latency_ms) VALUES (?, ?, ?, ?, ?)`, target.ID, at.UnixMilli(), success, code, latencyMS); err != nil {
		return nil, err
	}
	var failures int
	if err := tx.QueryRowContext(ctx, `SELECT consecutive_failures FROM targets WHERE id = ?`, target.ID).Scan(&failures); err != nil {
		return nil, err
	}
	var event *notificationEvent
	if success {
		if _, err := tx.ExecContext(ctx, `UPDATE targets SET consecutive_failures = 0 WHERE id = ?`, target.ID); err != nil {
			return nil, err
		}
		var incidentID int64
		var startedMS int64
		err := tx.QueryRowContext(ctx, `SELECT id, started_at FROM incidents WHERE target_id = ? AND status = 'ongoing'`, target.ID).Scan(&incidentID, &startedMS)
		if err == nil {
			duration := max(int64(0), at.Unix()-time.UnixMilli(startedMS).Unix())
			if _, err := tx.ExecContext(ctx, `UPDATE incidents SET recovered_at = ?, duration_seconds = ?, status = 'recovered' WHERE id = ?`, at.UnixMilli(), duration, incidentID); err != nil {
				return nil, err
			}
			event = &notificationEvent{Event: "recovery", Service: target.Name, Status: "Up", StartedAt: time.UnixMilli(startedMS).UTC().Format(time.RFC3339), RecoveredAt: at.Format(time.RFC3339), DurationSeconds: duration}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	} else {
		failures++
		if _, err := tx.ExecContext(ctx, `UPDATE targets SET consecutive_failures = ? WHERE id = ?`, failures, target.ID); err != nil {
			return nil, err
		}
		if failures == failureThreshold {
			var incidentStart int64
			if err := tx.QueryRowContext(ctx, `SELECT MIN(probed_at) FROM (SELECT probed_at FROM probes WHERE target_id = ? AND success = 0 ORDER BY probed_at DESC LIMIT ?)`, target.ID, failureThreshold).Scan(&incidentStart); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO incidents(target_id, started_at, status) VALUES (?, ?, 'ongoing')`, target.ID, incidentStart); err != nil {
				return nil, err
			}
			event = &notificationEvent{Event: "incident", Service: target.Name, Status: "Down", StartedAt: time.UnixMilli(incidentStart).UTC().Format(time.RFC3339)}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return event, nil
}

func (m *Monitor) Snapshot(ctx context.Context) (model.AvailabilitySnapshot, error) {
	now := time.Now().UTC()
	rows, err := m.db.QueryContext(ctx, `SELECT id, name, consecutive_failures FROM targets WHERE enabled = 1 ORDER BY sort_order`)
	if err != nil {
		return model.AvailabilitySnapshot{}, err
	}
	type rowTarget struct {
		id, name string
		failures int
	}
	var configured []rowTarget
	for rows.Next() {
		var item rowTarget
		if err := rows.Scan(&item.id, &item.name, &item.failures); err != nil {
			rows.Close()
			return model.AvailabilitySnapshot{}, err
		}
		configured = append(configured, item)
	}
	if err := rows.Close(); err != nil {
		return model.AvailabilitySnapshot{}, err
	}

	snapshot := model.AvailabilitySnapshot{GeneratedAt: now.Format(time.RFC3339)}
	for _, configuredTarget := range configured {
		item := model.AvailabilityTarget{Name: configuredTarget.name, Status: "Unavailable"}
		var probedMS, latency int64
		var success int
		var code sql.NullInt64
		err := m.db.QueryRowContext(ctx, `SELECT probed_at, success, status_code, latency_ms FROM probes WHERE target_id = ? ORDER BY probed_at DESC LIMIT 1`, configuredTarget.id).Scan(&probedMS, &success, &code, &latency)
		if err == nil {
			stamp := time.UnixMilli(probedMS).UTC().Format(time.RFC3339)
			item.LastProbeAt, item.LatencyMS = &stamp, &latency
			if code.Valid {
				value := int(code.Int64)
				item.StatusCode = &value
			}
			switch {
			case configuredTarget.failures >= failureThreshold:
				item.Status = "Down"
			case configuredTarget.failures > 0:
				item.Status = "Degraded"
			case success == 1:
				item.Status = "Up"
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return model.AvailabilitySnapshot{}, err
		}
		item.Uptime24H, err = m.uptimeWindow(ctx, configuredTarget.id, now, 24*time.Hour)
		if err != nil {
			return model.AvailabilitySnapshot{}, err
		}
		item.Uptime7D, err = m.uptimeWindow(ctx, configuredTarget.id, now, 7*24*time.Hour)
		if err != nil {
			return model.AvailabilitySnapshot{}, err
		}
		item.Uptime30D, err = m.uptimeWindow(ctx, configuredTarget.id, now, 30*24*time.Hour)
		if err != nil {
			return model.AvailabilitySnapshot{}, err
		}
		snapshot.Targets = append(snapshot.Targets, item)
	}
	snapshot.Incidents, err = m.recentIncidents(ctx, now)
	if err != nil {
		return model.AvailabilitySnapshot{}, err
	}
	return snapshot, nil
}

func (m *Monitor) uptimeWindow(ctx context.Context, targetID string, now time.Time, window time.Duration) (model.UptimeWindow, error) {
	start := now.Add(-window)
	var samples, successes int64
	var first sql.NullInt64
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(success), 0), MIN(probed_at) FROM probes WHERE target_id = ? AND probed_at >= ?`, targetID, start.UnixMilli()).Scan(&samples, &successes, &first)
	if err != nil {
		return model.UptimeWindow{}, err
	}
	result := model.UptimeWindow{Samples: samples}
	if samples == 0 || !first.Valid {
		return result, nil
	}
	percentage := float64(successes) / float64(samples) * 100
	result.Percent = &percentage
	firstTime := time.UnixMilli(first.Int64)
	observedStart := firstTime
	if observedStart.Before(start) {
		observedStart = start
	}
	result.ObservedSeconds = max(int64(0), now.Unix()-observedStart.Unix())
	result.Complete = !firstTime.After(start.Add(2 * m.interval))
	return result, nil
}

func (m *Monitor) recentIncidents(ctx context.Context, now time.Time) ([]model.Incident, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT t.name, i.started_at, i.recovered_at, i.duration_seconds, i.status
FROM incidents i JOIN targets t ON t.id = i.target_id
WHERE i.started_at >= ? OR i.status = 'ongoing'
ORDER BY i.started_at DESC LIMIT 20`, now.Add(-30*24*time.Hour).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	incidents := make([]model.Incident, 0)
	for rows.Next() {
		var item model.Incident
		var startedMS int64
		var recoveredMS, duration sql.NullInt64
		if err := rows.Scan(&item.Name, &startedMS, &recoveredMS, &duration, &item.Status); err != nil {
			return nil, err
		}
		item.StartedAt = time.UnixMilli(startedMS).UTC().Format(time.RFC3339)
		if recoveredMS.Valid {
			value := time.UnixMilli(recoveredMS.Int64).UTC().Format(time.RFC3339)
			item.RecoveredAt = &value
		}
		if duration.Valid {
			value := duration.Int64
			item.DurationSeconds = &value
		}
		incidents = append(incidents, item)
	}
	return incidents, rows.Err()
}

func (m *Monitor) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := m.db.PingContext(ctx); err != nil {
			http.Error(w, "monitor unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /availability", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		snapshot, err := m.Snapshot(r.Context())
		if err != nil {
			m.log.Error("availability snapshot failed", "error", err)
			http.Error(w, "availability unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(snapshot)
	})
	return exactRoutes(mux)
}

func exactRoutes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && r.URL.Path != "/availability" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type notifier struct {
	url    string
	client *http.Client
	log    *slog.Logger
}

func newNotifier(webhookURL string, logger *slog.Logger) *notifier {
	return &notifier{url: strings.TrimSpace(webhookURL), client: &http.Client{Timeout: 8 * time.Second}, log: logger}
}

func (n *notifier) send(ctx context.Context, event notificationEvent) {
	if n.url == "" {
		return
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(payload))
	if err != nil {
		n.log.Warn("notification request creation failed", "service", event.Service)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		n.log.Warn("notification delivery failed", "service", event.Service, "event", event.Event)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		n.log.Warn("notification endpoint rejected event", "service", event.Service, "event", event.Event, "status_code", resp.StatusCode)
	}
}

// StableTargetOrder is useful to callers that source targets from maps.
func StableTargetOrder(targets []Target) {
	sort.SliceStable(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })
}
