package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"watchtower/internal/model"
)

//go:embed static/*
var staticFiles embed.FS

const maxSnapshotResponse = 2 << 20

type Server struct {
	collectorURL *url.URL
	monitorURL   *url.URL
	client       *http.Client
	log          *slog.Logger
}

func New(collectorAddress, monitorAddress string, logger *slog.Logger) (*Server, error) {
	collectorURL, err := internalOrigin(collectorAddress)
	if err != nil {
		return nil, fmt.Errorf("collector address: %w", err)
	}
	monitorURL, err := internalOrigin(monitorAddress)
	if err != nil {
		return nil, fmt.Errorf("monitor address: %w", err)
	}
	return &Server{
		collectorURL: collectorURL,
		monitorURL:   monitorURL,
		client:       &http.Client{Timeout: 15 * time.Second},
		log:          logger,
	}, nil
}

func internalOrigin(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("must be a plain http origin")
	}
	u.Path = ""
	return u, nil
}

func (s *Server) Handler() http.Handler {
	assets, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	files := http.FileServer(http.FS(assets))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/snapshot", s.proxySnapshot)
	mux.HandleFunc("GET /api/availability", s.proxyAvailability)
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	}))
	return securityHeaders(mux)
}

func (s *Server) proxySnapshot(w http.ResponseWriter, r *http.Request) {
	s.proxyJSON(w, r, s.collectorURL, "/snapshot", &model.Snapshot{}, "snapshot")
}

func (s *Server) proxyAvailability(w http.ResponseWriter, r *http.Request) {
	s.proxyJSON(w, r, s.monitorURL, "/availability", &model.AvailabilitySnapshot{}, "availability")
}

func (s *Server) proxyJSON(w http.ResponseWriter, r *http.Request, origin *url.URL, path string, destination any, label string) {
	if r.URL.RawQuery != "" {
		http.Error(w, "query parameters are not supported", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Second)
	defer cancel()
	target := *origin
	target.Path = path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		http.Error(w, label+" unavailable", http.StatusBadGateway)
		return
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.log.Warn("internal service request failed", "service", label, "error", err)
		http.Error(w, label+" unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, label+" unavailable", http.StatusBadGateway)
		return
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotResponse+1))
	if err != nil || len(payload) > maxSnapshotResponse {
		http.Error(w, label+" unavailable", http.StatusBadGateway)
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		s.log.Warn("internal service returned invalid payload", "service", label, "error", err)
		http.Error(w, label+" unavailable", http.StatusBadGateway)
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		http.Error(w, label+" unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(destination)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self'; style-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}
