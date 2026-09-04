package model

import "time"

type Snapshot struct {
	GeneratedAt  time.Time `json:"generated_at"`
	CacheSeconds int       `json:"cache_seconds"`
	Overall      Overall   `json:"overall"`
	System       System    `json:"system"`
	Storage      []Storage `json:"storage"`
	Services     []Service `json:"services"`
	Network      Network   `json:"network"`
}

type Overall struct {
	State   string `json:"state"`
	Message string `json:"message"`
}

type System struct {
	Hostname       string      `json:"hostname"`
	OS             string      `json:"os"`
	UptimeSeconds  float64     `json:"uptime_seconds"`
	CPUPercent     *float64    `json:"cpu_percent"`
	CPUTemperature *float64    `json:"cpu_temperature_c"`
	Load           LoadAverage `json:"load_average"`
	Memory         Memory      `json:"memory"`
	Swap           Memory      `json:"swap"`
}

type LoadAverage struct {
	One     float64 `json:"one"`
	Five    float64 `json:"five"`
	Fifteen float64 `json:"fifteen"`
}

type Memory struct {
	TotalBytes     uint64  `json:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	Percent        float64 `json:"percent"`
}

type Storage struct {
	Name           string   `json:"name"`
	Mount          string   `json:"mount"`
	TotalBytes     uint64   `json:"total_bytes"`
	UsedBytes      uint64   `json:"used_bytes"`
	AvailableBytes uint64   `json:"available_bytes"`
	Percent        float64  `json:"percent"`
	Temperature    *float64 `json:"temperature_c"`
}

type Service struct {
	Name          string   `json:"name"`
	State         string   `json:"state"`
	Health        string   `json:"health"`
	UptimeSeconds float64  `json:"uptime_seconds"`
	RestartCount  int      `json:"restart_count"`
	CPUPercent    *float64 `json:"cpu_percent"`
	MemoryBytes   *uint64  `json:"memory_bytes"`
	MemoryPercent *float64 `json:"memory_percent"`
}

type Network struct {
	Ethernet    LinkStatus `json:"ethernet"`
	Tailscale   LinkStatus `json:"tailscale"`
	Cloudflared LinkStatus `json:"cloudflared"`
}

type LinkStatus struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
}
