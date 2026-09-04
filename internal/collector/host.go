package collector

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"watchtower/internal/model"
)

type hostPaths struct {
	procRoot string
	sysRoot  string
}

type cpuTimes struct {
	total uint64
	idle  uint64
}

func collectHost(paths hostPaths) (model.System, error) {
	var system model.System
	var err error

	if b, readErr := os.ReadFile(filepath.Join(paths.procRoot, "uptime")); readErr == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			system.UptimeSeconds, _ = strconv.ParseFloat(fields[0], 64)
		}
	}
	if b, readErr := os.ReadFile(filepath.Join(paths.procRoot, "loadavg")); readErr == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 3 {
			system.Load.One, _ = strconv.ParseFloat(fields[0], 64)
			system.Load.Five, _ = strconv.ParseFloat(fields[1], 64)
			system.Load.Fifteen, _ = strconv.ParseFloat(fields[2], 64)
		}
	}
	if system.Memory, err = readMemory(filepath.Join(paths.procRoot, "meminfo")); err != nil {
		return system, err
	}
	if start, readErr := readCPUTimes(filepath.Join(paths.procRoot, "stat")); readErr == nil {
		time.Sleep(200 * time.Millisecond)
		if end, secondErr := readCPUTimes(filepath.Join(paths.procRoot, "stat")); secondErr == nil {
			totalDelta := end.total - start.total
			idleDelta := end.idle - start.idle
			if totalDelta > 0 && idleDelta <= totalDelta {
				value := float64(totalDelta-idleDelta) / float64(totalDelta) * 100
				system.CPUPercent = &value
			}
		}
	}
	system.CPUTemperature = readCPUTemperature(paths.sysRoot)
	system.CPUModel, system.CPUCores, system.CPUThreads = readCPUIdentity(filepath.Join(paths.procRoot, "cpuinfo"))
	return system, nil
}

func readCPUIdentity(path string) (string, int, int) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", 0, 0
	}
	modelName := ""
	threads := 0
	cores := make(map[string]struct{})
	for _, block := range strings.Split(string(b), "\n\n") {
		physicalID, coreID := "0", ""
		isProcessor := false
		for _, line := range strings.Split(block, "\n") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) != 2 {
				continue
			}
			key, value := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			switch key {
			case "processor":
				isProcessor = true
			case "model name":
				if modelName == "" {
					modelName = cleanCPUModel(value)
				}
			case "physical id":
				physicalID = value
			case "core id":
				coreID = value
			}
		}
		if isProcessor {
			threads++
			if coreID != "" {
				cores[physicalID+":"+coreID] = struct{}{}
			}
		}
	}
	coreCount := len(cores)
	if coreCount == 0 {
		coreCount = threads
	}
	return modelName, coreCount, threads
}

func cleanCPUModel(value string) string {
	replacer := strings.NewReplacer("(R)", "", "(TM)", "", " CPU", "")
	value = strings.Join(strings.Fields(replacer.Replace(value)), " ")
	if before, _, ok := strings.Cut(value, " @ "); ok {
		value = before
	}
	return value
}

func readCPUTimes(path string) (cpuTimes, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return cpuTimes{}, err
	}
	line := strings.SplitN(string(b), "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuTimes{}, fmt.Errorf("invalid cpu stat")
	}
	var values []uint64
	for _, field := range fields[1:] {
		value, parseErr := strconv.ParseUint(field, 10, 64)
		if parseErr != nil {
			return cpuTimes{}, parseErr
		}
		values = append(values, value)
	}
	var total uint64
	for _, value := range values {
		total += value
	}
	idle := values[3]
	if len(values) > 4 {
		idle += values[4]
	}
	return cpuTimes{total: total, idle: idle}, nil
}

func readMemory(path string) (model.Memory, error) {
	f, err := os.Open(path)
	if err != nil {
		return model.Memory{}, err
	}
	defer f.Close()
	values := make(map[string]uint64)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		value, parseErr := strconv.ParseUint(fields[1], 10, 64)
		if parseErr == nil {
			values[strings.TrimSuffix(fields[0], ":")] = value * 1024
		}
	}
	if err := scanner.Err(); err != nil {
		return model.Memory{}, err
	}
	total := values["MemTotal"]
	available := values["MemAvailable"]
	used := subtractFloor(total, available)
	memory := model.Memory{TotalBytes: total, UsedBytes: used, Percent: percent(used, total)}
	return memory, nil
}

func readCPUTemperature(sysRoot string) *float64 {
	patterns := []string{
		filepath.Join(sysRoot, "class/hwmon/hwmon*/temp*_input"),
		filepath.Join(sysRoot, "class/thermal/thermal_zone*/temp"),
	}
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			base := filepath.Base(path)
			dir := filepath.Dir(path)
			name := readTrimmed(filepath.Join(dir, "name"))
			label := readTrimmed(filepath.Join(dir, strings.TrimSuffix(base, "_input")+"_label"))
			typeName := readTrimmed(filepath.Join(dir, "type"))
			identity := strings.ToLower(name + " " + label + " " + typeName)
			if !strings.Contains(identity, "coretemp") && !strings.Contains(identity, "package") && !strings.Contains(identity, "x86_pkg_temp") {
				continue
			}
			if value := readTemperature(path); value != nil {
				return value
			}
		}
	}
	return nil
}

func readTemperature(path string) *float64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	raw, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil {
		return nil
	}
	if raw > 1000 {
		raw /= 1000
	}
	if raw < -20 || raw > 150 {
		return nil
	}
	return &raw
}

const (
	thermalWarmC     = 70.0
	thermalHotC      = 80.0
	thermalCriticalC = 90.0
)

func thermalState(temperature *float64) string {
	if temperature == nil {
		return "Unavailable"
	}
	switch {
	case *temperature >= thermalCriticalC:
		return "Critical"
	case *temperature >= thermalHotC:
		return "Hot"
	case *temperature >= thermalWarmC:
		return "Warm"
	default:
		return "Good"
	}
}

func collectStorage(name, hardware, path string) model.Storage {
	result := model.Storage{Name: name, Hardware: hardware}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return result
	}
	blockSize := uint64(stat.Bsize)
	result.TotalBytes = stat.Blocks * blockSize
	result.UsedBytes = (stat.Blocks - stat.Bfree) * blockSize
	result.Percent = percent(result.UsedBytes, result.TotalBytes)
	return result
}

func readTrimmed(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

func subtractFloor(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}
