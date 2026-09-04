package model

type Snapshot struct {
	System   System    `json:"system"`
	Storage  []Storage `json:"storage"`
	Services []Service `json:"services"`
}

type System struct {
	UptimeSeconds  float64     `json:"uptime_seconds"`
	CPUPercent     *float64    `json:"cpu_percent"`
	CPUTemperature *float64    `json:"cpu_temperature_c"`
	Load           LoadAverage `json:"load_average"`
	Memory         Memory      `json:"memory"`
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
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	Percent    float64 `json:"percent"`
}

type Service struct {
	Name          string   `json:"name"`
	State         string   `json:"state"`
	Health        string   `json:"health"`
	CPUPercent    *float64 `json:"cpu_percent"`
	MemoryBytes   *uint64  `json:"memory_bytes"`
	MemoryPercent *float64 `json:"memory_percent"`
}
