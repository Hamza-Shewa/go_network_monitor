package telemetry

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	gosnet "github.com/shirou/gopsutil/v4/net"

	domaintelemetry "usage_monitor/internal/domain/telemetry"
)

type GopsutilCollector struct {
	probeTarget string
	lastSample  *rawSnapshot
}

type rawSnapshot struct {
	collectedAt time.Time
	cpuTimes    cpu.TimesStat
	interfaces  map[string]gosnet.IOCountersStat
}

func NewGopsutilCollector(probeTarget string) *GopsutilCollector {
	return &GopsutilCollector{probeTarget: strings.TrimSpace(probeTarget)}
}

func (c *GopsutilCollector) Collect(ctx context.Context) (domaintelemetry.MetricSample, error) {
	collectedAt := time.Now()

	cpuTimes, err := currentCpuTimes()
	if err != nil {
		return domaintelemetry.MetricSample{}, err
	}

	memoryUsage, err := mem.VirtualMemory()
	if err != nil {
		return domaintelemetry.MetricSample{}, err
	}

	interfaceCounters, err := gosnet.IOCounters(true)
	if err != nil {
		return domaintelemetry.MetricSample{}, err
	}

	sample := domaintelemetry.MetricSample{
		Timestamp: collectedAt,
		System: domaintelemetry.SystemUsage{
			CPUPercent:       c.cpuPercent(cpuTimes),
			MemoryUsedBytes:  memoryUsage.Used,
			MemoryTotalBytes: memoryUsage.Total,
		},
		Network: domaintelemetry.NetworkUsage{},
	}

	if gpu, ok := collectGpuMetrics(ctx); ok {
		sample.System.GPUPercent = gpu.UsagePercent
		sample.System.GPUMemoryUsedBytes = gpu.MemoryUsedBytes
		sample.System.GPUMemoryTotalBytes = gpu.MemoryTotalBytes
	}

	if c.lastSample != nil {
		elapsed := collectedAt.Sub(c.lastSample.collectedAt).Seconds()
		if elapsed > 0 {
			for _, counters := range interfaceCounters {
				previous, found := c.lastSample.interfaces[counters.Name]
				if !found {
					continue
				}

				sample.Network.BytesReceivedPerSec += bytesPerSecond(counters.BytesRecv, previous.BytesRecv, elapsed)
				sample.Network.BytesSentPerSec += bytesPerSecond(counters.BytesSent, previous.BytesSent, elapsed)
				sample.Network.TotalBytesReceived += counters.BytesRecv
				sample.Network.TotalBytesSent += counters.BytesSent

				sample.Interfaces = append(sample.Interfaces, domaintelemetry.InterfaceSnapshot{
					Name:                counters.Name,
					BytesReceivedPerSec: bytesPerSecond(counters.BytesRecv, previous.BytesRecv, elapsed),
					BytesSentPerSec:     bytesPerSecond(counters.BytesSent, previous.BytesSent, elapsed),
					TotalBytesReceived:  counters.BytesRecv,
					TotalBytesSent:      counters.BytesSent,
					PacketsReceived:     counters.PacketsRecv,
					PacketsSent:         counters.PacketsSent,
					ErrorsReceived:      counters.Errin,
					ErrorsSent:          counters.Errout,
					DroppedReceived:     counters.Dropin,
					DroppedSent:         counters.Dropout,
				})
			}
		}
	}

	if sample.Network.TotalBytesReceived == 0 && sample.Network.TotalBytesSent == 0 {
		for _, counters := range interfaceCounters {
			sample.Network.TotalBytesReceived += counters.BytesRecv
			sample.Network.TotalBytesSent += counters.BytesSent
			sample.Interfaces = append(sample.Interfaces, domaintelemetry.InterfaceSnapshot{
				Name:               counters.Name,
				TotalBytesReceived: counters.BytesRecv,
				TotalBytesSent:     counters.BytesSent,
				PacketsReceived:    counters.PacketsRecv,
				PacketsSent:        counters.PacketsSent,
				ErrorsReceived:     counters.Errin,
				ErrorsSent:         counters.Errout,
				DroppedReceived:    counters.Dropin,
				DroppedSent:        counters.Dropout,
			})
		}
	}

	if target := c.probeTarget; target != "" {
		latency, available := probeLatency(ctx, target)
		packetLossPercent, lossAvailable := probePacketLoss(ctx, target)
		sample.Probe = domaintelemetry.ProbeMetrics{
			Target:            target,
			Latency:           latency,
			PacketLossPercent: packetLossPercent,
			LossAvailable:     available || lossAvailable,
			SampledAt:         collectedAt,
		}
	}

	c.lastSample = &rawSnapshot{
		collectedAt: collectedAt,
		cpuTimes:    cpuTimes,
		interfaces:  indexCounters(interfaceCounters),
	}

	return sample, nil
}

