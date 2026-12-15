package finops

import (
	"fmt"
	"math"
	"sort"
)

// Sample captures a single point-in-time Cgroups v2 & disk snapshot for a host node.
type Sample struct {
	SampledAt      int64   `json:"sampled_at"`
	MemoryCurrent  uint64  `json:"memory_current"`
	MemoryActual   uint64  `json:"memory_actual"`
	MemoryShmem    uint64  `json:"memory_shmem"`
	ShmemRatioPct  float64 `json:"shmem_ratio_pct"`
	CFSThrottlePct float64 `json:"cfs_throttle_pct"`
	DiskFreeBytes  uint64  `json:"disk_free_bytes"`
	DiskTotalBytes uint64  `json:"disk_total_bytes"`
}

// NodeRightSizingReport summarizes P50/P95 memory, CPU throttling, and right-sizing advice.
type NodeRightSizingReport struct {
	NodeID                     string  `json:"node_id"`
	NodeName                   string  `json:"node_name"`
	SampleCount                int     `json:"sample_count"`
	WindowDays                 int     `json:"window_days"`
	MemP50Bytes                uint64  `json:"mem_p50_bytes"`
	MemP95Bytes                uint64  `json:"mem_p95_bytes"`
	MemMaxBytes                uint64  `json:"mem_max_bytes"`
	AvgShmemRatioPct           float64 `json:"avg_shmem_ratio_pct"`
	PeakCFSThrottlePct         float64 `json:"peak_cfs_throttle_pct"`
	Status                     string  `json:"status"` // insufficient_data, scale_up, downsize, right_sized
	SuggestedMemLimitMB        int     `json:"suggested_mem_limit_mb"`
	EstimatedMonthlySavingsUSD float64 `json:"estimated_monthly_savings_usd"`
	Recommendation             string  `json:"recommendation"`
	ComposeSnippet             string  `json:"compose_snippet"`
}

// OrgFinOpsSummary aggregates right-sizing telemetry recommendations across an organization.
type OrgFinOpsSummary struct {
	OrgID                         string                  `json:"org_id"`
	WindowDays                    int                     `json:"window_days"`
	TotalEstimatedMonthlySavingsUSD float64               `json:"total_estimated_monthly_savings_usd"`
	Nodes                         []NodeRightSizingReport `json:"nodes"`
}

// AnalyzeNode computes P50/P95/Max memory, CPU CFS peak throttling, and Compose right-sizing advice.
func AnalyzeNode(nodeID, nodeName string, samples []Sample, windowDays int) NodeRightSizingReport {
	if windowDays <= 0 {
		windowDays = 30
	}
	rep := NodeRightSizingReport{
		NodeID:     nodeID,
		NodeName:   nodeName,
		SampleCount: len(samples),
		WindowDays: windowDays,
	}
	if len(samples) == 0 {
		rep.Status = "insufficient_data"
		rep.SuggestedMemLimitMB = 512
		rep.Recommendation = "No telemetry history recorded yet. Collect host telemetry in Nodes & Backups or wait for the 5-minute background sampler."
		rep.ComposeSnippet = buildComposeSnippet(rep.SuggestedMemLimitMB)
		return rep
	}

	mems := make([]uint64, len(samples))
	var sumShmem float64
	var peakCFS float64
	for i, s := range samples {
		memVal := s.MemoryActual
		if memVal == 0 {
			memVal = s.MemoryCurrent
		}
		mems[i] = memVal
		sumShmem += s.ShmemRatioPct
		if s.CFSThrottlePct > peakCFS {
			peakCFS = s.CFSThrottlePct
		}
	}
	sort.Slice(mems, func(i, j int) bool { return mems[i] < mems[j] })

	rep.MemP50Bytes = percentile(mems, 0.50)
	rep.MemP95Bytes = percentile(mems, 0.95)
	rep.MemMaxBytes = mems[len(mems)-1]
	rep.AvgShmemRatioPct = math.Round((sumShmem/float64(len(samples)))*100) / 100
	rep.PeakCFSThrottlePct = math.Round(peakCFS*100) / 100

	const mib = 1024 * 1024
	p95MB := float64(rep.MemP95Bytes) / float64(mib)

	switch {
	case rep.PeakCFSThrottlePct > 5.0 || rep.AvgShmemRatioPct > 25.0:
		rep.Status = "scale_up"
		suggested := roundUp64(int(math.Ceil(p95MB * 1.5)))
		if suggested < 512 {
			suggested = 512
		}
		rep.SuggestedMemLimitMB = suggested
		rep.Recommendation = fmt.Sprintf(
			"CPU CFS throttling peaked at %.1f%% or tmpfs/shmem ratio averaged %.1f%%. Raise CPU quota/memory limit to at least %dM or tune /dev/shm.",
			rep.PeakCFSThrottlePct, rep.AvgShmemRatioPct, suggested,
		)

	case (rep.MemP95Bytes > 0 && rep.MemP95Bytes < 256<<20) ||
		(rep.MemMaxBytes > 0 && float64(rep.MemP95Bytes)/float64(rep.MemMaxBytes) < 0.55):
		rep.Status = "downsize"
		suggested := roundUp64(int(math.Ceil(p95MB * 1.35)))
		if suggested < 256 {
			suggested = 256
		}
		rep.SuggestedMemLimitMB = suggested
		reclaimedGB := 0.25
		if rep.MemMaxBytes > rep.MemP95Bytes {
			reclaimedGB = float64(rep.MemMaxBytes-rep.MemP95Bytes) / float64(1024*1024*1024)
		}
		savings := 5.0 + reclaimedGB*8.0
		if savings > 40.0 {
			savings = 40.0
		}
		if savings < 5.0 {
			savings = 5.0
		}
		rep.EstimatedMonthlySavingsUSD = math.Round(savings*100) / 100
		rep.Recommendation = fmt.Sprintf(
			"P95 actual memory (%d MiB) shows comfortable headroom. You can safely right-size service limits to %dM and trim excess VPS allocation.",
			int(math.Round(p95MB)), suggested,
		)

	default:
		rep.Status = "right_sized"
		suggested := roundUp64(int(math.Ceil(p95MB * 1.3)))
		if suggested < 256 {
			suggested = 256
		}
		rep.SuggestedMemLimitMB = suggested
		rep.Recommendation = fmt.Sprintf(
			"Node utilization is balanced (P95 %d MiB, peak CFS %.1f%%). Keep current tier with %dM limit headroom.",
			int(math.Round(p95MB)), rep.PeakCFSThrottlePct, suggested,
		)
	}

	rep.ComposeSnippet = buildComposeSnippet(rep.SuggestedMemLimitMB)
	return rep
}

func percentile(sorted []uint64, q float64) uint64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func roundUp64(mb int) int {
	if mb <= 0 {
		return 64
	}
	rem := mb % 64
	if rem == 0 {
		return mb
	}
	return mb + (64 - rem)
}

func buildComposeSnippet(limitMB int) string {
	return fmt.Sprintf("deploy:\n  resources:\n    limits:\n      memory: \"%dM\"", limitMB)
}
