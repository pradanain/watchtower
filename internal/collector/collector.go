package collector

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"watchtower/internal/model"
)

const cacheDuration = 8 * time.Second

type componentSpec struct {
	container string
	friendly  string
	required  bool
}

type stackSpec struct {
	friendly   string
	components []componentSpec
}

var allowedStacks = []stackSpec{
	{friendly: "Drive", components: []componentSpec{
		{container: "seafile-app", friendly: "Seafile App", required: true},
		{container: "seafile-mysql", friendly: "MariaDB", required: true},
		{container: "seafile-redis", friendly: "Redis", required: true},
		{container: "seafile-memcached", friendly: "Memcached", required: false},
	}},
	{friendly: "Portofolio", components: []componentSpec{{container: "portofolio", friendly: "Portofolio", required: true}}},
	{friendly: "Traefik", components: []componentSpec{{container: "traefik", friendly: "Traefik", required: true}}},
	{friendly: "Cloudflared", components: []componentSpec{{container: "cloudflared", friendly: "Cloudflared", required: true}}},
	{friendly: "Watchtower", components: []componentSpec{
		{container: "watchtower-web", friendly: "Web", required: true},
		{container: "watchtower-collector", friendly: "Collector", required: true},
		{container: "watchtower-monitor", friendly: "Monitor", required: true},
	}},
	{friendly: "Uptime Kuma", components: []componentSpec{{container: "uptime-kuma", friendly: "Uptime Kuma", required: true}}},
}

type Metadata struct {
	MemoryType     string
	SystemStorage  string
	StorageStorage string
	BackupStorage  string
}

type Collector struct {
	docker   *dockerClient
	paths    hostPaths
	log      *slog.Logger
	metadata Metadata

	mu        sync.Mutex
	snapshot  model.Snapshot
	expiresAt time.Time
}

func New(socketPath, procRoot, sysRoot string, metadata Metadata, logger *slog.Logger) *Collector {
	return &Collector{
		docker:   newDockerClient(socketPath),
		paths:    hostPaths{procRoot: procRoot, sysRoot: sysRoot},
		log:      logger,
		metadata: metadata,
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

	collectedStacks := make([][]collectedComponent, len(allowedStacks))
	stacks := make([]model.Stack, len(allowedStacks))
	var wg sync.WaitGroup
	for stackIndex, spec := range allowedStacks {
		components := make([]collectedComponent, len(spec.components))
		collectedStacks[stackIndex] = components
		for componentIndex, component := range spec.components {
			components[componentIndex] = collectedComponent{spec: component, state: "missing", health: "unavailable"}
			container, ok := byName[component.container]
			if !ok {
				continue
			}
			wg.Add(1)
			go func(targetStack, targetComponent int, item dockerContainer) {
				defer wg.Done()
				componentSpec := allowedStacks[targetStack].components[targetComponent]
				collectedStacks[targetStack][targetComponent] = c.collectComponent(ctx, componentSpec, item)
			}(stackIndex, componentIndex, container)
		}
	}
	wg.Wait()
	for stackIndex, spec := range allowedStacks {
		stacks[stackIndex] = aggregateStack(spec.friendly, collectedStacks[stackIndex])
	}

	system, hostErr := collectHost(c.paths)
	if hostErr != nil {
		c.log.Warn("host metrics partially unavailable", "error", hostErr)
	}
	system.MemoryType = c.metadata.MemoryType
	system.CPUThermalState = thermalState(system.CPUTemperature)
	snapshot := model.Snapshot{
		System: system,
		Storage: []model.Storage{
			collectStorage("System", c.metadata.SystemStorage, "/host/root"),
			collectStorage("Storage", c.metadata.StorageStorage, "/host/storage"),
			collectStorage("Backup", c.metadata.BackupStorage, "/host/backup"),
		},
		Stacks: stacks,
	}
	return snapshot, nil
}

type collectedComponent struct {
	spec        componentSpec
	state       string
	health      string
	cpuPercent  *float64
	memoryBytes *uint64
}

func (c *Collector) collectComponent(ctx context.Context, spec componentSpec, container dockerContainer) collectedComponent {
	component := collectedComponent{spec: spec, state: normalizeState(container.State), health: "unavailable"}
	inspect, err := c.docker.inspect(ctx, container.ID)
	if err != nil {
		c.log.Warn("component inspect failed", "component", spec.friendly, "error", err)
		return component
	}
	component.state = normalizeState(inspect.State.Status)
	if inspect.State.Health == nil {
		component.health = "not configured"
	} else {
		component.health = normalizeHealth(inspect.State.Health.Status)
	}
	if inspect.State.Running {
		stats, statsErr := c.docker.stats(ctx, container.ID)
		if statsErr != nil {
			c.log.Warn("component stats failed", "component", spec.friendly, "error", statsErr)
			return component
		}
		cpu, memory, _ := statsValues(stats)
		component.cpuPercent = &cpu
		component.memoryBytes = &memory
	}
	return component
}

func aggregateStack(name string, components []collectedComponent) model.Stack {
	stack := model.Stack{Name: name, Status: "Down"}
	if len(components) > 1 {
		stack.Components = make([]model.StackComponent, 0, len(components))
	}
	var cpu float64
	var memory uint64
	hasCPU, hasMemory := false, false
	degraded, down := false, false
	for _, component := range components {
		status := componentStatus(component.state, component.health)
		if len(components) > 1 {
			stack.Components = append(stack.Components, model.StackComponent{Name: component.spec.friendly, Status: status})
		}
		if component.cpuPercent != nil {
			cpu += *component.cpuPercent
			hasCPU = true
		}
		if component.memoryBytes != nil {
			memory += *component.memoryBytes
			hasMemory = true
		}
		if component.spec.required && status == "Down" {
			down = true
		} else if status == "Down" || status == "Unhealthy" || status == "Degraded" {
			degraded = true
		}
	}
	if hasCPU {
		stack.CPUPercent = &cpu
	}
	if hasMemory {
		stack.MemoryBytes = &memory
	}
	if len(components) == 1 {
		stack.Status = componentStatus(components[0].state, components[0].health)
	} else if down {
		stack.Status = "Down"
	} else if degraded {
		stack.Status = "Degraded"
	} else {
		stack.Status = "Healthy"
	}
	return stack
}

func componentStatus(state, health string) string {
	if state != "running" {
		return "Down"
	}
	switch health {
	case "healthy":
		return "Healthy"
	case "unhealthy":
		return "Unhealthy"
	case "starting":
		return "Degraded"
	default:
		return "Running"
	}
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
