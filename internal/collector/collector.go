package collector

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"watchtower/internal/model"
)

const cacheDuration = 8 * time.Second

var allowedServices = []struct {
	container string
	friendly  string
}{
	{container: "seafile-app", friendly: "Seafile"},
	{container: "seafile-mysql", friendly: "Seafile Database"},
	{container: "seafile-redis", friendly: "Seafile Redis"},
	{container: "seafile-memcached", friendly: "Seafile Memcached"},
	{container: "vaultwarden", friendly: "Vaultwarden"},
	{container: "uptime-kuma", friendly: "Uptime Kuma"},
	{container: "traefik", friendly: "Traefik"},
	{container: "cloudflared", friendly: "Cloudflared"},
	{container: "portofolio", friendly: "Portfolio"},
}

type Collector struct {
	docker *dockerClient
	paths  hostPaths
	log    *slog.Logger

	mu        sync.Mutex
	snapshot  model.Snapshot
	expiresAt time.Time
}

func New(socketPath, procRoot, sysRoot, osRelease string, logger *slog.Logger) *Collector {
	return &Collector{
		docker: newDockerClient(socketPath),
		paths:  hostPaths{procRoot: procRoot, sysRoot: sysRoot, osRelease: osRelease},
		log:    logger,
	}
}

func (c *Collector) Snapshot(ctx context.Context) (model.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.expiresAt.IsZero() && time.Now().Before(c.expiresAt) {
		return c.snapshot, nil
	}
	snapshot, err := c.collect(ctx)
	if err != nil {
		return model.Snapshot{}, err
	}
	c.snapshot = snapshot
	c.expiresAt = time.Now().Add(cacheDuration)
	return snapshot, nil
}

func (c *Collector) collect(ctx context.Context) (model.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	info, err := c.docker.info(ctx)
	if err != nil {
		return model.Snapshot{}, err
	}
	containers, err := c.docker.containers(ctx)
	if err != nil {
		return model.Snapshot{}, err
	}

	byName := make(map[string]dockerContainer, len(containers))
	for _, container := range containers {
		for _, rawName := range container.Names {
			byName[strings.TrimPrefix(rawName, "/")] = container
		}
	}

	services := make([]model.Service, len(allowedServices))
	var wg sync.WaitGroup
	for i, allowed := range allowedServices {
		services[i] = model.Service{Name: allowed.friendly, State: "missing", Health: "unavailable"}
		container, ok := byName[allowed.container]
		if !ok {
			continue
		}
		wg.Add(1)
		go func(index int, item dockerContainer) {
			defer wg.Done()
			services[index] = c.collectService(ctx, allowedServices[index].friendly, item)
		}(i, container)
	}
	wg.Wait()

	system, hostErr := collectHost(c.paths)
	if hostErr != nil {
		c.log.Warn("host metrics partially unavailable", "error", hostErr)
	}
	system.Hostname = info.Name
	if system.OS == "Unavailable" && info.OperatingSystem != "" {
		system.OS = info.OperatingSystem
	}

	cloudflaredState := "missing"
	for i, allowed := range allowedServices {
		if allowed.container == "cloudflared" {
			cloudflaredState = services[i].State
			break
		}
	}

	snapshot := model.Snapshot{
		GeneratedAt:  time.Now().UTC(),
		CacheSeconds: int(cacheDuration.Seconds()),
		System:       system,
		Storage: []model.Storage{
			collectStorage("NVMe /", "/", "/host/root", readNVMeTemperature(c.paths.sysRoot)),
			collectStorage("SSD /storage", "/storage", "/host/storage", nil),
			collectStorage("HDD /backup", "/backup", "/host/backup", nil),
		},
		Services: services,
		Network:  collectNetwork(c.paths.sysRoot, cloudflaredState),
	}
	snapshot.Overall = overallStatus(services)
	return snapshot, nil
}

func (c *Collector) collectService(ctx context.Context, friendly string, container dockerContainer) model.Service {
	service := model.Service{Name: friendly, State: normalizeState(container.State), Health: "unavailable"}
	inspect, err := c.docker.inspect(ctx, container.ID)
	if err != nil {
		c.log.Warn("service inspect failed", "service", friendly, "error", err)
		return service
	}
	service.State = normalizeState(inspect.State.Status)
	service.RestartCount = inspect.RestartCount
	if inspect.State.Health == nil {
		service.Health = "not configured"
	} else {
		service.Health = normalizeHealth(inspect.State.Health.Status)
	}
	if inspect.State.Running {
		if started, parseErr := time.Parse(time.RFC3339Nano, inspect.State.StartedAt); parseErr == nil {
			service.UptimeSeconds = math.Max(0, time.Since(started).Seconds())
		}
		stats, statsErr := c.docker.stats(ctx, container.ID)
		if statsErr != nil {
			c.log.Warn("service stats failed", "service", friendly, "error", statsErr)
			return service
		}
		cpu, memory, memoryPercent := statsValues(stats)
		service.CPUPercent = &cpu
		service.MemoryBytes = &memory
		service.MemoryPercent = &memoryPercent
	}
	return service
}

func overallStatus(services []model.Service) model.Overall {
	attention := false
	for _, service := range services {
		if service.State != "running" || service.Health == "unhealthy" || service.Health == "unavailable" {
			return model.Overall{State: "unavailable", Message: "Service unavailable"}
		}
		if service.Health == "starting" {
			attention = true
		}
	}
	if attention {
		return model.Overall{State: "attention", Message: "Attention required"}
	}
	return model.Overall{State: "operational", Message: "All systems operational"}
}

func normalizeState(state string) string {
	switch strings.ToLower(state) {
	case "running", "paused", "restarting", "exited", "dead", "created", "removing":
		return strings.ToLower(state)
	default:
		return "unavailable"
	}
}

func normalizeHealth(health string) string {
	switch strings.ToLower(health) {
	case "healthy", "unhealthy", "starting":
		return strings.ToLower(health)
	default:
		return "unavailable"
	}
}

func (c *Collector) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if _, err := c.docker.info(ctx); err != nil {
			http.Error(w, "collector unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /snapshot", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		snapshot, err := c.Snapshot(r.Context())
		if err != nil {
			c.log.Error("snapshot collection failed", "error", err)
			http.Error(w, "snapshot unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(snapshot)
	})
	return exactPaths(mux, map[string]bool{"/healthz": true, "/snapshot": true})
}

func exactPaths(next http.Handler, allowed map[string]bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.URL.Path] {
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

var errInvalidCollectorURL = errors.New("collector URL must use http and contain no path, query, or fragment")
