package model

type Snapshot struct {
	System  System    `json:"system"`
	Storage []Storage `json:"storage"`
	Stacks  []Stack   `json:"stacks"`
}

type System struct {
	UptimeSeconds   float64     `json:"uptime_seconds"`
	CPUPercent      *float64    `json:"cpu_percent"`
	CPUTemperature  *float64    `json:"cpu_temperature_c"`
	CPUThermalState string      `json:"cpu_thermal_state"`
	CPUModel        string      `json:"cpu_model"`
	CPUCores        int         `json:"cpu_cores"`
	CPUThreads      int         `json:"cpu_threads"`
	Load            LoadAverage `json:"load_average"`
	Memory          Memory      `json:"memory"`
	MemoryType      string      `json:"memory_type"`
}

type LoadAverage struct {
	One     float64 `json:"one"`
	Five    float64 `json:"five"`
	Fifteen float64 `json:"fifteen"`
}

type Memory struct {
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"percent"`
}

type Storage struct {
	Name       string  `json:"name"`
	Hardware   string  `json:"hardware"`
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"percent"`
}

type AvailabilitySnapshot struct {
	GeneratedAt string               `json:"generated_at"`
	Targets     []AvailabilityTarget `json:"targets"`
	Incidents   []Incident           `json:"incidents"`
}

type AvailabilityTarget struct {
	Name        string       `json:"name"`
	Status      string       `json:"status"`
	StatusCode  *int         `json:"status_code"`
	LatencyMS   *int64       `json:"latency_ms"`
	LastProbeAt *string      `json:"last_probe_at"`
	Uptime24H   UptimeWindow `json:"uptime_24h"`
	Uptime7D    UptimeWindow `json:"uptime_7d"`
	Uptime30D   UptimeWindow `json:"uptime_30d"`
}

type UptimeWindow struct {
	Percent         *float64 `json:"percent"`
	ObservedSeconds int64    `json:"observed_seconds"`
	Complete        bool     `json:"complete"`
	Samples         int64    `json:"samples"`
}

type Incident struct {
	Name            string  `json:"name"`
	StartedAt       string  `json:"started_at"`
	RecoveredAt     *string `json:"recovered_at"`
	DurationSeconds *int64  `json:"duration_seconds"`
	Status          string  `json:"status"`
}

type Stack struct {
	Name        string           `json:"name"`
	Status      string           `json:"status"`
	CPUPercent  *float64         `json:"cpu_percent"`
	MemoryBytes *uint64          `json:"memory_bytes"`
	Components  []StackComponent `json:"components,omitempty"`
}

type StackComponent struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}
