//go:build linux

// Package hostmetrics obtains lightweight host capacity metrics for Linux
// relays and gateways. It reads kernel pseudo-files only and has no daemon
// dependency or network side effects.
package hostmetrics

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

type Sample struct {
	CPUPercent       *float64
	MemoryUsedBytes  *int64
	MemoryTotalBytes *int64
	DiskUsedBytes    *int64
	DiskTotalBytes   *int64
	Load1            *float64
	Load5            *float64
	Load15           *float64
	UptimeSeconds    *int64
}

type Sampler struct {
	mu        sync.Mutex
	lastTotal uint64
	lastIdle  uint64
	haveCPU   bool
}

func (s *Sampler) Sample() Sample {
	s.mu.Lock()
	defer s.mu.Unlock()

	sample := Sample{}
	if total, idle, ok := cpuTimes(); ok {
		if s.haveCPU && total > s.lastTotal {
			deltaTotal := total - s.lastTotal
			deltaIdle := idle - s.lastIdle
			value := (1 - float64(deltaIdle)/float64(deltaTotal)) * 100
			if value < 0 {
				value = 0
			}
			if value > 100 {
				value = 100
			}
			sample.CPUPercent = &value
		}
		s.lastTotal, s.lastIdle, s.haveCPU = total, idle, true
	}
	if total, available, ok := memory(); ok {
		used := total - available
		sample.MemoryTotalBytes = &total
		sample.MemoryUsedBytes = &used
	}
	if used, total, ok := disk("/"); ok {
		sample.DiskUsedBytes = &used
		sample.DiskTotalBytes = &total
	}
	if one, five, fifteen, ok := load(); ok {
		sample.Load1, sample.Load5, sample.Load15 = &one, &five, &fifteen
	}
	if uptime, ok := uptime(); ok {
		sample.UptimeSeconds = &uptime
	}
	return sample
}

func cpuTimes() (uint64, uint64, bool) {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return 0, 0, false
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	var total uint64
	for _, field := range fields[1:] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += value
	}
	idle, err := strconv.ParseUint(fields[4], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if len(fields) > 5 {
		iowait, parseErr := strconv.ParseUint(fields[5], 10, 64)
		if parseErr == nil {
			idle += iowait
		}
	}
	return total, idle, true
}

func memory() (int64, int64, bool) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	values := map[string]int64{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err == nil {
			values[strings.TrimSuffix(fields[0], ":")] = value * 1024
		}
	}
	total, totalOK := values["MemTotal"]
	available, availableOK := values["MemAvailable"]
	if !totalOK || !availableOK || total < available {
		return 0, 0, false
	}
	return total, available, true
}

func disk(path string) (int64, int64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil || stat.Blocks == 0 || stat.Bsize <= 0 {
		return 0, 0, false
	}
	size := int64(stat.Bsize)
	total := int64(stat.Blocks) * size
	used := int64(stat.Blocks-stat.Bavail) * size
	return used, total, true
}

func load() (float64, float64, float64, bool) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, false
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	one, firstErr := strconv.ParseFloat(fields[0], 64)
	five, secondErr := strconv.ParseFloat(fields[1], 64)
	fifteen, thirdErr := strconv.ParseFloat(fields[2], 64)
	return one, five, fifteen, firstErr == nil && secondErr == nil && thirdErr == nil
}

func uptime() (int64, bool) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return int64(value), true
}
