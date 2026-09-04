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
	procRoot  string
	sysRoot   string
	osRelease string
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
	if system.Memory, system.Swap, err = readMemory(filepath.Join(paths.procRoot, "meminfo")); err != nil {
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
	system.OS = readOSName(paths.osRelease)
	return system, nil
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

func readMemory(path string) (model.Memory, model.Memory, error) {
	f, err := os.Open(path)
	if err != nil {
		return model.Memory{}, model.Memory{}, err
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
		return model.Memory{}, model.Memory{}, err
	}
	total := values["MemTotal"]
	available := values["MemAvailable"]
	used := subtractFloor(total, available)
	memory := model.Memory{TotalBytes: total, UsedBytes: used, AvailableBytes: available, Percent: percent(used, total)}
	swapTotal := values["SwapTotal"]
	swapAvailable := values["SwapFree"]
	swapUsed := subtractFloor(swapTotal, swapAvailable)
	swap := model.Memory{TotalBytes: swapTotal, UsedBytes: swapUsed, AvailableBytes: swapAvailable, Percent: percent(swapUsed, swapTotal)}
	return memory, swap, nil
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

func readOSName(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "Unavailable"
	}
	defer f.Close()
	values := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		parts := strings.SplitN(scanner.Text(), "=", 2)
		if len(parts) == 2 {
			values[parts[0]] = strings.Trim(parts[1], `"`)
		}
	}
	if values["PRETTY_NAME"] != "" {
		return values["PRETTY_NAME"]
	}
	return "Unavailable"
}

func collectStorage(name, mount, path string, temperature *float64) model.Storage {
	result := model.Storage{Name: name, Mount: mount, Temperature: temperature}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return result
	}
	blockSize := uint64(stat.Bsize)
	result.TotalBytes = stat.Blocks * blockSize
	result.AvailableBytes = stat.Bavail * blockSize
	result.UsedBytes = (stat.Blocks - stat.Bfree) * blockSize
	result.Percent = percent(result.UsedBytes, result.TotalBytes)
	return result
}

func readNVMeTemperature(sysRoot string) *float64 {
	matches, _ := filepath.Glob(filepath.Join(sysRoot, "class/hwmon/hwmon*"))
	for _, dir := range matches {
		if strings.EqualFold(readTrimmed(filepath.Join(dir, "name")), "nvme") {
			if value := readTemperature(filepath.Join(dir, "temp1_input")); value != nil {
				return value
			}
		}
	}
	return nil
}

func collectNetwork(sysRoot string, cloudflaredState string) model.Network {
	ethernet := model.LinkStatus{State: "unavailable", Detail: "No active wired interface"}
	matches, _ := filepath.Glob(filepath.Join(sysRoot, "class/net/*"))
	for _, path := range matches {
		name := filepath.Base(path)
		if !(strings.HasPrefix(name, "en") || strings.HasPrefix(name, "eth")) {
			continue
		}
		state := readTrimmed(filepath.Join(path, "operstate"))
		if state == "up" {
			ethernet = model.LinkStatus{State: "online", Detail: "Link up"}
			break
		}
		if state != "" {
			ethernet = model.LinkStatus{State: "offline", Detail: "Link " + state}
		}
	}
	tailscale := model.LinkStatus{State: "offline", Detail: "Interface not present"}
	if state := readTrimmed(filepath.Join(sysRoot, "class/net/tailscale0/operstate")); state != "" {
		if state == "up" || state == "unknown" {
			tailscale = model.LinkStatus{State: "online", Detail: "Interface active"}
		} else {
			tailscale = model.LinkStatus{State: "offline", Detail: "Interface " + state}
		}
	}
	cloudflared := model.LinkStatus{State: "offline", Detail: "Container not running"}
	if cloudflaredState == "running" {
		cloudflared = model.LinkStatus{State: "online", Detail: "Container running"}
	} else if cloudflaredState != "" && cloudflaredState != "missing" {
		cloudflared.Detail = "Container " + cloudflaredState
	}
	return model.Network{Ethernet: ethernet, Tailscale: tailscale, Cloudflared: cloudflared}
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