func (c *GopsutilCollector) cpuPercent(current cpu.TimesStat) float64 {
	if c.lastSample == nil {
		return 0
	}

	previous := c.lastSample.cpuTimes
	currentTotal := cpuTotal(current)
	previousTotal := cpuTotal(previous)
	totalDelta := currentTotal - previousTotal
	if totalDelta <= 0 {
		return 0
	}

	activeDelta := (currentTotal - current.Idle - current.Iowait) - (previousTotal - previous.Idle - previous.Iowait)
	if activeDelta < 0 {
		return 0
	}

	return (activeDelta / totalDelta) * 100
}

func currentCpuTimes() (cpu.TimesStat, error) {
	times, err := cpu.Times(false)
	if err != nil {
		return cpu.TimesStat{}, err
	}
	if len(times) == 0 {
		return cpu.TimesStat{}, context.DeadlineExceeded
	}

	return times[0], nil
}

func cpuTotal(times cpu.TimesStat) float64 {
	return times.User + times.System + times.Idle + times.Nice + times.Iowait + times.Irq + times.Softirq + times.Steal + times.Guest + times.GuestNice
}

func bytesPerSecond(current, previous uint64, elapsedSeconds float64) float64 {
	if elapsedSeconds <= 0 || current < previous {
		return 0
	}

	return float64(current-previous) / elapsedSeconds
}

func indexCounters(counters []gosnet.IOCountersStat) map[string]gosnet.IOCountersStat {
	indexed := make(map[string]gosnet.IOCountersStat, len(counters))
	for _, counter := range counters {
		indexed[counter.Name] = counter
	}

	return indexed
}

func probeLatency(ctx context.Context, target string) (time.Duration, bool) {
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return 0, false
	}

	if _, err := strconv.Atoi(port); err != nil {
		return 0, false
	}

	dialer := net.Dialer{Timeout: 2 * time.Second}
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		return 0, false
	}
	defer conn.Close()

	latency := time.Since(start)
	if latency < 0 || math.IsInf(latency.Seconds(), 0) {
		return 0, false
	}

	return latency, true
}

func probePacketLoss(ctx context.Context, target string) (float64, bool) {
	const attempts = 4

	var failures int
	var performed int
	for range attempts {
		performed++
		latency, ok := probeLatency(ctx, target)
		if !ok || latency <= 0 {
			failures++
		}
	}

	if performed == 0 {
		return 0, false
	}

	return float64(failures) / float64(performed) * 100, true
}

type gpuMetrics struct {
	UsagePercent     float64 `json:"gpuUsagePercent"`
	MemoryUsedBytes  uint64  `json:"gpuMemoryUsedBytes"`
	MemoryTotalBytes uint64  `json:"gpuMemoryTotalBytes"`
}

func collectGpuMetrics(ctx context.Context) (gpuMetrics, bool) {
	if runtime.GOOS != "windows" {
		return gpuMetrics{}, false
	}

	script := `$ErrorActionPreference='SilentlyContinue';` +
		`$usage=Get-Counter '\\GPU Engine(*engtype_3D)\\Utilization Percentage';` +
		`$usageValue=0; if ($usage -and $usage.CounterSamples) {$usageValue=($usage.CounterSamples | Measure-Object CookedValue -Average).Average};` +
		`$used=0; $usageMem=Get-Counter '\\GPU Adapter Memory(*)\\Dedicated Usage'; if ($usageMem -and $usageMem.CounterSamples) {$used=($usageMem.CounterSamples | Measure-Object CookedValue -Sum).Sum};` +
		`$total=0; $limitMem=Get-Counter '\\GPU Adapter Memory(*)\\Dedicated Limit'; if ($limitMem -and $limitMem.CounterSamples) {$total=($limitMem.CounterSamples | Measure-Object CookedValue -Sum).Sum};` +
		`[pscustomobject]@{gpuUsagePercent=[math]::Round([double]$usageValue,2);gpuMemoryUsedBytes=[uint64]$used;gpuMemoryTotalBytes=[uint64]$total} | ConvertTo-Json -Compress`

	command := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script)
	output, err := command.Output()
	if err != nil || len(output) == 0 {
		return gpuMetrics{}, false
	}

	var metrics gpuMetrics
	if err := json.Unmarshal(output, &metrics); err != nil {
		return gpuMetrics{}, false
	}

	if metrics.UsagePercent == 0 && metrics.MemoryUsedBytes == 0 && metrics.MemoryTotalBytes == 0 {
		return gpuMetrics{}, false
	}

	return metrics, true
}
