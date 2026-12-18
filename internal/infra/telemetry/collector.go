// Package telemetry reads whole-machine metrics from Windows.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"

	domaintelemetry "usage_monitor/internal/domain/telemetry"
)

// gpuSource reads the primary graphics card. ok is false when there is no
// reading to show.
type gpuSource interface {
	Read() (usage gpuUsage, ok bool)
}

type gpuUsage struct {
	Name             string
	Percent          float64
	MemoryUsedBytes  uint64
	MemoryTotalBytes uint64
}

// probeSource returns the latest finished connection check without waiting.
type probeSource interface {
	Latest() domaintelemetry.ProbeMetrics
}

// Collector implements the telemetry Source. Collect is called from a single
// goroutine and never waits on the network.
type Collector struct {
	probe    probeSource
	gpu      gpuSource
	adapters func() ([]adapterCounters, error)
	last     *rawSnapshot
}

type rawSnapshot struct {
	collectedAt time.Time
	cpuTimes    cpu.TimesStat
	adapters    map[uint64]adapterCounters
}

// NewCollector returns a collector. probe and gpu may be nil.
func NewCollector(probe *Prober, gpu *GPUReader) *Collector {
	c := &Collector{adapters: readAdapters}
	if probe != nil {
		c.probe = probe
	}
	if gpu != nil {
		c.gpu = gpu
	}
	return c
}

func (c *Collector) Collect(context.Context) (domaintelemetry.MetricSample, error) {
	now := time.Now()

	cpuTimes, err := currentCPUTimes()
	if err != nil {
		return domaintelemetry.MetricSample{}, fmt.Errorf("read cpu times: %w", err)
	}
	memory, err := mem.VirtualMemory()
	if err != nil {
		return domaintelemetry.MetricSample{}, fmt.Errorf("read memory: %w", err)
	}
	adapters, err := c.adapters()
	if err != nil {
		return domaintelemetry.MetricSample{}, fmt.Errorf("read network adapters: %w", err)
	}

	sample := domaintelemetry.MetricSample{
		Timestamp: now,
		System: domaintelemetry.SystemUsage{
			CPUPercent:       c.cpuPercent(cpuTimes),
			MemoryUsedBytes:  memory.Used,
			MemoryTotalBytes: memory.Total,
		},
	}

	var previous map[uint64]adapterCounters
	var elapsed float64
	if c.last != nil {
		previous = c.last.adapters
		elapsed = now.Sub(c.last.collectedAt).Seconds()
	}
	sample.Network, sample.Interfaces = summarizeAdapters(adapters, previous, elapsed)

	if c.gpu != nil {
		if gpu, ok := c.gpu.Read(); ok {
			sample.System.GPUAvailable = true
			sample.System.GPUName = gpu.Name
			sample.System.GPUPercent = gpu.Percent
			sample.System.GPUMemoryUsedBytes = gpu.MemoryUsedBytes
			sample.System.GPUMemoryTotalBytes = gpu.MemoryTotalBytes
		}
	}
	if c.probe != nil {
		sample.Probe = c.probe.Latest()
	}

	c.last = &rawSnapshot{collectedAt: now, cpuTimes: cpuTimes, adapters: indexAdapters(adapters)}
	return sample, nil
}

func (c *Collector) cpuPercent(current cpu.TimesStat) float64 {
	if c.last == nil {
		return 0
	}

	previous := c.last.cpuTimes
	totalDelta := cpuTotal(current) - cpuTotal(previous)
	activeDelta := totalDelta - (current.Idle - previous.Idle) - (current.Iowait - previous.Iowait)
	if totalDelta <= 0 || activeDelta < 0 {
		return 0
	}

	return activeDelta / totalDelta * 100
}

func currentCPUTimes() (cpu.TimesStat, error) {
	times, err := cpu.Times(false)
	if err != nil {
		return cpu.TimesStat{}, err
	}
	if len(times) == 0 {
		return cpu.TimesStat{}, errors.New("no cpu times reported")
	}

	return times[0], nil
}

func cpuTotal(times cpu.TimesStat) float64 {
	return times.User + times.System + times.Idle + times.Nice + times.Iowait + times.Irq + times.Softirq + times.Steal + times.Guest + times.GuestNice
}
