package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxDockerResponse = 16 << 20

type dockerClient struct {
	http *http.Client
}

func newDockerClient(socketPath string) *dockerClient {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socketPath)
		},
		DisableKeepAlives: false,
		MaxIdleConns:      16,
		IdleConnTimeout:   30 * time.Second,
	}
	return &dockerClient{http: &http.Client{Transport: transport, Timeout: 5 * time.Second}}
}

func (c *dockerClient) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("docker API %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxDockerResponse)).Decode(dst)
}

type dockerInfo struct {
	Name            string `json:"Name"`
	OperatingSystem string `json:"OperatingSystem"`
}

type dockerContainer struct {
	ID    string   `json:"Id"`
	Names []string `json:"Names"`
	State string   `json:"State"`
}

type dockerInspect struct {
	RestartCount int `json:"RestartCount"`
	State        struct {
		Status    string `json:"Status"`
		Running   bool   `json:"Running"`
		StartedAt string `json:"StartedAt"`
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
}

type dockerStats struct {
	CPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs  uint32 `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	MemoryStats struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
}

func (c *dockerClient) info(ctx context.Context) (dockerInfo, error) {
	var out dockerInfo
	err := c.get(ctx, "/info", &out)
	return out, err
}

func (c *dockerClient) containers(ctx context.Context) ([]dockerContainer, error) {
	var out []dockerContainer
	err := c.get(ctx, "/containers/json?all=1", &out)
	return out, err
}

func (c *dockerClient) inspect(ctx context.Context, id string) (dockerInspect, error) {
	var out dockerInspect
	err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/json", &out)
	return out, err
}

func (c *dockerClient) stats(ctx context.Context, id string) (dockerStats, error) {
	var out dockerStats
	err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/stats?stream=false&one-shot=true", &out)
	return out, err
}

func statsValues(s dockerStats) (cpu float64, memory uint64, memoryPercent float64) {
	cpuDelta := s.CPUStats.CPUUsage.TotalUsage - s.PreCPUStats.CPUUsage.TotalUsage
	systemDelta := s.CPUStats.SystemUsage - s.PreCPUStats.SystemUsage
	cpus := s.CPUStats.OnlineCPUs
	if cpus == 0 {
		cpus = uint32(len(s.CPUStats.CPUUsage.PercpuUsage))
	}
	if systemDelta > 0 && cpuDelta > 0 && cpus > 0 {
		cpu = (float64(cpuDelta) / float64(systemDelta)) * float64(cpus) * 100
	}

	memory = s.MemoryStats.Usage
	if inactive, ok := s.MemoryStats.Stats["inactive_file"]; ok && inactive < memory {
		memory -= inactive
	} else if cache, ok := s.MemoryStats.Stats["cache"]; ok && cache < memory {
		memory -= cache
	}
	if s.MemoryStats.Limit > 0 {
		memoryPercent = float64(memory) / float64(s.MemoryStats.Limit) * 100
	}
	return cpu, memory, memoryPercent
}
